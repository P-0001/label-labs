package infer

import (
	"context"
	"errors"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"labellabs-backend/internal/gpu"
	"labellabs-backend/internal/logging"
)

// ErrAIBusy reports that another inference job holds the manager.
var ErrAIBusy = errors.New("ai_busy")

// Manager owns the loaded model session and GPU add-on state.
type Manager struct {
	Emit      func(gpu.Progress)
	mu        sync.RWMutex
	userData  string
	addons    *gpu.Addons
	converter string
	runner    converterRunner
	session   *Session
	modelPath string
	tier      gpu.Tier // tier the live session actually runs on
	fallback  string   // why the selected tier was not used, "" when it was
	gate      sync.Mutex
	prepare   prepareFlight // shares one in-flight winml EnsureReady
}

// NewManager returns a Manager rooted at userData.
func NewManager(userData string, addons *gpu.Addons) *Manager {
	return &Manager{
		userData: userData, addons: addons, converter: converterPath(userData),
		runner: runConverter, tier: gpu.TierCPU,
	}
}

func (m *Manager) begin() (func(), error) {
	if !m.gate.TryLock() {
		return nil, ErrAIBusy
	}
	return func() { m.gate.Unlock() }, nil
}

// BeginJob marks a job as running; call the returned func when finished.
func (m *Manager) BeginJob() (func(), error) { return m.begin() }

// Load loads the model at modelPath and returns its class names.
func (m *Manager) Load(ctx context.Context, modelPath string) ([]string, error) {
	ext := strings.ToLower(filepath.Ext(modelPath))
	if ext != ".pt" && ext != ".onnx" {
		return nil, managerError("bad_model_file")
	}
	if _, err := os.Stat(modelPath); err != nil {
		return nil, managerError("model_not_found")
	}
	release, err := m.begin()
	if err != nil {
		return nil, err
	}
	defer release()
	if ext == ".pt" {
		modelPath, err = m.convertPT(ctx, modelPath)
		if err != nil {
			return nil, err
		}
	}
	// An unhealthy accelerator (old driver, missing DLL, DX12 level too low,
	// Windows ML EP not ready) must never fail the load outright — fall back
	// along winml -> directml -> cpu and keep every reason so the renderer
	// can show a non-blocking banner (§7.1).
	selected := m.addons.Active()
	var next *Session
	var tier gpu.Tier
	var reasons []string
	for _, candidate := range fallbackChain(selected) {
		next, err = m.open(candidate, modelPath)
		if err == nil {
			tier = candidate
			break
		}
		if candidate == gpu.TierCPU {
			break
		}
		reasons = append(reasons, string(candidate)+": "+err.Error())
		logging.Warn("AI", "tier "+string(candidate)+" unavailable — "+err.Error())
	}
	fallback := strings.Join(reasons, "; ")
	if err != nil {
		message := strings.ToLower(err.Error())
		if strings.Contains(message, "protobuf") || strings.Contains(message, "invalid model") {
			return nil, managerError("bad_model_file")
		}
		if fallback != "" {
			return nil, fmt.Errorf("model_load_failed: %w (after %s)", err, fallback)
		}
		return nil, fmt.Errorf("model_load_failed: %w", err)
	}
	m.mu.Lock()
	previous := m.session
	m.session, m.modelPath = next, modelPath
	m.tier, m.fallback = tier, fallback
	m.mu.Unlock()
	if previous != nil {
		previous.Close()
	}
	return next.ClassNames(), nil
}

// fallbackChain lists the tiers to try, best first. CPU always ends the chain.
func fallbackChain(tier gpu.Tier) []gpu.Tier {
	switch tier {
	case gpu.TierWinML:
		return []gpu.Tier{gpu.TierWinML, gpu.TierDirectML, gpu.TierCPU}
	case gpu.TierDirectML:
		return []gpu.Tier{gpu.TierDirectML, gpu.TierCPU}
	}
	return []gpu.Tier{gpu.TierCPU}
}

func (m *Manager) open(tier gpu.Tier, modelPath string) (*Session, error) {
	dll, err := RuntimeLibraryPath()
	if err != nil {
		return nil, err
	}
	cacheRoot := ""
	if tier == gpu.TierWinML {
		cacheRoot = m.epContextRoot()
	}
	return openSession(dll, modelPath, string(tier), int(intraOpThreads.Load()), cacheRoot)
}

