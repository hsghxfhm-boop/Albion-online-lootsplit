package lootsplit

import (
	"encoding/hex"
	"fmt"
	"sort"
	"sync"
	"time"
)

const (
	fixPointFactor = int64(10000)
	maxDiagEvents  = 120
)

// ChestItem represents one item slot in an Albion Online container.
type ChestItem struct {
	ObjectID       int64  `json:"object_id"`
	SlotIndex      int    `json:"slot_index"`
	ItemIndex      int    `json:"item_index"`
	UniqueName     string `json:"unique_name"`
	Name           string `json:"name"`
	Tier           int    `json:"tier"`
	Enchant        int    `json:"enchant"`
	Quality        int    `json:"quality"`
	Quantity       int    `json:"quantity"`
	UnitEstSilver  int64  `json:"unit_est_silver"`
	TotalEstSilver int64  `json:"total_est_silver"`
	ManualOverride bool   `json:"manual_override,omitempty"`
	IconURL        string `json:"icon_url"`
	ContainerID    string `json:"container_id,omitempty"`
	ContainerLabel string `json:"container_label,omitempty"`
}

// ContainerSummary provides UI dropdown metadata for captured chests.
type ContainerSummary struct {
	ID         string `json:"id"`
	Label      string `json:"label"`
	SlotCount  int    `json:"slot_count"`
	ItemCount  int    `json:"item_count"`
	TotalValue int64  `json:"total_value"`
	IsOpen     bool   `json:"is_open"`
	IsDemo     bool   `json:"is_demo,omitempty"`
	UpdatedAt  string `json:"updated_at"`
}

// DiagnosticEvent records recent decoded Photon events for live Protocol18 calibration.
type DiagnosticEvent struct {
	Time       string `json:"time"`
	MsgType    string `json:"msg_type"`
	AlbionCode int    `json:"albion_code"`
	EventName  string `json:"event_name"`
	Summary    string `json:"summary"`
}

// TrackerSnapshot is returned by GET /api/state.
type TrackerSnapshot struct {
	SelectedContainerID  string             `json:"selected_container_id"`
	SelectedContainerIDs []string           `json:"selected_container_ids"`
	Containers           []ContainerSummary `json:"containers"`
	Items                []ChestItem        `json:"items"`
	SlotCount            int                `json:"slot_count"`
	TotalEstSilver       int64              `json:"total_est_silver"`
	UDPPackets           uint64             `json:"udp_packets"`
	PhotonEvents         uint64             `json:"photon_events"`
	ChestEvents          uint64             `json:"chest_events"`
	EncryptedPackets     uint64             `json:"encrypted_packets"`
	LastEventAt          string             `json:"last_event_at,omitempty"`
	Opcodes              OpcodeConfig       `json:"opcodes"`
	RecentEvents         []DiagnosticEvent  `json:"recent_events"`
	Revision             uint64             `json:"revision"`
}

// CloudIngestPayload carries all captured containers and their items to the online server.
type CloudIngestPayload struct {
	ClearEpoch           int                    `json:"clear_epoch"`
	Revision             uint64                 `json:"revision"`
	SelectedContainerIDs []string               `json:"selected_container_ids"`
	Containers           []ContainerSummary     `json:"containers"`
	ContainerItems       map[string][]ChestItem `json:"container_items"`
	Stats                map[string]any         `json:"stats"`
	RecentEvents         []DiagnosticEvent      `json:"recent_events"`
}

type containerState struct {
	id         string
	label      string
	objectID   int64
	slots      []int64
	isOpen     bool
	isDemo     bool
	updatedAt  time.Time
}

// ChestTracker maintains discovered Albion items and attached containers thread-safely.
type ChestTracker struct {
	mu          sync.RWMutex
	catalog     *ItemCatalog
	opcodes     OpcodeConfig
	decoder     *PhotonDecoder
	itemsByObj  map[int64]*ChestItem
	containers  map[string]*containerState
	selectedIDs []string
	chestSeq    int
	revision    uint64

	udpPackets   uint64
	photonEvents uint64
	chestEvents  uint64
	lastEventAt  time.Time
	recentEvents []DiagnosticEvent
}

// NewChestTracker builds a tracker wired to catalog and opcode mappings.
func NewChestTracker(catalog *ItemCatalog, opcodes OpcodeConfig) *ChestTracker {
	return &ChestTracker{
		catalog:    catalog,
		opcodes:    opcodes,
		decoder:    NewPhotonDecoder(),
		itemsByObj: make(map[int64]*ChestItem, 256),
		containers: make(map[string]*containerState, 16),
	}
}

