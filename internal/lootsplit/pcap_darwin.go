//go:build darwin

package lootsplit

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"syscall"
	"unsafe"
)

const bpfHdrSize = int(unsafe.Sizeof(syscall.BpfHdr{}))

func openBPFDevice() (int, error) {
	var lastErr error
	for i := 0; i < 256; i++ {
		path := fmt.Sprintf("/dev/bpf%d", i)
		fd, err := syscall.Open(path, syscall.O_RDONLY, 0)
		if err == nil {
			return fd, nil
		}
		lastErr = err
		if err == syscall.EACCES || err == syscall.EPERM {
			return -1, fmt.Errorf("/dev/bpf erişim izni yok (%w) — sudo veya ChmodBPF gerekli", err)
		}
		if err == syscall.EBUSY {
			continue
		}
		if err == syscall.ENOENT {
			break
		}
	}
	if lastErr == nil {
		lastErr = errors.New("uygun /dev/bpf aygıtı bulunamadı")
	}
	return -1, lastErr
}

// ListInterfaces enumerates available macOS network interfaces.
func ListInterfaces() ([]NetInterface, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	out := make([]NetInterface, 0, len(ifaces))
	for _, nic := range ifaces {
		out = append(out, NetInterface{
			Name:        nic.Name,
			Description: nic.Name,
			Loopback:    (nic.Flags & net.FlagLoopback) != 0,
			Up:          (nic.Flags & net.FlagUp) != 0,
		})
	}
	return out, nil
}

// CheckNpcapAvailable verifies /dev/bpf read permissions on macOS.
func CheckNpcapAvailable() (bool, error) {
	fd, err := openBPFDevice()
	if err != nil {
		return false, err
	}
	_ = syscall.Close(fd)
	return true, nil
}

// StartCapture opens native macOS /dev/bpf listeners for Albion UDP 5055/5056 traffic.
func StartCapture(ctx context.Context, ifaceName string, onUDPPayload func([]byte)) (CaptureStatus, error) {
	status := CaptureStatus{}
	ifaces, err := ListInterfaces()
	if err != nil {
		status.Error = err.Error()
		return status, err
	}
	status.AllInterfaces = ifaces

	var targets []NetInterface
	if strings.TrimSpace(ifaceName) != "" {
		for _, nic := range ifaces {
			if nic.Name == strings.TrimSpace(ifaceName) {
				targets = append(targets, nic)
			}
		}
		if len(targets) == 0 {
			targets = append(targets, NetInterface{Name: strings.TrimSpace(ifaceName), Description: strings.TrimSpace(ifaceName)})
		}
	} else {
		for _, nic := range ifaces {
			if nic.Up && !nic.Loopback {
				targets = append(targets, nic)
			}
		}
	}

	var lastErr string
	for _, nic := range targets {
		if err := spawnDarwinBPF(ctx, nic.Name, onUDPPayload); err != nil {
			lastErr = err.Error()
			continue
		}
		status.NpcapAvailable = true
		status.ActiveInterfaces = append(status.ActiveInterfaces, nic.Name)
	}

	status.ActiveCapture = len(status.ActiveInterfaces) > 0
	if !status.ActiveCapture {
		if lastErr == "" {
			lastErr = "aktif ağ adaptörü bulunamadı"
		}
		status.Error = lastErr
		return status, errors.New(lastErr)
	}
	return status, nil
}

func spawnDarwinBPF(ctx context.Context, ifaceName string, onUDPPayload func([]byte)) error {
	fd, err := openBPFDevice()
	if err != nil {
		return err
	}

	if err := syscall.SetBpfInterface(fd, ifaceName); err != nil {
		_ = syscall.Close(fd)
		return fmt.Errorf("%s: %w", ifaceName, err)
	}
	_ = syscall.SetBpfImmediate(fd, 1)
	_ = syscall.SetBpfTimeout(fd, &syscall.Timeval{Sec: 0, Usec: 200_000})

	bufLen, err := syscall.BpfBuflen(fd)
	if err != nil || bufLen <= 0 {
		bufLen = 65536
	}
	dlt, err := syscall.BpfDatalink(fd)
	if err != nil {
		dlt = dltEn10mb
	}

	go func() {
		defer syscall.Close(fd)
		buf := make([]byte, bufLen)
		for {
			select {
			case <-ctx.Done():
				return
			default:
			}

			n, err := syscall.Read(fd, buf)
			if err != nil {
				if err == syscall.EINTR || err == syscall.EAGAIN {
					continue
				}
				return
			}
			if n <= 0 {
				continue
			}

			off := 0
			for off+bpfHdrSize <= n {
				hdr := (*syscall.BpfHdr)(unsafe.Pointer(&buf[off]))
				hdrLen := int(hdr.Hdrlen)
				capLen := int(hdr.Caplen)
				if hdrLen <= 0 || off+hdrLen+capLen > n {
					break
				}
				frame := buf[off+hdrLen : off+hdrLen+capLen]
				if udpPayload, ok := extractAlbionUDP(dlt, frame); ok && len(udpPayload) > 0 {
					pktCopy := make([]byte, len(udpPayload))
					copy(pktCopy, udpPayload)
					onUDPPayload(pktCopy)
				}
				step := (hdrLen + capLen + 3) &^ 3
				if step <= 0 {
					break
				}
				off += step
			}
		}
	}()
	return nil
}
