package export

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestGoldenMulberry32(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "mulberry32.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Seed    uint32    `json:"seed"`
		Outputs []float64 `json:"outputs"`
	}
	if err := json.Unmarshal(b, &fixture); err != nil {
		t.Fatal(err)
	}
	if len(fixture.Outputs) != 1000 {
		t.Fatalf("expected 1000 outputs, got %d", len(fixture.Outputs))
	}
	rng := NewRNG(fixture.Seed)
	for i, want := range fixture.Outputs {
		got := rng.Next()
		if got != want {
			t.Fatalf("output %d: got %v want %v", i, got, want)
		}
	}
}

func TestValCountFor(t *testing.T) {
	cases := []struct {
		total int
		ratio float64
		want  int
	}{
		{0, 0.1, 0},
		{100, 0, 0},
		{100, -0.1, 0},
		{100, 0.1, 10},
		{5, 0.1, 1}, // non-zero ratio always yields >=1
		{1, 0.5, 1},
	}
	for _, c := range cases {
		if got := ValCountFor(c.total, c.ratio); got != c.want {
			t.Errorf("ValCountFor(%d, %v) = %d, want %d", c.total, c.ratio, got, c.want)
		}
	}
}
