// Package update checks GitHub Releases for a newer Label Labs build. It is
// notify-only: it never downloads or applies anything.
package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultAPIBaseURL is the GitHub REST API root.
	DefaultAPIBaseURL = "https://api.github.com"
	checkTimeout      = 10 * time.Second
	maxBodyBytes      = 1 << 20
)

var repoPattern = regexp.MustCompile(`^[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$`)

// Options configures one update check.
type Options struct {
	Repo           string // "owner/repo"
	CurrentVersion string
	GOOS           string
	GOARCH         string
	APIBaseURL     string       // defaults to DefaultAPIBaseURL
	HTTPClient     *http.Client // defaults to a plain client
}

// Result is what the renderer shows after a check.
type Result struct {
	CurrentVersion  string `json:"currentVersion"`
	LatestVersion   string `json:"latestVersion"`
	UpdateAvailable bool   `json:"updateAvailable"`
	ReleaseName     string `json:"releaseName"`
	Notes           string `json:"notes"`
	ReleaseURL      string `json:"releaseUrl"`
	AssetName       string `json:"assetName"`
	DownloadURL     string `json:"downloadUrl"` // asset URL, or the release page when no asset matches
	PublishedAt     string `json:"publishedAt"`
}

type release struct {
	TagName     string `json:"tag_name"`
	Name        string `json:"name"`
	Body        string `json:"body"`
	HTMLURL     string `json:"html_url"`
	PublishedAt string `json:"published_at"`
	Assets      []struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
	} `json:"assets"`
}

// ValidRepo reports whether repo looks like "owner/repo".
func ValidRepo(repo string) bool {
	if !repoPattern.MatchString(repo) {
		return false
	}
	for _, seg := range strings.Split(repo, "/") {
		if seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

// Check fetches the latest release and compares it with the running version.
func Check(ctx context.Context, opts Options) (Result, error) {
	if !ValidRepo(opts.Repo) {
		return Result{}, fmt.Errorf("invalid release repository %q", opts.Repo)
	}
	current, err := ParseVersion(opts.CurrentVersion)
	if err != nil {
		return Result{}, fmt.Errorf("current version: %w", err)
	}
	base := strings.TrimRight(opts.APIBaseURL, "/")
	if base == "" {
		base = DefaultAPIBaseURL
	}
	client := opts.HTTPClient
	if client == nil {
		client = &http.Client{}
	}
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/repos/"+opts.Repo+"/releases/latest", nil)
	if err != nil {
		return Result{}, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "LabelLabs/"+strings.TrimPrefix(opts.CurrentVersion, "v"))
	resp, err := client.Do(req)
	if err != nil {
		return Result{}, fmt.Errorf("could not reach the release server: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Result{}, fmt.Errorf("release server returned HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes+1))
	if err != nil {
		return Result{}, fmt.Errorf("read release response: %w", err)
	}
	if len(raw) > maxBodyBytes {
		return Result{}, errors.New("release response too large")
	}
	var rel release
	if err := json.Unmarshal(raw, &rel); err != nil {
		return Result{}, fmt.Errorf("parse release response: %w", err)
	}
	latest, err := ParseVersion(rel.TagName)
	if err != nil {
		return Result{}, fmt.Errorf("release tag: %w", err)
	}
	res := Result{
		CurrentVersion:  strings.TrimPrefix(opts.CurrentVersion, "v"),
		LatestVersion:   strings.TrimPrefix(rel.TagName, "v"),
		UpdateAvailable: isNewer(rel.TagName, opts.CurrentVersion, latest, current),
		ReleaseName:     rel.Name,
		Notes:           rel.Body,
		ReleaseURL:      rel.HTMLURL,
		PublishedAt:     rel.PublishedAt,
	}
	if res.UpdateAvailable {
		for _, a := range rel.Assets {
			if MatchesPlatform(a.Name, opts.GOOS, opts.GOARCH) {
				res.AssetName, res.DownloadURL = a.Name, a.URL
				break
			}
		}
	}
	if res.DownloadURL == "" {
		res.DownloadURL = res.ReleaseURL
	}
	return res, nil
}

// MatchesPlatform reports whether a release asset is the official download for
// the platform. Matching is by suffix, never by product name.
func MatchesPlatform(name, goos, goarch string) bool {
	switch goos + "/" + goarch {
	case "windows/amd64":
		return strings.HasSuffix(name, ".exe") && strings.Contains(name, "-Setup-") && !strings.Contains(name, "-offline")
	case "linux/amd64":
		return strings.HasSuffix(name, "-linux-x64.tar.gz")
	case "linux/arm64":
		return strings.HasSuffix(name, "-linux-arm64.tar.gz")
	case "darwin/arm64":
		return strings.HasSuffix(name, "-macos-arm64.zip")
	}
	return false
}

// Version is a numeric major.minor.patch triple.
type Version [3]int

// ParseVersion reads "v1.2.3", "1.2" or "1.2.3-rc.1+build". Prerelease and
// build suffixes are ignored; missing minor or patch parts count as zero.
func ParseVersion(s string) (Version, error) {
	var v Version
	core := strings.TrimPrefix(strings.TrimSpace(s), "v")
	if i := strings.IndexAny(core, "-+"); i >= 0 {
		core = core[:i]
	}
	parts := strings.Split(core, ".")
	if core == "" || len(parts) > 3 {
		return v, fmt.Errorf("unparsable version %q", s)
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return v, fmt.Errorf("unparsable version %q", s)
		}
		v[i] = n
	}
	return v, nil
}

// isPrerelease reports whether s carries a "-suffix" before any build metadata.
func isPrerelease(s string) bool {
	core, _, _ := strings.Cut(strings.TrimSpace(s), "+")
	return strings.Contains(core, "-")
}

// isNewer reports whether the latest release supersedes the running build.
// Equal numbers still count when running a prerelease and latest is final.
func isNewer(latestRaw, currentRaw string, latest, current Version) bool {
	if c := latest.Compare(current); c != 0 {
		return c > 0
	}
	return isPrerelease(currentRaw) && !isPrerelease(latestRaw)
}

// Compare returns 1, 0 or -1 as v is newer than, equal to or older than o.
func (v Version) Compare(o Version) int {
	for i := range v {
		if v[i] != o[i] {
			if v[i] > o[i] {
				return 1
			}
			return -1
		}
	}
	return 0
}
