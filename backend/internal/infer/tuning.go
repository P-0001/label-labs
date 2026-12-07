package infer

import "sync/atomic"

var (
	intraOpThreads atomic.Int64
	gpuDevice      atomic.Int64
)

// SetIntraOpThreads sets the intra-op thread count for sessions opened from
// now on. 0 keeps the ONNX Runtime default.
func SetIntraOpThreads(n int) { intraOpThreads.Store(int64(max(n, 0))) }

// SetGPUDevice sets the DirectML adapter index for sessions opened from
// now on. It has no effect on platforms without non-CPU tiers.
func SetGPUDevice(n int) { gpuDevice.Store(int64(max(n, 0))) }
