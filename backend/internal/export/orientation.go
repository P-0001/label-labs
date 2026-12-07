package export

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Browsers apply EXIF orientation when displaying a JPEG, so labels are drawn
// in display orientation. Re-encoded copies carry no EXIF and must be rotated
// to match; originals keep their tag because they are copied verbatim.
func sourceOrientation(path string) int {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".jpg", ".jpeg":
	default:
		return 1
	}
	f, err := os.Open(path)
	if err != nil {
		return 1
	}
	defer f.Close()
	return jpegOrientation(bufio.NewReader(f))
}

// jpegOrientation walks JPEG segments up to the scan data and returns the
// Orientation tag (1-8) from the Exif APP1 segment, or 1 when absent or invalid.
func jpegOrientation(r *bufio.Reader) int {
	var soi [2]byte
	if _, err := io.ReadFull(r, soi[:]); err != nil || soi != [2]byte{0xFF, 0xD8} {
		return 1
	}
	for {
		b, err := r.ReadByte()
		if err != nil {
			return 1
		}
		if b != 0xFF {
			continue
		}
		marker, err := r.ReadByte()
		for err == nil && marker == 0xFF {
			marker, err = r.ReadByte()
		}
		if err != nil || marker == 0xDA || marker == 0xD9 {
			return 1
		}
		if marker == 0x00 || marker == 0x01 || (marker >= 0xD0 && marker <= 0xD7) {
			continue
		}
		var lenBytes [2]byte
		if _, err := io.ReadFull(r, lenBytes[:]); err != nil {
			return 1
		}
		n := int(binary.BigEndian.Uint16(lenBytes[:])) - 2
		if n < 0 {
			return 1
		}
		if marker != 0xE1 {
			if _, err := r.Discard(n); err != nil {
				return 1
			}
			continue
		}
		seg := make([]byte, n)
		if _, err := io.ReadFull(r, seg); err != nil {
			return 1
		}
		if bytes.HasPrefix(seg, []byte("Exif\x00\x00")) {
			return tiffOrientation(seg[6:])
		}
	}
}

func tiffOrientation(t []byte) int {
	if len(t) < 8 {
		return 1
	}
	var bo binary.ByteOrder
	switch string(t[:2]) {
	case "II":
		bo = binary.LittleEndian
	case "MM":
		bo = binary.BigEndian
	default:
		return 1
	}
	if bo.Uint16(t[2:]) != 42 {
		return 1
	}
	off := int(bo.Uint32(t[4:]))
	if off < 8 || off > len(t)-2 {
		return 1
	}
	count := int(bo.Uint16(t[off:]))
	for i := 0; i < count; i++ {
		e := off + 2 + i*12
		if e+12 > len(t) {
			return 1
		}
		if bo.Uint16(t[e:]) == 0x0112 {
			if v := int(bo.Uint16(t[e+8:])); v >= 1 && v <= 8 {
				return v
			}
			return 1
		}
	}
	return 1
}

// orientedImage is a lazy view of src rotated/flipped into display orientation.
type orientedImage struct {
	src         image.Image
	orientation int
	w, h        int // view size
}

func orient(src image.Image, orientation int) image.Image {
	if orientation < 2 || orientation > 8 {
		return src
	}
	b := src.Bounds()
	v := &orientedImage{src: src, orientation: orientation, w: b.Dx(), h: b.Dy()}
	if orientation >= 5 {
		v.w, v.h = v.h, v.w
	}
	return v
}

func (o *orientedImage) ColorModel() color.Model { return o.src.ColorModel() }
func (o *orientedImage) Bounds() image.Rectangle { return image.Rect(0, 0, o.w, o.h) }

func (o *orientedImage) Opaque() bool {
	op, ok := o.src.(interface{ Opaque() bool })
	return ok && op.Opaque()
}

func (o *orientedImage) At(x, y int) color.Color {
	sw, sh := o.w, o.h
	if o.orientation >= 5 {
		sw, sh = o.h, o.w
	}
	var sx, sy int
	switch o.orientation {
	case 2:
		sx, sy = sw-1-x, y
	case 3:
		sx, sy = sw-1-x, sh-1-y
	case 4:
		sx, sy = x, sh-1-y
	case 5:
		sx, sy = y, x
	case 6:
		sx, sy = y, sh-1-x
	case 7:
		sx, sy = sw-1-y, sh-1-x
	default: // 8
		sx, sy = sw-1-y, x
	}
	b := o.src.Bounds()
	return o.src.At(b.Min.X+sx, b.Min.Y+sy)
}
