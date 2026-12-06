package lootsplit

import "encoding/binary"

const (
	dltNull   = 0
	dltEn10mb = 1
	dltRaw    = 12
	dltRawAlt = 101
	dltLoop   = 108
)

// NetInterface describes a capture-capable network adapter.
type NetInterface struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Loopback    bool   `json:"loopback"`
	Up          bool   `json:"up"`
}

// CaptureStatus reports live packet capture initialization and interface status.
type CaptureStatus struct {
	NpcapAvailable   bool           `json:"npcap_available"`
	ActiveCapture    bool           `json:"active_capture"`
	Error            string         `json:"error,omitempty"`
	ActiveInterfaces []string       `json:"active_interfaces"`
	AllInterfaces    []NetInterface `json:"all_interfaces"`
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
	case dltNull, dltLoop:
		if len(frame) < 4 {
			return nil, false
		}
		family := binary.LittleEndian.Uint32(frame[0:4])
		if linkType == dltLoop {
			family = binary.BigEndian.Uint32(frame[0:4])
		}
		if family == 2 {
			etherType = 0x0800
		} else if family == 10 || family == 24 || family == 28 || family == 30 {
			etherType = 0x86DD
		} else {
			return nil, false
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
