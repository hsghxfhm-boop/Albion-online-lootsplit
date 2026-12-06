//go:build windows

package lootsplit

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

const (
	pcapErrBufSize = 256
	pcapSnapLen    = 65535
	pcapReadMs     = 200
	pcapIfLoopback = 0x00000001
	pcapIfUp       = 0x00000002
)

// Windows LLP64 (x64): C `long` is 32-bit, so pcap_pkthdr is 16 bytes (NOT 24).
type pcapPktHdr struct {
	TvSec  int32
	TvUsec int32
	CapLen uint32
	Len    uint32
}

type bpfProgram struct {
	Len   uint32
	_pad  uint32
	Insns uintptr
}

type pcapIf struct {
	Next        *pcapIf
	Name        *byte
	Description *byte
	Addresses   uintptr
	Flags       uint32
	_pad        uint32
}

var (
	wpcapMu          sync.Mutex
	wpcapLoaded      bool
	wpcapDLL         *syscall.LazyDLL
	procFindAllDevs  *syscall.LazyProc
	procFreeAllDevs  *syscall.LazyProc
	procOpenLive     *syscall.LazyProc
	procClose        *syscall.LazyProc
	procDatalink     *syscall.LazyProc
	procCompile      *syscall.LazyProc
	procSetFilter    *syscall.LazyProc
	procFreeCode     *syscall.LazyProc
	procNextEx       *syscall.LazyProc
)

func initWpcap() error {
	wpcapMu.Lock()
	defer wpcapMu.Unlock()

	if wpcapLoaded {
		return nil
	}

	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	setDllDir := kernel32.NewProc("SetDllDirectoryW")
	npcapDirPtr, err := syscall.UTF16PtrFromString(`C:\Windows\System32\Npcap`)
	if err == nil && setDllDir.Find() == nil {
		_, _, _ = setDllDir.Call(uintptr(unsafe.Pointer(npcapDirPtr)))
	}

	dll := syscall.NewLazyDLL("wpcap.dll")
	if err := dll.Load(); err != nil {
		return fmt.Errorf("Npcap (wpcap.dll) yüklenemedi: %w", err)
	}

	wpcapDLL = dll
	procFindAllDevs = wpcapDLL.NewProc("pcap_findalldevs")
	procFreeAllDevs = wpcapDLL.NewProc("pcap_freealldevs")
	procOpenLive = wpcapDLL.NewProc("pcap_open_live")
	procClose = wpcapDLL.NewProc("pcap_close")
	procDatalink = wpcapDLL.NewProc("pcap_datalink")
	procCompile = wpcapDLL.NewProc("pcap_compile")
	procSetFilter = wpcapDLL.NewProc("pcap_setfilter")
	procFreeCode = wpcapDLL.NewProc("pcap_freecode")
	procNextEx = wpcapDLL.NewProc("pcap_next_ex")
	wpcapLoaded = true
	return nil
}

// CheckNpcapAvailable verifies whether Npcap (wpcap.dll) is installed and can enumerate adapters.
// Unlike sync.Once, failed attempts are not cached so users can install Npcap and retry in-place.
func CheckNpcapAvailable() (bool, error) {
	ifaces, err := ListInterfaces()
	if err != nil {
		return false, err
	}
	if len(ifaces) == 0 {
		return false, errors.New("Npcap yüklü ancak ağ adaptörü listelenemedi")
	}
	return true, nil
}

// ListInterfaces queries Npcap for available Windows capture adapters.
func ListInterfaces() ([]NetInterface, error) {
	if err := initWpcap(); err != nil {
		return nil, err
	}

	var alldevs *pcapIf
	errBuf := make([]byte, pcapErrBufSize)
	rc, _, _ := procFindAllDevs.Call(uintptr(unsafe.Pointer(&alldevs)), uintptr(unsafe.Pointer(&errBuf[0])))
	if int32(rc) != 0 {
		return nil, errors.New(cString(errBuf))
	}
	if alldevs != nil {
		defer procFreeAllDevs.Call(uintptr(unsafe.Pointer(alldevs)))
	}

	var out []NetInterface
	for cur := alldevs; cur != nil; cur = cur.Next {
		name := cPtrString(cur.Name)
		if name == "" {
			continue
		}
		desc := cPtrString(cur.Description)
		if desc == "" {
			desc = name
		}
		out = append(out, NetInterface{
			Name:        name,
			Description: desc,
			Loopback:    (cur.Flags & pcapIfLoopback) != 0,
			Up:          (cur.Flags & pcapIfUp) != 0,
		})
	}
	return out, nil
}

