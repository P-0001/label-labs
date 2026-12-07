package label

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func testdata(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "testdata", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return b
}

type yoloLineCase struct {
	Label    Label   `json:"label"`
	ImgW     float64 `json:"imgW"`
	ImgH     float64 `json:"imgH"`
	Expected string  `json:"expected"`
}

func TestGoldenLabelToYoloLine(t *testing.T) {
	var cases []yoloLineCase
	if err := json.Unmarshal(testdata(t, "yolo_line.json"), &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) == 0 {
		t.Fatal("no fixture cases loaded")
	}
	mismatches := 0
	for i, c := range cases {
		got := LabelToYoloLine(&c.Label, c.ImgW, c.ImgH)
		if got != c.Expected {
			mismatches++
			if mismatches <= 10 {
				t.Errorf("case %d: got %q want %q (label=%+v imgW=%v imgH=%v)", i, got, c.Expected, c.Label, c.ImgW, c.ImgH)
			}
		}
	}
	if mismatches > 0 {
		t.Fatalf("%d/%d cases mismatched", mismatches, len(cases))
	}
}

type fingerprintCase struct {
	Label    Label   `json:"label"`
	ImgW     float64 `json:"imgW"`
	ImgH     float64 `json:"imgH"`
	Expected string  `json:"expected"`
}

func TestGoldenLabelFingerprint(t *testing.T) {
	var cases []fingerprintCase
	if err := json.Unmarshal(testdata(t, "fingerprint.json"), &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) == 0 {
		t.Fatal("no fixture cases loaded")
	}
	mismatches := 0
	for i, c := range cases {
		got := LabelFingerprint(&c.Label, c.ImgW, c.ImgH)
		if got != c.Expected {
			mismatches++
			if mismatches <= 10 {
				t.Errorf("case %d: got %q want %q", i, got, c.Expected)
			}
		}
	}
	if mismatches > 0 {
		t.Fatalf("%d/%d cases mismatched", mismatches, len(cases))
	}
}

type reindexCase struct {
	Content  string `json:"content"`
	ClassID  int    `json:"classId"`
	Expected struct {
		Content string   `json:"content"`
		Map     [][2]int `json:"map"`
		Dropped int      `json:"dropped"`
	} `json:"expected"`
}

func TestGoldenReindexTxtContent(t *testing.T) {
	var cases []reindexCase
	if err := json.Unmarshal(testdata(t, "reindex.json"), &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) == 0 {
		t.Fatal("no fixture cases loaded")
	}
	for i, c := range cases {
		got := ReindexTxtContent(c.Content, c.ClassID)
		if got.Content != c.Expected.Content {
			t.Errorf("case %d: content mismatch\n got: %q\nwant: %q", i, got.Content, c.Expected.Content)
		}
		if got.Dropped != c.Expected.Dropped {
			t.Errorf("case %d: dropped got %d want %d", i, got.Dropped, c.Expected.Dropped)
		}
		if len(got.Map) != len(c.Expected.Map) {
			t.Errorf("case %d: map length got %d want %d", i, len(got.Map), len(c.Expected.Map))
			continue
		}
		for j, pair := range got.Map {
			if pair != c.Expected.Map[j] {
				t.Errorf("case %d: map[%d] got %v want %v", i, j, pair, c.Expected.Map[j])
			}
		}
	}
}
