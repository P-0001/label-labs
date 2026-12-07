package folder

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"labellabs-backend/internal/label"
)

// touchImage creates a placeholder "image" file — Phase 3 never decodes
// image bytes, so an empty file with the right extension is a faithful
// stand-in for a real photo.
func touchImage(t *testing.T, dir, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("fake-image-bytes"), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestListImagesNaturalSort(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"img10.jpg", "img2.jpg", "img1.jpg", "notes.txt"} {
		touchImage(t, dir, n)
	}
	os.WriteFile(filepath.Join(dir, "img1.txt"), []byte("0 0.5 0.5 0.1 0.1\n"), 0644)
	// notes.txt isn't an image and shouldn't appear; img1.txt IS img1.jpg's
	// label file (same basename) and should be picked up as its labels,
	// not listed as its own entry.
	imgs, err := ListImages(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(imgs) != 3 {
		t.Fatalf("expected 3 images, got %d: %+v", len(imgs), imgs)
	}
	got := []string{imgs[0].Name, imgs[1].Name, imgs[2].Name}
	want := []string{"img1.jpg", "img2.jpg", "img10.jpg"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("natural sort order wrong: got %v want %v", got, want)
		}
	}
	if !imgs[0].HasTxt || imgs[0].LabelCount != 1 {
		t.Fatalf("img1.jpg should report has_txt+1 label from its label file, got %+v", imgs[0])
	}
}

func TestListImagesWithProgress(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"a.jpg", "b.jpg", "c.jpg"} {
		touchImage(t, dir, name)
	}
	var mu sync.Mutex
	var progress [][3]string
	_, err := listImages(dir, func(done, total int, current string) {
		mu.Lock()
		progress = append(progress, [3]string{strconv.Itoa(done), strconv.Itoa(total), current})
		mu.Unlock()
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(progress) != 4 || progress[0][0] != "0" || progress[0][1] != "3" {
		t.Fatalf("unexpected progress: %v", progress)
	}
	mu.Lock()
	last := progress[len(progress)-1]
	mu.Unlock()
	for i, event := range progress {
		if event[0] != strconv.Itoa(i) || event[1] != "3" {
			t.Fatalf("progress is not monotonic: %v", progress)
		}
	}
	if last[0] != "3" || last[1] != "3" {
		t.Fatalf("expected completion progress, got %v", last)
	}
	var empty [][2]int
	_, err = listImages(t.TempDir(), func(done, total int, _ string) {
		empty = append(empty, [2]int{done, total})
	})
	if err != nil || len(empty) != 1 || empty[0] != [2]int{0, 0} {
		t.Fatalf("expected empty-folder progress [[0 0]], got %v (err=%v)", empty, err)
	}
}

func TestListImagesScanIndexReusesAndInvalidates(t *testing.T) {
	dir, cache := t.TempDir(), t.TempDir()
	touchImage(t, dir, "keep.jpg")
	os.WriteFile(filepath.Join(dir, "keep.txt"), []byte("0 0.5 0.5 0.1 0.1\n"), 0644)
	touchImage(t, dir, "change.jpg")
	os.WriteFile(filepath.Join(dir, "change.txt"), []byte("0 0.5 0.5 0.1 0.1\n"), 0644)
	if _, err := listImages(dir, nil, cache); err != nil {
		t.Fatal(err)
	}

	path := scanIndexPath(dir, cache)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var records map[string]scanRecord
	if err := json.Unmarshal(data, &records); err != nil {
		t.Fatal(err)
	}
	record := records["keep.jpg"]
	record.Image = Image{Name: "keep.jpg", Path: "sentinel", HasTxt: true, LabelCount: 99}
	records["keep.jpg"] = record
	data, _ = json.Marshal(records)
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}
	imgs, err := listImages(dir, nil, cache)
	if err != nil {
		t.Fatal(err)
	}
	foundKeep := false
	for _, img := range imgs {
		if img.Name == "keep.jpg" {
			foundKeep = true
			if img.LabelCount != 99 || img.Path != filepath.Join(dir, "keep.jpg") {
				t.Fatalf("unchanged entry reread: %+v", img)
			}
		}
	}
	if !foundKeep {
		t.Fatal("keep.jpg missing")
	}

	if err := os.WriteFile(filepath.Join(dir, "change.txt"), []byte("1 0.5 0.5 0.1 0.1\n"), 0644); err != nil {
		t.Fatal(err)
	}
	imgs, err = listImages(dir, nil, cache)
	if err != nil {
		t.Fatal(err)
	}
	for _, img := range imgs {
		if img.Name == "change.jpg" && img.ClassIDs[0] != 1 {
			t.Fatalf("changed label file reused: %+v", img)
		}
	}
	if err := os.Remove(filepath.Join(dir, "keep.jpg")); err != nil {
		t.Fatal(err)
	}
	imgs, err = listImages(dir, nil, cache)
	if err != nil {
		t.Fatal(err)
	}
	for _, img := range imgs {
		if img.Name == "keep.jpg" {
			t.Fatal("deleted image remained in scan")
		}
	}
}

