package folder

import (
	"os"
	"testing"
)

func BenchmarkListImages(b *testing.B) {
	path := os.Getenv("LL_BENCH_DATASET")
	if path == "" {
		b.Skip("LL_BENCH_DATASET is not set")
	}
	if _, err := os.Stat(path); err != nil {
		b.Fatalf("LL_BENCH_DATASET unavailable: %v", err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := ListImages(path); err != nil {
			b.Fatal(err)
		}
	}
}
