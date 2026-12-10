package agent

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// git 后端的检查点还原。
//
// 对应 Python `git_checkpoint.restore` 的**核心行为**（不含 LFS/稀疏检出/属性过滤器）：
// 从目标 tree 里逐个取 blob，与工作区内容比较后原子写回；`allow_delete` 时删掉
// tree 里没有的文件，受保护路径永远不删。
//
// **与 plain 还原的关系**：流程同构（写 → 删 → 清理空目录），差别只在
// "内容从哪来"：plain 从 CAS 取，git 从 `git cat-file` 取。所以返回同一个
// `PlainRestoreResult` 形状，前端不需要按后端分叉解析。
//
// 没做的部分（明确记录，不假装支持）：
//   - Git LFS：Python 会尝试 `lfs fetch` 后重取。Go 侧直接报该文件失败。
//   - 稀疏检出 cone 之外的文件：Python 会跳过并单独回报。Go 侧照常写。
//   - `filter_overrides` / `trust_filters`：属性驱动的过滤器一律不执行
//     （`--no-filters` 语义），避免用户仓库里的 filter 命令在我们的进程里跑。

// GitRestoreOptions 是 git 后端还原的入参。
type GitRestoreOptions struct {
	Root        string
	TreeSHA     string
	Paths       []string
	AllowDelete bool
}

// GitTreeEntry 是 tree 里的一项。
type GitTreeEntry struct {
	Path string
	Mode string
	Size int64
}

// GitTreeEntries 列出 tree 里的文件（跳过子模块与符号链接以外的特殊类型）。
func GitTreeEntries(root, treeSHA string) ([]GitTreeEntry, error) {
	if strings.TrimSpace(treeSHA) == "" {
		return nil, fmt.Errorf("empty tree sha")
	}
	out, err := runGitCaptured(root, "ls-tree", "-r", "-l", treeSHA)
	if err != nil {
		return nil, err
	}
	entries := make([]GitTreeEntry, 0, 32)
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		// 形如：100644 blob abcd1234   123\tpath/to/file
		tab := strings.Index(line, "\t")
		if tab < 0 {
			continue
		}
		meta := strings.Fields(line[:tab])
		if len(meta) < 3 {
			continue
		}
		mode := meta[0]
		// 160000 是子模块（gitlink），没有可读 blob。
		if mode == "160000" {
			continue
		}
		var size int64
		if parsed, parseErr := strconv.ParseInt(meta[3-1], 10, 64); parseErr == nil {
			size = parsed
		}
		entries = append(entries, GitTreeEntry{
			Path: filepath.ToSlash(line[tab+1:]),
			Mode: mode,
			Size: size,
		})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })
	return entries, nil
}

// ReadGitBlob 读取 tree 里某个文件的内容。
//
// 用 `<tree>:<path>` 形式挑对象，不碰工作区也不碰索引。
func ReadGitBlob(root, treeSHA, rel string) ([]byte, error) {
	spec := treeSHA + ":" + filepath.ToSlash(rel)
	out, err := runGitCaptured(root, "cat-file", "blob", spec)
	if err != nil {
		return nil, fmt.Errorf("read blob %s: %w", rel, err)
	}
	return out, nil
}

