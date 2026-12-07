package folder

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestReindexRejectsMalformedMetadataWithoutWriting(t *testing.T) {
	d := t.TempDir()
	touchImage(t, d, "bad.jpg")
	original := []byte("2 0.5 0.5 0.2 0.2\n")
	if err := os.WriteFile(filepath.Join(d, "bad.txt"), original, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(d, metaDir), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(metaPathFor(d, "bad.jpg"), []byte("{"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := ReindexClassInFolder(d, 1, nil); err == nil {
		t.Fatal("expected malformed metadata to fail the reindex")
	}
	got, _ := os.ReadFile(filepath.Join(d, "bad.txt"))
	if string(got) != string(original) {
		t.Fatal("txt was rewritten despite the staging failure")
	}
}

func TestReindexCommitFailureRollsBackEarlierAndCurrent(t *testing.T) {
	d := t.TempDir()
	for _, n := range []string{"a.jpg", "b.jpg"} {
		touchImage(t, d, n)
		if err := os.WriteFile(filepath.Join(d, n[:1]+".txt"), []byte("1 0.5 0.5 0.2 0.2\n2 0.2 0.2 0.1 0.1\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(d, metaDir), 0755); err != nil {
		t.Fatal(err)
	}
	meta := []byte(`{"v":3,"labels":[{"i":0,"ai":true}]}`)
	if err := os.WriteFile(metaPathFor(d, "a.jpg"), meta, 0644); err != nil {
		t.Fatal(err)
	}
	beforeA, _ := os.ReadFile(filepath.Join(d, "a.txt"))
	beforeB, _ := os.ReadFile(filepath.Join(d, "b.txt"))
	beforeMeta, _ := os.ReadFile(metaPathFor(d, "a.jpg"))
	calls := 0
	var callsMu sync.Mutex
	_, _, _, err := reindexClassInFolder(d, 1, nil, func(s reindexStage) error {
		callsMu.Lock()
		calls++
		fail := calls == 2
		callsMu.Unlock()
		if fail {
			return errors.New("injected commit failure")
		}
		return commitReindexStage(s)
	}, nil)
	if err == nil {
		t.Fatal("expected commit failure")
	}
	a, _ := os.ReadFile(filepath.Join(d, "a.txt"))
	b, _ := os.ReadFile(filepath.Join(d, "b.txt"))
	if string(a) != string(beforeA) || string(b) != string(beforeB) {
		t.Fatal("label files were not restored")
	}
	gotMeta, _ := os.ReadFile(metaPathFor(d, "a.jpg"))
	if string(gotMeta) != string(beforeMeta) {
		t.Fatal("metadata was not restored")
	}
	if _, err := os.Stat(metaPathFor(d, "b.jpg")); !os.IsNotExist(err) {
		t.Fatalf("rollback left metadata for an image that had none: %v", err)
	}
}

func TestReindexRollbackFailureKeepsRecoveryBackup(t *testing.T) {
	d := t.TempDir()
	if err := SaveClasses(d, []Class{{Name: "person", Color: "#fff"}}); err != nil {
		t.Fatal(err)
	}
	touchImage(t, d, "a.jpg")
	oldTxt := []byte("2 0.5 0.5 0.2 0.2\n")
	if err := os.WriteFile(filepath.Join(d, "a.txt"), oldTxt, 0644); err != nil {
		t.Fatal(err)
	}
	oldMeta := []byte(`{"v":3,"labels":[{"i":0,"ai":true}]}`)
	if err := os.MkdirAll(filepath.Join(d, metaDir), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(metaPathFor(d, "a.jpg"), oldMeta, 0644); err != nil {
		t.Fatal(err)
	}
	var committed reindexStage
	_, _, _, err := reindexClassInFolder(d, 1, nil, func(s reindexStage) error {
		committed = s
		if err := commitReindexStage(s); err != nil {
			return err
		}
		if err := os.Remove(s.txt); err != nil {
			return err
		}
		if err := os.Mkdir(s.txt, 0755); err != nil {
			return err
		}
		return errors.New("injected post-commit failure")
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "recovery backup:") {
		t.Fatalf("expected recovery backup error, got %v", err)
	}
	marker := "recovery backup:"
	backup := strings.TrimSpace(strings.SplitN(err.Error(), marker, 2)[1])
	backup = strings.Fields(backup)[0]
	backup = strings.TrimSuffix(backup, ":")
	data, readErr := os.ReadFile(filepath.Join(backup, "backup.json"))
	if readErr != nil {
		t.Fatalf("backup unavailable: %v", readErr)
	}
	var got reindexBackup
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if got.Folder != d || len(got.Files) != 3 {
		t.Fatalf("unexpected backup: %+v", got)
	}
	for _, f := range got.Files {
		if f.Path == filepath.Base(committed.txt) && (!f.Exists || string(f.Bytes) != string(oldTxt)) {
			t.Fatalf("txt backup mismatch: %+v", f)
		}
		if f.Path == filepath.Join(metaDir, "a.json") && (!f.Exists || string(f.Bytes) != string(oldMeta)) {
			t.Fatalf("meta backup mismatch: %+v", f)
		}
		if f.Path == classesName && (!f.Exists || !strings.Contains(string(f.Bytes), "person")) {
			t.Fatalf("classes backup mismatch: %+v", f)
		}
	}
	_ = os.RemoveAll(backup)
}

func TestReindexProgressIncludesUnchangedAndIsSerialized(t *testing.T) {
	d := t.TempDir()
	for _, name := range []string{"changed.jpg", "same.jpg", "empty.jpg"} {
		touchImage(t, d, name)
	}
	if err := os.WriteFile(filepath.Join(d, "changed.txt"), []byte("2 0.5 0.5 0.2 0.2\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d, "same.txt"), []byte("1 0.5 0.5 0.2 0.2\n"), 0644); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	last, concurrent, count := 0, 0, 0
	_, _, total, err := ReindexClassInFolder(d, 1, func(done, gotTotal int, _ string) {
		mu.Lock()
		defer mu.Unlock()
		if gotTotal != 3 || done <= last {
			t.Errorf("non-monotonic progress: %d after %d (total %d)", done, last, gotTotal)
		}
		last, count = done, count+1
		if concurrent != 0 {
			t.Errorf("concurrent callback")
		}
		concurrent++
		concurrent--
	})
	if err != nil || total != 3 {
		t.Fatalf("reindex: total=%d err=%v", total, err)
	}
	if count != 3 || last != 3 {
		t.Fatalf("progress count=%d last=%d", count, last)
	}
}

func TestReindexBackupIsRemovedAfterSuccess(t *testing.T) {
	d := t.TempDir()
	if err := SaveClasses(d, []Class{{Name: "person", Color: "#fff"}, {Name: "car", Color: "#000"}}); err != nil {
		t.Fatal(err)
	}
	touchImage(t, d, "a.jpg")
	if err := os.WriteFile(filepath.Join(d, "a.txt"), []byte("1 0.5 0.5 0.2 0.2\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := reindexClassInFolder(d, 0, nil, commitReindexStage, func() error { return SaveClasses(d, []Class{{Name: "car", Color: "#000"}}) }); err != nil {
		t.Fatal(err)
	}
	if backup := pendingReindexBackup(d); backup != "" {
		t.Fatalf("backup retained after success: %s", backup)
	}
}

func TestOpenStoreSurfacesPendingClassRecoveryBackup(t *testing.T) {
	d := t.TempDir()
	recovery := filepath.Join(d, ".ll_recovery", "class-delete-crashed")
	if err := os.MkdirAll(recovery, 0700); err != nil {
		t.Fatal(err)
	}
	if _, _, err := OpenStore(d, filepath.Join(t.TempDir(), "journal.jsonl"), ""); err == nil || !strings.Contains(err.Error(), recovery) {
		t.Fatalf("open error = %v, want pending backup %s", err, recovery)
	}
}
