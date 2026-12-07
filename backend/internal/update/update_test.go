package update

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const releaseJSON = `{"tag_name":"v1.3.0","name":"Label Labs 1.3.0","body":"- faster\n- fixes","html_url":"https://github.com/o/r/releases/tag/v1.3.0","published_at":"2026-01-02T03:04:05Z","assets":[
{"name":"Label-Labs-Setup-1.3.0-offline.exe","browser_download_url":"https://x/offline.exe"},
{"name":"Label-Labs-Setup-1.3.0.exe","browser_download_url":"https://x/setup.exe"},
{"name":"Label-Labs-1.3.0-linux-x64.tar.gz","browser_download_url":"https://x/lx64.tgz"},
{"name":"Label-Labs-1.3.0-linux-arm64.tar.gz","browser_download_url":"https://x/larm.tgz"},
{"name":"Label-Labs-1.3.0-macos-arm64.zip","browser_download_url":"https://x/mac.zip"}]}`

func serve(t *testing.T, status int, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/o/r/releases/latest" {
			t.Errorf("path = %s", r.URL.Path)
		}
		if r.Header.Get("Accept") != "application/vnd.github+json" {
			t.Errorf("accept = %q", r.Header.Get("Accept"))
		}
		if !strings.HasPrefix(r.Header.Get("User-Agent"), "LabelLabs/") {
			t.Errorf("user agent = %q", r.Header.Get("User-Agent"))
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestCheck(t *testing.T) {
	tests := []struct {
		name      string
		status    int
		body      string
		current   string
		goos      string
		goarch    string
		wantErr   string
		available bool
		asset     string
		download  string
	}{
		{"newer windows", 200, releaseJSON, "1.1.0", "windows", "amd64", "", true, "Label-Labs-Setup-1.3.0.exe", "https://x/setup.exe"},
		{"newer linux x64", 200, releaseJSON, "1.1.0", "linux", "amd64", "", true, "Label-Labs-1.3.0-linux-x64.tar.gz", "https://x/lx64.tgz"},
		{"newer linux arm64", 200, releaseJSON, "v1.1.0", "linux", "arm64", "", true, "Label-Labs-1.3.0-linux-arm64.tar.gz", "https://x/larm.tgz"},
		{"newer mac", 200, releaseJSON, "1.1.0", "darwin", "arm64", "", true, "Label-Labs-1.3.0-macos-arm64.zip", "https://x/mac.zip"},
		{"unknown platform falls back", 200, releaseJSON, "1.1.0", "plan9", "mips", "", true, "", "https://github.com/o/r/releases/tag/v1.3.0"},
		{"up to date", 200, releaseJSON, "1.3.0", "linux", "amd64", "", false, "", "https://github.com/o/r/releases/tag/v1.3.0"},
		{"current ahead", 200, releaseJSON, "1.4.0", "linux", "amd64", "", false, "", "https://github.com/o/r/releases/tag/v1.3.0"},
		{"not found", 404, `{}`, "1.1.0", "linux", "amd64", "HTTP 404", false, "", ""},
		{"server error", 500, `{}`, "1.1.0", "linux", "amd64", "HTTP 500", false, "", ""},
		{"malformed json", 200, `{nope`, "1.1.0", "linux", "amd64", "parse release", false, "", ""},
		{"bad tag", 200, `{"tag_name":"nightly"}`, "1.1.0", "linux", "amd64", "release tag", false, "", ""},
		{"bad current", 200, releaseJSON, "dev", "linux", "amd64", "current version", false, "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := serve(t, tt.status, tt.body)
			res, err := Check(context.Background(), Options{Repo: "o/r", CurrentVersion: tt.current, GOOS: tt.goos, GOARCH: tt.goarch, APIBaseURL: srv.URL})
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if res.UpdateAvailable != tt.available || res.AssetName != tt.asset || res.DownloadURL != tt.download {
				t.Fatalf("got %+v", res)
			}
			if res.LatestVersion != "1.3.0" || res.Notes != "- faster\n- fixes" || res.ReleaseName != "Label Labs 1.3.0" || res.PublishedAt == "" {
				t.Fatalf("metadata %+v", res)
			}
		})
	}
}

