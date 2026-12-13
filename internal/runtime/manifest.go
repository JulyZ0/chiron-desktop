// Package runtime 管理受管运行时：清单解析、安装、解析与环境注入。
//
// 安全边界（与 docs/plans.md §10 一致）：
//   - 只接受发布清单（index.json）里的 kind/version，不接受任意 URL；
//   - sha256 必填，缺一即视为非法清单；
//   - root/entry/path_dirs 必须是清单内的相对路径，拒绝 .. 与绝对路径。
package runtime

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// IndexSchema 是本实现支持的清单版本。
const IndexSchema = 1

// Index 是 runtimes/index.json 的结构，由 cmd/runtime-index 生成。
type Index struct {
	Schema   int      `json:"schema"`
	BaseURL  string   `json:"base_url"`
	Runtimes []Record `json:"runtimes"`
}

// Record 是一条可安装的运行时（或子组件）记录。
type Record struct {
	Kind      string            `json:"kind"`
	Name      string            `json:"name,omitempty"`
	Version   string            `json:"version"`
	Platform  string            `json:"platform"`
	File      string            `json:"file"`
	SHA256    string            `json:"sha256"`
	SizeBytes int64             `json:"size_bytes"`
	Root      string            `json:"root"`
	Entry     string            `json:"entry"`
	PathDirs  []string          `json:"path_dirs"`
	Source    string            `json:"source"`
	Env       map[string]string `json:"env,omitempty"`
	LTS       bool              `json:"lts,omitempty"`
}

// LoadIndex 从磁盘读取并校验清单。
func LoadIndex(path string) (Index, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Index{}, fmt.Errorf("读取运行时清单失败：%w", err)
	}
	return ParseIndex(data)
}

// ParseIndex 解析并校验清单。校验是 fail-closed 的：任何一条不合法都整体拒绝。
func ParseIndex(data []byte) (Index, error) {
	var index Index
	if err := json.Unmarshal(data, &index); err != nil {
		return Index{}, fmt.Errorf("解析运行时清单失败：%w", err)
	}
	if index.Schema != IndexSchema {
		return Index{}, fmt.Errorf("运行时清单 schema=%d，本实现只支持 %d", index.Schema, IndexSchema)
	}
	if len(index.Runtimes) == 0 {
		return Index{}, errors.New("运行时清单为空")
	}
	if strings.TrimSpace(index.BaseURL) != "" {
		if _, err := parseHTTPURL(index.BaseURL); err != nil {
			return Index{}, fmt.Errorf("base_url 不合法：%w", err)
		}
	}
	seen := make(map[string]bool, len(index.Runtimes))
	for i := range index.Runtimes {
		record := &index.Runtimes[i]
		if err := record.Validate(); err != nil {
			return Index{}, fmt.Errorf("第 %d 条运行时清单无效：%w", i+1, err)
		}
		key := record.Key()
		if seen[key] {
			return Index{}, fmt.Errorf("运行时清单重复：%s", key)
		}
		seen[key] = true
	}
	return index, nil
}

// Validate 校验单条记录。sha256 必须是 64 位十六进制。
func (r Record) Validate() error {
	if strings.TrimSpace(r.Kind) == "" {
		return errors.New("kind 为空")
	}
	if strings.TrimSpace(r.Version) == "" {
		return errors.New("version 为空")
	}
	if strings.TrimSpace(r.Platform) == "" {
		return errors.New("platform 为空")
	}
	if strings.TrimSpace(r.File) == "" {
		return errors.New("file 为空")
	}
	if strings.TrimSpace(r.Entry) == "" {
		return errors.New("entry 为空")
	}
	hash := strings.TrimSpace(r.SHA256)
	if len(hash) != 64 {
		return fmt.Errorf("sha256 必须是 64 位十六进制，实际长度 %d", len(hash))
	}
	if _, err := hex.DecodeString(hash); err != nil {
		return fmt.Errorf("sha256 不是合法十六进制：%w", err)
	}
	if err := safeRel(r.File); err != nil {
		return fmt.Errorf("file %w", err)
	}
	if err := safeRel(r.Entry); err != nil {
		return fmt.Errorf("entry %w", err)
	}
	if r.Root != "" {
		if err := safeRel(r.Root); err != nil {
			return fmt.Errorf("root %w", err)
		}
	}
	for _, dir := range r.PathDirs {
		if err := safeRel(dir); err != nil {
			return fmt.Errorf("path_dirs %q %w", dir, err)
		}
	}
	if strings.TrimSpace(r.Source) != "" {
		if _, err := parseHTTPURL(r.Source); err != nil {
			return fmt.Errorf("source 不合法：%w", err)
		}
	}
	return nil
}

// Key 是 (kind, version, platform) 的稳定键。
func (r Record) Key() string {
	key := r.Kind + "@" + r.Version + "/" + r.Platform
	if r.Name != "" {
		key += "#" + r.Name
	}
	return key
}

