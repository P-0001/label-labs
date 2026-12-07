//go:build linux || darwin

package infer

import "os"

const converterName = "pt-converter"

var trustedConverterSHA256 = []string{converterSHA256}

// replaceConvertedModel publishes the converted model. rename(2) replaces
// dst atomically on the same filesystem, and both live in models/.
func replaceConvertedModel(src, dst string) error {
	return os.Rename(src, dst)
}