// StartCapture starts non-blocking Npcap listeners for Albion UDP 5055/5056 traffic on active adapters.
func StartCapture(ctx context.Context, ifaceName string, onUDPPayload func([]byte)) (CaptureStatus, error) {
	status := CaptureStatus{}
	ifaces, err := ListInterfaces()
	if err != nil {
		status.NpcapAvailable = false
		status.Error = err.Error()
		return status, err
	}
	status.NpcapAvailable = true
	status.AllInterfaces = ifaces

	var targets []NetInterface
	if ifaceName != "" {
		for _, nic := range ifaces {
			if nic.Name == ifaceName || strings.EqualFold(nic.Description, ifaceName) {
				targets = append(targets, nic)
			}
		}
		if len(targets) == 0 {
			targets = append(targets, NetInterface{Name: ifaceName, Description: ifaceName})
		}
	} else {
		for _, nic := range ifaces {
			if !nic.Loopback {
				targets = append(targets, nic)
			}
		}
		if len(targets) == 0 {
			targets = append(targets, ifaces...)
		}
	}

	var lastErr string
	for _, nic := range targets {
		if err := spawnInterfaceCapture(ctx, nic, onUDPPayload); err != nil {
			lastErr = err.Error()
			continue
		}
		status.ActiveInterfaces = append(status.ActiveInterfaces, nic.Description)
	}

	status.ActiveCapture = len(status.ActiveInterfaces) > 0
	if !status.ActiveCapture && lastErr != "" {
		status.Error = lastErr
	}
	return status, nil
}

func spawnInterfaceCapture(ctx context.Context, nic NetInterface, onUDPPayload func([]byte)) error {
	nameBytes := append([]byte(nic.Name), 0)
	errBuf := make([]byte, pcapErrBufSize)
	handle, _, _ := procOpenLive.Call(
		uintptr(unsafe.Pointer(&nameBytes[0])),
		uintptr(int32(pcapSnapLen)),
		uintptr(int32(1)),
		uintptr(int32(pcapReadMs)),
		uintptr(unsafe.Pointer(&errBuf[0])),
	)
	if handle == 0 {
		return fmt.Errorf("%s: %s", nic.Name, cString(errBuf))
	}

	linkTypeRaw, _, _ := procDatalink.Call(handle)
	linkType := int(int32(linkTypeRaw))

	filterBytes := append([]byte("udp and (port 5056 or port 5055)"), 0)
	var prog bpfProgram
	if rc, _, _ := procCompile.Call(
		handle,
		uintptr(unsafe.Pointer(&prog)),
		uintptr(unsafe.Pointer(&filterBytes[0])),
		uintptr(int32(1)),
		uintptr(uint32(0xFFFFFFFF)),
	); int32(rc) == 0 {
		_, _, _ = procSetFilter.Call(handle, uintptr(unsafe.Pointer(&prog)))
		_, _, _ = procFreeCode.Call(uintptr(unsafe.Pointer(&prog)))
	}

	go func() {
		defer procClose.Call(handle)
		for {
			select {
			case <-ctx.Done():
				return
			default:
			}

			var hdr *pcapPktHdr
			var dataPtr unsafe.Pointer
			rc, _, _ := procNextEx.Call(
				handle,
				uintptr(unsafe.Pointer(&hdr)),
				uintptr(unsafe.Pointer(&dataPtr)),
			)
			res := int32(rc)
			if res == 1 && hdr != nil && dataPtr != nil && hdr.CapLen > 0 && hdr.CapLen <= pcapSnapLen {
				raw := unsafe.Slice((*byte)(dataPtr), hdr.CapLen)
				if udpPayload, ok := extractAlbionUDP(linkType, raw); ok && len(udpPayload) > 0 {
					pktCopy := make([]byte, len(udpPayload))
					copy(pktCopy, udpPayload)
					onUDPPayload(pktCopy)
				}
			} else if res < 0 {
				return
			}
		}
	}()
	return nil
}

func cString(b []byte) string {
	for i, c := range b {
		if c == 0 {
			return string(b[:i])
		}
	}
	return string(b)
}

func cPtrString(p *byte) string {
	if p == nil {
		return ""
	}
	raw := unsafe.Slice(p, 1024)
	for i, b := range raw {
		if b == 0 {
			return string(raw[:i])
		}
	}
	return string(raw)
}
