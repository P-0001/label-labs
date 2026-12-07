package export

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"labellabs-backend/internal/folder"
)

// makeSyntheticProject writes n placeholder images (i.jpg for i in [0,n)),
// with a .txt label on every other one so both labeled and background
// counts are exercised, plus a classes.json.
func makeSyntheticProject(t *testing.T, n int) string {
	t.Helper()
	dir := t.TempDir()
	for i := 0; i < n; i++ {
		name := "img" + itoa(i) + ".jpg"
		os.WriteFile(filepath.Join(dir, name), []byte("fake"), 0644)
		if i%2 == 0 {
			os.WriteFile(filepath.Join(dir, "img"+itoa(i)+".txt"), []byte("0 0.5 0.5 0.1 0.1\n"), 0644)
		}
	}
	folder.SaveClasses(dir, []folder.Class{{Name: "cat", Color: "#ff0000"}, {Name: "dog", Color: "#00ff00"}})
	return dir
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	digits := ""
	for i > 0 {
		digits = string(rune('0'+i%10)) + digits
		i /= 10
	}
	return digits
}

func TestPreviewCountsLabeledAndSplit(t *testing.T) {
	dir := makeSyntheticProject(t, 20) // 10 labeled, 10 background
	p, err := Preview(dir, 0.1, "")
	if err != nil {
		t.Fatal(err)
	}
	if p.Total != 20 || p.Labeled != 10 || p.Background != 10 {
		t.Fatalf("unexpected preview: %+v", p)
	}
	if p.Val != 2 || p.Train != 18 {
		t.Fatalf("expected 10%% split of 20 -> val=2 train=18, got %+v", p)
	}
}

func TestPreviewZeroRatioMeansNoVal(t *testing.T) {
	dir := makeSyntheticProject(t, 20)
	p, err := Preview(dir, 0, "")
	if err != nil {
		t.Fatal(err)
	}
	if p.Val != 0 || p.Train != 20 {
		t.Fatalf("expected all-train with ratio 0, got %+v", p)
	}
}

func TestExportRejectsInvalidValRatio(t *testing.T) {
	dir := makeSyntheticProject(t, 2)
	for _, ratio := range []float64{-0.1, 1.1, math.NaN(), math.Inf(1), math.Inf(-1)} {
		if _, err := Preview(dir, ratio, ""); err == nil {
			t.Errorf("Preview(%v) accepted invalid ratio", ratio)
		}
		if _, err := Run(dir, filepath.Join(t.TempDir(), "dataset"), ratio, "", nil); err == nil {
			t.Errorf("Run(%v) accepted invalid ratio", ratio)
		}
	}
}

