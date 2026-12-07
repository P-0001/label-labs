package infer

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"labellabs-backend/internal/gpu"
)

func TestConvertPTStoresAndReplacesNewerModel(t *testing.T) {
	userData := t.TempDir()
	input := filepath.Join(t.TempDir(), "best.pt")
	if err := os.WriteFile(input, []byte("pt"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := NewManager(userData, gpu.NewAddons(userData))
	m.converter = filepath.Join(t.TempDir(), converterName)
	if err := os.WriteFile(m.converter, []byte("fake"), 0o755); err != nil {
		t.Fatal(err)
	}
	payload := []byte("version one")
	m.runner = func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if len(args) != 5 || args[0] != input || args[1] != "--output" || args[3] != "--opset" || args[4] != "12" {
			t.Fatalf("unexpected converter args: %q", args)
		}
		if err := os.WriteFile(args[2], payload, 0o644); err != nil {
			t.Fatal(err)
		}
		result, _ := json.Marshal(converterResult{OK: true, Output: args[2]})
		return append([]byte(converterResultPrefix), result...), nil
	}

	stored, err := m.convertPT(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(userData, "models", "best.onnx"); stored != want {
		t.Fatalf("stored path = %q, want %q", stored, want)
	}
	payload = []byte("version two")
	storedAgain, err := m.convertPT(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(storedAgain)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(payload) {
		t.Fatalf("stored model = %q, want newer %q", got, payload)
	}
}

func TestConverterPathPrefersBundledExecutable(t *testing.T) {
	userData := t.TempDir()
	exeDir := t.TempDir()
	bundled := filepath.Join(exeDir, converterName)
	if err := os.WriteFile(bundled, []byte("bundled"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := converterPathFor(exeDir, userData); got != bundled {
		t.Fatalf("converter path = %q, want bundled %q", got, bundled)
	}
}

func TestConvertPTPreservesConverterErrorCode(t *testing.T) {
	userData := t.TempDir()
	input := filepath.Join(t.TempDir(), "segment.pt")
	if err := os.WriteFile(input, []byte("pt"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := NewManager(userData, gpu.NewAddons(userData))
	m.converter = filepath.Join(t.TempDir(), converterName)
	if err := os.WriteFile(m.converter, []byte("fake"), 0o755); err != nil {
		t.Fatal(err)
	}
	m.runner = func(context.Context, string, ...string) ([]byte, error) {
		return []byte(converterResultPrefix + `{"ok":false,"code":"unsupported_task"}`), errors.New("exit status 1")
	}

	if _, err := m.convertPT(context.Background(), input); err == nil || err.Error() != "unsupported_task" {
		t.Fatalf("error = %v, want unsupported_task", err)
	}
}

func TestParseConverterResultRejectsMissingOrDuplicateResult(t *testing.T) {
	if _, err := parseConverterResult([]byte("PT_CONVERTER_LOG {}")); err == nil {
		t.Fatal("missing result should fail")
	}
	two := []byte(converterResultPrefix + `{"ok":true}` + "\n" + converterResultPrefix + `{"ok":true}`)
	if _, err := parseConverterResult(two); err == nil {
		t.Fatal("duplicate result should fail")
	}
}

func TestVerifyConverterRejectsTampering(t *testing.T) {
	path := filepath.Join(t.TempDir(), converterName)
	if err := os.WriteFile(path, []byte("tampered"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := verifyConverter(path); err == nil {
		t.Fatal("tampered converter must not verify")
	}
}

func TestConverterPinMatchesPlatform(t *testing.T) {
	if !converterAvailable {
		if converterAsset != "" || converterSHA256 != "" {
			t.Fatal("an unsupported platform must not pin a converter asset")
		}
		return
	}
	if !strings.HasSuffix(converterURL, "/"+converterAsset) || !strings.HasPrefix(converterURL, "https://") {
		t.Fatalf("converter URL %q does not name asset %q over HTTPS", converterURL, converterAsset)
	}
	if len(converterSHA256) != 64 || strings.Trim(converterSHA256, "0123456789abcdef") != "" {
		t.Fatalf("converter pin %q is not a lowercase SHA-256", converterSHA256)
	}
	if trustedConverterSHA256[0] != converterSHA256 {
		t.Fatal("the downloaded pin must be trusted")
	}
}

func TestDownloadConverterRejectsHashMismatch(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("not the release asset"))
	}))
	defer server.Close()
	oldURL := converterURL
	converterURL = server.URL + "/" + converterName
	t.Cleanup(func() { converterURL = oldURL })
	oldTransport := http.DefaultTransport
	http.DefaultTransport = server.Client().Transport
	t.Cleanup(func() { http.DefaultTransport = oldTransport })

	path := filepath.Join(t.TempDir(), "runtime", converterName)
	err := downloadConverter(context.Background(), path, nil)
	if err == nil || !strings.Contains(err.Error(), "SHA-256 mismatch") {
		t.Fatalf("error = %v, want SHA-256 mismatch", err)
	}
	for _, leftover := range []string{path, path + ".partial"} {
		if _, statErr := os.Stat(leftover); !os.IsNotExist(statErr) {
			t.Fatalf("%s must not exist after a rejected download", leftover)
		}
	}
}
