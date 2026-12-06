package lootsplit

import (
	"net"
	"os"
	"strings"
)

const defaultSingleInstanceLockAddr = "127.0.0.1:47777"

// AcquireSingleInstance enforces a single running Lootsplit client using an OS-managed
// loopback TCP listener, requiring zero raw Win32 mutex syscalls and auto-releasing on exit.
func AcquireSingleInstance() (release func(), alreadyRunning bool, err error) {
	addr := strings.TrimSpace(os.Getenv("AEGIS_LOCK_ADDR"))
	if addr == "" {
		addr = defaultSingleInstanceLockAddr
	}
	ln, listenErr := net.Listen("tcp", addr)
	if listenErr != nil {
		return nil, true, nil
	}

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()

	return func() {
		_ = ln.Close()
	}, false, nil
}
