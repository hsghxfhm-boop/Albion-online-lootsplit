package lootsplit

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

// --- Protocol18 test packet builders ---

func writeVarUint32(b *bytes.Buffer, v uint32) {
	for {
		if v&^uint32(0x7F) == 0 {
			b.WriteByte(byte(v))
			return
		}
		b.WriteByte(byte((v & 0x7F) | 0x80))
		v >>= 7
	}
}

func writeVarUint64(b *bytes.Buffer, v uint64) {
	for {
		if v&^uint64(0x7F) == 0 {
			b.WriteByte(byte(v))
			return
		}
		b.WriteByte(byte((v & 0x7F) | 0x80))
		v >>= 7
	}
}

func writeZigZag32(b *bytes.Buffer, v int32) {
	u := uint32((v << 1) ^ (v >> 31))
	writeVarUint32(b, u)
}

func writeZigZag64(b *bytes.Buffer, v int64) {
	u := uint64((v << 1) ^ (v >> 63))
	writeVarUint64(b, u)
}

func writeP18String(b *bytes.Buffer, s string) {
	writeVarUint32(b, uint32(len(s)))
	b.WriteString(s)
}

func encodeP18EventMsg(eventCode byte, paramWriter func(*bytes.Buffer)) []byte {
	var msg bytes.Buffer
	msg.WriteByte(0xF3)
	msg.WriteByte(photonMsgEventData)
	msg.WriteByte(eventCode)
	paramWriter(&msg)
	return msg.Bytes()
}

func wrapPhotonPacket(peerID int16, flags byte, challenge int32, cmds ...[]byte) []byte {
	var out bytes.Buffer
	_ = binary.Write(&out, binary.BigEndian, peerID)
	out.WriteByte(flags)
	out.WriteByte(byte(len(cmds)))
	_ = binary.Write(&out, binary.BigEndian, uint32(1000))
	_ = binary.Write(&out, binary.BigEndian, challenge)
	if flags == photonFlagCrcEnabled {
		out.Write([]byte{0, 0, 0, 0})
	}
	for _, c := range cmds {
		out.Write(c)
	}
	raw := out.Bytes()
	if flags == photonFlagCrcEnabled {
		crc := CalculatePhotonCRC(raw)
		binary.BigEndian.PutUint32(raw[12:16], crc)
	}
	return raw
}

func wrapReliableCmd(seq int32, body []byte) []byte {
	var out bytes.Buffer
	out.WriteByte(photonCmdSendReliable)
	out.WriteByte(0)
	out.WriteByte(0)
	out.WriteByte(0)
	_ = binary.Write(&out, binary.BigEndian, int32(photonCmdHeaderLen+len(body)))
	_ = binary.Write(&out, binary.BigEndian, seq)
	out.Write(body)
	return out.Bytes()
}

func wrapFragmentCmd(seq, startSeq, fragCount, fragNum, totalLen, fragOffset int32, chunk []byte) []byte {
	var out bytes.Buffer
	out.WriteByte(photonCmdSendReliableFragment)
	out.WriteByte(0)
	out.WriteByte(0)
	out.WriteByte(0)
	_ = binary.Write(&out, binary.BigEndian, int32(photonCmdHeaderLen+photonFragmentHeaderLen+len(chunk)))
	_ = binary.Write(&out, binary.BigEndian, seq)
	_ = binary.Write(&out, binary.BigEndian, startSeq)
	_ = binary.Write(&out, binary.BigEndian, fragCount)
	_ = binary.Write(&out, binary.BigEndian, fragNum)
	_ = binary.Write(&out, binary.BigEndian, totalLen)
	_ = binary.Write(&out, binary.BigEndian, fragOffset)
	out.Write(chunk)
	return out.Bytes()
}

// --- Tests ---

