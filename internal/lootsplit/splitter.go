package lootsplit

import (
	"fmt"
	"math"
	"sort"
	"strings"
)

var playerPalette = []string{
	"#38BDF8", // Sky
	"#34D399", // Emerald
	"#FBBF24", // Amber
	"#F472B6", // Pink
	"#A78BFA", // Violet
	"#FB923C", // Orange
	"#2DD4BF", // Teal
	"#F87171", // Coral Red
	"#A3E635", // Lime
	"#60A5FA", // Royal Blue
	"#E879F9", // Fuchsia
	"#FACC15", // Gold
}

// SplitPlayerConfig defines one participant and their share weight.
type SplitPlayerConfig struct {
	Name   string  `json:"name"`
	Weight float64 `json:"weight"` // 1.0 = 100%, 0.5 = 50%
}

// SplitRequest configures balanced chest loot splitting.
type SplitRequest struct {
	PlayerCount      int                 `json:"player_count"`
	Players          []SplitPlayerConfig `json:"players"`
	RepairCost       int64               `json:"repair_cost"`
	TaxPercent       float64             `json:"tax_percent"`
	SeparateOutliers bool                `json:"separate_outliers"`
	SplitStacks      bool                `json:"split_stacks"`
	LockedItems      map[int64]int       `json:"locked_items"`   // ObjectID -> 0-based player index
	ExcludedItems    []int64             `json:"excluded_items"` // ObjectIDs excluded
}

// AssignedItem is one item (or partial stack slice) allocated to a player.
type AssignedItem struct {
	ObjectID       int64  `json:"object_id"`
	SlotIndex      int    `json:"slot_index"`
	UniqueName     string `json:"unique_name"`
	Name           string `json:"name"`
	Tier           int    `json:"tier"`
	Enchant        int    `json:"enchant"`
	Quality        int    `json:"quality"`
	Quantity       int    `json:"quantity"`
	StackTotalQty  int    `json:"stack_total_qty,omitempty"`
	UnitSilver     int64  `json:"unit_silver"`
	TotalSilver    int64  `json:"total_silver"`
	IconURL        string `json:"icon_url"`
	IsPartial      bool   `json:"is_partial,omitempty"`
	Locked         bool   `json:"locked,omitempty"`
	ContainerID    string `json:"container_id,omitempty"`
	ContainerLabel string `json:"container_label,omitempty"`
}

// SplitShare records one player's exact item count from a split stack.
type SplitShare struct {
	PlayerIndex int    `json:"player_index"`
	PlayerName  string `json:"player_name"`
	Color       string `json:"color"`
	Quantity    int    `json:"quantity"`
	TotalSilver int64  `json:"total_silver"`
}

// PlayerBucket summarizes one player's physical items and silver balancing delta.
type PlayerBucket struct {
	PlayerIndex    int            `json:"player_index"`
	Name           string         `json:"name"`
	Color          string         `json:"color"`
	Weight         float64        `json:"weight"`
	TargetSilver   int64          `json:"target_silver"`
	AssignedSilver int64          `json:"assigned_silver"`
	SilverDelta    int64          `json:"silver_delta"` // > 0 owes silver from pool; < 0 receives silver adjustment
	Items          []AssignedItem `json:"items"`
}

// SlotAssignment maps a chest grid slot index to color(s) and player label(s).
type SlotAssignment struct {
	SlotIndex     int          `json:"slot_index"`
	ObjectID      int64        `json:"object_id"`
	PlayerIndex   int          `json:"player_index"` // -1 = outlier/mixed, -2 = excluded
	PlayerName    string       `json:"player_name"`
	Color         string       `json:"color"`
	Status        string       `json:"status"` // "assigned", "split", "outlier", "excluded"
	Note          string       `json:"note"`
	TotalQuantity int          `json:"total_quantity,omitempty"`
	Shares        []SplitShare `json:"shares,omitempty"`
}

// SplitResult holds the complete balanced allocation and ready-to-copy Discord summary.
type SplitResult struct {
	GrossChestSilver  int64                    `json:"gross_chest_silver"`
	RepairCost        int64                    `json:"repair_cost"`
	TaxSilver         int64                    `json:"tax_silver"`
	OutlierSilver     int64                    `json:"outlier_silver"`
	Distributable     int64                    `json:"distributable_silver"`
	TotalWeights      float64                  `json:"total_weights"`
	Buckets           []PlayerBucket           `json:"buckets"`
	Outliers          []ChestItem              `json:"outliers"`
	SlotAssignments   map[int]SlotAssignment   `json:"slot_assignments"`
	ObjectAssignments map[int64]SlotAssignment `json:"object_assignments"`
	MaxImbalance      int64                    `json:"max_imbalance"`
	DiscordMarkdown   string                   `json:"discord_markdown"`
}