func TestCheckNetworkError(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	if _, err := Check(context.Background(), Options{Repo: "o/r", CurrentVersion: "1.0.0", APIBaseURL: url}); err == nil {
		t.Fatal("want error")
	}
}

func TestCheckCanceled(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := Check(ctx, Options{Repo: "o/r", CurrentVersion: "1.0.0", APIBaseURL: srv.URL}); err == nil {
		t.Fatal("want timeout error")
	}
}

func TestCheckRejectsBadRepo(t *testing.T) {
	for _, repo := range []string{"", "owner", "a/b/c", "a b/c", "../x/y", "a/b?x=1", "./x", "x/.", "../r", "o/..", "./.."} {
		if _, err := Check(context.Background(), Options{Repo: repo, CurrentVersion: "1.0.0"}); err == nil {
			t.Errorf("repo %q accepted", repo)
		}
	}
}

func TestCheckBodyCap(t *testing.T) {
	srv := serve(t, 200, `{"tag_name":"v2.0.0","body":"`+strings.Repeat("a", maxBodyBytes)+`"}`)
	if _, err := Check(context.Background(), Options{Repo: "o/r", CurrentVersion: "1.0.0", APIBaseURL: srv.URL}); err == nil {
		t.Fatal("want size error")
	}
}

func TestVersionCompare(t *testing.T) {
	tests := []struct {
		a, b string
		want int
	}{
		{"1.2.3", "1.2.3", 0},
		{"v1.2.4", "1.2.3", 1},
		{"1.10.0", "1.9.9", 1},
		{"1.2.3-rc.1", "1.2.3", 0},
		{"2.0", "1.9.9", 1},
		{"1.0.0+build5", "1.0.1", -1},
	}
	for _, tt := range tests {
		a, err := ParseVersion(tt.a)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := ParseVersion(tt.b)
		if got := a.Compare(b); got != tt.want {
			t.Errorf("%s vs %s = %d, want %d", tt.a, tt.b, got, tt.want)
		}
	}
	for _, bad := range []string{"", "v", "abc", "1.x.3", "1.2.3.4", "-1.0.0"} {
		if _, err := ParseVersion(bad); err == nil {
			t.Errorf("%q parsed", bad)
		}
	}
}

func TestIsNewer(t *testing.T) {
	tests := []struct {
		latest, current string
		want            bool
	}{
		{"v1.2.0", "1.2.0-rc.1", true},
		{"v1.2.0", "1.2.0", false},
		{"v1.2.0-rc.2", "1.2.0-rc.1", false},
		{"v1.2.0-rc.1", "1.2.0", false},
		{"v1.2.0", "1.2.0-rc.1+build5", true},
		{"v1.2.1", "1.2.0", true},
		{"v1.2.0", "1.3.0-rc.1", false},
	}
	for _, tt := range tests {
		l, _ := ParseVersion(tt.latest)
		c, _ := ParseVersion(tt.current)
		if got := isNewer(tt.latest, tt.current, l, c); got != tt.want {
			t.Errorf("latest %s current %s = %v, want %v", tt.latest, tt.current, got, tt.want)
		}
	}
}

func TestMatchesPlatform(t *testing.T) {
	tests := []struct {
		name, goos, goarch string
		want               bool
	}{
		{"Any-Setup-1.0.0.exe", "windows", "amd64", true},
		{"Any-Setup-1.0.0-offline.exe", "windows", "amd64", false},
		{"Any-1.0.0.exe", "windows", "amd64", false},
		{"Any-1.0.0-linux-x64.tar.gz", "linux", "amd64", true},
		{"Any-1.0.0-linux-x64.tar.gz", "linux", "arm64", false},
		{"Any-1.0.0-linux-arm64.tar.gz", "linux", "arm64", true},
		{"Any-1.0.0-macos-arm64.zip", "darwin", "arm64", true},
		{"Any-1.0.0-macos-arm64.zip", "darwin", "amd64", false},
	}
	for _, tt := range tests {
		if got := MatchesPlatform(tt.name, tt.goos, tt.goarch); got != tt.want {
			t.Errorf("%s %s/%s = %v", tt.name, tt.goos, tt.goarch, got)
		}
	}
}