func TestCatalogAndTierParsing(t *testing.T) {
	cat, err := LoadEmbeddedCatalog()
	if err != nil {
		t.Fatalf("LoadEmbeddedCatalog error: %v", err)
	}
	if cat.Count() <= 8000 {
		t.Fatalf("expected > 8000 items, got %d", cat.Count())
	}
	tier, ench := ParseTierEnchant("T8_ARMOR_PLATE_SET3@3")
	if tier != 8 || ench != 3 {
		t.Fatalf("unexpected tier/enchant: got T%d.%d", tier, ench)
	}
	tier2, ench2 := ParseTierEnchant("T6_MOUNT_HORSE_LEVEL2")
	if tier2 != 6 || ench2 != 2 {
		t.Fatalf("unexpected level tier/enchant: got T%d.%d", tier2, ench2)
	}
	url := RenderIconURL("T8_ARMOR_PLATE_SET3@3", 4)
	if !strings.Contains(url, "T8_ARMOR_PLATE_SET3@3.png") || !strings.Contains(url, "quality=4") {
		t.Fatalf("unexpected RenderIconURL: %s", url)
	}
}

func TestProtocol18DecodeCoalescedCRCFragmentsAndMalformed(t *testing.T) {
	dec := NewPhotonDecoder()

	// Build a Protocol18 NewEquipmentItem (code 30) EventData
	equipMsg := encodeP18EventMsg(1, func(b *bytes.Buffer) {
		writeVarUint32(b, 8) // 8 params
		// 0: ObjectId (CompressedLong) = 5001
		b.WriteByte(0)
		b.WriteByte(p18CompressedLong)
		writeZigZag64(b, 5001)
		// 1: ItemIndex (Int2) = 2048
		b.WriteByte(1)
		b.WriteByte(p18Int2)
		_ = binary.Write(b, binary.LittleEndian, uint16(2048))
		// 2: Quantity (Int1) = 1
		b.WriteByte(2)
		b.WriteByte(p18Int1)
		b.WriteByte(1)
		// 4: EstMarketValueInternal = 12_500_000 * 10000 = 125_000_000_000
		b.WriteByte(4)
		b.WriteByte(p18CompressedLong)
		writeZigZag64(b, 1250000*10000)
		// 5: EstBlackMarket = 0 (LongZero)
		b.WriteByte(5)
		b.WriteByte(p18LongZero)
		// 6: CrafterName string (triggers shifted quality at key 7!)
		b.WriteByte(6)
		b.WriteByte(p18String)
		writeP18String(b, "MasterCrafter")
		// 7: Quality = 4 (Int1)
		b.WriteByte(7)
		b.WriteByte(p18Int1)
		b.WriteByte(4)
		// 252: Albion EventCode = 30
		b.WriteByte(252)
		b.WriteByte(p18CompressedInt)
		writeZigZag32(b, 30)
	})

	// Build AttachItemContainer (code 99) EventData with Byte[] GUID and CompressedLong[] Slots
	attachMsg := encodeP18EventMsg(1, func(b *bytes.Buffer) {
		writeVarUint32(b, 4)
		b.WriteByte(0)
		b.WriteByte(p18Int1)
		b.WriteByte(77)
		// 1: ContainerGuid byte[] (0x40 | p18Byte)
		b.WriteByte(1)
		b.WriteByte(p18ArrayMask | p18Byte)
		guid := []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}
		writeVarUint32(b, uint32(len(guid)))
		b.Write(guid)
		// 3: SlotObjectIds (0x40 | p18CompressedLong)
		b.WriteByte(3)
		b.WriteByte(p18ArrayMask | p18CompressedLong)
		writeVarUint32(b, 3)
		writeZigZag64(b, 0)
		writeZigZag64(b, 5001)
		writeZigZag64(b, 0)
		// 252: Albion EventCode = 99
		b.WriteByte(252)
		b.WriteByte(p18CompressedInt)
		writeZigZag32(b, 99)
	})

	// 1. Test CRC32 packet validation
	pktCRC := wrapPhotonPacket(10, photonFlagCrcEnabled, 4242, wrapReliableCmd(1, equipMsg))
	evsCRC, err := dec.DecodeUDP(pktCRC)
	if err != nil || len(evsCRC) != 1 || evsCRC[0].AlbionCode != 30 {
		t.Fatalf("CRC packet failed: err=%v evs=%+v", err, evsCRC)
	}
	// Flip a byte -> CRC must reject
	badCRC := append([]byte(nil), pktCRC...)
	badCRC[len(badCRC)-1] ^= 0xFF
	if evsBad, errBad := dec.DecodeUDP(badCRC); errBad == nil || len(evsBad) != 0 {
		t.Fatalf("expected corrupted CRC to fail, got err=%v evs=%d", errBad, len(evsBad))
	}

	// 2. Test coalesced multi-packet UDP datagram + fragment reassembly
	pkt1 := wrapPhotonPacket(11, 0, 7777, wrapReliableCmd(2, equipMsg))
	mid := len(attachMsg) / 2
	fragCmd1 := wrapFragmentCmd(3, 100, 2, 0, int32(len(attachMsg)), 0, attachMsg[:mid])
	fragCmd2 := wrapFragmentCmd(4, 100, 2, 1, int32(len(attachMsg)), int32(mid), attachMsg[mid:])
	pkt2 := wrapPhotonPacket(11, 0, 7777, fragCmd1, fragCmd1, fragCmd2) // includes duplicate fragCmd1!

	coalesced := append(pkt1, pkt2...)
	evsCoal, errCoal := dec.DecodeUDP(coalesced)
	if errCoal != nil || len(evsCoal) != 2 {
		t.Fatalf("coalesced+fragment failed: err=%v len=%d", errCoal, len(evsCoal))
	}
	if evsCoal[0].AlbionCode != 30 || evsCoal[1].AlbionCode != 99 {
		t.Fatalf("unexpected event codes: %d, %d", evsCoal[0].AlbionCode, evsCoal[1].AlbionCode)
	}

	// 3. Test malformed / truncated / oversized packets never panic
	malformedSamples := [][]byte{
		{},
		{1, 2, 3},
		{0, 1, 0, 5, 0, 0, 0, 0, 0, 0, 0, 1},                                    // claims 5 cmds
		{0, 1, 0, 1, 0, 0, 0, 0, 0, 0, 0, 1, 6, 0, 0, 0, 0x7F, 0xFF, 0xFF, 0},   // huge cmdLen
		{0, 1, 1, 1, 0, 0, 0, 0, 0, 0, 0, 1, 9, 9, 9},                           // encrypted flag
	}
	for idx, m := range malformedSamples {
		_, _ = dec.DecodeUDP(m)
		_ = idx
	}
}

