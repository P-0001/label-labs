package infer

import "testing"

func TestTrustedConverterHashesIncludeBundledAndDownloadedVersions(t *testing.T) {
	if converterSHA256 == bundledConverterSHA256 || converterSHA256 == previousConverterSHA256 {
		t.Fatal("bundled, previous and downloaded converter pins must remain distinct")
	}
	if len(trustedConverterSHA256) != 3 {
		t.Fatalf("trusted pins = %d, want downloaded, previous and bundled", len(trustedConverterSHA256))
	}
}