// Opcodes returns the current OpcodeConfig safely.
func (t *ChestTracker) Opcodes() OpcodeConfig {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.opcodes
}

// SetOpcodes updates the active OpcodeConfig live without restarting capture.
func (t *ChestTracker) SetOpcodes(cfg OpcodeConfig) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.opcodes = t.opcodes.Merge(cfg)
}

// HandleUDPPayload decodes a raw Photon Protocol18 UDP payload and updates state.
func (t *ChestTracker) HandleUDPPayload(payload []byte) {
	t.mu.Lock()
	t.udpPackets++
	t.mu.Unlock()

	evs, _ := t.decoder.DecodeUDP(payload)
	for _, ev := range evs {
		t.HandlePhotonEvent(ev)
	}
}

// HandlePhotonEvent processes an already-decoded PhotonEvent (also used directly by unit tests).
func (t *ChestTracker) HandlePhotonEvent(ev PhotonEvent) {
	t.mu.Lock()
	defer t.mu.Unlock()

	t.photonEvents++
	t.lastEventAt = time.Now()
	op := t.opcodes

	msgLabel := "Event"
	switch ev.MsgType {
	case photonMsgOpRequest:
		msgLabel = "OpReq"
	case photonMsgOpResponse:
		msgLabel = "OpResp"
	}

	var diagSummary string
	isChestRelevant := false

	switch ev.AlbionCode {
	case op.NewEquipmentItem:
		isChestRelevant = true
		diagSummary = t.handleDiscoveredItemLocked(ev.Params, true)
	case op.NewSimpleItem, op.NewFurnitureItem, op.NewJournalItem, op.NewEquipmentItemLegendarySoul:
		isChestRelevant = true
		diagSummary = t.handleDiscoveredItemLocked(ev.Params, false)
	case op.AttachItemContainer:
		isChestRelevant = true
		diagSummary = t.handleAttachContainerLocked(ev.Params)
	case op.DetachItemContainer:
		isChestRelevant = true
		diagSummary = t.handleDetachContainerLocked(ev.Params)
	case op.InventoryPutItem:
		isChestRelevant = true
		diagSummary = t.handleInventoryPutItemLocked(ev.Params)
	case op.InventoryDeleteItem:
		isChestRelevant = true
		diagSummary = t.handleInventoryDeleteItemLocked(ev.Params)
	case op.EstimatedMarketValueUpdate:
		isChestRelevant = true
		diagSummary = t.handleEstValueUpdateLocked(ev.Params)
	}

	if isChestRelevant {
		t.chestEvents++
		t.revision++
	}
	if isChestRelevant || len(t.recentEvents) < 25 {
		if diagSummary == "" {
			diagSummary = fmt.Sprintf("params=%d wire=%d", len(ev.Params), ev.WireCode)
		}
		entry := DiagnosticEvent{
			Time:       t.lastEventAt.Format("15:04:05"),
			MsgType:    msgLabel,
			AlbionCode: ev.AlbionCode,
			EventName:  op.EventName(ev.AlbionCode),
			Summary:    diagSummary,
		}
		t.recentEvents = append(t.recentEvents, entry)
		if len(t.recentEvents) > maxDiagEvents {
			t.recentEvents = t.recentEvents[len(t.recentEvents)-maxDiagEvents:]
		}
	}
}

