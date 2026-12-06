//go:build !windows

package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
)

func initConsole(title string) bool {
	fi, err := os.Stdout.Stat()
	if err != nil || (fi.Mode()&os.ModeCharDevice) == 0 {
		return false
	}
	if os.Getenv("TERM") == "" || os.Getenv("TERM") == "dumb" {
		return false
	}
	fmt.Printf("\x1b]0;%s\x07", title)
	return true
}

func detectSystemLang() string {
	for _, key := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		val := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
		if strings.HasPrefix(val, "tr") {
			return "tr"
		}
	}
	return "en"
}

func copyToClipboard(text string) error {
	candidates := [][]string{
		{"pbcopy"},
		{"wl-copy"},
		{"xclip", "-selection", "clipboard"},
		{"xsel", "--clipboard", "--input"},
	}
	for _, args := range candidates {
		path, err := exec.LookPath(args[0])
		if err != nil {
			continue
		}
		cmd := exec.Command(path, args[1:]...)
		cmd.Stdin = strings.NewReader(text)
		if err := cmd.Run(); err == nil {
			return nil
		}
	}
	return errors.New("clipboard command not available")
}

func openBrowserPlatform(targetURL string) {
	if runtime.GOOS == "darwin" {
		_ = exec.Command("open", targetURL).Start()
		return
	}
	_ = exec.Command("xdg-open", targetURL).Start()
}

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
