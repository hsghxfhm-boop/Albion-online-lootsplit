//go:build windows

package lootsplit

import (
	"context"
	"encoding/binary"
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

	dltNull   = 0
	dltEn10mb = 1
	dltRaw    = 12
	dltRawAlt = 101
)

// NetInterface describes a capture-capable network adapter reported by Npcap.
type NetInterface struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Loopback    bool   `json:"loopback"`
	Up          bool   `json:"up"`
}

// CaptureStatus reports live Npcap initialization and interface status.
type CaptureStatus struct {
	NpcapAvailable   bool           `json:"npcap_available"`
	ActiveCapture    bool           `json:"active_capture"`
	Error            string         `json:"error,omitempty"`
	ActiveInterfaces []string       `json:"active_interfaces"`
	AllInterfaces    []NetInterface `json:"all_interfaces"`
}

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

func extractAlbionUDP(linkType int, frame []byte) ([]byte, bool) {
	var ipData []byte
	var etherType uint16

	switch linkType {
	case dltEn10mb:
		if len(frame) < 14 {
			return nil, false
		}
		etherType = binary.BigEndian.Uint16(frame[12:14])
		off := 14
		// Handle 802.1Q / QinQ VLAN tags
		for (etherType == 0x8100 || etherType == 0x88A8) && off+4 <= len(frame) {
			etherType = binary.BigEndian.Uint16(frame[off+2 : off+4])
			off += 4
		}
		ipData = frame[off:]
	case dltNull:
		if len(frame) < 4 {
			return nil, false
		}
		family := binary.LittleEndian.Uint32(frame[0:4])
		if family == 2 {
			etherType = 0x0800
		} else {
			etherType = 0x86DD
		}
		ipData = frame[4:]
	case dltRaw, dltRawAlt:
		if len(frame) < 1 {
			return nil, false
		}
		ver := frame[0] >> 4
		if ver == 4 {
			etherType = 0x0800
		} else if ver == 6 {
			etherType = 0x86DD
		} else {
			return nil, false
		}
		ipData = frame
	default:
		return nil, false
	}

	var transport []byte
	switch etherType {
	case 0x0800: // IPv4
		if len(ipData) < 20 {
			return nil, false
		}
		ihl := int(ipData[0]&0x0F) * 4
		if ihl < 20 || ihl > len(ipData) {
			return nil, false
		}
		if ipData[9] != 17 { // UDP
			return nil, false
		}
		totalLen := int(binary.BigEndian.Uint16(ipData[2:4]))
		if totalLen > ihl && totalLen <= len(ipData) {
			transport = ipData[ihl:totalLen]
		} else {
			transport = ipData[ihl:]
		}
	case 0x86DD: // IPv6
		if len(ipData) < 40 {
			return nil, false
		}
		if ipData[6] != 17 { // Next header UDP (no extension headers)
			return nil, false
		}
		transport = ipData[40:]
	default:
		return nil, false
	}

	if len(transport) < 8 {
		return nil, false
	}
	srcPort := binary.BigEndian.Uint16(transport[0:2])
	dstPort := binary.BigEndian.Uint16(transport[2:4])
	if srcPort != 5056 && dstPort != 5056 && srcPort != 5055 && dstPort != 5055 {
		return nil, false
	}
	udpLen := int(binary.BigEndian.Uint16(transport[4:6]))
	if udpLen < 8 || udpLen > len(transport) {
		return transport[8:], true
	}
	return transport[8:udpLen], true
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
