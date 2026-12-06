package main

import (
	"fmt"
	"io"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"aegis-lootsplit/internal/lootsplit"
)

const (
	brandWebsiteURL = "https://albion-online-bot.com.tr"
	brandDiscordURL = "https://discord.gg/FSGQNdFz9N"
	consoleBoxWidth = 78
)

var ansiStripRe = regexp.MustCompile(`\x1b\[[0-9;]*m`)

var asciiLogoLines = []string{
	`    _   ___ ___ ___ ___   _    ___   ___ _____ ___ ___ _   ___ _____ `,
	`   /_\ | __/ __|_ _/ __| | |  / _ \ / _ \_   _/ __| _ \ | |_ _|_   _|`,
	`  / _ \| _| (_ || |\__ \ | |_| (_) | (_) || | \__ \  _/ |__| |  | |  `,
	` /_/ \_\___\___|___|___/ |____\___/ \___/ |_| |___/_| |____|___| |_| `,
}

// ConsoleUI renders branded ANSI cards, bilingual messages, and a live in-place status line.
type ConsoleUI struct {
	mu           sync.Mutex
	out          io.Writer
	ansi         bool
	lang         string
	toastMsg     string
	toastUntil   time.Time
	statusActive bool
	lastStatus   string
}

// NewConsoleUI creates a ConsoleUI targeting out with optional ANSI styling and "tr"/"en" language.
func NewConsoleUI(out io.Writer, ansi bool, lang string) *ConsoleUI {
	l := "en"
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(lang)), "tr") {
		l = "tr"
	}
	return &ConsoleUI{
		out:  out,
		ansi: ansi,
		lang: l,
	}
}

func (u *ConsoleUI) isTR() bool {
	return u.lang == "tr"
}

func (u *ConsoleUI) tr(trText, enText string) string {
	if u.isTR() {
		return trText
	}
	return enText
}

func (u *ConsoleUI) style(code, text string) string {
	if !u.ansi {
		return text
	}
	return "\x1b[" + code + "m" + text + "\x1b[0m"
}

func (u *ConsoleUI) cGold(s string) string  { return u.style("1;33", s) }
func (u *ConsoleUI) cSky(s string) string   { return u.style("1;36", s) }
func (u *ConsoleUI) cGreen(s string) string { return u.style("1;32", s) }
func (u *ConsoleUI) cAmber(s string) string { return u.style("33", s) }
func (u *ConsoleUI) cRed(s string) string   { return u.style("1;31", s) }
func (u *ConsoleUI) cMuted(s string) string { return u.style("90", s) }
func (u *ConsoleUI) cBold(s string) string  { return u.style("1;97", s) }

func visibleWidth(s string) int {
	clean := ansiStripRe.ReplaceAllString(s, "")
	return utf8.RuneCountInString(clean)
}

func (u *ConsoleUI) printBox(title, borderCode string, lines []string) {
	inner := consoleBoxWidth - 2 // inside '│' ... '│'
	titleRunes := utf8.RuneCountInString(title)
	dashRight := inner - 3 - titleRunes
	if dashRight < 1 {
		dashRight = 1
	}

	top := "╭─ " + title + " " + strings.Repeat("─", dashRight) + "╮"
	bottom := "╰" + strings.Repeat("─", inner) + "╯"

	fmt.Fprintln(u.out, u.style(borderCode, top))
	for _, line := range lines {
		vis := visibleWidth(line)
		pad := inner - 2 - vis
		if pad < 0 {
			pad = 0
		}
		fmt.Fprintf(u.out, "%s %s%s %s\n",
			u.style(borderCode, "│"),
			line,
			strings.Repeat(" ", pad),
			u.style(borderCode, "│"),
		)
	}
	fmt.Fprintln(u.out, u.style(borderCode, bottom))
}

