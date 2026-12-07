package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	_ "unsafe"

	"labellabs-backend/internal/folder"
	"labellabs-backend/internal/gpu"
	"labellabs-backend/internal/infer"
	"labellabs-backend/internal/parallel"
)

//go:linkname converterURL labellabs-backend/internal/infer.converterURL
var converterURL string

func TestAITransportNoFolderParity(t *testing.T) {
	srv, _ := newTestServer(t)
	for _, batch := range []bool{false, true} {
		path := "/ai/predict"
		var err error
		if batch {
			path = "/ai/predict-batch"
			_, err = srv.AIPredictBatch(context.Background(), defaultAIConfidence, true)
		} else {
			_, err = srv.AIPredict(context.Background(), "a.jpg", defaultAIConfidence)
		}
		rec := doJSON(t, srv, http.MethodPost, path, map[string]any{})
		body := decodeJSON[map[string]any](t, rec)
		if rec.Code != http.StatusBadRequest || body["error"] != "No folder opened" {
			t.Fatalf("HTTP %s: %d %s", path, rec.Code, rec.Body.String())
		}
		if err == nil || err.Error() != body["error"] {
			t.Errorf("typed %s error = %v, want %v", path, err, body["error"])
		}
	}
}

func TestAITransportEmptyTierValidationBeforeGate(t *testing.T) {
	srv, _ := newTestServer(t)
	release, err := srv.ai.BeginJob()
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	rec := doJSON(t, srv, http.MethodPost, "/ai/select-tier", map[string]string{"tier": ""})
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "tier_unknown") {
		t.Fatalf("HTTP empty tier: %d %s", rec.Code, rec.Body.String())
	}
	if err := srv.AISelectTier(context.Background(), ""); !errors.Is(err, gpu.ErrTierUnknown) {
		t.Fatalf("typed empty tier = %v, want tier_unknown", err)
	}
}

