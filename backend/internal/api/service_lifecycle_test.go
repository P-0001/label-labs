package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"labellabs-backend/internal/cache"
	"labellabs-backend/internal/gpu"
	"labellabs-backend/internal/infer"
	"labellabs-backend/internal/label"
)

func TestServiceShutdownRejectsNewOperations(t *testing.T) {
	srv, dir := newTestServer(t)
	if _, err := srv.OpenFolder(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	srv.CloseFolder()
	ctx := context.Background()
	checks := map[string]func() error{
		"open":          func() error { _, err := srv.OpenFolder(ctx, dir); return err },
		"refresh":       func() error { _, err := srv.RefreshFolder(ctx); return err },
		"classes load":  func() error { _, err := srv.LoadClasses(ctx); return err },
		"classes save":  func() error { return srv.SaveClasses(ctx, nil) },
		"read":          func() error { _, err := srv.ReadLabels(ctx, "a.jpg", 10, 10); return err },
		"write":         func() error { _, err := srv.WriteLabels(ctx, "a.jpg", nil, 10, 10); return err },
		"batch":         func() error { _, err := srv.SaveLabelsBatch(ctx, "", nil); return err },
		"clear":         func() error { _, err := srv.ClearLabels(ctx); return err },
		"generate":      func() error { _, err := srv.GenerateEmptyLabels(ctx); return err },
		"delete":        func() error { return srv.DeleteImage(ctx, "a.jpg") },
		"reindex":       func() error { _, err := srv.ReindexClasses(ctx, 0); return err },
		"preview":       func() error { _, err := srv.ExportPreview(ctx, 0, ""); return err },
		"export":        func() error { _, err := srv.ExportRun(ctx, dir, 0, ""); return err },
		"load model":    func() error { _, err := srv.AILoadModel(ctx, "anything.onnx"); return err },
		"predict":       func() error { _, err := srv.AIPredict(ctx, "a.jpg", 0); return err },
		"predict batch": func() error { _, err := srv.AIPredictBatch(ctx, 0, false); return err },
		"unload":        func() error { return srv.AIUnload(ctx) },
		"tier":          func() error { return srv.AISelectTier(ctx, gpu.TierCPU) },
		"remove tier":   func() error { _, err := srv.AIRemoveTier(ctx, gpu.TierCPU); return err },
		"install":       func() error { return srv.AIInstallTier(ctx, gpu.TierCPU) },
		"image":         func() error { _, err := srv.Image(ctx, "a.jpg"); return err },
		"thumbnail":     func() error { _, err := srv.Thumbnail(ctx, "a.jpg"); return err },
		"thumbnails":    func() error { _, err := srv.Thumbnails(ctx, nil); return err },
		"prefetch":      func() error { return srv.Prefetch(ctx, 0) },
	}
	for name, check := range checks {
		t.Run(name, func(t *testing.T) {
			err := check()
			if !errors.Is(err, errServerStopping) && !errors.Is(err, context.Canceled) {
				t.Fatalf("admission: %v", err)
			}
		})
	}
	if lease := srv.folders.acquire(); lease != nil {
		lease.Release()
		t.Fatal("folder reopened after close")
	}
	_ = srv.AIStatus(ctx)
	if rec := doJSON(t, srv, http.MethodPost, "/folder/open", map[string]string{"path": dir}); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("HTTP admission: %d", rec.Code)
	}
}

func TestServiceCancelledCallerDoesNotMutate(t *testing.T) {
	srv, dir := newTestServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := srv.OpenFolder(ctx, dir); !errors.Is(err, context.Canceled) {
		t.Fatalf("open: %v", err)
	}
	if _, err := srv.OpenFolder(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	if err := srv.SaveClasses(ctx, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("save: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "classes.json")); !os.IsNotExist(err) {
		t.Fatalf("cancelled save created classes: %v", err)
	}
}

func TestServiceOpenCancelledWhileWaitingForTransition(t *testing.T) {
	srv, dir := newTestServer(t)
	srv.folders.transition.Lock()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := srv.OpenFolder(ctx, dir); done <- err }()
	cancel()
	srv.folders.transition.Unlock()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("queued open: %v", err)
	}
	if lease := srv.folders.acquire(); lease != nil {
		lease.Release()
		t.Fatal("cancelled open published a folder")
	}
}