func TestChestTrackerEndToEndAndPreserveOnClose(t *testing.T) {
	cat, err := LoadEmbeddedCatalog()
	if err != nil {
		t.Fatal(err)
	}
	tr := NewChestTracker(cat, DefaultOpcodeConfig())

	// Shifted Equipment Item (quality=4, crafter string at 6, est=2_000_000 * 10000)
	tr.HandlePhotonEvent(PhotonEvent{
		MsgType:    photonMsgEventData,
		AlbionCode: 30,
		Params: map[byte]any{
			0:   int64(101),
			1:   int32(10),
			2:   int32(1),
			4:   int64(2000000 * 10000),
			6:   "CrafterX",
			7:   int32(4),
			252: int32(30),
		},
	})
	// Simple Item (qty=10, unitEst=5000 -> total=50000)
	tr.HandlePhotonEvent(PhotonEvent{
		MsgType:    photonMsgEventData,
		AlbionCode: 32,
		Params: map[byte]any{
			0:   int64(102),
			1:   int32(11),
			2:   int32(10),
			4:   int64(5000 * 10000),
			252: int32(32),
		},
	})
	// Extra item added via InventoryPutItem
	tr.HandlePhotonEvent(PhotonEvent{
		MsgType:    photonMsgEventData,
		AlbionCode: 32,
		Params: map[byte]any{
			0:   int64(103),
			1:   int32(12),
			2:   int32(2),
			4:   int64(150000 * 10000),
			252: int32(32),
		},
	})

	guid := []byte{10, 20, 30, 40, 50, 60, 70, 80}
	tr.HandlePhotonEvent(PhotonEvent{
		MsgType:    photonMsgEventData,
		AlbionCode: 99,
		Params: map[byte]any{
			0:   int64(88),
			1:   guid,
			3:   []int64{101, 0, 102, 0},
			252: int32(99),
		},
	})
	tr.HandlePhotonEvent(PhotonEvent{
		MsgType:    photonMsgEventData,
		AlbionCode: 26,
		Params: map[byte]any{
			0:   int64(103),
			1:   int32(3),
			2:   guid,
			252: int32(26),
		},
	})
	// Close chest -> items must remain available!
	tr.HandlePhotonEvent(PhotonEvent{
		MsgType:    photonMsgEventData,
		AlbionCode: 100,
		Params: map[byte]any{
			0:   guid,
			252: int32(100),
		},
	})

	snap := tr.Snapshot()
	if len(snap.Items) != 3 {
		t.Fatalf("expected 3 items preserved after detach, got %d", len(snap.Items))
	}
	if snap.TotalEstSilver != 2350000 {
		t.Fatalf("expected TotalEstSilver=2350000, got %d", snap.TotalEstSilver)
	}
	if !tr.SetItemPriceOverride(102, 8000) {
		t.Fatal("SetItemPriceOverride failed")
	}
	if snap2 := tr.Snapshot(); snap2.TotalEstSilver != 2380000 {
		t.Fatalf("expected TotalEstSilver=2380000 after override, got %d", snap2.TotalEstSilver)
	}
}

