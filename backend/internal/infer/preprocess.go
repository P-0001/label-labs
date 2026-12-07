package infer

import (
	"fmt"
	"image"
	stddraw "image/draw"
	"math"
)

const letterboxFill = 114

// Transform maps coordinates between the model input and the original image.
type Transform struct {
	OriginalWidth, OriginalHeight int
	InputWidth, InputHeight       int
	ResizedWidth, ResizedHeight   int
	Scale                         float64
	PadX, PadY                    int
}

// Preprocess letterboxes img and returns normalized RGB pixels in NCHW order.
func Preprocess(img image.Image, inputWidth, inputHeight int) ([]float32, Transform, error) {
	if img == nil || inputWidth <= 0 || inputHeight <= 0 {
		return nil, Transform{}, fmt.Errorf("invalid image or input size")
	}
	b := img.Bounds()
	if b.Dx() <= 0 || b.Dy() <= 0 {
		return nil, Transform{}, fmt.Errorf("image has empty bounds")
	}

	scale := math.Min(float64(inputWidth)/float64(b.Dx()), float64(inputHeight)/float64(b.Dy()))
	resizedWidth := int(math.RoundToEven(float64(b.Dx()) * scale))
	resizedHeight := int(math.RoundToEven(float64(b.Dy()) * scale))
	padX := int(math.Round(float64(inputWidth-resizedWidth)/2 - 0.1))
	padY := int(math.Round(float64(inputHeight-resizedHeight)/2 - 0.1))

	letterboxed := image.NewNRGBA(image.Rect(0, 0, inputWidth, inputHeight))
	for i := 0; i < len(letterboxed.Pix); i += 4 {
		letterboxed.Pix[i], letterboxed.Pix[i+1], letterboxed.Pix[i+2], letterboxed.Pix[i+3] = letterboxFill, letterboxFill, letterboxFill, 255
	}
	resizeLinear(letterboxed, image.Pt(padX, padY), img, resizedWidth, resizedHeight)

	plane := inputWidth * inputHeight
	tensor := make([]float32, 3*plane)
	for y := 0; y < inputHeight; y++ {
		for x := 0; x < inputWidth; x++ {
			i := y*letterboxed.Stride + x*4
			j := y*inputWidth + x
			tensor[j] = float32(letterboxed.Pix[i]) / 255
			tensor[plane+j] = float32(letterboxed.Pix[i+1]) / 255
			tensor[2*plane+j] = float32(letterboxed.Pix[i+2]) / 255
		}
	}

	return tensor, Transform{
		OriginalWidth: b.Dx(), OriginalHeight: b.Dy(),
		InputWidth: inputWidth, InputHeight: inputHeight,
		ResizedWidth: resizedWidth, ResizedHeight: resizedHeight,
		Scale: scale, PadX: padX, PadY: padY,
	}, nil
}

// resizeLinear matches cv2.INTER_LINEAR's half-pixel coordinate mapping.
func resizeLinear(dst *image.NRGBA, offset image.Point, src image.Image, width, height int) {
	bounds := src.Bounds()
	pixels := image.NewNRGBA(image.Rect(0, 0, bounds.Dx(), bounds.Dy()))
	stddraw.Draw(pixels, pixels.Bounds(), src, bounds.Min, stddraw.Src)
	if width == bounds.Dx() && height == bounds.Dy() {
		stddraw.Draw(dst, image.Rectangle{Min: offset, Max: offset.Add(pixels.Bounds().Size())}, pixels, image.Point{}, stddraw.Src)
		return
	}
	type axisSample struct {
		lo, hi int
		c0, c1 int64
	}
	samples := func(source, target int) []axisSample {
		out := make([]axisSample, target)
		scale := float64(source) / float64(target)
		for i := range out {
			position := float32((float64(i)+0.5)*scale - 0.5)
			lo := int(math.Floor(float64(position)))
			frac := position - float32(lo)
			if lo < 0 {
				lo, frac = 0, 0
			}
			hi := min(lo+1, source-1)
			if lo >= source-1 {
				lo, hi, frac = source-1, source-1, 0
			}
			out[i] = axisSample{
				lo: lo, hi: hi,
				c0: int64(math.RoundToEven(float64((1 - frac) * 2048))),
				c1: int64(math.RoundToEven(float64(frac * 2048))),
			}
		}
		return out
	}
	xs, ys := samples(bounds.Dx(), width), samples(bounds.Dy(), height)
	for y, sy := range ys {
		for x, sx := range xs {
			di := (offset.Y+y)*dst.Stride + (offset.X+x)*4
			for channel := 0; channel < 3; channel++ {
				p00 := int64(pixels.Pix[sy.lo*pixels.Stride+sx.lo*4+channel])
				p10 := int64(pixels.Pix[sy.lo*pixels.Stride+sx.hi*4+channel])
				p01 := int64(pixels.Pix[sy.hi*pixels.Stride+sx.lo*4+channel])
				p11 := int64(pixels.Pix[sy.hi*pixels.Stride+sx.hi*4+channel])
				top, bottom := p00*sx.c0+p10*sx.c1, p01*sx.c0+p11*sx.c1
				// OpenCV uint8 INTER_LINEAR: 11-bit coefficients, then its two-pass fixed-point cast.
				dst.Pix[di+channel] = uint8(((((sy.c0 * (top >> 4)) >> 16) + ((sy.c1 * (bottom >> 4)) >> 16) + 2) >> 2))
			}
		}
	}
}
