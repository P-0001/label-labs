//go:build !windows && !linux

package cache

// Platforms other than Windows and Linux have no background-priority
// mechanism wired up here; this keeps `go build ./...` honest elsewhere.
func runAsBackground(fn func()) { fn() }
