package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// newTestServer wires a Server against a synthetic scratch folder (never a
// real project) and its own temp journal dir, so these tests can never touch
// user data.
func newTestServer(t *testing.T) (*Server, string) {
	t.Helper()
	srv := New("test-token", t.TempDir(), t.TempDir())
	t.Cleanup(srv.CloseFolder) // release the journal file handle before TempDir cleanup
	imgDir := t.TempDir()
	os.WriteFile(filepath.Join(imgDir, "a.jpg"), []byte("fake"), 0644)
	os.WriteFile(filepath.Join(imgDir, "b.jpg"), []byte("fake"), 0644)
	return srv, imgDir
}

func doJSON(t *testing.T, srv *Server, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Authorization", "Bearer test-token")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	return rec
}

func decodeJSON[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode %s: %v", rec.Body.String(), err)
	}
	return v
}

func TestFolderHTTPBatchDecodeErrorParity(t *testing.T) {
	srv, dir := newTestServer(t)
	if _, err := srv.OpenFolder(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	body := []byte(`{"items":[{"image_width":"bad"}]}`)
	var original struct {
		Items []struct {
			ImageWidth float64 `json:"image_width"`
		} `json:"items"`
	}
	want := json.Unmarshal(body, &original)
	req := httptest.NewRequest(http.MethodPut, "/labels/batch", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer test-token")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest || want == nil || decodeJSON[map[string]string](t, rec)["error"] != want.Error() {
		t.Fatalf("decode error = %d %s, want %v", rec.Code, rec.Body.String(), want)
	}
}

func TestHTTPFolderOpenErrorStages(t *testing.T) {
	srv, dir := newTestServer(t)
	for _, path := range []string{"", filepath.Join(dir, "missing")} {
		rec := doJSON(t, srv, http.MethodPost, "/folder/open", map[string]string{"path": path})
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("open %q = %d %s", path, rec.Code, rec.Body.String())
		}
	}
	srv.folders.onOpen = func() {
		lease := srv.folders.acquire()
		defer lease.Release()
		if err := lease.Store().CloseUnclean(); err != nil {
			t.Fatal(err)
		}
	}
	rec := doJSON(t, srv, http.MethodPost, "/folder/open", map[string]string{"path": dir})
	if rec.Code != http.StatusInternalServerError || decodeJSON[map[string]string](t, rec)["error"] != os.ErrClosed.Error() {
		t.Fatalf("listing error = %d %s", rec.Code, rec.Body.String())
	}
}

