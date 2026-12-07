//go:build linux || darwin

package infer

import (
	"errors"
	"fmt"
	"unsafe"

	"github.com/ebitengine/purego"
)

// ORTVersion is the pinned ONNX Runtime version.
const ORTVersion = "1.32.0"

// ortAPIVersion is ORT_API_VERSION from the pinned Unix runtime header.
const ortAPIVersion = 32

// Positions of the OrtApi members we call, in struct OrtApi declaration order
// in the Unix runtime header. ort_unix_api_test.go verifies these slots.
const (
	idxGetErrorMessage                = 2
	idxCreateEnv                      = 3
	idxCreateSession                  = 7
	idxRun                            = 9
	idxCreateSessionOptions           = 10
	idxSetSessionExecutionMode        = 13
	idxSetSessionGraphOptimizationLvl = 23
	idxSetIntraOpNumThreads           = 24
	idxSetInterOpNumThreads           = 25
	idxSessionGetInputCount           = 30
	idxSessionGetOutputCount          = 31
	idxSessionGetInputTypeInfo        = 33
	idxSessionGetInputName            = 36
	idxSessionGetOutputName           = 37
	idxCreateTensorWithDataAsOrtValue = 49
	idxGetTensorMutableData           = 51
	idxCastTypeInfoToTensorInfo       = 55
	idxGetTensorElementType           = 60
	idxGetDimensionsCount             = 61
	idxGetDimensions                  = 62
	idxGetTensorTypeAndShape          = 65
	idxCreateCpuMemoryInfo            = 69
	idxGetAllocatorWithDefaultOptions = 78
	idxReleaseEnv                     = 92
	idxReleaseStatus                  = 93
	idxReleaseMemoryInfo              = 94
	idxReleaseSession                 = 95
	idxReleaseValue                   = 96
	idxReleaseTypeInfo                = 98
	idxReleaseTensorTypeAndShapeInfo  = 99
	idxReleaseSessionOptions          = 100
	idxSessionGetModelMetadata        = 111
	idxMetadataLookupCustomMap        = 116
	idxReleaseModelMetadata           = 118
)

// ortAPIIndices maps OrtApi member names (as in the header) to the constants above.
var ortAPIIndices = map[string]int{
	"GetErrorMessage":                      idxGetErrorMessage,
	"CreateEnv":                            idxCreateEnv,
	"CreateSession":                        idxCreateSession,
	"Run":                                  idxRun,
	"CreateSessionOptions":                 idxCreateSessionOptions,
	"SetSessionExecutionMode":              idxSetSessionExecutionMode,
	"SetSessionGraphOptimizationLevel":     idxSetSessionGraphOptimizationLvl,
	"SetIntraOpNumThreads":                 idxSetIntraOpNumThreads,
	"SetInterOpNumThreads":                 idxSetInterOpNumThreads,
	"SessionGetInputCount":                 idxSessionGetInputCount,
	"SessionGetOutputCount":                idxSessionGetOutputCount,
	"SessionGetInputTypeInfo":              idxSessionGetInputTypeInfo,
	"SessionGetInputName":                  idxSessionGetInputName,
	"SessionGetOutputName":                 idxSessionGetOutputName,
	"CreateTensorWithDataAsOrtValue":       idxCreateTensorWithDataAsOrtValue,
	"GetTensorMutableData":                 idxGetTensorMutableData,
	"CastTypeInfoToTensorInfo":             idxCastTypeInfoToTensorInfo,
	"GetTensorElementType":                 idxGetTensorElementType,
	"GetDimensionsCount":                   idxGetDimensionsCount,
	"GetDimensions":                        idxGetDimensions,
	"GetTensorTypeAndShape":                idxGetTensorTypeAndShape,
	"CreateCpuMemoryInfo":                  idxCreateCpuMemoryInfo,
	"GetAllocatorWithDefaultOptions":       idxGetAllocatorWithDefaultOptions,
	"ReleaseEnv":                           idxReleaseEnv,
	"ReleaseStatus":                        idxReleaseStatus,
	"ReleaseMemoryInfo":                    idxReleaseMemoryInfo,
	"ReleaseSession":                       idxReleaseSession,
	"ReleaseValue":                         idxReleaseValue,
	"ReleaseTypeInfo":                      idxReleaseTypeInfo,
	"ReleaseTensorTypeAndShapeInfo":        idxReleaseTensorTypeAndShapeInfo,
	"ReleaseSessionOptions":                idxReleaseSessionOptions,
	"SessionGetModelMetadata":              idxSessionGetModelMetadata,
	"ModelMetadataLookupCustomMetadataMap": idxMetadataLookupCustomMap,
	"ReleaseModelMetadata":                 idxReleaseModelMetadata,
}

