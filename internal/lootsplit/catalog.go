package lootsplit

import (
	"bufio"
	"bytes"
	"compress/gzip"
	_ "embed"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

//go:embed items_index.tsv.gz
var embeddedItemsIndexGZ []byte

// CatalogItem describes a static Albion Online item from items_index.tsv.gz.
type CatalogItem struct {
	Index      int    `json:"index"`
	UniqueName string `json:"unique_name"`
	Name       string `json:"name"`
	Tier       int    `json:"tier"`
	Enchant    int    `json:"enchant"`
}

// ItemCatalog maps numeric Photon ItemIndex IDs to metadata and icon URLs.
type ItemCatalog struct {
	byIndex map[int]CatalogItem
}

// LoadEmbeddedCatalog parses the gzip-compressed item index embedded into the binary.
func LoadEmbeddedCatalog() (*ItemCatalog, error) {
	gz, err := gzip.NewReader(bytes.NewReader(embeddedItemsIndexGZ))
	if err != nil {
		return nil, fmt.Errorf("open embedded item catalog: %w", err)
	}
	defer gz.Close()

	byIdx := make(map[int]CatalogItem, 13000)
	scanner := bufio.NewScanner(gz)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 3)
		if len(parts) < 2 {
			continue
		}
		idx, err := strconv.Atoi(strings.TrimSpace(parts[0]))
		if err != nil {
			continue
		}
		uniq := strings.TrimSpace(parts[1])
		name := uniq
		if len(parts) == 3 && strings.TrimSpace(parts[2]) != "" {
			name = strings.TrimSpace(parts[2])
		}
		tier, enchant := ParseTierEnchant(uniq)
		byIdx[idx] = CatalogItem{
			Index:      idx,
			UniqueName: uniq,
			Name:       name,
			Tier:       tier,
			Enchant:    enchant,
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("scan embedded item catalog: %w", err)
	}
	if len(byIdx) == 0 {
		return nil, fmt.Errorf("embedded item catalog is empty")
	}
	return &ItemCatalog{byIndex: byIdx}, nil
}

// Count returns total loaded items.
func (c *ItemCatalog) Count() int {
	if c == nil {
		return 0
	}
	return len(c.byIndex)
}

// Lookup returns metadata for an item index, falling back safely if unknown.
func (c *ItemCatalog) Lookup(itemIndex int) (CatalogItem, bool) {
	if c == nil {
		return CatalogItem{Index: itemIndex, UniqueName: fmt.Sprintf("ITEM_%d", itemIndex), Name: fmt.Sprintf("Unknown Item #%d", itemIndex)}, false
	}
	it, ok := c.byIndex[itemIndex]
	if !ok {
		return CatalogItem{Index: itemIndex, UniqueName: fmt.Sprintf("ITEM_%d", itemIndex), Name: fmt.Sprintf("Unknown Item #%d", itemIndex)}, false
	}
	return it, true
}

// ParseTierEnchant extracts Albion tier (1..8) and enchantment level (0..4) from a UniqueName.
func ParseTierEnchant(uniqueName string) (tier int, enchant int) {
	u := strings.ToUpper(strings.TrimSpace(uniqueName))
	if len(u) >= 3 && u[0] == 'T' && u[1] >= '1' && u[1] <= '8' && u[2] == '_' {
		tier = int(u[1] - '0')
	}
	if atIdx := strings.IndexByte(u, '@'); atIdx != -1 && atIdx+1 < len(u) {
		if ch := u[atIdx+1]; ch >= '1' && ch <= '4' {
			enchant = int(ch - '0')
		}
	} else if lvlIdx := strings.Index(u, "_LEVEL"); lvlIdx != -1 && lvlIdx+6 < len(u) {
		if ch := u[lvlIdx+6]; ch >= '1' && ch <= '4' {
			enchant = int(ch - '0')
		}
	}
	return tier, enchant
}

// RenderIconURL builds the official Albion Render CDN URL for UI display.
func RenderIconURL(uniqueName string, quality int) string {
	u := strings.TrimSpace(uniqueName)
	if u == "" || strings.HasPrefix(u, "ITEM_") {
		return ""
	}
	if quality < 1 || quality > 5 {
		quality = 1
	}
	return fmt.Sprintf("https://render.albiononline.com/v1/item/%s.png?quality=%d&size=96", url.PathEscape(u), quality)
}