func (t *ChestTracker) handleDiscoveredItemLocked(params map[byte]any, isEquipment bool) string {
	objID, okObj := AnyToInt64(params[0])
	itemIdx, okIdx := AnyToInt(params[1])
	if !okObj || !okIdx || objID == 0 {
		return ""
	}
	qty := 1
	if q, ok := AnyToInt(params[2]); ok && q > 0 {
		qty = q
	}
	rawEst := int64(0)
	if est, ok := AnyToInt64(params[4]); ok && est > 0 {
		rawEst = est
	}
	// Fallback to Black Market est. value if normal est. value came as 0
	if rawEst == 0 {
		if bmEst, ok := AnyToInt64(params[5]); ok && bmEst > 0 {
			rawEst = bmEst
		}
	}

	quality := 1
	if isEquipment {
		// Mirror StatisticsAnalysis: param[6] may be CrafterName string shifting quality to param[7]
		qualKey := byte(6)
		if _, isStr := params[6].(string); isStr {
			qualKey = 7
		}
		if q, ok := AnyToInt(params[qualKey]); ok && q >= 1 && q <= 5 {
			quality = q
		}
	}

	meta, _ := t.catalog.Lookup(itemIdx)
	unitEst := rawEst / fixPointFactor
	if existing, exists := t.itemsByObj[objID]; exists && existing.ManualOverride {
		unitEst = existing.UnitEstSilver
	}

	it := &ChestItem{
		ObjectID:       objID,
		ItemIndex:      itemIdx,
		UniqueName:     meta.UniqueName,
		Name:           meta.Name,
		Tier:           meta.Tier,
		Enchant:        meta.Enchant,
		Quality:        quality,
		Quantity:       qty,
		UnitEstSilver:  unitEst,
		TotalEstSilver: unitEst * int64(qty),
		ManualOverride: t.itemsByObj[objID] != nil && t.itemsByObj[objID].ManualOverride,
		IconURL:        RenderIconURL(meta.UniqueName, quality),
	}
	t.itemsByObj[objID] = it
	return fmt.Sprintf("%s x%d (est=%d/u, obj=%d)", meta.UniqueName, qty, unitEst, objID)
}

func (t *ChestTracker) handleAttachContainerLocked(params map[byte]any) string {
	guid := extractContainerGUID(params)
	if guid == "" {
		return ""
	}
	slots := AnyToInt64Slice(params[3])
	containerObjID, _ := AnyToInt64(params[0])

	cs, exists := t.containers[guid]
	if !exists {
		t.chestSeq++
		cs = &containerState{
			id:    guid,
			label: fmt.Sprintf("Sandık #%d", t.chestSeq),
		}
		t.containers[guid] = cs
	}
	cs.objectID = containerObjID
	cs.slots = slots
	cs.isOpen = true
	cs.isDemo = false
	cs.updatedAt = time.Now()
	if len(t.selectedIDs) <= 1 {
		t.selectedIDs = []string{guid}
	} else if !containsString(t.selectedIDs, guid) {
		t.selectedIDs = append(t.selectedIDs, guid)
	}

	nonZero := 0
	for _, id := range slots {
		if id > 0 {
			nonZero++
		}
	}
	return fmt.Sprintf("%s slot=%d dolu=%d", cs.label, len(slots), nonZero)
}

func (t *ChestTracker) handleDetachContainerLocked(params map[byte]any) string {
	guid := extractContainerGUID(params)
	if guid == "" {
		// Fallback via param[0] bytes
		if b, ok := params[0].([]byte); ok && len(b) > 0 {
			guid = hex.EncodeToString(b)
		}
	}
	if cs, ok := t.containers[guid]; ok {
		// Preserve closed container items so officer can finish splitting after closing the chest!
		cs.isOpen = false
		cs.updatedAt = time.Now()
		return fmt.Sprintf("%s kapatıldı (veriler korundu)", cs.label)
	}
	return "container detached"
}

func (t *ChestTracker) handleInventoryPutItemLocked(params map[byte]any) string {
	objID, okObj := AnyToInt64(params[0])
	if !okObj || objID <= 0 {
		return ""
	}
	slotIdx, okSlot := AnyToInt(params[1])
	if !okSlot {
		slotIdx = 0
	}
	guid := guidFromAny(params[2])
	if guid == "" && len(t.selectedIDs) > 0 {
		guid = t.selectedIDs[len(t.selectedIDs)-1]
	}
	cs, ok := t.containers[guid]
	if !ok || slotIdx < 0 || slotIdx >= 512 {
		return ""
	}
	if slotIdx >= len(cs.slots) {
		grown := make([]int64, slotIdx+1)
		copy(grown, cs.slots)
		cs.slots = grown
	}
	cs.slots[slotIdx] = objID
	cs.updatedAt = time.Now()
	return fmt.Sprintf("%s slot[%d] <- obj=%d", cs.label, slotIdx, objID)
}

func (t *ChestTracker) handleInventoryDeleteItemLocked(params map[byte]any) string {
	objID, ok := AnyToInt64(params[0])
	if !ok || objID <= 0 {
		return ""
	}
	for _, cs := range t.containers {
		for i, slotObj := range cs.slots {
			if slotObj == objID {
				cs.slots[i] = 0
				cs.updatedAt = time.Now()
			}
		}
	}
	return fmt.Sprintf("deleted obj=%d", objID)
}

