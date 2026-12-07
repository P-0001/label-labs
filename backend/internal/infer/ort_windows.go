package infer

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"

	"labellabs-backend/internal/logging"
)

// RuntimeLibraryEnv overrides the ONNX Runtime library location.
const RuntimeLibraryEnv = "LL_ORT_LIBRARY"

const (
	ORTVersion    = "1.28.3"
	ortAPIVersion = 28
	ortSequential = 0 // ExecutionMode.ORT_SEQUENTIAL
)

// OrtApi slot indexes. OrtApi is append-only. These slots were verified against
// the Microsoft.Windows.AI.MachineLearning 2.5.96 header (ORT 1.28.3).
// ort_windows_api_test.go verifies the indexes used here.
const (
	idxGetErrorMessage              = 2
	idxCreateEnv                    = 3
	idxCreateSession                = 7
	idxRun                          = 9
	idxCreateSessionOptions         = 10
	idxSetSessionExecutionMode      = 13
	idxSetIntraOpNumThreads         = 24 // Slot 15 is DisableProfiling; 24 is SetIntraOpNumThreads.
	idxDisableMemPattern            = 17
	idxSessionGetInputCount         = 30
	idxSessionGetOutputCount        = 31
	idxSessionGetInputTypeInfo      = 33
	idxSessionGetInputName          = 36
	idxSessionGetOutputName         = 37
	idxCreateTensorWithDataAsOrtVal = 49
	idxGetTensorMutableData         = 51
	idxCastTypeInfoToTensorInfo     = 55
	idxGetTensorElementType         = 60
	idxGetDimensionsCount           = 61
	idxGetDimensions                = 62
	idxGetTensorTypeAndShape        = 65
	idxCreateCpuMemoryInfo          = 69
	idxGetAllocatorWithDefault      = 78
	idxReleaseEnv                   = 92
	idxReleaseStatus                = 93
	idxReleaseMemoryInfo            = 94
	idxReleaseSession               = 95
	idxReleaseValue                 = 96
	idxReleaseTypeInfo              = 98
	idxReleaseTensorShapeInfo       = 99
	idxReleaseSessionOptions        = 100
	idxSessionGetModelMetadata      = 111
	idxMetadataLookupCustomMap      = 116
	idxReleaseModelMetadata         = 118
	idxAddSessionConfigEntry        = 130

	// Execution-provider device API, used by the "winml" provider.
	idxRegisterExecutionProviderLibrary        = 301
	idxGetEpDevices                            = 303
	idxSessionOptionsAppendExecutionProviderV2 = 304
	idxEpDeviceEpName                          = 312
)

//lint:ignore U1000 mirrors OrtAllocator C ABI layout
type ortAllocator struct {
	version uint32
	_       uint32
	alloc   uintptr
	free    uintptr
	info    uintptr
	reserve uintptr
}

// These opaque types keep native ownership explicit at every out parameter.
// The C API owns their storage; Go only holds the typed address.
type ortEnv struct{}
type ortSession struct{}
type ortMemoryInfo struct{}
type ortValue struct{}
type ortSessionOptions struct{}
type ortTypeInfo struct{}
type ortTensorShapeInfo struct{}
type ortModelMetadata struct{}

// Session is a loaded ONNX Runtime inference session.
type Session struct {
	dll                   *windows.DLL
	api                   uintptr
	env                   *ortEnv
	session               *ortSession
	memoryInfo            *ortMemoryInfo
	inputName, outputName string
	inputShape            []int64
	classNames            []string
	apiFns                []uintptr
	lifeMu                sync.Mutex
	runMu                 sync.Mutex
	runs                  sync.WaitGroup
	closed                bool
}

const (
	maxNativeString       = 64 << 10
	ortRequiredFunctionN  = idxEpDeviceEpName + 1
	maxNativePointerTable = 512
)

func nativeArg[T any](p *T) uintptr { return uintptr(unsafe.Pointer(p)) }

func nativeSliceArg[T any](v []T) uintptr {
	if len(v) == 0 {
		return 0
	}
	return uintptr(unsafe.Pointer(unsafe.SliceData(v)))
}

// readNativeBytes copies memory owned by a native library before Go inspects
// it. This keeps raw uintptr values out of typed Go pointers and bounds every
// diagnostic/string read.
func readNativeBytes(address, size uintptr) ([]byte, error) {
	if address == 0 || size == 0 || size > maxNativeString {
		return nil, errors.New("invalid native memory read")
	}
	bytes := make([]byte, size)
	var read uintptr
	if err := windows.ReadProcessMemory(windows.CurrentProcess(), address, &bytes[0], size, &read); err != nil {
		return nil, err
	}
	if read != size {
		return nil, fmt.Errorf("short native memory read: got %d, want %d", read, size)
	}
	return bytes, nil
}

