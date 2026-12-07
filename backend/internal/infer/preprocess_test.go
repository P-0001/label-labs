package infer

import (
	"image"
	"image/color"
	"math"
	"testing"
)

func TestPreprocessLetterboxAndRGBLayout(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 4, 2))
	for y := 0; y < 2; y++ {
		for x := 0; x < 4; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 255, G: 128, B: 0, A: 255})
		}
	}

	tensor, tr, err := Preprocess(img, 4, 4)
	if err != nil {
		t.Fatal(err)
	}
	if tr.Scale != 1 || tr.ResizedWidth != 4 || tr.ResizedHeight != 2 || tr.PadX != 0 || tr.PadY != 1 {
		t.Fatalf("unexpected transform: %+v", tr)
	}

	plane := 16
	assertNear := func(name string, got, want float32) {
		t.Helper()
		if math.Abs(float64(got-want)) > 1e-6 {
			t.Fatalf("%s = %v, want %v", name, got, want)
		}
	}
	assertNear("padding red", tensor[0], 114.0/255)
	assertNear("red", tensor[4], 1)
	assertNear("green", tensor[plane+4], 128.0/255)
	assertNear("blue", tensor[2*plane+4], 0)
}

func TestPreprocessPortraitTransform(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 100, 200))
	_, tr, err := Preprocess(img, 640, 640)
	if err != nil {
		t.Fatal(err)
	}
	if tr.Scale != 3.2 || tr.ResizedWidth != 320 || tr.ResizedHeight != 640 || tr.PadX != 160 || tr.PadY != 0 {
		t.Fatalf("unexpected portrait transform: %+v", tr)
	}
}

func TestPreprocessMatchesUltralyticsSamples(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 7, 3))
	for y := 0; y < 3; y++ {
		for x := 0; x < 7; x++ {
			img.SetNRGBA(x, y, color.NRGBA{
				R: uint8(x*30 + y*7),
				G: uint8(x*5 + y*50),
				B: uint8(255 - x*20 - y*9),
				A: 255,
			})
		}
	}
	tensor, _, err := Preprocess(img, 10, 10)
	if err != nil {
		t.Fatal(err)
	}
	plane := 100
	for _, tc := range []struct {
		channel, y, x int
		want          uint8
	}{
		{0, 3, 0, 0}, {0, 3, 1, 16}, {0, 4, 5, 105},
		{1, 5, 8, 96}, {2, 6, 9, 117}, {0, 0, 0, 114},
	} {
		got := tensor[tc.channel*plane+tc.y*10+tc.x]
		if math.Abs(float64(got-float32(tc.want)/255)) > 1.0/255 {
			t.Errorf("CHW[%d,%d,%d] = %.8f, want %d/255", tc.channel, tc.y, tc.x, got, tc.want)
		}
	}
}

func TestPreprocessRejectsInvalidInput(t *testing.T) {
	if _, _, err := Preprocess(nil, 640, 640); err == nil {
		t.Fatal("expected nil image to fail")
	}
}