type splitPiece struct {
	item       ChestItem
	lockedTo   int // -1 if unlocked
}

// ComputeSplit distributes items across N players so every player's total value matches their target share as closely as possible.
func ComputeSplit(items []ChestItem, req SplitRequest) SplitResult {
	players := normalizePlayers(req.PlayerCount, req.Players)
	n := len(players)

	var totalWeights float64
	buckets := make([]PlayerBucket, n)
	for i, p := range players {
		totalWeights += p.Weight
		buckets[i] = PlayerBucket{
			PlayerIndex: i,
			Name:        p.Name,
			Color:       playerPalette[i%len(playerPalette)],
			Weight:      p.Weight,
			Items:       []AssignedItem{},
		}
	}

	excludedSet := make(map[int64]bool, len(req.ExcludedItems))
	for _, id := range req.ExcludedItems {
		excludedSet[id] = true
	}

	slotMap := make(map[int]SlotAssignment, len(items))
	objMap := make(map[int64]SlotAssignment, len(items))
	var gross int64
	var active []ChestItem
	for _, it := range items {
		if excludedSet[it.ObjectID] {
			sa := SlotAssignment{
				SlotIndex:   it.SlotIndex,
				ObjectID:    it.ObjectID,
				PlayerIndex: -2,
				PlayerName:  "Hariç",
				Color:       "#64748B",
				Status:      "excluded",
				Note:        "Hariç Tutuldu",
			}
			slotMap[it.SlotIndex] = sa
			objMap[it.ObjectID] = sa
			continue
		}
		gross += it.TotalEstSilver
		active = append(active, it)
	}

	taxPct := req.TaxPercent
	if taxPct < 0 {
		taxPct = 0
	} else if taxPct > 90 {
		taxPct = 90
	}
	repair := req.RepairCost
	if repair < 0 {
		repair = 0
	}

	taxSilver := int64(math.Round(float64(gross) * taxPct / 100.0))
	netTotal := gross - repair - taxSilver
	if netTotal < 0 {
		netTotal = 0
	}

	// Separate outlier items whose single unit value is significantly above fair share (> 1.35x)
	var outliers []ChestItem
	var outlierSilver int64
	var poolItems []ChestItem
	if req.SeparateOutliers && len(active) > 1 && totalWeights > 0 {
		estFair := float64(netTotal) / totalWeights
		threshold := int64(estFair * 1.35)
		if threshold > 0 {
			for _, it := range active {
				lockTarget, isLocked := req.LockedItems[it.ObjectID]
				if isLocked && lockTarget >= 0 && lockTarget < n {
					poolItems = append(poolItems, it)
					continue
				}
				// Whole single item worth more than 1.35x fair share (and total > 100k so tiny chests aren't marked outlier)
				if it.Quantity == 1 && it.TotalEstSilver > threshold && it.TotalEstSilver > 100000 {
					outliers = append(outliers, it)
					outlierSilver += it.TotalEstSilver
					sa := SlotAssignment{
						SlotIndex:   it.SlotIndex,
						ObjectID:    it.ObjectID,
						PlayerIndex: -1,
						PlayerName:  "Sat & Böl",
						Color:       "#C084FC",
						Status:      "outlier",
						Note:        "Büyük Drop (Satıp Bölün)",
					}
					slotMap[it.SlotIndex] = sa
					objMap[it.ObjectID] = sa
					continue
				}
				poolItems = append(poolItems, it)
			}
		} else {
			poolItems = active
		}
	} else {
		poolItems = active
	}

	distributable := netTotal - outlierSilver
	if distributable < 0 {
		distributable = 0
	}

	// Expand into assignable pieces, optionally splitting large stackable items into balanced portions.
	var pieces []splitPiece
	var assignedPoolTotal int64
	for _, it := range poolItems {
		assignedPoolTotal += it.TotalEstSilver
		lockTarget := -1
		if lt, ok := req.LockedItems[it.ObjectID]; ok && lt >= 0 && lt < n {
			lockTarget = lt
		}
		if lockTarget == -1 && req.SplitStacks && it.Quantity >= n*2 && it.UnitEstSilver > 0 {
			// Split stack proportionally by player weights
			remainingQty := it.Quantity
			for pi := 0; pi < n; pi++ {
				var take int
				if pi == n-1 {
					take = remainingQty
				} else {
					take = int(math.Round(float64(it.Quantity) * (buckets[pi].Weight / totalWeights)))
					if take > remainingQty {
						take = remainingQty
					}
				}
				if take <= 0 {
					continue
				}
				remainingQty -= take
				sub := it
				sub.Quantity = take
				sub.TotalEstSilver = sub.UnitEstSilver * int64(take)
				pieces = append(pieces, splitPiece{item: sub, lockedTo: pi})
			}
			continue
		}
		pieces = append(pieces, splitPiece{item: it, lockedTo: lockTarget})
	}

	// Target each bucket proportionally from total physical pool value minus deductions.
	// Using assignedPoolTotal for physical balance target, while SilverDelta reflects net distributable target.
	physicalTarget := make([]float64, n)
	for i := range buckets {
		shareRatio := buckets[i].Weight / totalWeights
		buckets[i].TargetSilver = int64(math.Round(float64(distributable) * shareRatio))
		physicalTarget[i] = float64(assignedPoolTotal) * shareRatio
	}

	// Place locked / pre-split pieces first
	var unlocked []splitPiece
	for _, pc := range pieces {
		if pc.lockedTo >= 0 && pc.lockedTo < n {
			addPieceToBucket(&buckets[pc.lockedTo], pc.item, pc.lockedTo != -1 && req.LockedItems[pc.item.ObjectID] == pc.lockedTo, false)
		} else {
			unlocked = append(unlocked, pc)
		}
	}

	// Sort unlocked pieces descending by value (LPT heuristic)
	sort.Slice(unlocked, func(i, j int) bool {
		if unlocked[i].item.TotalEstSilver != unlocked[j].item.TotalEstSilver {
			return unlocked[i].item.TotalEstSilver > unlocked[j].item.TotalEstSilver
		}
		return unlocked[i].item.SlotIndex < unlocked[j].item.SlotIndex
	})

	for _, pc := range unlocked {
		bestIdx := 0
		bestRatio := math.Inf(1)
		for i := 0; i < n; i++ {
			t := physicalTarget[i]
			if t <= 1 {
				t = 1
			}
			// Projected ratio after receiving this piece
			proj := (float64(buckets[i].AssignedSilver) + float64(pc.item.TotalEstSilver)) / t
			if proj < bestRatio {
				bestRatio = proj
				bestIdx = i
			}
		}
		addPieceToBucket(&buckets[bestIdx], pc.item, false, false)
	}

	// Bounded single-move + pairwise swap optimization to tighten balance further.
	optimizeBuckets(buckets, physicalTarget)

	// Mark partial stack splits cleanly & build ObjectAssignments + SlotAssignments + SilverDelta.
	objOwners := make(map[int64]map[int]int) // objectID -> playerIndex -> qty
	for pi := range buckets {
		buckets[pi].SilverDelta = buckets[pi].TargetSilver - buckets[pi].AssignedSilver
		sort.Slice(buckets[pi].Items, func(a, b int) bool {
			if buckets[pi].Items[a].ContainerID != buckets[pi].Items[b].ContainerID {
				return buckets[pi].Items[a].ContainerID < buckets[pi].Items[b].ContainerID
			}
			return buckets[pi].Items[a].SlotIndex < buckets[pi].Items[b].SlotIndex
		})
		for _, ai := range buckets[pi].Items {
			if objOwners[ai.ObjectID] == nil {
				objOwners[ai.ObjectID] = make(map[int]int)
			}
			objOwners[ai.ObjectID][pi] += ai.Quantity
		}
	}

	for _, it := range poolItems {
		owners := objOwners[it.ObjectID]
		if len(owners) == 1 {
			for pi := range owners {
				sa := SlotAssignment{
					SlotIndex:   it.SlotIndex,
					ObjectID:    it.ObjectID,
					PlayerIndex: pi,
					PlayerName:  buckets[pi].Name,
					Color:       buckets[pi].Color,
					Status:      "assigned",
					Note:        buckets[pi].Name,
				}
				slotMap[it.SlotIndex] = sa
				objMap[it.ObjectID] = sa
			}
		} else if len(owners) > 1 {
			var parts []string
			var shares []SplitShare
			uniformQty := -1
			allSameQty := true
			for pi := 0; pi < n; pi++ {
				if q, ok := owners[pi]; ok && q > 0 {
					parts = append(parts, fmt.Sprintf("%s x%d", buckets[pi].Name, q))
					shares = append(shares, SplitShare{
						PlayerIndex: pi,
						PlayerName:  buckets[pi].Name,
						Color:       buckets[pi].Color,
						Quantity:    q,
						TotalSilver: it.UnitEstSilver * int64(q),
					})
					if uniformQty == -1 {
						uniformQty = q
					} else if uniformQty != q {
						allSameQty = false
					}
				}
			}
			splitLabel := fmt.Sprintf("%d Kişi Böl", len(shares))
			if allSameQty && uniformQty > 0 {
				splitLabel = fmt.Sprintf("%d×%d Böl", len(shares), uniformQty)
			}
			sa := SlotAssignment{
				SlotIndex:     it.SlotIndex,
				ObjectID:      it.ObjectID,
				PlayerIndex:   -1,
				PlayerName:    splitLabel,
				Color:         "#D6B168",
				Status:        "split",
				Note:          strings.Join(parts, " · "),
				TotalQuantity: it.Quantity,
				Shares:        shares,
			}
			slotMap[it.SlotIndex] = sa
			objMap[it.ObjectID] = sa
			// Mark IsPartial and StackTotalQty on player items sharing this object
			for pi := range buckets {
				for idx := range buckets[pi].Items {
					if buckets[pi].Items[idx].ObjectID == it.ObjectID {
						buckets[pi].Items[idx].IsPartial = true
						buckets[pi].Items[idx].StackTotalQty = it.Quantity
					}
				}
			}
		}
	}

	var maxImbalance int64
	if n > 0 {
		minA, maxA := buckets[0].AssignedSilver, buckets[0].AssignedSilver
		for _, b := range buckets {
			if b.AssignedSilver < minA {
				minA = b.AssignedSilver
			}
			if b.AssignedSilver > maxA {
				maxA = b.AssignedSilver
			}
		}
		maxImbalance = maxA - minA
	}

	res := SplitResult{
		GrossChestSilver:  gross,
		RepairCost:        repair,
		TaxSilver:         taxSilver,
		OutlierSilver:     outlierSilver,
		Distributable:     distributable,
		TotalWeights:      totalWeights,
		Buckets:           buckets,
		Outliers:          outliers,
		SlotAssignments:   slotMap,
		ObjectAssignments: objMap,
		MaxImbalance:      maxImbalance,
	}
	res.DiscordMarkdown = FormatDiscordSummary(res)
	return res
}

