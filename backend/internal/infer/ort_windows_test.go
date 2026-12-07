package infer

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRealONNXModel(t *testing.T) {
	model := os.Getenv("LL_TEST_ONNX_MODEL")
	if model == "" {
		t.Skip("set LL_TEST_ONNX_MODEL to run the real-runtime check")
	}
	dll := os.Getenv("LL_TEST_RUNTIME_DLL")
	if dll == "" {
		var err error
		dll, err = RuntimeLibraryPath()
		if err != nil {
			t.Fatal(err)
		}
	}
	session, err := OpenSession(dll, model, os.Getenv("LL_TEST_PROVIDER"))
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	w, h := session.InputSize()
	output, shape, err := session.Run(make([]float32, 3*w*h))
	if err != nil {
		t.Fatal(err)
	}
	if len(shape) != 3 || shape[0] != 1 || len(output) == 0 {
		t.Fatalf("unexpected output shape %v", shape)
	}
	if imagePath := os.Getenv("LL_TEST_IMAGE"); imagePath != "" {
		labels, err := session.PredictFile(imagePath, 0.25)
		if err != nil {
			t.Fatal(err)
		}
		encoded, _ := json.Marshal(labels)
		t.Log(string(encoded))
	}
}

func TestParseClassNames(t *testing.T) {
	got, err := parseClassNames(`{0: 'person', 1: "person's bag", 2: 'back\\slash'}`)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"person", "person's bag", `back\slash`}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("class %d = %q, want %q", i, got[i], want[i])
		}
	}
}

// Native ABI audit for the pinned ONNX Runtime 1.28.3 Windows DLL (OrtApi slots
// are verified against the pinned Windows ML header):
//
//   slot 7  CreateSession(env, wchar model, options, OrtSession**)          -> session owns; ReleaseSession (95)
//   slot 9  Run(session, ..., OrtValue* const*, ..., OrtValue**)            -> output owned by caller; ReleaseValue (96)
//   slot 49 CreateTensorWithDataAsOrtValue(..., OrtValue**)                  -> value owns no input buffer; ReleaseValue (96)
//   slot 51 GetTensorMutableData(value, void**)                              -> borrowed until ReleaseValue
//   slot 65 GetTensorTypeAndShape(value, ShapeInfo**)                        -> ReleaseTensorShapeInfo (99)
//   slot 78 GetAllocatorWithDefaultOptions(OrtAllocator**)                   -> process owned; allocator Free callback releases names
//   slot 111 SessionGetModelMetadata(session, Metadata**)                     -> ReleaseModelMetadata (118)
//   slot 116 ModelMetadataLookupCustomMap(metadata, allocator, key, char**)   -> allocator Free releases returned string
//
// Out parameters are represented by typed opaque pointers in ort_windows.go.
// The API table and returned diagnostic strings are copied through bounded
// ReadProcessMemory reads before Go inspects them; tensor output is copied
// before its OrtValue is released. This comment is the review checklist for
// changing a slot or ownership rule against a different ORT version.

// Every tier the app can select must reach a real provider call. A tier with
// no branch here silently falls back to CPU — which is exactly what happened
// to CUDA once: the tier was selectable and inference quietly ran on the CPU.
//
// Needs a real onnxruntime.dll (LL_ORT_LIBRARY or beside the test binary): the
// pass condition is that each named provider fails on its own setup or on the
// bogus model, never on our own switch.
func TestEveryProviderHasABranch(t *testing.T) {
	dll := testRuntime(t)
	model := filepath.Join(t.TempDir(), "m.onnx")
	if err := os.WriteFile(model, []byte("not a model"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, provider := range []string{"", "cpu", "directml", "winml"} {
		_, err := OpenSession(dll, model, provider)
		if err == nil {
			t.Fatalf("%q: expected the bogus model to be rejected", provider)
		}
		if strings.Contains(err.Error(), "unknown execution provider") {
			t.Fatalf("%q has no branch in appendProvider — it would fall back to CPU in silence", provider)
		}
	}
	if _, err := OpenSession(dll, model, "tpu"); err == nil ||
		!strings.Contains(err.Error(), "unknown execution provider") {
		t.Fatalf("an unknown provider must be rejected, got %v", err)
	}
}