func readNativePointerTable(address uintptr, count int) ([]uintptr, error) {
	if count <= 0 || count > maxNativePointerTable {
		return nil, errors.New("invalid native function table size")
	}
	bytes, err := readNativeBytes(address, uintptr(count)*unsafe.Sizeof(uintptr(0)))
	if err != nil {
		return nil, err
	}
	result := make([]uintptr, count)
	width := int(unsafe.Sizeof(uintptr(0)))
	for i := range result {
		if width == 8 {
			result[i] = uintptr(binary.LittleEndian.Uint64(bytes[i*width:]))
		} else {
			result[i] = uintptr(binary.LittleEndian.Uint32(bytes[i*width:]))
		}
		if result[i] == 0 {
			return nil, fmt.Errorf("native function table slot %d is null", i)
		}
	}
	return result, nil
}

func readNativeCString(address uintptr) (string, error) {
	const chunk = uintptr(256)
	result := make([]byte, 0, chunk)
	const page = uintptr(4096)
	for offset := uintptr(0); offset < maxNativeString; {
		// Never read past the current page: a string that ends just before an
		// unmapped page must not fail on the bytes after its NUL.
		n := min(chunk, page-(address+offset)%page)
		bytes, err := readNativeBytes(address+offset, n)
		offset += n
		if err != nil {
			return "", err
		}
		for _, b := range bytes {
			if b == 0 {
				return string(result), nil
			}
			result = append(result, b)
		}
	}
	return "", errors.New("native string exceeds bound")
}

// RuntimeLibraryPath locates onnxruntime.dll. It ships next to the executable
// together with DirectML.dll and Microsoft.Windows.AI.MachineLearning.dll.
// Order: $LL_ORT_LIBRARY, then <exe dir>/onnxruntime.dll.
func RuntimeLibraryPath() (string, error) {
	if p := os.Getenv(RuntimeLibraryEnv); p != "" {
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
		if st, err := os.Stat(p); err != nil || st.IsDir() {
			return "", fmt.Errorf("%s=%q does not point to a readable file", RuntimeLibraryEnv, p)
		}
		return p, nil
	}
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("locate executable: %w", err)
	}
	if r, e := filepath.EvalSymlinks(exe); e == nil {
		exe = r
	}
	path := filepath.Join(filepath.Dir(exe), "onnxruntime.dll")
	if st, e := os.Stat(path); e != nil || st.IsDir() {
		return "", fmt.Errorf("ONNX Runtime library not found (tried %s); reinstall the app or set %s", path, RuntimeLibraryEnv)
	}
	return path, nil
}

// OpenSession opens modelPath against the ONNX Runtime build at dllPath.
// provider names the accelerator to request — "" or "cpu" for the default
// CPU provider, "directml" for the DML execution provider, "winml" for the
// hardware execution provider chosen from the Windows ML catalog. The caller
// decides what to do when a non-CPU provider fails; see Manager.Load's fallback.
func OpenSession(dllPath, modelPath, provider string) (_ *Session, err error) {
	return OpenSessionWithThreads(dllPath, modelPath, provider, 0)
}

// OpenSessionWithThreads is used by the benchmark harness to sweep the pinned
// ORT intra-op setting without changing production defaults.
func OpenSessionWithThreads(dllPath, modelPath, provider string, intraOpThreads int) (*Session, error) {
	return openSession(dllPath, modelPath, provider, intraOpThreads, "")
}

