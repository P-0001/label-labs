// Package gpu builds the capability report behind the AI acceleration
// picker: which adapters are present, who made them, and whether they can run DirectML
// (DX12 feature level 11_0) and whether Windows ML is supported — so the
// renderer can offer the CPU / DirectML / Windows ML tiers with unavailable
// ones greyed out rather than hidden.
//
// Primary source is DXGI (dxgi_windows.go): in-process, authoritative,
// milliseconds. PowerShell WMI and nvidia-smi probes remain as a fallback for
// environments where DXGI is unavailable. Run serially they froze a no-GPU
// machine for up to 12 s, so the fallback runs them concurrently (worst case
// one probeTimeout), and the DXGI path avoids spawning PowerShell at all.
package gpu

import (
	"context"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

const probeTimeout = 6 * time.Second

// Vendor names are the stable ids the renderer/tier logic keys on.
const (
	VendorNvidia    = "nvidia"
	VendorAMD       = "amd"
	VendorIntel     = "intel"
	VendorMicrosoft = "microsoft" // WARP / Basic Render Driver — software only
	VendorOther     = "other"
)

// PCI vendor ids as reported in DXGI_ADAPTER_DESC1.VendorId.
const (
	pciVendorNvidia    = 0x10DE
	pciVendorAMD       = 0x1002
	pciVendorATI       = 0x1022
	pciVendorIntel     = 0x8086
	pciVendorMicrosoft = 0x1414
)

// Adapter describes one detected GPU adapter.
type Adapter struct {
	Name     string `json:"name"`
	Vendor   string `json:"vendor"`
	VendorID uint32 `json:"vendor_id,omitempty"`
	VRAMMB   uint64 `json:"vram_mb,omitempty"`
	// Software marks WARP / Basic Display adapters: DirectML would run on
	// them but no faster than the CPU EP, so they never make a tier available.
	Software bool `json:"software"`
	// DX12 is true when D3D12CreateDevice reports feature level 11_0 — the
	// DirectML hardware floor. Always false from the WMI fallback, which has
	// no way to know.
	DX12 bool `json:"dx12"`
}

// MinWinMLBuild is the first Windows build that ships the Windows ML runtime
// the winml tier needs (Windows 11 24H2).
const MinWinMLBuild = 26100

// Report is the capability summary. HasDX12 gates the DirectML tier and
// WindowsBuild the Windows ML tier; HasNvidia is informational only.
type Report struct {
	GPUs      []Adapter `json:"gpus"`
	HasNvidia bool      `json:"hasNvidia"`
	HasDX12   bool      `json:"hasDX12"`
	// Source records which detector produced the report: "dxgi", "wmi",
	// "nvidia-smi", or "none". Surfaced so a greyed-out tier can say why.
	Source string `json:"source"`
	// WindowsBuild is the OS build number; 0 off Windows or when unknown.
	WindowsBuild int `json:"windowsBuild"`
}

// WinMLSupported reports whether this OS build can run the Windows ML tier.
func (r Report) WinMLSupported() bool { return r.WindowsBuild >= MinWinMLBuild }

var (
	cacheOnce sync.Once
	cached    Report
)

var (
	nvidiaRe = regexp.MustCompile(`(?i)nvidia`)
	amdRe    = regexp.MustCompile(`(?i)\b(amd|radeon|ati)\b`)
	intelRe  = regexp.MustCompile(`(?i)intel`)
	// Software/remote adapters WMI lists that are never usable accelerators.
	softwareRe = regexp.MustCompile(`(?i)microsoft (basic|remote) (display|render)`)
)

func vendorFromID(id uint32) string {
	switch id {
	case pciVendorNvidia:
		return VendorNvidia
	case pciVendorAMD, pciVendorATI:
		return VendorAMD
	case pciVendorIntel:
		return VendorIntel
	case pciVendorMicrosoft:
		return VendorMicrosoft
	}
	return VendorOther
}

func vendorFromName(name string) string {
	switch {
	case nvidiaRe.MatchString(name):
		return VendorNvidia
	case amdRe.MatchString(name):
		return VendorAMD
	case intelRe.MatchString(name):
		return VendorIntel
	case softwareRe.MatchString(name):
		return VendorMicrosoft
	}
	return VendorOther
}

func psExec(ctx context.Context, cmd string) string {
	c := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", cmd)
	out, err := c.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// detectWMI asks WMI for every video controller, returning each controller
// name so the fallback report still lists non-NVIDIA adapters.
func detectWMI(ctx context.Context) []Adapter {
	list := psExec(ctx, "Get-CimInstance Win32_VideoController | Select-Object -ExpandProperty Name")
	if list == "" {
		return nil
	}
	var out []Adapter
	for _, line := range strings.Split(list, "\n") {
		name := strings.TrimSpace(strings.TrimRight(line, "\r"))
		if name == "" {
			continue
		}
		vendor := vendorFromName(name)
		out = append(out, Adapter{Name: name, Vendor: vendor, Software: vendor == VendorMicrosoft})
	}
	return out
}

// detectNvidiaSMI is the last-resort NVIDIA probe.
func detectNvidiaSMI(ctx context.Context) bool {
	smi := psExec(ctx, `try { (Get-Command nvidia-smi -ErrorAction Stop).Source } catch { "" }`)
	return smi != ""
}

// Detect returns the cached capability report (matching gpu-check.js's
// module-level cache — a GPU doesn't appear/disappear mid-session).
func Detect() Report {
	cacheOnce.Do(func() {
		cached = detectNow()
		cached.WindowsBuild = windowsBuild()
	})
	return cached
}

func detectNow() Report {
	if runtime.GOOS != "windows" {
		return Report{GPUs: []Adapter{}, Source: "none"}
	}
	if adapters, ok := enumerateDXGI(); ok && hasHardware(adapters) {
		return summarize(adapters, "dxgi")
	}

	ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
	defer cancel()

	var wg sync.WaitGroup
	var wmi []Adapter
	var smiFound bool

	wg.Add(2)
	go func() {
		defer wg.Done()
		wmi = detectWMI(ctx)
	}()
	go func() {
		defer wg.Done()
		smiFound = detectNvidiaSMI(ctx)
	}()
	wg.Wait()

	if len(wmi) > 0 {
		return summarize(wmi, "wmi")
	}
	if smiFound {
		return summarize([]Adapter{{Name: "NVIDIA GPU (via nvidia-smi)", Vendor: VendorNvidia}}, "nvidia-smi")
	}
	return Report{GPUs: []Adapter{}, Source: "none"}
}

func hasHardware(adapters []Adapter) bool {
	for _, a := range adapters {
		if !a.Software {
			return true
		}
	}
	return false
}

// summarize derives HasNvidia and HasDX12 from the adapter list. Software
// adapters never count towards either.
func summarize(adapters []Adapter, source string) Report {
	r := Report{GPUs: adapters, Source: source}
	for _, a := range adapters {
		if a.Software {
			continue
		}
		if a.DX12 {
			r.HasDX12 = true
		}
		if a.Vendor == VendorNvidia {
			r.HasNvidia = true
		}
	}
	return r
}
