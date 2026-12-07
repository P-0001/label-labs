package infer

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"labellabs-backend/internal/gpu"
)

// Every tier loads the same onnxruntime.dll; tiers differ only in the provider
// requested. A tier's failure must fall through toward CPU, never past it.
func TestFallbackChain(t *testing.T) {
	cases := map[gpu.Tier][]gpu.Tier{
		gpu.TierWinML:    {gpu.TierWinML, gpu.TierDirectML, gpu.TierCPU},
		gpu.TierDirectML: {gpu.TierDirectML, gpu.TierCPU},
		gpu.TierCPU:      {gpu.TierCPU},
		"cuda":           {gpu.TierCPU},
	}
	for tier, want := range cases {
		got := fallbackChain(tier)
		if len(got) != len(want) {
			t.Fatalf("fallbackChain(%q) = %v, want %v", tier, got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("fallbackChain(%q) = %v, want %v", tier, got, want)
			}
		}
	}
}

func TestRuntimeLibraryPathEnv(t *testing.T) {
	dll := filepath.Join(t.TempDir(), "onnxruntime.dll")
	if err := os.WriteFile(dll, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(RuntimeLibraryEnv, dll)
	got, err := RuntimeLibraryPath()
	if err != nil || got != dll {
		t.Fatalf("RuntimeLibraryPath() = %q, %v; want %q", got, err, dll)
	}
	t.Setenv(RuntimeLibraryEnv, filepath.Join(t.TempDir(), "missing.dll"))
	if _, err := RuntimeLibraryPath(); err == nil || !strings.Contains(err.Error(), RuntimeLibraryEnv) {
		t.Fatalf("missing override error = %v, want it to name %s", err, RuntimeLibraryEnv)
	}
}

func TestPrepareAndTierReady(t *testing.T) {
	userData := t.TempDir()
	m := NewManager(userData, gpu.NewAddons(userData))
	for _, tier := range []gpu.Tier{gpu.TierCPU, gpu.TierDirectML} {
		if err := m.PrepareTier(context.Background(), tier); err != nil {
			t.Fatalf("PrepareTier(%q) = %v", tier, err)
		}
		if ready, detail := m.TierReady(tier); !ready || detail != "" {
			t.Fatalf("TierReady(%q) = %v, %q", tier, ready, detail)
		}
	}
	if err := m.PrepareTier(context.Background(), "cuda"); err == nil {
		t.Fatal("PrepareTier for an unknown tier should fail")
	}
}

func TestManagerGateRejectsConcurrentJobs(t *testing.T) {
	userData := t.TempDir()
	m := NewManager(userData, gpu.NewAddons(userData))

	release, err := m.BeginJob()
	if err != nil {
		t.Fatalf("BeginJob failed: %v", err)
	}

	if err := m.Unload(); !errors.Is(err, ErrAIBusy) {
		t.Fatalf("Unload during job = %v, want ErrAIBusy", err)
	}
	if err := m.SelectTier(gpu.TierCPU); !errors.Is(err, ErrAIBusy) {
		t.Fatalf("SelectTier during job = %v, want ErrAIBusy", err)
	}
	if err := m.RemoveTier(gpu.TierDirectML); !errors.Is(err, ErrAIBusy) {
		t.Fatalf("RemoveTier during job = %v, want ErrAIBusy", err)
	}
	if _, _, err := m.PredictFile(context.Background(), "x.jpg", 0.25); !errors.Is(err, ErrAIBusy) {
		t.Fatalf("PredictFile during job = %v, want ErrAIBusy", err)
	}

	if _, _, err := m.InputSize(); err == nil {
		t.Fatal("InputSize with no model should fail, but not via the gate")
	}
	if loaded, _ := m.Status(); loaded {
		t.Fatal("Status should remain readable and report no model while gate held")
	}

	release()

	if err := m.Unload(); err != nil {
		t.Fatalf("Unload after release = %v, want nil", err)
	}
}

func TestManagerCloseDrainsInferenceJob(t *testing.T) {
	userData := t.TempDir()
	m := NewManager(userData, gpu.NewAddons(userData))

	release, err := m.BeginJob()
	if err != nil {
		t.Fatalf("BeginJob failed: %v", err)
	}

	done := make(chan struct{})
	go func() {
		m.Close()
		close(done)
	}()

	select {
	case <-done:
		t.Fatal("Close returned before job released")
	case <-time.After(50 * time.Millisecond):
	}

	release()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Close did not complete after job release")
	}
}

func TestManagerSelectTierFailedPreservesSession(t *testing.T) {
	userData := t.TempDir()
	m := NewManager(userData, gpu.NewAddons(userData))
	fake := &Session{}
	m.mu.Lock()
	m.session = fake
	m.mu.Unlock()

	if err := m.SelectTier("cuda"); err == nil {
		t.Fatal("SelectTier for an unknown tier should fail")
	}

	m.mu.RLock()
	s := m.session
	m.mu.RUnlock()
	if s != fake {
		t.Fatal("failed SelectTier must preserve the live session pointer")
	}
}

func TestManagerRemoveTierInactiveAcquiresGate(t *testing.T) {
	userData := t.TempDir()
	m := NewManager(userData, gpu.NewAddons(userData))

	release, err := m.BeginJob()
	if err != nil {
		t.Fatalf("BeginJob: %v", err)
	}
	if err := m.RemoveTier(gpu.TierDirectML); !errors.Is(err, ErrAIBusy) {
		t.Fatalf("RemoveTier inactive tier during job = %v, want ErrAIBusy", err)
	}
	release()
}
