package export

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"labellabs-backend/internal/folder"
)

func writeExportImage(t *testing.T, dir, name string) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 400, 200))
	img.Set(100, 100, color.NRGBA{R: 200, G: 100, A: 255})
	var buf bytes.Buffer
	var err error
	if strings.HasSuffix(name, ".jpg") {
		err = jpeg.Encode(&buf, img, nil)
	} else {
		err = png.Encode(&buf, img)
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), buf.Bytes(), 0644); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestExportImageConversionResizeAndSourcePreservation(t *testing.T) {
	for _, format := range []string{"jpeg", "png"} {
		t.Run(format, func(t *testing.T) {
			src := makeSyntheticProject(t, 0)
			original := writeExportImage(t, src, "frame.png")
			label := []byte("0 0.5 0.5 0.25 0.5\n")
			if err := os.WriteFile(filepath.Join(src, "frame.txt"), label, 0644); err != nil {
				t.Fatal(err)
			}
			dst := filepath.Join(t.TempDir(), "dataset")
			_, err := Run(src, dst, 0, "", nil, Options{ImageFormat: format, JPEGQuality: 75, MaxDimension: 100})
			if err != nil {
				t.Fatal(err)
			}
			ext := ".png"
			if format == "jpeg" {
				ext = ".jpg"
			}
			f, err := os.Open(filepath.Join(dst, "images", "train", "frame"+ext))
			if err != nil {
				t.Fatal(err)
			}
			decoded, kind, err := image.Decode(f)
			_ = f.Close()
			if err != nil || kind != format || decoded.Bounds().Dx() != 100 || decoded.Bounds().Dy() != 50 {
				t.Fatalf("unexpected converted image: kind=%s err=%v image=%v", kind, err, decoded)
			}
			gotLabel, _ := os.ReadFile(filepath.Join(dst, "labels", "train", "frame.txt"))
			if !bytes.Equal(gotLabel, label) {
				t.Fatalf("normalized labels changed: %q", gotLabel)
			}
			gotSource, _ := os.ReadFile(filepath.Join(src, "frame.png"))
			if !bytes.Equal(gotSource, original) {
				t.Fatal("source image was modified")
			}
		})
	}
}

