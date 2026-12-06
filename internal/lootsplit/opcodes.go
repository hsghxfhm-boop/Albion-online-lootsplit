package lootsplit

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// OpcodeConfig defines Albion Photon EventCode numbers (params[252]) for chest and inventory events.
// Defaults reflect current Albion Online StatisticsAnalysis mappings and can be overridden via opcodes.json or the UI.
type OpcodeConfig struct {
	InventoryPutItem              int `json:"inventory_put_item"`
	InventoryDeleteItem           int `json:"inventory_delete_item"`
	InventoryState                int `json:"inventory_state"`
	NewEquipmentItem              int `json:"new_equipment_item"`
	NewSimpleItem                 int `json:"new_simple_item"`
	NewFurnitureItem              int `json:"new_furniture_item"`
	NewJournalItem                int `json:"new_journal_item"`
	NewEquipmentItemLegendarySoul int `json:"new_equipment_item_legendary_soul"`
	AttachItemContainer           int `json:"attach_item_container"`
	DetachItemContainer           int `json:"detach_item_container"`
	EstimatedMarketValueUpdate    int `json:"estimated_market_value_update"`
}

// DefaultOpcodeConfig returns the live Albion Photon EventCode table.
func DefaultOpcodeConfig() OpcodeConfig {
	return OpcodeConfig{
		InventoryPutItem:              26,
		InventoryDeleteItem:           27,
		InventoryState:                28,
		NewEquipmentItem:              30,
		NewSimpleItem:                 32,
		NewFurnitureItem:              33,
		NewJournalItem:                35,
		NewEquipmentItemLegendarySoul: 37,
		AttachItemContainer:           99,
		DetachItemContainer:           100,
		EstimatedMarketValueUpdate:    465,
	}
}

// Merge applies any positive overrides from another OpcodeConfig on top of c.
func (c OpcodeConfig) Merge(override OpcodeConfig) OpcodeConfig {
	if override.InventoryPutItem > 0 {
		c.InventoryPutItem = override.InventoryPutItem
	}
	if override.InventoryDeleteItem > 0 {
		c.InventoryDeleteItem = override.InventoryDeleteItem
	}
	if override.InventoryState > 0 {
		c.InventoryState = override.InventoryState
	}
	if override.NewEquipmentItem > 0 {
		c.NewEquipmentItem = override.NewEquipmentItem
	}
	if override.NewSimpleItem > 0 {
		c.NewSimpleItem = override.NewSimpleItem
	}
	if override.NewFurnitureItem > 0 {
		c.NewFurnitureItem = override.NewFurnitureItem
	}
	if override.NewJournalItem > 0 {
		c.NewJournalItem = override.NewJournalItem
	}
	if override.NewEquipmentItemLegendarySoul > 0 {
		c.NewEquipmentItemLegendarySoul = override.NewEquipmentItemLegendarySoul
	}
	if override.AttachItemContainer > 0 {
		c.AttachItemContainer = override.AttachItemContainer
	}
	if override.DetachItemContainer > 0 {
		c.DetachItemContainer = override.DetachItemContainer
	}
	if override.EstimatedMarketValueUpdate > 0 {
		c.EstimatedMarketValueUpdate = override.EstimatedMarketValueUpdate
	}
	return c
}

// EventName returns a human-readable label for known Albion event codes.
func (c OpcodeConfig) EventName(code int) string {
	switch code {
	case c.InventoryPutItem:
		return "InventoryPutItem"
	case c.InventoryDeleteItem:
		return "InventoryDeleteItem"
	case c.InventoryState:
		return "InventoryState"
	case c.NewEquipmentItem:
		return "NewEquipmentItem"
	case c.NewSimpleItem:
		return "NewSimpleItem"
	case c.NewFurnitureItem:
		return "NewFurnitureItem"
	case c.NewJournalItem:
		return "NewJournalItem"
	case c.NewEquipmentItemLegendarySoul:
		return "NewEquipmentItemLegendarySoul"
	case c.AttachItemContainer:
		return "AttachItemContainer"
	case c.DetachItemContainer:
		return "DetachItemContainer"
	case c.EstimatedMarketValueUpdate:
		return "EstimatedMarketValueUpdate"
	default:
		return "OtherEvent"
	}
}

// LoadOpcodeConfig loads an OpcodeConfig JSON file and merges it with defaults.
// If the file does not exist, defaults are returned with nil error.
func LoadOpcodeConfig(path string) (OpcodeConfig, error) {
	cfg := DefaultOpcodeConfig()
	if path == "" {
		return cfg, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return cfg, nil
		}
		return cfg, err
	}
	var loaded OpcodeConfig
	if err := json.Unmarshal(data, &loaded); err != nil {
		return cfg, err
	}
	return cfg.Merge(loaded), nil
}

// SaveOpcodeConfig persists cfg cleanly as indented JSON.
func SaveOpcodeConfig(path string, cfg OpcodeConfig) error {
	if path == "" {
		return nil
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o644)
}