func TestFolderServiceOpenPreservesRequestedPath(t *testing.T) {
	srv, dir := newTestServer(t)
	path := dir + string(filepath.Separator) + "."
	httpResult := decodeJSON[FolderOpenResult](t, doJSON(t, srv, http.MethodPost, "/folder/open", map[string]string{"path": path}))
	typedResult, err := srv.OpenFolder(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if httpResult.Folder != path || typedResult.Folder != path {
		t.Fatalf("folder path: HTTP=%q typed=%q want=%q", httpResult.Folder, typedResult.Folder, path)
	}
}

func TestFolderServiceReindexValidationOrder(t *testing.T) {
	srv, _ := newTestServer(t)
	rec := doJSON(t, srv, http.MethodPost, "/classes/reindex", map[string]int{"classId": -1})
	failure := decodeJSON[map[string]string](t, rec)["error"]
	_, err := srv.ReindexClasses(context.Background(), -1)
	if err == nil || err.Error() != failure || failure != "No folder opened" {
		t.Fatalf("HTTP=%q typed=%v", failure, err)
	}
}

func TestHTTPFolderOpenListsImages(t *testing.T) {
	srv, imgDir := newTestServer(t)
	rec := doJSON(t, srv, http.MethodPost, "/folder/open", map[string]string{"path": imgDir})
	if rec.Code != http.StatusOK {
		t.Fatalf("open failed: %d %s", rec.Code, rec.Body.String())
	}
	resp := decodeJSON[struct {
		Count int `json:"count"`
	}](t, rec)
	if resp.Count != 2 {
		t.Fatalf("expected 2 images, got %d", resp.Count)
	}
}

func TestHTTPClassesRejectsStaleExpectedValues(t *testing.T) {
	srv, dir := newTestServer(t)
	if _, err := srv.OpenFolder(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	classes := []map[string]string{{"name": "cat", "color": "#fff"}}
	if rec := doJSON(t, srv, http.MethodPost, "/classes", map[string]any{"classes": classes}); rec.Code != http.StatusOK {
		t.Fatalf("save: %d", rec.Code)
	}
	rec := doJSON(t, srv, http.MethodPost, "/classes", map[string]any{
		"classes": classes, "expectedClasses": []map[string]string{{"name": "dog", "color": "#000"}},
	})
	if rec.Code != http.StatusConflict {
		t.Fatalf("stale save = %d %s", rec.Code, rec.Body.String())
	}
}

func TestHTTPLabelsWriteReadRoundTrip(t *testing.T) {
	srv, imgDir := newTestServer(t)
	doJSON(t, srv, http.MethodPost, "/folder/open", map[string]string{"path": imgDir})

	writeBody := map[string]any{
		"imageName": "a.jpg", "imgW": 640, "imgH": 480,
		"labels": []map[string]any{
			{"type": "bbox", "class_id": 0, "x1": 10, "y1": 10, "x2": 100, "y2": 100},
		},
	}
	rec := doJSON(t, srv, http.MethodPut, "/labels", writeBody)
	if rec.Code != http.StatusOK {
		t.Fatalf("write failed: %d %s", rec.Code, rec.Body.String())
	}

	rec = doJSON(t, srv, http.MethodGet, "/labels?imageName=a.jpg&imgW=640&imgH=480", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("read failed: %d %s", rec.Code, rec.Body.String())
	}
	resp := decodeJSON[struct {
		Labels []map[string]any `json:"labels"`
	}](t, rec)
	if len(resp.Labels) != 1 {
		t.Fatalf("expected 1 label, got %d: %s", len(resp.Labels), rec.Body.String())
	}
}

func TestHTTPRejectsUnauthorized(t *testing.T) {
	srv, _ := newTestServer(t)
	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without a token, got %d", rec.Code)
	}
}

func TestHTTPRequiresFolderOpenFirst(t *testing.T) {
	srv, _ := newTestServer(t)
	rec := doJSON(t, srv, http.MethodGet, "/labels?imageName=a.jpg&imgW=100&imgH=100", nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 before any folder is opened, got %d", rec.Code)
	}
}

func TestHTTPClassesRoundTrip(t *testing.T) {
	srv, imgDir := newTestServer(t)
	doJSON(t, srv, http.MethodPost, "/folder/open", map[string]string{"path": imgDir})

	rec := doJSON(t, srv, http.MethodPost, "/classes", map[string]any{"classes": []map[string]string{
		{"name": "cat", "color": "#ff0000"}, {"name": "dog", "color": "#00ff00"},
	}})
	if rec.Code != http.StatusOK {
		t.Fatalf("save classes failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = doJSON(t, srv, http.MethodGet, "/classes", nil)
	resp := decodeJSON[struct {
		Classes []struct {
			Name  string `json:"name"`
			Color string `json:"color"`
		} `json:"classes"`
	}](t, rec)
	if len(resp.Classes) != 2 || resp.Classes[0].Name != "cat" || resp.Classes[0].Color != "#ff0000" {
		t.Fatalf("unexpected classes: %+v", resp.Classes)
	}
}

func TestHTTPClearAllAndDeleteImage(t *testing.T) {
	srv, imgDir := newTestServer(t)
	doJSON(t, srv, http.MethodPost, "/folder/open", map[string]string{"path": imgDir})
	doJSON(t, srv, http.MethodPut, "/labels", map[string]any{
		"imageName": "a.jpg", "imgW": 100, "imgH": 100,
		"labels": []map[string]any{{"type": "bbox", "class_id": 0, "x1": 1, "y1": 1, "x2": 5, "y2": 5}},
	})

	rec := doJSON(t, srv, http.MethodDelete, "/labels/all", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("clear all failed: %d %s", rec.Code, rec.Body.String())
	}

	rec = doJSON(t, srv, http.MethodPost, "/folder/delete-image", map[string]string{"image_name": "b.jpg"})
	if rec.Code != http.StatusOK {
		t.Fatalf("delete image failed: %d %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(imgDir, "b.jpg")); !os.IsNotExist(err) {
		t.Fatal("b.jpg should be deleted")
	}
}

func TestHTTPPathTraversalRejected(t *testing.T) {
	srv, imgDir := newTestServer(t)
	doJSON(t, srv, http.MethodPost, "/folder/open", map[string]string{"path": imgDir})
	rec := doJSON(t, srv, http.MethodPost, "/folder/delete-image", map[string]string{"image_name": "../evil.txt"})
	if rec.Code == http.StatusOK {
		t.Fatal("path traversal should have been rejected")
	}
}

// The batch path is the auto-label save: "all-force" must keep what is
// already on the image and append, while the default mode replaces.
func TestHTTPLabelsBatch(t *testing.T) {
	srv, imgDir := newTestServer(t)
	doJSON(t, srv, http.MethodPost, "/folder/open", map[string]string{"path": imgDir})

	labelRow := func(classID int) map[string]any {
		return map[string]any{"type": "bbox", "class_id": classID, "x1": 10, "y1": 10, "x2": 100, "y2": 100}
	}
	item := func(name string, labels ...map[string]any) map[string]any {
		return map[string]any{
			"image_name": name, "image_width": 640, "image_height": 480, "labels": labels,
		}
	}
	batch := func(mode string, items ...map[string]any) *httptest.ResponseRecorder {
		return doJSON(t, srv, http.MethodPut, "/labels/batch",
			map[string]any{"mode": mode, "items": items})
	}
	countLines := func(name string) int {
		rec := doJSON(t, srv, http.MethodGet, "/labels?imageName="+name+"&imgW=640&imgH=480", nil)
		return len(decodeJSON[struct {
			Labels []map[string]any `json:"labels"`
		}](t, rec).Labels)
	}

	rec := batch("", item("a.jpg", labelRow(0)), item("b.jpg", labelRow(1), labelRow(2)))
	if rec.Code != http.StatusOK {
		t.Fatalf("batch failed: %d %s", rec.Code, rec.Body.String())
	}
	resp := decodeJSON[struct {
		Saved int `json:"saved"`
		Total int `json:"total_labels"`
	}](t, rec)
	if resp.Saved != 2 || resp.Total != 3 {
		t.Fatalf("saved=%d total_labels=%d, want 2 and 3", resp.Saved, resp.Total)
	}

	// Replace: one label in, one on disk.
	batch("", item("b.jpg", labelRow(0)))
	if got := countLines("b.jpg"); got != 1 {
		t.Fatalf("replace left %d labels, want 1", got)
	}
	// Merge: the existing one survives alongside the new one.
	batch("all-force", item("b.jpg", labelRow(3)))
	if got := countLines("b.jpg"); got != 2 {
		t.Fatalf("all-force left %d labels, want 2", got)
	}

	// A bad image name must fail the batch, not skip the image silently.
	if rec := batch("", item("../escape.jpg", labelRow(0))); rec.Code == http.StatusOK {
		t.Fatal("expected a path-traversal name to be rejected")
	}
}
