package gpu

import (
	"reflect"
	"runtime"
	"testing"
	"time"
)

// TestDetectNowBoundedByTimeoutNotSum is the concurrency regression test for
// the fix described in the package doc comment: the fallback probes run in
// parallel, so worst case is ~one probeTimeout, never the sum of both (which
// is what the JS original could hit on a no-GPU machine: 6s + 6s = 12s).
// On a machine with DXGI the call is far faster still.
func TestDetectNowBoundedByTimeoutNotSum(t *testing.T) {
	start := time.Now()
	r := detectNow()
	elapsed := time.Since(start)
	if elapsed > probeTimeout+3*time.Second {
		t.Fatalf("detectNow took %v, expected close to one probeTimeout (%v) — probes may be running serially", elapsed, probeTimeout)
	}
	t.Logf("source=%s hasNvidia=%v hasDX12=%v adapters=%+v (%v)", r.Source, r.HasNvidia, r.HasDX12, r.GPUs, elapsed)
}

func TestDetectCachesResult(t *testing.T) {
	r1 := Detect()
	start := time.Now()
	r2 := Detect()
	elapsed := time.Since(start)
	if !reflect.DeepEqual(r1, r2) {
		t.Fatalf("cached result changed between calls: %+v vs %+v", r1, r2)
	}
	if elapsed > 50*time.Millisecond {
		t.Fatalf("second Detect() call took %v — cache not being used", elapsed)
	}
}

// TestDXGIEnumeration exercises the real COM binding. Skipped only where
// DXGI itself is unavailable (non-Windows, or a stripped-down container).
func TestDXGIEnumeration(t *testing.T) {
	adapters, ok := enumerateDXGI()
	if !ok {
		t.Skip("DXGI unavailable on this host")
	}
	if len(adapters) == 0 {
		t.Fatal("DXGI reported no adapters at all — every Windows install has at least the Basic Render Driver")
	}
	for _, a := range adapters {
		if a.Name == "" {
			t.Errorf("adapter with empty name: %+v", a)
		}
		if a.Vendor == "" {
			t.Errorf("adapter with empty vendor: %+v", a)
		}
		if a.Software && a.DX12 {
			t.Errorf("software adapter must never be marked DX12-capable: %+v", a)
		}
		if a.VendorID == pciVendorMicrosoft && !a.Software {
			t.Errorf("Microsoft vendor id should be the WARP/Basic software adapter: %+v", a)
		}
	}
}

func TestVendorFromID(t *testing.T) {
	cases := map[uint32]string{
		0x10DE: VendorNvidia, 0x1002: VendorAMD, 0x1022: VendorAMD,
		0x8086: VendorIntel, 0x1414: VendorMicrosoft, 0x5143: VendorOther,
	}
	for id, want := range cases {
		if got := vendorFromID(id); got != want {
			t.Errorf("vendorFromID(%#x) = %q, want %q", id, got, want)
		}
	}
}

func TestVendorFromName(t *testing.T) {
	cases := map[string]string{
		"NVIDIA GeForce RTX 4090":          VendorNvidia,
		"nvidia geforce":                   VendorNvidia,
		"AMD Radeon RX 7900 XTX":           VendorAMD,
		"Radeon (TM) Graphics":             VendorAMD,
		"Intel(R) UHD Graphics":            VendorIntel,
		"Microsoft Basic Display Adapter":  VendorMicrosoft,
		"Microsoft Remote Display Adapter": VendorMicrosoft,
		"Qualcomm(R) Adreno(TM) 8cx Gen 3": VendorOther,
		"Parallels Display Adapter (WDDM)": VendorOther,
	}
	for name, want := range cases {
		if got := vendorFromName(name); got != want {
			t.Errorf("vendorFromName(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestSummarizeIgnoresSoftwareAdapters(t *testing.T) {
	r := summarize([]Adapter{
		{Name: "Microsoft Basic Render Driver", Vendor: VendorMicrosoft, Software: true, DX12: false},
	}, "dxgi")
	if r.HasNvidia || r.HasDX12 {
		t.Fatalf("software-only machine must report no capabilities: %+v", r)
	}

	r = summarize([]Adapter{
		{Name: "Intel(R) UHD Graphics 770", Vendor: VendorIntel, DX12: true},
		{Name: "NVIDIA GeForce RTX 4070", Vendor: VendorNvidia, DX12: true},
		{Name: "Microsoft Basic Render Driver", Vendor: VendorMicrosoft, Software: true},
	}, "dxgi")
	if !r.HasNvidia {
		t.Errorf("expected NVIDIA adapter to set HasNvidia: %+v", r)
	}
	if !r.HasDX12 {
		t.Errorf("expected HasDX12 from hardware adapters: %+v", r)
	}

	// WMI fallback: vendor known, DX12 unknowable -> DirectML tier stays off.
	r = summarize([]Adapter{{Name: "AMD Radeon RX 6800", Vendor: VendorAMD}}, "wmi")
	if r.HasNvidia || r.HasDX12 || r.Source != "wmi" {
		t.Errorf("WMI AMD-only report wrong: %+v", r)
	}
}

func TestWinMLSupportedByBuild(t *testing.T) {
	for build, want := range map[int]bool{0: false, 22631: false, 26099: false, 26100: true, 26200: true} {
		if got := (Report{WindowsBuild: build}).WinMLSupported(); got != want {
			t.Errorf("build %d: WinMLSupported = %v, want %v", build, got, want)
		}
	}
	if runtime.GOOS != "windows" && Detect().WindowsBuild != 0 {
		t.Error("non-Windows host must report build 0")
	}
}