// epContextRoot is where compiled EPContext models are cached.
func (m *Manager) epContextRoot() string {
	return filepath.Join(m.userData, "runtime", "epcontext")
}

// Predict runs inference on img.
func (m *Manager) Predict(img image.Image, confidence float32) ([]Label, []string, error) {
	release, err := m.begin()
	if err != nil {
		return nil, nil, err
	}
	defer release()
	s := m.currentSession()
	if s == nil {
		return nil, nil, managerError("no_model_loaded")
	}
	labels, err := s.Predict(img, confidence)
	if err != nil {
		return nil, nil, normalizeInferenceError(err)
	}
	return labels, s.ClassNames(), nil
}

// PredictFile decodes the image at path and runs inference.
func (m *Manager) PredictFile(ctx context.Context, path string, confidence float32) ([]Label, []string, error) {
	release, err := m.begin()
	if err != nil {
		return nil, nil, err
	}
	defer release()
	s := m.currentSession()
	if s == nil {
		return nil, nil, managerError("no_model_loaded")
	}
	w, h := s.InputSize()
	budget, err := NewPreparationBudget(w, h)
	if err != nil {
		return nil, nil, err
	}
	img, rel, decodeErr := budget.Decode(ctx, path)
	if decodeErr != nil {
		if errors.Is(decodeErr, context.Canceled) || errors.Is(decodeErr, context.DeadlineExceeded) {
			return nil, nil, managerError("ai_cancelled")
		}
		return nil, nil, fmt.Errorf("bad_image: %w", decodeErr)
	}
	defer rel()
	if ctx.Err() != nil {
		return nil, nil, managerError("ai_cancelled")
	}
	p, prepErr := s.Prepare(img)
	if prepErr != nil {
		return nil, nil, normalizeInferenceError(prepErr)
	}
	if ctx.Err() != nil {
		return nil, nil, managerError("ai_cancelled")
	}
	labels, runErr := s.RunPrepared(p, confidence)
	if runErr != nil {
		return nil, nil, normalizeInferenceError(runErr)
	}
	return labels, s.ClassNames(), nil
}

// Prepare / RunPrepared expose Predict's two halves so a batch can overlap
// image decoding and letterboxing with inference. Prepare holds only a read
// lock and touches no session state, so many can run at once; RunPrepared is
// the one that must stay serial.
func (m *Manager) Prepare(img image.Image) (Prepared, error) {
	s := m.currentSession()
	if s == nil {
		return Prepared{}, managerError("no_model_loaded")
	}
	return s.Prepare(img)
}

// RunPrepared runs inference on an already prepared image.
func (m *Manager) RunPrepared(p Prepared, confidence float32) ([]Label, []string, error) {
	s := m.currentSession()
	if s == nil {
		return nil, nil, managerError("no_model_loaded")
	}
	labels, err := s.RunPrepared(p, confidence)
	if err != nil {
		return nil, nil, normalizeInferenceError(err)
	}
	return labels, s.ClassNames(), nil
}

func (m *Manager) unload() {
	m.mu.Lock()
	session := m.session
	m.session, m.modelPath = nil, ""
	m.tier, m.fallback = gpu.TierCPU, ""
	m.mu.Unlock()
	if session != nil {
		session.Close()
	}
}

// Unload releases the loaded model session.
func (m *Manager) Unload() error {
	release, err := m.begin()
	if err != nil {
		return err
	}
	defer release()
	m.unload()
	return nil
}

// SelectTier activates an installed GPU add-on tier.
func (m *Manager) SelectTier(tier gpu.Tier) error {
	release, err := m.begin()
	if err != nil {
		return err
	}
	defer release()
	if err := m.addons.Select(tier); err != nil {
		return err
	}
	m.unload()
	return nil
}