func TestListImagesScanIndexSkipsUnchangedRewrite(t *testing.T) {
	dir, cache := t.TempDir(), t.TempDir()
	touchImage(t, dir, "a.jpg")
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("0 0.5 0.5 0.1 0.1\n"), 0644)
	if _, err := listImages(dir, nil, cache); err != nil {
		t.Fatal(err)
	}
	path := scanIndexPath(dir, cache)
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, past, past); err != nil {
		t.Fatal(err)
	}
	if _, err := listImages(dir, nil, cache); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.ModTime().After(past.Add(time.Minute)) {
		t.Fatalf("unchanged folder rewrote the scan index: mtime %v", info.ModTime())
	}
}

func TestListImagesScanIndexCorruptRecovery(t *testing.T) {
	dir, cache := t.TempDir(), t.TempDir()
	touchImage(t, dir, "one.jpg")
	path := scanIndexPath(dir, cache)
	os.MkdirAll(filepath.Dir(path), 0755)
	if err := os.WriteFile(path, []byte("not json"), 0644); err != nil {
		t.Fatal(err)
	}
	imgs, err := listImages(dir, nil, cache)
	if err != nil || len(imgs) != 1 {
		t.Fatalf("corrupt cache recovery: %v %+v", err, imgs)
	}
}

func TestListImagesScanIndexSkipsUnreadableLabelFile(t *testing.T) {
	dir, cache := t.TempDir(), t.TempDir()
	touchImage(t, dir, "one.jpg")
	labelFile := filepath.Join(dir, "one.txt")
	if err := os.Mkdir(labelFile, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := listImages(dir, nil, cache); err == nil {
		t.Fatal("expected unreadable label file error")
	}
	data, err := os.ReadFile(scanIndexPath(dir, cache))
	if err != nil {
		t.Fatal(err)
	}
	var records map[string]scanRecord
	if err := json.Unmarshal(data, &records); err != nil {
		t.Fatal(err)
	}
	if _, ok := records["one.jpg"]; ok {
		t.Fatal("unreadable label file was cached")
	}
	if err := os.Remove(labelFile); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(labelFile, []byte("3 0.5 0.5 0.1 0.1\n"), 0644); err != nil {
		t.Fatal(err)
	}
	imgs, err := listImages(dir, nil, cache)
	if err != nil {
		t.Fatal(err)
	}
	if len(imgs) != 1 || !imgs[0].HasTxt || imgs[0].LabelCount != 1 || len(imgs[0].ClassIDs) != 1 || imgs[0].ClassIDs[0] != 3 {
		t.Fatalf("valid label file not discovered after recovery: %+v", imgs)
	}
}

func TestListImagesUnreadableLabelFileReturnsEveryImage(t *testing.T) {
	dir := t.TempDir()
	touchImage(t, dir, "one.jpg")
	touchImage(t, dir, "two.jpg")
	if err := os.Mkdir(filepath.Join(dir, "one.txt"), 0755); err != nil {
		t.Fatal(err)
	}

	imgs, err := listImages(dir, nil, t.TempDir())
	if err == nil {
		t.Fatal("expected unreadable label file error")
	}
	if len(imgs) != 2 || imgs[0].Name != "one.jpg" || imgs[1].Name != "two.jpg" || imgs[0].Path != filepath.Join(dir, "one.jpg") || imgs[1].Path != filepath.Join(dir, "two.jpg") || imgs[0].HasTxt || imgs[1].HasTxt || imgs[0].LabelCount != 0 || imgs[1].LabelCount != 0 || imgs[0].ClassIDs == nil || imgs[1].ClassIDs == nil || len(imgs[0].ClassIDs) != 0 || len(imgs[1].ClassIDs) != 0 {
		t.Fatalf("expected ordered complete image entries despite label file error, got %d: %+v", len(imgs), imgs)
	}
}

func TestListImagesCachedMissingLabelFileDoesNotMaskUnreadableLabelFile(t *testing.T) {
	dir := t.TempDir()
	cache := t.TempDir()
	touchImage(t, dir, "one.jpg")
	if _, err := listImages(dir, nil, cache); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "one.txt"), 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := listImages(dir, nil, cache); err == nil {
		t.Fatal("expected cached missing-label-file record not to mask unreadable label file")
	}
}

