package label

import "testing"

func boolPtr(b bool) *bool        { return &b }
func floatPtr(f float64) *float64 { return &f }

func TestBuildAndApplyMetaRoundTrip(t *testing.T) {
	labels := []*Label{
		{Type: "bbox", ClassID: 0, X1: 10, Y1: 10, X2: 50, Y2: 50, AIGenerated: boolPtr(true), Confidence: floatPtr(0.87)},
		{Type: "bbox", ClassID: 1, X1: 5, Y1: 5, X2: 15, Y2: 15}, // hand-drawn: no AI flag, no confidence
	}
	entries := BuildLabelMetaEntries(labels, 100, 100)
	if len(entries) != 1 {
		t.Fatalf("expected 1 meta entry (hand-drawn box excluded), got %d", len(entries))
	}
	if entries[0].I != 0 || !entries[0].AI || entries[0].Conf == nil || *entries[0].Conf != 0.87 {
		t.Fatalf("unexpected entry: %+v", entries[0])
	}

	// Fresh labels (as if freshly parsed from .txt, no AI flags yet) + the meta
	// we just built should reattach the badge to the same box by fingerprint/index.
	fresh := []*Label{
		{Type: "bbox", ClassID: 0, X1: 10, Y1: 10, X2: 50, Y2: 50},
		{Type: "bbox", ClassID: 1, X1: 5, Y1: 5, X2: 15, Y2: 15},
	}
	ApplyLabelMeta(fresh, entries, 100, 100)
	if fresh[0].AIGenerated == nil || !*fresh[0].AIGenerated {
		t.Fatal("expected AI flag restored on box 0")
	}
	if fresh[0].Confidence == nil || *fresh[0].Confidence != 0.87 {
		t.Fatal("expected confidence restored on box 0")
	}
	if fresh[1].AIGenerated != nil {
		t.Fatal("hand-drawn box should not have gained an AI flag")
	}
}

func TestApplyLabelMetaEditedBoxDropsConfidence(t *testing.T) {
	entries := []MetaEntry{{I: 0, AI: true, Conf: floatPtr(0.9), K: "0 0.300 0.300 0.400 0.400"}}
	// Box at index 0 has moved — its fingerprint no longer matches the stored one.
	edited := []*Label{{Type: "bbox", ClassID: 0, X1: 40, Y1: 40, X2: 90, Y2: 90}}
	ApplyLabelMeta(edited, entries, 100, 100)
	if edited[0].AIGenerated == nil || !*edited[0].AIGenerated {
		t.Fatal("AI flag should survive a geometry edit")
	}
	if edited[0].Confidence != nil {
		t.Fatal("confidence should be dropped when geometry changed")
	}
}

func TestReindexMetaEntries(t *testing.T) {
	// class 1 deleted: entry at old index 2 (class 2 -> shifts to class 1)
	// survives at new index 1; entry for the deleted class's box is gone.
	entries := []MetaEntry{
		{I: 0, AI: true, K: "0 0.100 0.100 0.100 0.100"},
		{I: 2, AI: true, K: "2 0.500 0.500 0.200 0.200"},
	}
	idxMap := map[int]int{0: 0, 2: 1} // matches ReindexTxtContent's map shape
	out := ReindexMetaEntries(entries, 1, idxMap)
	if len(out) != 2 {
		t.Fatalf("expected 2 entries, got %d", len(out))
	}
	if out[1].I != 1 || out[1].K != "1 0.500 0.500 0.200 0.200" {
		t.Fatalf("class id in fingerprint not shifted: %+v", out[1])
	}
}
