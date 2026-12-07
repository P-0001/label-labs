package infer

import (
	"os"
	"path/filepath"
	"testing"
)

// testRuntime returns the ONNX Runtime library for tests. A missing library
// skips the test unless LL_REQUIRE_ORT=1, as CI sets.
func testRuntime(t *testing.T) string {
	t.Helper()
	p, err := RuntimeLibraryPath()
	if err != nil {
		if os.Getenv("LL_REQUIRE_ORT") == "1" {
			t.Fatalf("ONNX Runtime library required: %v", err)
		}
		t.Skipf("ONNX Runtime library not available (set %s or run scripts/fetch-winml.sh): %v", RuntimeLibraryEnv, err)
	}
	return p
}

// DirectML.dll is not a static import of onnxruntime.dll, so the CPU tier can
// pass with it missing. Under LL_REQUIRE_ORT=1 every Windows ML DLL must sit
// beside the resolved onnxruntime.dll.
func TestWindowsMLRuntimeDLLsPresent(t *testing.T) {
	dir := filepath.Dir(testRuntime(t))
	for _, name := range []string{"DirectML.dll", "Microsoft.Windows.AI.MachineLearning.dll"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			if os.Getenv("LL_REQUIRE_ORT") == "1" {
				t.Fatalf("%s missing beside onnxruntime.dll in %s: %v", name, dir, err)
			}
			t.Skipf("%s not beside onnxruntime.dll in %s: %v", name, dir, err)
		}
	}
}