func TestListImagesMissingLabelFileDefaults(t *testing.T) {
	dir := t.TempDir()
	touchImage(t, dir, "one.jpg")

	imgs, err := ListImages(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(imgs) != 1 || imgs[0].HasTxt || imgs[0].LabelCount != 0 || imgs[0].ClassIDs == nil || len(imgs[0].ClassIDs) != 0 {
		t.Fatalf("missing label file defaults are wrong: %+v", imgs)
	}
	b, err := json.Marshal(imgs[0].ClassIDs)
	if err != nil || string(b) != "[]" {
		t.Fatalf("empty ClassIDs must marshal as [], got %q (err=%v)", b, err)
	}
}

func TestGenerateEmptyTxt(t *testing.T) {
	dir := t.TempDir()
	touchImage(t, dir, "a.jpg")
	touchImage(t, dir, "b.jpg")
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("0 0.5 0.5 0.1 0.1\n"), 0644)

	created, err := GenerateEmptyTxt(dir)
	if err != nil {
		t.Fatal(err)
	}
	if created != 1 {
		t.Fatalf("expected 1 created (b.txt), got %d", created)
	}
	if _, err := os.Stat(filepath.Join(dir, "b.txt")); err != nil {
		t.Fatal("b.txt should have been created")
	}
	content, _ := os.ReadFile(filepath.Join(dir, "a.txt"))
	if string(content) != "0 0.5 0.5 0.1 0.1\n" {
		t.Fatal("existing a.txt should not have been touched")
	}
}

func TestClassesRoundTrip(t *testing.T) {
	dir := t.TempDir()
	if got, err := loadClasses(dir); err != nil || len(got) != 0 {
		t.Fatalf("expected empty classes for a fresh folder, got %v %v", got, err)
	}
	in := []Class{{Name: "person", Color: "#ff0000"}, {Name: "car", Color: "#00ff00"}, {Name: "dog", Color: "#0000ff"}}
	if err := SaveClasses(dir, in); err != nil {
		t.Fatal(err)
	}
	got, err := loadClasses(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(in) {
		t.Fatalf("got %v want %v", got, in)
	}
	for i := range in {
		if got[i] != in[i] {
			t.Fatalf("got %v want %v", got, in)
		}
	}
}

func boolPtr(b bool) *bool        { return &b }
func floatPtr(f float64) *float64 { return &f }

func TestWriteReadLabelsPreservesAIBadge(t *testing.T) {
	dir := t.TempDir()
	touchImage(t, dir, "photo.jpg")

	// Coordinates deliberately avoid landing exactly on a fingerprint rounding
	// boundary (see TestFingerprintRoundTripBoundaryParity below for that case).
	labels := []*label.Label{
		{Type: "bbox", ClassID: 0, X1: 11, Y1: 13, X2: 97, Y2: 103, AIGenerated: boolPtr(true), Confidence: floatPtr(0.93)},
		{Type: "bbox", ClassID: 1, X1: 200, Y1: 200, X2: 250, Y2: 260}, // hand-drawn
	}
	n, err := WriteLabels(dir, "photo.jpg", labels, 640, 480)
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("expected 2 lines written, got %d", n)
	}

	// .ll_meta file should exist with exactly the AI-flagged entry.
	if _, err := os.Stat(filepath.Join(dir, metaDir, "photo.json")); err != nil {
		t.Fatal(".ll_meta/photo.json should exist")
	}

	got, err := ReadLabels(dir, "photo.jpg", 640, 480)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 labels back, got %d", len(got))
	}
	if got[0].AIGenerated == nil || !*got[0].AIGenerated {
		t.Fatal("expected AI badge restored on label 0")
	}
	if got[0].Confidence == nil || *got[0].Confidence != 0.93 {
		t.Fatalf("expected confidence 0.93 restored, got %+v", got[0].Confidence)
	}
	if got[1].AIGenerated != nil {
		t.Fatal("hand-drawn label should not have an AI badge")
	}
}

