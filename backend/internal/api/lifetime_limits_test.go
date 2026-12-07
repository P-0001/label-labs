package api

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDecodeBodyRejectsTrailingValue(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString(`{"ok":true}{"extra":true}`))
	rec := httptest.NewRecorder()
	var body struct {
		OK bool `json:"ok"`
	}
	if err := decodeBody(rec, req, &body, maxJSONBody); err == nil {
		t.Fatal("trailing JSON value was accepted")
	}
}

func TestDecodeBodyReportsRequestTooLarge(t *testing.T) {
	requestBody := bytes.Repeat([]byte("x"), int(maxJSONBody)+32)
	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(append([]byte(`{"x":"`), append(requestBody, []byte(`"}`)...)...)))
	rec := httptest.NewRecorder()
	var body map[string]any
	err := decodeBody(rec, req, &body, maxJSONBody)
	if _, ok := err.(*http.MaxBytesError); !ok {
		t.Fatalf("error = %T %v, want *http.MaxBytesError", err, err)
	}
}

func TestRetiringGenerationWaitsForLease(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.jpg"), []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	state := NewFolderState(t.TempDir())
	if _, err := state.Open(dir); err != nil {
		t.Fatal(err)
	}
	lease := state.acquire()
	done := make(chan struct{})
	go func() {
		_ = state.CloseCurrent()
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("folder closed while a lease was held")
	case <-time.After(10 * time.Millisecond):
	}
	lease.Release()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("folder close did not finish after lease release")
	}
}
