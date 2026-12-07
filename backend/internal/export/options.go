package export

import (
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"

	xdraw "golang.org/x/image/draw"

	"labellabs-backend/internal/cache"
	"labellabs-backend/internal/folder"
	"labellabs-backend/internal/parallel"
)

// Options affect only the exported copy; normalized labels need no rescaling
// when images are resized without changing their aspect ratio.
type Options struct {
	ImageFormat      string  `json:"image_format"`
	JPEGQuality      int     `json:"jpeg_quality"`
	MaxDimension     int     `json:"max_dimension"`
	TestRatio        float64 `json:"test_ratio"`
	Seed             *uint32 `json:"seed"`
	ExcludeUnlabeled bool    `json:"exclude_unlabeled"`
}

func normalizeOptions(valRatio float64, supplied []Options) (Options, error) {
	var o Options
	if len(supplied) > 0 {
		o = supplied[0]
	}
	if err := validateValRatio(valRatio); err != nil {
		return o, err
	}
	if math.IsNaN(o.TestRatio) || math.IsInf(o.TestRatio, 0) || o.TestRatio < 0 || valRatio+o.TestRatio >= 1 {
		return o, errors.New("validation and test percentages must leave some images for training")
	}
	if o.ImageFormat == "" {
		o.ImageFormat = "original"
	}
	if o.ImageFormat != "original" && o.ImageFormat != "jpeg" && o.ImageFormat != "png" {
		return o, errors.New("image format must be original, jpeg, or png")
	}
	if o.JPEGQuality == 0 {
		o.JPEGQuality = 90
	}
	if o.JPEGQuality < 1 || o.JPEGQuality > 100 {
		return o, errors.New("JPEG quality must be between 1 and 100")
	}
	if o.MaxDimension < 0 || o.MaxDimension > 16384 {
		return o, errors.New("maximum image dimension must be between 0 and 16384")
	}
	if o.ImageFormat == "original" && o.MaxDimension != 0 {
		return o, errors.New("choose JPEG or PNG to resize exported images")
	}
	return o, nil
}

// Always leaves a training image: tiny folders shrink test, then validation.
func splitCounts(total int, valRatio, testRatio float64) (int, int) {
	val, test := ValCountFor(total, valRatio), ValCountFor(total, testRatio)
	if excess := val + test - (total - 1); total > 0 && excess > 0 {
		cut := min(test, excess)
		test -= cut
		val -= excess - cut
	}
	return val, test
}

func eligibleImages(images []folder.Image, o Options) ([]folder.Image, int) {
	if !o.ExcludeUnlabeled {
		return images, 0
	}
	eligible := make([]folder.Image, 0, len(images))
	for _, img := range images {
		if img.HasTxt {
			eligible = append(eligible, img)
		}
	}
	return eligible, len(images) - len(eligible)
}

// labelShape is what the exported label files need: a consistent pose shape
// (keypoints > 0, shorter rows get padded) or nothing special. Label shape never
// blocks an export; unrecognised rows are copied unchanged with a warning.
type labelShape struct {
	keypoints int
	warning   string
}

// Rows are 5 fields (detection) or 5+3K fields (pose). Anything else, such as
// polygons or 2-value keypoints, is copied as is and disables kpt_shape.
func scanLabelShape(images []folder.Image) (labelShape, error) {
	var maxK atomic.Int64
	var other atomic.Bool
	err := parallel.Each(len(images), func(i int) error {
		img := images[i]
		data, err := os.ReadFile(folder.TxtPathFor(img.Path))
		if errors.Is(err, os.ErrNotExist) && !img.HasTxt {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read labels for %q: %w", img.Name, err)
		}
		for _, line := range strings.Split(string(data), "\n") {
			n := len(strings.Fields(line))
			switch {
			case n == 0 || n == 5:
			case n >= 8 && (n-5)%3 == 0:
				for k := int64((n - 5) / 3); ; {
					cur := maxK.Load()
					if k <= cur || maxK.CompareAndSwap(cur, k) {
						break
					}
				}
			default:
				other.Store(true)
			}
		}
		return nil
	})
	if err != nil || other.Load() {
		var s labelShape
		if err == nil {
			s.warning = "Some label rows are neither detection nor 3-value keypoint rows (for example polygons or 2-value keypoints). Labels are copied unchanged and kpt_shape is not written to data.yaml."
		}
		return s, err
	}
	return labelShape{keypoints: int(maxK.Load())}, nil
}

