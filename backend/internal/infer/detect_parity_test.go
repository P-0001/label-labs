package infer

import (
	"encoding/json"
	"labellabs-backend/internal/cache"
	"math"
	"os"
	"path/filepath"
	"testing"
)

// TestDetectParity proves numeric parity of detections across ONNX Runtime
// builds: Windows CI runs ORT 1.28.3, Linux/macOS run ORT 1.32. The fixture
// model (scripts/gen-yolo-fixture.py) is a tiny YOLO-layout graph of real ops
// (Conv, Sigmoid, Mul), so the runtime computes floats rather than replaying
// constants. The golden file was generated on Linux with ORT 1.32 through the
// app's own preprocess/decode path; every platform must reproduce it.
//
// Runs on the CPU provider only (CI runners have no GPU). DirectML / Windows ML
// parity is checked on real hardware.
//
// Regenerate the golden: LL_UPDATE_GOLDEN=1 go test ./internal/infer -run TestDetectParity
const (
	parityConfidence = 0.5
	// Tolerances. The conv reduces 192 float32 products; kernel choice and
	// summation order differ between ORT versions/CPUs, giving errors around
	// 1e-6 relative. Sigmoid outputs are in (0,1) and box coordinates scale up
	// to ~100 px, so 1e-4 on confidence and 5e-3 px on coordinates (1e-3
	// relative at the largest coordinate) leave 2-3 orders of magnitude of
	// headroom yet still catch any real operator or preprocessing divergence.
	parityConfTol  = 1e-4
	parityCoordTol = 5e-3
	// Update mode refuses a golden whose scores sit this close to the
	// confidence threshold, since a tiny numeric shift could change the count.
	parityThresholdMargin = 1e-3
)

type parityDetection struct {
	Class      string  `json:"class"`
	ClassID    int     `json:"class_id"`
	X1         float32 `json:"x1"`
	Y1         float32 `json:"y1"`
	X2         float32 `json:"x2"`
	Y2         float32 `json:"y2"`
	Confidence float32 `json:"confidence"`
}

type parityGolden struct {
	Confidence float32           `json:"confidence"`
	Detections []parityDetection `json:"detections"`
}

func TestDetectParity(t *testing.T) {
	lib := testRuntime(t)
	model := filepath.Join("testdata", "tiny_yolo.onnx")
	image := filepath.Join("testdata", "parity.png")
	goldenPath := filepath.Join("testdata", "parity_golden.json")

	s, err := OpenSession(lib, model, "cpu")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	names := s.ClassNames()
	wantNames := []string{"cat", "dog", "bird", "fish's tank"}
	if len(names) != len(wantNames) {
		t.Fatalf("class names = %v, want %v", names, wantNames)
	}
	for i := range wantNames {
		if names[i] != wantNames[i] {
			t.Fatalf("class %d = %q, want %q", i, names[i], wantNames[i])
		}
	}

	labels, err := s.PredictFile(image, parityConfidence)
	if err != nil {
		t.Fatal(err)
	}
	got := make([]parityDetection, len(labels))
	for i, l := range labels {
		got[i] = parityDetection{names[l.ClassID], l.ClassID, l.X1, l.Y1, l.X2, l.Y2, l.Confidence}
	}

	if os.Getenv("LL_UPDATE_GOLDEN") == "1" {
		checkThresholdMargin(t, s, image)
		const imgW, imgH, eps = 96, 60, 1e-3
		perClass := map[int]int{}
		for i, d := range got {
			perClass[d.ClassID]++
			if d.X2-d.X1 <= 0 || d.Y2-d.Y1 <= 0 || d.X1 <= eps || d.Y1 <= eps || d.X2 >= imgW-eps || d.Y2 >= imgH-eps {
				t.Fatalf("detection %d %+v is degenerate or touches the image bounds", i, d)
			}
		}
		multi := 0
		for _, n := range perClass {
			if n >= 2 {
				multi++
			}
		}
		if multi < 2 {
			t.Fatalf("golden needs >=2 classes with >=2 detections, got %v", perClass)
		}
		b, err := json.MarshalIndent(parityGolden{parityConfidence, got}, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(goldenPath, append(b, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Logf("wrote %s with %d detections", goldenPath, len(got))
		return
	}

	raw, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatal(err)
	}
	var want parityGolden
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	if len(want.Detections) == 0 {
		t.Fatal("golden has no detections; regenerate it")
	}
	if len(got) != len(want.Detections) {
		t.Fatalf("detection count = %d, want %d\ngot: %+v", len(got), len(want.Detections), got)
	}
	near := func(a, b float32, tol float64) bool { return math.Abs(float64(a)-float64(b)) <= tol }
	for i, w := range want.Detections {
		g := got[i]
		if g.ClassID != w.ClassID || g.Class != w.Class {
			t.Errorf("detection %d class = %d %q, want %d %q", i, g.ClassID, g.Class, w.ClassID, w.Class)
		}
		if !near(g.Confidence, w.Confidence, parityConfTol) {
			t.Errorf("detection %d confidence = %v, want %v (tol %g)", i, g.Confidence, w.Confidence, parityConfTol)
		}
		for name, p := range map[string][2]float32{"x1": {g.X1, w.X1}, "y1": {g.Y1, w.Y1}, "x2": {g.X2, w.X2}, "y2": {g.Y2, w.Y2}} {
			if !near(p[0], p[1], parityCoordTol) {
				t.Errorf("detection %d %s = %v, want %v (tol %g)", i, name, p[0], p[1], parityCoordTol)
			}
		}
	}
}

// checkThresholdMargin fails golden generation when any class score lies too
// close to the confidence threshold to be a stable cross-runtime fixture.
func checkThresholdMargin(t *testing.T, s *Session, image string) {
	t.Helper()
	w, h := s.InputSize()
	img, err := cache.DecodeImage(image)
	if err != nil {
		t.Fatal(err)
	}
	input, _, err := Preprocess(img, w, h)
	if err != nil {
		t.Fatal(err)
	}
	out, shape, err := s.Run(input)
	if err != nil {
		t.Fatal(err)
	}
	features, candidates := int(shape[1]), int(shape[2])
	// NMS must also be stable: nudging the IoU threshold must not change the count.
	_, tr, _ := Preprocess(img, w, h)
	base, _ := Decode(out, features, candidates, len(s.classNames), tr, parityConfidence, DefaultIoUThreshold)
	for _, d := range []float32{-0.02, 0.02} {
		alt, _ := Decode(out, features, candidates, len(s.classNames), tr, parityConfidence, DefaultIoUThreshold+d)
		if len(alt) != len(base) {
			t.Fatalf("NMS count changes (%d vs %d) with IoU threshold %+g; change the fixture seed", len(base), len(alt), d)
		}
	}
	for f := 4; f < features; f++ {
		for c := 0; c < candidates; c++ {
			if d := math.Abs(float64(out[f*candidates+c]) - parityConfidence); d < parityThresholdMargin {
				t.Fatalf("score %v (feature %d, candidate %d) is within %g of threshold; change the fixture seed", out[f*candidates+c], f, c, parityThresholdMargin)
			}
		}
	}
}
