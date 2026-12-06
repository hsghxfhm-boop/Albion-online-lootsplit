package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"aegis-lootsplit/internal/lootsplit"
)

const (
	defaultSiteURL   = "https://albion-online-bot.com.tr"
	npcapDownloadURL = "https://npcap.com/#download"
)

var clientVersionLabel = "2.5.4"

type updateTargetStore struct {
	mu          sync.RWMutex
	downloadURL string
}

func (s *updateTargetStore) Get() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.downloadURL
}

func (s *updateTargetStore) Set(u string) {
	if strings.TrimSpace(u) == "" {
		return
	}
	s.mu.Lock()
	s.downloadURL = strings.TrimSpace(u)
	s.mu.Unlock()
}

func main() {
	port := flag.Int("port", 17777, "Local HTTP UI port (127.0.0.1) for offline fallback")
	noBrowser := flag.Bool("no-browser", false, "Do not auto-open browser on startup")
	demo := flag.Bool("demo", false, "Preload a 22-item demo chest on startup")
	offline := flag.Bool("offline", false, "Force local offline mode without contacting the website")
	noNpcap := flag.Bool("no-npcap", false, "Skip interactive Npcap check prompt")
	noUpdateCheck := flag.Bool("no-update-check", false, "Disable background update check on startup")
	apiURLFlag := flag.String("api-url", "", "Website base URL (overrides AEGIS_API_URL)")
	langFlag := flag.String("lang", "", "Console language (tr, en, or empty for auto-detect)")
	opcodesPath := flag.String("opcodes", "opcodes.json", "Optional JSON file for Photon EventCode overrides")
	iface := flag.String("iface", "", "Optional specific network adapter name/description")
	flag.Parse()

	lang := resolveLang(*langFlag)
	ansiOK := initConsole("AEGIS Lootsplit")
	ui := NewConsoleUI(os.Stdout, ansiOK, lang)
	log.SetFlags(0)
	log.SetOutput(ui.LogWriter())

	siteURL := resolveAPIURL(*apiURLFlag)
	siteHost := urlHostname(siteURL)

	releaseLock, alreadyRunning, lockErr := lootsplit.AcquireSingleInstance()
	if lockErr != nil {
		ui.LogEvent("warn", ui.tr(
			fmt.Sprintf("Tek-örnek kilidi uyarısı: %v", lockErr),
			fmt.Sprintf("Single-instance lock warning: %v", lockErr),
		))
	} else if alreadyRunning {
		ui.PrintBanner()
		info, readErr := lootsplit.ReadActiveSessionInfo()
		if readErr != nil {
			info = lootsplit.ActiveSessionInfo{}
		}
		ui.PrintAlreadyRunning(info)
		targetURL := info.AdminURL
		if targetURL == "" {
			targetURL = info.LocalURL
		}
		if targetURL != "" && !*noBrowser {
			if cleanTarget, ok := sanitizeBrowserURLForHosts(targetURL, siteHost, "127.0.0.1", "localhost"); ok {
				openBrowser(cleanTarget)
			}
		}
		return
	} else if releaseLock != nil {
		defer releaseLock()
	}
	defer lootsplit.ClearActiveSessionInfo()

	ui.PrintBanner()

	catalog, err := lootsplit.LoadEmbeddedCatalog()
	if err != nil {
		ui.LogEvent("err", ui.tr(
			fmt.Sprintf("Katalog yüklenemedi: %v", err),
			fmt.Sprintf("Failed to load embedded catalog: %v", err),
		))
		os.Exit(1)
	}
	opcodes, err := lootsplit.LoadOpcodeConfig(*opcodesPath)
	if err != nil {
		ui.LogEvent("warn", ui.tr(
			fmt.Sprintf("%s okunamadı (%v), varsayılan EventCode tablosu kullanılıyor.", *opcodesPath, err),
			fmt.Sprintf("Could not read %s (%v), using default EventCode table.", *opcodesPath, err),
		))
		opcodes = lootsplit.DefaultOpcodeConfig()
	}

	// Check Npcap before creating any online session unless demo/no-npcap is requested.
	if !*demo && !*noNpcap {
		if ok, npcapErr := ensureNpcapInteractive(ui, *noBrowser); !ok {
			if npcapErr != nil {
				ui.LogEvent("info", ui.tr(
					fmt.Sprintf("Demo/Manuel moda geçiliyor (%v).", npcapErr),
					fmt.Sprintf("Switching to Demo/Manual mode (%v).", npcapErr),
				))
			}
			*demo = true
		}
	}

	tracker := lootsplit.NewChestTracker(catalog, opcodes)
	if *demo {
		tracker.LoadDemoChest()
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var capStatus lootsplit.CaptureStatus
	var capErr error
	if !*noNpcap {
		capStatus, capErr = lootsplit.StartCapture(ctx, *iface, tracker.HandleUDPPayload)
		if capErr != nil {
			ui.LogEvent("warn", ui.tr(
				fmt.Sprintf("Npcap yakalama başlatılamadı (%v) — Demo/Manuel modda devam ediliyor.", capErr),
				fmt.Sprintf("Npcap capture unavailable (%v) — running in Demo/Manual mode.", capErr),
			))
		} else if capStatus.ActiveCapture {
			ui.LogEvent("ok", ui.tr(
				fmt.Sprintf("Npcap canlı dinlemede (%d adaptör, UDP 5055/5056).", len(capStatus.ActiveInterfaces)),
				fmt.Sprintf("Npcap live listening (%d adapter(s), UDP 5055/5056).", len(capStatus.ActiveInterfaces)),
			))
		} else {
			ui.LogEvent("warn", ui.tr(
				fmt.Sprintf("Npcap yüklü ancak aktif adaptör bulunamadı: %s", capStatus.Error),
				fmt.Sprintf("Npcap installed but no active adapter found: %s", capStatus.Error),
			))
		}
	}

	updateStore := &updateTargetStore{downloadURL: siteURL + "/lootsplit"}
	var offlineReason string

	if !*noUpdateCheck {
		go func() {
			info, err := lootsplit.CheckForUpdate(ctx, siteURL, clientVersionLabel)
			if err != nil {
				return
			}
			if cleanDL, ok := sanitizeBrowserURLForHosts(info.DownloadPageURL, siteHost, "github.com", "www.github.com"); ok {
				updateStore.Set(cleanDL)
			}
			if info.UpdateAvailable {
				ui.PrintUpdateNotice(info)
			}
		}()
	}

	if !*offline {
		clientMeta := map[string]any{
			"client_version":  clientVersionLabel,
			"os":              runtime.GOOS,
			"npcap_available": capStatus.NpcapAvailable,
			"active_capture":  capStatus.ActiveCapture,
			"catalog_items":   catalog.Count(),
			"active_adapters": len(capStatus.ActiveInterfaces),
		}
		cloudClient, err := lootsplit.CreateCloudSession(ctx, siteURL, clientMeta)
		if err == nil {
			sess := cloudClient.Session()
			if cleanAdmin, ok := sanitizeBrowserURLForHosts(sess.AdminURL, siteHost); ok {
				sess.AdminURL = cleanAdmin
			} else {
				sess.AdminURL = ""
			}
			if cleanViewer, ok := sanitizeBrowserURLForHosts(sess.ViewerURL, siteHost); ok {
				sess.ViewerURL = cleanViewer
			} else {
				sess.ViewerURL = ""
			}
			_ = lootsplit.WriteActiveSessionInfo(lootsplit.ActiveSessionInfo{
				PID:       os.Getpid(),
				Mode:      "online",
				AdminURL:  sess.AdminURL,
				ViewerURL: sess.ViewerURL,
				CreatedAt: time.Now().Format(time.RFC3339),
			})

			ui.PrintOnlineSession(sess, catalog.Count(), capStatus)
			if !*noBrowser && sess.AdminURL != "" {
				openBrowser(sess.AdminURL)
			}

			startInteractiveSessionLoops(ctx, stop, ui, tracker, capStatus, true, sess.ViewerURL, sess.AdminURL, updateStore)
			cloudClient.RunSyncLoop(ctx, tracker, capStatus)
			ui.Finish()
			return
		}
		offlineReason = ui.tr(
			fmt.Sprintf("Siteye bağlanılamadı (%v) — yerel moda geçildi.", err),
			fmt.Sprintf("Website unreachable (%v) — switched to local mode.", err),
		)
		ui.LogEvent("warn", offlineReason)
	} else {
		offlineReason = ui.tr(
			"--offline bayrağı ile yerel mod seçildi.",
			"Local mode forced via --offline flag.",
		)
	}

	// Offline Fallback: Local HTTP UI server
	srv := lootsplit.NewLocalServer(tracker, capStatus, *opcodesPath)
	srv.SetOfflineMode(true, offlineReason)

	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", *port))
	if err != nil {
		ln, err = net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			ui.LogEvent("err", ui.tr(
				fmt.Sprintf("Yerel HTTP sunucusu başlatılamadı: %v", err),
				fmt.Sprintf("Failed to start local HTTP server: %v", err),
			))
			os.Exit(1)
		}
	}

	addr := ln.Addr().String()
	url := "http://" + addr
	_ = lootsplit.WriteActiveSessionInfo(lootsplit.ActiveSessionInfo{
		PID:       os.Getpid(),
		Mode:      "offline",
		LocalURL:  url,
		CreatedAt: time.Now().Format(time.RFC3339),
	})

	ui.PrintOfflineSession(url, offlineReason, catalog.Count(), capStatus)

	httpSrv := &http.Server{
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}

	go func() {
		if err := httpSrv.Serve(ln); err != nil && err != http.ErrServerClosed {
			ui.LogEvent("err", fmt.Sprintf("HTTP: %v", err))
		}
	}()

	if !*noBrowser {
		openBrowser(url)
	}

	startInteractiveSessionLoops(ctx, stop, ui, tracker, capStatus, false, url, url, updateStore)

	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutdownCtx)
	ui.Finish()
}

