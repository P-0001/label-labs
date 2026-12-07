//go:build linux || darwin

package infer

import "testing"

func TestOrtAPIIndicesMatchReferenceHeader(t *testing.T) {
	members := ortReferenceMembers(t, "32")
	if ortAPIVersion != 32 {
		t.Fatalf("ortAPIVersion=%d, want 32", ortAPIVersion)
	}
	if len(members) < ortApiTableMinFunction {
		t.Fatalf("parsed only %d OrtApi members", len(members))
	}
	for name, idx := range ortAPIIndices {
		if idx >= len(members) || members[idx] != name {
			got := "<out of range>"
			if idx < len(members) {
				got = members[idx]
			}
			t.Errorf("index %d for %s: header has %s", idx, name, got)
		}
	}
}