// openSession adds EPContext caching for the "winml" provider when cacheRoot is
// set (see epcontext_cache.go). Caching never fails a load: every cache problem
// is logged and the model opens the ordinary way.
func openSession(dllPath, modelPath, provider string, intraOpThreads int, cacheRoot string) (*Session, error) {
	if cacheRoot == "" || !strings.EqualFold(provider, "winml") || !strings.EqualFold(filepath.Ext(modelPath), ".onnx") {
		return openSessionCore(dllPath, modelPath, provider, intraOpThreads, sessionExtras{})
	}
	ep, err := winmlPrepare(filepath.Dir(dllPath), false)
	if err != nil {
		return openSessionCore(dllPath, modelPath, provider, intraOpThreads, sessionExtras{}) // reports the same error
	}
	sum, err := fileSHA256(modelPath)
	if err != nil {
		logging.Warn("AI", "EPContext cache skipped: "+err.Error())
		return openSessionCore(dllPath, modelPath, provider, intraOpThreads, sessionExtras{})
	}
	// A driver or EP update can replace the library without bumping the
	// catalog version, so its size and mtime are part of the identity too.
	epVersion := ep.Version
	if st, statErr := os.Stat(ep.LibraryPath); statErr == nil {
		epVersion += fmt.Sprintf("+%d-%d", st.Size(), st.ModTime().UnixNano())
	}
	want := epContextMeta{EP: ep.Name, EPVersion: epVersion, ORTVersion: ORTVersion, ModelSHA256: sum}
	key := epContextKey(sum, ep.Name, epVersion, ORTVersion)
	entry := filepath.Join(cacheRoot, key)
	cached, meta, hit, err := lookupEpContext(cacheRoot, key, want)
	if hit {
		s, openErr := openSessionCore(dllPath, cached, provider, intraOpThreads, sessionExtras{fallbackNames: meta.ClassNames})
		if openErr == nil {
			return s, nil
		}
		err = openErr
	}
	if err != nil {
		logging.Warn("AI", "EPContext cache entry dropped: "+err.Error())
		_ = os.RemoveAll(entry)
	}

	stage, err := newEpContextStage(cacheRoot)
	if err != nil {
		logging.Warn("AI", "EPContext cache skipped: "+err.Error())
		return openSessionCore(dllPath, modelPath, provider, intraOpThreads, sessionExtras{})
	}
	defer os.RemoveAll(stage) // gone after a successful install; otherwise cleans up
	s, err := openSessionCore(dllPath, modelPath, provider, intraOpThreads,
		sessionExtras{epContextPath: filepath.Join(stage, epContextModelFile)})
	if err != nil {
		// The EP may not support EPContext. Retry plainly; a real failure
		// repeats and surfaces for Load's tier fallback.
		logging.Warn("AI", "EPContext compile failed, retrying without cache: "+err.Error())
		return openSessionCore(dllPath, modelPath, provider, intraOpThreads, sessionExtras{})
	}
	want.ClassNames = s.classNames
	// The compile read modelPath again; if it changed since it was hashed,
	// the dump belongs to a different model than the key says.
	if again, hashErr := fileSHA256(modelPath); hashErr != nil || again != sum {
		logging.Warn("AI", "EPContext cache not saved: model changed during compile")
		return s, nil
	}
	if err := installEpContext(cacheRoot, key, stage, want); err != nil {
		logging.Warn("AI", "EPContext cache not saved: "+err.Error())
	}
	return s, nil
}

// sessionExtras are optional per-open settings owned by the EPContext cache.
type sessionExtras struct {
	epContextPath string   // when set, ORT dumps an embedded EPContext model here
	fallbackNames []string // used when the opened model carries no class names
}