func (t *ChestTracker) handleEstValueUpdateLocked(params map[byte]any) string {
	objID, ok1 := AnyToInt64(params[0])
	rawVal, ok2 := AnyToInt64(params[1])
	if !ok1 || !ok2 || objID <= 0 || rawVal <= 0 {
		return ""
	}
	if it, ok := t.itemsByObj[objID]; ok && !it.ManualOverride {
		it.UnitEstSilver = rawVal / fixPointFactor
		it.TotalEstSilver = it.UnitEstSilver * int64(it.Quantity)
		return fmt.Sprintf("est updated %s=%d/u", it.UniqueName, it.UnitEstSilver)
	}
	return ""
}

func extractContainerGUID(params map[byte]any) string {
	if g := guidFromAny(params[1]); g != "" {
		return g
	}
	if g := guidFromAny(params[2]); g != "" {
		return g
	}
	if id, ok := AnyToInt64(params[0]); ok && id > 0 {
		return fmt.Sprintf("obj-%d", id)
	}
	return ""
}

func guidFromAny(v any) string {
	switch x := v.(type) {
	case []byte:
		if len(x) == 0 {
			return ""
		}
		allZero := true
		for _, b := range x {
			if b != 0 {
				allZero = false
				break
			}
		}
		if allZero {
			return ""
		}
		return hex.EncodeToString(x)
	case string:
		return x
	default:
		return ""
	}
}

// SetItemPriceOverride updates unit estimated silver value for an item object cleanly.
func (t *ChestTracker) SetItemPriceOverride(objectID int64, unitSilver int64) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	it, ok := t.itemsByObj[objectID]
	if !ok {
		return false
	}
	if unitSilver < 0 {
		unitSilver = 0
	}
	it.UnitEstSilver = unitSilver
	it.TotalEstSilver = unitSilver * int64(it.Quantity)
	it.ManualOverride = true
	t.revision++
	return true
}

// SelectContainer switches the currently active container in UI to a single chest.
func (t *ChestTracker) SelectContainer(id string) bool {
	return t.SelectContainers([]string{id})
}

// SelectContainers updates the active container selection (supporting multi-chest merging).
func (t *ChestTracker) SelectContainers(ids []string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()

	var valid []string
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if id == "" || seen[id] {
			continue
		}
		if _, ok := t.containers[id]; ok {
			seen[id] = true
			valid = append(valid, id)
		}
	}
	if len(valid) == 0 {
		return false
	}
	t.selectedIDs = valid
	t.revision++
	return true
}

// Revision returns the monotonic state mutation counter for debounced cloud synchronization.
func (t *ChestTracker) Revision() uint64 {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.revision
}

// Clear resets captured containers and items while keeping diagnostic counters intact.
func (t *ChestTracker) Clear() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.itemsByObj = make(map[int64]*ChestItem, 64)
	t.containers = make(map[string]*containerState, 8)
	t.selectedIDs = nil
	t.chestSeq = 0
	t.revision++
}

// SelectedItems returns the ordered, non-empty ChestItem list across all selected containers.
func (t *ChestTracker) SelectedItems() ([]ChestItem, int) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.buildSelectedItemsLocked()
}

func (t *ChestTracker) buildItemsForContainerLocked(cs *containerState) []ChestItem {
	var items []ChestItem
	for slotIdx, objID := range cs.slots {
		if objID <= 0 {
			continue
		}
		rawItem, ok := t.itemsByObj[objID]
		if !ok {
			continue
		}
		copyItem := *rawItem
		copyItem.SlotIndex = slotIdx
		copyItem.ContainerID = cs.id
		copyItem.ContainerLabel = cs.label
		items = append(items, copyItem)
	}
	return items
}

func (t *ChestTracker) buildSelectedItemsLocked() ([]ChestItem, int) {
	if len(t.selectedIDs) == 0 {
		return nil, 0
	}
	var items []ChestItem
	totalSlots := 0
	for _, cid := range t.selectedIDs {
		cs, ok := t.containers[cid]
		if !ok {
			continue
		}
		totalSlots += len(cs.slots)
		items = append(items, t.buildItemsForContainerLocked(cs)...)
	}
	return items, totalSlots
}