func TestAITransportValidationParity(t *testing.T) {
	srv, dir := newTestServer(t)
	// The .pt case below would otherwise download the real converter.
	oldConverterURL := converterURL
	converterURL = "://invalid"
	t.Cleanup(func() { converterURL = oldConverterURL })
	if _, err := srv.OpenFolder(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"", "../a.jpg", `..\a.jpg`, "a/b.jpg"} {
		rec := doJSON(t, srv, http.MethodPost, "/ai/predict", map[string]any{"image_name": name})
		_, err := srv.AIPredict(context.Background(), name, 0)
		if rec.Code != http.StatusBadRequest || err == nil || err.Error() != "image_not_found" || decodeJSON[map[string]any](t, rec)["error"] != err.Error() {
			t.Fatalf("name %q: HTTP %d %s; typed %v", name, rec.Code, rec.Body.String(), err)
		}
	}
	if runtime.GOOS != "windows" {
		return
	}
	for _, batch := range []bool{false, true} {
		path, status := "/ai/predict", http.StatusInternalServerError
		var err error
		if batch {
			path, status = "/ai/predict-batch", http.StatusBadRequest
			_, err = srv.AIPredictBatch(context.Background(), 0, false)
		} else {
			_, err = srv.AIPredict(context.Background(), "a.jpg", 0)
		}
		rec := doJSON(t, srv, http.MethodPost, path, map[string]any{"image_name": "a.jpg"})
		if rec.Code != status || err == nil || err.Error() != "no_model_loaded" || decodeJSON[map[string]any](t, rec)["error"] != err.Error() {
			t.Fatalf("%s: HTTP %d %s; typed %v", path, rec.Code, rec.Body.String(), err)
		}
		if err := srv.AIUnload(context.Background()); err != nil {
			t.Fatalf("gate leaked: %v", err)
		}
	}
	for _, path := range []string{"", "bad.txt", filepath.Join(dir, "missing.onnx"), filepath.Join(dir, "fixture.pt")} {
		if strings.HasSuffix(path, ".pt") {
			if err := os.WriteFile(path, []byte("not executed"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		rec := doJSON(t, srv, http.MethodPost, "/ai/load-model", map[string]string{"path": path})
		_, err := srv.AILoadModel(context.Background(), path)
		if rec.Code != http.StatusBadRequest || err == nil || decodeJSON[map[string]any](t, rec)["error"] != err.Error() {
			t.Fatalf("load %q: HTTP %d %s; typed %v", path, rec.Code, rec.Body.String(), err)
		}
	}
}

func TestAIHTTPNoFolderPrecedesMalformedBody(t *testing.T) {
	srv, _ := newTestServer(t)
	for _, path := range []string{"/ai/predict", "/ai/predict-batch"} {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader("{"))
		req.Header.Set("Authorization", "Bearer test-token")
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest || decodeJSON[map[string]any](t, rec)["error"] != "No folder opened" {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body.String())
		}
	}
}

func TestAITypedGateAndStatusParity(t *testing.T) {
	srv, dir := newTestServer(t)
	if _, err := srv.OpenFolder(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	model := filepath.Join(t.TempDir(), "fixture.onnx")
	if err := os.WriteFile(model, []byte("not executed"), 0600); err != nil {
		t.Fatal(err)
	}
	release, err := srv.ai.BeginJob()
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	ctx := context.Background()
	_, loadErr := srv.AILoadModel(ctx, model)
	_, predictErr := srv.AIPredict(ctx, "a.jpg", 0)
	_, batchErr := srv.AIPredictBatch(ctx, 0, false)
	_, removeErr := srv.AIRemoveTier(ctx, gpu.TierDirectML)
	for _, err := range []error{loadErr, predictErr, batchErr, removeErr, srv.AIUnload(ctx), srv.AISelectTier(ctx, gpu.TierCPU)} {
		if !errors.Is(err, infer.ErrAIBusy) {
			t.Errorf("typed gated operation = %v", err)
		}
	}
	status := srv.AIStatus(ctx)
	rec := doJSON(t, srv, http.MethodGet, "/ai/status", nil)
	if rec.Code != http.StatusOK || !reflect.DeepEqual(decodeJSON[AIStatusResult](t, rec), status) {
		t.Fatalf("status: %d %s, want %+v", rec.Code, rec.Body.String(), status)
	}
	b, err := json.Marshal(AIPredictResult{})
	if err != nil || string(b) != `{"labels":null,"class_names":null}` {
		t.Fatalf("nullable prediction arrays changed: %s %v", b, err)
	}
}

type aiBatchTestPredictor struct {
	manager  *infer.Manager
	prepare  func(image.Image) (infer.Prepared, error)
	run      func(infer.Prepared, float32) ([]infer.Label, []string, error)
	prepares atomic.Int64
	runs     atomic.Int64
}

func TestAIBatchWorkersByDevice(t *testing.T) {
	workers := parallel.Workers()
	if got := aiBatchWorkers(gpu.TierCPU); got != min(2, workers) {
		t.Fatalf("CPU workers = %d, want %d", got, min(2, workers))
	}
	for _, tier := range []gpu.Tier{gpu.TierDirectML, gpu.TierWinML} {
		if got := aiBatchWorkers(tier); got != workers {
			t.Fatalf("%s workers = %d, want %d", tier, got, workers)
		}
	}
}

func (p *aiBatchTestPredictor) BeginJob() (func(), error)    { return p.manager.BeginJob() }
func (p *aiBatchTestPredictor) InputSize() (int, int, error) { return 2048, 2048, nil }
func (p *aiBatchTestPredictor) Prepare(img image.Image) (infer.Prepared, error) {
	p.prepares.Add(1)
	if p.prepare != nil {
		return p.prepare(img)
	}
	return infer.Prepared{}, nil
}
func (p *aiBatchTestPredictor) RunPrepared(in infer.Prepared, confidence float32) ([]infer.Label, []string, error) {
	p.runs.Add(1)
	if p.run != nil {
		return p.run(in, confidence)
	}
	return nil, nil, nil
}

func aiBatchFixture(t *testing.T, n int) (*Server, *folder.Store) {
	t.Helper()
	srv, _ := newTestServer(t)
	dir := t.TempDir()
	for i := 0; i < n; i++ {
		f, err := os.Create(filepath.Join(dir, fmt.Sprintf("%02d.png", i)))
		if err != nil {
			t.Fatal(err)
		}
		err = png.Encode(f, image.NewRGBA(image.Rect(0, 0, 2, 3)))
		closeErr := f.Close()
		if err != nil || closeErr != nil {
			t.Fatalf("fixture: %v %v", err, closeErr)
		}
	}
	if _, err := srv.OpenFolder(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	lease := srv.folders.acquire()
	t.Cleanup(lease.Release)
	return srv, lease.Store()
}

func TestAIBatchSharedPipelineResultsAndFailures(t *testing.T) {
	for _, mode := range []string{"success", "decode", "prepare", "run", "skip"} {
		t.Run(mode, func(t *testing.T) {
			srv, st := aiBatchFixture(t, 12)
			p := &aiBatchTestPredictor{manager: srv.ai}
			if mode == "decode" {
				if err := os.WriteFile(filepath.Join(st.Dir, "00.png"), []byte("broken"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "prepare" {
				p.prepare = func(image.Image) (infer.Prepared, error) { return infer.Prepared{}, errors.New("prepare failed") }
			}
			p.run = func(infer.Prepared, float32) ([]infer.Label, []string, error) {
				if err := srv.ai.Unload(); !errors.Is(err, infer.ErrAIBusy) {
					t.Errorf("batch did not hold gate: %v", err)
				}
				if mode == "run" {
					return nil, nil, errors.New("run failed")
				}
				return nil, nil, nil
			}
			if mode == "skip" {
				if err := os.WriteFile(filepath.Join(st.Dir, "00.txt"), []byte("0 0.5 0.5 0.2 0.2\n"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			var events []map[string]any
			srv.SetEventSink(func(topic string, payload map[string]any) {
				if topic == "ai.batch" {
					events = append(events, payload)
				}
			})
			result, err := srv.aiPredictBatch(context.Background(), st, 0, mode == "skip", p)
			if err != nil {
				t.Fatal(err)
			}
			total, processed, failures := 12, 12, 0
			switch mode {
			case "decode":
				processed, failures = 11, 1
			case "prepare", "run":
				processed, failures = 0, 12
			case "skip":
				total, processed = 11, 11
			}
			if result["total"] != total || result["processed"] != processed || result["errors"] != failures || result["cancelled"] != false {
				t.Fatalf("result = %v", result)
			}
			items := result["items"].([]map[string]any)
			if items == nil || len(items) != processed {
				t.Fatalf("items = %v", items)
			}
			for _, item := range items {
				if item["image_width"] != 2 || item["image_height"] != 3 || len(item) != 5 {
					t.Fatalf("item shape = %v", item)
				}
			}
			last := -1
			for _, event := range events {
				done := event["done"].(int)
				if done < last || event["total"] != total || event["ipps"].(float64) < 0 {
					t.Fatalf("progress regressed: %v", events)
				}
				last = done
			}
			final := events[len(events)-1]
			if events[0]["done"] != 0 || events[0]["current"] != nil || final["done"] != total || final["current"] != nil || final["errors"] != failures || final["processed"] != processed || final["cancelled"] != false {
				t.Fatalf("progress boundary shape = %v", events)
			}
			if err := srv.AIUnload(context.Background()); err != nil {
				t.Fatalf("gate leaked: %v", err)
			}
		})
	}
}

func TestAIBatchCancellationDrainsAndWaitsForRun(t *testing.T) {
	srv, st := aiBatchFixture(t, 24)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	entered, unblock := make(chan struct{}), make(chan struct{})
	defer close(unblock)
	p := &aiBatchTestPredictor{manager: srv.ai}
	p.run = func(_ infer.Prepared, confidence float32) ([]infer.Label, []string, error) {
		if confidence != 0 {
			t.Errorf("explicit zero confidence changed: %v", confidence)
		}
		close(entered)
		<-unblock
		return nil, nil, nil
	}
	type outcome struct {
		result map[string]any
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		result, err := srv.aiPredictBatch(ctx, st, 0, false, p)
		done <- outcome{result, err}
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("run did not start")
	}
	cancel()
	select {
	case <-done:
		t.Fatal("batch returned before active run finished")
	case <-time.After(20 * time.Millisecond):
	}
	if err := srv.ai.Unload(); !errors.Is(err, infer.ErrAIBusy) {
		t.Fatalf("cancel released gate before run finished: %v", err)
	}
	unblock <- struct{}{}
	select {
	case got := <-done:
		if got.err == nil || got.err.Error() != "ai_cancelled" || got.result["cancelled"] != true || got.result["processed"] != 1 || got.result["errors"] != 0 || p.runs.Load() != 1 || p.prepares.Load() >= 24 {
			t.Fatalf("cancelled outcome: %v %v; prepares %d runs %d", got.result, got.err, p.prepares.Load(), p.runs.Load())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancelled batch failed to drain budget/queue")
	}
	if err := srv.AIUnload(context.Background()); err != nil {
		t.Fatalf("drained batch retained gate: %v", err)
	}
}

func TestAIBatchPreCancelledAndEmptyResults(t *testing.T) {
	for _, cancelled := range []bool{false, true} {
		srv, st := aiBatchFixture(t, 0)
		p := &aiBatchTestPredictor{manager: srv.ai}
		ctx, cancel := context.WithCancel(context.Background())
		if cancelled {
			cancel()
		}
		result, err := srv.aiPredictBatch(ctx, st, defaultAIConfidence, true, p)
		cancel()
		if cancelled && (err == nil || err.Error() != "ai_cancelled") || !cancelled && err != nil {
			t.Fatalf("cancelled %v: %v", cancelled, err)
		}
		items := result["items"].([]map[string]any)
		if items == nil || len(items) != 0 || result["total"] != 0 || result["processed"] != 0 || result["errors"] != 0 || result["cancelled"] != cancelled || p.prepares.Load() != 0 || p.runs.Load() != 0 {
			t.Fatalf("empty result: %v", result)
		}
	}
}

func TestAIInstallProgressPayloadParity(t *testing.T) {
	for _, tc := range []struct {
		progress gpu.Progress
		want     map[string]any
	}{
		{gpu.Progress{Type: "start"}, map[string]any{"type": "start"}},
		{gpu.Progress{Type: "log", Line: "line"}, map[string]any{"type": "log", "line": "line"}},
		{gpu.Progress{Type: "progress", Stage: "downloading"}, map[string]any{"type": "progress", "stage": "downloading", "pct": 0, "bytes": int64(0), "total": int64(0)}},
		{gpu.Progress{Type: "done", Stage: "installing", Pct: 100, Bytes: 10, Total: 10}, map[string]any{"type": "done", "stage": "installing", "pct": 100, "bytes": int64(10), "total": int64(10)}},
	} {
		if got := progressPayload(tc.progress); !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("progress payload = %#v, want %#v", got, tc.want)
		}
	}
}

func TestHTTPAIStatusIsCPUReadyWithoutInstall(t *testing.T) {
	srv, _ := newTestServer(t)
	rec := doJSON(t, srv, http.MethodGet, "/ai/status", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status failed: %d %s", rec.Code, rec.Body.String())
	}
	status := decodeJSON[AIStatusResult](t, rec)
	if status.Device != gpu.TierCPU || status.ActiveTier != gpu.TierCPU {
		t.Fatalf("unexpected AI status: %+v", status)
	}
}

func TestAITiersFromCapabilityReport(t *testing.T) {
	ids := func(ts []aiTier) string {
		var s []string
		for _, tr := range ts {
			s = append(s, string(tr.ID))
		}
		return strings.Join(s, ",")
	}

	none := aiTiers(gpu.Report{Source: "none"}, nil, gpu.TierCPU)
	if ids(none) != "cpu,directml,winml" {
		t.Fatalf("tier order/ids changed: %s", ids(none))
	}
	if !none[0].Available || !none[0].Installed || !none[0].Active || none[1].Available || none[2].Available {
		t.Fatalf("no-GPU old-OS machine should offer CPU only: %+v", none)
	}
	if none[1].Reason == "" || none[2].Reason == "" {
		t.Fatalf("unavailable tiers must carry a reason: %+v", none)
	}
	for _, tr := range none {
		if tr.SizeMB != 0 {
			t.Fatalf("nothing is downloaded, size_mb must be 0: %+v", tr)
		}
	}

	dx := aiTiers(gpu.Report{Source: "dxgi", HasDX12: true, WindowsBuild: 22631}, nil, gpu.TierCPU)
	if !dx[1].Available || dx[2].Available || dx[1].Reason != "" {
		t.Fatalf("DX12 on pre-24H2 should offer DirectML but not Windows ML: %+v", dx)
	}

	ready := func(tr gpu.Tier) (bool, string) {
		switch tr {
		case gpu.TierCPU, gpu.TierDirectML:
			return true, ""
		case gpu.TierWinML:
			return true, "NvTensorRtRtxExecutionProvider"
		}
		return false, ""
	}
	wm := aiTiers(gpu.Report{Source: "dxgi", HasDX12: true, WindowsBuild: 26100}, ready, gpu.TierWinML)
	if !wm[1].Installed || wm[1].Active || !wm[2].Available || !wm[2].Installed || !wm[2].Active || wm[0].Active {
		t.Fatalf("ready+selected Windows ML should be reported active: %+v", wm)
	}
	if wm[2].Detail != "NvTensorRtRtxExecutionProvider" || wm[2].Reason != "" {
		t.Fatalf("winml detail should carry the EP name: %+v", wm[2])
	}
	notReady := func(tr gpu.Tier) (bool, string) {
		return tr != gpu.TierWinML, map[bool]string{true: "", false: "no provider"}[tr != gpu.TierWinML]
	}
	nr := aiTiers(gpu.Report{WindowsBuild: 26200}, notReady, gpu.TierCPU)
	if !nr[2].Available || nr[2].Installed || nr[2].Detail != "no provider" {
		t.Fatalf("available but not ready Windows ML: %+v", nr[2])
	}

	wmi := aiTiers(gpu.Report{Source: "wmi", HasNvidia: true}, nil, gpu.TierCPU)
	if wmi[1].Available || !strings.Contains(wmi[1].Reason, "wmi") {
		t.Fatalf("WMI fallback cannot vouch for DX12 and should say so: %+v", wmi)
	}
}

func TestDeviceName(t *testing.T) {
	for _, c := range []struct {
		tier gpu.Tier
		ep   string
		want string
	}{
		{gpu.TierCPU, "", "CPU"}, {gpu.TierDirectML, "", "GPU (DirectML)"},
		{gpu.TierWinML, "", "Windows ML"}, {gpu.TierWinML, "OpenVINOExecutionProvider", "Windows ML (OpenVINOExecutionProvider)"},
		{"", "", "CPU"},
	} {
		if got := deviceName(c.tier, c.ep); got != c.want {
			t.Errorf("deviceName(%q,%q) = %q, want %q", c.tier, c.ep, got, c.want)
		}
	}
}

func TestHTTPAddonRoutesValidate(t *testing.T) {
	srv, _ := newTestServer(t)

	rec := doJSON(t, srv, http.MethodPost, "/ai/install-addon", map[string]string{"tier": "tpu"})
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "tier_unknown") {
		t.Fatalf("unknown tier: %d %s", rec.Code, rec.Body.String())
	}
	if runtime.GOOS != "windows" {
		for _, tier := range []string{"directml", "winml"} {
			rec = doJSON(t, srv, http.MethodPost, "/ai/select-tier", map[string]string{"tier": tier})
			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "execution provider") {
				t.Fatalf("select %s off Windows: %d %s", tier, rec.Code, rec.Body.String())
			}
			rec = doJSON(t, srv, http.MethodPost, "/ai/install-addon", map[string]string{"tier": tier})
			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "execution provider") {
				t.Fatalf("install %s off Windows: %d %s", tier, rec.Code, rec.Body.String())
			}
		}
	} else {
		rec = doJSON(t, srv, http.MethodPost, "/ai/install-addon", map[string]string{"tier": "directml"})
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"directml"`) {
			t.Fatalf("install directml: %d %s", rec.Code, rec.Body.String())
		}
		rec = doJSON(t, srv, http.MethodPost, "/ai/select-tier", map[string]string{"tier": "directml"})
		if rec.Code != http.StatusOK {
			t.Fatalf("select directml: %d %s", rec.Code, rec.Body.String())
		}
	}
	rec = doJSON(t, srv, http.MethodPost, "/ai/install-addon", map[string]string{"tier": "cuda"})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("cuda is gone: %d %s", rec.Code, rec.Body.String())
	}
	rec = doJSON(t, srv, http.MethodPost, "/ai/select-tier", map[string]string{"tier": "cpu"})
	if rec.Code != http.StatusOK {
		t.Fatalf("select cpu: %d %s", rec.Code, rec.Body.String())
	}
	rec = doJSON(t, srv, http.MethodDelete, "/ai/addon/cpu", nil)
	wantCPUDelete := http.StatusBadRequest
	if runtime.GOOS != "windows" {
		wantCPUDelete = http.StatusOK
	}
	if rec.Code != wantCPUDelete {
		t.Fatalf("cpu must not be removable: %d %s", rec.Code, rec.Body.String())
	}
	rec = doJSON(t, srv, http.MethodDelete, "/ai/addon/directml", nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("directml is built in and not removable: %d %s", rec.Code, rec.Body.String())
	}
	rec = doJSON(t, srv, http.MethodDelete, "/ai/addon/winml", nil)
	wantWinML := http.StatusOK
	if runtime.GOOS != "windows" {
		wantWinML = http.StatusBadRequest
	}
	if rec.Code != wantWinML {
		t.Fatalf("winml removal only deselects: %d %s", rec.Code, rec.Body.String())
	}
	rec = doJSON(t, srv, http.MethodPost, "/ai/install-cancel", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("cancel when idle: %d", rec.Code)
	}

	rec = doJSON(t, srv, http.MethodGet, "/ai/status", nil)
	status := decodeJSON[struct {
		ActiveTier string `json:"active_tier"`
		Device     string `json:"device"`
	}](t, rec)
	if status.ActiveTier != "cpu" || status.Device != "cpu" {
		t.Fatalf("status should report cpu tier: %+v", status)
	}
}

func TestHTTPAIGPUCheckReportsTiers(t *testing.T) {
	srv, _ := newTestServer(t)
	rec := doJSON(t, srv, http.MethodGet, "/ai/gpu-check", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("gpu-check failed: %d %s", rec.Code, rec.Body.String())
	}
	body := decodeJSON[struct {
		Source string        `json:"source"`
		GPUs   []gpu.Adapter `json:"gpus"`
		Tiers  []aiTier      `json:"tiers"`
	}](t, rec)
	if body.Source == "" || body.GPUs == nil || len(body.Tiers) != 3 {
		t.Fatalf("gpu-check shape wrong: %s", rec.Body.String())
	}
}

func TestHTTPAILoadPTNeedsBundledConverter(t *testing.T) {
	oldConverterURL := converterURL
	converterURL = "://invalid"
	t.Cleanup(func() { converterURL = oldConverterURL })
	srv, _ := newTestServer(t)
	model := filepath.Join(t.TempDir(), "best.pt")
	if err := os.WriteFile(model, []byte("dummy"), 0o644); err != nil {
		t.Fatal(err)
	}
	rec := doJSON(t, srv, http.MethodPost, "/ai/load-model", map[string]string{"path": model})
	wantError := "converter_download_failed"
	switch runtime.GOOS + "/" + runtime.GOARCH {
	case "windows/amd64", "windows/arm64", "linux/amd64", "darwin/arm64":
	default:
		// pt-converter has no build here, so a .pt is rejected for the
		// platform rather than being blamed on the file itself.
		wantError = "pt_unsupported_platform"
	}
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), wantError) {
		t.Fatalf("expected %s, got %d %s", wantError, rec.Code, rec.Body.String())
	}
}

func TestHTTPAIUnloadReturns409WhenBusy(t *testing.T) {
	srv, _ := newTestServer(t)
	release, err := srv.ai.BeginJob()
	if err != nil {
		t.Fatalf("BeginJob: %v", err)
	}
	defer release()
	rec := doJSON(t, srv, http.MethodPost, "/ai/unload", nil)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "ai_busy") {
		t.Fatalf("expected 409 ai_busy, got %d %s", rec.Code, rec.Body.String())
	}
}

func TestHTTPAILoadModelReturns409WhenBusy(t *testing.T) {
	srv, _ := newTestServer(t)
	model := filepath.Join(t.TempDir(), "model.onnx")
	if err := os.WriteFile(model, []byte("dummy"), 0o644); err != nil {
		t.Fatal(err)
	}
	release, err := srv.ai.BeginJob()
	if err != nil {
		t.Fatalf("BeginJob: %v", err)
	}
	defer release()
	rec := doJSON(t, srv, http.MethodPost, "/ai/load-model", map[string]string{"path": model})
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "ai_busy") {
		t.Fatalf("expected 409 ai_busy, got %d %s", rec.Code, rec.Body.String())
	}
}

func TestHTTPAIPredictBatchReturns409WhenBusy(t *testing.T) {
	srv, imgDir := newTestServer(t)
	rec := doJSON(t, srv, http.MethodPost, "/folder/open", map[string]string{"path": imgDir})
	if rec.Code != http.StatusOK {
		t.Fatalf("open folder: %d %s", rec.Code, rec.Body.String())
	}
	release, err := srv.ai.BeginJob()
	if err != nil {
		t.Fatalf("BeginJob: %v", err)
	}
	defer release()
	rec = doJSON(t, srv, http.MethodPost, "/ai/predict-batch", map[string]any{"skip_labeled": false})
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "ai_busy") {
		t.Fatalf("expected 409 ai_busy, got %d %s", rec.Code, rec.Body.String())
	}
}

func TestHTTPAIPredictReturns409BeforeDecode(t *testing.T) {
	srv, imgDir := newTestServer(t)
	rec := doJSON(t, srv, http.MethodPost, "/folder/open", map[string]string{"path": imgDir})
	if rec.Code != http.StatusOK {
		t.Fatalf("open folder: %d %s", rec.Code, rec.Body.String())
	}
	release, err := srv.ai.BeginJob()
	if err != nil {
		t.Fatalf("BeginJob: %v", err)
	}
	defer release()
	rec = doJSON(t, srv, http.MethodPost, "/ai/predict", map[string]string{"image_name": "a.jpg"})
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "ai_busy") {
		t.Fatalf("expected 409 ai_busy before decode, got %d %s", rec.Code, rec.Body.String())
	}
}

func TestHTTPAISelectTierReturns409WhenBusy(t *testing.T) {
	srv, _ := newTestServer(t)
	release, err := srv.ai.BeginJob()
	if err != nil {
		t.Fatalf("BeginJob: %v", err)
	}
	defer release()
	rec := doJSON(t, srv, http.MethodPost, "/ai/select-tier", map[string]string{"tier": "cpu"})
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "ai_busy") {
		t.Fatalf("expected 409 ai_busy, got %d %s", rec.Code, rec.Body.String())
	}
}

func TestHTTPAIRemoveAddonReturns409WhenBusy(t *testing.T) {
	srv, _ := newTestServer(t)
	release, err := srv.ai.BeginJob()
	if err != nil {
		t.Fatalf("BeginJob: %v", err)
	}
	defer release()
	rec := doJSON(t, srv, http.MethodDelete, "/ai/addon/directml", nil)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "ai_busy") {
		t.Fatalf("expected 409 ai_busy, got %d %s", rec.Code, rec.Body.String())
	}
}

func TestHTTPAIStatusReadableWhileBusy(t *testing.T) {
	srv, _ := newTestServer(t)
	release, err := srv.ai.BeginJob()
	if err != nil {
		t.Fatalf("BeginJob: %v", err)
	}
	defer release()
	rec := doJSON(t, srv, http.MethodGet, "/ai/status", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status must remain readable while busy: %d %s", rec.Code, rec.Body.String())
	}
}
