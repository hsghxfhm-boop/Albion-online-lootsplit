package lootsplit

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"reflect"
	"sync"
)

const (
	photonHeaderLen        = 12
	photonCmdHeaderLen     = 12
	photonFragmentHeaderLen = 20
	crcFieldLen            = 4

	maxPendingSegments    = 64
	maxSegmentTotalLength = 8 << 20 // 8 MiB safety cap
	maxCollectionElements = 100000

	photonCmdDisconnect           byte = 4
	photonCmdSendReliable         byte = 6
	photonCmdSendUnreliable       byte = 7
	photonCmdSendReliableFragment byte = 8

	photonFlagEncrypted  byte = 1
	photonFlagCrcEnabled byte = 0xCC

	photonMsgOpRequest     byte = 2
	photonMsgOpResponseAlt byte = 3
	photonMsgEventData     byte = 4
	photonMsgOpResponse    byte = 7
	photonMsgEncrypted     byte = 131
)

// Protocol18 (GpBinaryV18) type codes matching Albion Online's wire format.
const (
	p18Unknown          byte = 0
	p18Boolean          byte = 2
	p18Byte             byte = 3
	p18Short            byte = 4
	p18Float            byte = 5
	p18Double           byte = 6
	p18String           byte = 7
	p18Null             byte = 8
	p18CompressedInt    byte = 9
	p18CompressedLong   byte = 10
	p18Int1             byte = 11
	p18Int1Neg          byte = 12
	p18Int2             byte = 13
	p18Int2Neg          byte = 14
	p18Long1            byte = 15
	p18Long1Neg         byte = 16
	p18Long2            byte = 17
	p18Long2Neg         byte = 18
	p18Custom           byte = 19
	p18Dictionary       byte = 20
	p18Hashtable        byte = 21
	p18ObjectArray      byte = 23
	p18OperationRequest byte = 24
	p18OperationResp    byte = 25
	p18EventData        byte = 26
	p18BoolFalse        byte = 27
	p18BoolTrue         byte = 28
	p18ShortZero        byte = 29
	p18IntZero          byte = 30
	p18LongZero         byte = 31
	p18FloatZero        byte = 32
	p18DoubleZero       byte = 33
	p18ByteZero         byte = 34
	p18ArrayMask        byte = 0x40
	p18CustomSlimBase   byte = 0x80
)

// PhotonEvent represents a decoded Protocol18 Photon message.
// For EventData, AlbionCode comes from params[252]; for Requests/Responses, params[253].
type PhotonEvent struct {
	MsgType    byte
	WireCode   byte
	AlbionCode int
	Params     map[byte]any
}

type segmentedPackage struct {
	totalLength  int
	bytesWritten int
	seen         map[int]bool
	payload      []byte
}

// PhotonDecoder decodes coalesced UDP Photon Protocol18 packets and reassembles fragments.
type PhotonDecoder struct {
	mu              sync.Mutex
	pendingSegments map[int]*segmentedPackage
	segmentOrder    []int
	encryptedSeen   uint64
}

// NewPhotonDecoder creates a stateful Photon Protocol18 UDP decoder.
func NewPhotonDecoder() *PhotonDecoder {
	return &PhotonDecoder{
		pendingSegments: make(map[int]*segmentedPackage, 16),
	}
}

// EncryptedCount returns total encrypted Photon packets/messages observed and skipped.
func (d *PhotonDecoder) EncryptedCount() uint64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.encryptedSeen
}