// Snapshot builds a thread-safe state view for the web UI.
func (t *ChestTracker) Snapshot() TrackerSnapshot {
	t.mu.RLock()
	defer t.mu.RUnlock()

	items, slotCount := t.buildSelectedItemsLocked()
	var totalSilver int64
	for _, it := range items {
		totalSilver += it.TotalEstSilver
	}

	summaries := t.buildContainerSummariesLocked()

	recentCopy := make([]DiagnosticEvent, len(t.recentEvents))
	for i := range t.recentEvents {
		recentCopy[i] = t.recentEvents[len(t.recentEvents)-1-i] // newest first
	}

	lastAt := ""
	if !t.lastEventAt.IsZero() {
		lastAt = t.lastEventAt.Format("15:04:05")
	}

	selectedFirst := ""
	if len(t.selectedIDs) > 0 {
		selectedFirst = t.selectedIDs[0]
	}
	selectedCopy := make([]string, len(t.selectedIDs))
	copy(selectedCopy, t.selectedIDs)

	return TrackerSnapshot{
		SelectedContainerID:  selectedFirst,
		SelectedContainerIDs: selectedCopy,
		Containers:           summaries,
		Items:                items,
		SlotCount:            slotCount,
		TotalEstSilver:       totalSilver,
		UDPPackets:           t.udpPackets,
		PhotonEvents:         t.photonEvents,
		ChestEvents:          t.chestEvents,
		EncryptedPackets:     t.decoder.EncryptedCount(),
		LastEventAt:          lastAt,
		Opcodes:              t.opcodes,
		RecentEvents:         recentCopy,
		Revision:             t.revision,
	}
}

// ExportCloudPayload exports all captured containers and their items for online cloud synchronization.
func (t *ChestTracker) ExportCloudPayload(capStatus CaptureStatus, clearEpoch int) CloudIngestPayload {
	t.mu.RLock()
	defer t.mu.RUnlock()

	summaries := t.buildContainerSummariesLocked()
	containerItems := make(map[string][]ChestItem, len(t.containers))
	for id, cs := range t.containers {
		containerItems[id] = t.buildItemsForContainerLocked(cs)
	}

	selectedCopy := make([]string, len(t.selectedIDs))
	copy(selectedCopy, t.selectedIDs)

	recentLimit := len(t.recentEvents)
	if recentLimit > 30 {
		recentLimit = 30
	}
	recentCopy := make([]DiagnosticEvent, recentLimit)
	for i := 0; i < recentLimit; i++ {
		recentCopy[i] = t.recentEvents[len(t.recentEvents)-1-i]
	}

	lastAt := ""
	if !t.lastEventAt.IsZero() {
		lastAt = t.lastEventAt.Format("15:04:05")
	}

	return CloudIngestPayload{
		ClearEpoch:           clearEpoch,
		Revision:             t.revision,
		SelectedContainerIDs: selectedCopy,
		Containers:           summaries,
		ContainerItems:       containerItems,
		Stats: map[string]any{
			"npcap_available":   capStatus.NpcapAvailable,
			"active_capture":    capStatus.ActiveCapture,
			"active_interfaces": capStatus.ActiveInterfaces,
			"udp_packets":       t.udpPackets,
			"photon_events":     t.photonEvents,
			"chest_events":      t.chestEvents,
			"encrypted_packets": t.decoder.EncryptedCount(),
			"last_event_at":     lastAt,
		},
		RecentEvents: recentCopy,
	}
}

func (t *ChestTracker) buildContainerSummariesLocked() []ContainerSummary {
	summaries := make([]ContainerSummary, 0, len(t.containers))
	for _, cs := range t.containers {
		var cTotal int64
		var cItems int
		for _, objID := range cs.slots {
			if objID <= 0 {
				continue
			}
			if it, ok := t.itemsByObj[objID]; ok {
				cItems++
				cTotal += it.TotalEstSilver
			}
		}
		summaries = append(summaries, ContainerSummary{
			ID:         cs.id,
			Label:      cs.label,
			SlotCount:  len(cs.slots),
			ItemCount:  cItems,
			TotalValue: cTotal,
			IsOpen:     cs.isOpen,
			IsDemo:     cs.isDemo,
			UpdatedAt:  cs.updatedAt.Format("15:04:05"),
		})
	}
	sort.Slice(summaries, func(i, j int) bool {
		if summaries[i].UpdatedAt != summaries[j].UpdatedAt {
			return summaries[i].UpdatedAt > summaries[j].UpdatedAt
		}
		return summaries[i].ID < summaries[j].ID
	})
	return summaries
}

