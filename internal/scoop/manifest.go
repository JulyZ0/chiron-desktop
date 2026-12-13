package scoop

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Manifest 是 bucket 里 <app>.json 或安装目录 manifest.json 的最小视图。
// 只保留 Chiron 需要的字段：版本、下载地址/校验、bin、安装脚本标记。
type Manifest struct {
	Version      string                  `json:"version"`
	Description  string                  `json:"description"`
	Homepage     string                  `json:"homepage"`
	License      json.RawMessage         `json:"license"`
	URL          json.RawMessage         `json:"url"`
	Hash         json.RawMessage         `json:"hash"`
	Bin          json.RawMessage         `json:"bin"`
	Architecture map[string]ManifestArch `json:"architecture"`
	Installer    ManifestInstaller       `json:"installer"`
	Depends      json.RawMessage         `json:"depends"`
}

// ManifestArch 是 architecture 下的一个分支（64bit/32bit/arm64）。
type ManifestArch struct {
	URL  json.RawMessage `json:"url"`
	Hash json.RawMessage `json:"hash"`
	Bin  json.RawMessage `json:"bin"`
}

// ManifestInstaller 只标记是否带脚本；脚本内容不解析，也不在预览里展示全文。
type ManifestInstaller struct {
	Script json.RawMessage `json:"script"`
}

// BinEntry 是 manifest bin 里的一条命令映射。
type BinEntry struct {
	// Alias 是 shim 名；为空时取 Path 的文件名。
	Alias string `json:"alias,omitempty"`
	// Path 是相对应用版本目录的路径。
	Path string `json:"path"`
}

// ParseManifest 解析一份 Scoop manifest。空版本视为非法。
func ParseManifest(data []byte) (Manifest, error) {
	var manifest Manifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return Manifest{}, fmt.Errorf("解析 scoop manifest 失败：%w", err)
	}
	manifest.Version = strings.TrimSpace(manifest.Version)
	if manifest.Version == "" {
		return Manifest{}, errors.New("scoop manifest 缺少 version")
	}
	return manifest, nil
}

// LoadManifest 从磁盘读取 manifest。
func LoadManifest(path string) (Manifest, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Manifest{}, fmt.Errorf("读取 scoop manifest %s 失败：%w", path, err)
	}
	return ParseManifest(data)
}

// ManifestHash 返回原始 manifest 字节的 sha256，写进运行时安装记录。
func ManifestHash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// HasScript 判断 manifest 是否包含 installer.script（可能是字符串或数组）。
func (m Manifest) HasScript() bool {
	raw := strings.TrimSpace(string(m.Installer.Script))
	if raw == "" || raw == "null" {
		return false
	}
	var list []any
	if err := json.Unmarshal(m.Installer.Script, &list); err == nil {
		return len(list) > 0
	}
	var text string
	if err := json.Unmarshal(m.Installer.Script, &text); err == nil {
		return strings.TrimSpace(text) != ""
	}
	return true
}

// PreferArch 在存在 architecture 分支时优先取 64bit，其次 arm64/32bit。
// 返回的 URL/Hash/Bin 用来覆盖顶层字段。
func (m Manifest) PreferArch() Manifest {
	if len(m.Architecture) == 0 {
		return m
	}
	for _, key := range []string{"64bit", "arm64", "32bit"} {
		arch, ok := m.Architecture[key]
		if !ok {
			continue
		}
		if len(strings.TrimSpace(string(arch.URL))) > 0 {
			m.URL = arch.URL
		}
		if len(strings.TrimSpace(string(arch.Hash))) > 0 {
			m.Hash = arch.Hash
		}
		if len(strings.TrimSpace(string(arch.Bin))) > 0 {
			m.Bin = arch.Bin
		}
		break
	}
	return m
}

// URLs 展平 url 字段（字符串或字符串数组）。
func (m Manifest) URLs() []string {
	return flattenStrings(m.URL)
}

// Hashes 展平 hash 字段（字符串、字符串数组或对象的值）。
func (m Manifest) Hashes() []string {
	return flattenStrings(m.Hash)
}

