package lootsplit

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// ActiveSessionInfo records the active session URLs of the running Lootsplit client
// so a second launch can reopen the existing browser tab instead of spawning a duplicate session.
type ActiveSessionInfo struct {
	PID       int    `json:"pid"`
	Mode      string `json:"mode"` // "online" or "offline"
	AdminURL  string `json:"admin_url,omitempty"`
	ViewerURL string `json:"viewer_url,omitempty"`
	LocalURL  string `json:"local_url,omitempty"`
	CreatedAt string `json:"created_at"`
}

func activeSessionFilePath() string {
	if custom := os.Getenv("AEGIS_ACTIVE_SESSION_FILE"); custom != "" {
		return custom
	}
	if cacheDir, err := os.UserCacheDir(); err == nil && cacheDir != "" {
		return filepath.Join(cacheDir, "aegis-lootsplit", "active.json")
	}
	return filepath.Join(os.TempDir(), "aegis-lootsplit-active.json")
}

// ActiveSessionInfoPath returns the path used to persist the active session metadata.
func ActiveSessionInfoPath() string {
	return activeSessionFilePath()
}

// WriteActiveSessionInfo persists active session details to a user-scoped cache directory.
func WriteActiveSessionInfo(info ActiveSessionInfo) error {
	return writeActiveSessionInfoTo(activeSessionFilePath(), info)
}

func writeActiveSessionInfoTo(path string, info ActiveSessionInfo) error {
	raw, err := json.MarshalIndent(info, "", "  ")
	if err != nil {
		return err
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	return os.WriteFile(path, raw, 0o600)
}

// ReadActiveSessionInfo reads the currently active session info if available.
func ReadActiveSessionInfo() (ActiveSessionInfo, error) {
	return readActiveSessionInfoFrom(activeSessionFilePath())
}

func readActiveSessionInfoFrom(path string) (ActiveSessionInfo, error) {
	var info ActiveSessionInfo
	raw, err := os.ReadFile(path)
	if err != nil {
		return info, err
	}
	if err := json.Unmarshal(raw, &info); err != nil {
		return info, err
	}
	return info, nil
}

// ClearActiveSessionInfo removes the active session metadata file on clean shutdown.
func ClearActiveSessionInfo() {
	_ = os.Remove(activeSessionFilePath())
}