// PrintBanner renders the AEGIS Lootsplit ASCII logo and website/Discord showcase card.
func (u *ConsoleUI) PrintBanner() {
	u.mu.Lock()
	defer u.mu.Unlock()

	fmt.Fprintln(u.out)
	for _, line := range asciiLogoLines {
		fmt.Fprintln(u.out, u.cGold(line))
	}
	sub := u.tr(
		"  ALBION ONLINE · CANLI LOOTSPLIT İSTEMCİSİ (Protocol18) · v"+clientVersionLabel,
		"  ALBION ONLINE · LIVE LOOTSPLIT CLIENT (Protocol18) · v"+clientVersionLabel,
	)
	fmt.Fprintln(u.out, u.cSky(sub))
	fmt.Fprintln(u.out)

	showcaseLines := []string{
		fmt.Sprintf("%s  %s", u.cGold(u.tr("Web Sitesi :", "Website    :")), u.cBold(brandWebsiteURL)),
		fmt.Sprintf("%s  %s", u.cSky(u.tr("Discord    :", "Discord    :")), u.cBold(brandDiscordURL)),
		u.cMuted(u.tr(
			"Ücretsiz: ZvZ Battleboard · Comp Studio · Regear & CTA Botu · Juicy Kills",
			"Free Tools: ZvZ Battleboard · Comp Studio · Regear & CTA Bot · Juicy Kills",
		)),
	}
	u.printBox(u.tr("AEGIS LOOTSPLIT PLATFORMU", "AEGIS LOOTSPLIT PLATFORM"), "33", showcaseLines)
	fmt.Fprintln(u.out)
}

// PrintAlreadyRunning displays the single-instance notice and active session URLs.
func (u *ConsoleUI) PrintAlreadyRunning(info lootsplit.ActiveSessionInfo) {
	u.mu.Lock()
	defer u.mu.Unlock()

	lines := []string{
		u.cAmber(u.tr(
			"AEGIS Lootsplit zaten çalışıyor (Tek-örnek kilidi aktif).",
			"AEGIS Lootsplit is already running (Single-instance lock active).",
		)),
	}
	u.printBox(u.tr("OTURUM ZATEN AÇIK", "SESSION ALREADY RUNNING"), "33", lines)

	if info.AdminURL != "" {
		fmt.Fprintf(u.out, " %s %s %s\n", u.cGold("│"), u.cGold(u.tr("Aktif Yönetici Linki:", "Active Admin Link :")), info.AdminURL)
	}
	if info.ViewerURL != "" {
		fmt.Fprintf(u.out, " %s %s %s\n", u.cSky("│"), u.cSky(u.tr("Aktif İzleyici Linki:", "Active Viewer Link:")), info.ViewerURL)
	}
	if info.LocalURL != "" {
		fmt.Fprintf(u.out, " %s %s %s\n", u.cGreen("│"), u.cGreen(u.tr("Aktif Yerel Adres   :", "Active Local URL  :")), info.LocalURL)
	}
	if info.AdminURL == "" && info.LocalURL == "" {
		fmt.Fprintf(u.out, " %s %s\n", u.cMuted("│"), u.tr("Mevcut konsol penceresini veya açık tarayıcı sekmesini kullanın.", "Use the existing console window or open browser tab."))
	}
	fmt.Fprintln(u.out)
}

// PrintNpcapGuide prints styled setup instructions when Npcap is missing.
func (u *ConsoleUI) PrintNpcapGuide(downloadURL string) {
	u.mu.Lock()
	defer u.mu.Unlock()

	lines := []string{
		u.cRed(u.tr(
			"Npcap sürücüsü bulunamadı. Canlı sandık yakalamak için Npcap gereklidir.",
			"Npcap driver was not found. Npcap is required for live chest capture.",
		)),
		u.tr(
			"1) Açılan sayfadan 'Npcap installer' dosyasını indirip kurun.",
			"1) Download and install 'Npcap installer' from the opened page.",
		),
		u.tr(
			"2) 'Restrict Npcap driver's access to Administrators only' seçmeyin.",
			"2) Do NOT check 'Restrict Npcap driver's access to Administrators only'.",
		),
		fmt.Sprintf("%s %s", u.cSky(u.tr("İndirme:", "Download:")), u.cBold(downloadURL)),
	}
	u.printBox(u.tr("NPCAP KURULUM REHBERİ", "NPCAP SETUP REQUIRED"), "31", lines)
}