func TestExportNeverUpscalesImages(t *testing.T) {
	src := makeSyntheticProject(t, 0)
	writeExportImage(t, src, "frame.png")
	dst := t.TempDir()
	if _, err := Run(src, dst, 0, "", nil, Options{ImageFormat: "png", MaxDimension: 640}); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(filepath.Join(dst, "images", "train", "frame.png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	config, err := png.DecodeConfig(f)
	if err != nil || config.Width != 400 || config.Height != 200 {
		t.Fatalf("unexpected image size: %+v %v", config, err)
	}
	if _, err := os.Stat(filepath.Join(src, "frame.txt")); !os.IsNotExist(err) {
		t.Fatal("export generated a source label")
	}
}

func TestExportConversionResolvesSharedStems(t *testing.T) {
	src := makeSyntheticProject(t, 0)
	for _, name := range []string{"frame.jpg", "frame.png", "frame_2.png"} {
		writeExportImage(t, src, name)
	}
	dst := t.TempDir()
	result, err := Run(src, dst, 0, "", nil, Options{ImageFormat: "jpeg"})
	if err != nil {
		t.Fatal(err)
	}
	images, _ := os.ReadDir(filepath.Join(dst, "images", "train"))
	labels, _ := os.ReadDir(filepath.Join(dst, "labels", "train"))
	if result.Total != 3 || len(images) != 3 || len(labels) != 3 {
		t.Fatalf("collision lost data: %+v images=%d labels=%d", result, len(images), len(labels))
	}
	for _, img := range images {
		if _, err := os.Stat(filepath.Join(dst, "labels", "train", strings.TrimSuffix(img.Name(), ".jpg")+".txt")); err != nil {
			t.Fatal(err)
		}
	}
}

func TestExportOptionsRejectInvalidValuesBeforeWriting(t *testing.T) {
	src := makeSyntheticProject(t, 10)
	for _, opts := range []Options{
		{ImageFormat: "webp"}, {JPEGQuality: -1}, {JPEGQuality: 101},
		{MaxDimension: -1}, {ImageFormat: "png", MaxDimension: 16385},
		{ImageFormat: "original", MaxDimension: 640},
		{TestRatio: -0.1}, {TestRatio: math.NaN()}, {TestRatio: math.Inf(1)}, {TestRatio: 0.9},
	} {
		dst := filepath.Join(t.TempDir(), "dataset")
		if _, err := Preview(src, 0.1, "", opts); err == nil {
			t.Fatalf("preview accepted %+v", opts)
		}
		if _, err := Run(src, dst, 0.1, "", nil, opts); err == nil {
			t.Fatalf("run accepted %+v", opts)
		}
		if _, err := os.Stat(dst); !os.IsNotExist(err) {
			t.Fatal("invalid options wrote output")
		}
	}
}

func TestPreviewDistinguishesViewedAndUntouchedImages(t *testing.T) {
	src := makeSyntheticProject(t, 10)
	if err := os.WriteFile(filepath.Join(src, "img1.txt"), nil, 0644); err != nil {
		t.Fatal(err)
	}
	p, err := Preview(src, 0, "", Options{ExcludeUnlabeled: true})
	if err != nil {
		t.Fatal(err)
	}
	if p.Total != 6 || p.Labeled != 5 || p.Background != 1 || p.Excluded != 4 {
		t.Fatalf("unexpected preview: %+v", p)
	}
	dst := t.TempDir()
	r, err := Run(src, dst, 0, "", nil, Options{ExcludeUnlabeled: true})
	if err != nil || r.Total != p.Total {
		t.Fatalf("preview and run disagree: %+v %v", r, err)
	}
}

func TestExportTestSplitAndSeedAreDeterministic(t *testing.T) {
	src := makeSyntheticProject(t, 30)
	partition := func(seed uint32) map[string][]string {
		dst := t.TempDir()
		opts := Options{TestRatio: 0.2, Seed: &seed}
		p, err := Preview(src, 0.2, "", opts)
		if err != nil {
			t.Fatal(err)
		}
		r, err := Run(src, dst, 0.2, "", nil, opts)
		if err != nil {
			t.Fatal(err)
		}
		if r.TrainCount != 18 || r.ValCount != 6 || r.TestCount != 6 || p.Train != r.TrainCount || p.Test != r.TestCount {
			t.Fatalf("split mismatch: preview=%+v result=%+v", p, r)
		}
		parts := make(map[string][]string)
		for _, split := range []string{"train", "val", "test"} {
			entries, _ := os.ReadDir(filepath.Join(dst, "images", split))
			for _, entry := range entries {
				parts[split] = append(parts[split], entry.Name())
			}
			sort.Strings(parts[split])
		}
		yaml, _ := os.ReadFile(filepath.Join(dst, "data.yaml"))
		if !strings.Contains(string(yaml), "test: images/test") {
			t.Fatalf("missing test split: %s", yaml)
		}
		return parts
	}
	first := partition(42)
	if !reflect.DeepEqual(first, partition(42)) {
		t.Fatal("same seed changed the split")
	}
	if reflect.DeepEqual(first, partition(0)) {
		t.Fatal("custom zero seed was ignored")
	}
}

func TestPoseExportWritesKeypointShapeAndSafeClassNames(t *testing.T) {
	src := makeSyntheticProject(t, 1)
	classes := []folder.Class{{Name: "person's \"head\"", Color: "#ffffff"}}
	if err := folder.SaveClasses(src, classes); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "img0.txt"), []byte("0 0.5 0.5 0.2 0.2 0.4 0.4 2 0.6 0.6 1\n"), 0644); err != nil {
		t.Fatal(err)
	}
	dst := t.TempDir()
	if _, err := Run(src, dst, 0, "", nil); err != nil {
		t.Fatal(err)
	}
	yaml, _ := os.ReadFile(filepath.Join(dst, "data.yaml"))
	if !strings.Contains(string(yaml), "kpt_shape: [2, 3]") || !strings.Contains(string(yaml), `names: ["person's \"head\""]`) {
		t.Fatalf("invalid pose YAML: %s", yaml)
	}
}