func addPieceToBucket(b *PlayerBucket, it ChestItem, locked, partial bool) {
	b.AssignedSilver += it.TotalEstSilver
	b.Items = append(b.Items, AssignedItem{
		ObjectID:       it.ObjectID,
		SlotIndex:      it.SlotIndex,
		UniqueName:     it.UniqueName,
		Name:           it.Name,
		Tier:           it.Tier,
		Enchant:        it.Enchant,
		Quality:        it.Quality,
		Quantity:       it.Quantity,
		UnitSilver:     it.UnitEstSilver,
		TotalSilver:    it.TotalEstSilver,
		IconURL:        it.IconURL,
		IsPartial:      partial,
		Locked:         locked,
		ContainerID:    it.ContainerID,
		ContainerLabel: it.ContainerLabel,
	})
}

func optimizeBuckets(buckets []PlayerBucket, targets []float64) {
	n := len(buckets)
	if n < 2 {
		return
	}

	scoreFn := func() float64 {
		var s float64
		for i := 0; i < n; i++ {
			diff := float64(buckets[i].AssignedSilver) - targets[i]
			s += diff * diff
		}
		return s
	}

	curScore := scoreFn()
	for iter := 0; iter < 400; iter++ {
		improved := false

		// Try moving one unlocked non-partial item from richest to poorest
		for i := 0; i < n && !improved; i++ {
			if float64(buckets[i].AssignedSilver) <= targets[i] {
				continue
			}
			for j := 0; j < n && !improved; j++ {
				if i == j || float64(buckets[j].AssignedSilver) >= targets[j] {
					continue
				}
				for idx, it := range buckets[i].Items {
					if it.Locked {
						continue
					}
					diOld := float64(buckets[i].AssignedSilver) - targets[i]
					djOld := float64(buckets[j].AssignedSilver) - targets[j]
					diNew := float64(buckets[i].AssignedSilver-it.TotalSilver) - targets[i]
					djNew := float64(buckets[j].AssignedSilver+it.TotalSilver) - targets[j]
					newScore := curScore - (diOld*diOld + djOld*djOld) + (diNew*diNew + djNew*djNew)
					if newScore+1.0 < curScore {
						buckets[i].AssignedSilver -= it.TotalSilver
						buckets[j].AssignedSilver += it.TotalSilver
						buckets[j].Items = append(buckets[j].Items, it)
						buckets[i].Items = append(buckets[i].Items[:idx], buckets[i].Items[idx+1:]...)
						curScore = newScore
						improved = true
						break
					}
				}
			}
		}

		// Try pairwise 1-to-1 swap between buckets
		if !improved {
			for i := 0; i < n && !improved; i++ {
				for j := i + 1; j < n && !improved; j++ {
					for aIdx, a := range buckets[i].Items {
						if a.Locked {
							continue
						}
						for bIdx, b := range buckets[j].Items {
							if b.Locked || a.TotalSilver == b.TotalSilver {
								continue
							}
							diOld := float64(buckets[i].AssignedSilver) - targets[i]
							djOld := float64(buckets[j].AssignedSilver) - targets[j]
							delta := b.TotalSilver - a.TotalSilver
							diNew := float64(buckets[i].AssignedSilver+delta) - targets[i]
							djNew := float64(buckets[j].AssignedSilver-delta) - targets[j]
							newScore := curScore - (diOld*diOld + djOld*djOld) + (diNew*diNew + djNew*djNew)
							if newScore+1.0 < curScore {
								buckets[i].AssignedSilver += delta
								buckets[j].AssignedSilver -= delta
								buckets[i].Items[aIdx] = b
								buckets[j].Items[bIdx] = a
								curScore = newScore
								improved = true
								break
							}
						}
						if improved {
							break
						}
					}
				}
			}
		}

		if !improved {
			break
		}
	}
}

