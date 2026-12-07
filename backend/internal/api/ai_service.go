package api

// Typed AI operations are the transport-neutral seam used by native hosts.
// The HTTP handlers remain responsible only for decoding and status mapping.

import (
	"context"
	"errors"
	"fmt"
	"image"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"labellabs-backend/internal/folder"
	"labellabs-backend/internal/gpu"
	"labellabs-backend/internal/infer"
	"labellabs-backend/internal/logging"
	"labellabs-backend/internal/parallel"
)

// AIStatusResult is shared by the Wails binding and GET /ai/status. ActiveTier
// is what the user selected; Device is what inference actually runs on — they
// differ after a fallback.
type AIStatusResult struct {
	Loaded             bool     `json:"loaded"`
	ModelPath          string   `json:"model_path"`
	Device             gpu.Tier `json:"device"`
	DeviceName         string   `json:"device_name"`
	FallbackReason     string   `json:"fallback_reason,omitempty"`
	Installing         bool     `json:"installing"`
	ActiveTier         gpu.Tier `json:"active_tier"`
	ConverterInstalled bool     `json:"converter_installed"`
}

// AIPredictResult holds the predicted labels and the model's class names.
type AIPredictResult struct {
	Labels     []infer.Label `json:"labels"`
	ClassNames []string      `json:"class_names"`
}

// AIStatus returns the current model and runtime state without touching the
// folder or acquiring the inference job gate.
func (s *Server) AIStatus(_ context.Context) AIStatusResult {
	loaded, modelPath := s.ai.Status()
	device, fallback := s.ai.Device()
	active := s.addons.Active()
	if device == "" {
		active = ""
	}
	return AIStatusResult{Loaded: loaded, ModelPath: modelPath, Device: device,
		DeviceName: s.deviceLabel(device), FallbackReason: fallback,
		Installing: s.installing.Load(), ActiveTier: active,
		ConverterInstalled: s.ai.ConverterInstalled()}
}

func aiContextError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return errAICancelled
	}
	switch err.Error() {
	case errAICancelled.Error():
		return errAICancelled
	case errNoModelLoaded.Error():
		return errNoModelLoaded
	}
	return err
}

// AILoadModel loads the ONNX model at path and reports the runtime device.
func (s *Server) AILoadModel(ctx context.Context, path string) (map[string]any, error) {
	ctx, finish, admissionErr := s.beginOperation(ctx)
	if admissionErr != nil {
		return nil, aiContextError(admissionErr)
	}
	defer finish()
	if path == "" {
		return nil, errors.New("model_not_found")
	}
	names, err := s.ai.Load(ctx, path)
	if err != nil {
		logging.Error("AI", "model load failed: "+err.Error())
		return nil, err
	}
	device, fallback := s.ai.Device()
	_, modelPath := s.ai.Status()
	return map[string]any{"ok": true, "model_path": modelPath, "format": "onnx",
		"class_names": names, "device": string(device), "device_name": s.deviceLabel(device),
		"fallback_reason": fallback}, nil
}

// AIPredict runs inference on one image in the open folder.
func (s *Server) AIPredict(ctx context.Context, imageName string, confidence float32) (AIPredictResult, error) {
	ctx, lease, release, err := s.serviceFolder(ctx)
	if err != nil {
		return AIPredictResult{}, aiContextError(err)
	}
	defer release()
	return s.aiPredict(ctx, lease.Store(), imageName, confidence)
}

func (s *Server) aiPredict(ctx context.Context, st *folder.Store, imageName string, confidence float32) (AIPredictResult, error) {
	if folder.ValidateImageName(imageName) != nil {
		return AIPredictResult{}, errImageNotFound
	}
	a, names, err := s.ai.PredictFile(ctx, filepath.Join(st.Dir, imageName), confidence)
	if err != nil {
		err = inferenceError{err}
	}
	if errors.Is(err, errBadImage) {
		err = errBadImage
	}
	if ctx.Err() != nil {
		err = aiContextError(ctx.Err())
	}
	return AIPredictResult{Labels: a, ClassNames: names}, err
}

type inferenceError struct{ err error }

func (e inferenceError) Error() string { return e.err.Error() }
func (e inferenceError) Unwrap() error { return e.err }
func (e inferenceError) Is(target error) bool {
	return target == errBadImage && strings.Contains(e.err.Error(), errBadImage.Error())
}

// AIUnload releases the loaded model.
func (s *Server) AIUnload(ctx context.Context) error {
	_, finish, err := s.beginOperation(ctx)
	if err != nil {
		return aiContextError(err)
	}
	defer finish()
	return s.ai.Unload()
}

// AISelectTier sets the active inference tier.
func (s *Server) AISelectTier(ctx context.Context, tier gpu.Tier) error {
	_, finish, err := s.beginOperation(ctx)
	if err != nil {
		return aiContextError(err)
	}
	defer finish()
	if tier == "" {
		return gpu.ErrTierUnknown
	}
	if err := s.ai.SelectTier(tier); err != nil {
		return err
	}
	logging.Info("AI", "active tier set to "+string(tier))
	return nil
}