// Enum values from the header.
const (
	ortLoggingLevelError   = 3  // ORT_LOGGING_LEVEL_ERROR
	ortSequential          = 0  // ORT_SEQUENTIAL
	ortEnableAll           = 99 // ORT_ENABLE_ALL
	ortArenaAllocator      = 1  // OrtArenaAllocator
	ortMemTypeDefault      = 0  // OrtMemTypeDefault
	ortFloatElementType    = 1  // ONNX_TENSOR_ELEMENT_DATA_TYPE_FLOAT
	maxNativeStringBytes   = 1 << 20
	ortApiTableMinFunction = idxReleaseModelMetadata + 1
)

type (
	ortEnv             struct{}
	ortSession         struct{}
	ortSessionOptions  struct{}
	ortMemoryInfo      struct{}
	ortValue           struct{}
	ortTypeInfo        struct{}
	ortTensorShapeInfo struct{}
	ortModelMetadata   struct{}
	ortStatus          struct{}
	ortRunOptions      struct{}
)

// ortAllocator mirrors the OrtAllocator C ABI layout.
type ortAllocator struct {
	version uint32
	_       uint32
	alloc   uintptr
	free    uintptr
	info    uintptr
	reserve uintptr
}

// ortAPIBase mirrors struct OrtApiBase.
type ortAPIBase struct {
	getAPI           uintptr
	getVersionString uintptr
}

// ortAPI holds every OrtApi function we use, bound once when a library is opened.
type ortAPI struct {
	getErrorMessage     func(*ortStatus) *byte
	createEnv           func(int32, *byte, **ortEnv) *ortStatus
	createSession       func(*ortEnv, *byte, *ortSessionOptions, **ortSession) *ortStatus
	run                 func(*ortSession, *ortRunOptions, **byte, **ortValue, uintptr, **byte, uintptr, **ortValue) *ortStatus
	createSessionOpts   func(**ortSessionOptions) *ortStatus
	setExecutionMode    func(*ortSessionOptions, int32) *ortStatus
	setGraphOptLevel    func(*ortSessionOptions, int32) *ortStatus
	setIntraOpThreads   func(*ortSessionOptions, int32) *ortStatus
	setInterOpThreads   func(*ortSessionOptions, int32) *ortStatus
	getInputCount       func(*ortSession, *uintptr) *ortStatus
	getOutputCount      func(*ortSession, *uintptr) *ortStatus
	getInputTypeInfo    func(*ortSession, uintptr, **ortTypeInfo) *ortStatus
	getInputName        func(*ortSession, uintptr, *ortAllocator, **byte) *ortStatus
	getOutputName       func(*ortSession, uintptr, *ortAllocator, **byte) *ortStatus
	createTensor        func(*ortMemoryInfo, unsafe.Pointer, uintptr, *int64, uintptr, int32, **ortValue) *ortStatus
	getTensorData       func(*ortValue, *unsafe.Pointer) *ortStatus
	castToTensorInfo    func(*ortTypeInfo, **ortTensorShapeInfo) *ortStatus
	getTensorElemType   func(*ortTensorShapeInfo, *int32) *ortStatus
	getDimensionsCount  func(*ortTensorShapeInfo, *uintptr) *ortStatus
	getDimensions       func(*ortTensorShapeInfo, *int64, uintptr) *ortStatus
	getTensorTypeShape  func(*ortValue, **ortTensorShapeInfo) *ortStatus
	createCPUMemoryInfo func(int32, int32, **ortMemoryInfo) *ortStatus
	getDefaultAllocator func(**ortAllocator) *ortStatus
	getModelMetadata    func(*ortSession, **ortModelMetadata) *ortStatus
	lookupMetadata      func(*ortModelMetadata, *ortAllocator, *byte, **byte) *ortStatus

	releaseEnv         func(*ortEnv)
	releaseStatus      func(*ortStatus)
	releaseMemoryInfo  func(*ortMemoryInfo)
	releaseSession     func(*ortSession)
	releaseValue       func(*ortValue)
	releaseTypeInfo    func(*ortTypeInfo)
	releaseShapeInfo   func(*ortTensorShapeInfo)
	releaseOptions     func(*ortSessionOptions)
	releaseMetadata    func(*ortModelMetadata)
	allocatorFree      func(*ortAllocator, unsafe.Pointer) // bound lazily from the default allocator
	allocatorFreeBound uintptr
}

