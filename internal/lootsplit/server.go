package lootsplit

import (
	_ "embed"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
)

//go:embed ui/index.html
var embeddedUIHTML []byte

// AppStatePayload combines live capture status with the current ChestTracker snapshot.
type AppStatePayload struct {
	Capture       CaptureStatus `json:"capture"`
	OfflineMode   bool          `json:"offline_mode"`
	OfflineReason string        `json:"offline_reason,omitempty"`
	TrackerSnapshot
}

// LocalServer exposes the 100% local HTTP UI and JSON endpoints for Aegis Lootsplit.
type LocalServer struct {
	tracker       *ChestTracker
	opcodesPath   string
	offlineMode   bool
	offlineReason string

	capMu         sync.RWMutex
	captureStatus CaptureStatus
}

// NewLocalServer creates an HTTP handler backed by tracker and optional opcodes persistence path.
func NewLocalServer(tracker *ChestTracker, captureStatus CaptureStatus, opcodesPath string) *LocalServer {
	return &LocalServer{
		tracker:       tracker,
		opcodesPath:   opcodesPath,
		captureStatus: captureStatus,
	}
}

// SetOfflineMode configures the offline fallback notice surfaced in /api/state.
func (s *LocalServer) SetOfflineMode(offline bool, reason string) {
	s.offlineMode = offline
	s.offlineReason = reason
}

// SetCaptureStatus updates the capture diagnostics surfaced in /api/state.
func (s *LocalServer) SetCaptureStatus(st CaptureStatus) {
	s.capMu.Lock()
	defer s.capMu.Unlock()
	s.captureStatus = st
}

// Handler returns the HTTP ServeMux wrapped with local Host/Origin/CSRF protections.
func (s *LocalServer) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleIndex)
	mux.HandleFunc("/api/state", s.handleState)
	mux.HandleFunc("/api/split", s.handleSplit)
	mux.HandleFunc("/api/demo", s.handleDemo)
	mux.HandleFunc("/api/clear", s.handleClear)
	mux.HandleFunc("/api/select-container", s.handleSelectContainer)
	mux.HandleFunc("/api/select-containers", s.handleSelectContainers)
	mux.HandleFunc("/api/item-price", s.handleItemPrice)
	mux.HandleFunc("/api/opcodes", s.handleOpcodes)
	return withLocalSecurity(mux)
}

func isLoopbackHostHeader(rawHost string) bool {
	h := strings.TrimSpace(rawHost)
	if h == "" {
		return false
	}
	if host, _, err := net.SplitHostPort(h); err == nil {
		h = host
	} else {
		h = strings.Trim(h, "[]")
	}
	return strings.EqualFold(h, "localhost") || h == "127.0.0.1" || h == "::1"
}

func withLocalSecurity(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isLoopbackHostHeader(r.Host) {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
			u, err := url.Parse(origin)
			if err != nil || !isLoopbackHostHeader(u.Host) {
				http.Error(w, "forbidden origin", http.StatusForbidden)
				return
			}
		}
		if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodPatch || r.Method == http.MethodDelete {
			ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
			if !strings.HasPrefix(ct, "application/json") {
				http.Error(w, "Content-Type application/json required", http.StatusUnsupportedMediaType)
				return
			}
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		next.ServeHTTP(w, r)
	})
}

func (s *LocalServer) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(embeddedUIHTML)
}

func (s *LocalServer) handleState(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	s.capMu.RLock()
	capSt := s.captureStatus
	s.capMu.RUnlock()

	writeJSON(w, http.StatusOK, AppStatePayload{
		Capture:         capSt,
		OfflineMode:     s.offlineMode,
		OfflineReason:   s.offlineReason,
		TrackerSnapshot: s.tracker.Snapshot(),
	})
}

func (s *LocalServer) handleSplit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req SplitRequest
	if err := decodeJSONBody(r.Body, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	items, _ := s.tracker.SelectedItems()
	res := ComputeSplit(items, req)
	writeJSON(w, http.StatusOK, res)
}

func (s *LocalServer) handleDemo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	s.tracker.LoadDemoChest()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "snapshot": s.tracker.Snapshot()})
}

func (s *LocalServer) handleClear(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	s.tracker.Clear()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "snapshot": s.tracker.Snapshot()})
}

func (s *LocalServer) handleSelectContainer(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		ID string `json:"id"`
	}
	if err := decodeJSONBody(r.Body, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	ok := s.tracker.SelectContainer(body.ID)
	writeJSON(w, http.StatusOK, map[string]any{"ok": ok, "snapshot": s.tracker.Snapshot()})
}

func (s *LocalServer) handleSelectContainers(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		IDs []string `json:"ids"`
	}
	if err := decodeJSONBody(r.Body, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	ok := s.tracker.SelectContainers(body.IDs)
	writeJSON(w, http.StatusOK, map[string]any{"ok": ok, "snapshot": s.tracker.Snapshot()})
}

func (s *LocalServer) handleItemPrice(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		ObjectID      int64 `json:"object_id"`
		UnitEstSilver int64 `json:"unit_est_silver"`
	}
	if err := decodeJSONBody(r.Body, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	ok := s.tracker.SetItemPriceOverride(body.ObjectID, body.UnitEstSilver)
	writeJSON(w, http.StatusOK, map[string]any{"ok": ok, "snapshot": s.tracker.Snapshot()})
}

func (s *LocalServer) handleOpcodes(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		writeJSON(w, http.StatusOK, s.tracker.Opcodes())
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var cfg OpcodeConfig
	if err := decodeJSONBody(r.Body, &cfg); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	s.tracker.SetOpcodes(cfg)
	merged := s.tracker.Opcodes()
	if s.opcodesPath != "" {
		_ = SaveOpcodeConfig(s.opcodesPath, merged)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "opcodes": merged})
}

func decodeJSONBody(r io.Reader, dst any) error {
	dec := json.NewDecoder(io.LimitReader(r, 1<<20))
	return dec.Decode(dst)
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
