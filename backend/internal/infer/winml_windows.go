package infer

import (
	"encoding/binary"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// cgo-free wrapper over the WinMLEpCatalog C API exported by
// Microsoft.Windows.AI.MachineLearning.dll (reference/winml/WinMLEpCatalog.h).

const winmlDLLName = "Microsoft.Windows.AI.MachineLearning.dll"

// WinMLEpReadyState values.
const (
	winmlReady      = 0
	winmlNotReady   = 1
	winmlNotPresent = 2
)

// winmlPriority lists catalog EP name prefixes, best first, matched
// case-insensitively. MIGraphX (deprecated) and WebGPU (experimental) are
// deliberately absent.
var winmlPriority = []string{"NvTensorRtRtx", "AMDGPU", "OpenVINO", "QNN", "VitisAI"}

// winmlEP describes one catalog execution provider.
type winmlEP struct {
	Name        string
	Version     string
	LibraryPath string
	State       int32
	handle      uintptr // valid only while the catalog that produced it is open
}

// Ready reports whether the EP library can be registered right now.
func (e winmlEP) Ready() bool { return e.State == winmlReady }

type winmlCatalog struct {
	module                                                     windows.Handle
	handle                                                     uintptr
	release, enum, getPathSize, getPath, getState, ensureReady uintptr
}

func winmlProc(module windows.Handle, name string) (uintptr, error) {
	addr, err := windows.GetProcAddress(module, name)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", name, err)
	}
	return addr, nil
}

func winmlCheck(op string, hr uintptr) error {
	if int32(hr) < 0 {
		return fmt.Errorf("%s failed: 0x%08X", op, uint32(hr))
	}
	return nil
}

// openWinMLCatalog loads the Windows ML DLL from dir (the directory of
// onnxruntime.dll) by full path and creates a catalog. The module stays loaded
// for the life of the process.
func openWinMLCatalog(dir string) (*winmlCatalog, error) {
	module, err := windows.LoadLibraryEx(filepath.Join(dir, winmlDLLName), 0, windows.LOAD_WITH_ALTERED_SEARCH_PATH)
	if err != nil {
		return nil, fmt.Errorf("load %s: %w", winmlDLLName, err)
	}
	c := &winmlCatalog{module: module}
	create, err := winmlProc(module, "WinMLEpCatalogCreate")
	if err != nil {
		return nil, err
	}
	for name, dst := range map[string]*uintptr{
		"WinMLEpCatalogRelease":       &c.release,
		"WinMLEpCatalogEnumProviders": &c.enum,
		"WinMLEpGetLibraryPathSize":   &c.getPathSize,
		"WinMLEpGetLibraryPath":       &c.getPath,
		"WinMLEpGetReadyState":        &c.getState,
		"WinMLEpEnsureReady":          &c.ensureReady,
	} {
		if *dst, err = winmlProc(module, name); err != nil {
			return nil, err
		}
	}
	hr, _, _ := syscall.SyscallN(create, nativeArg(&c.handle))
	if err := winmlCheck("WinMLEpCatalogCreate", hr); err != nil {
		return nil, err
	}
	if c.handle == 0 {
		return nil, errors.New("WinMLEpCatalogCreate returned a null catalog")
	}
	return c, nil
}

// Close releases the catalog handle; EP handles it produced become invalid.
func (c *winmlCatalog) Close() {
	if c.handle != 0 {
		syscall.SyscallN(c.release, c.handle)
		c.handle = 0
	}
}

var (
	winmlEnumCallback = sync.OnceValue(func() uintptr { return windows.NewCallback(winmlEnumerate) })
	winmlEnumMu       sync.Mutex // serialises use of winmlEnumTarget
	winmlEnumTarget   *[]winmlEP
)

// winmlEnumerate is the WinMLEpEnumCallback. Native memory is copied through
// readNativeBytes/readNativeCString; raw addresses are never cast to Go pointers.
func winmlEnumerate(ep, info, _ uintptr) uintptr {
	ptr := unsafe.Sizeof(uintptr(0))
	raw, err := readNativeBytes(info, 5*ptr+8)
	if err != nil {
		return 1 // skip this entry, keep enumerating
	}
	field := func(i uintptr) uintptr {
		if ptr == 8 {
			return uintptr(binary.LittleEndian.Uint64(raw[i*ptr:]))
		}
		return uintptr(binary.LittleEndian.Uint32(raw[i*ptr:]))
	}
	str := func(i uintptr) string {
		if a := field(i); a != 0 {
			if s, err := readNativeCString(a); err == nil {
				return s
			}
		}
		return ""
	}
	e := winmlEP{
		Name: str(0), Version: str(1), LibraryPath: str(3),
		State:  int32(binary.LittleEndian.Uint32(raw[5*ptr:])),
		handle: ep,
	}
	if e.Name != "" && winmlEnumTarget != nil {
		*winmlEnumTarget = append(*winmlEnumTarget, e)
	}
	return 1 // TRUE: continue
}

