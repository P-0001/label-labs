package main

import "testing"

func TestValidateReleaseURL(t *testing.T) {
	const repo = "P-0001/label-labs"
	tests := []struct {
		url string
		ok  bool
	}{
		{"https://github.com/P-0001/label-labs/releases/tag/v1.2.0", true},
		{"https://github.com/P-0001/label-labs/releases/download/v1.2.0/a.exe", true},
		{"http://github.com/P-0001/label-labs/releases", false},
		{"https://github.com/other/repo/releases", false},
		{"https://github.com/P-0001/label-labs-evil/releases", false},
		{"https://github.com/P-0001/label-labs", false},
		{"https://github.com/P-0001/label-labs/../x/y/", false},
		{"https://evil.com/P-0001/label-labs/releases", false},
		{"https://github.com.evil.com/P-0001/label-labs/releases", false},
		{"https://user@github.com/P-0001/label-labs/releases", false},
		{"https://github.com:8443/P-0001/label-labs/releases", false},
		{"https://github.com/P-0001%2Flabel-labs/releases", false},
		{"https://github.com/P-0001/label-labs/releases%2Ftag", false},
		{"file:///etc/passwd", false},
		{"javascript:alert(1)", false},
		{"", false},
	}
	for _, tt := range tests {
		if err := validateReleaseURL(repo, tt.url); (err == nil) != tt.ok {
			t.Errorf("%q: err = %v, want ok=%v", tt.url, err, tt.ok)
		}
	}
}
