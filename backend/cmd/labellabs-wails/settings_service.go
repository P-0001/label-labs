package main

import (
	"fmt"
	"math"
	"path/filepath"
	"runtime"
	"runtime/debug"

	"labellabs-backend/internal/cache"
	"labellabs-backend/internal/infer"
	"labellabs-backend/internal/logging"
	"labellabs-backend/internal/parallel"
	"labellabs-backend/internal/settings"
)

func (s *Service) settingsPath() string {
	return filepath.Join(s.userData, "settings.json")
}

func (s *Service) snapshot() settings.Snapshot {
	return settings.Snapshot{
		Resources:      s.resources,
		LogicalCPUs:    runtime.NumCPU(),
		DefaultWorkers: parallel.DefaultWorkers(),
	}
}

// applyResources pushes r into the live process. The memory limit is a soft
// limit on the Go heap only; native ONNX Runtime memory is not covered.
// Thread count and GPU device take effect when a session is next opened.
func applyResources(r settings.Resources) {
	parallel.SetMaxWorkers(r.CPUWorkers)
	infer.SetIntraOpThreads(r.CPUWorkers)
	infer.SetGPUDevice(r.GPUDevice)
	if r.MemoryLimitMB > 0 {
		limit := int64(r.MemoryLimitMB) << 20
		debug.SetMemoryLimit(limit)
		cache.SetMemoryLimit(limit)
	} else {
		debug.SetMemoryLimit(math.MaxInt64)
		cache.SetMemoryLimit(0)
	}
}

// loadSettings reads settings.json (defaults when missing or corrupt) and
// applies it. Called once at startup.
func (s *Service) loadSettings() {
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	loaded, err := settings.Load(s.settingsPath())
	if err != nil {
		logging.Warn("Settings", "ignoring unreadable settings.json: "+err.Error())
	}
	s.resources = loaded.Resources
	applyResources(s.resources)
}

// SettingsGet returns the current resource limits and the machine context.
func (s *Service) SettingsGet() settings.Snapshot {
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	return s.snapshot()
}

// SettingsSetResources validates, persists and live-applies new limits.
func (s *Service) SettingsSetResources(r settings.Resources) (settings.Snapshot, error) {
	if err := r.Validate(); err != nil {
		return settings.Snapshot{}, err
	}
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	data, err := settings.Encode(settings.Settings{Resources: r})
	if err != nil {
		return settings.Snapshot{}, fmt.Errorf("encode settings: %w", err)
	}
	if err := writeFileAtomic(s.settingsPath(), data, 0o600); err != nil {
		return settings.Snapshot{}, fmt.Errorf("write settings: %w", err)
	}
	previous := s.resources
	s.resources = r
	applyResources(r)
	if previous.CPUWorkers != r.CPUWorkers || previous.GPUDevice != r.GPUDevice {
		// Reopen the loaded model so the new thread count / adapter is used.
		if err := s.server.AIReloadSession(s.requestContext()); err != nil {
			logging.Warn("Settings", "model reload after settings change failed: "+err.Error())
		}
	}
	return s.snapshot(), nil
}
