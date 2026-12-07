//go:build !windows && !linux

package main

// No process-memory reader on this platform; the Go runtime figures in the
// report still apply.
func currentRSS() uint64 { return 0 }

func peakRSS() uint64 { return 0 }

func rssLabel() string { return "unavailable on this platform" }