func openSessionCore(dllPath, modelPath, provider string, intraOpThreads int, extras sessionExtras) (_ *Session, err error) {
	if !strings.EqualFold(filepath.Ext(modelPath), ".onnx") {
		return nil, errors.New("onnx_model_required")
	}
	s := &Session{}
	defer func() {
		if err != nil {
			s.Close()
		}
	}()

	// Two different loads have to find the neighbouring DLLs, and they need
	// different mechanisms:
	//
	//   LOAD_WITH_ALTERED_SEARCH_PATH covers onnxruntime.dll's own static
	//   imports (DirectML.dll).
	//
	//   SetDllDirectory covers loads made later, at runtime, by name from
	//   inside the runtime or an execution provider — Microsoft.Windows.AI.
	//   MachineLearning.dll sits beside onnxruntime.dll and is loaded by
	//   full path, but whatever it or a catalog EP loads by bare name uses
	//   the standard search order, which would otherwise never look here. It
	//   also drops the current working directory from that order, which is no
	//   loss. There is no CUDA: DirectML.dll and the Windows ML DLL both live
	//   beside onnxruntime.dll.
	dir := filepath.Dir(dllPath)
	if err := windows.SetDllDirectory(dir); err != nil {
		return nil, fmt.Errorf("set DLL directory %s: %w", dir, err)
	}
	handle, err := windows.LoadLibraryEx(dllPath, 0, windows.LOAD_WITH_ALTERED_SEARCH_PATH)
	if err != nil {
		return nil, fmt.Errorf("load ONNX Runtime: %w", err)
	}
	s.dll = &windows.DLL{Name: dllPath, Handle: handle}
	getBase, err := s.dll.FindProc("OrtGetApiBase")
	if err != nil {
		return nil, err
	}
	base, _, _ := getBase.Call()
	if base == 0 {
		return nil, errors.New("OrtGetApiBase returned null")
	}
	baseTable, err := readNativePointerTable(base, 2)
	if err != nil {
		return nil, fmt.Errorf("read OrtApiBase: %w", err)
	}
	versionPtr, _, _ := syscall.SyscallN(baseTable[1])
	version, err := readNativeCString(versionPtr)
	if err != nil {
		return nil, fmt.Errorf("read ONNX Runtime version: %w", err)
	}
	if version != ORTVersion {
		return nil, fmt.Errorf("ONNX Runtime version %s, expected %s", version, ORTVersion)
	}
	s.api, _, _ = syscall.SyscallN(baseTable[0], ortAPIVersion)
	if s.api == 0 {
		return nil, errors.New("ONNX Runtime API version mismatch")
	}
	s.apiFns, err = readNativePointerTable(s.api, ortRequiredFunctionN)
	if err != nil {
		return nil, fmt.Errorf("read OrtApi: %w", err)
	}

	logID, _ := windows.BytePtrFromString("labellabs")
	status, _, _ := syscall.SyscallN(s.fn(idxCreateEnv), 3, nativeArg(logID), nativeArg(&s.env))
	runtime.KeepAlive(logID)
	if err := s.check(status); err != nil {
		return nil, err
	}
	if s.env == nil {
		return nil, errors.New("ONNX Runtime returned null environment")
	}

	var options *ortSessionOptions
	status, _, _ = syscall.SyscallN(s.fn(idxCreateSessionOptions), nativeArg(&options))
	if err := s.check(status); err != nil {
		return nil, err
	}
	if options == nil {
		return nil, errors.New("ONNX Runtime returned null session options")
	}
	defer syscall.SyscallN(s.fn(idxReleaseSessionOptions), nativeArg(options))
	if err := s.appendProvider(nativeArg(options), provider); err != nil {
		return nil, err
	}
	if extras.epContextPath != "" {
		for _, kv := range [][2]string{
			{epContextEnableKey, "1"},
			{epContextFilePathKey, extras.epContextPath},
			{epContextEmbedModeKey, "1"},
		} {
			if err := s.addConfigEntry(nativeArg(options), kv[0], kv[1]); err != nil {
				return nil, err
			}
		}
	}
	if intraOpThreads < 0 {
		return nil, errors.New("intra-op threads must be non-negative")
	}
	if intraOpThreads > 0 {
		status, _, _ = syscall.SyscallN(s.fn(idxSetIntraOpNumThreads), nativeArg(options), uintptr(intraOpThreads))
		if err := s.check(status); err != nil {
			return nil, err
		}
	}
	widePath, err := windows.UTF16PtrFromString(modelPath)
	if err != nil {
		return nil, err
	}
	status, _, _ = syscall.SyscallN(s.fn(idxCreateSession), nativeArg(s.env), nativeArg(widePath), nativeArg(options), nativeArg(&s.session))
	runtime.KeepAlive(widePath)
	if err := s.check(status); err != nil {
		return nil, err
	}
	if s.session == nil {
		return nil, errors.New("ONNX Runtime returned null session")
	}

	var inputCount, outputCount uintptr
	if status, _, _ = syscall.SyscallN(s.fn(idxSessionGetInputCount), nativeArg(s.session), nativeArg(&inputCount)); status != 0 {
		return nil, s.check(status)
	}
	if status, _, _ = syscall.SyscallN(s.fn(idxSessionGetOutputCount), nativeArg(s.session), nativeArg(&outputCount)); status != 0 {
		return nil, s.check(status)
	}
	if inputCount != 1 || outputCount != 1 {
		return nil, fmt.Errorf("unsupported model: expected one input and output, got %d and %d", inputCount, outputCount)
	}

	var allocator *ortAllocator
	status, _, _ = syscall.SyscallN(s.fn(idxGetAllocatorWithDefault), nativeArg(&allocator))
	if err := s.check(status); err != nil {
		return nil, err
	}
	if allocator == nil {
		return nil, errors.New("ONNX Runtime returned null allocator")
	}
	if s.inputName, err = s.sessionName(idxSessionGetInputName, allocator); err != nil {
		return nil, err
	}
	if s.outputName, err = s.sessionName(idxSessionGetOutputName, allocator); err != nil {
		return nil, err
	}
	if s.inputShape, err = s.sessionInputShape(); err != nil {
		return nil, err
	}
	if len(s.inputShape) != 4 || s.inputShape[1] != 3 {
		return nil, fmt.Errorf("unsupported input shape %v", s.inputShape)
	}
	if s.inputShape[0] <= 0 {
		s.inputShape[0] = 1
	}
	if s.inputShape[2] <= 0 {
		s.inputShape[2] = 640
	}
	if s.inputShape[3] <= 0 {
		s.inputShape[3] = 640
	}
	if s.inputShape[0] != 1 || s.inputShape[2] > 16384 || s.inputShape[3] > 16384 {
		return nil, fmt.Errorf("unsupported input shape %v", s.inputShape)
	}
	if names, metadataErr := s.metadataValue(allocator, "names"); metadataErr == nil {
		s.classNames, err = parseClassNames(names)
		if err != nil {
			return nil, fmt.Errorf("invalid model class metadata: %w", err)
		}
	}
	// An EPContext model may not carry the original metadata.
	s.classNames = classNamesOrFallback(s.classNames, extras.fallbackNames)
	if len(s.classNames) == 0 {
		return nil, errors.New("model has no class names metadata")
	}

	status, _, _ = syscall.SyscallN(s.fn(idxCreateCpuMemoryInfo), 1, 0, nativeArg(&s.memoryInfo))
	if err := s.check(status); err != nil {
		return nil, err
	}
	if s.memoryInfo == nil {
		return nil, errors.New("ONNX Runtime returned null memory info")
	}
	return s, nil
}