func startInteractiveSessionLoops(
	ctx context.Context,
	stop context.CancelFunc,
	ui *ConsoleUI,
	tracker *lootsplit.ChestTracker,
	capStatus lootsplit.CaptureStatus,
	online bool,
	shareURL string,
	adminOrLocalURL string,
	updateStore *updateTargetStore,
) {
	ui.RenderStatusLine(tracker.Snapshot(), capStatus, online)

	go func() {
		t := time.NewTicker(1 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				ui.RenderStatusLine(tracker.Snapshot(), capStatus, online)
			}
		}
	}()

	startHotkeyReader(ctx, func(ch byte) {
		switch ch {
		case 'c', 'C':
			if err := copyToClipboard(shareURL); err == nil {
				msg := ui.tr("İzleyici linki panoya kopyalandı!", "Viewer link copied to clipboard!")
				if !online {
					msg = ui.tr("Yerel adres panoya kopyalandı!", "Local URL copied to clipboard!")
				}
				ui.ShowToast(msg, 3*time.Second)
			} else {
				ui.ShowToast(ui.tr("Panoya kopyalanamadı", "Clipboard copy failed"), 3*time.Second)
			}
			ui.RenderStatusLine(tracker.Snapshot(), capStatus, online)
		case 'a', 'A':
			if !online {
				return
			}
			if err := copyToClipboard(adminOrLocalURL); err == nil {
				ui.ShowToast(ui.tr("Yönetici linki panoya kopyalandı (kimseyle paylaşmayın)!", "Admin link copied (keep private)!"), 3*time.Second)
			} else {
				ui.ShowToast(ui.tr("Panoya kopyalanamadı", "Clipboard copy failed"), 3*time.Second)
			}
			ui.RenderStatusLine(tracker.Snapshot(), capStatus, online)
		case 'o', 'O':
			openBrowser(adminOrLocalURL)
			ui.ShowToast(ui.tr("Panel tarayıcıda açılıyor...", "Opening panel in browser..."), 3*time.Second)
			ui.RenderStatusLine(tracker.Snapshot(), capStatus, online)
		case 'u', 'U':
			target := updateStore.Get()
			openBrowser(target)
			ui.ShowToast(ui.tr("Güncelleme sayfası açılıyor: "+target, "Opening update page: "+target), 3*time.Second)
			ui.RenderStatusLine(tracker.Snapshot(), capStatus, online)
		case 'w', 'W':
			openBrowser(brandWebsiteURL)
			ui.ShowToast(ui.tr("Web sitesi açılıyor: "+brandWebsiteURL, "Opening website: "+brandWebsiteURL), 3*time.Second)
			ui.RenderStatusLine(tracker.Snapshot(), capStatus, online)
		case 'd', 'D':
			openBrowser(brandDiscordURL)
			ui.ShowToast(ui.tr("Discord sunucusu açılıyor...", "Opening Discord server..."), 3*time.Second)
			ui.RenderStatusLine(tracker.Snapshot(), capStatus, online)
		case 'q', 'Q':
			stop()
		}
	})
}

