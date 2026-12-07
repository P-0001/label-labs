//go:build !windows

package gpu

// DXGI is Windows-only; other platforms never ship (the app is Windows x64)
// but the package must still compile for tooling.
func enumerateDXGI() ([]Adapter, bool) { return nil, false }