// appendProvider configures the session options for a GPU execution provider.
// DirectML requires memory patterns off and sequential execution (its EP does
// not support ORT's parallel path), per the DML EP docs; the append itself is
// a plain DLL export, not an OrtApi slot. "winml" registers the catalog EP's
// library and appends its first matching device through the V2 EP API.
func (s *Session) appendProvider(options uintptr, provider string) error {
	switch strings.ToLower(provider) {
	case "", "cpu":
		return nil
	case "directml":
		if err := s.check(callN(s.fn(idxDisableMemPattern), options)); err != nil {
			return err
		}
		if err := s.check(callN(s.fn(idxSetSessionExecutionMode), options, ortSequential)); err != nil {
			return err
		}
		appendDML, err := s.dll.FindProc("OrtSessionOptionsAppendExecutionProvider_DML")
		if err != nil {
			return fmt.Errorf("runtime has no DirectML provider: %w", err)
		}
		status, _, _ := syscall.SyscallN(appendDML.Addr(), options, uintptr(gpuDevice.Load()))
		return s.check(status)
	case "winml":
		return s.appendWinML(options)
	}
	return fmt.Errorf("unknown execution provider %q", provider)
}

// appendWinML never downloads: a catalog EP that is not already Ready is an
// error, which Manager.Load turns into a fallback.
func (s *Session) appendWinML(options uintptr) error {
	choice, err := winmlPrepare(filepath.Dir(s.dll.Name), false)
	if err != nil {
		return err
	}
	// The env outlives a single session (Load opens the next session before
	// closing the previous one), so the library may already be registered.
	if device, err := s.findEpDevice(choice.Name); err == nil && device != 0 {
		return s.appendEpDevice(options, device)
	}
	name, err := windows.BytePtrFromString(choice.Name)
	if err != nil {
		return err
	}
	path, err := windows.UTF16PtrFromString(choice.LibraryPath)
	if err != nil {
		return err
	}
	status, _, _ := syscall.SyscallN(s.fn(idxRegisterExecutionProviderLibrary), nativeArg(s.env), nativeArg(name), nativeArg(path))
	runtime.KeepAlive(name)
	runtime.KeepAlive(path)
	if err := s.check(status); err != nil && !strings.Contains(strings.ToLower(err.Error()), "already registered") {
		return fmt.Errorf("register %s: %w", choice.Name, err)
	}
	device, err := s.findEpDevice(choice.Name)
	if err != nil {
		return err
	}
	if device == 0 {
		return fmt.Errorf("no execution provider device for %s", choice.Name)
	}
	return s.appendEpDevice(options, device)
}

// findEpDevice returns the first registered EP device named epName, or 0.
func (s *Session) findEpDevice(epName string) (uintptr, error) {
	var devices uintptr
	var count uintptr
	status, _, _ := syscall.SyscallN(s.fn(idxGetEpDevices), nativeArg(s.env), nativeArg(&devices), nativeArg(&count))
	if err := s.check(status); err != nil {
		return 0, err
	}
	if count == 0 {
		return 0, nil
	}
	if count > maxNativePointerTable {
		return 0, fmt.Errorf("ONNX Runtime reported %d execution provider devices", count)
	}
	table, err := readNativePointerTable(devices, int(count))
	if err != nil {
		return 0, fmt.Errorf("read execution provider devices: %w", err)
	}
	for _, device := range table {
		namePtr, _, _ := syscall.SyscallN(s.fn(idxEpDeviceEpName), device)
		if name, err := readNativeCString(namePtr); err == nil && strings.EqualFold(name, epName) {
			return device, nil
		}
	}
	return 0, nil
}