// DecodeUDP parses a raw UDP payload containing one or more coalesced Photon Protocol18 packets.
// Never panics on malformed input.
func (d *PhotonDecoder) DecodeUDP(payload []byte) ([]PhotonEvent, error) {
	if len(payload) < photonHeaderLen {
		return nil, errors.New("packet shorter than photon header")
	}

	peerID, challenge, ok := getPacketIdentity(payload, 0)
	if !ok {
		return nil, errors.New("invalid photon header")
	}

	firstLen, isTerminalEncrypted, ok := getPacketLength(payload, 0)
	if !ok {
		return d.decodeSinglePacket(payload)
	}

	if isTerminalEncrypted || firstLen == len(payload) {
		return d.decodeSinglePacket(payload)
	}

	type packetRange struct{ offset, length int }
	ranges := []packetRange{{0, firstLen}}
	off := firstLen
	framingOK := true

	for off < len(payload) {
		if !matchesIdentity(payload, off, peerID, challenge) {
			framingOK = false
			break
		}
		length, isTerminal, valid := getPacketLength(payload, off)
		if !valid {
			framingOK = false
			break
		}
		ranges = append(ranges, packetRange{off, length})
		off += length
		if isTerminal {
			break
		}
	}

	var allEvents []PhotonEvent
	var firstErr error
	for _, r := range ranges {
		evs, err := d.decodeSinglePacket(payload[r.offset : r.offset+r.length])
		if len(evs) > 0 {
			allEvents = append(allEvents, evs...)
		}
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if !framingOK && firstErr == nil {
		firstErr = errors.New("partial coalesced udp packet framing")
	}
	return allEvents, firstErr
}

func getPacketIdentity(payload []byte, offset int) (peerID int16, challenge int32, ok bool) {
	if !pAvailable(payload, offset, photonHeaderLen) {
		return 0, 0, false
	}
	peerID = int16(binary.BigEndian.Uint16(payload[offset : offset+2]))
	challenge = int32(binary.BigEndian.Uint32(payload[offset+8 : offset+12]))
	return peerID, challenge, true
}

func matchesIdentity(payload []byte, offset int, expectedPeerID int16, expectedChallenge int32) bool {
	peerID, challenge, ok := getPacketIdentity(payload, offset)
	return ok && peerID == expectedPeerID && challenge == expectedChallenge
}

func getPacketLength(payload []byte, offset int) (length int, isTerminalEncrypted bool, ok bool) {
	if !pAvailable(payload, offset, photonHeaderLen) {
		return 0, false, false
	}
	flags := payload[offset+2]
	if flags == photonFlagEncrypted {
		return len(payload) - offset, true, true
	}

	headerLen := photonHeaderLen
	if flags == photonFlagCrcEnabled {
		headerLen += crcFieldLen
	}
	if !pAvailable(payload, offset, headerLen) {
		return 0, false, false
	}

	commandCount := int(payload[offset+3])
	if commandCount == 0 {
		return headerLen, false, true
	}

	cmdOffset := offset + headerLen
	for i := 0; i < commandCount; i++ {
		if !pAvailable(payload, cmdOffset, photonCmdHeaderLen) {
			return 0, false, false
		}
		cmdLen := int(binary.BigEndian.Uint32(payload[cmdOffset+4 : cmdOffset+8]))
		if cmdLen < photonCmdHeaderLen || !pAvailable(payload, cmdOffset, cmdLen) {
			return 0, false, false
		}
		cmdOffset += cmdLen
	}

	length = cmdOffset - offset
	if length < headerLen {
		return 0, false, false
	}
	return length, false, true
}

func CalculatePhotonCRC(data []byte) uint32 {
	const poly = uint32(3988292384)
	result := uint32(0xFFFFFFFF)
	for _, b := range data {
		result ^= uint32(b)
		for j := 0; j < 8; j++ {
			if result&1 != 0 {
				result = (result >> 1) ^ poly
			} else {
				result >>= 1
			}
		}
	}
	return result
}

func (d *PhotonDecoder) decodeSinglePacket(payload []byte) ([]PhotonEvent, error) {
	if len(payload) < photonHeaderLen {
		return nil, errors.New("packet shorter than photon header")
	}

	flags := payload[2]
	commandCount := int(payload[3])
	offset := photonHeaderLen

	if flags == photonFlagEncrypted {
		d.mu.Lock()
		d.encryptedSeen++
		d.mu.Unlock()
		return nil, nil
	}

	if flags == photonFlagCrcEnabled {
		if !pAvailable(payload, offset, crcFieldLen) {
			return nil, errors.New("truncated CRC header")
		}
		crc := binary.BigEndian.Uint32(payload[offset : offset+crcFieldLen])
		offset += crcFieldLen

		crcPayload := append([]byte(nil), payload...)
		for i := photonHeaderLen; i < photonHeaderLen+crcFieldLen; i++ {
			crcPayload[i] = 0
		}
		if crc != CalculatePhotonCRC(crcPayload) {
			return nil, errors.New("photon CRC32 mismatch")
		}
	}

	var events []PhotonEvent
	for i := 0; i < commandCount; i++ {
		if !pAvailable(payload, offset, photonCmdHeaderLen) {
			return events, fmt.Errorf("truncated command header at %d", i)
		}
		cmdType := payload[offset]
		totalCmdLen := int(binary.BigEndian.Uint32(payload[offset+4 : offset+8]))
		if totalCmdLen < photonCmdHeaderLen || !pAvailable(payload, offset, totalCmdLen) {
			return events, fmt.Errorf("invalid command length %d at %d", totalCmdLen, i)
		}
		cmdBody := payload[offset+photonCmdHeaderLen : offset+totalCmdLen]
		offset += totalCmdLen

		switch cmdType {
		case photonCmdDisconnect:
			// Ignore disconnect command
		case photonCmdSendUnreliable:
			if len(cmdBody) > 4 {
				if ev, ok := d.handleReliablePayload(cmdBody[4:]); ok {
					events = append(events, ev)
				}
			}
		case photonCmdSendReliable:
			if ev, ok := d.handleReliablePayload(cmdBody); ok {
				events = append(events, ev)
			}
		case photonCmdSendReliableFragment:
			if full, ready := d.handleFragment(cmdBody); ready {
				if ev, ok := d.handleReliablePayload(full); ok {
					events = append(events, ev)
				}
			}
		}
	}
	return events, nil
}

func (d *PhotonDecoder) handleFragment(src []byte) ([]byte, bool) {
	if len(src) < photonFragmentHeaderLen {
		return nil, false
	}
	startSeq := int(int32(binary.BigEndian.Uint32(src[0:4])))
	fragCount := int(int32(binary.BigEndian.Uint32(src[4:8])))
	fragNum := int(int32(binary.BigEndian.Uint32(src[8:12])))
	totalLen := int(int32(binary.BigEndian.Uint32(src[12:16])))
	fragOffset := int(int32(binary.BigEndian.Uint32(src[16:20])))
	fragBody := src[photonFragmentHeaderLen:]

	if totalLen <= 0 || totalLen > maxSegmentTotalLength || fragOffset < 0 || len(fragBody) == 0 {
		return nil, false
	}
	if fragOffset+len(fragBody) > totalLen {
		return nil, false
	}
	if fragCount <= 0 || fragCount > 512 || fragNum < 0 || fragNum >= fragCount {
		return nil, false
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	seg, ok := d.pendingSegments[startSeq]
	if !ok || seg.totalLength != totalLen {
		if !ok && len(d.pendingSegments) >= maxPendingSegments {
			d.evictOldestSegmentLocked()
		}
		seg = &segmentedPackage{
			totalLength: totalLen,
			seen:        make(map[int]bool, fragCount),
			payload:     make([]byte, totalLen),
		}
		d.pendingSegments[startSeq] = seg
		d.segmentOrder = append(d.segmentOrder, startSeq)
	}

	if !seg.seen[fragNum] {
		copy(seg.payload[fragOffset:fragOffset+len(fragBody)], fragBody)
		seg.seen[fragNum] = true
		seg.bytesWritten += len(fragBody)
	}

	if seg.bytesWritten >= seg.totalLength {
		delete(d.pendingSegments, startSeq)
		return seg.payload, true
	}
	return nil, false
}

func (d *PhotonDecoder) evictOldestSegmentLocked() {
	for len(d.segmentOrder) > 0 {
		oldest := d.segmentOrder[0]
		d.segmentOrder = d.segmentOrder[1:]
		if _, exists := d.pendingSegments[oldest]; exists {
			delete(d.pendingSegments, oldest)
			return
		}
	}
}

func (d *PhotonDecoder) handleReliablePayload(src []byte) (PhotonEvent, bool) {
	if len(src) < 3 {
		return PhotonEvent{}, false
	}
	// src[0] is signal byte (e.g. 0xF3), src[1] is message type
	msgType := src[1] & 0x7F
	if src[1] == photonMsgEncrypted || msgType == (photonMsgEncrypted&0x7F) {
		d.mu.Lock()
		d.encryptedSeen++
		d.mu.Unlock()
		return PhotonEvent{}, false
	}
	data := src[2:]

	switch msgType {
	case photonMsgOpRequest:
		if len(data) < 1 {
			return PhotonEvent{}, false
		}
		opCode := data[0]
		params := deserializeP18ParameterTable(data[1:])
		return PhotonEvent{
			MsgType:    msgType,
			WireCode:   opCode,
			AlbionCode: extractAlbionCode(params, 253),
			Params:     params,
		}, true

	case photonMsgOpResponse, photonMsgOpResponseAlt:
		if len(data) < 3 {
			return PhotonEvent{}, false
		}
		opCode := data[0]
		buf := bytes.NewBuffer(data[3:]) // skip opCode(1) + LE returnCode(2)
		if buf.Len() > 0 {
			tc, _ := buf.ReadByte()
			val := p18Deserialize(buf, tc, &p18DecodeState{}, 0)
			if arr, ok := val.([]string); ok {
				return PhotonEvent{
					MsgType:    photonMsgOpResponse,
					WireCode:   opCode,
					AlbionCode: -1,
					Params:     map[byte]any{0: arr},
				}, true
			}
		}
		params := p18ReadParameterTable(buf, &p18DecodeState{}, 0)
		return PhotonEvent{
			MsgType:    photonMsgOpResponse,
			WireCode:   opCode,
			AlbionCode: extractAlbionCode(params, 253),
			Params:     params,
		}, true

	case photonMsgEventData:
		if len(data) < 1 {
			return PhotonEvent{}, false
		}
		code := data[0]
		params := deserializeP18ParameterTable(data[1:])
		return PhotonEvent{
			MsgType:    msgType,
			WireCode:   code,
			AlbionCode: extractAlbionCode(params, 252),
			Params:     params,
		}, true

	default:
		return PhotonEvent{}, false
	}
}

func extractAlbionCode(params map[byte]any, key byte) int {
	if params == nil {
		return -1
	}
	if raw, ok := params[key]; ok {
		if v, okInt := AnyToInt(raw); okInt {
			return v
		}
	}
	return -1
}

func pAvailable(src []byte, offset, count int) bool {
	return count >= 0 && offset >= 0 && len(src)-offset >= count
}

const (
	maxP18Depth    = 16
	maxP18Elements = 50000
)

type p18DecodeState struct {
	elements int
}

func (s *p18DecodeState) next(depth int) bool {
	if s == nil || depth > maxP18Depth {
		return false
	}
	s.elements++
	return s.elements <= maxP18Elements
}

func deserializeP18ParameterTable(data []byte) map[byte]any {
	return p18ReadParameterTable(bytes.NewBuffer(data), &p18DecodeState{}, 0)
}

func p18ReadParameterTable(buf *bytes.Buffer, state *p18DecodeState, depth int) map[byte]any {
	if !state.next(depth) {
		return nil
	}
	count := int(p18ReadCount(buf))
	if count <= 0 || count > buf.Len()/2 || count > maxCollectionElements {
		return nil
	}
	params := make(map[byte]any, count)
	for i := 0; i < count && buf.Len() > 0; i++ {
		if state.elements >= maxP18Elements {
			break
		}
		key, err := buf.ReadByte()
		if err != nil {
			break
		}
		tc, err := buf.ReadByte()
		if err != nil {
			break
		}
		params[key] = p18Deserialize(buf, tc, state, depth+1)
	}
	return params
}

func p18Deserialize(buf *bytes.Buffer, tc byte, state *p18DecodeState, depth int) any {
	if !state.next(depth) {
		return nil
	}
	if tc >= p18CustomSlimBase {
		return p18DeserializeCustom(buf, tc)
	}
	switch tc {
	case p18Unknown, p18Null:
		return nil
	case p18Boolean:
		b, _ := buf.ReadByte()
		return b != 0
	case p18Byte:
		b, _ := buf.ReadByte()
		return b
	case p18Short:
		return p18ReadInt16(buf)
	case p18Float:
		return p18ReadFloat32(buf)
	case p18Double:
		return p18ReadFloat64(buf)
	case p18String:
		return p18ReadString(buf)
	case p18CompressedInt:
		return p18ReadCompressedInt32(buf)
	case p18CompressedLong:
		return p18ReadCompressedInt64(buf)
	case p18Int1:
		b, _ := buf.ReadByte()
		return int32(b)
	case p18Int1Neg:
		b, _ := buf.ReadByte()
		return -int32(b)
	case p18Int2:
		return int32(p18ReadUint16(buf))
	case p18Int2Neg:
		return -int32(p18ReadUint16(buf))
	case p18Long1:
		b, _ := buf.ReadByte()
		return int64(b)
	case p18Long1Neg:
		b, _ := buf.ReadByte()
		return -int64(b)
	case p18Long2:
		return int64(p18ReadUint16(buf))
	case p18Long2Neg:
		return -int64(p18ReadUint16(buf))
	case p18Custom:
		return p18DeserializeCustom(buf, 0)
	case p18Dictionary, p18Hashtable:
		return p18DeserializeDictionary(buf, state, depth+1)
	case p18ObjectArray:
		return p18DeserializeObjectArray(buf, state, depth+1)
	case p18OperationRequest:
		opCode, _ := buf.ReadByte()
		return map[string]any{"operationCode": opCode, "parameters": p18ReadParameterTable(buf, state, depth+1)}
	case p18OperationResp:
		if buf.Len() < 3 {
			return nil
		}
		opCode, _ := buf.ReadByte()
		retCode := p18ReadInt16(buf)
		debugMsg := ""
		if buf.Len() > 0 {
			dtc, _ := buf.ReadByte()
			if s, ok := p18Deserialize(buf, dtc, state, depth+1).(string); ok {
				debugMsg = s
			}
		}
		return map[string]any{
			"operationCode": opCode,
			"returnCode":    retCode,
			"debugMessage":  debugMsg,
			"parameters":    p18ReadParameterTable(buf, state, depth+1),
		}
	case p18EventData:
		code, _ := buf.ReadByte()
		return map[string]any{"code": code, "parameters": p18ReadParameterTable(buf, state, depth+1)}
	case p18BoolFalse:
		return false
	case p18BoolTrue:
		return true
	case p18ShortZero:
		return int16(0)
	case p18IntZero:
		return int32(0)
	case p18LongZero:
		return int64(0)
	case p18FloatZero:
		return float32(0)
	case p18DoubleZero:
		return float64(0)
	case p18ByteZero:
		return byte(0)
	case p18ArrayMask:
		return p18DeserializeNestedArray(buf, state, depth+1)
	default:
		if tc&p18ArrayMask == p18ArrayMask {
			return p18DeserializeTypedArray(buf, tc&^p18ArrayMask, state, depth+1)
		}
		return nil
	}
}

func p18DeserializeTypedArray(buf *bytes.Buffer, elemType byte, state *p18DecodeState, depth int) any {
	if !state.next(depth) {
		return nil
	}
	size := int(p18ReadCount(buf))
	if size < 0 || size > maxCollectionElements {
		return nil
	}
	switch elemType {
	case p18Boolean:
		packedBytes := (size + 7) / 8
		if packedBytes > buf.Len() {
			return nil
		}
		packed := make([]byte, packedBytes)
		buf.Read(packed)
		res := make([]bool, size)
		for i := 0; i < size; i++ {
			res[i] = (packed[i/8] & (1 << uint(i%8))) != 0
		}
		return res
	case p18Byte:
		if size > buf.Len() {
			return nil
		}
		data := make([]byte, size)
		buf.Read(data)
		return data
	case p18Short:
		if size*2 > buf.Len() {
			return nil
		}
		res := make([]int16, size)
		for i := range res {
			res[i] = p18ReadInt16(buf)
		}
		return res
	case p18Float:
		if size*4 > buf.Len() {
			return nil
		}
		res := make([]float32, size)
		for i := range res {
			res[i] = p18ReadFloat32(buf)
		}
		return res
	case p18Double:
		if size*8 > buf.Len() {
			return nil
		}
		res := make([]float64, size)
		for i := range res {
			res[i] = p18ReadFloat64(buf)
		}
		return res
	case p18String:
		if size > buf.Len() {
			return nil
		}
		res := make([]string, size)
		for i := range res {
			if buf.Len() == 0 {
				break
			}
			res[i] = p18ReadString(buf)
		}
		return res
	case p18Custom:
		customID, err := buf.ReadByte()
		if err != nil || size > buf.Len() {
			return nil
		}
		res := make([]any, size)
		for i := range res {
			res[i] = p18DeserializeCustomPayload(buf, customID, false)
		}
		return res
	case p18Dictionary, p18Hashtable:
		if size > buf.Len() {
			return nil
		}
		res := make([]any, size)
		for i := range res {
			if buf.Len() == 0 || state.elements >= maxP18Elements {
				break
			}
			res[i] = p18DeserializeDictionary(buf, state, depth+1)
		}
		return res
	case p18CompressedInt:
		if size > buf.Len() {
			return nil
		}
		res := make([]int32, size)
		for i := range res {
			res[i] = p18ReadCompressedInt32(buf)
		}
		return res
	case p18CompressedLong:
		if size > buf.Len() {
			return nil
		}
		res := make([]int64, size)
		for i := range res {
			res[i] = p18ReadCompressedInt64(buf)
		}
		return res
	default:
		if !isZeroSizeP18Type(elemType) && size > buf.Len() {
			return nil
		}
		if state.elements+size > maxP18Elements {
			return nil
		}
		res := make([]any, size)
		for i := range res {
			res[i] = p18Deserialize(buf, elemType, state, depth+1)
		}
		return res
	}
}

func isZeroSizeP18Type(tc byte) bool {
	switch tc {
	case p18Unknown, p18Null, p18BoolFalse, p18BoolTrue,
		p18ShortZero, p18IntZero, p18LongZero, p18FloatZero, p18DoubleZero, p18ByteZero:
		return true
	default:
		return false
	}
}

func p18DeserializeNestedArray(buf *bytes.Buffer, state *p18DecodeState, depth int) any {
	if !state.next(depth) {
		return nil
	}
	size := int(p18ReadCount(buf))
	tc, err := buf.ReadByte()
	if err != nil || size < 0 || size > maxCollectionElements {
		return nil
	}
	if !isZeroSizeP18Type(tc) && size > buf.Len() {
		return nil
	}
	if state.elements+size > maxP18Elements {
		return nil
	}
	res := make([]any, size)
	for i := range res {
		res[i] = p18Deserialize(buf, tc, state, depth+1)
	}
	return res
}

func p18DeserializeObjectArray(buf *bytes.Buffer, state *p18DecodeState, depth int) any {
	if !state.next(depth) {
		return nil
	}
	size := int(p18ReadCount(buf))
	if size < 0 || size > buf.Len() || size > maxCollectionElements {
		return nil
	}
	if state.elements+size > maxP18Elements {
		return nil
	}
	res := make([]any, size)
	for i := range res {
		tc, err := buf.ReadByte()
		if err != nil {
			break
		}
		res[i] = p18Deserialize(buf, tc, state, depth+1)
	}
	return res
}

func p18DeserializeDictionary(buf *bytes.Buffer, state *p18DecodeState, depth int) map[any]any {
	if !state.next(depth) {
		return nil
	}
	keyTC, err1 := buf.ReadByte()
	valTC, err2 := buf.ReadByte()
	if err1 != nil || err2 != nil {
		return nil
	}
	count := int(p18ReadCount(buf))
	if count < 0 || count > maxCollectionElements || count > buf.Len()+1 {
		return nil
	}
	out := make(map[any]any, min(count, 256))
	for i := 0; i < count && buf.Len() > 0; i++ {
		if state.elements >= maxP18Elements {
			break
		}
		kt := keyTC
		if kt == 0 {
			kt, _ = buf.ReadByte()
		}
		vt := valTC
		if vt == 0 {
			vt, _ = buf.ReadByte()
		}
		key := p18Deserialize(buf, kt, state, depth+1)
		val := p18Deserialize(buf, vt, state, depth+1)
		if key == nil || reflect.TypeOf(key).Comparable() {
			out[key] = val
		} else {
			out[fmt.Sprintf("UNHASHABLE_%d_%T", i, key)] = val
		}
	}
	return out
}

func p18DeserializeCustom(buf *bytes.Buffer, gpType byte) any {
	var customID byte
	isSlim := gpType >= p18CustomSlimBase
	if isSlim {
		customID = gpType & 0x7F
	} else {
		customID, _ = buf.ReadByte()
	}
	return p18DeserializeCustomPayload(buf, customID, isSlim)
}

func p18DeserializeCustomPayload(buf *bytes.Buffer, customID byte, isSlim bool) any {
	size := int(p18ReadCount(buf))
	if size < 0 || size > buf.Len() {
		if isSlim {
			data := make([]byte, buf.Len())
			buf.Read(data)
			return map[string]any{"type": customID, "data": data}
		}
		return nil
	}
	data := make([]byte, size)
	buf.Read(data)
	return map[string]any{"type": customID, "data": data}
}

func p18ReadInt16(buf *bytes.Buffer) int16 {
	var v int16
	_ = binary.Read(buf, binary.LittleEndian, &v)
	return v
}

func p18ReadUint16(buf *bytes.Buffer) uint16 {
	var v uint16
	_ = binary.Read(buf, binary.LittleEndian, &v)
	return v
}

func p18ReadFloat32(buf *bytes.Buffer) float32 {
	var bits uint32
	_ = binary.Read(buf, binary.LittleEndian, &bits)
	return math.Float32frombits(bits)
}

func p18ReadFloat64(buf *bytes.Buffer) float64 {
	var bits uint64
	_ = binary.Read(buf, binary.LittleEndian, &bits)
	return math.Float64frombits(bits)
}

func p18ReadString(buf *bytes.Buffer) string {
	length := int(p18ReadCompressedUint32(buf))
	if length <= 0 || length > buf.Len() {
		return ""
	}
	b := make([]byte, length)
	buf.Read(b)
	return string(b)
}

func p18ReadCount(buf *bytes.Buffer) uint32 {
	return p18ReadCompressedUint32(buf)
}

func p18ReadCompressedUint32(buf *bytes.Buffer) uint32 {
	var value uint32
	var shift uint
	for {
		b, err := buf.ReadByte()
		if err != nil {
			return 0
		}
		value |= uint32(b&0x7F) << shift
		if b&0x80 == 0 {
			return value
		}
		shift += 7
		if shift >= 35 {
			return 0
		}
	}
}

func p18ReadCompressedUint64(buf *bytes.Buffer) uint64 {
	var value uint64
	var shift uint
	for {
		b, err := buf.ReadByte()
		if err != nil {
			return 0
		}
		value |= uint64(b&0x7F) << shift
		if b&0x80 == 0 {
			return value
		}
		shift += 7
		if shift >= 70 {
			return 0
		}
	}
}

func p18ReadCompressedInt32(buf *bytes.Buffer) int32 {
	v := p18ReadCompressedUint32(buf)
	return int32((v >> 1) ^ uint32(-(int32(v & 1))))
}

func p18ReadCompressedInt64(buf *bytes.Buffer) int64 {
	v := p18ReadCompressedUint64(buf)
	return int64((v >> 1) ^ uint64(-(int64(v & 1))))
}

// AnyToInt safely converts Photon numeric values to int.
func AnyToInt(v any) (int, bool) {
	switch x := v.(type) {
	case uint8:
		return int(x), true
	case int16:
		return int(x), true
	case uint16:
		return int(x), true
	case int32:
		return int(x), true
	case uint32:
		return int(x), true
	case int64:
		return int(x), true
	case int:
		return x, true
	default:
		return 0, false
	}
}

// AnyToInt64 safely converts Photon integer values to int64.
func AnyToInt64(v any) (int64, bool) {
	switch x := v.(type) {
	case uint8:
		return int64(x), true
	case int16:
		return int64(x), true
	case uint16:
		return int64(x), true
	case int32:
		return int64(x), true
	case uint32:
		return int64(x), true
	case int64:
		return x, true
	case int:
		return int64(x), true
	default:
		return 0, false
	}
}

// AnyToInt64Slice extracts container slot ObjectIds from int64[], int32[], short[], byte[], or []any slices.
func AnyToInt64Slice(v any) []int64 {
	switch arr := v.(type) {
	case []int64:
		out := make([]int64, len(arr))
		copy(out, arr)
		return out
	case []int32:
		out := make([]int64, len(arr))
		for i, x := range arr {
			out[i] = int64(x)
		}
		return out
	case []int16:
		out := make([]int64, len(arr))
		for i, x := range arr {
			out[i] = int64(x)
		}
		return out
	case []byte:
		out := make([]int64, len(arr))
		for i, x := range arr {
			out[i] = int64(x)
		}
		return out
	case []any:
		out := make([]int64, len(arr))
		for i, item := range arr {
			if n, ok := AnyToInt64(item); ok {
				out[i] = n
			}
		}
		return out
	default:
		return nil
	}
}