// PrintCapturePermissionGuide prints OS-specific capture permission instructions on Linux/macOS.
func (u *ConsoleUI) PrintCapturePermissionGuide(goos string, reason error) {
	u.mu.Lock()
	defer u.mu.Unlock()

	errMsg := ""
	if reason != nil {
		errMsg = reason.Error()
	}

	var lines []string
	if goos == "darwin" {
		lines = []string{
			u.cRed(u.tr(
				"macOS canlı paket yakalama (/dev/bpf) izni gerekli.",
				"macOS live packet capture (/dev/bpf) permission required.",
			)),
			u.tr(
				"Çözüm 1: 'sudo ./aegis-lootsplit-macos-arm64' ile çalıştırın.",
				"Option 1: Run with 'sudo ./aegis-lootsplit-macos-arm64'.",
			),
			u.tr(
				"Çözüm 2: Wireshark ChmodBPF kurup yeniden deneyin.",
				"Option 2: Install Wireshark ChmodBPF and retry.",
			),
		}
	} else {
		lines = []string{
			u.cRed(u.tr(
				"Linux canlı paket yakalama (AF_PACKET) yetkisi gerekli.",
				"Linux live packet capture (AF_PACKET) permission required.",
			)),
			u.tr(
				"Tek seferlik: 'sudo setcap cap_net_raw+ep ./aegis-lootsplit-linux-amd64'",
				"One-time grant: 'sudo setcap cap_net_raw+ep ./aegis-lootsplit-linux-amd64'",
			),
			u.tr(
				"Veya doğrudan: 'sudo ./aegis-lootsplit-linux-amd64' ile çalıştırın.",
				"Or run directly with: 'sudo ./aegis-lootsplit-linux-amd64'.",
			),
		}
	}
	if errMsg != "" {
		lines = append(lines, u.cMuted(errMsg))
	}
	u.printBox(u.tr("PAKET YAKALAMA İZNİ GEREKLİ", "CAPTURE PERMISSION REQUIRED"), "31", lines)
}

// PrintOnlineSession prints the online session card with full Admin/Viewer URLs and hotkeys.
func (u *ConsoleUI) PrintOnlineSession(sess lootsplit.CloudSession, catalogCount int, capStatus lootsplit.CaptureStatus) {
	u.mu.Lock()
	defer u.mu.Unlock()

	captureLabel := u.captureLabel(capStatus)
	headerLines := []string{
		fmt.Sprintf("%s  %s  %s  %d item",
			u.cGreen(u.tr("● ÇEVRİMİÇİ MOD", "● ONLINE MODE")),
			u.cMuted("|"),
			captureLabel,
			catalogCount,
		),
		u.cMuted(u.tr(
			"Güvenlik: Bu oturuma yalnızca bu çalışan program veri gönderebilir.",
			"Security: Only this running process holds the ingest token to push items.",
		)),
	}
	u.printBox(u.tr("CANLI LOOTSPLIT OTURUMU HAZIR", "LIVE LOOTSPLIT SESSION READY"), "32", headerLines)

	// Render full URLs with a left accent bar so long URLs never wrap into a right border
	// and can be selected cleanly with a mouse.
	fmt.Fprintf(u.out, " %s %s\n", u.cGold("┃"), u.cGold(u.tr("YÖNETİCİ LİNKİ (Sadece siz kullanın — Paylaşmayın):", "ADMIN LINK (Private — Do not share):")))
	fmt.Fprintf(u.out, " %s   %s\n", u.cGold("┃"), sess.AdminURL)
	fmt.Fprintf(u.out, " %s\n", u.cMuted("┃"))
	fmt.Fprintf(u.out, " %s %s\n", u.cSky("┃"), u.cSky(u.tr("İZLEYİCİ LİNKİ (Parti / Discord ile paylaşın):", "VIEWER LINK (Share with your party / Discord):")))
	fmt.Fprintf(u.out, " %s   %s\n", u.cSky("┃"), sess.ViewerURL)
	fmt.Fprintln(u.out)

	u.printHotkeyBarLocked(true)
	fmt.Fprintln(u.out)
}

// PrintOfflineSession prints the local fallback session card and hotkeys.
func (u *ConsoleUI) PrintOfflineSession(localURL, reason string, catalogCount int, capStatus lootsplit.CaptureStatus) {
	u.mu.Lock()
	defer u.mu.Unlock()

	captureLabel := u.captureLabel(capStatus)
	headerLines := []string{
		fmt.Sprintf("%s  %s  %s  %d item",
			u.cAmber(u.tr("● YEREL / ÇEVRİMDIŞI MOD", "● LOCAL / OFFLINE MODE")),
			u.cMuted("|"),
			captureLabel,
			catalogCount,
		),
		u.cMuted(u.tr(
			"Siteye ulaşılamadığı veya --offline seçildiği için yerel sunucu açıldı.",
			"Running 100% local UI fallback (site unreachable or --offline set).",
		)),
	}
	u.printBox(u.tr("YEREL LOOTSPLIT HAZIR", "LOCAL LOOTSPLIT READY"), "33", headerLines)

	fmt.Fprintf(u.out, " %s %s\n", u.cGreen("┃"), u.cGreen(u.tr("YEREL ARAYÜZ ADRESİ:", "LOCAL UI ADDRESS:")))
	fmt.Fprintf(u.out, " %s   %s\n", u.cGreen("┃"), localURL)
	if reason != "" {
		fmt.Fprintf(u.out, " %s   %s\n", u.cMuted("┃"), u.cMuted(reason))
	}
	fmt.Fprintln(u.out)

	u.printHotkeyBarLocked(false)
	fmt.Fprintln(u.out)
}

