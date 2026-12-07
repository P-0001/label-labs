package infer

import (
	"math"
	"testing"
)

func TestDecodeNMSClassesAndUnletterbox(t *testing.T) {
	// [1, 6, 4]: xywh + two classes, feature-major.
	output := []float32{
		320, 322, 320, 100, // cx
		320, 322, 320, 100, // cy
		200, 200, 200, 40, // width
		100, 100, 100, 40, // height
		0.9, 0.8, 0.1, 0.25, // class 0
		0.1, 0.2, 0.85, 0.1, // class 1
	}
	tr := Transform{OriginalWidth: 1280, OriginalHeight: 720, Scale: 0.5, PadY: 140}
	got, err := Decode(output, 6, 4, 2, tr, 0.25, 0.7)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d detections, want overlapping same-class box suppressed and threshold-equal box filtered", len(got))
	}
	if got[0].ClassID != 0 || got[1].ClassID != 1 {
		t.Fatalf("unexpected class order: %+v", got)
	}
	assertClose(t, got[0].X1, 440)
	assertClose(t, got[0].Y1, 260)
	assertClose(t, got[0].X2, 840)
	assertClose(t, got[0].Y2, 460)
}

func TestDecodePoseKeypoints(t *testing.T) {
	// xywh + one class + two (x,y,confidence) keypoints.
	output := []float32{
		50, 50, 20, 20, 0.9,
		45, 45, 0.49,
		55, 55, 0.51,
	}
	got, err := Decode(output, 11, 1, 1, Transform{OriginalWidth: 100, OriginalHeight: 100, Scale: 1}, 0.25, 0.7)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Type != "pose" || len(got[0].Keypoints) != 2 {
		t.Fatalf("unexpected pose decode: %+v", got)
	}
	if got[0].Keypoints[0].V != 1 || got[0].Keypoints[1].V != 2 {
		t.Fatalf("unexpected visibility mapping: %+v", got[0].Keypoints)
	}
	assertClose(t, got[0].Keypoints[0].X, 45)
	assertClose(t, got[0].Keypoints[0].Y, 45)
}

func assertClose(t *testing.T, got, want float32) {
	t.Helper()
	if math.Abs(float64(got-want)) > 1e-4 {
		t.Fatalf("got %v, want %v", got, want)
	}
}
