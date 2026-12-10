package runtime

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// multi-root / monorepo 支持（见 docs/plans.md §6.1，用户 D 的场景）。
//
// 一个仓库里多个子项目各自要求不同版本时，"工作区一个 profile"必然打架。
// 规则只有一条关键：**cwd 归属取最长前缀匹配**（最深的那个），
// 否则 `services/api-common` 下的命令会误命中山 `services/api` 的运行时。

// RootsConfig 是 `.chiron/runtimes.json` 里的 roots 段。
type RootsConfig struct {
	// Roots 的键是**相对工作区根**的路径（统一用 `/`）。
	Roots map[string]map[string]string `json:"roots"`
}

// RootEntry 是一个已声明的根。
type RootEntry struct {
	// Relative 是相对工作区的路径（`/` 分隔，已归一化）。
	Relative string
	// Absolute 是绝对路径。
	Absolute string
	// Runtimes 是该根声明的 kind → 约束。
	Runtimes map[string]string
}

// ReadRootsConfig 读 roots 段；不存在返回空配置。
func ReadRootsConfig(workspace string) (RootsConfig, error) {
	path := filepath.Join(workspace, chironDirName, fileChironRuntimes)
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return RootsConfig{}, nil
		}
		return RootsConfig{}, err
	}
	var config RootsConfig
	if err := json.Unmarshal(raw, &config); err != nil {
		return RootsConfig{}, fmt.Errorf("`.chiron/runtimes.json` 不是合法 JSON：%w", err)
	}
	return config, nil
}

// RootEntries 把配置展开成绝对路径列表，按路径长度**降序**（最深的在前）。
func RootEntries(workspace string, config RootsConfig) []RootEntry {
	out := make([]RootEntry, 0, len(config.Roots))
	for relative, runtimes := range config.Roots {
		cleaned := normalizeRelativeRoot(relative)
		absolute := filepath.Join(workspace, filepath.FromSlash(cleaned))
		out = append(out, RootEntry{Relative: cleaned, Absolute: absolute, Runtimes: runtimes})
	}
	sort.Slice(out, func(a, b int) bool {
		if len(out[a].Absolute) != len(out[b].Absolute) {
			return len(out[a].Absolute) > len(out[b].Absolute)
		}
		return out[a].Relative < out[b].Relative
	})
	return out
}

// AttributeRoot 找出 cwd 属于哪个已声明根（最长前缀）。
//
// 返回 matched=false 表示不在任何根内 —— 调用方应当回落到工作区默认 profile，
// 并**在结果里注明**（不能装作命中了，否则 agent 会以为自己在子项目环境里）。
func AttributeRoot(cwd string, entries []RootEntry) (RootEntry, bool) {
	target := normalizePath(cwd)
	if target == "" {
		return RootEntry{}, false
	}
	for _, entry := range entries {
		root := normalizePath(entry.Absolute)
		if root == "" {
			continue
		}
		if target == root || isParent(root, target) {
			return entry, true
		}
	}
	return RootEntry{}, false
}

// DetectForRoot 在某个根目录下探测需求。
//
// 与 `DetectRequirements(workspace)` 的区别：只读该根自己的声明文件，
// 不继承工作区根的（否则 monorepo 里每个子项目都会被根目录的 `.python-version` 覆盖）。
func DetectForRoot(workspace string, entry RootEntry) []Detected {
	if entry.Absolute == "" {
		return nil
	}
	detected := DetectRequirements(entry.Absolute)
	// 该根的显式声明（roots 段）优先级最高，覆盖探测结果。
	for key, value := range entry.Runtimes {
		kind, err := ParseKind(key)
		if err != nil || strings.TrimSpace(value) == "" {
			continue
		}
		detected = replaceKind(detected, Detected{
			Kind: kind, Constraint: strings.TrimSpace(value),
			Source: filepath.ToSlash(filepath.Join(chironDirName, fileChironRuntimes)) +
				"#roots." + entry.Relative + "." + key,
			Explicit: true,
		})
	}
	sortDetected(detected)
	return detected
}

// replaceKind 替换（或加入）某个 kind 的探测结果。
func replaceKind(items []Detected, replacement Detected) []Detected {
	for index := range items {
		if items[index].Kind == replacement.Kind {
			items[index] = replacement
			return items
		}
	}
	return append(items, replacement)
}

// sortDetected 按固定 kind 次序排序。
func sortDetected(items []Detected) {
	sort.SliceStable(items, func(a, b int) bool {
		return kindOrder(string(items[a].Kind)) < kindOrder(string(items[b].Kind))
	})
}

// normalizeRelativeRoot 归一化相对根路径：去掉 `./` 前缀、统一 `/`、去掉结尾斜杠。
func normalizeRelativeRoot(relative string) string {
	cleaned := strings.TrimSpace(relative)
	cleaned = strings.ReplaceAll(cleaned, `\`, "/")
	cleaned = strings.TrimPrefix(cleaned, "./")
	cleaned = strings.Trim(cleaned, "/")
	if cleaned == "" {
		return "."
	}
	return cleaned
}

// ProfileKeyForRoot 返回某个根的 profile 键（每个根独立 env 目录）。
func ProfileKeyForRoot(workspace, rootRelative string) string {
	cleaned := normalizeRelativeRoot(rootRelative)
	if cleaned == "." {
		return DefaultProfileKey
	}
	return ProfileKey(cleaned)
}