func TestComputeSplitFairnessOutliersStacksAndLocks(t *testing.T) {
	cat, _ := LoadEmbeddedCatalog()
	tr := NewChestTracker(cat, DefaultOpcodeConfig())
	tr.LoadDemoChest()
	items, _ := tr.SelectedItems()

	res := ComputeSplit(items, SplitRequest{
		PlayerCount: 5,
		Players: []SplitPlayerConfig{
			{Name: "Tank", Weight: 1.0},
			{Name: "Healer", Weight: 1.0},
			{Name: "DPS1", Weight: 1.0},
			{Name: "DPS2", Weight: 1.0},
			{Name: "LateGuy", Weight: 0.5},
		},
		RepairCost:       500000,
		TaxPercent:       10,
		SeparateOutliers: true,
		SplitStacks:      true,
		LockedItems:      map[int64]int{items[0].ObjectID: 0},
		ExcludedItems:    []int64{items[len(items)-1].ObjectID},
	})

	if len(res.Outliers) == 0 {
		t.Fatal("expected Realmbreaker 8.3 to be separated as outlier")
	}
	if res.TaxSilver <= 0 || res.RepairCost != 500000 {
		t.Fatalf("unexpected tax/repair: %+v", res)
	}
	// Verify locked item is inside Player 0 ("Tank") bucket
	foundLocked := false
	for _, it := range res.Buckets[0].Items {
		if it.ObjectID == items[0].ObjectID && it.Locked {
			foundLocked = true
		}
	}
	if !foundLocked {
		t.Fatal("expected locked item in Tank bucket")
	}
	// Verify Rune stack (items[16], 240 units) has structured split shares and partial total notation
	runeAssign, ok := res.ObjectAssignments[items[16].ObjectID]
	if !ok || runeAssign.Status != "split" || len(runeAssign.Shares) < 2 || runeAssign.TotalQuantity != 240 {
		t.Fatalf("expected structured split shares for Rune stack, got %+v", runeAssign)
	}
	if !strings.Contains(res.DiscordMarkdown, "/240") {
		t.Fatalf("expected partial stack xN/240 notation in Discord summary, got:\n%s", res.DiscordMarkdown)
	}
	if !strings.Contains(res.DiscordMarkdown, "AEGIS Lootsplit") || !strings.Contains(res.DiscordMarkdown, "albion-online-bot.com.tr") {
		t.Fatal("expected AEGIS Lootsplit branding link in Discord summary")
	}

	// Empty chest edge case must succeed safely
	emptyRes := ComputeSplit(nil, SplitRequest{PlayerCount: 4})
	if len(emptyRes.Buckets) != 4 || emptyRes.GrossChestSilver != 0 {
		t.Fatalf("unexpected empty split result: %+v", emptyRes)
	}
}

