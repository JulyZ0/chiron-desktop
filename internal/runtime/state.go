package runtime

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"time"
)

// 安装状态机（见 docs/plans.md §5.10）。
//
// 为什么要有状态机而不是"装着 or 没装"：
//
//	"正在下载"与"下载失败"必须能被别的进程/用户看见——否则第二个用户
//	会在同一个目录上重复下载，或把半成品当成已安装来执行。
//	"已装但文件坏了"（broken）也必须可表达，否则只能靠运行时崩掉才发现。
type State string

// 状态取值。
const (
	// StateAvailable 表示清单里有、本地未装。
	StateAvailable State = "available"
	// StateDownloading 表示正在下载（可能已解包，未落盘）。
	StateDownloading State = "downloading"
	// StateVerifying 表示正在校验。
	StateVerifying State = "verifying"
	// StateInstalled 表示可用。
	StateInstalled State = "installed"
	// StateBroken 表示目录在但不可用（缺入口、大小不符、被禁用）。
	StateBroken State = "broken"
)

// stateTransitions 是合法转移表。
//
// 刻意不允许 `installed → downloading`：升级走"新版本目录 + 切绑定"（R5），
// 不原地覆盖。允许的只有 `installed → broken`（自检发现坏了）与
// `broken → downloading`（修复）。
var stateTransitions = map[State][]State{
	StateAvailable:   {StateDownloading, StateInstalled, StateBroken},
	StateDownloading: {StateVerifying, StateInstalled, StateBroken},
	StateVerifying:   {StateInstalled, StateBroken},
	StateInstalled:   {StateBroken},
	StateBroken:      {StateDownloading, StateInstalled},
}

// CanTransition 判断状态转移是否合法。
func CanTransition(from, to State) bool {
	if from == to {
		return true
	}
	for _, allowed := range stateTransitions[from] {
		if allowed == to {
			return true
		}
	}
	return false
}

// StateEntry 是一条状态记录。
type StateEntry struct {
	Kind      Kind   `json:"kind"`
	Version   string `json:"version"`
	Platform  string `json:"platform,omitempty"`
	State     State  `json:"state"`
	Reason    string `json:"reason,omitempty"`
	UpdatedAt string `json:"updated_at,omitempty"`
}

// StateFile 是 `state.json` 的内容。
type StateFile struct {
	Schema  int          `json:"schema"`
	Entries []StateEntry `json:"entries"`
}

// StateSchema 是当前状态文件版本。
const StateSchema = 1

// stateKey 是状态记录的唯一键。
func stateKey(kind Kind, version, platform string) string {
	return fmt.Sprintf("%s|%s|%s", kind, version, platform)
}

// normalize 排序，保证序列化稳定。
func (s *StateFile) normalize() {
	sort.Slice(s.Entries, func(a, b int) bool {
		left, right := s.Entries[a], s.Entries[b]
		if left.Kind != right.Kind {
			return left.Kind < right.Kind
		}
		if left.Version != right.Version {
			return CompareVersions(left.Version, right.Version) < 0
		}
		return left.Platform < right.Platform
	})
}

// Get 取一条状态记录。
func (s StateFile) Get(kind Kind, version, platform string) (StateEntry, bool) {
	key := stateKey(kind, version, platform)
	for _, entry := range s.Entries {
		if stateKey(entry.Kind, entry.Version, entry.Platform) == key {
			return entry, true
		}
	}
	return StateEntry{}, false
}

// Set 写入一条状态记录，并校验转移合法性。
//
// 非法转移返回错误而不是"硬写"：状态机存在的意义就是让非法路径显式失败。
func (s *StateFile) Set(entry StateEntry, now time.Time) error {
	entry.UpdatedAt = now.UTC().Format(time.RFC3339)
	key := stateKey(entry.Kind, entry.Version, entry.Platform)
	for index := range s.Entries {
		existing := &s.Entries[index]
		if stateKey(existing.Kind, existing.Version, existing.Platform) != key {
			continue
		}
		if !CanTransition(existing.State, entry.State) {
			return fmt.Errorf("%s %s：非法状态转移 %s → %s",
				entry.Kind, entry.Version, existing.State, entry.State)
		}
		if entry.State == existing.State && entry.Reason == existing.Reason {
			// 幂等写入：不刷新时间戳，避免"每轮心跳都改文件"。
			return nil
		}
		*existing = entry
		s.normalize()
		return nil
	}
	if entry.State == StateAvailable {
		return fmt.Errorf("%s %s：available 是推导出来的状态，不该写入状态文件",
			entry.Kind, entry.Version)
	}
	s.Entries = append(s.Entries, entry)
	s.normalize()
	return nil
}

// ParseStateFile 解析状态文件。
func ParseStateFile(raw []byte) (StateFile, error) {
	var file StateFile
	if err := json.Unmarshal(raw, &file); err != nil {
		return StateFile{}, fmt.Errorf("状态文件不是合法 JSON：%w", err)
	}
	if file.Schema != StateSchema {
		return StateFile{}, fmt.Errorf("状态文件 schema=%d，本构建只支持 %d",
			file.Schema, StateSchema)
	}
	file.normalize()
	return file, nil
}

// ReadState 读状态文件；不存在返回空（首次运行不是错误）。
func ReadState(layout Layout) (StateFile, error) {
	raw, err := os.ReadFile(layout.StatePath())
	if err != nil {
		if os.IsNotExist(err) {
			return StateFile{Schema: StateSchema}, nil
		}
		return StateFile{}, fmt.Errorf("读状态文件失败：%w", err)
	}
	return ParseStateFile(raw)
}

// WriteState 原子写状态文件。
func WriteState(layout Layout, file StateFile) error {
	file.Schema = StateSchema
	file.normalize()
	raw, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化状态文件失败：%w", err)
	}
	raw = append(raw, '\n')
	if err := os.MkdirAll(layout.Root(), 0o755); err != nil {
		return fmt.Errorf("建 runtimes 目录失败：%w", err)
	}
	target := layout.StatePath()
	staging, err := os.CreateTemp(layout.Root(), ".state-*.tmp")
	if err != nil {
		return fmt.Errorf("建临时状态文件失败：%w", err)
	}
	stagingPath := staging.Name()
	if _, err := staging.Write(raw); err != nil {
		_ = staging.Close()
		_ = os.Remove(stagingPath)
		return fmt.Errorf("写临时状态文件失败：%w", err)
	}
	if err := staging.Close(); err != nil {
		_ = os.Remove(stagingPath)
		return fmt.Errorf("关闭临时状态文件失败：%w", err)
	}
	if err := os.Rename(stagingPath, target); err != nil {
		_ = os.Remove(stagingPath)
		return fmt.Errorf("落盘状态文件失败：%w", err)
	}
	return nil
}
