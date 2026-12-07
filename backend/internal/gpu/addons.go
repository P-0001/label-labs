package gpu

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// Inference tiers. Every tier runs on the onnxruntime.dll that ships beside
// the executable; none of them downloads anything here. CPU is always
// available, DirectML is built into that runtime, and Windows ML pulls its
// hardware execution provider through the Windows ML catalog (infer owns that
// step). This package only records which tier the user selected.

// Tier names an inference tier.
type Tier string

const (
	// Tier values; every tier runs on the shipped runtime.
	TierCPU      Tier = "cpu"
	TierDirectML Tier = "directml"
	TierWinML    Tier = "winml"
)

// Progress is the ai:install-event payload the settings panel renders:
// {type:"start"}, {type:"progress", pct, stage}, {type:"log", line}.
type Progress struct {
	Type  string `json:"type"`
	Stage string `json:"stage,omitempty"`
	Pct   int    `json:"pct,omitempty"`
	Bytes int64  `json:"bytes,omitempty"`
	Total int64  `json:"total,omitempty"`
	Line  string `json:"line,omitempty"`
}

var (
	ErrTierUnknown       = errors.New("tier_unknown")
	ErrTierUnavailable   = errors.New("tier_unavailable")
	ErrTierNotInstalled  = errors.New("tier_not_installed")
	ErrInstallInProgress = errors.New("install_in_progress")
	ErrInstallCancelled  = errors.New("install_cancelled")
)

const activeTierFile = "active-tier"

// Legacy add-on layout left behind by the downloaded CUDA/DirectML tiers.
const (
	legacyORTVersion = "1.20.1"
	partialSuffix    = ".partial"
)

// Addons persists the selected tier.
type Addons struct {
	root string
}

// NewAddons roots the selection file at <userData>/runtime.
func NewAddons(userData string) *Addons {
	return &Addons{root: filepath.Join(userData, "runtime")}
}

// known reports whether tier is one this build can select.
func known(tier Tier) bool {
	return tier == TierCPU || tier == TierDirectML || tier == TierWinML
}

// Active returns the user-selected tier, falling back to CPU when the
// selection is missing or unknown. A persisted legacy "cuda" reads as
// "directml": the CUDA add-on is gone and DirectML is its nearest GPU tier.
func (a *Addons) Active() Tier {
	b, err := os.ReadFile(filepath.Join(a.root, activeTierFile))
	if err != nil {
		return TierCPU
	}
	tier := Tier(strings.TrimSpace(string(b)))
	if tier == "cuda" {
		return TierDirectML
	}
	if !known(tier) {
		return TierCPU
	}
	return tier
}

// Select records the active tier. The caller (api) is responsible for
// unloading any open model so the next load picks up the new runtime.
func (a *Addons) Select(tier Tier) error {
	if !known(tier) {
		return ErrTierUnknown
	}
	if err := os.MkdirAll(a.root, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(a.root, activeTierFile), []byte(tier), 0o644)
}

// Remove deselects a tier. CPU and DirectML are part of the app and cannot be
// removed; a Windows ML provider belongs to the Store, so removing only resets
// the selection to CPU when that tier was active.
func (a *Addons) Remove(tier Tier) error {
	if !known(tier) || tier == TierCPU || tier == TierDirectML {
		return ErrTierUnknown
	}
	if a.Active() == tier {
		if err := os.Remove(filepath.Join(a.root, activeTierFile)); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

// CleanupLegacy deletes what the old downloaded add-ons left in
// <userData>/runtime: the CUDA and DirectML tier directories (~2.3 GB for
// CUDA), interrupted *.partial downloads, and the versioned CPU runtime copy.
// Missing entries are fine; the first error is returned after trying them all.
func (a *Addons) CleanupLegacy() error {
	var first error
	rm := func(p string) {
		if err := os.RemoveAll(p); err != nil && first == nil {
			first = err
		}
	}
	rm(filepath.Join(a.root, "cuda-"+legacyORTVersion))
	rm(filepath.Join(a.root, "directml-"+legacyORTVersion))
	rm(filepath.Join(a.root, "onnxruntime-"+legacyORTVersion+".dll"))
	partials, _ := filepath.Glob(filepath.Join(a.root, "*"+partialSuffix))
	for _, p := range partials {
		rm(p)
	}
	return first
}
