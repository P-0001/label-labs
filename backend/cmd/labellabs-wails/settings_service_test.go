package main

import (
	"os"
	"runtime"
	"testing"

	"labellabs-backend/internal/api"
	"labellabs-backend/internal/parallel"
	"labellabs-backend/internal/settings"
)

func TestSettingsSetPersistsAndApplies(t *testing.T) {
	dir := t.TempDir()
	t.Cleanup(func() { applyResources(settings.Resources{}) })
	svc := newService(api.New("", dir+"/journal", dir), dir)
	svc.loadSettings()
	if _, err := svc.SettingsSetResources(settings.Resources{CPUWorkers: runtime.NumCPU() + 1}); err == nil {
		t.Fatal("out-of-range should error")
	}
	snap, err := svc.SettingsSetResources(settings.Resources{CPUWorkers: 1, MemoryLimitMB: 1024})
	if err != nil {
		t.Fatal(err)
	}
	if snap.Resources.CPUWorkers != 1 || parallel.Workers() != 1 || snap.LogicalCPUs != runtime.NumCPU() {
		t.Fatalf("snapshot %+v workers %d", snap, parallel.Workers())
	}
	if _, err := os.Stat(svc.settingsPath()); err != nil {
		t.Fatal(err)
	}
	svc2 := newService(api.New("", dir+"/journal", dir), dir)
	svc2.loadSettings()
	if got := svc2.SettingsGet().Resources; got.CPUWorkers != 1 || got.MemoryLimitMB != 1024 {
		t.Fatalf("reloaded %+v", got)
	}
}
