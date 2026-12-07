package main

import "github.com/wailsapp/wails/v3/pkg/w32"

// The UI is always dark navy, but native menus follow the OS colour policy, so
// light-mode Windows showed light context menus on a dark window.
func init() {
	if w32.SetPreferredAppMode == nil {
		return
	}
	w32.SetPreferredAppMode(w32.PreferredAppModeForceDark)
	if w32.RefreshImmersiveColorPolicyState != nil {
		w32.RefreshImmersiveColorPolicyState()
	}
	if w32.FlushMenuThemes != nil {
		w32.FlushMenuThemes()
	}
}
