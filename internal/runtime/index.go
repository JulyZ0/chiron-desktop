package runtime

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// 索引文件：`<prefix>/runtimes/index.json`。
//
// 它与 DB 的关系是**权威与副本**（见 docs/plans.md §5.4）：
//
//	DB（runtime_installs）  权威：可查询、可统计、有租户维度
//	index.json              便携副本：换机/离线导入时可读，不依赖数据库
//
// 两份不一致时以 DB 为准，并用 IndexEntry 的 sha256 判断"文件是否还是那份"。
const IndexSchema = 1

// IndexEntry 是一条"已安装"记录。
type IndexEntry struct {
	Kind      Kind   `json:"kind"`
	Version   string `json:"version"`
	Platform  string `json:"platform,omitempty"`
	SHA256    string `json:"sha256"`
	SourceURL string `json:"source_url,omitempty"`
	SizeBytes int64  `json:"size_bytes,omitempty"`
	// Dir 是运行时根目录（相对 prefix 存，便于整目录搬走）。
	Dir string `json:"dir"`
	// EntryPath 是入口可执行文件（相对 prefix）。
	EntryPath string `json:"entry_path"`
	// InstalledAt / LastUsedAt 用 RFC3339（便于人读）。
	InstalledAt string `json:"installed_at,omitempty"`
	LastUsedAt  string `json:"last_used_at,omitempty"`
	// SizeOnDiskBytes 是实测占用（解包后可能与 SizeBytes 不同）。
	SizeOnDiskBytes int64 `json:"size_on_disk_bytes,omitempty"`
	// EntrySizeBytes 是入口可执行文件的字节数。
	//
	// 它是**最便宜的完整性信号**：全量 sha256 需要把几百 MB 读一遍，
	// 而"入口大小变了"通常已经能说明目录被改过/被清过。
	EntrySizeBytes int64 `json:"entry_size_bytes,omitempty"`
}

// Index 是索引文件内容。
type Index struct {
	Schema    int          `json:"schema"`
	UpdatedAt string       `json:"updated_at,omitempty"`
	Entries   []IndexEntry `json:"entries"`
}

// Manifest 里对应"清单"的名字容易被混用，这里叫 Index。
func NewIndex(entries []IndexEntry) Index {
	index := Index{Schema: IndexSchema, Entries: entries}
	index.normalize()
	index.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	return index
}

// normalize 排序，保证同一内容序列化稳定。
func (i *Index) normalize() {
	sort.Slice(i.Entries, func(a, b int) bool {
		if i.Entries[a].Kind != i.Entries[b].Kind {
			return i.Entries[a].Kind < i.Entries[b].Kind
		}
		return CompareVersions(i.Entries[a].Version, i.Entries[b].Version) < 0
	})
}

// ParseIndex 解析索引文件。
func ParseIndex(raw []byte) (Index, error) {
	var index Index
	if err := json.Unmarshal(raw, &index); err != nil {
		return Index{}, fmt.Errorf("索引不是合法 JSON：%w", err)
	}
	if index.Schema != IndexSchema {
		return Index{}, fmt.Errorf("索引 schema=%d，本构建只支持 %d", index.Schema, IndexSchema)
	}
	index.normalize()
	return index, nil
}

// ReadIndex 读索引；不存在返回空索引（不是错误：首次运行本来就没有）。
func ReadIndex(layout Layout) (Index, error) {
	raw, err := os.ReadFile(layout.IndexPath())
	if err != nil {
		if os.IsNotExist(err) {
			return Index{Schema: IndexSchema}, nil
		}
		return Index{}, fmt.Errorf("读索引失败：%w", err)
	}
	return ParseIndex(raw)
}

// WriteIndex 原子写索引。
func WriteIndex(layout Layout, index Index) error {
	index.normalize()
	index.Schema = IndexSchema
	index.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	raw, err := json.MarshalIndent(index, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化索引失败：%w", err)
	}
	raw = append(raw, '\n')
	if err := os.MkdirAll(layout.Root(), 0o755); err != nil {
		return fmt.Errorf("建 runtimes 目录失败：%w", err)
	}
	target := layout.IndexPath()
	staging, err := os.CreateTemp(layout.Root(), ".index-*.tmp")
	if err != nil {
		return fmt.Errorf("建临时索引失败：%w", err)
	}
	stagingPath := staging.Name()
	if _, err := staging.Write(raw); err != nil {
		_ = staging.Close()
		_ = os.Remove(stagingPath)
		return fmt.Errorf("写临时索引失败：%w", err)
	}
	if err := staging.Close(); err != nil {
		_ = os.Remove(stagingPath)
		return fmt.Errorf("关闭临时索引失败：%w", err)
	}
	if err := os.Rename(stagingPath, target); err != nil {
		_ = os.Remove(stagingPath)
		return fmt.Errorf("落盘索引失败：%w", err)
	}
	return nil
}

// Upsert 加入或替换一条记录（按 kind + version + platform 唯一）。
func (i *Index) Upsert(entry IndexEntry) {
	if entry.InstalledAt == "" {
		entry.InstalledAt = time.Now().UTC().Format(time.RFC3339)
	}
	for index := range i.Entries {
		existing := &i.Entries[index]
		if existing.Kind == entry.Kind && existing.Version == entry.Version &&
			existing.Platform == entry.Platform {
			*existing = entry
			i.normalize()
			return
		}
	}
	i.Entries = append(i.Entries, entry)
	i.normalize()
}

// Remove 删除一条记录；返回是否删到。
func (i *Index) Remove(kind Kind, version, platform string) bool {
	for index := range i.Entries {
		entry := i.Entries[index]
		if entry.Kind == kind && entry.Version == version &&
			(platform == "" || entry.Platform == platform) {
			i.Entries = append(i.Entries[:index], i.Entries[index+1:]...)
			return true
		}
	}
	return false
}

// AvailableByKind 返回索引里每种 kind 的版本列表（升序）。
//
// 解析器与策略层用它回答"现在能用哪些版本"；DB 可用时应以 DB 为准，
// 这里只用于离线/无数据库的场景。
func (i Index) AvailableByKind() map[Kind][]string {
	out := map[Kind][]string{}
	for _, entry := range i.Entries {
		out[entry.Kind] = append(out[entry.Kind], entry.Version)
	}
	for kind, versions := range out {
		out[kind] = sortedVersions(versions)
	}
	return out
}

// RelativeToPrefix 把绝对路径变成相对 prefix 的路径（索引里存相对路径）。
func RelativeToPrefix(prefix, path string) string {
	relative, err := filepath.Rel(prefix, path)
	if err != nil {
		return path
	}
	return relative
}