// AIRemoveTier uninstalls an add-on tier and returns the resulting active tier.
func (s *Server) AIRemoveTier(ctx context.Context, tier gpu.Tier) (gpu.Tier, error) {
	_, finish, err := s.beginOperation(ctx)
	if err != nil {
		return s.addons.Active(), aiContextError(err)
	}
	defer finish()
	err = s.ai.RemoveTier(tier)
	if err == nil {
		logging.Info("AI", "add-on tier removed: "+string(tier))
	}
	return s.addons.Active(), err
}

// AIInstallConverter installs the PyTorch converter add-on.
func (s *Server) AIInstallConverter(ctx context.Context) error {
	ctx, finish, err := s.beginOperation(ctx)
	if err != nil {
		return aiContextError(err)
	}
	defer finish()
	logging.Info("AI", "installing PyTorch converter")
	if err := s.ai.InstallConverter(ctx); err != nil {
		logging.Warn("AI", "converter install failed: "+err.Error())
		return err
	}
	logging.Info("AI", "PyTorch converter installed")
	return nil
}

// AIRemoveConverter uninstalls the PyTorch converter add-on.
func (s *Server) AIRemoveConverter(ctx context.Context) error {
	_, finish, err := s.beginOperation(ctx)
	if err != nil {
		return aiContextError(err)
	}
	defer finish()
	err = s.ai.RemoveConverter()
	if err == nil {
		logging.Info("AI", "PyTorch converter removed")
	}
	return err
}

// AICancelInstall cancels any in-flight tier preparation.
func (s *Server) AICancelInstall(_ context.Context) {
	s.operationMu.Lock()
	if s.installCancel != nil {
		s.installCancel()
	}
	s.operationMu.Unlock()
}

// AIGPUCheck detects GPUs and reports the available tiers.
func (s *Server) AIGPUCheck(_ context.Context) map[string]any {
	r := gpu.Detect()
	return map[string]any{"source": r.Source, "gpus": r.GPUs, "tiers": aiTiers(r, s.ai.TierReady, s.addons.Active())}
}

// tierPreparer makes a tier ready to load. Only winml has work to do: it
// blocks while Windows ML fetches the hardware execution provider.
type tierPreparer interface {
	PrepareTier(context.Context, gpu.Tier) error
}

// AIInstallTier makes an inference tier usable. cpu and directml ship in the
// app and succeed at once; winml asks Windows ML to make its provider ready.
func (s *Server) AIInstallTier(ctx context.Context, tier gpu.Tier) error {
	if runtime.GOOS != "windows" && (tier == gpu.TierDirectML || tier == gpu.TierWinML) {
		return fmt.Errorf("%w: %q", infer.ErrProviderUnavailable, tier)
	}
	return s.installTier(ctx, tier, s.ai)
}

func (s *Server) installTier(ctx context.Context, tier gpu.Tier, prep tierPreparer) error {
	ctx, finish, admissionErr := s.beginOperation(ctx)
	if admissionErr != nil {
		return admissionErr
	}
	defer finish()
	switch tier {
	case "":
		return gpu.ErrTierUnknown
	case gpu.TierCPU, gpu.TierDirectML:
		return nil
	case gpu.TierWinML:
	default:
		return gpu.ErrTierUnknown
	}
	if !s.installMu.TryLock() {
		return gpu.ErrInstallInProgress
	}
	defer s.installMu.Unlock()
	ctx, cancel := context.WithCancel(ctx)
	s.operationMu.Lock()
	s.installCancel = cancel
	s.operationMu.Unlock()
	s.installing.Store(true)
	defer func() {
		s.installing.Store(false)
		s.operationMu.Lock()
		s.installCancel = nil
		s.operationMu.Unlock()
		cancel()
	}()
	if ctx.Err() != nil {
		return gpu.ErrInstallCancelled
	}
	logging.Info("AI", "preparing tier "+string(tier))
	stage := string(tier)
	s.Broadcast("ai.install", progressPayload(gpu.Progress{Type: "start", Stage: stage}))
	if err := prep.PrepareTier(ctx, tier); err != nil {
		if ctx.Err() != nil {
			return gpu.ErrInstallCancelled
		}
		logging.Warn("AI", "tier prepare failed: "+err.Error())
		return err
	}
	s.Broadcast("ai.install", progressPayload(gpu.Progress{Type: "done", Stage: stage}))
	logging.Info("AI", "tier ready: "+string(tier))
	return nil
}

type aiBatchPredictor interface {
	BeginJob() (func(), error)
	InputSize() (int, int, error)
	Prepare(image.Image) (infer.Prepared, error)
	RunPrepared(infer.Prepared, float32) ([]infer.Label, []string, error)
}

type aiDeviceProvider interface {
	Device() (gpu.Tier, string)
}

func aiBatchWorkers(device gpu.Tier) int {
	workers := parallel.Workers()
	if device == gpu.TierCPU {
		// ponytail: thresholds are measured on one machine/model; tune the CPU memory/latency tradeoff if workload evidence changes.
		return min(2, workers)
	}
	return workers
}

