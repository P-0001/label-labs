package gpu

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func writeActive(t *testing.T, a *Addons, v string) {
	t.Helper()
	if err := os.MkdirAll(a.root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(a.root, activeTierFile), []byte(v), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestActiveMapsLegacyAndUnknown(t *testing.T) {
	a := NewAddons(t.TempDir())
	if got := a.Active(); got != TierCPU {
		t.Fatalf("no file: %q", got)
	}
	for in, want := range map[string]Tier{
		"cpu": TierCPU, "directml": TierDirectML, "winml": TierWinML, " winml\n": TierWinML,
		"cuda": TierDirectML, "bogus": TierCPU, "": TierCPU,
	} {
		writeActive(t, a, in)
		if got := a.Active(); got != want {
			t.Errorf("Active(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSelectAndRemove(t *testing.T) {
	a := NewAddons(t.TempDir())
	for _, tier := range []Tier{TierDirectML, TierWinML, TierCPU} {
		if err := a.Select(tier); err != nil {
			t.Fatalf("Select(%s): %v", tier, err)
		}
		if got := a.Active(); got != tier {
			t.Fatalf("Active after Select(%s) = %q", tier, got)
		}
	}
	for _, bad := range []Tier{"cuda", "nope", ""} {
		if err := a.Select(bad); !errors.Is(err, ErrTierUnknown) {
			t.Errorf("Select(%q) = %v, want ErrTierUnknown", bad, err)
		}
	}

	if err := a.Select(TierWinML); err != nil {
		t.Fatal(err)
	}
	if err := a.Remove(TierWinML); err != nil {
		t.Fatalf("Remove winml: %v", err)
	}
	if got := a.Active(); got != TierCPU {
		t.Fatalf("Active after removing active winml = %q", got)
	}
	// Removing a non-active tier leaves the selection alone.
	if err := a.Select(TierDirectML); err != nil {
		t.Fatal(err)
	}
	if err := a.Remove(TierWinML); err != nil {
		t.Fatalf("Remove inactive winml: %v", err)
	}
	if got := a.Active(); got != TierDirectML {
		t.Fatalf("Active = %q, want directml", got)
	}
	for _, tier := range []Tier{TierCPU, TierDirectML, "cuda", "nope"} {
		if err := a.Remove(tier); !errors.Is(err, ErrTierUnknown) {
			t.Errorf("Remove(%q) = %v, want ErrTierUnknown", tier, err)
		}
	}
}

func TestCleanupLegacy(t *testing.T) {
	a := NewAddons(t.TempDir())
	mk := func(rel string, dir bool) string {
		p := filepath.Join(a.root, rel)
		if dir {
			if err := os.MkdirAll(filepath.Join(p, "sub"), 0o755); err != nil {
				t.Fatal(err)
			}
			os.WriteFile(filepath.Join(p, "sub", "x.dll"), []byte("x"), 0o644)
		} else {
			os.MkdirAll(a.root, 0o755)
			if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return p
	}
	gone := []string{
		mk("cuda-1.20.1", true), mk("directml-1.20.1", true),
		mk("cuda-1.20.1.partial", true), mk("other.partial", true),
		mk("onnxruntime-1.20.1.dll", false),
	}
	keep := []string{mk("active-tier", false), mk("keepme", true)}
	if err := a.CleanupLegacy(); err != nil {
		t.Fatal(err)
	}
	for _, p := range gone {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s still exists (%v)", p, err)
		}
	}
	for _, p := range keep {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s removed: %v", p, err)
		}
	}
	// Idempotent, and fine on a missing root.
	if err := a.CleanupLegacy(); err != nil {
		t.Fatal(err)
	}
	if err := NewAddons(t.TempDir()).CleanupLegacy(); err != nil {
		t.Fatal(err)
	}
}