func resolveLang(flagVal string) string {
	v := strings.ToLower(strings.TrimSpace(flagVal))
	if strings.HasPrefix(v, "tr") {
		return "tr"
	}
	if strings.HasPrefix(v, "en") {
		return "en"
	}
	return detectSystemLang()
}

func resolveAPIURL(flagVal string) string {
	if strings.TrimSpace(flagVal) != "" {
		return strings.TrimRight(strings.TrimSpace(flagVal), "/")
	}
	if envVal := strings.TrimSpace(os.Getenv("AEGIS_API_URL")); envVal != "" {
		return strings.TrimRight(envVal, "/")
	}
	return defaultSiteURL
}

func ensureNpcapInteractive(ui *ConsoleUI, noBrowser bool) (bool, error) {
	if ok, _ := lootsplit.CheckNpcapAvailable(); ok {
		return true, nil
	}

	if runtime.GOOS == "windows" {
		ui.PrintNpcapGuide(npcapDownloadURL)
		if !noBrowser {
			openBrowser(npcapDownloadURL)
		}
	} else {
		_, checkErr := lootsplit.CheckNpcapAvailable()
		ui.PrintCapturePermissionGuide(runtime.GOOS, checkErr)
	}

	scanner := bufio.NewScanner(os.Stdin)
	for {
		if runtime.GOOS == "windows" {
			fmt.Print(ui.tr(
				"Kurulum bittiyse [Enter] ile tekrar deneyin | [D] Demo modunda aç | [Q] Çıkış: ",
				"Press [Enter] to retry after install | [D] Demo mode | [Q] Quit: ",
			))
		} else {
			fmt.Print(ui.tr(
				"İzin verdiyseniz [Enter] ile tekrar deneyin | [D] Demo modunda aç | [Q] Çıkış: ",
				"Press [Enter] to retry after granting permission | [D] Demo mode | [Q] Quit: ",
			))
		}
		if !scanner.Scan() {
			return false, fmt.Errorf("input stream closed")
		}
		choice := strings.ToLower(strings.TrimSpace(scanner.Text()))
		switch choice {
		case "q", "exit":
			os.Exit(0)
		case "d", "demo":
			return false, errors.New(ui.tr("kullanıcı demo modunu seçti", "user selected demo mode"))
		default:
			if ok, err := lootsplit.CheckNpcapAvailable(); ok {
				ui.LogEvent("ok", ui.tr("Paket yakalama hazır! Canlı dinleme başlatılıyor...", "Packet capture ready! Starting live listener..."))
				return true, nil
			} else {
				ui.LogEvent("warn", ui.tr(
					fmt.Sprintf("Yakalama hâlâ başlatılamadı (%v). Tekrar deneyin veya [D] ile Demo moduna geçin.", err),
					fmt.Sprintf("Capture still unavailable (%v). Retry or press [D] for Demo mode.", err),
				))
			}
		}
	}
}

func urlHostname(rawURL string) string {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	return strings.ToLower(parsed.Hostname())
}

func sanitizeBrowserURL(rawURL string) (string, bool) {
	return sanitizeBrowserURLForHosts(rawURL)
}

func sanitizeBrowserURLForHosts(rawURL string, allowedHosts ...string) (string, bool) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" || strings.IndexFunc(trimmed, func(r rune) bool {
		return r < 0x20 || r == 0x7f || r == ' ' || r == '\t'
	}) >= 0 || strings.ContainsAny(trimmed, "\"<>`\\") {
		return "", false
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" || parsed.User != nil {
		return "", false
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", false
	}
	if len(allowedHosts) > 0 {
		host := strings.ToLower(parsed.Hostname())
		matched := false
		for _, allowed := range allowedHosts {
			a := strings.ToLower(strings.TrimSpace(allowed))
			if a != "" && host == a {
				matched = true
				break
			}
		}
		if !matched {
			return "", false
		}
	}
	return parsed.String(), true
}

func openBrowser(rawURL string) {
	if clean, ok := sanitizeBrowserURL(rawURL); ok {
		openBrowserPlatform(clean)
	}
}
