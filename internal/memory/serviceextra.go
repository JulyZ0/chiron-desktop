package memory

import "fmt"

// NewMemoryEntry 构造一条新的记忆条目。
//
// 对应 `_new_memory_entry`。**四个固定值**：
//
//	AccessCount    = 0        （还没被检索到过）
//	Status         = "active" （新条目立即可见）
//	LastAccessedAt = nil      （从未访问）
//	CreatedAt/UpdatedAt = nil （交给存储层填）
//
// 时间为 nil 而不是当前时刻：**写入时数据库的 `now()` 才是权威**。
// 在应用层取时间会让多实例部署的记录带上各自的时钟偏差。
//
// **返回错误而不是空 ID**：`NewEntryID` 在熵池耗尽时会失败。
// 静默返回一个空 ID 会让这条记录写进去之后**永远无法被定位**
// ——而它看起来是一条正常记录。
func NewMemoryEntry(
	tenantID int64,
	userID, slot, key string,
	value any,
	confidence int,
	source string,
	embedding []float64,
	project string,
) (MemoryEntry, error) {
	id, err := NewEntryID()
	if err != nil {
		return MemoryEntry{}, err
	}
	return MemoryEntry{
		ID:             id,
		TenantID:       tenantID,
		UserID:         userID,
		Slot:           slot,
		ItemKey:        key,
		ItemValue:      value,
		Confidence:     confidence,
		Source:         source,
		Embedding:      embedding,
		AccessCount:    0,
		LastAccessedAt: nil,
		Status:         "active",
		CreatedAt:      nil,
		UpdatedAt:      nil,
		Project:        project,
	}, nil
}

// NearDuplicateMergePlan 是一次近重复合并的规划。
type NearDuplicateMergePlan struct {
	// Victims 是要丢弃的条目。
	Victims []MemoryEntry
	// Survivors 是保留的条目。
	Survivors []MemoryEntry
}

// PlanNearDuplicateMerge 规划近重复条目的合并。
//
// 对应 `_plan_near_duplicate_merge`。**贪心扫描，两处关键**：
//
//  1. **只和已保留的条目比较**，不与全部条目比。这样一轮扫描
//     就能把相似的归成一组，不必两两配对（O(n²) → O(n·k)，
//     k 是保留集合的大小）。
//  2. **只和第一个超过阈值的比较**，找到就停。同一组里的
//     第三条不会再和第二条比一次。
//
// 判决规则：
//
//	新条目置信度 **更高** → 旧条目变 victims，新条目顶替它的位置
//	否则                 → 新条目变 victims
//
// 「更高」是严格大于。**相等时保留先来的那条**——两条置信度
// 一样的记录，先写入的那条大概率是经过更多轮验证的。
//
// 没有 embedding 的条目**直接保留**：没有向量就无法算相似度，
// 凭空的「可能重复」不该导致合并。合并是不可逆的。
//
// 返回值顺序是 `(victims, survivors)`，与源实现一致。
func PlanNearDuplicateMerge(items []MemoryEntry) NearDuplicateMergePlan {
	units := make([][]float64, len(items))
	for index, item := range items {
		if len(item.Embedding) == 0 {
			units[index] = nil
			continue
		}
		units[index] = UnitVector(item.Embedding)
	}

	survivors := make([]int, 0, len(items))
	victims := make([]MemoryEntry, 0, 4)

	for index, item := range items {
		unit := units[index]
		// **没有向量 → 直接保留**
		if unit == nil {
			survivors = append(survivors, index)
			continue
		}

		duplicatePos := -1
		for _, keptPos := range survivors {
			keptUnit := units[keptPos]
			if keptUnit == nil {
				continue
			}
			// **`<=` 才跳过，严格大于才判重复**
			if DotProduct(unit, keptUnit) <= NearDuplicateThreshold {
				continue
			}
			duplicatePos = keptPos
			break
		}

		// 没找到重复 → 保留
		if duplicatePos < 0 {
			survivors = append(survivors, index)
			continue
		}

		// **置信度更高 → 顶替老的**
		if item.Confidence > items[duplicatePos].Confidence {
			victims = append(victims, items[duplicatePos])
			replaced := make([]int, 0, len(survivors))
			for _, pos := range survivors {
				if pos != duplicatePos {
					replaced = append(replaced, pos)
				}
			}
			// **新条目追加到末尾**，于是保留集合的顺序会变化
			replaced = append(replaced, index)
			survivors = replaced
			continue
		}

		// **否则新条目被丢弃**
		victims = append(victims, item)
	}

	kept := make([]MemoryEntry, 0, len(survivors))
	for _, pos := range survivors {
		kept = append(kept, items[pos])
	}
	return NearDuplicateMergePlan{Victims: victims, Survivors: kept}
}

// DescribeNearDuplicatePlan 返回合并规划的一行描述。
func DescribeNearDuplicatePlan(plan NearDuplicateMergePlan) string {
	if len(plan.Victims) == 0 {
		return fmt.Sprintf("near-duplicate merge: nothing to merge (%d kept)",
			len(plan.Survivors))
	}
	return fmt.Sprintf("near-duplicate merge: %d merged into %d kept",
		len(plan.Victims), len(plan.Survivors))
}
