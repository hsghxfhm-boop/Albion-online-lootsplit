package lootsplit

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCompareSemver(t *testing.T) {
	cases := []struct {
		cur  string
		lat  string
		want int
	}{
		{"2.5.1", "v2.5.2", -1},
		{"v2.5.2", "v2.5.10", -1},
		{"v2.5.1", "2.5.1", 0},
		{"v2.5.2-rc1", "v2.5.2", 0},
		{"v2.6.0", "v2.5.9", 1},
		{"bad", "v2.5.2", 0},
		{"v2.5.1", "bad", 0},
	}
	for _, tc := range cases {
		if got := CompareSemver(tc.cur, tc.lat); got != tc.want {
			t.Fatalf("CompareSemver(%q, %q) = %d, want %d", tc.cur, tc.lat, got, tc.want)
		}
	}
}

func TestCheckForUpdateSiteAndFallback(t *testing.T) {
	// Case 1: Site returns newer version
	siteSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/lootsplit/releases/latest" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"version":           "v2.6.0",
			"release_url":       "https://github.com/hsghxfhm-boop/Albion-online-lootsplit/releases/tag/v2.6.0",
			"download_page_url": "https://albion-online-bot.com.tr/lootsplit",
		})
	}))
	defer siteSrv.Close()

	info, err := CheckForUpdate(context.Background(), siteSrv.URL, "2.5.2")
	if err != nil {
		t.Fatalf("CheckForUpdate site returned error: %v", err)
	}
	if !info.UpdateAvailable || info.LatestVersion != "v2.6.0" {
		t.Fatalf("expected UpdateAvailable=true for v2.6.0, got %+v", info)
	}

	// Case 2: Same version -> no update
	infoSame, err := CheckForUpdate(context.Background(), siteSrv.URL, "2.6.0")
	if err != nil {
		t.Fatalf("CheckForUpdate same version returned error: %v", err)
	}
	if infoSame.UpdateAvailable {
		t.Fatalf("expected UpdateAvailable=false when versions match, got %+v", infoSame)
	}

	// Case 3: Site fails -> falls back to GitHub API endpoint
	failingSite := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "down", http.StatusServiceUnavailable)
	}))
	defer failingSite.Close()

	ghSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"tag_name": "v2.7.0",
			"html_url": "https://github.com/hsghxfhm-boop/Albion-online-lootsplit/releases/tag/v2.7.0",
		})
	}))
	defer ghSrv.Close()

	prevGH := githubLatestAPIURL
	githubLatestAPIURL = ghSrv.URL
	defer func() { githubLatestAPIURL = prevGH }()

	fbInfo, err := CheckForUpdate(context.Background(), failingSite.URL, "2.5.2")
	if err != nil {
		t.Fatalf("CheckForUpdate fallback failed: %v", err)
	}
	if !fbInfo.UpdateAvailable || fbInfo.LatestVersion != "v2.7.0" {
		t.Fatalf("expected fallback v2.7.0 update, got %+v", fbInfo)
	}
	if fbInfo.DownloadPageURL != failingSite.URL+"/lootsplit" {
		t.Fatalf("expected DownloadPageURL %q, got %q", failingSite.URL+"/lootsplit", fbInfo.DownloadPageURL)
	}
}
