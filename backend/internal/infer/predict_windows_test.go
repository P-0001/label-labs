package infer

import (
	"testing"
)

func TestRunPreparedRejectsForeignSession(t *testing.T) {
	a := &Session{}
	b := &Session{}
	p := Prepared{Input: []float32{1}, session: a}
	if _, err := b.RunPrepared(p, 0.25); err == nil {
		t.Fatal("RunPrepared accepted a foreign-session Prepared")
	}
	if _, _, err := b.RunPreparedMeasured(p, 0.25); err == nil {
		t.Fatal("RunPreparedMeasured accepted a foreign-session Prepared")
	}
}

func TestRunPreparedRejectsZeroPrepared(t *testing.T) {
	s := &Session{}
	if _, err := s.RunPrepared(Prepared{}, 0.25); err == nil {
		t.Fatal("RunPrepared accepted a zero Prepared")
	}
	if _, _, err := s.RunPreparedMeasured(Prepared{}, 0.25); err == nil {
		t.Fatal("RunPreparedMeasured accepted a zero Prepared")
	}
}

func TestRunPreparedAcceptsSameSession(t *testing.T) {
	s := &Session{}
	p := Prepared{Input: []float32{}, session: s}
	_, err := s.RunPrepared(p, 0.25)
	if err == nil {
		t.Fatal("expected Run to fail on uninitialized session")
	}
	if err.Error() == "prepared input does not belong to this session" {
		t.Fatalf("same-session Prepared was rejected by identity guard: %v", err)
	}
}