func readLabel(t *testing.T, dir, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "labels", "train", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestMixedKeypointCountsArePaddedInExportOnly(t *testing.T) {
	src := makeSyntheticProject(t, 3)
	files := map[string]string{
		"img0.txt": "0 0.5 0.5 0.2 0.2 0.4 0.4 2 0.6 0.6 1\n",
		"img1.txt": "0 0.5 0.5 0.2 0.2 0.4 0.4 2\n0 0.1 0.1 0.1 0.1\n",
		"img2.txt": "0 0.5 0.5 0.2 0.2\r\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(src, name), []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	p, err := Preview(src, 0, "")
	if err != nil || p.Keypoints != 2 || p.Warning != "" {
		t.Fatalf("preview = %+v err=%v", p, err)
	}
	dst := filepath.Join(t.TempDir(), "dataset")
	if _, err := Run(src, dst, 0, "", nil); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"img0.txt": files["img0.txt"],
		"img1.txt": "0 0.5 0.5 0.2 0.2 0.4 0.4 2 0 0 0\n0 0.1 0.1 0.1 0.1 0 0 0 0 0 0\n",
		"img2.txt": "0 0.5 0.5 0.2 0.2 0 0 0 0 0 0\r\n",
	}
	for name, body := range want {
		if got := readLabel(t, dst, name); got != body {
			t.Fatalf("%s = %q, want %q", name, got, body)
		}
	}
	yaml, _ := os.ReadFile(filepath.Join(dst, "data.yaml"))
	if !strings.Contains(string(yaml), "kpt_shape: [2, 3]") {
		t.Fatalf("missing kpt_shape: %s", yaml)
	}
	for name, body := range files {
		if got, _ := os.ReadFile(filepath.Join(src, name)); string(got) != body {
			t.Fatalf("source label %s was modified", name)
		}
	}
}

func TestZeroKeypointPoseRowIsPaddedAlongsideRealPose(t *testing.T) {
	src := makeSyntheticProject(t, 2)
	os.WriteFile(filepath.Join(src, "img0.txt"), []byte("0 0.5 0.5 0.2 0.2 0.4 0.4 2\n"), 0644)
	os.WriteFile(filepath.Join(src, "img1.txt"), []byte("0 0.5 0.5 0.2 0.2\n"), 0644)
	dst := filepath.Join(t.TempDir(), "dataset")
	if _, err := Run(src, dst, 0, "", nil); err != nil {
		t.Fatal(err)
	}
	if got := readLabel(t, dst, "img1.txt"); got != "0 0.5 0.5 0.2 0.2 0 0 0\n" {
		t.Fatalf("zero-keypoint row = %q", got)
	}
}

func TestUnrecognisedLabelShapesExportUnchangedWithoutKptShape(t *testing.T) {
	for name, body := range map[string]string{
		"two-dim keypoints": "0 0.5 0.5 0.2 0.2 0.4 0.4 0.6 0.6\n",
		"polygon":           "0 0.1 0.1 0.5 0.1 0.5 0.5 0.1 0.5\n",
		"pose and polygon":  "0 0.5 0.5 0.2 0.2 0.4 0.4 2\n0 0.1 0.1 0.5 0.1 0.5 0.5 0.1 0.5\n",
	} {
		t.Run(name, func(t *testing.T) {
			src := makeSyntheticProject(t, 1)
			os.WriteFile(filepath.Join(src, "img0.txt"), []byte(body), 0644)
			p, err := Preview(src, 0, "")
			if err != nil || p.Keypoints != 0 || p.Warning == "" {
				t.Fatalf("preview = %+v err=%v", p, err)
			}
			dst := filepath.Join(t.TempDir(), "dataset")
			if _, err := Run(src, dst, 0, "", nil); err != nil {
				t.Fatal(err)
			}
			if got := readLabel(t, dst, "img0.txt"); got != body {
				t.Fatalf("label changed: %q", got)
			}
			yaml, _ := os.ReadFile(filepath.Join(dst, "data.yaml"))
			if strings.Contains(string(yaml), "kpt_shape") {
				t.Fatalf("unexpected kpt_shape: %s", yaml)
			}
		})
	}
}

func TestDetectionLabelsStayUnchangedWithoutWarning(t *testing.T) {
	src := makeSyntheticProject(t, 1)
	p, err := Preview(src, 0, "")
	if err != nil || p.Keypoints != 0 || p.Warning != "" {
		t.Fatalf("preview = %+v err=%v", p, err)
	}
	dst := filepath.Join(t.TempDir(), "dataset")
	if _, err := Run(src, dst, 0, "", nil); err != nil {
		t.Fatal(err)
	}
	if got := readLabel(t, dst, "img0.txt"); got != "0 0.5 0.5 0.1 0.1\n" {
		t.Fatalf("label changed: %q", got)
	}
}

func TestSplitCountsAlwaysLeaveTrainingImage(t *testing.T) {
	for _, c := range []struct {
		total             int
		val, test         float64
		wantVal, wantTest int
	}{
		{1, 0.1, 0, 0, 0},
		{1, 0.1, 0.1, 0, 0},
		{2, 0.1, 0.1, 1, 0},
		{3, 0.1, 0.1, 1, 1},
		{20, 0.1, 0.1, 2, 2},
		{0, 0.1, 0.1, 0, 0},
	} {
		val, test := splitCounts(c.total, c.val, c.test)
		if val != c.wantVal || test != c.wantTest {
			t.Fatalf("splitCounts(%d, %v, %v) = %d, %d; want %d, %d", c.total, c.val, c.test, val, test, c.wantVal, c.wantTest)
		}
	}
}

func TestTinyFoldersExportAndPreviewMatch(t *testing.T) {
	src := makeSyntheticProject(t, 2)
	opts := Options{TestRatio: 0.1}
	p, err := Preview(src, 0.1, "", opts)
	if err != nil || p.Train != 1 || p.Val != 1 || p.Test != 0 {
		t.Fatalf("preview = %+v err=%v", p, err)
	}
	r, err := Run(src, filepath.Join(t.TempDir(), "dataset"), 0.1, "", nil, opts)
	if err != nil || r.TrainCount != 1 || r.ValCount != 1 || r.TestCount != 0 {
		t.Fatalf("run = %+v err=%v", r, err)
	}
}

// exifOrientationJPEG encodes a 64x32 image whose top-left 16x16 block is red,
// then injects an Exif APP1 segment carrying the given orientation.
func exifOrientationJPEG(t *testing.T, path string, orientation uint16) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 64, 32))
	draw.Draw(img, img.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(0, 0, 16, 16), image.NewUniform(color.RGBA{R: 255, A: 255}), image.Point{}, draw.Src)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 100}); err != nil {
		t.Fatal(err)
	}
	tiff := []byte{'M', 'M', 0, 42, 0, 0, 0, 8, 0, 1, 0x01, 0x12, 0, 3, 0, 0, 0, 1, byte(orientation >> 8), byte(orientation), 0, 0, 0, 0, 0, 0}
	payload := append([]byte("Exif\x00\x00"), tiff...)
	seg := append([]byte{0xFF, 0xE1, byte((len(payload) + 2) >> 8), byte(len(payload) + 2)}, payload...)
	data := append(append(append([]byte{}, buf.Bytes()[:2]...), seg...), buf.Bytes()[2:]...)
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}
}

