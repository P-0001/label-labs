package api

import (
	"bytes"
	"context"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	exportpkg "labellabs-backend/internal/export"
	"labellabs-backend/internal/folder"
)

func exportParityTree(t *testing.T, root string) map[string]string {
	t.Helper()
	files := map[string]string{}
	if err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if rel == "data.yaml" {
			data = bytes.ReplaceAll(data, []byte(strings.ReplaceAll(root, "\\", "/")), []byte("<OUTPUT>"))
		}
		files[rel] = string(data)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return files
}

func TestExportServicePreviewParity(t *testing.T) {
	srv, _ := newExportTestServer(t)
	for _, tc := range []struct {
		ratio float64
		upTo  string
	}{
		{0, ""}, {0.2, ""}, {1, ""}, {0.2, "extra2.jpg"}, {0.2, "missing.jpg"},
	} {
		rec := doJSON(t, srv, http.MethodPost, "/export/preview", map[string]any{"valRatio": tc.ratio, "upTo": tc.upTo})
		result, err := srv.ExportPreview(context.Background(), tc.ratio, tc.upTo)
		if rec.Code == http.StatusOK {
			if err != nil || result != decodeJSON[exportpkg.PreviewResult](t, rec) {
				t.Fatalf("preview HTTP=%s typed=%#v error=%v", rec.Body.String(), result, err)
			}
		} else if rec.Code != http.StatusBadRequest || err == nil || err.Error() != decodeJSON[map[string]string](t, rec)["error"] {
			t.Fatalf("preview error HTTP=%d %s typed=%v", rec.Code, rec.Body.String(), err)
		}
	}
}

func TestExportServiceDatasetByteParity(t *testing.T) {
	for _, ratio := range []float64{0, 0.2} {
		t.Run(map[float64]string{0: "no-validation", 0.2: "validation"}[ratio], func(t *testing.T) {
			srv, dir := newExportTestServer(t)
			folderParityWrite(t, filepath.Join(dir, "a.txt"), []byte{})
			if err := srv.SaveClasses(context.Background(), []folder.Class{{Name: "<cat & dog's>", Color: "#ffffff"}}); err != nil {
				t.Fatal(err)
			}
			httpOut := filepath.Join(t.TempDir(), "dataset")
			typedOut := filepath.Join(t.TempDir(), "dataset")
			var mu sync.Mutex
			var events []map[string]any
			srv.SetEventSink(func(topic string, data map[string]any) {
				if topic == "export" {
					mu.Lock()
					events = append(events, data)
					mu.Unlock()
				}
			})
			rec := doJSON(t, srv, http.MethodPost, "/export/run", map[string]any{"outputPath": httpOut, "valRatio": ratio, "upTo": "extra4.jpg"})
			if rec.Code != http.StatusOK {
				t.Fatalf("export = %d %s", rec.Code, rec.Body.String())
			}
			result, err := srv.ExportRun(context.Background(), typedOut, ratio, "extra4.jpg")
			if err != nil {
				t.Fatal(err)
			}
			httpResult := decodeJSON[exportpkg.Result](t, rec)
			httpResult.OutputPath = typedOut
			if httpResult != result || result.Total != 7 || result.Labeled != 3 || result.Background != 4 {
				t.Fatalf("HTTP=%#v typed=%#v", httpResult, result)
			}
			if a, b := exportParityTree(t, httpOut), exportParityTree(t, typedOut); !reflect.DeepEqual(a, b) {
				t.Fatalf("dataset mismatch: HTTP=%#v typed=%#v", a, b)
			}
			mu.Lock()
			defer mu.Unlock()
			if len(events) != 6 {
				t.Fatalf("events = %#v", events)
			}
			for i := 0; i < 3; i++ {
				for _, key := range []string{"done", "total", "phase"} {
					if events[i][key] != events[i+3][key] {
						t.Fatalf("progress mismatch: %#v != %#v", events[i], events[i+3])
					}
				}
				for _, e := range []map[string]any{events[i], events[i+3]} {
					if _, ok := e["current"].(string); !ok || len(e) != 4 {
						t.Fatalf("progress shape = %#v", e)
					}
				}
			}
			if events[0]["phase"] != "listing" || events[1]["phase"] != "copying" || events[2]["phase"] != "writing_yaml" || events[2]["done"] != result.Total {
				t.Fatalf("progress = %#v", events)
			}
		})
	}
}

func TestExportServiceErrorsAndExistingDatasetPreserved(t *testing.T) {
	srv, _ := newExportTestServer(t)
	ctx := context.Background()
	for _, tc := range []struct {
		output string
		upTo   string
	}{
		{"", ""},
		{filepath.Join(t.TempDir(), "not-created"), "missing.jpg"},
	} {
		rec := doJSON(t, srv, http.MethodPost, "/export/run", map[string]any{"outputPath": tc.output, "upTo": tc.upTo})
		_, err := srv.ExportRun(ctx, tc.output, 0, tc.upTo)
		if rec.Code != http.StatusBadRequest || err == nil || err.Error() != decodeJSON[map[string]string](t, rec)["error"] {
			t.Fatalf("HTTP=%d %s typed=%v", rec.Code, rec.Body.String(), err)
		}
	}
	out := filepath.Join(t.TempDir(), "dataset")
	if _, err := srv.ExportRun(ctx, out, 0.2, ""); err != nil {
		t.Fatal(err)
	}
	before := exportParityTree(t, out)
	rec := doJSON(t, srv, http.MethodPost, "/export/run", map[string]any{"outputPath": out, "valRatio": 0.2})
	_, err := srv.ExportRun(ctx, out, 0.2, "")
	if rec.Code != http.StatusBadRequest || err == nil || err.Error() != decodeJSON[map[string]string](t, rec)["error"] || !strings.Contains(err.Error(), "already holds an exported dataset") {
		t.Fatalf("HTTP=%d %s typed=%v", rec.Code, rec.Body.String(), err)
	}
	if after := exportParityTree(t, out); !reflect.DeepEqual(before, after) {
		t.Fatal("existing dataset changed")
	}
}

func TestExportServiceProgressMonotonic(t *testing.T) {
	srv, _ := newTestServer(t)
	var got []map[string]any
	srv.SetEventSink(func(topic string, data map[string]any) {
		if topic != "export" {
			t.Errorf("topic = %q", topic)
		}
		got = append(got, data)
	})
	emitter := &exportProgressEmitter{server: srv}
	for _, p := range []exportpkg.Progress{
		{Phase: "listing"},
		{Done: 40, Total: 60, Current: "40.jpg", Phase: "copying"},
		{Done: 20, Total: 60, Current: "20.jpg", Phase: "copying"},
		{Done: 60, Total: 60, Current: "60.jpg", Phase: "copying"},
		{Done: 60, Total: 60, Phase: "writing_yaml"},
	} {
		emitter.emit(p)
	}
	if len(got) != 4 || got[1]["done"] != 40 || got[2]["done"] != 60 || got[3]["phase"] != "writing_yaml" {
		t.Fatalf("progress = %#v", got)
	}
}
