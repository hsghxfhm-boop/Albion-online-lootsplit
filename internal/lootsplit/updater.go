package lootsplit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultGitHubLatestReleaseAPI is the public GitHub Releases API endpoint for AEGIS Lootsplit.
	DefaultGitHubLatestReleaseAPI = "https://api.github.com/repos/hsghxfhm-boop/Albion-online-lootsplit/releases/latest"
	// DefaultGitHubReleasesPage is the human-readable releases page fallback.
	DefaultGitHubReleasesPage = "https://github.com/hsghxfhm-boop/Albion-online-lootsplit/releases/latest"
	defaultSiteDownloadPage   = "https://albion-online-bot.com.tr/lootsplit"
	updateCheckTimeout        = 3500 * time.Millisecond
)

var (
	githubLatestAPIURL = DefaultGitHubLatestReleaseAPI
	updateHTTPClient   = &http.Client{Timeout: updateCheckTimeout}
)

// UpdateInfo describes whether a newer client version is available and where to download it.
type UpdateInfo struct {
	CurrentVersion  string
	LatestVersion   string
	UpdateAvailable bool
	DownloadPageURL string
	ReleaseURL      string
}

type semverTuple [3]int

func parseSemverTuple(raw string) (semverTuple, bool) {
	s := strings.TrimSpace(raw)
	if len(s) > 0 && (s[0] == 'v' || s[0] == 'V') {
		s = s[1:]
	}
	if idx := strings.IndexAny(s, "-+"); idx >= 0 {
		s = s[:idx]
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return semverTuple{}, false
	}
	parts := strings.Split(s, ".")
	if len(parts) > 3 {
		return semverTuple{}, false
	}
	var out semverTuple
	for i, part := range parts {
		if part == "" {
			return semverTuple{}, false
		}
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			return semverTuple{}, false
		}
		out[i] = n
	}
	if out == (semverTuple{}) {
		return semverTuple{}, false
	}
	return out, true
}

// CompareSemver compares two semantic version strings (e.g., "v2.5.1" vs "2.5.2").
// It returns -1 if current < latest, 1 if current > latest, and 0 if equal or unparseable.
func CompareSemver(current, latest string) int {
	a, okA := parseSemverTuple(current)
	b, okB := parseSemverTuple(latest)
	if !okA || !okB {
		return 0
	}
	for i := 0; i < 3; i++ {
		if a[i] < b[i] {
			return -1
		}
		if a[i] > b[i] {
			return 1
		}
	}
	return 0
}

type siteReleaseResp struct {
	Version         string `json:"version"`
	ReleaseURL      string `json:"release_url"`
	DownloadPageURL string `json:"download_page_url"`
}

type githubReleaseResp struct {
	TagName string `json:"tag_name"`
	HTMLURL string `json:"html_url"`
}

// CheckForUpdate checks the AEGIS website API first and falls back to GitHub Releases.
// It only performs a read-only HTTPS JSON check and never downloads or writes binaries.
func CheckForUpdate(ctx context.Context, siteURL, currentVersion string) (UpdateInfo, error) {
	base := strings.TrimRight(strings.TrimSpace(siteURL), "/")
	defaultPage := defaultSiteDownloadPage
	if base != "" {
		defaultPage = base + "/lootsplit"
	}

	info := UpdateInfo{
		CurrentVersion:  strings.TrimSpace(currentVersion),
		DownloadPageURL: defaultPage,
		ReleaseURL:      DefaultGitHubReleasesPage,
	}

	reqCtx, cancel := context.WithTimeout(ctx, updateCheckTimeout)
	defer cancel()

	if base != "" {
		endpoint := base + "/api/lootsplit/releases/latest"
		if info.CurrentVersion != "" {
			endpoint += "?current=" + url.QueryEscape(info.CurrentVersion)
		}
		var sitePayload siteReleaseResp
		if err := getJSON(reqCtx, endpoint, &sitePayload); err == nil && strings.TrimSpace(sitePayload.Version) != "" {
			info.LatestVersion = strings.TrimSpace(sitePayload.Version)
			if strings.TrimSpace(sitePayload.DownloadPageURL) != "" {
				info.DownloadPageURL = strings.TrimSpace(sitePayload.DownloadPageURL)
			}
			if strings.TrimSpace(sitePayload.ReleaseURL) != "" {
				info.ReleaseURL = strings.TrimSpace(sitePayload.ReleaseURL)
			}
			info.UpdateAvailable = CompareSemver(info.CurrentVersion, info.LatestVersion) < 0
			return info, nil
		}
	}

	var ghPayload githubReleaseResp
	if err := getJSON(reqCtx, githubLatestAPIURL, &ghPayload); err != nil {
		return info, err
	}
	if strings.TrimSpace(ghPayload.TagName) == "" {
		return info, errors.New("empty release version")
	}

	info.LatestVersion = strings.TrimSpace(ghPayload.TagName)
	if strings.TrimSpace(ghPayload.HTMLURL) != "" {
		info.ReleaseURL = strings.TrimSpace(ghPayload.HTMLURL)
	}
	info.UpdateAvailable = CompareSemver(info.CurrentVersion, info.LatestVersion) < 0
	return info, nil
}

func getJSON(ctx context.Context, targetURL string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "AEGIS-Lootsplit-Client")

	resp, err := updateHTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}