func (s *Session) appendEpDevice(options, device uintptr) error {
	selected := []uintptr{device}
	status, _, _ := syscall.SyscallN(s.fn(idxSessionOptionsAppendExecutionProviderV2), options, nativeArg(s.env), nativeSliceArg(selected), 1, 0, 0, 0)
	runtime.KeepAlive(selected)
	return s.check(status)
}

// addConfigEntry sets one ORT session config entry (OrtApi::AddSessionConfigEntry).
func (s *Session) addConfigEntry(options uintptr, key, value string) error {
	k, err := windows.BytePtrFromString(key)
	if err != nil {
		return err
	}
	v, err := windows.BytePtrFromString(value)
	if err != nil {
		return err
	}
	status, _, _ := syscall.SyscallN(s.fn(idxAddSessionConfigEntry), options, nativeArg(k), nativeArg(v))
	runtime.KeepAlive(k)
	runtime.KeepAlive(v)
	return s.check(status)
}

func callN(fn uintptr, args ...uintptr) uintptr {
	status, _, _ := syscall.SyscallN(fn, args...)
	return status
}

// InputSize returns the model input width and height.
func (s *Session) InputSize() (width, height int) {
	return int(s.inputShape[3]), int(s.inputShape[2])
}

// ClassNames returns a copy of the model class names.
func (s *Session) ClassNames() []string {
	return append([]string(nil), s.classNames...)
}

// Run executes the model on input and returns the output tensor and its shape.
func (s *Session) Run(input []float32) ([]float32, []int64, error) {
	if err := s.beginRun(); err != nil {
		return nil, nil, err
	}
	defer s.runs.Done()
	s.runMu.Lock()
	defer s.runMu.Unlock()
	return s.runNative(input)
}

func (s *Session) beginRun() error {
	s.lifeMu.Lock()
	defer s.lifeMu.Unlock()
	if s.closed || s.session == nil {
		return errors.New("session is closed")
	}
	s.runs.Add(1)
	return nil
}

func (s *Session) runNative(input []float32) ([]float32, []int64, error) {
	w, h := s.InputSize()
	if len(input) != 3*w*h {
		return nil, nil, fmt.Errorf("input has %d floats, want %d", len(input), 3*w*h)
	}
	shape := []int64{1, 3, int64(h), int64(w)}
	var inputValue *ortValue
	status, _, _ := syscall.SyscallN(
		s.fn(idxCreateTensorWithDataAsOrtVal), nativeArg(s.memoryInfo),
		uintptr(nativeSliceArg(input)), uintptr(len(input)*4),
		nativeSliceArg(shape), uintptr(len(shape)), 1,
		nativeArg(&inputValue),
	)
	if err := s.check(status); err != nil {
		return nil, nil, err
	}
	defer s.releaseValue(inputValue)

	inputName, _ := windows.BytePtrFromString(s.inputName)
	outputName, _ := windows.BytePtrFromString(s.outputName)
	inputNames := []*byte{inputName}
	outputNames := []*byte{outputName}
	inputs := []*ortValue{inputValue}
	outputs := make([]*ortValue, 1)
	status, _, _ = syscall.SyscallN(
		s.fn(idxRun), nativeArg(s.session), 0,
		nativeSliceArg(inputNames), nativeSliceArg(inputs), 1,
		nativeSliceArg(outputNames), 1, nativeSliceArg(outputs),
	)
	runtime.KeepAlive(inputName)
	runtime.KeepAlive(outputName)
	runtime.KeepAlive(inputNames)
	runtime.KeepAlive(outputNames)
	runtime.KeepAlive(inputs)
	runtime.KeepAlive(input)
	if err := s.check(status); err != nil {
		return nil, nil, err
	}
	defer s.releaseValue(outputs[0])
	if outputs[0] == nil {
		return nil, nil, errors.New("ONNX Runtime returned a null output")
	}

	outputShape, err := s.valueShape(outputs[0])
	if err != nil {
		return nil, nil, err
	}
	count := 1
	maxInt := int(^uint(0) >> 1)
	for _, dim := range outputShape {
		if dim <= 0 {
			return nil, nil, fmt.Errorf("invalid output shape %v", outputShape)
		}
		if dim > int64(maxInt/count) {
			return nil, nil, fmt.Errorf("output shape overflows memory: %v", outputShape)
		}
		count *= int(dim)
	}
	var data *byte
	status, _, _ = syscall.SyscallN(s.fn(idxGetTensorMutableData), nativeArg(outputs[0]), nativeArg(&data))
	if err := s.check(status); err != nil {
		return nil, nil, err
	}
	if data == nil {
		return nil, nil, errors.New("ONNX Runtime returned null tensor data")
	}
	result := append([]float32(nil), unsafe.Slice((*float32)(unsafe.Pointer(data)), count)...)
	runtime.KeepAlive(data)
	return result, outputShape, nil
}

