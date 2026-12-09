package tools

import (
	"path/filepath"
	"strings"
	"sync"
)

// FileMutationTools 是会改动文件的工具。对应 FILE_MUTATION_TOOLS。
var FileMutationTools = map[string]struct{}{
	"write_file":  {},
	"edit_file":   {},
	"delete_file": {},
}

// filePathKeys 是可能承载路径的参数名。对应 _PATH_KEYS。
var filePathKeys = []string{"path", "file_path", "filepath", "filename", "file", "target"}

// MutationKey 返回一次文件改动的串行化键。
//
// 对应 mutation_key。返回空串表示不需要串行化（不是文件改动工具、
// 或拿不到路径）。
//
// **键要归一化到小写并取绝对路径**：`C:\a.txt` 与 `c:\A.TXT`
// 在 Windows 上是同一个文件，不归一化会让两把锁保护同一个文件。
func MutationKey(toolName string, params map[string]any, workspaceRoot string) string {
	if _, isMutation := FileMutationTools[toolName]; !isMutation {
		return ""
	}
	if params == nil {
		return ""
	}

	raw := ""
	for _, key := range filePathKeys {
		value, ok := params[key].(string)
		if ok && strings.TrimSpace(value) != "" {
			raw = strings.TrimSpace(value)
			break
		}
	}
	if raw == "" {
		return ""
	}

	// 用 SafeJoin 归一化（同时做边界校验）
	target, err := SafeJoin(workspaceRoot, raw)
	if err != nil {
		return ""
	}

	absolute := target
	if !filepath.IsAbs(absolute) {
		if resolved, err := filepath.Abs(absolute); err == nil {
			absolute = resolved
		}
	}
	return strings.ToLower(filepath.Clean(absolute))
}

// Serializer 按键串行化操作。
//
// 对应 file_queue 的 _entries 与 serialized。
//
// 解决的问题：两个并发的 `write_file` 打到同一文件时，
// 后写的会覆盖先写的，而调用方以为两次都成功了。
type Serializer struct {
	mu      sync.Mutex
	entries map[string]*serializerEntry
}

type serializerEntry struct {
	mu    sync.Mutex
	users int
}

// NewSerializer 返回一个串行化器。
func NewSerializer() *Serializer {
	return &Serializer{entries: map[string]*serializerEntry{}}
}

// Lock 获取一个键的锁，返回解锁函数。
//
// 对应 serialized 上下文管理器。key 为空时不做任何事
// （返回一个空操作的解锁函数）。
//
// **引用计数**：最后一个使用者退出时删除条目，
// 否则 map 会随访问过的文件数量无限增长。
func (s *Serializer) Lock(key string) func() {
	if key == "" {
		return func() {}
	}

	s.mu.Lock()
	entry, exists := s.entries[key]
	if !exists {
		entry = &serializerEntry{}
		s.entries[key] = entry
	}
	entry.users++
	s.mu.Unlock()

	entry.mu.Lock()

	return func() {
		entry.mu.Unlock()

		s.mu.Lock()
		entry.users--
		if entry.users <= 0 {
			if current, ok := s.entries[key]; ok && current == entry {
				delete(s.entries, key)
			}
		}
		s.mu.Unlock()
	}
}

// Pending 返回某个键上的使用者数量。
//
// 对应 pending。
func (s *Serializer) Pending(key string) int {
	if key == "" {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if entry, ok := s.entries[key]; ok {
		return entry.users
	}
	return 0
}

// Reset 清空全部条目。
//
// 对应 reset。**只用于测试与进程退出**：清空正在使用的锁
// 会让新的请求拿到不同的锁，串行化失效。
func (s *Serializer) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries = map[string]*serializerEntry{}
}

// Size 返回当前的条目数。
func (s *Serializer) Size() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.entries)
}

// NormalizeCaseKey 把路径归一化成可比较的键（不做绝对化）。
//
// 用于测试与不需要工作区上下文的场景。
func NormalizeCaseKey(path string) string {
	return strings.ToLower(filepath.Clean(path))
}

// isWindowsPath 判断是否 Windows 风格路径。
func isWindowsPath(path string) bool {
	return strings.Contains(path, `\`) || (len(path) > 1 && path[1] == ':')
}