func TestLocalHTTPServerAPI(t *testing.T) {
	cat, _ := LoadEmbeddedCatalog()
	tr := NewChestTracker(cat, DefaultOpcodeConfig())
	opPath := filepath.Join(t.TempDir(), "opcodes.json")
	srv := NewLocalServer(tr, CaptureStatus{NpcapAvailable: true, ActiveCapture: true}, opPath)
	h := srv.Handler()

	newLocalReq := func(method, target string, body io.Reader) *http.Request {
		req := httptest.NewRequest(method, target, body)
		req.Host = "127.0.0.1:17777"
		if method == http.MethodPost {
			req.Header.Set("Content-Type", "application/json")
		}
		return req
	}

	// GET /
	w := httptest.NewRecorder()
	h.ServeHTTP(w, newLocalReq(http.MethodGet, "/", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "AEGIS Lootsplit") {
		t.Fatalf("GET / failed: code=%d", w.Code)
	}

	// Reject DNS rebinding / non-loopback Host
	w = httptest.NewRecorder()
	badHostReq := httptest.NewRequest(http.MethodGet, "/api/state", nil)
	badHostReq.Host = "evil.example:17777"
	h.ServeHTTP(w, badHostReq)
	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-loopback host, got %d", w.Code)
	}

	// Reject cross-origin POST without application/json
	w = httptest.NewRecorder()
	badCTReq := httptest.NewRequest(http.MethodPost, "/api/clear", nil)
	badCTReq.Host = "127.0.0.1:17777"
	badCTReq.Header.Set("Content-Type", "text/plain")
	h.ServeHTTP(w, badCTReq)
	if w.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("expected 415 for text/plain POST, got %d", w.Code)
	}

	// Reject non-loopback Origin
	w = httptest.NewRecorder()
	badOrigReq := newLocalReq(http.MethodPost, "/api/clear", nil)
	badOrigReq.Header.Set("Origin", "https://attacker.example")
	h.ServeHTTP(w, badOrigReq)
	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for external Origin, got %d", w.Code)
	}

	// POST /api/demo
	w = httptest.NewRecorder()
	h.ServeHTTP(w, newLocalReq(http.MethodPost, "/api/demo", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("POST /api/demo failed: %d", w.Code)
	}

	// GET /api/state
	w = httptest.NewRecorder()
	h.ServeHTTP(w, newLocalReq(http.MethodGet, "/api/state", nil))
	var st AppStatePayload
	if err := json.Unmarshal(w.Body.Bytes(), &st); err != nil || len(st.Items) != 22 {
		t.Fatalf("GET /api/state failed: err=%v items=%d", err, len(st.Items))
	}

	// POST /api/split
	splitReq := `{"player_count":5,"separate_outliers":true,"split_stacks":true}`
	w = httptest.NewRecorder()
	h.ServeHTTP(w, newLocalReq(http.MethodPost, "/api/split", strings.NewReader(splitReq)))
	var sp SplitResult
	if err := json.Unmarshal(w.Body.Bytes(), &sp); err != nil || len(sp.Buckets) != 5 {
		t.Fatalf("POST /api/split failed: err=%v buckets=%d", err, len(sp.Buckets))
	}

	// POST /api/item-price
	w = httptest.NewRecorder()
	h.ServeHTTP(w, newLocalReq(http.MethodPost, "/api/item-price", strings.NewReader(`{"object_id":900001,"unit_est_silver":3000000}`)))
	if w.Code != http.StatusOK {
		t.Fatalf("POST /api/item-price failed: %d", w.Code)
	}

	// POST /api/opcodes
	w = httptest.NewRecorder()
	h.ServeHTTP(w, newLocalReq(http.MethodPost, "/api/opcodes", strings.NewReader(`{"attach_item_container":105}`)))
	if w.Code != http.StatusOK || tr.Opcodes().AttachItemContainer != 105 {
		t.Fatalf("POST /api/opcodes failed: code=%d attach=%d", w.Code, tr.Opcodes().AttachItemContainer)
	}

	// POST /api/clear
	w = httptest.NewRecorder()
	h.ServeHTTP(w, newLocalReq(http.MethodPost, "/api/clear", nil))
	if w.Code != http.StatusOK || len(tr.Snapshot().Items) != 0 {
		t.Fatalf("POST /api/clear failed: code=%d", w.Code)
	}
}