// AIPredictBatch retains the bounded prepare queue and single warm-session
// consumer used by the HTTP path; only its transport is different.
func (s *Server) AIPredictBatch(ctx context.Context, confidence float32, skipLabeled bool) (map[string]any, error) {
	ctx, lease, release, err := s.serviceFolder(ctx)
	if err != nil {
		return nil, aiContextError(err)
	}
	defer release()
	result, err := s.aiPredictBatch(ctx, lease.Store(), confidence, skipLabeled, s.ai)
	return result, aiContextError(err)
}

func (s *Server) aiPredictBatch(ctx context.Context, st *folder.Store, confidence float32, skipLabeled bool, predictor aiBatchPredictor) (map[string]any, error) {
	releaseJob, err := predictor.BeginJob()
	if err != nil {
		return nil, err
	}
	defer releaseJob()
	images, err := st.ListImages()
	if err != nil {
		return nil, err
	}
	candidates := make([]folder.Image, 0, len(images))
	for _, image := range images {
		if !skipLabeled || image.LabelCount == 0 {
			candidates = append(candidates, image)
		}
	}
	inputW, inputH, err := predictor.InputSize()
	if err != nil {
		return nil, err
	}
	budget, err := infer.NewPreparationBudget(inputW, inputH)
	if err != nil {
		return nil, err
	}
	total, start := len(candidates), time.Now()
	s.Broadcast("ai.batch", map[string]any{"done": 0, "total": total, "current": nil, "ipps": 0.0})
	// Decoding a 1080p frame and letterboxing it costs ~33 ms of CPU, against
	// ~18 ms of GPU for the inference itself. Run sequentially that left the
	// accelerator idle roughly two thirds of the time, so the CPU half runs on
	// the pool and feeds a queue while inference — one warm session, strictly
	// serial — drains it.
	type prepared struct {
		item          folder.Image
		p             infer.Prepared
		width, height int
		release       func()
	}
	device := gpu.Tier("")
	if provider, ok := predictor.(aiDeviceProvider); ok {
		device, _ = provider.Device()
	}
	workers := aiBatchWorkers(device)
	queue := make(chan prepared, workers)
	var failures atomic.Int64
	go func() {
		defer close(queue)
		_ = parallel.EachN(total, workers, func(i int) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			item := candidates[i]
			img, release, e := budget.Decode(ctx, item.Path)
			if e != nil {
				if errors.Is(e, context.Canceled) || errors.Is(e, context.DeadlineExceeded) {
					return ctx.Err()
				}
				failures.Add(1)
				logging.Warn("AI", "batch decode failed for "+item.Name+": "+e.Error())
				return nil
			}
			if ctx.Err() != nil {
				release()
				return ctx.Err()
			}
			p, e := predictor.Prepare(img)
			if e != nil {
				release()
				failures.Add(1)
				logging.Warn("AI", "batch preprocess failed for "+item.Name+": "+e.Error())
				return nil
			}
			b := img.Bounds()
			select {
			case queue <- prepared{item, p, b.Dx(), b.Dy(), release}:
				return nil
			case <-ctx.Done():
				release()
				return ctx.Err()
			}
		})
	}()
	items := make([]map[string]any, 0, total)
	for q := range queue {
		completed := len(items) + int(failures.Load())
		elapsed := time.Since(start).Seconds()
		ipps := 0.0
		if elapsed > 0 && completed > 0 {
			ipps = float64(completed) / elapsed
		}
		s.Broadcast("ai.batch", map[string]any{"done": completed, "total": total, "current": q.item.Name, "ipps": ipps})
		if ctx.Err() != nil {
			q.release()
			continue
		}
		a, _, e := predictor.RunPrepared(q.p, confidence)
		q.release()
		if e != nil {
			failures.Add(1)
			logging.Warn("AI", "batch predict failed for "+q.item.Name+": "+e.Error())
			continue
		}
		items = append(items, map[string]any{"image_name": q.item.Name, "image_path": q.item.Path, "image_width": q.width, "image_height": q.height, "labels": a})
	}
	cancelled := ctx.Err() != nil
	result := map[string]any{"items": items, "total": total, "processed": len(items), "errors": int(failures.Load()), "cancelled": cancelled}
	completed := len(items) + int(failures.Load())
	if !cancelled {
		completed = total
	}
	ipps := 0.0
	if elapsed := time.Since(start).Seconds(); elapsed > 0 && completed > 0 {
		ipps = float64(completed) / elapsed
	}
	s.Broadcast("ai.batch", map[string]any{"done": completed, "total": total, "current": nil, "processed": len(items), "errors": int(failures.Load()), "cancelled": cancelled, "ipps": ipps})
	if cancelled {
		return result, errAICancelled
	}
	return result, nil
}

// AIReloadSession reopens the loaded model so changed session options (intra-op
// threads, GPU device) take effect. It does nothing when no model is loaded.
func (s *Server) AIReloadSession(ctx context.Context) error {
	loaded, path := s.ai.Status()
	if !loaded {
		return nil
	}
	_, err := s.AILoadModel(ctx, path)
	return err
}
