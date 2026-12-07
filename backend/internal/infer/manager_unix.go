//go:build linux || darwin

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

// runtimeLibrary locates the ONNX Runtime shared object for a tier. Unix
// ships CPU only: DirectML and Windows ML are Windows-only, so there is no
// tier directory to look in and no .so to find. Rejecting the tier here keeps
// this honest for whoever adds a Linux GPU tier later — the alternative, a
// path join against a Windows DLL name, would look like it worked.
func (m *Manager) runtimeLibrary(tier gpu.Tier) (string, error) {
	if tier != gpu.TierCPU {
		return "", fmt.Errorf("%w: %q", ErrProviderUnavailable, tier)
	}
	return RuntimeLibraryPath()
}

// Load loads the model at modelPath and returns its class names.
func (m *Manager) Load(ctx context.Context, modelPath string) ([]string, error) {
	ext := strings.ToLower(filepath.Ext(modelPath))
	if ext == ".pt" && !converterAvailable {
		// pt-converter has no build for this OS and CPU. Say that, rather
		// than reporting a perfectly valid checkpoint as corrupt.
		return nil, managerError("pt_unsupported_platform")
	}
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
	next, err := m.open(gpu.TierCPU, modelPath)
	tier, fallback := gpu.TierCPU, ""
	if err != nil {
		message := strings.ToLower(err.Error())
		if strings.Contains(message, "protobuf") || strings.Contains(message, "invalid model") {
			return nil, managerError("bad_model_file")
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

func (m *Manager) open(tier gpu.Tier, modelPath string) (*Session, error) {
	lib, err := m.runtimeLibrary(tier)
	if err != nil {
		return nil, err
	}
	return OpenSessionWithThreads(lib, modelPath, string(tier), int(intraOpThreads.Load()))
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
	if tier != gpu.TierCPU {
		return fmt.Errorf("%w: %q", ErrProviderUnavailable, tier)
	}
	return nil
}

// PrepareTier makes tier usable; only CPU exists on this platform.
func (m *Manager) PrepareTier(ctx context.Context, tier gpu.Tier) error {
	if tier != gpu.TierCPU {
		return fmt.Errorf("%w: %q", ErrProviderUnavailable, tier)
	}
	return nil
}

// TierReady reports whether tier can load now without a download.
func (m *Manager) TierReady(tier gpu.Tier) (bool, string) {
	if tier == gpu.TierCPU {
		return true, ""
	}
	return false, "unsupported on this platform"
}

// RemoveTier uninstalls a GPU add-on tier.
func (m *Manager) RemoveTier(tier gpu.Tier) error {
	release, err := m.begin()
	if err != nil {
		return err
	}
	defer release()
	if tier != gpu.TierCPU {
		return fmt.Errorf("%w: %q", ErrProviderUnavailable, tier)
	}
	return nil
}

// ConverterInstalled reports whether a verified pt-converter helper is
// present (bundled or previously downloaded).
func (m *Manager) ConverterInstalled() bool {
	return converterAvailable && verifyConverter(m.converter) == nil
}

// InstallConverter downloads pt-converter on demand, the same helper
// convertPT downloads lazily on first .pt conversion — this just lets the
// user trigger and undo that download from Settings instead of waiting on it.
func (m *Manager) InstallConverter(ctx context.Context) error {
	release, err := m.begin()
	if err != nil {
		return err
	}
	defer release()
	if !converterAvailable {
		return managerError("pt_unsupported_platform")
	}
	if m.ConverterInstalled() {
		return nil
	}
	return downloadConverter(ctx, m.converter, m.Emit)
}

// RemoveConverter deletes pt-converter. A future .pt load re-downloads it.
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
		return gpu.TierCPU, ""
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