func containsString(slice []string, target string) bool {
	for _, s := range slice {
		if s == target {
			return true
		}
	}
	return false
}

// LoadDemoChest seeds a realistic 24-slot Albion ZvZ/Ava chest (including stacks and an outlier drop) for testing without game traffic.
func (t *ChestTracker) LoadDemoChest() {
	t.mu.Lock()
	defer t.mu.Unlock()

	type demoEntry struct {
		slot     int
		uniq     string
		name     string
		qty      int
		quality  int
		unitEst  int64
	}
	demos := []demoEntry{
		{0, "T8_2H_BOW_AVALON@2", "Elder's Mistpiercer", 1, 4, 2450000},
		{1, "T8_ARMOR_PLATE_SET3@1", "Elder's Judicator Armor", 1, 3, 1680000},
		{2, "T8_HEAD_CLOTH_ROYAL@2", "Elder's Royal Cowl", 1, 3, 1420000},
		{3, "T8_SHOES_LEATHER_MORGANA@1", "Elder's Stalker Shoes", 1, 3, 980000},
		{4, "T7_2H_MACE_MORGANA@2", "Grandmaster's Camlann Mace", 1, 4, 1550000},
		{5, "T8_CAPEITEM_FW_MARTLOCK@1", "Elder's Martlock Cape", 2, 2, 640000},
		{6, "T8_BAG_INSIGHT@1", "Elder's Satchel of Insight", 1, 3, 1320000},
		{7, "T7_2H_HOLYSTAFF_HELL@1", "Grandmaster's Fallen Staff", 1, 3, 1180000},
		{8, "T8_MAIN_CURSEDSTAFF_AVALON@1", "Elder's Shadowcaller", 1, 4, 1890000},
		{9, "T7_ARMOR_CLOTH_FEY@1", "Grandmaster's Feyscale Robe", 1, 3, 1290000},
		{10, "T8_HEAD_PLATE_SET3@1", "Elder's Judicator Helmet", 2, 2, 540000},
		{11, "T7_SHOES_CLOTH_ROYAL@1", "Grandmaster's Royal Sandals", 2, 3, 620000},
		{12, "T8_OFF_SHIELD_AVALON@1", "Elder's Astral Aegis", 1, 4, 1490000},
		{13, "T6_MOUNT_SWAMPDRAGON", "Expert's Swamp Salamander", 2, 1, 790000},
		{14, "T8_POTION_RESIST", "Major Resistance Potion", 40, 1, 14500},
		{15, "T8_MEAL_OMELETTE_AVALON@1", "Avalonian Beef Omelette", 25, 1, 38000},
		{16, "T7_RUNE", "Grandmaster's Rune", 240, 1, 4200},
		{17, "T8_SOUL", "Elder's Soul", 120, 1, 11500},
		{18, "T7_RELIC", "Grandmaster's Relic", 60, 1, 16800},
		{19, "T8_2H_AXE_AVALON@3", "Elder's Realmbreaker (8.3)", 1, 5, 12800000},
		{20, "T6_BAG@1", "Master's Bag", 3, 2, 210000},
		{21, "T8_CAPEITEM_KEEPER@1", "Elder's Keeper Cape", 2, 2, 590000},
	}

	const demoGUID = "demo-chest-v21"
	slots := make([]int64, 32)
	baseObj := int64(900000)

	for i, d := range demos {
		objID := baseObj + int64(i+1)
		tier, ench := ParseTierEnchant(d.uniq)
		t.itemsByObj[objID] = &ChestItem{
			ObjectID:       objID,
			SlotIndex:      d.slot,
			ItemIndex:      1000 + i,
			UniqueName:     d.uniq,
			Name:           d.name,
			Tier:           tier,
			Enchant:        ench,
			Quality:        d.quality,
			Quantity:       d.qty,
			UnitEstSilver:  d.unitEst,
			TotalEstSilver: d.unitEst * int64(d.qty),
			IconURL:        RenderIconURL(d.uniq, d.quality),
		}
		slots[d.slot] = objID
	}

	t.containers[demoGUID] = &containerState{
		id:        demoGUID,
		label:     "Demo Sandık (22 İtem)",
		slots:     slots,
		isOpen:    true,
		isDemo:    true,
		updatedAt: time.Now(),
	}
	t.selectedIDs = []string{demoGUID}
	t.revision++
}