func normalizePlayers(count int, cfg []SplitPlayerConfig) []SplitPlayerConfig {
	if len(cfg) > 0 {
		out := make([]SplitPlayerConfig, 0, len(cfg))
		for i, p := range cfg {
			if i >= 40 {
				break
			}
			name := strings.TrimSpace(p.Name)
			if name == "" {
				name = fmt.Sprintf("Oyuncu %d", i+1)
			}
			w := p.Weight
			if w <= 0 {
				w = 1.0
			} else if w > 5.0 {
				w = 5.0
			}
			out = append(out, SplitPlayerConfig{Name: name, Weight: w})
		}
		if len(out) >= 2 {
			return out
		}
	}
	if count < 2 {
		count = 2
	}
	if count > 40 {
		count = 40
	}
	out := make([]SplitPlayerConfig, count)
	for i := 0; i < count; i++ {
		out[i] = SplitPlayerConfig{
			Name:   fmt.Sprintf("Oyuncu %d", i+1),
			Weight: 1.0,
		}
	}
	return out
}

// FormatSilverCompact formats silver amounts neatly (e.g., 1.85M, 420k).
func FormatSilverCompact(v int64) string {
	sign := ""
	if v < 0 {
		sign = "-"
		v = -v
	}
	switch {
	case v >= 1_000_000_000:
		return fmt.Sprintf("%s%.2fB", sign, float64(v)/1_000_000_000.0)
	case v >= 1_000_000:
		return fmt.Sprintf("%s%.2fM", sign, float64(v)/1_000_000.0)
	case v >= 1_000:
		return fmt.Sprintf("%s%.1fk", sign, float64(v)/1_000.0)
	default:
		return fmt.Sprintf("%s%d", sign, v)
	}
}