// padKeypoints extends shorter rows with "0 0 0" (unlabeled) keypoints so every
// row in the exported file has the dataset's kpt_shape. Works on a copy only.
func padKeypoints(data []byte, keypoints int) []byte {
	lines := strings.Split(string(data), "\n")
	for i, line := range lines {
		trimmed := strings.TrimRight(line, "\r")
		n := len(strings.Fields(trimmed))
		if n < 5 || n >= 5+3*keypoints {
			continue
		}
		lines[i] = trimmed + strings.Repeat(" 0 0 0", keypoints-(n-5)/3) + line[len(trimmed):]
	}
	return []byte(strings.Join(lines, "\n"))
}

// Reserve stems across all splits, including on case-insensitive filesystems.
// Conversion must never overwrite frame.jpg with a converted frame.png.
func outputNames(images []folder.Image, o Options) map[string]string {
	reserved := make(map[string]bool, len(images))
	for _, img := range images {
		reserved[strings.ToLower(strings.TrimSuffix(img.Name, filepath.Ext(img.Name)))] = true
	}
	used := make(map[string]bool, len(images))
	names := make(map[string]string, len(images))
	for _, img := range images {
		ext := filepath.Ext(img.Name)
		stem := strings.TrimSuffix(img.Name, ext)
		if o.ImageFormat == "jpeg" {
			ext = ".jpg"
		} else if o.ImageFormat == "png" {
			ext = ".png"
		}
		base := stem
		for suffix := 2; used[strings.ToLower(stem)] || (stem != base && reserved[strings.ToLower(stem)]); suffix++ {
			stem = fmt.Sprintf("%s_%d", base, suffix)
		}
		used[strings.ToLower(stem)] = true
		names[img.Name] = stem + ext
	}
	return names
}

func exportImage(src, dst string, o Options) error {
	if o.ImageFormat == "original" {
		return copyFile(src, dst)
	}
	decoded, err := cache.DecodeImage(src)
	if errors.Is(err, cache.ErrImageTooLarge) {
		return fmt.Errorf("%w; choose the Original image format to export it unchanged", err)
	}
	if err != nil {
		return err
	}
	// Orient first so the size limit applies to the displayed width and height.
	img := orient(decoded, sourceOrientation(src))
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	scaled := false
	if o.MaxDimension > 0 && max(w, h) > o.MaxDimension {
		scale := float64(o.MaxDimension) / float64(max(w, h))
		w = max(1, int(math.Round(float64(w)*scale)))
		h = max(1, int(math.Round(float64(h)*scale)))
		scaled = true
	}
	opaque := false
	if op, ok := img.(interface{ Opaque() bool }); ok {
		opaque = op.Opaque()
	}
	output := img
	// Skip the full-size RGBA copy unless resizing or flattening alpha needs it.
	if scaled || (o.ImageFormat == "jpeg" && !opaque) {
		resized := image.NewRGBA(image.Rect(0, 0, w, h))
		if o.ImageFormat == "jpeg" {
			// Composite transparent pixels onto white before JPEG drops alpha.
			draw.Draw(resized, resized.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
		}
		if scaled {
			xdraw.CatmullRom.Scale(resized, resized.Bounds(), img, img.Bounds(), draw.Over, nil)
		} else {
			draw.Draw(resized, resized.Bounds(), img, img.Bounds().Min, draw.Over)
		}
		output = resized
	}
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	if o.ImageFormat == "jpeg" {
		err = jpeg.Encode(f, output, &jpeg.Options{Quality: o.JPEGQuality})
	} else {
		err = png.Encode(f, output)
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	return closeErr
}