// BinEntries 解析 bin 字段。支持 Scoop 的四种写法：
//
//	"bin": "foo.exe"
//	"bin": ["foo.exe", "bar.exe"]
//	"bin": {"alias": "path.exe"}
//	"bin": [["path.exe", "alias"], {"path": "x.exe", "alias": "x"}]
func (m Manifest) BinEntries() ([]BinEntry, error) {
	raw := strings.TrimSpace(string(m.Bin))
	if raw == "" || raw == "null" {
		return nil, nil
	}
	var value any
	if err := json.Unmarshal(m.Bin, &value); err != nil {
		return nil, fmt.Errorf("解析 bin 失败：%w", err)
	}
	var entries []BinEntry
	if err := collectBin(value, &entries, false); err != nil {
		return nil, err
	}
	return entries, nil
}

// collectBin 递归解析 bin 值。nested 用来区分顶层字符串数组
// （每项都是独立命令）和嵌套的 [path, alias] 二元组。
func collectBin(value any, out *[]BinEntry, nested bool) error {
	switch typed := value.(type) {
	case string:
		if strings.TrimSpace(typed) != "" {
			*out = append(*out, BinEntry{Path: typed})
		}
	case []any:
		if nested && len(typed) == 2 {
			if path, ok := typed[0].(string); ok {
				if alias, ok := typed[1].(string); ok && strings.TrimSpace(path) != "" {
					*out = append(*out, BinEntry{Path: path, Alias: alias})
					return nil
				}
			}
		}
		for _, item := range typed {
			if err := collectBin(item, out, true); err != nil {
				return err
			}
		}
	case map[string]any:
		// {"alias": "path"} 或 {"path": "...", "alias": "..."}
		if path, ok := typed["path"].(string); ok {
			alias, _ := typed["alias"].(string)
			if strings.TrimSpace(path) != "" {
				*out = append(*out, BinEntry{Path: path, Alias: alias})
			}
			return nil
		}
		keys := make([]string, 0, len(typed))
		for key := range typed {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, alias := range keys {
			path, ok := typed[alias].(string)
			if !ok || strings.TrimSpace(path) == "" {
				continue
			}
			*out = append(*out, BinEntry{Alias: alias, Path: path})
		}
	default:
		return fmt.Errorf("不支持的 bin 值类型 %T", value)
	}
	return nil
}

// BinDirs 把 bin 条目换算成相对应用版本目录的目录集合。
//
// 只返回目录（命令通常和依赖 DLL 同目录），去重并稳定排序；
// bin 为空时回落到 "."，保证 PATH 里至少有应用根。
func BinDirs(manifest Manifest) ([]string, error) {
	entries, err := manifest.BinEntries()
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return []string{"."}, nil
	}
	seen := make(map[string]bool, len(entries))
	var dirs []string
	for _, entry := range entries {
		dir, err := binDir(entry.Path)
		if err != nil {
			return nil, err
		}
		if !seen[dir] {
			seen[dir] = true
			dirs = append(dirs, dir)
		}
	}
	if len(dirs) == 0 {
		return []string{"."}, nil
	}
	sort.Strings(dirs)
	return dirs, nil
}

// EntryPath 返回第一条 bin 对应的可执行文件（相对版本目录）。
func EntryPath(manifest Manifest) string {
	entries, err := manifest.BinEntries()
	if err != nil || len(entries) == 0 {
		return ""
	}
	clean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(entries[0].Path)))
	if !safeRelative(clean) {
		return ""
	}
	return clean
}

func binDir(raw string) (string, error) {
	slashed := filepath.ToSlash(filepath.Clean(filepath.FromSlash(raw)))
	if !safeRelative(slashed) {
		return "", fmt.Errorf("bin 路径越界：%s", raw)
	}
	dir := filepath.ToSlash(filepath.Dir(slashed))
	if dir == "" {
		dir = "."
	}
	return dir, nil
}

func safeRelative(p string) bool {
	if p == "" || p == "." {
		return true
	}
	if filepath.IsAbs(p) || strings.HasPrefix(p, "/") {
		return false
	}
	for _, part := range strings.Split(filepath.ToSlash(p), "/") {
		if part == ".." {
			return false
		}
	}
	return true
}

func flattenStrings(raw json.RawMessage) []string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	var single string
	if err := json.Unmarshal(raw, &single); err == nil {
		if strings.TrimSpace(single) == "" {
			return nil
		}
		return []string{single}
	}
	var list []string
	if err := json.Unmarshal(raw, &list); err == nil {
		return list
	}
	var object map[string]string
	if err := json.Unmarshal(raw, &object); err == nil {
		keys := make([]string, 0, len(object))
		for key := range object {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		out := make([]string, 0, len(keys))
		for _, key := range keys {
			out = append(out, object[key])
		}
		return out
	}
	return nil
}
