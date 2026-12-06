//go:build windows

package main

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"unsafe"
)

const (
	stdOutputHandle              = ^uintptr(11 - 1) // -11
	enableVirtualTerminalProcess = 0x0004
)

// initConsole configures UTF-8 output, console title, and ANSI virtual terminal colors.
func initConsole(title string) bool {
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	setOutCP := kernel32.NewProc("SetConsoleOutputCP")
	setInCP := kernel32.NewProc("SetConsoleCP")
	setTitle := kernel32.NewProc("SetConsoleTitleW")
	getStd := kernel32.NewProc("GetStdHandle")
	getMode := kernel32.NewProc("GetConsoleMode")
	setMode := kernel32.NewProc("SetConsoleMode")

	_, _, _ = setOutCP.Call(65001)
	_, _, _ = setInCP.Call(65001)

	if titlePtr, err := syscall.UTF16PtrFromString(title); err == nil {
		_, _, _ = setTitle.Call(uintptr(unsafe.Pointer(titlePtr)))
	}

	hOut, _, _ := getStd.Call(stdOutputHandle)
	if hOut == 0 || hOut == ^uintptr(0) {
		return false
	}
	var mode uint32
	rc, _, _ := getMode.Call(hOut, uintptr(unsafe.Pointer(&mode)))
	if rc == 0 {
		return false
	}
	rc2, _, _ := setMode.Call(hOut, uintptr(mode|enableVirtualTerminalProcess))
	return rc2 != 0
}

// detectSystemLang inspects the Windows UI language and returns "tr" for Turkish, otherwise "en".
func detectSystemLang() string {
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	getLang := kernel32.NewProc("GetUserDefaultUILanguage")
	if getLang.Find() != nil {
		return "en"
	}
	langID, _, _ := getLang.Call()
	if (langID & 0x03FF) == 0x001F {
		return "tr"
	}
	return "en"
}

// copyToClipboard writes text using the built-in Windows clip utility.
func copyToClipboard(text string) error {
	cmd := exec.Command("clip")
	cmd.Stdin = strings.NewReader(text)
	return cmd.Run()
}

// openBrowserPlatform opens an already-sanitized HTTP(S) URL via cmd start so query strings (?admin=...) work reliably.
func openBrowserPlatform(targetURL string) {
	cmd := exec.Command("cmd")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CmdLine: `cmd /c start "" "` + targetURL + `"`,
	}
	_ = cmd.Start()
}

// startHotkeyReader reads single-letter commands from standard input (+ Enter).
func startHotkeyReader(ctx context.Context, onKey func(byte)) {
	go func() {
		scanner := bufio.NewScanner(os.Stdin)
		for scanner.Scan() {
			select {
			case <-ctx.Done():
				return
			default:
			}
			line := strings.TrimSpace(scanner.Text())
			if len(line) > 0 {
				onKey(line[0])
			}
		}
	}()
}
