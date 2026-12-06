//go:build linux

package lootsplit

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"syscall"
)

func htons(v uint16) uint16 {
	return (v<<8)&0xff00 | (v>>8)&0x00ff
}

// ListInterfaces enumerates available Linux network interfaces.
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

// CheckNpcapAvailable verifies raw AF_PACKET capture permission on Linux.
func CheckNpcapAvailable() (bool, error) {
	fd, err := syscall.Socket(syscall.AF_PACKET, syscall.SOCK_RAW, int(htons(syscall.ETH_P_ALL)))
	if err != nil {
		return false, fmt.Errorf("AF_PACKET izni yok (%w) — sudo veya 'sudo setcap cap_net_raw+ep' gerekli", err)
	}
	_ = syscall.Close(fd)
	return true, nil
}

// StartCapture opens a native Linux AF_PACKET raw socket for Albion UDP 5055/5056 traffic.
func StartCapture(ctx context.Context, ifaceName string, onUDPPayload func([]byte)) (CaptureStatus, error) {
	status := CaptureStatus{}
	ifaces, err := ListInterfaces()
	if err != nil {
		status.Error = err.Error()
		return status, err
	}
	status.AllInterfaces = ifaces

	fd, err := syscall.Socket(syscall.AF_PACKET, syscall.SOCK_RAW, int(htons(syscall.ETH_P_ALL)))
	if err != nil {
		status.Error = fmt.Sprintf("AF_PACKET açılamadı (%v) — sudo veya cap_net_raw yetkisi gerekli", err)
		return status, errors.New(status.Error)
	}
	status.NpcapAvailable = true

	tv := syscall.Timeval{Sec: 0, Usec: 200_000}
	_ = syscall.SetsockoptTimeval(fd, syscall.SOL_SOCKET, syscall.SO_RCVTIMEO, &tv)

	if strings.TrimSpace(ifaceName) != "" {
		nic, err := net.InterfaceByName(strings.TrimSpace(ifaceName))
		if err != nil {
			_ = syscall.Close(fd)
			status.Error = fmt.Sprintf("Arayüz bulunamadı (%s): %v", ifaceName, err)
			return status, errors.New(status.Error)
		}
		sll := &syscall.SockaddrLinklayer{
			Protocol: htons(syscall.ETH_P_ALL),
			Ifindex:  nic.Index,
		}
		if err := syscall.Bind(fd, sll); err != nil {
			_ = syscall.Close(fd)
			status.Error = fmt.Sprintf("AF_PACKET bind hatası (%s): %v", nic.Name, err)
			return status, errors.New(status.Error)
		}
		status.ActiveInterfaces = []string{nic.Name}
	} else {
		for _, nic := range ifaces {
			if nic.Up && !nic.Loopback {
				status.ActiveInterfaces = append(status.ActiveInterfaces, nic.Name)
			}
		}
		if len(status.ActiveInterfaces) == 0 {
			status.ActiveInterfaces = []string{"all"}
		}
	}

	status.ActiveCapture = true
	go func() {
		defer syscall.Close(fd)
		buf := make([]byte, 65535)
		for {
			select {
			case <-ctx.Done():
				return
			default:
			}

			n, from, err := syscall.Recvfrom(fd, buf, 0)
			if err != nil {
				if err == syscall.EAGAIN || err == syscall.EWOULDBLOCK || err == syscall.EINTR {
					continue
				}
				return
			}
			if n <= 0 {
				continue
			}

			linkType := dltEn10mb
			if sll, ok := from.(*syscall.SockaddrLinklayer); ok {
				if sll.Hatype == syscall.ARPHRD_NONE || sll.Hatype == syscall.ARPHRD_TUNNEL || sll.Hatype == syscall.ARPHRD_TUNNEL6 {
					linkType = dltRaw
				}
			}

			if udpPayload, ok := extractAlbionUDP(linkType, buf[:n]); ok && len(udpPayload) > 0 {
				pktCopy := make([]byte, len(udpPayload))
				copy(pktCopy, udpPayload)
				onUDPPayload(pktCopy)
			}
		}
	}()

	return status, nil
}