// RestoreGitTree 把工作区还原成 tree 的状态。
func RestoreGitTree(opts GitRestoreOptions) (PlainRestoreResult, error) {
	result := PlainRestoreResult{}
	root := strings.TrimSpace(opts.Root)
	if root == "" {
		return result, fmt.Errorf("empty root")
	}
	if strings.TrimSpace(opts.TreeSHA) == "" {
		return result, fmt.Errorf("empty tree sha")
	}

	entries, err := GitTreeEntries(root, opts.TreeSHA)
	if err != nil {
		return result, fmt.Errorf("list tree: %w", err)
	}
	target := make(map[string]GitTreeEntry, len(entries))
	for _, entry := range entries {
		if IsCheckpointExcluded(entry.Path, ProtectedGlobs) {
			// tree 里真有受保护文件时**不写也不删**：写下等于还原出一个密钥文件。
			result.ProtectedRemoved = append(result.ProtectedRemoved, entry.Path)
			continue
		}
		target[entry.Path] = entry
	}
	sort.Strings(result.ProtectedRemoved)

	current, protectedSeen := plainManifest(root, ProtectedGlobs)
	for path := range protectedSeen {
		if _, inTarget := target[path]; !inTarget {
			result.ProtectedRemoved = append(result.ProtectedRemoved, path)
		}
	}
	sort.Strings(result.ProtectedRemoved)
	result.ProtectedRemoved = dedupeStrings(result.ProtectedRemoved)

	wanted := make(map[string]struct{}, len(opts.Paths))
	for _, path := range opts.Paths {
		if normalized := NormalizeCheckpointPath(path); normalized != "" {
			wanted[normalized] = struct{}{}
		}
	}
	filter := func(path string) bool {
		if len(wanted) == 0 {
			return true
		}
		_, ok := wanted[path]
		return ok
	}

	// 写：内容不同才动，避免无谓的 mtime 抖动。
	todo := make([]string, 0, len(target))
	for path := range target {
		if !filter(path) {
			continue
		}
		todo = append(todo, path)
	}
	sort.Strings(todo)
	for _, rel := range todo {
		_, existed := current[rel]
		blob, readErr := ReadGitBlob(root, opts.TreeSHA, rel)
		if readErr != nil {
			result.Failed = append(result.Failed, PlainRestoreFailure{
				Path: rel, Error: readErr.Error()})
			continue
		}
		abs := filepath.Join(root, filepath.FromSlash(rel))
		if existing, statErr := os.ReadFile(abs); statErr == nil && bytes.Equal(existing, blob) {
			continue // 内容一致，不写
		}
		if writeErr := writeBytesAtomic(abs, blob); writeErr != nil {
			result.Failed = append(result.Failed, PlainRestoreFailure{
				Path: rel, Error: writeErr.Error()})
			continue
		}
		if existed {
			result.Written = append(result.Written, rel)
		} else {
			result.Added = append(result.Added, rel)
		}
	}

	// 删：tree 里没有的（受保护的已在 current 里被排除）。
	removed := make([]string, 0)
	for path := range current {
		if _, inTarget := target[path]; inTarget {
			continue
		}
		removed = append(removed, path)
	}
	sort.Strings(removed)
	if opts.AllowDelete {
		for _, rel := range removed {
			if !filter(rel) {
				continue
			}
			abs := filepath.Join(root, filepath.FromSlash(rel))
			if delErr := os.Remove(abs); delErr != nil {
				if os.IsNotExist(delErr) {
					continue
				}
				result.Failed = append(result.Failed, PlainRestoreFailure{
					Path: rel, Error: delErr.Error()})
				continue
			}
			result.Deleted = append(result.Deleted, rel)
		}
		result.PrunedDirs = pruneEmptyDirs(root, result.Deleted)
	} else {
		for _, rel := range removed {
			if filter(rel) {
				result.SkippedRemoved = append(result.SkippedRemoved, rel)
			}
		}
	}

	return result, nil
}

// writeBytesAtomic 原子写文件（临时文件 + rename），保留已有文件权限。
func writeBytesAtomic(dest string, content []byte) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	mode := PlainRestoreDefaultMode
	if info, err := os.Stat(dest); err == nil {
		mode = info.Mode().Perm()
	}
	temp, err := os.CreateTemp(filepath.Dir(dest), PlainRestoreTempPrefix+"*")
	if err != nil {
		return err
	}
	tempName := temp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tempName)
		}
	}()
	if _, err := temp.Write(content); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tempName, mode); err != nil {
		return err
	}
	if err := os.Rename(tempName, dest); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// dedupeStrings 去重（保序）。
func dedupeStrings(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}