func isRed(c color.Color) bool {
	r, g, b, _ := c.RGBA()
	return r>>8 > 200 && g>>8 < 80 && b>>8 < 80
}

func TestExportAppliesEXIFOrientation(t *testing.T) {
	for _, format := range []string{"png", "jpeg"} {
		for _, c := range []struct {
			orientation uint16
			w, h        int
			red         image.Point // a point inside the red block after orienting
		}{
			{1, 64, 32, image.Pt(8, 8)},
			{2, 64, 32, image.Pt(56, 8)},
			{3, 64, 32, image.Pt(56, 24)},
			{4, 64, 32, image.Pt(8, 24)},
			{5, 32, 64, image.Pt(8, 8)},
			{6, 32, 64, image.Pt(24, 8)},
			{7, 32, 64, image.Pt(24, 56)},
			{8, 32, 64, image.Pt(8, 56)},
		} {
			dir := t.TempDir()
			src := filepath.Join(dir, "in.jpg")
			exifOrientationJPEG(t, src, c.orientation)
			dst := filepath.Join(dir, "out."+format)
			if err := exportImage(src, dst, Options{ImageFormat: format, JPEGQuality: 100}); err != nil {
				t.Fatal(err)
			}
			f, _ := os.Open(dst)
			out, _, err := image.Decode(f)
			f.Close()
			if err != nil {
				t.Fatal(err)
			}
			if out.Bounds().Dx() != c.w || out.Bounds().Dy() != c.h {
				t.Fatalf("%s o=%d size %v, want %dx%d", format, c.orientation, out.Bounds(), c.w, c.h)
			}
			if !isRed(out.At(c.red.X, c.red.Y)) {
				t.Fatalf("%s o=%d: red block not at %v", format, c.orientation, c.red)
			}
			if isRed(out.At(c.w-c.red.X-1, c.h-c.red.Y-1)) {
				t.Fatalf("%s o=%d: red block also at the opposite corner", format, c.orientation)
			}
		}
	}
}

func TestExportMaxDimensionUsesOrientedSize(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "in.jpg")
	exifOrientationJPEG(t, src, 6)
	dst := filepath.Join(dir, "out.png")
	if err := exportImage(src, dst, Options{ImageFormat: "png", MaxDimension: 32}); err != nil {
		t.Fatal(err)
	}
	f, _ := os.Open(dst)
	cfg, _, err := image.DecodeConfig(f)
	f.Close()
	if err != nil || cfg.Width != 16 || cfg.Height != 32 {
		t.Fatalf("cfg = %+v err=%v, want 16x32", cfg, err)
	}
}

func TestExportRefusesLegacyDestinationWithoutOverwriting(t *testing.T) {
	src := makeSyntheticProject(t, 2)
	dst := t.TempDir()
	legacy := filepath.Join(dst, "train", "labels")
	if err := os.MkdirAll(legacy, 0755); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(legacy, "stale.txt")
	if err := os.WriteFile(stale, []byte("keep"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := Run(src, dst, 0, "", nil); err == nil {
		t.Fatal("accepted a legacy destination")
	}
	data, _ := os.ReadFile(stale)
	if string(data) != "keep" {
		t.Fatal("legacy files were modified")
	}
}
