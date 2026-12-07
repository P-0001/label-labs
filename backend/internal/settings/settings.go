// Package settings holds the user-configurable resource limits. It is pure
// data and validation; applying them to the worker pools, the Go heap and the
// inference runtime is wired up in cmd/labellabs-wails.
package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"runtime"
)

const (
	MinMemoryMB = 512
	MaxMemoryMB = 1048576
	MaxGPUIndex = 15
)

// Resources are the per-machine limits for CPU, memory and GPU.
type Resources struct {
	CPUWorkers    int `json:"cpuWorkers"`    // 0 = auto; else 1..NumCPU
	MemoryLimitMB int `json:"memoryLimitMB"` // 0 = no limit; else 512..1048576
	GPUDevice     int `json:"gpuDevice"`     // GPU adapter index, 0..15
}

// Settings is the persisted settings.json document.
type Settings struct {
	Resources Resources `json:"resources"`
}

// Snapshot is what the renderer reads: the values plus the context needed to
// render them.
type Snapshot struct {
	Resources      Resources `json:"resources"`
	LogicalCPUs    int       `json:"logicalCpus"`
	DefaultWorkers int       `json:"defaultWorkers"` // what CPUWorkers=0 resolves to
}

// Validate reports the first out-of-range field.
func (r Resources) Validate() error {
	if r.CPUWorkers < 0 || r.CPUWorkers > runtime.NumCPU() {
		return fmt.Errorf("cpuWorkers must be 0 (auto) or between 1 and %d, got %d", runtime.NumCPU(), r.CPUWorkers)
	}
	if r.MemoryLimitMB != 0 && (r.MemoryLimitMB < MinMemoryMB || r.MemoryLimitMB > MaxMemoryMB) {
		return fmt.Errorf("memoryLimitMB must be 0 (no limit) or between %d and %d, got %d", MinMemoryMB, MaxMemoryMB, r.MemoryLimitMB)
	}
	if r.GPUDevice < 0 || r.GPUDevice > MaxGPUIndex {
		return fmt.Errorf("gpuDevice must be between 0 and %d, got %d", MaxGPUIndex, r.GPUDevice)
	}
	return nil
}

// Clamp returns r with every field forced into its valid range.
func (r Resources) Clamp() Resources {
	r.CPUWorkers = min(max(r.CPUWorkers, 0), runtime.NumCPU())
	if r.MemoryLimitMB != 0 {
		r.MemoryLimitMB = min(max(r.MemoryLimitMB, MinMemoryMB), MaxMemoryMB)
	}
	r.GPUDevice = min(max(r.GPUDevice, 0), MaxGPUIndex)
	return r
}

// Load reads path. A missing file yields defaults and no error. A corrupt
// file yields defaults and the parse error so the caller can log it.
// Out-of-range values are clamped.
func Load(path string) (Settings, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Settings{}, nil
	}
	if err != nil {
		return Settings{}, err
	}
	var s Settings
	if err := json.Unmarshal(data, &s); err != nil {
		return Settings{}, fmt.Errorf("parse settings: %w", err)
	}
	s.Resources = s.Resources.Clamp()
	return s, nil
}

// Encode returns the persisted form of s.
func Encode(s Settings) ([]byte, error) {
	return json.MarshalIndent(s, "", "  ")
}