// Close releases the session and its native resources.
func (s *Session) Close() {
	s.lifeMu.Lock()
	if s.closed {
		s.lifeMu.Unlock()
		return
	}
	s.closed = true
	s.lifeMu.Unlock()
	s.runs.Wait()
	if s.api != 0 {
		if s.memoryInfo != nil {
			syscall.SyscallN(s.fn(idxReleaseMemoryInfo), nativeArg(s.memoryInfo))
			s.memoryInfo = nil
		}
		if s.session != nil {
			syscall.SyscallN(s.fn(idxReleaseSession), nativeArg(s.session))
			s.session = nil
		}
		if s.env != nil {
			syscall.SyscallN(s.fn(idxReleaseEnv), nativeArg(s.env))
			s.env = nil
		}
	}
	if s.dll != nil {
		s.dll.Release()
		s.dll = nil
	}
}

func (s *Session) fn(index int) uintptr {
	if index < 0 || index >= len(s.apiFns) {
		return 0
	}
	return s.apiFns[index]
}

func (s *Session) check(status uintptr) error {
	if status == 0 {
		return nil
	}
	message, _, _ := syscall.SyscallN(s.fn(idxGetErrorMessage), status)
	text, readErr := readNativeCString(message)
	if readErr != nil {
		text = fmt.Sprintf("ONNX Runtime status %d (message unavailable: %v)", status, readErr)
	}
	err := errors.New(text)
	syscall.SyscallN(s.fn(idxReleaseStatus), status)
	return err
}

func (s *Session) releaseValue(value *ortValue) {
	if value != nil {
		syscall.SyscallN(s.fn(idxReleaseValue), nativeArg(value))
	}
}

func (s *Session) sessionName(index int, allocator *ortAllocator) (string, error) {
	var value *byte
	status, _, _ := syscall.SyscallN(s.fn(index), nativeArg(s.session), 0, nativeArg(allocator), nativeArg(&value))
	if err := s.check(status); err != nil {
		return "", err
	}
	if value == nil {
		return "", errors.New("ONNX Runtime returned a null name")
	}
	name, err := readNativeCString(nativeArg(value))
	if allocator != nil && allocator.free != 0 {
		syscall.SyscallN(allocator.free, nativeArg(allocator), nativeArg(value))
	}
	if err != nil {
		return "", err
	}
	return name, nil
}

func (s *Session) metadataValue(allocator *ortAllocator, key string) (string, error) {
	var metadata *ortModelMetadata
	status, _, _ := syscall.SyscallN(s.fn(idxSessionGetModelMetadata), nativeArg(s.session), nativeArg(&metadata))
	if err := s.check(status); err != nil {
		return "", err
	}
	if metadata == nil {
		return "", errors.New("ONNX Runtime returned null model metadata")
	}
	defer syscall.SyscallN(s.fn(idxReleaseModelMetadata), nativeArg(metadata))
	keyPtr, _ := windows.BytePtrFromString(key)
	var value *byte
	status, _, _ = syscall.SyscallN(s.fn(idxMetadataLookupCustomMap), nativeArg(metadata), nativeArg(allocator), nativeArg(keyPtr), nativeArg(&value))
	runtime.KeepAlive(keyPtr)
	if err := s.check(status); err != nil {
		return "", err
	}
	if value == nil {
		return "", fmt.Errorf("metadata key %q not found", key)
	}
	if value == nil {
		return "", fmt.Errorf("metadata key %q returned null", key)
	}
	result, err := readNativeCString(nativeArg(value))
	if allocator != nil && allocator.free != 0 {
		syscall.SyscallN(allocator.free, nativeArg(allocator), nativeArg(value))
	}
	return result, err
}

