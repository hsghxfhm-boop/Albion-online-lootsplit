package main

import (
	"bytes"
	"strings"
	"testing"
	"unicode/utf8"

	"aegis-lootsplit/internal/lootsplit"
)

func TestConsoleUIBannerWidthAndLinks(t *testing.T) {
	for _, lang := range []string{"tr", "en"} {
		for _, ansi := range []bool{false, true} {
			var buf bytes.Buffer
			ui := NewConsoleUI(&buf, ansi, lang)
			ui.PrintBanner()
			out := buf.String()

			if !strings.Contains(out, brandWebsiteURL) {
				t.Fatalf("banner (%s) missing website URL", lang)
			}
			if !strings.Contains(out, brandDiscordURL) {
				t.Fatalf("banner (%s) missing discord URL", lang)
			}

			for _, line := range strings.Split(out, "\n") {
				clean := ansiStripRe.ReplaceAllString(line, "")
				if w := utf8.RuneCountInString(clean); w > 78 {
					t.Fatalf("banner (%s, ansi=%v) exceeded 78 cols (%d): %q", lang, ansi, w, clean)
				}
			}
		}
	}
}

func TestConsoleUIOnlineOfflineAndStatusLine(t *testing.T) {
	sess := lootsplit.CloudSession{
		SessionID: "abc12345",
		AdminURL:  "https://albion-online-bot.com.tr/lootsplit/live/abc12345?admin=secret-token-xyz",
		ViewerURL: "https://albion-online-bot.com.tr/lootsplit/live/abc12345",
	}
	capSt := lootsplit.CaptureStatus{
		NpcapAvailable:   true,
		ActiveCapture:    true,
		ActiveInterfaces: []string{"Ethernet"},
	}

	var buf bytes.Buffer
	ui := NewConsoleUI(&buf, false, "tr")
	ui.PrintOnlineSession(sess, 9500, capSt)
	onlineOut := buf.String()

	if !strings.Contains(onlineOut, sess.AdminURL) {
		t.Fatalf("expected full AdminURL in online output")
	}
	if !strings.Contains(onlineOut, sess.ViewerURL) {
		t.Fatalf("expected full ViewerURL in online output")
	}
	if !strings.Contains(onlineOut, "[C]") || !strings.Contains(onlineOut, "[A]") || !strings.Contains(onlineOut, "[W]") || !strings.Contains(onlineOut, "[D]") {
		t.Fatalf("expected hotkey bar in online output, got:\n%s", onlineOut)
	}

	buf.Reset()
	uiEN := NewConsoleUI(&buf, false, "en")
	uiEN.PrintOfflineSession("http://127.0.0.1:17777", "site unreachable", 9500, capSt)
	offlineOut := buf.String()
	if !strings.Contains(offlineOut, "http://127.0.0.1:17777") || !strings.Contains(offlineOut, "[W] Web") || !strings.Contains(offlineOut, "[U] Update") {
		t.Fatalf("unexpected offline EN output:\n%s", offlineOut)
	}

	cat, _ := lootsplit.LoadEmbeddedCatalog()
	tr := lootsplit.NewChestTracker(cat, lootsplit.DefaultOpcodeConfig())
	tr.LoadDemoChest()
	status := ui.FormatStatusLine(tr.Snapshot(), capSt, true)
	if !strings.Contains(status, "ONLINE") || !strings.Contains(status, "Sandık: 1") || !strings.Contains(status, "İtem: 22") {
		t.Fatalf("unexpected status line: %s", status)
	}
}

func TestConsoleUIUpdateNoticeWidthAndLabels(t *testing.T) {
	info := lootsplit.UpdateInfo{
		CurrentVersion:  "2.5.1",
		LatestVersion:   "v2.5.2",
		UpdateAvailable: true,
		DownloadPageURL: "https://albion-online-bot.com.tr/lootsplit",
	}
	for _, lang := range []string{"tr", "en"} {
		var buf bytes.Buffer
		ui := NewConsoleUI(&buf, false, lang)
		ui.PrintUpdateNotice(info)
		out := buf.String()
		if !strings.Contains(out, "v2.5.1") || !strings.Contains(out, "v2.5.2") || !strings.Contains(out, "[U]") {
			t.Fatalf("update notice (%s) missing expected strings:\n%s", lang, out)
		}
		for _, line := range strings.Split(out, "\n") {
			if w := utf8.RuneCountInString(line); w > 78 {
				t.Fatalf("update notice (%s) exceeded 78 cols (%d): %q", lang, w, line)
			}
		}
	}
}

func TestSanitizeBrowserURL(t *testing.T) {
	valid := []string{
		"https://albion-online-bot.com.tr/lootsplit/live/abc?admin=secret_123&lang=tr",
		"http://127.0.0.1:17777",
	}
	for _, u := range valid {
		clean, ok := sanitizeBrowserURL(u)
		if !ok || clean != u {
			t.Fatalf("expected valid URL %q, got ok=%v clean=%q", u, ok, clean)
		}
	}

	invalid := []string{
		"",
		"file:///C:/Windows",
		"javascript:alert(1)",
		"https://albion-online-bot.com.tr/\"calc.exe",
		"https://albion-online-bot.com.tr/\ncalc",
	}
	for _, u := range invalid {
		if _, ok := sanitizeBrowserURL(u); ok {
			t.Fatalf("expected invalid URL %q to be rejected", u)
		}
	}
}
