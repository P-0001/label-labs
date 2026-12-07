package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"labellabs-backend/internal/folder"
	"labellabs-backend/internal/label"
)

func folderParityRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func folderParityWrite(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}
}

func TestFolderServiceEmptyShapes(t *testing.T) {
	srv, _ := newTestServer(t)
	dir := t.TempDir()
	ctx := context.Background()
	opened, err := srv.OpenFolder(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	if opened.Images == nil || len(opened.Images) != 0 || opened.Recovered != nil {
		t.Fatalf("open shape = %#v", opened)
	}
	refreshed, err := srv.RefreshFolder(ctx)
	if err != nil || refreshed.Images == nil || refreshed.Count != 0 {
		t.Fatalf("refresh = %#v, %v", refreshed, err)
	}
	classes, err := srv.LoadClasses(ctx)
	if err != nil || classes.Classes == nil || len(classes.Classes) != 0 {
		t.Fatalf("classes = %#v, %v", classes, err)
	}
	labels, err := srv.ReadLabels(ctx, "missing.jpg", 100, 100)
	if err != nil || labels.Labels == nil || len(labels.Labels) != 0 {
		t.Fatalf("labels = %#v, %v", labels, err)
	}
	for _, tc := range []struct {
		method string
		path   string
		body   any
		want   string
	}{
		{http.MethodGet, "/classes", nil, `{"classes":[]}`},
		{http.MethodGet, "/labels?imageName=missing.jpg&imgW=100&imgH=100", nil, `{"labels":[]}`},
		{http.MethodPut, "/labels/batch", map[string]any{"items": nil}, `{"ok":true,"saved":0,"total_labels":0}`},
	} {
		rec := doJSON(t, srv, tc.method, tc.path, tc.body)
		if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != tc.want {
			t.Fatalf("%s: %d %s", tc.path, rec.Code, rec.Body.String())
		}
	}
}

func TestFolderServiceLabelGoldenBytes(t *testing.T) {
	var fixtures []struct {
		Label    *label.Label `json:"label"`
		ImgW     float64      `json:"imgW"`
		ImgH     float64      `json:"imgH"`
		Expected string       `json:"expected"`
	}
	if err := json.Unmarshal(folderParityRead(t, filepath.Join("..", "..", "testdata", "yolo_line.json")), &fixtures); err != nil {
		t.Fatal(err)
	}
	srv, dir := newTestServer(t)
	if _, err := srv.OpenFolder(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	for i, f := range fixtures {
		labels := []*label.Label{f.Label}
		rec := doJSON(t, srv, http.MethodPut, "/labels", map[string]any{"imageName": "a.jpg", "labels": labels, "imgW": f.ImgW, "imgH": f.ImgH})
		if rec.Code != http.StatusOK {
			t.Fatalf("fixture %d: %d %s", i, rec.Code, rec.Body.String())
		}
		if _, err := srv.WriteLabels(context.Background(), "b.jpg", labels, f.ImgW, f.ImgH); err != nil {
			t.Fatalf("fixture %d: %v", i, err)
		}
		for _, name := range []string{"a.txt", "b.txt"} {
			if got := string(folderParityRead(t, filepath.Join(dir, name))); got != f.Expected+"\n" {
				t.Fatalf("fixture %d %s: got %q want %q", i, name, got, f.Expected+"\n")
			}
		}
	}
}

func TestFolderServiceBatchMetaAndProgressParity(t *testing.T) {
	srv, dir := newTestServer(t)
	ctx := context.Background()
	if _, err := srv.OpenFolder(ctx, dir); err != nil {
		t.Fatal(err)
	}
	var labels []*label.Label
	if err := json.Unmarshal([]byte(`[{"type":"bbox","class_id":1,"x1":10,"y1":20,"x2":100,"y2":120,"ai_generated":true,"confidence":0.91},{"type":"pose","class_id":2,"x1":15,"y1":25,"x2":90,"y2":95,"keypoints":[{"x":25,"y":35,"v":2}],"ai_generated":true,"confidence":0.8}]`), &labels); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var events []map[string]any
	srv.SetEventSink(func(topic string, data map[string]any) {
		if topic == "save.batch" {
			mu.Lock()
			events = append(events, data)
			mu.Unlock()
		}
	})
	for _, mode := range []string{"", "all-force", "replace"} {
		httpItem := BatchLabelItem{ImageName: "a.jpg", ImageWidth: 640, ImageHeight: 480, Labels: labels}
		typedItem := httpItem
		typedItem.ImageName = "b.jpg"
		rec := doJSON(t, srv, http.MethodPut, "/labels/batch", map[string]any{"mode": mode, "items": []BatchLabelItem{httpItem}})
		if rec.Code != http.StatusOK {
			t.Fatalf("batch: %d %s", rec.Code, rec.Body.String())
		}
		result, err := srv.SaveLabelsBatch(ctx, mode, []BatchLabelItem{typedItem})
		if err != nil || result != decodeJSON[BatchLabelResult](t, rec) || result.TotalLabels != 2 {
			t.Fatalf("typed=%#v error=%v HTTP=%s", result, err, rec.Body.String())
		}
		for _, pair := range [][2]string{{"a.txt", "b.txt"}, {filepath.Join(".ll_meta", "a.json"), filepath.Join(".ll_meta", "b.json")}} {
			if a, b := folderParityRead(t, filepath.Join(dir, pair[0])), folderParityRead(t, filepath.Join(dir, pair[1])); !bytes.Equal(a, b) {
				t.Fatalf("mode %s byte mismatch: %q != %q", mode, a, b)
			}
		}
		read, err := srv.ReadLabels(ctx, "b.jpg", 640, 480)
		want := 2
		if mode == "all-force" {
			want = 4
		}
		if err != nil || len(read.Labels) != want {
			t.Fatalf("mode %s labels=%#v error=%v", mode, read, err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(events) != 12 {
		t.Fatalf("batch event count = %d", len(events))
	}
	for i, e := range events {
		if e["done"] != i%2 || e["total"] != 1 || len(e) != 3 {
			t.Fatalf("event %d = %#v", i, e)
		}
	}
}

func TestFolderServiceClassBytesAndMutations(t *testing.T) {
	srv, dir := newTestServer(t)
	ctx := context.Background()
	if _, err := srv.OpenFolder(ctx, dir); err != nil {
		t.Fatal(err)
	}
	classes := []folder.Class{{Name: "<cat & dog's>", Color: "#ffffff"}}
	if err := srv.SaveClasses(ctx, classes); err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"classes\": [\n    {\n      \"name\": \"<cat & dog's>\",\n      \"color\": \"#ffffff\"\n    }\n  ]\n}"
	if got := string(folderParityRead(t, filepath.Join(dir, "classes.json"))); got != want {
		t.Fatalf("classes bytes = %q", got)
	}
	if err := srv.SaveClasses(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if got := string(folderParityRead(t, filepath.Join(dir, "classes.json"))); got != "{\n  \"classes\": null\n}" {
		t.Fatalf("nil classes bytes = %q", got)
	}
	if n, err := srv.GenerateEmptyLabels(ctx); err != nil || n != 2 {
		t.Fatalf("generate = %d, %v", n, err)
	}
	folderParityWrite(t, filepath.Join(dir, "a.txt"), []byte("0 0.5 0.5 0.1 0.1\n1 0.5 0.5 0.2 0.2\n"))
	result, err := srv.ReindexClasses(ctx, 0)
	if err != nil || result["files"] != 1 || result["removed"] != 1 {
		t.Fatalf("reindex = %#v, %v", result, err)
	}
	if n, err := srv.ClearLabels(ctx); err != nil || n != 2 {
		t.Fatalf("clear = %d, %v", n, err)
	}
	if err := srv.DeleteImage(ctx, "a.jpg"); err != nil {
		t.Fatal(err)
	}
	refreshed, err := srv.RefreshFolder(ctx)
	if err != nil || refreshed.Count != 1 || refreshed.Images[0].Name != "b.jpg" {
		t.Fatalf("refresh after delete = %#v, %v", refreshed, err)
	}
}

func TestFolderServiceJournalRecoveryWithoutReplay(t *testing.T) {
	for _, clean := range []bool{false, true} {
		t.Run(map[bool]string{false: "unclean", true: "clean"}[clean], func(t *testing.T) {
			srv, dir := newTestServer(t)
			ctx := context.Background()
			if _, err := srv.OpenFolder(ctx, dir); err != nil {
				t.Fatal(err)
			}
			labels := []*label.Label{{Type: "bbox", ClassID: 1, X1: 1, Y1: 2, X2: 20, Y2: 30}}
			if _, err := srv.WriteLabels(ctx, "a.jpg", labels, 100, 100); err != nil {
				t.Fatal(err)
			}
			var err error
			if clean {
				err = srv.folders.CloseCurrent()
			} else {
				err = srv.folders.CloseCurrentUnclean()
			}
			if err != nil {
				t.Fatal(err)
			}
			external := []byte("3 0.1 0.2 0.3 0.4\n")
			folderParityWrite(t, filepath.Join(dir, "a.txt"), external)
			opened, err := srv.OpenFolder(ctx, dir)
			if err != nil {
				t.Fatal(err)
			}
			if clean && opened.Recovered != nil || !clean && (len(opened.Recovered) != 1 || !reflect.DeepEqual(opened.Recovered[0].Labels, labels)) {
				t.Fatalf("clean=%v recovered=%#v", clean, opened.Recovered)
			}
			if !bytes.Equal(folderParityRead(t, filepath.Join(dir, "a.txt")), external) {
				t.Fatal("open automatically replayed the journal")
			}
		})
	}
}

type folderParityHookReader struct {
	io.Reader
	once sync.Once
	hook func()
}

func (r *folderParityHookReader) Read(p []byte) (int, error) {
	r.once.Do(r.hook)
	return r.Reader.Read(p)
}

func TestFolderHTTPRetainsLeaseThroughDecodeAndDelegation(t *testing.T) {
	srv, dir := newTestServer(t)
	if _, err := srv.OpenFolder(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	lease := srv.folders.acquire()
	generationCtx := lease.Context()
	lease.Release()
	closed := make(chan error, 1)
	body := &folderParityHookReader{Reader: strings.NewReader(`{"imageName":"a.jpg","labels":[],"imgW":100,"imgH":100}`)}
	body.hook = func() {
		go func() { closed <- srv.folders.CloseCurrent() }()
		select {
		case <-generationCtx.Done():
		case <-time.After(5 * time.Second):
			t.Fatal("generation did not retire")
		}
	}
	req := httptest.NewRequest(http.MethodPut, "/labels", body)
	req.Header.Set("Authorization", "Bearer test-token")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable || decodeJSON[map[string]string](t, rec)["error"] != context.Canceled.Error() {
		t.Fatalf("retired write = %d %s", rec.Code, rec.Body.String())
	}
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("generation did not drain")
	}
	if _, err := os.Stat(filepath.Join(dir, "a.txt")); !os.IsNotExist(err) {
		t.Fatalf("retired write mutated old folder: %v", err)
	}
}

func TestFolderHTTPValidationAndStatusParity(t *testing.T) {
	srv, dir := newTestServer(t)
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/folder/delete-image"},
		{http.MethodPost, "/classes"},
		{http.MethodPost, "/classes/reindex"},
		{http.MethodPut, "/labels"},
		{http.MethodPut, "/labels/batch"},
		{http.MethodPost, "/export/preview"},
		{http.MethodPost, "/export/run"},
	} {
		rec := doJSON(t, srv, tc.method, tc.path, nil)
		if rec.Code != http.StatusBadRequest || decodeJSON[map[string]string](t, rec)["error"] != "No folder opened" {
			t.Fatalf("%s = %d %s", tc.path, rec.Code, rec.Body.String())
		}
	}
	if _, err := srv.OpenFolder(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/classes", "/labels", "/labels/batch", "/labels/all"} {
		rec := doJSON(t, srv, http.MethodPatch, path, nil)
		if rec.Code != http.StatusMethodNotAllowed || rec.Body.String() != "method not allowed\n" {
			t.Fatalf("%s = %d %s", path, rec.Code, rec.Body.String())
		}
	}
	folderParityWrite(t, filepath.Join(dir, "classes.json"), []byte("{"))
	if rec := doJSON(t, srv, http.MethodGet, "/classes", nil); rec.Code != http.StatusInternalServerError {
		t.Fatalf("classes read = %d %s", rec.Code, rec.Body.String())
	}
	if rec := doJSON(t, srv, http.MethodPost, "/classes/reindex", map[string]int{"classId": -1}); rec.Code != http.StatusBadRequest || decodeJSON[map[string]string](t, rec)["error"] != "invalid class id" {
		t.Fatalf("invalid class id = %d %s", rec.Code, rec.Body.String())
	}
}