// FormatDiscordSummary generates a clean copy-paste Discord loot split report with AEGIS Lootsplit branding.
func FormatDiscordSummary(res SplitResult) string {
	multiChest := hasMultipleContainers(res)
	var sb strings.Builder
	sb.WriteString("**📦 AEGIS Lootsplit — Content Lootsplit Özeti**\n")
	sb.WriteString(fmt.Sprintf("• Toplam Sandık: `%s` | Tamir: `%s` | Vergi: `%s`",
		FormatSilverCompact(res.GrossChestSilver),
		FormatSilverCompact(res.RepairCost),
		FormatSilverCompact(res.TaxSilver),
	))
	if res.OutlierSilver > 0 {
		sb.WriteString(fmt.Sprintf(" | Büyük Drop (Satılacak): `%s`", FormatSilverCompact(res.OutlierSilver)))
	}
	sb.WriteString(fmt.Sprintf("\n• Dağıtılan Havuz: `%s` (%d kişi) · _(Konumlar: Satır-Sütun · 5 sütunlu sandık)_\n\n", FormatSilverCompact(res.Distributable), len(res.Buckets)))

	if len(res.Outliers) > 0 {
		sb.WriteString("**💎 Satılıp Gümüş Bölünecek Büyük İtemler:**\n")
		for _, o := range res.Outliers {
			prefix := formatSlotTag(o.ContainerLabel, o.SlotIndex, multiChest, false)
			sb.WriteString(fmt.Sprintf("• `%s` **%s** (`%s`)\n", prefix, o.Name, FormatSilverCompact(o.TotalEstSilver)))
		}
		sb.WriteString("\n")
	}

	for _, b := range res.Buckets {
		deltaText := "Tam Eşit"
		if b.SilverDelta > 0 {
			deltaText = fmt.Sprintf("+%s alır", FormatSilverCompact(b.SilverDelta))
		} else if b.SilverDelta < 0 {
			deltaText = fmt.Sprintf("-%s fark öder", FormatSilverCompact(-b.SilverDelta))
		}
		sb.WriteString(fmt.Sprintf("**%s** (`%s` • %d item • _%s_):\n", b.Name, FormatSilverCompact(b.AssignedSilver), len(b.Items), deltaText))
		if len(b.Items) == 0 {
			sb.WriteString("  └ _(İtem atanmadı — gümüş payı)_\n")
			continue
		}
		var itemParts []string
		for _, it := range b.Items {
			qtyTag := ""
			if it.IsPartial && it.StackTotalQty > it.Quantity {
				qtyTag = fmt.Sprintf(" x%d/%d", it.Quantity, it.StackTotalQty)
			} else if it.Quantity > 1 {
				qtyTag = fmt.Sprintf(" x%d", it.Quantity)
			}
			slotTag := formatSlotTag(it.ContainerLabel, it.SlotIndex, multiChest, true)
			itemParts = append(itemParts, fmt.Sprintf("%s %s%s (%s)", slotTag, it.Name, qtyTag, FormatSilverCompact(it.TotalSilver)))
		}
		sb.WriteString("  └ " + strings.Join(itemParts, ", ") + "\n")
	}

	sb.WriteString("\n_Split with **AEGIS Lootsplit** • https://albion-online-bot.com.tr_")
	return sb.String()
}

