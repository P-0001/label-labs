//go:build !windows

package gpu

// windowsBuild is 0 off Windows: the winml tier is never available there.
func windowsBuild() int { return 0 }
