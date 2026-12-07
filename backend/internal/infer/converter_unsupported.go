//go:build (linux || darwin) && !(linux && amd64) && !(darwin && arm64)

package infer

import "errors"

// pt-converter publishes only Windows x64, Linux x64 and macOS arm64
// builds, so a .pt cannot be converted on this platform.
const (
	converterAsset     = ""
	converterAvailable = false
	converterSHA256    = ""
)

func prepareConverterExecutable(string) error {
	return errors.New("pt_unsupported_platform")
}
