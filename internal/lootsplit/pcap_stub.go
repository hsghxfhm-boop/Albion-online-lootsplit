//go:build !windows && !linux && !darwin

package lootsplit

import (
	"context"
	"errors"
)

// ListInterfaces is implemented on Windows, Linux, and macOS.
func ListInterfaces() ([]NetInterface, error) {
	return nil, errors.New("live packet capture is supported on Windows, Linux, and macOS")
}

// CheckNpcapAvailable returns false on unsupported platforms.
func CheckNpcapAvailable() (bool, error) {
	return false, errors.New("live packet capture is supported on Windows, Linux, and macOS")
}

// StartCapture returns graceful status so tests and UI work in demo mode on unsupported platforms.
func StartCapture(_ context.Context, _ string, _ func([]byte)) (CaptureStatus, error) {
	err := errors.New("live packet capture is supported on Windows, Linux, and macOS")
	return CaptureStatus{NpcapAvailable: false, ActiveCapture: false, Error: err.Error()}, err
}
