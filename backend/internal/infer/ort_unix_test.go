//go:build linux || darwin

package infer

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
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
		t.Skipf("ONNX Runtime library not available (set %s or run scripts/fetch-ort.sh): %v", RuntimeLibraryEnv, err)
	}
	return p
}

func TestRuntimeLibraryPathHonorsOverride(t *testing.T) {
	lib := filepath.Join(t.TempDir(), "libonnxruntime.so")
	if err := os.WriteFile(lib, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(RuntimeLibraryEnv, lib)
	if runtime.GOOS == "darwin" && runtime.GOARCH == "amd64" {
		t.Skip("Intel macOS is unsupported")
	}
	got, err := RuntimeLibraryPath()
	if err != nil || got != lib {
		t.Fatalf("RuntimeLibraryPath() = %q, %v; want %q", got, err, lib)
	}
	t.Setenv(RuntimeLibraryEnv, lib+".missing")
	if _, err := RuntimeLibraryPath(); err == nil || !strings.Contains(err.Error(), RuntimeLibraryEnv) {
		t.Fatalf("missing override not reported clearly: %v", err)
	}
}

func TestRuntimeLibraryPathNotFoundNamesPaths(t *testing.T) {
	if runtime.GOOS == "darwin" && runtime.GOARCH == "amd64" {
		t.Skip("Intel macOS is unsupported")
	}
	t.Setenv(RuntimeLibraryEnv, "")
	if _, err := RuntimeLibraryPath(); err == nil {
		t.Skip("a runtime library sits next to the test binary")
	} else if !strings.Contains(err.Error(), "libonnxruntime") {
		t.Fatalf("error does not name the paths tried: %v", err)
	}
}

func TestLinuxGPUProviderIsRejected(t *testing.T) {
	_, err := OpenSessionWithThreads("unused", "unused.onnx", "cuda", 1)
	if err == nil || !strings.Contains(err.Error(), `execution provider "cuda" is unavailable on this platform`) {
		t.Fatalf("GPU provider was not rejected clearly: %v", err)
	}
}

func TestLinuxMissingModelReturnsError(t *testing.T) {
	_, err := OpenSessionWithThreads(testRuntime(t), filepath.Join(t.TempDir(), "missing.onnx"), "cpu", 1)
	if err == nil {
		t.Fatal("missing model unexpectedly opened")
	}
}

func TestLinuxCorruptModelReturnsError(t *testing.T) {
	runtimePath := testRuntime(t)
	model := filepath.Join(t.TempDir(), "corrupt.onnx")
	if err := os.WriteFile(model, []byte("not an ONNX model"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := OpenSessionWithThreads(runtimePath, model, "cpu", 1)
	if err == nil {
		t.Fatal("corrupt model unexpectedly opened")
	}
}

func TestLinuxSessionCloseAndRunUnderGC(t *testing.T) {
	model := os.Getenv("LL_TEST_ONNX_MODEL")
	if model == "" {
		t.Skip("set LL_TEST_ONNX_MODEL to run native ORT lifecycle checks")
	}
	session, err := OpenSessionWithThreads(testRuntime(t), model, "cpu", 1)
	if err != nil {
		t.Fatal(err)
	}
	width, height := session.InputSize()
	input := make([]float32, 3*width*height)
	if out, shape, err := session.Run(input); err != nil || len(out) != len(input) || len(shape) == 0 {
		t.Fatalf("Run() = %d floats, shape %v, err %v", len(out), shape, err)
	}
	var runs sync.WaitGroup
	for i := 0; i < 2; i++ {
		runs.Add(1)
		go func() {
			defer runs.Done()
			for j := 0; j < 2; j++ {
				_, _, _ = session.Run(input)
			}
		}()
	}
	closeDone := make(chan struct{})
	go func() {
		session.Close()
		close(closeDone)
	}()
	for i := 0; i < 3; i++ {
		_ = session.ClassNames()
		_, _, _ = session.Run(input)
		runtime.GC()
	}
	runs.Wait()
	<-closeDone
	session.Close()
}
