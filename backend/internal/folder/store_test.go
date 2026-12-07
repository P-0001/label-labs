package folder

import (
	"os"
	"path/filepath"
	"testing"

	"labellabs-backend/internal/label"
)

func TestStoreCrashRecovery(t *testing.T) {
	dir := t.TempDir()
	touchImage(t, dir, "photo.jpg")
	journalPath := filepath.Join(t.TempDir(), "journal.jsonl")

	store, recovered, err := OpenStore(dir, journalPath, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(recovered) != 0 {
		t.Fatalf("fresh journal should recover nothing, got %v", recovered)
	}

	labels := []*label.Label{{Type: "bbox", ClassID: 0, X1: 10, Y1: 10, X2: 50, Y2: 50}}
	if _, err := store.WriteLabels("photo.jpg", labels, 640, 480); err != nil {
		t.Fatal(err)
	}

	// Simulate a crash: no Close()/MarkClean() call, journal file handle
	// just leaked (as it would be if the process died here).
	store.journal.f.Close()

	if !NeedsRecovery(journalPath) {
		t.Fatal("journal should report recovery needed after an unclean stop")
	}

	store2, recovered2, err := OpenStore(dir, journalPath, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(recovered2) != 1 {
		t.Fatalf("expected 1 recovered entry, got %d", len(recovered2))
	}
	if recovered2[0].Img != "photo.jpg" || len(recovered2[0].Labels) != 1 {
		t.Fatalf("unexpected recovered entry: %+v", recovered2[0])
	}

	// Clean shutdown: mark clean, reopen, expect no recovery needed.
	if err := store2.Close(); err != nil {
		t.Fatal(err)
	}
	if NeedsRecovery(journalPath) {
		t.Fatal("journal should report clean after a graceful Close")
	}
	store3, recovered3, err := OpenStore(dir, journalPath, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(recovered3) != 0 {
		t.Fatalf("expected nothing to recover after a clean shutdown, got %v", recovered3)
	}
	store3.Close()
}

func TestReplayJournalLastWriteWinsAndTolerantOfTornLine(t *testing.T) {
	dir := t.TempDir()
	journalPath := filepath.Join(dir, "journal.jsonl")
	lines := []byte(
		`{"ts":1,"img":"a.jpg","w":100,"h":100,"labels":[]}` + "\n" +
			`{"ts":2,"img":"b.jpg","w":100,"h":100,"labels":[{"type":"bbox","class_id":0,"x1":1,"y1":1,"x2":2,"y2":2}]}` + "\n" +
			`{"ts":3,"img":"a.jpg","w":200,"h":200,"labels":[{"type":"bbox","class_id":1,"x1":1,"y1":1,"x2":2,"y2":2}]}` + "\n" +
			`{"ts":4,"img":"c.jpg","w":50,"h":50` + // torn: no closing brace, no trailing newline
			"")
	if err := os.WriteFile(journalPath, lines, 0644); err != nil {
		t.Fatal(err)
	}

	entries, err := ReplayJournal(journalPath)
	if err != nil {
		t.Fatal(err)
	}
	byImg := map[string]JournalEntry{}
	for _, e := range entries {
		byImg[e.Img] = e
	}
	if _, ok := byImg["c.jpg"]; ok {
		t.Fatal("torn trailing line should have been dropped, not recovered")
	}
	if len(byImg) != 2 {
		t.Fatalf("expected 2 surviving images (a, b), got %d: %+v", len(byImg), byImg)
	}
	// a.jpg's last write (ts=3, w=200) should win over the first (ts=1, w=100).
	if byImg["a.jpg"].W != 200 {
		t.Fatalf("expected last-write-wins for a.jpg (w=200), got w=%v", byImg["a.jpg"].W)
	}
}

func TestStoreDeleteImageRemovesTxtAndMeta(t *testing.T) {
	dir := t.TempDir()
	touchImage(t, dir, "photo.jpg")
	journalPath := filepath.Join(t.TempDir(), "journal.jsonl")
	store, _, err := OpenStore(dir, journalPath, "")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	labels := []*label.Label{{Type: "bbox", ClassID: 0, X1: 1, Y1: 1, X2: 5, Y2: 5, AIGenerated: boolPtr(true), Confidence: floatPtr(0.5)}}
	store.WriteLabels("photo.jpg", labels, 100, 100)

	if err := store.DeleteImage("photo.jpg"); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"photo.jpg", "photo.txt"} {
		if _, err := os.Stat(filepath.Join(dir, p)); !os.IsNotExist(err) {
			t.Fatalf("%s should be deleted", p)
		}
	}
	if _, err := os.Stat(metaPathFor(dir, "photo.jpg")); !os.IsNotExist(err) {
		t.Fatal("meta file should be deleted")
	}
}

func TestStoreRejectsPathTraversalInAllMethods(t *testing.T) {
	dir := t.TempDir()
	journalPath := filepath.Join(t.TempDir(), "journal.jsonl")
	store, _, err := OpenStore(dir, journalPath, "")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	if _, err := store.ReadLabels("../secret.jpg", 100, 100); err == nil {
		t.Fatal("ReadLabels should reject traversal")
	}
	if _, err := store.WriteLabels("..\\secret.jpg", nil, 100, 100); err == nil {
		t.Fatal("WriteLabels should reject traversal")
	}
	if err := store.DeleteImage("a/b.jpg"); err == nil {
		t.Fatal("DeleteImage should reject traversal")
	}
}
