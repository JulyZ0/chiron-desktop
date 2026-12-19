package runtime

import "sort"

// InstalledSummary 是已安装项给目录视图用的最小摘要（不依赖 DB 类型）。
type InstalledSummary struct {
	ID              string   `json:"id"`
	Kind            string   `json:"kind"`
	Version         string   `json:"version"`
	Platform        string   `json:"platform"`
	Status          string   `json:"status"`
	Backend         string   `json:"backend,omitempty"`
	SizeOnDiskBytes int64    `json:"size_on_disk_bytes"`
	LastUsedAt      string   `json:"last_used_at,omitempty"`
	VerifiedAt      string   `json:"verified_at,omitempty"`
	BoundScopes     []string `json:"bound_scopes,omitempty"`
	ComponentCount  int      `json:"component_count,omitempty"`
	// Error 是最近一次校验失败的可读原因（缺哪个文件/哪条校验失败）。
	// 没有它，UI 只能看到裸的 broken，用户无从判断是判定写错还是真残缺。
	Error string `json:"error,omitempty"`
}

// CatalogEntry 是 API/UI 看到的一行：清单可装项与已装项的并集。
type CatalogEntry struct {
	Kind            string   `json:"kind"`
	Version         string   `json:"version"`
	Platform        string   `json:"platform"`
	Name            string   `json:"name,omitempty"`
	LTS             bool     `json:"lts,omitempty"`
	Status          string   `json:"status"`
	Backend         string   `json:"backend,omitempty"`
	Policy          string   `json:"policy,omitempty"`
	ID              string   `json:"id,omitempty"`
	SizeBytes       int64    `json:"size_bytes,omitempty"`
	SizeOnDiskBytes int64    `json:"size_on_disk_bytes,omitempty"`
	LastUsedAt      string   `json:"last_used_at,omitempty"`
	VerifiedAt      string   `json:"verified_at,omitempty"`
	BoundScopes     []string `json:"bound_scopes,omitempty"`
	ComponentCount  int      `json:"component_count,omitempty"`
	Error           string   `json:"error,omitempty"`
}

// BuildCatalog 合并清单、已装项与策略。已装但已从清单移除的历史版本
// 仍会保留一行，否则管理员无法删除它们。
func BuildCatalog(index Index, installed []InstalledSummary, policy map[string]string) []CatalogEntry {
	byKey := make(map[string]InstalledSummary, len(installed))
	for _, item := range installed {
		byKey[item.Kind+"@"+item.Version+"/"+item.Platform] = item
	}
	seen := make(map[string]bool, len(index.Runtimes)+len(installed))
	entries := make([]CatalogEntry, 0, len(index.Runtimes)+len(installed))
	for _, record := range index.Runtimes {
		// 子组件由 GET /runtimes/{id}/components 展示，不混进主运行时列表。
		if record.Name != "" {
			continue
		}
		key := record.Key()
		if seen[key] {
			continue
		}
		seen[key] = true
		entry := CatalogEntry{
			Kind:      record.Kind,
			Version:   record.Version,
			Platform:  record.Platform,
			Name:      record.Name,
			LTS:       record.LTS,
			Status:    "available",
			Policy:    policy[record.Kind+"@"+record.Version],
			SizeBytes: record.SizeBytes,
		}
		if item, ok := byKey[key]; ok {
			entry.ID = item.ID
			entry.Status = item.Status
			if entry.Status == "" {
				entry.Status = "installed"
			}
			entry.SizeOnDiskBytes = item.SizeOnDiskBytes
			entry.LastUsedAt = item.LastUsedAt
			entry.VerifiedAt = item.VerifiedAt
			entry.BoundScopes = item.BoundScopes
			entry.ComponentCount = item.ComponentCount
			entry.Backend = item.Backend
			entry.Error = item.Error
		}
		entries = append(entries, entry)
	}
	for _, item := range installed {
		key := item.Kind + "@" + item.Version + "/" + item.Platform
		if seen[key] {
			continue
		}
		seen[key] = true
		status := item.Status
		if status == "" {
			status = "installed"
		}
		entries = append(entries, CatalogEntry{
			Kind:            item.Kind,
			Version:         item.Version,
			Platform:        item.Platform,
			Status:          status,
			Policy:          policy[item.Kind+"@"+item.Version],
			ID:              item.ID,
			SizeOnDiskBytes: item.SizeOnDiskBytes,
			LastUsedAt:      item.LastUsedAt,
			VerifiedAt:      item.VerifiedAt,
			BoundScopes:     item.BoundScopes,
			ComponentCount:  item.ComponentCount,
			Backend:         item.Backend,
			Error:           item.Error,
		})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Kind != entries[j].Kind {
			return entries[i].Kind < entries[j].Kind
		}
		if entries[i].Version != entries[j].Version {
			return entries[i].Version > entries[j].Version
		}
		return entries[i].Platform < entries[j].Platform
	})
	return entries
}
