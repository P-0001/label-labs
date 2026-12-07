package main

import (
	"errors"
	"testing"
)

func TestAllowClose(t *testing.T) {
	tests := []struct {
		busy  int32
		force bool
		want  bool
	}{
		{0, false, true},
		{1, false, false},
		{2, true, true},
	}
	for _, tt := range tests {
		if got := allowClose(tt.busy, tt.force); got != tt.want {
			t.Fatalf("allowClose(%d, %v) = %v, want %v", tt.busy, tt.force, got, tt.want)
		}
	}
}

func TestBeginWorkBalancesBusy(t *testing.T) {
	s := &Service{}
	end1, end2 := s.beginWork(), s.beginWork()
	if s.closingAllowed() {
		t.Fatal("close must be vetoed while work is running")
	}
	end1()
	end2()
	if !s.closingAllowed() {
		t.Fatal("close must be allowed once work ends")
	}
	s.beginWork()
	s.forceClose.Store(true)
	if !s.closingAllowed() {
		t.Fatal("confirmed quit must override running work")
	}
}

func TestNotifyBackgroundSkipsFocusedWindow(t *testing.T) {
	var sent []string
	s := &Service{notify: func(title, _ string) { sent = append(sent, title) }}
	s.notifyBackground("no focus probe", "")
	focused := true
	s.focused = func() bool { return focused }
	s.notifyBackground("focused", "")
	focused = false
	s.notifyBackground("background", "")
	s.notifyOutcome("ok", "bad", "", errors.New("boom"))
	if len(sent) != 3 || sent[1] != "background" || sent[2] != "bad" {
		t.Fatalf("sent = %v", sent)
	}
}

func TestMenuContract(t *testing.T) {
	want := map[string]bool{"open-folder": true, "refresh-folder": true, "export": true, "auto-label": true, "clear-labels": true,
		"settings": true, "shortcuts": true, "tutorial": true, "open-data-folder": true, "about": true}
	if len(menuActions) != len(want) {
		t.Fatalf("menuActions = %v", menuActions)
	}
	for _, id := range menuActions {
		if !want[id] {
			t.Fatalf("unexpected menu action %q", id)
		}
	}
	names := map[string]string{}
	for _, spec := range contextMenus {
		names[spec.name] = spec.menu
	}
	if names["label-menu"] != "label" || names["image-menu"] != "image" || names["canvas-menu"] != "canvas" {
		t.Fatalf("context menus = %v", names)
	}
}
