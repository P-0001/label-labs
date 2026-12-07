//go:build windows

package gpu

import "golang.org/x/sys/windows"

// windowsBuild reads the true OS build via RtlGetVersion, which unlike
// GetVersionEx is not subject to manifest-based version lying.
func windowsBuild() int {
	return int(windows.RtlGetVersion().BuildNumber)
}