func hasMultipleContainers(res SplitResult) bool {
	seen := ""
	for _, o := range res.Outliers {
		if o.ContainerID != "" {
			if seen == "" {
				seen = o.ContainerID
			} else if seen != o.ContainerID {
				return true
			}
		}
	}
	for _, b := range res.Buckets {
		for _, it := range b.Items {
			if it.ContainerID != "" {
				if seen == "" {
					seen = it.ContainerID
				} else if seen != it.ContainerID {
					return true
				}
			}
		}
	}
	return false
}

// ChestGridColumns matches Albion Online's 5-column chest layout.
const ChestGridColumns = 5

// FormatRowCol returns the 1-based "Row-Col" coordinate string (e.g. "2-3") for a 5-column Albion chest.
func FormatRowCol(slotIdx int) string {
	if slotIdx < 0 {
		slotIdx = 0
	}
	row := (slotIdx / ChestGridColumns) + 1
	col := (slotIdx % ChestGridColumns) + 1
	return fmt.Sprintf("%d-%d", row, col)
}

func formatSlotTag(containerLabel string, slotIdx int, multiChest, compact bool) string {
	if slotIdx < 0 {
		slotIdx = 0
	}
	row := (slotIdx / ChestGridColumns) + 1
	col := (slotIdx % ChestGridColumns) + 1
	rc := fmt.Sprintf("%d-%d", row, col)
	if multiChest && containerLabel != "" {
		short := containerLabel
		if idx := strings.Index(short, "#"); idx >= 0 {
			short = short[idx:]
		}
		if compact {
			return fmt.Sprintf("[%s · %s]", short, rc)
		}
		return fmt.Sprintf("[%s · Satır %d, Sütun %d]", short, row, col)
	}
	if compact {
		return fmt.Sprintf("[%s]", rc)
	}
	return fmt.Sprintf("[Satır %d, Sütun %d]", row, col)
}
