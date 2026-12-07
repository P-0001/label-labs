//go:build windows

package infer

import "testing"

// Checks every OrtApi slot used by ort_windows.go against the Windows ML
// package's header (Microsoft.Windows.AI.MachineLearning 2.5.96, ORT 1.28.3).
func TestWindowsOrtAPIIndicesMatchReferenceHeader(t *testing.T) {
	members := ortReferenceMembers(t, "28")
	if ortAPIVersion != 28 {
		t.Fatalf("ortAPIVersion=%d, want 28", ortAPIVersion)
	}
	indices := map[string]int{
		"GetErrorMessage":                          idxGetErrorMessage,
		"CreateEnv":                                idxCreateEnv,
		"CreateSession":                            idxCreateSession,
		"Run":                                      idxRun,
		"CreateSessionOptions":                     idxCreateSessionOptions,
		"SetSessionExecutionMode":                  idxSetSessionExecutionMode,
		"SetIntraOpNumThreads":                     idxSetIntraOpNumThreads,
		"DisableMemPattern":                        idxDisableMemPattern,
		"SessionGetInputCount":                     idxSessionGetInputCount,
		"SessionGetOutputCount":                    idxSessionGetOutputCount,
		"SessionGetInputTypeInfo":                  idxSessionGetInputTypeInfo,
		"SessionGetInputName":                      idxSessionGetInputName,
		"SessionGetOutputName":                     idxSessionGetOutputName,
		"CreateTensorWithDataAsOrtValue":           idxCreateTensorWithDataAsOrtVal,
		"GetTensorMutableData":                     idxGetTensorMutableData,
		"CastTypeInfoToTensorInfo":                 idxCastTypeInfoToTensorInfo,
		"GetTensorElementType":                     idxGetTensorElementType,
		"GetDimensionsCount":                       idxGetDimensionsCount,
		"GetDimensions":                            idxGetDimensions,
		"GetTensorTypeAndShape":                    idxGetTensorTypeAndShape,
		"CreateCpuMemoryInfo":                      idxCreateCpuMemoryInfo,
		"GetAllocatorWithDefaultOptions":           idxGetAllocatorWithDefault,
		"ReleaseEnv":                               idxReleaseEnv,
		"ReleaseStatus":                            idxReleaseStatus,
		"ReleaseMemoryInfo":                        idxReleaseMemoryInfo,
		"ReleaseSession":                           idxReleaseSession,
		"ReleaseValue":                             idxReleaseValue,
		"ReleaseTypeInfo":                          idxReleaseTypeInfo,
		"ReleaseTensorTypeAndShapeInfo":            idxReleaseTensorShapeInfo,
		"ReleaseSessionOptions":                    idxReleaseSessionOptions,
		"SessionGetModelMetadata":                  idxSessionGetModelMetadata,
		"ModelMetadataLookupCustomMetadataMap":     idxMetadataLookupCustomMap,
		"ReleaseModelMetadata":                     idxReleaseModelMetadata,
		"AddSessionConfigEntry":                    idxAddSessionConfigEntry,
		"RegisterExecutionProviderLibrary":         idxRegisterExecutionProviderLibrary,
		"GetEpDevices":                             idxGetEpDevices,
		"SessionOptionsAppendExecutionProvider_V2": idxSessionOptionsAppendExecutionProviderV2,
		"EpDevice_EpName":                          idxEpDeviceEpName,
	}
	if len(members) < ortRequiredFunctionN {
		t.Fatalf("parsed only %d OrtApi members, need %d", len(members), ortRequiredFunctionN)
	}
	for name, idx := range indices {
		got := "<out of range>"
		if idx < len(members) {
			got = members[idx]
		}
		if got != name {
			t.Errorf("index %d for %s: header has %s", idx, name, got)
		}
	}
}
