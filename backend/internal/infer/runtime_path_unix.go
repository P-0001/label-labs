//go:build linux || darwin

package infer

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// RuntimeLibraryEnv overrides the ONNX Runtime library location.
const RuntimeLibraryEnv = "LL_ORT_LIBRARY"

// RuntimeLibraryPath locates the ONNX Runtime shared library. The library is
// not embedded: it ships next to the executable (Linux) or in the app bundle
// (macOS). Order: $LL_ORT_LIBRARY, then the platform's install locations.
func RuntimeLibraryPath() (string, error) {
	if runtime.GOOS == "darwin" && runtime.GOARCH == "amd64" {
		return "", errors.New("unsupported platform: ONNX Runtime " + ORTVersion + " has no Intel macOS build; use an Apple Silicon Mac")
	}
	if p := os.Getenv(RuntimeLibraryEnv); p != "" {
		// dlopen searches system paths for a bare name; make it relative to the cwd as checked.
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
		if st, err := os.Stat(p); err != nil || st.IsDir() {
			return "", fmt.Errorf("%s=%q does not point to a readable file", RuntimeLibraryEnv, p)
		}
		return p, nil
	}
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("locate executable: %w", err)
	}
	if r, e := filepath.EvalSymlinks(exe); e == nil {
		exe = r
	}
	dir := filepath.Dir(exe)
	var candidates []string
	if runtime.GOOS == "darwin" {
		candidates = []string{
			filepath.Join(dir, "..", "Frameworks", "libonnxruntime.dylib"),
			filepath.Join(dir, "libonnxruntime.dylib"),
		}
	} else {
		candidates = []string{filepath.Join(dir, "libonnxruntime.so")}
	}
	for i, c := range candidates {
		candidates[i] = filepath.Clean(c)
		if st, e := os.Stat(candidates[i]); e == nil && !st.IsDir() {
			return candidates[i], nil
		}
	}
	return "", fmt.Errorf("ONNX Runtime library not found (tried %s); reinstall the app or set %s", strings.Join(candidates, ", "), RuntimeLibraryEnv)
}
