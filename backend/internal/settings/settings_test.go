package settings

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestLoadMissingIsDefaults(t *testing.T) {
	s, err := Load(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil || s != (Settings{}) {
		t.Fatalf("got %+v, %v", s, err)
	}
}

func TestLoadCorruptIsDefaultsWithError(t *testing.T) {
	p := filepath.Join(t.TempDir(), "settings.json")
	os.WriteFile(p, []byte("{nope"), 0o600)
	s, err := Load(p)
	if err == nil || s != (Settings{}) {
		t.Fatalf("got %+v, %v", s, err)
	}
}

func TestEncodeLoadRoundTripAndClamp(t *testing.T) {
	p := filepath.Join(t.TempDir(), "settings.json")
	want := Settings{Resources{CPUWorkers: 1, MemoryLimitMB: 2048, GPUDevice: 1}}
	data, _ := Encode(want)
	os.WriteFile(p, data, 0o600)
	if got, err := Load(p); err != nil || got != want {
		t.Fatalf("got %+v, %v", got, err)
	}
	os.WriteFile(p, []byte(`{"resources":{"cpuWorkers":9999,"memoryLimitMB":5,"gpuDevice":-3}}`), 0o600)
	got, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if got.Resources != (Resources{runtime.NumCPU(), MinMemoryMB, 0}) {
		t.Fatalf("clamp: %+v", got.Resources)
	}
}

func TestValidate(t *testing.T) {
	good := []Resources{{}, {1, 512, 0}, {runtime.NumCPU(), MaxMemoryMB, 15}}
	for _, r := range good {
		if err := r.Validate(); err != nil {
			t.Errorf("%+v: %v", r, err)
		}
	}
	bad := []Resources{{-1, 0, 0}, {runtime.NumCPU() + 1, 0, 0}, {0, 511, 0}, {0, MaxMemoryMB + 1, 0}, {0, 0, 16}, {0, 0, -1}}
	for _, r := range bad {
		if r.Validate() == nil {
			t.Errorf("%+v should be invalid", r)
		}
	}
}