func TestClearAllLabels(t *testing.T) {
	dir := t.TempDir()
	touchImage(t, dir, "a.jpg")
	touchImage(t, dir, "b.jpg")
	labels := []*label.Label{{Type: "bbox", ClassID: 0, X1: 1, Y1: 1, X2: 5, Y2: 5, AIGenerated: boolPtr(true), Confidence: floatPtr(0.5)}}
	WriteLabels(dir, "a.jpg", labels, 100, 100)
	WriteLabels(dir, "b.jpg", labels, 100, 100)

	deleted, err := ClearAllLabels(dir)
	if err != nil {
		t.Fatal(err)
	}
	if deleted != 2 {
		t.Fatalf("expected 2 .txt files deleted, got %d", deleted)
	}
	if _, err := os.Stat(filepath.Join(dir, "a.txt")); !os.IsNotExist(err) {
		t.Fatal("a.txt should be gone")
	}
	if _, err := os.Stat(filepath.Join(dir, metaDir)); !os.IsNotExist(err) {
		t.Fatal(".ll_meta dir should be gone")
	}
	// Images themselves are never touched.
	if _, err := os.Stat(filepath.Join(dir, "a.jpg")); err != nil {
		t.Fatal("images must survive clearAll")
	}
}

func TestReindexClassInFolderDropsAndShifts(t *testing.T) {
	dir := t.TempDir()
	touchImage(t, dir, "a.jpg")
	// class 0, class 1 (to be deleted), class 2 (shifts to 1)
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte(
		"0 0.100000 0.100000 0.100000 0.100000\n"+
			"1 0.300000 0.300000 0.100000 0.100000\n"+
			"2 0.500000 0.500000 0.100000 0.100000\n"), 0644)

	changed, removed, total, err := ReindexClassInFolder(dir, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	if changed != 1 || removed != 1 || total != 1 {
		t.Fatalf("got changed=%d removed=%d total=%d", changed, removed, total)
	}
	content, _ := os.ReadFile(filepath.Join(dir, "a.txt"))
	want := "0 0.100000 0.100000 0.100000 0.100000\n1 0.500000 0.500000 0.100000 0.100000\n"
	if string(content) != want {
		t.Fatalf("got %q want %q", content, want)
	}
}

