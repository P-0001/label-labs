package gpu

import (
	"encoding/binary"
	"fmt"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// DXGI adapter enumeration plus a D3D12 feature-level probe, bound through
// windows.LazySystemDLL exactly like the ORT binding in internal/infer. This
// is the authoritative source for the §7.1 capability report: it yields
// vendor id, VRAM, and whether the adapter is a software renderer (WARP /
// Basic Display), and D3D12CreateDevice with a nil out-pointer tells us
// whether DirectML's hardware path would work — all in-process, no
// PowerShell spawn, sub-millisecond.
//
// COM vtable indices below come from dxgi.h / dxgi1_2.h. They are ABI-stable
// (DXGI never reorders published interfaces) so, unlike the ORT offsets,
// there is no version string to assert against.

var (
	modDXGI                = windows.NewLazySystemDLL("dxgi.dll")
	procCreateDXGIFactory1 = modDXGI.NewProc("CreateDXGIFactory1")
	modD3D12               = windows.NewLazySystemDLL("d3d12.dll")
	procD3D12CreateDevice  = modD3D12.NewProc("D3D12CreateDevice")
)

type guid struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

// comObject is an opaque interface pointer. Its vtable and lifetime remain
// native; Go never dereferences the COM object directly.
type comObject struct{}

func nativeArg[T any](p *T) uintptr { return uintptr(unsafe.Pointer(p)) }

func readCOMPointer(address uintptr) (uintptr, error) {
	width := unsafe.Sizeof(uintptr(0))
	bytes := make([]byte, width)
	var read uintptr
	if err := windows.ReadProcessMemory(windows.CurrentProcess(), address, &bytes[0], width, &read); err != nil {
		return 0, err
	}
	if read != width {
		return 0, fmt.Errorf("short COM vtable read: got %d, want %d", read, width)
	}
	if width == 8 {
		return uintptr(binary.LittleEndian.Uint64(bytes)), nil
	}
	return uintptr(binary.LittleEndian.Uint32(bytes)), nil
}

var (
	iidIDXGIFactory1 = guid{0x770aae78, 0xf26f, 0x4dba, [8]byte{0xa8, 0x29, 0x25, 0x3c, 0x83, 0xd1, 0xb3, 0x87}}
	iidID3D12Device  = guid{0x189819f1, 0x1db6, 0x4b57, [8]byte{0xbe, 0x54, 0x18, 0x21, 0x33, 0x9b, 0x85, 0xf7}}
)

const (
	// Native ABI audit against dxgi.h/dxgi1_2.h: IUnknown::Release has slot 2;
	// IDXGIFactory1::EnumAdapters1 has slot 12 and returns IDXGIAdapter1**;
	// IDXGIAdapter1::GetDesc1 has slot 10 and writes DXGI_ADAPTER_DESC1.
	// Every returned interface is released exactly once by comRelease.
	vtblRelease       = 2
	vtblEnumAdapters1 = 12
	vtblGetDesc1      = 10

	dxgiErrorNotFound        = 0x887A0002
	dxgiAdapterFlagSoftware  = 0x2
	d3dFeatureLevel11_0      = 0xb000
	dxgiAdapterDescNameChars = 128
)

// dxgiAdapterDesc1 mirrors DXGI_ADAPTER_DESC1 (dxgi.h) for x64.
type dxgiAdapterDesc1 struct {
	Description           [dxgiAdapterDescNameChars]uint16
	VendorID              uint32
	DeviceID              uint32
	SubSysID              uint32
	Revision              uint32
	DedicatedVideoMemory  uintptr
	DedicatedSystemMemory uintptr
	SharedSystemMemory    uintptr
	AdapterLUID           [2]uint32
	Flags                 uint32
	_                     uint32
}

func comCall(obj *comObject, index int, args ...uintptr) uintptr {
	if obj == nil || index < 0 {
		return 0x80004005 // E_FAIL
	}
	vtbl, err := readCOMPointer(nativeArg(obj))
	if err != nil || vtbl == 0 {
		return 0x80004005 // E_FAIL
	}
	fn, err := readCOMPointer(vtbl + uintptr(index)*unsafe.Sizeof(uintptr(0)))
	if err != nil || fn == 0 {
		return 0x80004005 // E_FAIL
	}
	r, _, _ := syscall.SyscallN(fn, append([]uintptr{nativeArg(obj)}, args...)...)
	return r
}

func comRelease(obj **comObject) {
	if obj == nil || *obj == nil {
		return
	}
	comCall(*obj, vtblRelease)
	*obj = nil
}

// supportsD3D12 asks D3D12CreateDevice whether the adapter can reach
// feature level 11_0 — the floor DirectML's hardware path requires — without
// actually creating a device (ppDevice nil returns S_FALSE on success).
func supportsD3D12(adapter *comObject) bool {
	if procD3D12CreateDevice.Find() != nil {
		return false
	}
	hr, _, _ := procD3D12CreateDevice.Call(nativeArg(adapter), d3dFeatureLevel11_0, nativeArg(&iidID3D12Device), 0)
	return int32(hr) >= 0
}

// enumerateDXGI lists every adapter DXGI knows about. ok is false when the
// DXGI/D3D12 DLLs are unavailable or the factory call fails, in which case
// the caller falls back to the WMI/nvidia-smi probes.
func enumerateDXGI() (adapters []Adapter, ok bool) {
	if procCreateDXGIFactory1.Find() != nil {
		return nil, false
	}
	var factory *comObject
	hr, _, _ := procCreateDXGIFactory1.Call(nativeArg(&iidIDXGIFactory1), nativeArg(&factory))
	if int32(hr) < 0 || factory == nil {
		return nil, false
	}
	defer comRelease(&factory)

	for i := uintptr(0); ; i++ {
		var adapter *comObject
		hr := comCall(factory, vtblEnumAdapters1, i, nativeArg(&adapter))
		if uint32(hr) == dxgiErrorNotFound || adapter == nil {
			break
		}
		if int32(hr) < 0 {
			break
		}
		var desc dxgiAdapterDesc1
		if int32(comCall(adapter, vtblGetDesc1, nativeArg(&desc))) >= 0 {
			a := Adapter{
				Name:     windows.UTF16ToString(desc.Description[:]),
				VendorID: desc.VendorID,
				Vendor:   vendorFromID(desc.VendorID),
				VRAMMB:   uint64(desc.DedicatedVideoMemory) / (1024 * 1024),
				// Hyper-V guests without a GPU expose the Basic Render Driver with no
				// software flag; Microsoft's vendor id is never a real accelerator.
				Software: desc.Flags&dxgiAdapterFlagSoftware != 0 || desc.VendorID == pciVendorMicrosoft,
			}
			a.DX12 = !a.Software && supportsD3D12(adapter)
			adapters = append(adapters, a)
		}
		comRelease(&adapter)
	}
	return adapters, true
}