func (u *ConsoleUI) captureLabel(capStatus lootsplit.CaptureStatus) string {
	driver := "Npcap"
	switch runtime.GOOS {
	case "linux":
		driver = "AF_PACKET"
	case "darwin":
		driver = "BPF"
	}
	if capStatus.ActiveCapture {
		return u.cGreen(fmt.Sprintf("%s (%d NIC)", driver, len(capStatus.ActiveInterfaces)))
	}
	if capStatus.NpcapAvailable {
		return u.cAmber(u.tr(driver+" Hazır (Adaptör Yok)", driver+" Ready (No Adapter)"))
	}
	return u.cAmber(u.tr("Demo / Manuel Mod", "Demo / Manual Mode"))
}

// PrintUpdateNotice renders a non-blocking update banner safely above the live status line.
func (u *ConsoleUI) PrintUpdateNotice(info lootsplit.UpdateInfo) {
	u.mu.Lock()
	defer u.mu.Unlock()

	if u.statusActive && u.ansi {
		fmt.Fprint(u.out, "\r\x1b[2K")
	} else if u.statusActive {
		fmt.Fprintln(u.out)
	}

	pageURL := info.DownloadPageURL
	if pageURL == "" {
		pageURL = brandWebsiteURL + "/lootsplit"
	}

	lines := []string{
		fmt.Sprintf("%s  %s -> %s",
			u.cGold(u.tr("Yeni sürüm yayınlandı:", "New version released:")),
			u.cMuted("v"+strings.TrimPrefix(info.CurrentVersion, "v")),
			u.cGreen(info.LatestVersion),
		),
		fmt.Sprintf("%s  %s",
			u.cSky(u.tr("İndir :", "Get   :")),
			u.cBold(pageURL),
		),
		u.cMuted(u.tr(
			"İndirme sayfasını tarayıcıda açmak için [U] + Enter tuşlayın.",
			"Press [U] + Enter to open the download page in your browser.",
		)),
	}
	u.printBox(u.tr("YENİ SÜRÜM MEVCUT", "UPDATE AVAILABLE"), "33", lines)

	if u.statusActive && u.lastStatus != "" {
		if u.ansi {
			fmt.Fprint(u.out, u.lastStatus)
		} else {
			fmt.Fprintln(u.out, u.lastStatus)
		}
	}
}

func (u *ConsoleUI) printHotkeyBarLocked(online bool) {
	if online {
		bar := u.tr(
			"Komut (+Enter): [C] İzleyici  [A] Yönetici  [O] Panel  [U] Güncelle  [W] Site  [D] Discord  [Q] Çık",
			"Cmd (+Enter): [C] Viewer  [A] Admin  [O] Panel  [U] Update  [W] Web  [D] Discord  [Q] Quit",
		)
		fmt.Fprintf(u.out, " %s %s\n", u.cGold("★"), u.cBold(bar))
		return
	}
	bar := u.tr(
		"Komut (+Enter): [C] Adres  [O] Panel  [U] Güncelle  [W] Site  [D] Discord  [Q] Çık",
		"Cmd (+Enter): [C] URL  [O] Panel  [U] Update  [W] Web  [D] Discord  [Q] Quit",
	)
	fmt.Fprintf(u.out, " %s %s\n", u.cGold("★"), u.cBold(bar))
}

// LogEvent prints a timestamped message safely above the live status line.
func (u *ConsoleUI) LogEvent(level, msg string) {
	u.mu.Lock()
	defer u.mu.Unlock()

	if u.statusActive && u.ansi {
		fmt.Fprint(u.out, "\r\x1b[2K")
	} else if u.statusActive {
		fmt.Fprintln(u.out)
	}

	ts := time.Now().Format("15:04:05")
	tag := u.cSky("[INFO]")
	switch strings.ToLower(level) {
	case "ok", "success":
		tag = u.cGreen("[OK]  ")
	case "warn", "warning":
		tag = u.cAmber("[UYARI]")
		if !u.isTR() {
			tag = u.cAmber("[WARN]")
		}
	case "err", "error":
		tag = u.cRed("[HATA]")
		if !u.isTR() {
			tag = u.cRed("[ERR] ")
		}
	}

	fmt.Fprintf(u.out, "%s %s %s\n", u.cMuted(ts), tag, msg)

	if u.statusActive && u.lastStatus != "" {
		if u.ansi {
			fmt.Fprint(u.out, u.lastStatus)
		} else {
			fmt.Fprintln(u.out, u.lastStatus)
		}
	}
}

