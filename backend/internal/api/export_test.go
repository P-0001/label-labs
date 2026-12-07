package api

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

// newExportTestServer opens a folder with 10 images, 5 labeled, for the
// export endpoint tests — entirely synthetic, never a real project.
func newExportTestServer(t *testing.T) (*Server, string) {
	t.Helper()
	srv, imgDir := newTestServer(t) // a.jpg, b.jpg from newTestServer already
	if err := os.WriteFile(filepath.Join(imgDir, "classes.json"), []byte(`{"classes":[{"name":"object","color":"#ffffff"}]}`), 0644); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 8; i++ {
		name := filepath.Join(imgDir, "extra"+string(rune('0'+i))+".jpg")
		os.WriteFile(name, []byte("fake"), 0644)
		if i%2 == 0 {
			os.WriteFile(name[:len(name)-4]+".txt", []byte("0 0.5 0.5 0.1 0.1\n"), 0644)
		}
	}
	doJSON(t, srv, http.MethodPost, "/folder/open", map[string]string{"path": imgDir})
	return srv, imgDir
}

func TestExportServiceValidationOrder(t *testing.T) {
	srv, _ := newTestServer(t)
	rec := doJSON(t, srv, http.MethodPost, "/export/run", map[string]any{})
	failure := decodeJSON[map[string]string](t, rec)["error"]
	_, err := srv.ExportRun(context.Background(), "", 0.2, "")
	if err == nil || err.Error() != failure || failure != "No folder opened" {
		t.Fatalf("HTTP=%q typed=%v", failure, err)
	}
}

func TestHTTPExportPreview(t *testing.T) {
	srv, _ := newExportTestServer(t)
	rec := doJSON(t, srv, http.MethodPost, "/export/preview", map[string]any{"valRatio": 0.2})
	if rec.Code != http.StatusOK {
		t.Fatalf("preview failed: %d %s", rec.Code, rec.Body.String())
	}
	resp := decodeJSON[struct {
		Total int `json:"total"`
		Val   int `json:"val"`
		Train int `json:"train"`
	}](t, rec)
	if resp.Total != 10 {
		t.Fatalf("expected 10 total images (2 + 8), got %d", resp.Total)
	}
	if resp.Val+resp.Train != resp.Total {
		t.Fatalf("val+train should equal total: %+v", resp)
	}
}

func TestHTTPExportCustomSplitsAndSeed(t *testing.T) {
	srv, _ := newExportTestServer(t)
	options := map[string]any{"test_ratio": 0.2, "seed": 0, "image_format": "original"}
	preview := doJSON(t, srv, http.MethodPost, "/export/preview", map[string]any{"valRatio": 0.2, "options": options})
	if preview.Code != http.StatusOK {
		t.Fatalf("preview: %d %s", preview.Code, preview.Body.String())
	}
	counts := decodeJSON[map[string]int](t, preview)
	if counts["train"] != 6 || counts["val"] != 2 || counts["test"] != 2 {
		t.Fatalf("custom preview: %+v", counts)
	}
	out := filepath.Join(t.TempDir(), "dataset")
	run := doJSON(t, srv, http.MethodPost, "/export/run", map[string]any{"outputPath": out, "valRatio": 0.2, "options": options})
	if run.Code != http.StatusOK {
		t.Fatalf("run: %d %s", run.Code, run.Body.String())
	}
	images, err := os.ReadDir(filepath.Join(out, "images", "test"))
	if err != nil || len(images) != 2 {
		t.Fatalf("test split: %d %v", len(images), err)
	}
}

func TestHTTPExportRunWritesDataset(t *testing.T) {
	srv, _ := newExportTestServer(t)
	out := filepath.Join(t.TempDir(), "dataset")
	rec := doJSON(t, srv, http.MethodPost, "/export/run", map[string]any{"outputPath": out, "valRatio": 0.2})
	if rec.Code != http.StatusOK {
		t.Fatalf("export run failed: %d %s", rec.Code, rec.Body.String())
	}
	resp := decodeJSON[struct {
		Total      int `json:"total"`
		TrainCount int `json:"train_count"`
		ValCount   int `json:"val_count"`
	}](t, rec)
	if resp.Total != 10 || resp.TrainCount+resp.ValCount != 10 {
		t.Fatalf("unexpected export result: %+v", resp)
	}
	if _, err := os.Stat(filepath.Join(out, "data.yaml")); err != nil {
		t.Fatal("data.yaml should have been written")
	}
}

func TestHTTPExportRunRequiresOutputPath(t *testing.T) {
	srv, _ := newExportTestServer(t)
	rec := doJSON(t, srv, http.MethodPost, "/export/run", map[string]any{"valRatio": 0.2})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 without an output path, got %d", rec.Code)
	}
}