func TestPhotonP18DepthAndElementCap(t *testing.T) {
	// Deeply nested object array beyond maxP18Depth must not panic or stack overflow
	var buf []byte
	for i := 0; i < 40; i++ {
		buf = append(buf, p18ObjectArray, 1)
	}
	buf = append(buf, p18BoolTrue)
	res := p18Deserialize(bytes.NewBuffer(buf[1:]), buf[0], &p18DecodeState{}, 0)
	_ = res

	// Zero-size-type nested array amplification cap
	amp := []byte{0xD0, 0xD4, 0x03, p18BoolTrue}
	out := p18DeserializeNestedArray(bytes.NewBuffer(amp), &p18DecodeState{}, 0)
	if out != nil {
		t.Fatalf("expected nil for amplified zero-size nested array exceeding element cap")
	}
}

func TestMultiChestMergeAndObjectAssignments(t *testing.T) {
	cat, _ := LoadEmbeddedCatalog()
	tr := NewChestTracker(cat, DefaultOpcodeConfig())
	op := DefaultOpcodeConfig()

	// Discover two distinct items, both placed at SlotIndex 0 of two separate chests
	tr.HandlePhotonEvent(PhotonEvent{
		MsgType:    photonMsgEventData,
		AlbionCode: op.NewEquipmentItem,
		Params: map[byte]any{
			0: int64(5001),
			1: int(100),
			2: int(1),
			4: int64(1_000_000) * fixPointFactor,
			6: int(3),
		},
	})
	tr.HandlePhotonEvent(PhotonEvent{
		MsgType:    photonMsgEventData,
		AlbionCode: op.NewEquipmentItem,
		Params: map[byte]any{
			0: int64(5002),
			1: int(101),
			2: int(1),
			4: int64(900_000) * fixPointFactor,
			6: int(3),
		},
	})
	tr.HandlePhotonEvent(PhotonEvent{
		MsgType:    photonMsgEventData,
		AlbionCode: op.AttachItemContainer,
		Params: map[byte]any{
			0: int64(10),
			1: []byte{1, 1, 1, 1},
			3: []int64{5001, 0},
		},
	})
	tr.HandlePhotonEvent(PhotonEvent{
		MsgType:    photonMsgEventData,
		AlbionCode: op.AttachItemContainer,
		Params: map[byte]any{
			0: int64(11),
			1: []byte{2, 2, 2, 2},
			3: []int64{5002, 0},
		},
	})

	if ok := tr.SelectContainers([]string{"01010101", "02020202"}); !ok {
		t.Fatalf("SelectContainers failed")
	}
	items, slots := tr.SelectedItems()
	if len(items) != 2 || slots != 4 {
		t.Fatalf("expected 2 merged items across 4 slots, got items=%d slots=%d", len(items), slots)
	}

	res := ComputeSplit(items, SplitRequest{PlayerCount: 2, SeparateOutliers: false})
	if res.GrossChestSilver != 1_900_000 {
		t.Fatalf("expected gross 1900000, got %d", res.GrossChestSilver)
	}
	if len(res.ObjectAssignments) != 2 {
		t.Fatalf("expected 2 distinct object assignments without slot collision, got %d", len(res.ObjectAssignments))
	}
	if res.ObjectAssignments[5001].PlayerIndex == res.ObjectAssignments[5002].PlayerIndex {
		t.Fatalf("expected merged items to balance across 2 players")
	}
	if FormatRowCol(16) != "4-2" {
		t.Fatalf("expected FormatRowCol(16)==4-2, got %s", FormatRowCol(16))
	}
	if !strings.Contains(res.DiscordMarkdown, "· 1-1]") {
		t.Fatalf("expected multi-chest row-col slot tag in markdown, got:\n%s", res.DiscordMarkdown)
	}
}

