package infer

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestEpContextKeyStableAndSensitive(t *testing.T) {
	base := epContextKey("m", "ep", "1", "ort")
	if base != epContextKey("m", "ep", "1", "ort") {
		t.Fatal("key not stable")
	}
	for i, k := range []string{
		epContextKey("m2", "ep", "1", "ort"),
		epContextKey("m", "ep2", "1", "ort"),
		epContextKey("m", "ep", "2", "ort"),
		epContextKey("m", "ep", "1", "ort2"),
		epContextKey("m", "e", "p1", "ort"), // field boundaries matter
	} {
		if k == base {
			t.Errorf("input %d did not change the key", i)
		}
	}
	if len(base) != 24 {
		t.Errorf("key %q length %d", base, len(base))
	}
}

func testMeta(sha, ver string) epContextMeta {
	return epContextMeta{ClassNames: []string{"a", "b"}, EP: "ep", EPVersion: ver, ORTVersion: "ort", ModelSHA256: sha}
}

func stageEntry(t *testing.T, root, content string) string {
	t.Helper()
	stage, err := newEpContextStage(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stage, epContextModelFile), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return stage
}

func TestEpContextInstallAndLookup(t *testing.T) {
	root := filepath.Join(t.TempDir(), "epcontext")
	meta := testMeta("sha", "1")
	key := epContextKey("sha", "ep", "1", "ort")
	if _, _, hit, err := lookupEpContext(root, key, meta); hit || err != nil {
		t.Fatalf("empty cache: hit=%v err=%v", hit, err)
	}
	stage := stageEntry(t, root, "ctx")
	if err := installEpContext(root, key, stage, meta); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stage); !os.IsNotExist(err) {
		t.Fatal("stage dir still present after install")
	}
	path, got, hit, err := lookupEpContext(root, key, meta)
	if !hit || err != nil || path != filepath.Join(root, key, epContextModelFile) {
		t.Fatalf("lookup: %q hit=%v err=%v", path, hit, err)
	}
	if !reflect.DeepEqual(got.ClassNames, meta.ClassNames) {
		t.Fatalf("class names %v", got.ClassNames)
	}
}

func TestEpContextInstallRejectsEmptyModel(t *testing.T) {
	root := t.TempDir()
	stage := stageEntry(t, root, "")
	if err := installEpContext(root, "k", stage, testMeta("sha", "1")); err == nil {
		t.Fatal("empty model installed")
	}
	if _, err := os.Stat(filepath.Join(root, "k")); !os.IsNotExist(err) {
		t.Fatal("entry created for empty model")
	}
}

func TestEpContextMismatchAndCorruptMetaMiss(t *testing.T) {
	root := t.TempDir()
	meta := testMeta("sha", "1")
	key := epContextKey("sha", "ep", "1", "ort")
	if err := installEpContext(root, key, stageEntry(t, root, "ctx"), meta); err != nil {
		t.Fatal(err)
	}
	if _, _, hit, err := lookupEpContext(root, key, testMeta("sha", "2")); hit || err == nil {
		t.Fatalf("mismatch: hit=%v err=%v", hit, err)
	}
	meta1 := filepath.Join(root, key, epContextMetaFile)
	if err := os.WriteFile(meta1, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, hit, err := lookupEpContext(root, key, meta); hit || err == nil {
		t.Fatalf("corrupt: hit=%v err=%v", hit, err)
	}
	if err := os.RemoveAll(filepath.Join(root, key)); err != nil {
		t.Fatal(err)
	}
	if _, _, hit, err := lookupEpContext(root, key, meta); hit || err != nil {
		t.Fatalf("after removal: hit=%v err=%v", hit, err)
	}
}

func TestEpContextInstallPrunesOtherVersionsOfSameModel(t *testing.T) {
	root := t.TempDir()
	oldKey := epContextKey("sha", "ep", "1", "ort")
	otherKey := epContextKey("other", "ep", "1", "ort")
	newKey := epContextKey("sha", "ep", "2", "ort")
	for key, m := range map[string]epContextMeta{oldKey: testMeta("sha", "1"), otherKey: testMeta("other", "1")} {
		if err := installEpContext(root, key, stageEntry(t, root, "ctx"), m); err != nil {
			t.Fatal(err)
		}
	}
	if err := installEpContext(root, newKey, stageEntry(t, root, "ctx2"), testMeta("sha", "2")); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]bool{oldKey: false, otherKey: true, newKey: true} {
		_, err := os.Stat(filepath.Join(root, key))
		if (err == nil) != want {
			t.Errorf("entry %s present=%v want %v", key, err == nil, want)
		}
	}
}

func TestEpContextReinstallReplacesEntry(t *testing.T) {
	root := t.TempDir()
	meta := testMeta("sha", "1")
	key := epContextKey("sha", "ep", "1", "ort")
	for _, content := range []string{"one", "two"} {
		if err := installEpContext(root, key, stageEntry(t, root, content), meta); err != nil {
			t.Fatal(err)
		}
	}
	b, _ := os.ReadFile(filepath.Join(root, key, epContextModelFile))
	if string(b) != "two" {
		t.Fatalf("model = %q", b)
	}
}

func TestFileSHA256AndClassNameFallback(t *testing.T) {
	p := filepath.Join(t.TempDir(), "m.onnx")
	if err := os.WriteFile(p, []byte("abc"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := fileSHA256(p)
	if err != nil || got != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Fatalf("sha %q err %v", got, err)
	}
	if n := classNamesOrFallback(nil, []string{"x"}); !reflect.DeepEqual(n, []string{"x"}) {
		t.Fatalf("fallback %v", n)
	}
	if n := classNamesOrFallback([]string{"y"}, []string{"x"}); !reflect.DeepEqual(n, []string{"y"}) {
		t.Fatalf("own %v", n)
	}
}