// Enumerate lists every catalog EP. Handles are valid until Close.
func (c *winmlCatalog) Enumerate() ([]winmlEP, error) {
	winmlEnumMu.Lock()
	defer winmlEnumMu.Unlock()
	var eps []winmlEP
	winmlEnumTarget = &eps
	defer func() { winmlEnumTarget = nil }()
	hr, _, _ := syscall.SyscallN(c.enum, c.handle, winmlEnumCallback(), 0)
	if err := winmlCheck("WinMLEpCatalogEnumProviders", hr); err != nil {
		return nil, err
	}
	return eps, nil
}

// libraryPath reads the EP library path through the size/get pair, for EPs
// whose enumerated info had none (typically before they are Ready).
func (c *winmlCatalog) libraryPath(ep uintptr) (string, error) {
	var size uintptr
	hr, _, _ := syscall.SyscallN(c.getPathSize, ep, nativeArg(&size))
	if err := winmlCheck("WinMLEpGetLibraryPathSize", hr); err != nil {
		return "", err
	}
	if size == 0 || size > maxNativeString {
		return "", errors.New("invalid Windows ML library path size")
	}
	buf := make([]byte, size)
	var used uintptr
	hr, _, _ = syscall.SyscallN(c.getPath, ep, size, nativeSliceArg(buf), nativeArg(&used))
	if err := winmlCheck("WinMLEpGetLibraryPath", hr); err != nil {
		return "", err
	}
	if used > size {
		used = size
	}
	return strings.TrimRight(string(buf[:used]), "\x00"), nil
}

func (c *winmlCatalog) readyState(ep uintptr) (int32, error) {
	var state int32
	hr, _, _ := syscall.SyscallN(c.getState, ep, nativeArg(&state))
	return state, winmlCheck("WinMLEpGetReadyState", hr)
}

// pickWinMLEP applies the contract priority to a catalog listing: the first
// EP by prefix priority, in any ready state. A NotPresent EP is still a valid
// choice: WinMLEpEnsureReady downloads it. It returns false when none matches.
func pickWinMLEP(eps []winmlEP) (winmlEP, bool) {
	for _, prefix := range winmlPriority {
		for _, e := range eps {
			if strings.HasPrefix(strings.ToLower(e.Name), strings.ToLower(prefix)) {
				return e, true
			}
		}
	}
	return winmlEP{}, false
}

// Installed reports whether the EP is on the machine, so making it Ready needs
// no download (NotReady only adds it to this process's dependency graph).
func (e winmlEP) Installed() bool { return e.State != winmlNotPresent }

// winmlChoose returns the preferred catalog EP without changing its state. The
// returned handle is cleared: it dies with the catalog.
func winmlChoose(dir string) (winmlEP, error) {
	c, err := openWinMLCatalog(dir)
	if err != nil {
		return winmlEP{}, err
	}
	defer c.Close()
	e, err := c.choose()
	e.handle = 0
	return e, err
}

func (c *winmlCatalog) choose() (winmlEP, error) {
	eps, err := c.Enumerate()
	if err != nil {
		return winmlEP{}, err
	}
	e, ok := pickWinMLEP(eps)
	if !ok {
		return winmlEP{}, errors.New("no supported Windows ML hardware execution provider in the catalog")
	}
	return e, nil
}

// winmlPrepare makes the preferred catalog EP Ready and returns it with its
// library path. A NotReady EP is always made Ready (no download). A NotPresent
// EP is downloaded only when allowDownload is set; otherwise it is an error, so
// Manager.Load never starts a Store download.
func winmlPrepare(dir string, allowDownload bool) (winmlEP, error) {
	c, err := openWinMLCatalog(dir)
	if err != nil {
		return winmlEP{}, err
	}
	defer c.Close()
	e, err := c.choose()
	if err != nil {
		return winmlEP{}, err
	}
	if !e.Installed() && !allowDownload {
		return winmlEP{}, fmt.Errorf("Windows ML execution provider %s is not installed; set it up in Settings", e.Name)
	}
	if !e.Ready() {
		hr, _, _ := syscall.SyscallN(c.ensureReady, e.handle)
		if err := winmlCheck("WinMLEpEnsureReady("+e.Name+")", hr); err != nil {
			return winmlEP{}, err
		}
		if e.State, err = c.readyState(e.handle); err != nil {
			return winmlEP{}, err
		}
		if !e.Ready() {
			return winmlEP{}, fmt.Errorf("Windows ML execution provider %s is not ready (state %d)", e.Name, e.State)
		}
	}
	// Read the path after EnsureReady: the enumerated one may predate install.
	if e.LibraryPath, err = c.libraryPath(e.handle); err != nil {
		return winmlEP{}, err
	}
	e.handle = 0
	return e, nil
}
