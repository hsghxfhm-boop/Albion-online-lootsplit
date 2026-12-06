//go:build !windows

package lootsplit

import (
	"context"
	"errors"
)

// NetInterface describes a network adapter for non-Windows stubs.
type NetInterface struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Loopback    bool   `json:"loopback"`
	Up          bool   `json:"up"`
}

// CaptureStatus reports capture subsystem readiness.
type CaptureStatus struct {
	NpcapAvailable   bool           `json:"npcap_available"`
	ActiveCapture    bool           `json:"active_capture"`
	Error            string         `json:"error,omitempty"`
	ActiveInterfaces []string       `json:"active_interfaces"`
	AllInterfaces    []NetInterface `json:"all_interfaces"`
}

// ListInterfaces is only implemented on Windows Npcap targets.
func ListInterfaces() ([]NetInterface, error) {
	return nil, errors.New("live Npcap capture is supported on Windows only")
}

// CheckNpcapAvailable always returns false on non-Windows targets.
func CheckNpcapAvailable() (bool, error) {
	return false, errors.New("live Npcap capture is supported on Windows only")
}

// StartCapture returns graceful non-Windows status so tests and UI work in demo mode.
func StartCapture(_ context.Context, _ string, _ func([]byte)) (CaptureStatus, error) {
	err := errors.New("live Npcap capture is supported on Windows only")
	return CaptureStatus{NpcapAvailable: false, ActiveCapture: false, Error: err.Error()}, err
}