// LogWriter returns an io.Writer that forwards standard Go logger lines through LogEvent.
func (u *ConsoleUI) LogWriter() io.Writer {
	return &uiLogWriter{ui: u}
}

type uiLogWriter struct {
	ui *ConsoleUI
}

func (w *uiLogWriter) Write(p []byte) (int, error) {
	msg := strings.TrimSpace(string(p))
	if msg != "" {
		level := "info"
		lower := strings.ToLower(msg)
		if strings.Contains(lower, "hata") || strings.Contains(lower, "error") || strings.Contains(lower, "başarısız") {
			level = "warn"
		}
		w.ui.LogEvent(level, msg)
	}
	return len(p), nil
}

// ShowToast displays a temporary status confirmation in the live status line.
func (u *ConsoleUI) ShowToast(msg string, duration time.Duration) {
	u.mu.Lock()
	u.toastMsg = msg
	u.toastUntil = time.Now().Add(duration)
	u.mu.Unlock()
}

// FormatStatusLine returns the single-line live metrics summary.
func (u *ConsoleUI) FormatStatusLine(snap lootsplit.TrackerSnapshot, capStatus lootsplit.CaptureStatus, online bool) string {
	mode := u.tr("YEREL", "LOCAL")
	if online {
		mode = "ONLINE"
	}
	modeStyled := u.cAmber(mode)
	if online {
		modeStyled = u.cGreen(mode)
	}

	silver := lootsplit.FormatSilverCompact(snap.TotalEstSilver)
	if u.isTR() {
		return fmt.Sprintf(" %s | UDP: %s | Photon: %s | Sandık: %s | İtem: %s | Değer: %s | %s",
			modeStyled,
			u.cBold(fmt.Sprintf("%d", snap.UDPPackets)),
			u.cBold(fmt.Sprintf("%d", snap.PhotonEvents)),
			u.cSky(fmt.Sprintf("%d", len(snap.Containers))),
			u.cSky(fmt.Sprintf("%d", len(snap.Items))),
			u.cGold(silver),
			u.cMuted(brandWebsiteURL),
		)
	}
	return fmt.Sprintf(" %s | UDP: %s | Photon: %s | Chests: %s | Items: %s | Value: %s | %s",
		modeStyled,
		u.cBold(fmt.Sprintf("%d", snap.UDPPackets)),
		u.cBold(fmt.Sprintf("%d", snap.PhotonEvents)),
		u.cSky(fmt.Sprintf("%d", len(snap.Containers))),
		u.cSky(fmt.Sprintf("%d", len(snap.Items))),
		u.cGold(silver),
		u.cMuted(brandWebsiteURL),
	)
}

// RenderStatusLine updates the in-place console status line when ANSI is available,
// or prints periodic snapshots when redirected to non-TTY output.
func (u *ConsoleUI) RenderStatusLine(snap lootsplit.TrackerSnapshot, capStatus lootsplit.CaptureStatus, online bool) {
	u.mu.Lock()
	defer u.mu.Unlock()

	var line string
	if u.toastMsg != "" && time.Now().Before(u.toastUntil) {
		line = " " + u.cGreen("✓ "+u.toastMsg)
	} else {
		u.toastMsg = ""
		line = u.FormatStatusLine(snap, capStatus, online)
	}

	if u.ansi {
		u.statusActive = true
		u.lastStatus = line
		fmt.Fprint(u.out, "\r\x1b[2K"+line)
		return
	}

	if line != u.lastStatus {
		u.statusActive = true
		u.lastStatus = line
		fmt.Fprintln(u.out, line)
	}
}

// Finish closes out the live status line cleanly on exit.
func (u *ConsoleUI) Finish() {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.statusActive && u.ansi {
		fmt.Fprintln(u.out)
	}
	u.statusActive = false
	fmt.Fprintf(u.out, "\n %s %s\n",
		u.cGold("AEGIS Lootsplit"),
		u.cMuted(u.tr("kapatıldı. Görüşmek üzere! · "+brandWebsiteURL, "closed cleanly. See you in Albion! · "+brandWebsiteURL)),
	)
}
