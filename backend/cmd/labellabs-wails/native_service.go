package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"labellabs-backend/internal/logging"
)

const dialogCancelled = "cancelled by user"

// The native picker reports a cancelled dialog as an error; the renderer
// expects an empty path, since cancelling is not a failure.
func pickedPath(path string, err error) (string, error) {
	if err != nil && err.Error() == dialogCancelled {
		return "", nil
	}
	return path, err
}

// PickDirectory opens a native folder picker; a cancelled dialog yields "".
func (s *Service) PickDirectory() (string, error) {
	return pickedPath(s.app.Dialog.OpenFile().
		SetTitle("Open image folder").
		CanChooseDirectories(true).
		CanChooseFiles(false).
		PromptForSingleSelection())
}

// PickOutput opens a native picker for the export destination.
func (s *Service) PickOutput() (string, error) {
	return pickedPath(s.app.Dialog.OpenFile().
		SetTitle("Choose export destination").
		CanChooseDirectories(true).
		CanChooseFiles(false).
		CanCreateDirectories(true).
		PromptForSingleSelection())
}

// PickModel opens a native picker for a YOLO model file.
func (s *Service) PickModel() (string, error) {
	return pickedPath(s.app.Dialog.OpenFile().
		SetTitle("Select YOLO model").
		CanChooseDirectories(false).
		CanChooseFiles(true).
		AddFilter("YOLO models", "*.pt;*.onnx").
		PromptForSingleSelection())
}

// ResolveDrop maps a dropped path to its folder, or "" if it no longer exists.
func (s *Service) ResolveDrop(path string) (string, error) {
	if path == "" {
		return "", nil
	}
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		path = filepath.Dir(path)
	}
	return filepath.Abs(path)
}

// LogWrite forwards a renderer log entry to the application log.
func (s *Service) LogWrite(level, category, message string) map[string]any {
	switch strings.ToUpper(level) {
	case "ERROR":
		logging.Error(category, message)
	case "WARN":
		logging.Warn(category, message)
	case "DEBUG":
		logging.Debug(category, message)
	default:
		logging.Info(category, message)
	}
	return map[string]any{"ok": true}
}

// OpenDataFolder reveals the app data directory (see appDataPath), which holds
// logs/, the crash journal, runtimes and converted models. Wails' file manager
// call is Explorer on Windows, Finder on macOS and xdg-open/the default
// inode/directory handler on Linux.
func (s *Service) OpenDataFolder() map[string]any {
	if err := os.MkdirAll(s.userData, 0o755); err != nil {
		return map[string]any{"ok": false, "error": err.Error()}
	}
	if err := s.app.Env.OpenFileManager(s.userData, false); err != nil {
		return map[string]any{"ok": false, "error": err.Error()}
	}
	return map[string]any{"ok": true}
}

func (s *Service) statsPath() string {
	return filepath.Join(s.userData, "stats.json")
}

func defaultStats() map[string]int64 {
	return map[string]int64{
		"viewed":       0,
		"labeled":      0,
		"labels_made":  0,
		"exported":     0,
		"auto_labeled": 0,
	}
}

func (s *Service) loadStats() map[string]int64 {
	stats := defaultStats()
	data, err := os.ReadFile(s.statsPath())
	if err != nil {
		return stats
	}
	// A missing or corrupt stats file intentionally falls back to the defaults.
	_ = json.Unmarshal(data, &stats)
	return stats
}

// StatsGet returns the persisted usage counters.
func (s *Service) StatsGet() map[string]int64 {
	s.statsMu.Lock()
	defer s.statsMu.Unlock()
	return s.loadStats()
}

// StatsIncrement adds deltas to the known counters and persists them.
func (s *Service) StatsIncrement(deltas map[string]int64) (map[string]int64, error) {
	s.statsMu.Lock()
	defer s.statsMu.Unlock()

	stats := s.loadStats()
	for key, delta := range deltas {
		if _, known := stats[key]; known {
			stats[key] += delta
		}
	}
	data, err := json.Marshal(stats)
	if err != nil {
		return nil, fmt.Errorf("encode stats: %w", err)
	}
	if err := writeFileAtomic(s.statsPath(), data, 0o600); err != nil {
		return nil, fmt.Errorf("write stats: %w", err)
	}
	return stats, nil
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create directory: %w", err)
	}
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".*.tmp")
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}
	tmpPath := tmp.Name()
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}()
	if err := tmp.Chmod(perm); err != nil {
		return fmt.Errorf("chmod temp file: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		return fmt.Errorf("write temp file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		return fmt.Errorf("sync temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp file: %w", err)
	}
	if err := replaceFile(tmpPath, path); err != nil {
		return fmt.Errorf("replace %s: %w", path, err)
	}
	return nil
}