// ArchiveName 是下载到 .download 的本地文件名。
func (r Record) ArchiveName() string {
	return filepath.Base(filepath.FromSlash(r.File))
}

// RootDir 返回解包后的运行时根目录（绝对）。
func (r Record) RootDir(targetDir string) string {
	if strings.TrimSpace(r.Root) == "" {
		return targetDir
	}
	return filepath.Join(targetDir, filepath.FromSlash(r.Root))
}

// EntryPath 返回最终可执行文件路径（绝对）。
func (r Record) EntryPath(targetDir string) string {
	return filepath.Join(r.RootDir(targetDir), filepath.FromSlash(r.Entry))
}

// PathDirsOrDot 返回 path_dirs；为空时回落到 "."。
func (r Record) PathDirsOrDot() []string {
	if len(r.PathDirs) == 0 {
		return []string{"."}
	}
	out := make([]string, 0, len(r.PathDirs))
	for _, dir := range r.PathDirs {
		if strings.TrimSpace(dir) == "" {
			continue
		}
		out = append(out, dir)
	}
	if len(out) == 0 {
		return []string{"."}
	}
	return out
}

// EnvFor 展开声明里的 {root} 占位。
func (r Record) EnvFor(targetDir string) map[string]string {
	if len(r.Env) == 0 {
		return nil
	}
	root := r.RootDir(targetDir)
	out := make(map[string]string, len(r.Env))
	for key, value := range r.Env {
		out[key] = strings.ReplaceAll(value, "{root}", root)
	}
	return out
}

// Find 按 kind/version 查找记录。
func (i Index) Find(kind, version string) (Record, bool) {
	for _, record := range i.Runtimes {
		// 子组件（Name 非空）走 FindComponent，不能被当成主运行时安装。
		if record.Name != "" {
			continue
		}
		if record.Kind == kind && record.Version == version {
			return record, true
		}
	}
	return Record{}, false
}

// DownloadURL 拼出下载地址。优先 base_url + file（发布方自托管），
// base_url 为空时回落到清单里的 source（上游地址）。
func (i Index) DownloadURL(record Record) (string, error) {
	candidates, err := i.DownloadCandidates(record)
	if err != nil {
		return "", err
	}
	if len(candidates) == 0 {
		return "", errors.New("清单缺少可用的下载地址")
	}
	return candidates[0], nil
}

// DownloadCandidates 按优先级返回可用的下载地址。
//
// 顺序：
//  1. base_url + file：保留清单里的相对目录结构（自托管/CDN 场景）。
//  2. base_url + 文件名：GitHub Release 的附件是**扁平**的——上传
//     `runtimes/python/x.zip` 之后资产名就是 `x.zip`，再拼相对路径必然 404。
//     清单由 cmd/runtime-index 生成、发布流程用 glob 上传，两种布局都存在过，
//     所以下载必须能回落，否则整条安装链会因为 404 变成"装不上"。
//  3. source：上游地址，仅当它是 zip（本实现的解包只吃 zip）。
func (i Index) DownloadCandidates(record Record) ([]string, error) {
	source := strings.TrimSpace(record.Source)
	sourceIsZip := source != "" && strings.EqualFold(filepath.Ext(source), ".zip")
	base := strings.TrimRight(strings.TrimSpace(i.BaseURL), "/")
	if base == "" {
		if source == "" {
			return nil, errors.New("清单缺少 base_url，且该条记录没有 source")
		}
		if _, err := parseHTTPURL(source); err != nil {
			return nil, err
		}
		return []string{source}, nil
	}

	slashed := strings.TrimLeft(filepath.ToSlash(record.File), "/")
	out := make([]string, 0, 3)
	seen := map[string]bool{}
	add := func(raw string) error {
		if raw == "" || seen[raw] {
			return nil
		}
		if _, err := parseHTTPURL(raw); err != nil {
			return err
		}
		seen[raw] = true
		out = append(out, raw)
		return nil
	}
	if err := add(base + "/" + slashed); err != nil {
		return nil, err
	}
	if name := filepath.Base(filepath.FromSlash(record.File)); name != "" && name != slashed {
		if err := add(base + "/" + name); err != nil {
			return nil, err
		}
	}
	if sourceIsZip {
		if err := add(source); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func parseHTTPURL(raw string) (*url.URL, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, err
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, fmt.Errorf("只允许 http/https：%s", raw)
	}
	if parsed.Host == "" {
		return nil, fmt.Errorf("缺少主机名：%s", raw)
	}
	return parsed, nil
}

// safeRel 拒绝绝对路径与 .. 越界。空串合法（root 可以为空）。
func safeRel(p string) error {
	if strings.TrimSpace(p) == "" {
		return nil
	}
	slashed := filepath.ToSlash(p)
	if filepath.IsAbs(p) || strings.HasPrefix(slashed, "/") {
		return fmt.Errorf("不能是绝对路径：%s", p)
	}
	for _, part := range strings.Split(slashed, "/") {
		if part == ".." {
			return fmt.Errorf("不能包含 ..：%s", p)
		}
	}
	return nil
}
