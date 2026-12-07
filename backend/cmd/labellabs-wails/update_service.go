package main

import (
	"fmt"
	"net/url"
	"runtime"
	"strings"

	"labellabs-backend/internal/logging"
	"labellabs-backend/internal/update"
)

// CheckForUpdate asks GitHub Releases for the latest version. It runs only when
// the user asks and never blocks other work; failures come back as an error.
func (s *Service) CheckForUpdate() (update.Result, error) {
	res, err := update.Check(s.requestContext(), update.Options{
		Repo:           releaseRepo,
		CurrentVersion: version,
		GOOS:           runtime.GOOS,
		GOARCH:         runtime.GOARCH,
	})
	if err != nil {
		logging.Warn("Update", "update check failed: "+err.Error())
	}
	return res, err
}

// OpenReleaseURL opens a release page or asset of the configured repository in
// the default browser. Any other URL is rejected.
func (s *Service) OpenReleaseURL(target string) (map[string]bool, error) {
	if err := validateReleaseURL(releaseRepo, target); err != nil {
		return map[string]bool{"ok": false}, err
	}
	if s.app == nil {
		return map[string]bool{"ok": false}, fmt.Errorf("application not ready")
	}
	err := s.app.Browser.OpenURL(target)
	return map[string]bool{"ok": err == nil}, err
}

// validateReleaseURL accepts only https://github.com/<repo>/... links.
func validateReleaseURL(repo, target string) error {
	u, err := url.Parse(target)
	if err != nil || u.Scheme != "https" || u.Host != "github.com" || u.User != nil || u.Port() != "" {
		return fmt.Errorf("not a GitHub release URL")
	}
	if !strings.HasPrefix(u.Path, "/"+repo+"/") {
		return fmt.Errorf("URL is outside the release repository")
	}
	if u.RawPath != "" {
		return fmt.Errorf("invalid URL path")
	}
	if strings.Contains(u.Path, "..") {
		return fmt.Errorf("invalid URL path")
	}
	return nil
}