// PrepareTier makes tier usable. For winml it blocks until the chosen Windows
// ML catalog EP is Ready, which may download it from the Store; it does not take
// the inference gate, so a running job is not blocked for the download.
func (m *Manager) PrepareTier(ctx context.Context, tier gpu.Tier) error {
	switch tier {
	case gpu.TierCPU, gpu.TierDirectML:
		return nil
	case gpu.TierWinML:
		if err := ctx.Err(); err != nil {
			return err
		}
		// WinMLEpEnsureReady has no cancellation; on ctx cancel the caller is
		// released and the download finishes (or fails) in the background.
		// Concurrent callers, including ones arriving after a cancel, join
		// that single run rather than starting another.
		return m.prepare.do(ctx, func() error {
			dll, err := RuntimeLibraryPath()
			if err != nil {
				return err
			}
			_, err = winmlPrepare(filepath.Dir(dll), true)
			return err
		})
	}
	return fmt.Errorf("%w: %q", ErrProviderUnavailable, tier)
}

// TierReady reports whether tier can load now without a download. For winml,
// detail is the chosen EP name, or the reason none is usable.
func (m *Manager) TierReady(tier gpu.Tier) (bool, string) {
	switch tier {
	case gpu.TierCPU, gpu.TierDirectML:
		return true, ""
	case gpu.TierWinML:
		dll, err := RuntimeLibraryPath()
		if err != nil {
			return false, err.Error()
		}
		e, err := winmlChoose(filepath.Dir(dll))
		if err != nil {
			return false, err.Error()
		}
		if !e.Installed() {
			return false, e.Name
		}
		return true, e.Name
	}
	return false, "unsupported tier"
}

// RemoveTier uninstalls a GPU add-on tier.
func (m *Manager) RemoveTier(tier gpu.Tier) error {
	release, err := m.begin()
	if err != nil {
		return err
	}
	defer release()
	if m.addons.Active() == tier && tier != gpu.TierCPU {
		m.unload() // release the tier's DLLs before Windows removes them
	}
	if err := m.addons.Remove(tier); err != nil {
		return err
	}
	if tier == gpu.TierWinML {
		// The tier is already deselected; a cache file still held open (by
		// another process) must not turn that into an error.
		if err := os.RemoveAll(m.epContextRoot()); err != nil {
			logging.Warn("AI", "EPContext cache not fully cleared: "+err.Error())
		}
	}
	return nil
}

// ConverterInstalled reports whether the pt-converter.exe helper is present
// (bundled or previously downloaded), independent of any GPU tier.
func (m *Manager) ConverterInstalled() bool {
	return verifyConverter(m.converter) == nil
}

// InstallConverter downloads pt-converter.exe on demand, the same helper
// convertPT downloads lazily on first .pt conversion — this just lets the
// user trigger and undo that download from Settings instead of waiting on it.
func (m *Manager) InstallConverter(ctx context.Context) error {
	release, err := m.begin()
	if err != nil {
		return err
	}
	defer release()
	if m.ConverterInstalled() {
		return nil
	}
	return downloadConverter(ctx, m.converter, m.Emit)
}

// RemoveConverter deletes pt-converter.exe. A future .pt load re-downloads it.
func (m *Manager) RemoveConverter() error {
	release, err := m.begin()
	if err != nil {
		return err
	}
	defer release()
	if err := os.Remove(m.converter); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// Status reports whether a model is loaded and its path.
func (m *Manager) Status() (loaded bool, modelPath string) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.session != nil, m.modelPath
}

// Device reports the tier the loaded session runs on and, when the selected
// tier could not be used, why it was not.
func (m *Manager) Device() (gpu.Tier, string) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.session == nil {
		return m.addons.Active(), ""
	}
	return m.tier, m.fallback
}

// InputSize returns the model input width and height.
func (m *Manager) InputSize() (int, int, error) {
	s := m.currentSession()
	if s == nil {
		return 0, 0, managerError("no_model_loaded")
	}
	w, h := s.InputSize()
	return w, h, nil
}

// Close releases all manager resources.
func (m *Manager) Close() {
	m.gate.Lock()
	defer m.gate.Unlock()
	m.unload()
}

type managerError string

func (e managerError) Error() string { return string(e) }

func (m *Manager) currentSession() *Session {
	m.mu.RLock()
	session := m.session
	m.mu.RUnlock()
	return session
}

func normalizeInferenceError(err error) error {
	if strings.Contains(strings.ToLower(err.Error()), "out of memory") {
		return managerError("out_of_memory")
	}
	return fmt.Errorf("inference_failed: %w", err)
}