func TestServiceBatchStopsWorkerAdmissionOnShutdown(t *testing.T) {
	srv, dir := newTestServer(t)
	if _, err := srv.OpenFolder(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	srv.SetEventSink(func(topic string, data map[string]any) {
		if topic == "save.batch" && data["done"] == 0 {
			srv.requestShutdown()
		}
	})
	_, err := srv.SaveLabelsBatch(context.Background(), "", []BatchLabelItem{{ImageName: "a.jpg", ImageWidth: 10, ImageHeight: 10}})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("batch admission: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "a.txt")); !os.IsNotExist(err) {
		t.Fatalf("cancelled batch wrote labels: %v", err)
	}
}

func TestServiceShutdownDrainsExportAndJournal(t *testing.T) {
	for _, clean := range []bool{true, false} {
		t.Run(map[bool]string{true: "clean", false: "unclean"}[clean], func(t *testing.T) {
			srv, dir := newExportTestServer(t)
			if _, err := srv.WriteLabels(context.Background(), "a.jpg", []*label.Label{{Type: "bbox", ClassID: 0, X1: 1, Y1: 1, X2: 5, Y2: 5}}, 10, 10); err != nil {
				t.Fatal(err)
			}
			entered, unblock := make(chan struct{}), make(chan struct{})
			var once sync.Once
			srv.SetEventSink(func(topic string, data map[string]any) {
				if topic == "export" {
					once.Do(func() { close(entered); <-unblock })
				}
			})
			out := filepath.Join(t.TempDir(), "dataset")
			exported := make(chan error, 1)
			go func() { _, err := srv.ExportRun(context.Background(), out, 0.2, ""); exported <- err }()
			select {
			case <-entered:
			case <-time.After(5 * time.Second):
				t.Fatal("export did not start")
			}
			closed := make(chan struct{})
			go func() {
				if clean {
					srv.CloseFolder()
				} else {
					srv.CloseFolderUnclean()
				}
				close(closed)
			}()
			<-srv.ShutdownRequested()
			select {
			case <-closed:
				t.Fatal("close did not drain export")
			default:
			}
			close(unblock)
			if err := <-exported; err != nil {
				t.Fatal(err)
			}
			select {
			case <-closed:
			case <-time.After(5 * time.Second):
				t.Fatal("close failed to drain")
			}
			if _, err := os.Stat(filepath.Join(out, "data.yaml")); err != nil {
				t.Fatal(err)
			}
			next := New("test-token", srv.folders.journalDir, t.TempDir())
			t.Cleanup(next.CloseFolder)
			opened, err := next.OpenFolder(context.Background(), dir)
			if err != nil {
				t.Fatal(err)
			}
			if clean && len(opened.Recovered) != 0 || !clean && len(opened.Recovered) == 0 {
				t.Fatalf("clean=%v recovery=%v", clean, opened.Recovered)
			}
		})
	}
}

func TestServiceShutdownDrainsStream(t *testing.T) {
	srv, dir := newMediaTestServer(t)
	srv.imageLRU = cache.NewImageLRU(1, 1, 1)
	if _, err := srv.OpenFolder(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	result, err := srv.Image(context.Background(), "a.jpg")
	if err != nil {
		t.Fatal(err)
	}
	defer result.Close()
	closed := make(chan struct{})
	go func() { srv.CloseFolder(); close(closed) }()
	<-srv.ShutdownRequested()
	if _, err := result.Reader().Read(make([]byte, 1)); !errors.Is(err, context.Canceled) {
		t.Fatalf("shutdown stream: %v", err)
	}
	select {
	case <-closed:
		t.Fatal("close released stream early")
	default:
	}
	if err := result.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("close failed to drain stream")
	}
}

func TestHTTPGenerationCancellationBeforeAIAndMediaAdmission(t *testing.T) {
	for _, path := range []string{"/ai/predict", "/ai/predict-batch", "/thumbs", "/prefetch"} {
		t.Run(path, func(t *testing.T) {
			srv, dir := newTestServer(t)
			if _, err := srv.OpenFolder(context.Background(), dir); err != nil {
				t.Fatal(err)
			}
			lease := srv.folders.acquire()
			generationCtx := lease.Context()
			lease.Release()
			closed := make(chan error, 1)
			body := &folderParityHookReader{Reader: strings.NewReader(`{"image_name":"a.jpg","names":["a.jpg"],"index":0}`)}
			body.hook = func() { go func() { closed <- srv.folders.CloseCurrent() }(); <-generationCtx.Done() }
			req := httptest.NewRequest(http.MethodPost, path, body)
			req.Header.Set("Authorization", "Bearer test-token")
			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, req)
			want := http.StatusServiceUnavailable
			if strings.HasPrefix(path, "/ai/") {
				want = http.StatusRequestTimeout
			}
			if rec.Code != want {
				t.Fatalf("retired request: %d %s", rec.Code, rec.Body.String())
			}
			if err := <-closed; err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestServiceGenerationAndShutdownWaitForNativeBatch(t *testing.T) {
	for _, shutdown := range []bool{false, true} {
		t.Run(map[bool]string{true: "shutdown", false: "switch"}[shutdown], func(t *testing.T) {
			srv, dir := newMediaTestServer(t)
			if _, err := srv.OpenFolder(context.Background(), dir); err != nil {
				t.Fatal(err)
			}
			ctx, lease, release, err := srv.serviceFolder(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			entered, unblock := make(chan struct{}), make(chan struct{})
			p := &aiBatchTestPredictor{manager: srv.ai}
			p.run = func(infer.Prepared, float32) ([]infer.Label, []string, error) {
				close(entered)
				<-unblock
				return nil, nil, nil
			}
			done := make(chan error, 1)
			go func() { defer release(); _, err := srv.aiPredictBatch(ctx, lease.Store(), 0, false, p); done <- err }()
			<-entered
			transitioned := make(chan error, 1)
			next := t.TempDir()
			go func() {
				if shutdown {
					srv.CloseFolder()
					transitioned <- nil
				} else {
					_, err := srv.OpenFolder(context.Background(), next)
					transitioned <- err
				}
			}()
			<-ctx.Done()
			select {
			case <-done:
				t.Fatal("native run released early")
			default:
			}
			if err := srv.ai.Unload(); !errors.Is(err, infer.ErrAIBusy) {
				t.Fatalf("native gate: %v", err)
			}
			close(unblock)
			select {
			case err := <-done:
				if err == nil || err.Error() != "ai_cancelled" {
					t.Fatalf("batch: %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("batch did not drain")
			}
			if p.runs.Load() != 1 {
				t.Fatalf("native runs=%d", p.runs.Load())
			}
			select {
			case err := <-transitioned:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("transition did not drain native call")
			}
		})
	}
}

// blockingPreparer blocks in PrepareTier until its context is cancelled,
// like WinMLEpEnsureReady waiting on a Store download.
type blockingPreparer struct{ entered chan struct{} }

func (p *blockingPreparer) PrepareTier(ctx context.Context, _ gpu.Tier) error {
	close(p.entered)
	<-ctx.Done()
	return ctx.Err()
}

func TestInstallTierImmediateForBuiltInTiers(t *testing.T) {
	srv, _ := newTestServer(t)
	for _, tier := range []gpu.Tier{gpu.TierCPU, gpu.TierDirectML} {
		p := &blockingPreparer{entered: make(chan struct{})}
		if err := srv.installTier(context.Background(), tier, p); err != nil {
			t.Fatalf("%s: %v", tier, err)
		}
		select {
		case <-p.entered:
			t.Fatalf("%s must not call PrepareTier", tier)
		default:
		}
	}
	for _, tier := range []gpu.Tier{"", "cuda", "tpu"} {
		if err := srv.installTier(context.Background(), tier, &blockingPreparer{}); !errors.Is(err, gpu.ErrTierUnknown) {
			t.Fatalf("%q: %v", tier, err)
		}
	}
}

func TestInstallCancellationDrains(t *testing.T) {
	for _, shutdown := range []bool{false, true} {
		t.Run(map[bool]string{true: "shutdown", false: "explicit"}[shutdown], func(t *testing.T) {
			srv, _ := newTestServer(t)
			p := &blockingPreparer{entered: make(chan struct{})}
			done := make(chan error, 1)
			go func() { done <- srv.installTier(context.Background(), gpu.TierWinML, p) }()
			<-p.entered
			if !srv.AIStatus(context.Background()).Installing {
				t.Fatal("status must report installing")
			}
			if err := srv.installTier(context.Background(), gpu.TierWinML, p); !errors.Is(err, gpu.ErrInstallInProgress) {
				t.Fatalf("concurrent install: %v", err)
			}
			closed := make(chan struct{})
			if shutdown {
				go func() { srv.CloseFolder(); close(closed) }()
			} else {
				srv.AICancelInstall(context.Background())
			}
			select {
			case err := <-done:
				if !errors.Is(err, gpu.ErrInstallCancelled) {
					t.Fatalf("install: %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("cancellation lost")
			}
			if shutdown {
				select {
				case <-closed:
				case <-time.After(5 * time.Second):
					t.Fatal("close did not drain install")
				}
			}
			if srv.AIStatus(context.Background()).Installing {
				t.Fatal("installing flag stuck")
			}
		})
	}
}

func TestEventSinkDetachWaitsForDelivery(t *testing.T) {
	srv, _ := newTestServer(t)
	entered, unblock := make(chan struct{}), make(chan struct{})
	srv.SetEventSink(func(string, map[string]any) { close(entered); <-unblock })
	go srv.Broadcast("folder", map[string]any{"done": 1})
	<-entered
	detached := make(chan struct{})
	go func() { srv.SetEventSink(nil); close(detached) }()
	select {
	case <-detached:
		t.Fatal("sink detached during delivery")
	default:
	}
	close(unblock)
	select {
	case <-detached:
	case <-time.After(5 * time.Second):
		t.Fatal("sink detach blocked")
	}
	srv.Broadcast("folder", map[string]any{"done": 2})
}