func parseClassNames(value string) ([]string, error) {
	value = strings.TrimSpace(value)
	if len(value) < 2 || value[0] != '{' || value[len(value)-1] != '}' {
		return nil, errors.New("expected a names map")
	}
	value = value[1 : len(value)-1]
	names := make([]string, 0)
	for pos := 0; pos < len(value); {
		for pos < len(value) && (value[pos] == ' ' || value[pos] == ',') {
			pos++
		}
		start := pos
		for pos < len(value) && value[pos] >= '0' && value[pos] <= '9' {
			pos++
		}
		index, err := strconv.Atoi(value[start:pos])
		if err != nil || index != len(names) {
			return nil, errors.New("class indexes must be contiguous from zero")
		}
		for pos < len(value) && (value[pos] == ' ' || value[pos] == ':') {
			pos++
		}
		if pos >= len(value) || (value[pos] != '\'' && value[pos] != '"') {
			return nil, errors.New("class name must be quoted")
		}
		quote := value[pos]
		pos++
		var name strings.Builder
		closed := false
		for pos < len(value) {
			if value[pos] == quote {
				pos++
				closed = true
				break
			}
			if value[pos] == '\\' && pos+1 < len(value) {
				pos++
				switch value[pos] {
				case 'n':
					name.WriteByte('\n')
				case 'r':
					name.WriteByte('\r')
				case 't':
					name.WriteByte('\t')
				default:
					name.WriteByte(value[pos])
				}
				pos++
				continue
			}
			name.WriteByte(value[pos])
			pos++
		}
		if !closed {
			return nil, errors.New("unterminated class name")
		}
		names = append(names, name.String())
	}
	return names, nil
}

func (s *Session) sessionInputShape() ([]int64, error) {
	var typeInfo *ortTypeInfo
	status, _, _ := syscall.SyscallN(s.fn(idxSessionGetInputTypeInfo), nativeArg(s.session), 0, nativeArg(&typeInfo))
	if err := s.check(status); err != nil {
		return nil, err
	}
	if typeInfo == nil {
		return nil, errors.New("ONNX Runtime returned null input type info")
	}
	defer syscall.SyscallN(s.fn(idxReleaseTypeInfo), nativeArg(typeInfo))
	var tensorInfo *ortTensorShapeInfo
	status, _, _ = syscall.SyscallN(s.fn(idxCastTypeInfoToTensorInfo), nativeArg(typeInfo), nativeArg(&tensorInfo))
	if err := s.check(status); err != nil {
		return nil, err
	}
	if tensorInfo == nil {
		return nil, errors.New("ONNX Runtime returned null input tensor info")
	}
	// CastTypeInfoToTensorInfo returns a borrowed pointer into typeInfo —
	// do NOT release it; it stays valid until typeInfo is freed (see CastTypeInfoToTensorInfo in the C API header).
	return s.dimensions(tensorInfo)
}

func (s *Session) valueShape(value *ortValue) ([]int64, error) {
	var info *ortTensorShapeInfo
	status, _, _ := syscall.SyscallN(s.fn(idxGetTensorTypeAndShape), nativeArg(value), nativeArg(&info))
	if err := s.check(status); err != nil {
		return nil, err
	}
	if info == nil {
		return nil, errors.New("ONNX Runtime returned null tensor shape info")
	}
	defer syscall.SyscallN(s.fn(idxReleaseTensorShapeInfo), nativeArg(info))
	var elementType int32
	status, _, _ = syscall.SyscallN(s.fn(idxGetTensorElementType), nativeArg(info), nativeArg(&elementType))
	if err := s.check(status); err != nil {
		return nil, err
	}
	if elementType != 1 {
		return nil, fmt.Errorf("unsupported output tensor type %d", elementType)
	}
	return s.dimensions(info)
}

func (s *Session) dimensions(info *ortTensorShapeInfo) ([]int64, error) {
	var count uintptr
	status, _, _ := syscall.SyscallN(s.fn(idxGetDimensionsCount), nativeArg(info), nativeArg(&count))
	if err := s.check(status); err != nil {
		return nil, err
	}
	if count == 0 || count > 64 || count > uintptr(int(^uint(0)>>1)/int(unsafe.Sizeof(int64(0)))) {
		return nil, errors.New("tensor dimensions are invalid or too large")
	}
	dims := make([]int64, int(count))
	status, _, _ = syscall.SyscallN(s.fn(idxGetDimensions), nativeArg(info), nativeSliceArg(dims), count)
	if err := s.check(status); err != nil {
		return nil, err
	}
	return dims, nil
}
