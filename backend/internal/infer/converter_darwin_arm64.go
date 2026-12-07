package infer

import (
	"errors"

	"golang.org/x/sys/unix"
)

const (
	converterAsset     = "pt-converter-macos-arm64"
	converterAvailable = true
	// converterSHA256 pins the v1.0.4 download. The binary needs macOS 14+.
	converterSHA256 = "210a9822dd369ee162914e9b53607fd7185e2a85cff8c418e7990e29a0695d4d"
)

// prepareConverterExecutable clears com.apple.quarantine from the download.
// The release binary is unsigned and not notarized, so Gatekeeper blocks it
// while the attribute is set. It is only called after the SHA-256 pin
// matched, so the file is the verified release asset.
func prepareConverterExecutable(path string) error {
	err := unix.Removexattr(path, "com.apple.quarantine")
	if err == nil || errors.Is(err, unix.ENOATTR) {
		return nil
	}
	return err
}
