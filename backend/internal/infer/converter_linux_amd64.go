package infer

const (
	converterAsset     = "pt-converter-linux-x64"
	converterAvailable = true
	// converterSHA256 pins the v1.0.4 download. v1.0.4 is the first Linux
	// build made on glibc 2.28; v1.0.3 needed glibc 2.43.
	converterSHA256 = "51d10991421c0a308d30ec703726229148ee17dfdcd5b1dfd4b5e017a600bb7a"
)

// prepareConverterExecutable has nothing to do on Linux: the download is
// created with the exec bit set.
func prepareConverterExecutable(string) error { return nil }