func TestReindexClassInFolderRemapsMeta(t *testing.T) {
	dir := t.TempDir()
	touchImage(t, dir, "photo.jpg")
	if err := os.WriteFile(filepath.Join(dir, "photo.txt"), []byte("2 0.5 0.5 0.4 0.4\n"), 0644); err != nil {
		t.Fatal(err)
	}
	conf := 0.87
	meta := []byte(`{"v":3,"labels":[{"i":0,"ai":true,"conf":0.87,"k":"2 0.300 0.300 0.400 0.400","kpts":[{"x":1,"y":2,"v":2}]}]}`)
	if err := os.MkdirAll(filepath.Join(dir, metaDir), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(metaPathFor(dir, "photo.jpg"), meta, 0644); err != nil {
		t.Fatal(err)
	}

	if _, _, _, err := ReindexClassInFolder(dir, 0, nil); err != nil {
		t.Fatal(err)
	}

	b, err := os.ReadFile(metaPathFor(dir, "photo.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	var got metaFile
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if got.V != metaVersion || len(got.Labels) != 1 {
		t.Fatalf("expected v3 metadata with one label, got %+v", got)
	}
	entry := got.Labels[0]
	if entry.I != 0 || !entry.AI || entry.Conf == nil || *entry.Conf != conf || entry.K != "1 0.300 0.300 0.400 0.400" || len(entry.Kpts) != 1 || entry.Kpts[0].X != 1 || entry.Kpts[0].Y != 2 || entry.Kpts[0].V != 2 {
		t.Fatalf("metadata was not preserved and remapped: %+v", entry)
	}
}

// TestFingerprintRoundTripBoundaryParity documents a pre-existing edge case
// in the JS original, verified identical here rather than "fixed": a box
// whose w/h lands exactly on a 3-decimal rounding boundary (e.g. h=0.1875)
// can lose its AI badge on the very next read, because LabelFingerprint is
// computed once at write time (from the in-memory box) and again at read
// time (from the box reparsed out of the 6-decimal .txt) — and those two
// float64 values round differently at the tie. Confirmed byte-for-byte
// against src/main/lib/labels.js/folder.js at the same coordinates
// during Phase 3 porting; not a regression to fix here.
func TestFingerprintRoundTripBoundaryParity(t *testing.T) {
	dir := t.TempDir()
	touchImage(t, dir, "photo.jpg")
	labels := []*label.Label{
		{Type: "bbox", ClassID: 0, X1: 10, Y1: 10, X2: 100, Y2: 100, AIGenerated: boolPtr(true), Confidence: floatPtr(0.93)},
	}
	WriteLabels(dir, "photo.jpg", labels, 640, 480)
	got, err := ReadLabels(dir, "photo.jpg", 640, 480)
	if err != nil {
		t.Fatal(err)
	}
	// AI flag survives via the index-match fallback (folder.js's documented
	// behavior for an edited/drifted box); confidence does not, since the
	// fingerprints no longer match exactly.
	if got[0].AIGenerated == nil || !*got[0].AIGenerated {
		t.Fatal("AI flag should still survive via index match")
	}
	if got[0].Confidence != nil {
		t.Fatal("expected confidence to be dropped at this exact rounding boundary (parity with JS, not a Go bug)")
	}
}

func TestValidateImageNameRejectsTraversal(t *testing.T) {
	for _, bad := range []string{"../x.jpg", "a/b.jpg", "a\\b.jpg", "a:b.jpg", "a\x00b.jpg", "", ".."} {
		if err := ValidateImageName(bad); err == nil {
			t.Errorf("expected %q to be rejected", bad)
		}
	}
	if err := ValidateImageName("photo.jpg"); err != nil {
		t.Errorf("valid name rejected: %v", err)
	}
}

// Both files are diffed byte-for-byte against the JS backend's output during
// cutover, so their JSON encoding is a contract, not a detail: JSON.stringify
// never escapes &/</>, classes.json is 2-space indented, .ll_meta is compact,
// and neither gets a trailing newline.
func TestJSONFilesMatchJSStringify(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.jpg"), []byte("x"), 0644)

	if err := SaveClasses(dir, []Class{{Name: "car & truck <b>", Color: "#fff"}}); err != nil {
		t.Fatal(err)
	}
	classes, err := os.ReadFile(filepath.Join(dir, "classes.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(classes), "car & truck <b>") {
		t.Fatalf("classes.json escaped HTML characters: %s", classes)
	}
	if !strings.Contains(string(classes), "\n  \"classes\"") || strings.HasSuffix(string(classes), "\n") {
		t.Fatalf("classes.json should be 2-space indented with no trailing newline: %q", classes)
	}

	conf, ai := 0.5, true
	labels := []*label.Label{{Type: "bbox", ClassID: 0, X1: 1, Y1: 2, X2: 3, Y2: 4, Confidence: &conf, AIGenerated: &ai}}
	if _, err := WriteLabels(dir, "a.jpg", labels, 100, 100); err != nil {
		t.Fatal(err)
	}
	meta, err := os.ReadFile(filepath.Join(dir, metaDir, "a.json"))
	if err != nil {
		t.Fatal(err)
	}
	// Spaces appear inside the fingerprint string; indentation never would.
	if strings.Contains(string(meta), "\n") || strings.Contains(string(meta), `": `) {
		t.Fatalf(".ll_meta must be compact JSON: %q", meta)
	}
}

func TestWriteLabelsPreservesBytesAndRemovesEmptyMeta(t *testing.T) {
	dir := t.TempDir()
	touchImage(t, dir, "a.jpg")
	conf, ai := 0.5, true
	labels := []*label.Label{{Type: "bbox", ClassID: 0, X1: 1, Y1: 2, X2: 3, Y2: 4, Confidence: &conf, AIGenerated: &ai}}
	if _, err := WriteLabels(dir, "a.jpg", labels, 100, 100); err != nil {
		t.Fatal(err)
	}

	txt, err := os.ReadFile(filepath.Join(dir, "a.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(txt) != "0 0.020000 0.030000 0.020000 0.020000\n" {
		t.Fatalf("unexpected .txt bytes: %q", txt)
	}
	meta, err := os.ReadFile(filepath.Join(dir, metaDir, "a.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(meta) != `{"v":3,"labels":[{"i":0,"ai":true,"conf":0.5,"k":"0 0.020 0.030 0.020 0.020"}]}` {
		t.Fatalf("unexpected .ll_meta bytes: %q", meta)
	}
	if _, err := WriteLabels(dir, "a.jpg", nil, 100, 100); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, metaDir, "a.json")); !os.IsNotExist(err) {
		t.Fatalf("empty labels should remove .ll_meta file, stat error=%v", err)
	}
}