// loadORT opens the library, checks its version and binds the OrtApi functions.
// On success the caller owns lib and must Dlclose it.
func loadORT(path string) (lib uintptr, api *ortAPI, err error) {
	lib, err = purego.Dlopen(path, purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return 0, nil, err
	}
	defer func() {
		if err != nil {
			purego.Dlclose(lib)
			lib, api = 0, nil
		}
	}()
	sym, err := purego.Dlsym(lib, "OrtGetApiBase")
	if err != nil {
		return lib, nil, err
	}
	var getBase func() *ortAPIBase
	purego.RegisterFunc(&getBase, sym)
	base := getBase()
	if base == nil {
		return lib, nil, errors.New("OrtGetApiBase returned null")
	}
	var versionString func() *byte
	purego.RegisterFunc(&versionString, base.getVersionString)
	if got := nativeString(versionString()); got != ORTVersion {
		return lib, nil, fmt.Errorf("ONNX Runtime version mismatch: library %q is %q, want %s", path, got, ORTVersion)
	}
	var getAPI func(uint32) unsafe.Pointer
	purego.RegisterFunc(&getAPI, base.getAPI)
	table := getAPI(ortAPIVersion)
	if table == nil {
		return lib, nil, fmt.Errorf("ONNX Runtime does not provide API version %d", ortAPIVersion)
	}
	fns := unsafe.Slice((*uintptr)(table), ortApiTableMinFunction)
	api = &ortAPI{}
	reg := func(i int, fn any) { purego.RegisterFunc(fn, fns[i]) }
	reg(idxGetErrorMessage, &api.getErrorMessage)
	reg(idxCreateEnv, &api.createEnv)
	reg(idxCreateSession, &api.createSession)
	reg(idxRun, &api.run)
	reg(idxCreateSessionOptions, &api.createSessionOpts)
	reg(idxSetSessionExecutionMode, &api.setExecutionMode)
	reg(idxSetSessionGraphOptimizationLvl, &api.setGraphOptLevel)
	reg(idxSetIntraOpNumThreads, &api.setIntraOpThreads)
	reg(idxSetInterOpNumThreads, &api.setInterOpThreads)
	reg(idxSessionGetInputCount, &api.getInputCount)
	reg(idxSessionGetOutputCount, &api.getOutputCount)
	reg(idxSessionGetInputTypeInfo, &api.getInputTypeInfo)
	reg(idxSessionGetInputName, &api.getInputName)
	reg(idxSessionGetOutputName, &api.getOutputName)
	reg(idxCreateTensorWithDataAsOrtValue, &api.createTensor)
	reg(idxGetTensorMutableData, &api.getTensorData)
	reg(idxCastTypeInfoToTensorInfo, &api.castToTensorInfo)
	reg(idxGetTensorElementType, &api.getTensorElemType)
	reg(idxGetDimensionsCount, &api.getDimensionsCount)
	reg(idxGetDimensions, &api.getDimensions)
	reg(idxGetTensorTypeAndShape, &api.getTensorTypeShape)
	reg(idxCreateCpuMemoryInfo, &api.createCPUMemoryInfo)
	reg(idxGetAllocatorWithDefaultOptions, &api.getDefaultAllocator)
	reg(idxSessionGetModelMetadata, &api.getModelMetadata)
	reg(idxMetadataLookupCustomMap, &api.lookupMetadata)
	reg(idxReleaseEnv, &api.releaseEnv)
	reg(idxReleaseStatus, &api.releaseStatus)
	reg(idxReleaseMemoryInfo, &api.releaseMemoryInfo)
	reg(idxReleaseSession, &api.releaseSession)
	reg(idxReleaseValue, &api.releaseValue)
	reg(idxReleaseTypeInfo, &api.releaseTypeInfo)
	reg(idxReleaseTensorTypeAndShapeInfo, &api.releaseShapeInfo)
	reg(idxReleaseSessionOptions, &api.releaseOptions)
	reg(idxReleaseModelMetadata, &api.releaseMetadata)
	return lib, api, nil
}

// check converts an OrtStatus into an error and releases it.
func (a *ortAPI) check(st *ortStatus) error {
	if st == nil {
		return nil
	}
	msg := nativeString(a.getErrorMessage(st))
	a.releaseStatus(st)
	if msg == "" {
		msg = "ONNX Runtime error"
	}
	return errors.New(msg)
}

// freeNative releases memory the allocator handed out.
func (a *ortAPI) freeNative(alloc *ortAllocator, p *byte) {
	if alloc == nil || p == nil || alloc.free == 0 {
		return
	}
	if a.allocatorFree == nil || a.allocatorFreeBound != alloc.free {
		purego.RegisterFunc(&a.allocatorFree, alloc.free)
		a.allocatorFreeBound = alloc.free
	}
	a.allocatorFree(alloc, unsafe.Pointer(p))
}

// nativeString copies a NUL-terminated C string. The scan is bounded.
func nativeString(p *byte) string {
	if p == nil {
		return ""
	}
	for n := 0; n < maxNativeStringBytes; n++ {
		if *(*byte)(unsafe.Add(unsafe.Pointer(p), n)) == 0 {
			return string(unsafe.Slice(p, n))
		}
	}
	return ""
}

// cString returns a NUL-terminated copy of s. Keep the slice alive across the call.
func cString(s string) []byte { return append([]byte(s), 0) }
