package infer

import "golang.org/x/sys/windows"

const (
	converterName      = "pt-converter.exe"
	converterAsset     = "pt-converter.exe"
	converterAvailable = true
	// converterSHA256 pins the v1.0.4 download.
	converterSHA256 = "8547e02b14e8c8a1c2aaa4fe38798605918c86e66325655acf98b363de8958dc"
	// previousConverterSHA256 (v1.0.2) stays trusted so a copy already
	// downloaded to runtime/ keeps working.
	previousConverterSHA256 = "1de2cec2ad22e4dd6febbc3e012f5bf950f9c6861efc24279a83bbc79d059501"
	bundledConverterSHA256  = "97bc9d423f3f1c12bfbcf03cbe87a9704f62be3de41347392f68a657a132ee8b"
)

var trustedConverterSHA256 = []string{converterSHA256, previousConverterSHA256, bundledConverterSHA256}

// prepareConverterExecutable has nothing to do on Windows: an .exe runs
// without an exec bit or quarantine handling.
func prepareConverterExecutable(string) error { return nil }

func replaceConvertedModel(src, dst string) error {
	srcPtr, err := windows.UTF16PtrFromString(src)
	if err != nil {
		return err
	}
	dstPtr, err := windows.UTF16PtrFromString(dst)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(srcPtr, dstPtr, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
}