func TestRunRejectsMalformedClassesBeforeWriting(t *testing.T) {
	dir := makeSyntheticProject(t, 2)
	if err := os.WriteFile(filepath.Join(dir, "classes.json"), []byte("{"), 0644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "dataset")
	if _, err := Run(dir, out, 0, "", nil); err == nil || !strings.Contains(err.Error(), "read classes.json") {
		t.Fatalf("expected malformed classes error, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(out, "train")); !os.IsNotExist(err) {
		t.Fatalf("malformed classes should not copy dataset, stat=%v", err)
	}
}

func TestRunRefusesStaleLabelsAndYAML(t *testing.T) {
	dir := makeSyntheticProject(t, 2)
	for _, setup := range []func(string) error{
		func(out string) error {
			if err := os.MkdirAll(filepath.Join(out, "labels", "train"), 0755); err != nil {
				return err
			}
			return os.WriteFile(filepath.Join(out, "labels", "train", "stale.txt"), []byte("stale"), 0644)
		},
		func(out string) error {
			if err := os.MkdirAll(out, 0755); err != nil {
				return err
			}
			return os.WriteFile(filepath.Join(out, "data.yaml"), []byte("stale"), 0644)
		},
	} {
		out := filepath.Join(t.TempDir(), "dataset")
		if err := setup(out); err != nil {
			t.Fatal(err)
		}
		if _, err := Run(dir, out, 0, "", nil); err == nil {
			t.Fatalf("expected stale destination rejection for %s", out)
		}
	}
}

func TestRunRejectsConcurrentSameDestination(t *testing.T) {
	dir := makeSyntheticProject(t, 20)
	out := filepath.Join(t.TempDir(), "dataset")
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	firstDone := make(chan error, 1)
	go func() {
		_, err := Run(dir, out, 0, "", func(p Progress) {
			if p.Phase == phaseCopying {
				once.Do(func() { close(started) })
				<-release
			}
		})
		firstDone <- err
	}()
	<-started
	if _, err := Run(dir, out, 0, "", nil); err == nil || !strings.Contains(err.Error(), "already running") {
		t.Fatalf("expected concurrent destination rejection, got %v", err)
	}
	close(release)
	if err := <-firstDone; err != nil {
		t.Fatalf("first export failed: %v", err)
	}
}

func TestRunRejectsConcurrentSymlinkDestination(t *testing.T) {
	if os.Getenv("GOOS") == "windows" {
		t.Skip("symlink permissions vary on Windows")
	}
	dir := makeSyntheticProject(t, 20)
	root := t.TempDir()
	realParent := filepath.Join(root, "real")
	aliasParent := filepath.Join(root, "alias")
	if err := os.Mkdir(realParent, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realParent, aliasParent); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(realParent, "dataset")
	aliasOut := filepath.Join(aliasParent, "dataset")
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	firstDone := make(chan error, 1)
	go func() {
		_, err := Run(dir, out, 0, "", func(p Progress) {
			if p.Phase == phaseCopying {
				once.Do(func() { close(started) })
				<-release
			}
		})
		firstDone <- err
	}()
	<-started
	if _, err := Run(dir, aliasOut, 0, "", nil); err == nil || !strings.Contains(err.Error(), "already running") {
		t.Fatalf("expected symlink destination rejection, got %v", err)
	}
	close(release)
	if err := <-firstDone; err != nil {
		t.Fatalf("first export failed: %v", err)
	}
}

func TestRunWritesLayoutAndDataYAML(t *testing.T) {
	dir := makeSyntheticProject(t, 20)
	out := t.TempDir()
	// t.TempDir() already exists and is empty — Run's "already holds a
	// dataset" guard should not trip on an empty destination.
	out = filepath.Join(out, "DataSet")

	result, err := Run(dir, out, 0.1, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	// The case-folded reservation key must never leak into what the user sees.
	if result.OutputPath != out {
		t.Fatalf("OutputPath = %q, want the caller's spelling %q", result.OutputPath, out)
	}
	if result.Total != 20 || result.Labeled != 10 || result.Background != 10 {
		t.Fatalf("unexpected result: %+v", result)
	}
	if result.TrainCount+result.ValCount != 20 {
		t.Fatalf("train+val should equal total: %+v", result)
	}
	if result.ValCount != 2 {
		t.Fatalf("expected val count 2, got %d", result.ValCount)
	}

	trainImgs, _ := os.ReadDir(filepath.Join(out, "images", "train"))
	trainLbls, _ := os.ReadDir(filepath.Join(out, "labels", "train"))
	if len(trainImgs) != result.TrainCount || len(trainLbls) != result.TrainCount {
		t.Fatalf("train dir counts mismatch: %d images, %d labels, want %d", len(trainImgs), len(trainLbls), result.TrainCount)
	}
	valImgs, _ := os.ReadDir(filepath.Join(out, "images", "val"))
	if len(valImgs) != result.ValCount {
		t.Fatalf("val dir count mismatch: %d, want %d", len(valImgs), result.ValCount)
	}

	yaml, err := os.ReadFile(filepath.Join(out, "data.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(yaml)
	if !strings.Contains(s, "train: images/train") || !strings.Contains(s, "val: images/val") {
		t.Fatalf("data.yaml missing expected split lines:\n%s", s)
	}
	if want := "path: " + yamlString(filepath.ToSlash(out)) + "\n"; !strings.Contains(s, want) {
		t.Fatalf("data.yaml missing absolute path line %q:\n%s", want, s)
	}
	if !strings.Contains(s, "nc: 2") || !strings.Contains(s, `names: ["cat","dog"]`) {
		t.Fatalf("data.yaml missing expected class lines:\n%s", s)
	}
}

func TestRunZeroValFallsBackToTrainInYAML(t *testing.T) {
	dir := makeSyntheticProject(t, 5)
	out := filepath.Join(t.TempDir(), "dataset")
	_, err := Run(dir, out, 0, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	yaml, _ := os.ReadFile(filepath.Join(out, "data.yaml"))
	s := string(yaml)
	if !strings.Contains(s, "val: images/train") {
		t.Fatalf("expected val to fall back to train/images with 0%% split:\n%s", s)
	}
	if _, err := os.Stat(filepath.Join(out, "val")); !os.IsNotExist(err) {
		t.Fatal("no val/ directory should be created for a 0% split")
	}
}

func TestRunRefusesToOverwriteExistingExport(t *testing.T) {
	dir := makeSyntheticProject(t, 5)
	out := filepath.Join(t.TempDir(), "dataset")
	if _, err := Run(dir, out, 0.2, "", nil); err != nil {
		t.Fatal(err)
	}
	// Exporting again into the same folder must refuse, not silently mix splits.
	if _, err := Run(dir, out, 0.2, "", nil); err == nil {
		t.Fatal("expected Run to refuse exporting on top of an existing dataset")
	}
}

func TestRunUpToNameLimitsScope(t *testing.T) {
	dir := makeSyntheticProject(t, 10)
	out := filepath.Join(t.TempDir(), "dataset")
	result, err := Run(dir, out, 0, "img4.jpg", nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.Total != 5 { // img0..img4 inclusive
		t.Fatalf("expected 5 images up to img4.jpg, got %d", result.Total)
	}
}

func TestRunProgressReportsCopyingAndYAMLPhases(t *testing.T) {
	dir := makeSyntheticProject(t, 5)
	out := filepath.Join(t.TempDir(), "dataset")
	var phases []string
	_, err := Run(dir, out, 0, "", func(p Progress) {
		if len(phases) == 0 || phases[len(phases)-1] != p.Phase {
			phases = append(phases, p.Phase)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(phases) == 0 || phases[0] != "listing" {
		t.Fatalf("expected listing phase first, got %v", phases)
	}
	if phases[len(phases)-1] != "writing_yaml" {
		t.Fatalf("expected writing_yaml phase last, got %v", phases)
	}
}