func TestCloudSyncClientAndActiveSessionInfo(t *testing.T) {
	var seenIngestToken string
	var disconnected bool
	var heartbeated bool

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/lootsplit/live/sessions":
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(CloudSession{
				SessionID:   "sess1234",
				AdminURL:    "https://example.test/lootsplit/live/sess1234?admin=adm",
				ViewerURL:   "https://example.test/lootsplit/live/sess1234",
				IngestToken: "ing-secret-xyz",
				ExpiresAt:   "2026-12-07T00:00:00Z",
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/lootsplit/live/sessions/sess1234/ingest":
			seenIngestToken = r.Header.Get("Authorization")
			if seenIngestToken != "Bearer ing-secret-xyz" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "clear_epoch": 2})
		case r.Method == http.MethodPost && r.URL.Path == "/api/lootsplit/live/sessions/sess1234/heartbeat":
			heartbeated = true
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "clear_epoch": 2})
		case r.Method == http.MethodPost && r.URL.Path == "/api/lootsplit/live/sessions/sess1234/disconnect":
			disconnected = true
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ts.Close()

	client, err := CreateCloudSession(context.Background(), ts.URL, map[string]any{"os": "windows"})
	if err != nil {
		t.Fatalf("CreateCloudSession failed: %v", err)
	}

	cat, _ := LoadEmbeddedCatalog()
	tr := NewChestTracker(cat, DefaultOpcodeConfig())
	tr.LoadDemoChest()

	epoch, err := client.PushSnapshot(context.Background(), tr.ExportCloudPayload(CaptureStatus{NpcapAvailable: true}, 0))
	if err != nil || epoch != 2 || seenIngestToken != "Bearer ing-secret-xyz" {
		t.Fatalf("PushSnapshot failed: err=%v epoch=%d auth=%s", err, epoch, seenIngestToken)
	}
	if _, err := client.Heartbeat(context.Background()); err != nil || !heartbeated {
		t.Fatalf("Heartbeat failed: err=%v", err)
	}
	if err := client.Disconnect(context.Background()); err != nil || !disconnected {
		t.Fatalf("Disconnect failed: err=%v", err)
	}

	// ActiveSessionInfo file roundtrip
	infoPath := filepath.Join(t.TempDir(), "active.json")
	want := ActiveSessionInfo{
		PID:       42,
		Mode:      "online",
		AdminURL:  client.Session().AdminURL,
		ViewerURL: client.Session().ViewerURL,
	}
	if err := writeActiveSessionInfoTo(infoPath, want); err != nil {
		t.Fatalf("writeActiveSessionInfoTo failed: %v", err)
	}
	got, err := readActiveSessionInfoFrom(infoPath)
	if err != nil || got.AdminURL != want.AdminURL || got.ViewerURL != want.ViewerURL {
		t.Fatalf("readActiveSessionInfoFrom mismatch: got=%+v err=%v", got, err)
	}
}
