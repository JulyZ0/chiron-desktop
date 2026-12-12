package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// 检查点「plain（非 git）还原」的核心逻辑。
//
// 对应 Python `app/agent/checkpoint_service.restore_plain_directory`：
//
//  1. 目标 = 清单（rel → sha256），空摘要的条目忽略
//  2. 当前 = 扫一遍工作区算出的清单
//  3. 目标有、当前不同（或缺失）→ **写**；当前有、目标没有 → **删或跳过**
//  4. 受保护的路径（PROTECTED_GLOBS）**永不删除**，只记进 protected_removed
//  5. 写入走「临时文件 + rename」，避免用户看到半截文件
//
// 为什么先把这段单独做出来：它是纯文件操作，能完整测到；而 git 分支还要接
// 影子仓库、索引与 intent 文件，混在一起做容易写成"两半都不完整"。
//
// **顺序**：先写后删。反过来先删的话，一旦后续写入失败，用户既丢了旧文件
// 也没拿到新文件——那是最坏的结果。
const (
	// PlainRestoreTempPrefix 是写入时临时文件的前缀。
	PlainRestoreTempPrefix = ".chiron-restore-"
	// PlainRestoreDefaultMode 是新建文件的权限。
	PlainRestoreDefaultMode os.FileMode = 0o644
)

// ProtectedGlobs 是「永不删除」的路径模式（相对工作区，匹配文件名或任意层级）。
//
// 与 Python 的 `PROTECTED_GLOBS` 对齐的最小集合：版本库内部、Chiron 自己的
// 状态目录、以及常见的密钥文件名。删这些文件没有任何还原收益，只有风险。
var ProtectedGlobs = []string{
	".git",
	".git/*",
	".chiron",
	".chiron/*",
	".env",
	".env.*",
	"*.pem",
	"*.key",
}

// PlainRestoreOptions 是一次 plain 还原的输入。
type PlainRestoreOptions struct {
	// Root 是工作区根（绝对路径）。
	Root string
	// Manifest 是 rel → sha256。
	Manifest map[string]string
	// StoreRoot 是未跟踪文件的内容寻址存储根（`<state_dir>/untracked`）。
	StoreRoot string
	// Paths 非空时只处理这些相对路径。
	Paths []string
	// AllowDelete 为 true 才删除"当前有、目标没有"的文件。
	AllowDelete bool
	// ProtectedGlobs 为空时用 ProtectedGlobs。
	ProtectedGlobs []string
}

// PlainRestoreFailure 是一次失败。
type PlainRestoreFailure struct {
	Path  string
	Error string
}

// PlainRestoreResult 是一次还原的结果。
type PlainRestoreResult struct {
	Written          []string
	Added            []string
	Deleted          []string
	PrunedDirs       []string
	SkippedRemoved   []string
	ProtectedRemoved []string
	Failed           []PlainRestoreFailure
}

// Dict 转成对外映射（键名与 Python `RestoreResult` 对齐）。
func (r PlainRestoreResult) Dict() map[string]any {
	return map[string]any{
		"written":           append([]string{}, r.Written...),
		"added":             append([]string{}, r.Added...),
		"deleted":           append([]string{}, r.Deleted...),
		"pruned_dirs":       append([]string{}, r.PrunedDirs...),
		"skipped_removed":   append([]string{}, r.SkippedRemoved...),
		"protected_removed": append([]string{}, r.ProtectedRemoved...),
		"failed":            r.failureDicts(),
	}
}

func (r PlainRestoreResult) failureDicts() []map[string]any {
	out := make([]map[string]any, 0, len(r.Failed))
	for _, item := range r.Failed {
		out = append(out, map[string]any{"path": item.Path, "error": item.Error})
	}
	return out
}

// RestorePlainDirectory 按清单把工作区还原成快照状态。
func RestorePlainDirectory(opts PlainRestoreOptions) PlainRestoreResult {
	result := PlainRestoreResult{}
	root := strings.TrimSpace(opts.Root)
	if root == "" {
		result.Failed = append(result.Failed, PlainRestoreFailure{Path: ".", Error: "empty root"})
		return result
	}

	protected := opts.ProtectedGlobs
	if len(protected) == 0 {
		protected = ProtectedGlobs
	}

	target := make(map[string]string, len(opts.Manifest))
	for path, digest := range opts.Manifest {
		normalized := NormalizeCheckpointPath(path)
		if normalized == "" || digest == "" {
			continue
		}
		target[normalized] = digest
	}

	current, protectedSeen := plainManifest(root, protected)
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

	// 当前有、目标没有 → 删或跳过；受保护的单独记账。
	removedCandidates := make([]string, 0)
	for path := range current {
		if _, exists := target[path]; exists {
			continue
		}
		removedCandidates = append(removedCandidates, path)
	}
	// 受保护路径**不进 current**（扫描时跳过，省一次哈希），但仍要告诉调用方
	// "这些文件不会被删"——否则前端会以为还原把 .env 也一起清掉了。
	for path := range protectedSeen {
		if _, exists := target[path]; exists {
			continue
		}
		result.ProtectedRemoved = append(result.ProtectedRemoved, path)
	}
	sort.Strings(removedCandidates)
	sort.Strings(result.ProtectedRemoved)

	// 目标有、内容不同（或缺失）→ 写。
	todo := make([]string, 0, len(target))
	for path, digest := range target {
		if !filter(path) {
			continue
		}
		if current[path] == digest {
			continue
		}
		todo = append(todo, path)
	}
	sort.Strings(todo)

	for _, rel := range todo {
		existed := false
		if _, ok := current[rel]; ok {
			existed = true
		}
		if err := writeBlobFromStore(root, rel, target[rel], opts.StoreRoot); err != nil {
			result.Failed = append(result.Failed, PlainRestoreFailure{Path: rel, Error: err.Error()})
			continue
		}
		if existed {
			result.Written = append(result.Written, rel)
		} else {
			result.Added = append(result.Added, rel)
		}
	}

	if opts.AllowDelete {
		for _, rel := range removedCandidates {
			if !filter(rel) {
				continue
			}
			abs := filepath.Join(root, filepath.FromSlash(rel))
			if err := os.Remove(abs); err != nil {
				if os.IsNotExist(err) {
					continue
				}
				result.Failed = append(result.Failed, PlainRestoreFailure{Path: rel, Error: err.Error()})
				continue
			}
			result.Deleted = append(result.Deleted, rel)
		}
		result.PrunedDirs = pruneEmptyDirs(root, result.Deleted)
	} else {
		for _, rel := range removedCandidates {
			if filter(rel) {
				result.SkippedRemoved = append(result.SkippedRemoved, rel)
			}
		}
	}

	return result
}

// PreviewPlainRestore 与 RestorePlainDirectory 走同一套分类，但**不落盘**：
// 给检查点预演（diff 预览）用。`Deleted` 表示"若允许删除，这些文件会被删"。
func PreviewPlainRestore(opts PlainRestoreOptions) PlainRestoreResult {
	result := PlainRestoreResult{}
	root := strings.TrimSpace(opts.Root)
	if root == "" {
		result.Failed = append(result.Failed, PlainRestoreFailure{Path: ".", Error: "empty root"})
		return result
	}

	protected := opts.ProtectedGlobs
	if len(protected) == 0 {
		protected = ProtectedGlobs
	}

	target := make(map[string]string, len(opts.Manifest))
	for path, digest := range opts.Manifest {
		normalized := NormalizeCheckpointPath(path)
		if normalized == "" || digest == "" {
			continue
		}
		target[normalized] = digest
	}

	current, protectedSeen := plainManifest(root, protected)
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

	result.Deleted = make([]string, 0)
	for path := range current {
		if _, exists := target[path]; exists || !filter(path) {
			continue
		}
		result.Deleted = append(result.Deleted, path)
	}
	for path := range protectedSeen {
		if _, exists := target[path]; exists {
			continue
		}
		result.ProtectedRemoved = append(result.ProtectedRemoved, path)
	}
	sort.Strings(result.Deleted)
	sort.Strings(result.ProtectedRemoved)

	for path, digest := range target {
		if !filter(path) || current[path] == digest {
			continue
		}
		if _, ok := current[path]; ok {
			result.Written = append(result.Written, path)
		} else {
			result.Added = append(result.Added, path)
		}
	}
	sort.Strings(result.Written)
	sort.Strings(result.Added)
	return result
}

// plainManifest 扫工作区算出 rel → sha256。
//
// 跳过：受保护路径、`.git` 目录内部、以及**超过上限的文件**（避免为了
// 比对摘要把几个 GB 的模型文件读一遍）。
func plainManifest(root string, protected []string) (map[string]string, map[string]struct{}) {
	out := map[string]string{}
	protectedSeen := map[string]struct{}{}
	_ = filepath.WalkDir(root, func(current string, entry os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, relErr := filepath.Rel(root, current)
		if relErr != nil {
			return nil
		}
		slashRel := filepath.ToSlash(rel)
		if slashRel == "." {
			return nil
		}
		if IsCheckpointExcluded(slashRel, protected) {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			// 受保护**文件**单独记一笔（不哈希内容），用于回报 protected_removed。
			protectedSeen[slashRel] = struct{}{}
			return nil
		}
		if entry.IsDir() || !entry.Type().IsRegular() {
			return nil
		}
		info, infoErr := entry.Info()
		if infoErr != nil {
			return nil
		}
		if info.Size() > DefaultCheckpointLimits().MaxFileBytes {
			return nil
		}
		digest, digestErr := fileSHA256(current)
		if digestErr != nil {
			return nil
		}
		out[slashRel] = digest
		return nil
	})
	return out, protectedSeen
}

// writeBlobFromStore 从 CAS store 取内容并原子写入目标路径。
func writeBlobFromStore(root, rel, digest, storeRoot string) error {
	blob, err := readBlobFromStore(storeRoot, digest)
	if err != nil {
		return err
	}
	dest := filepath.Join(root, filepath.FromSlash(rel))
	if mkErr := os.MkdirAll(filepath.Dir(dest), 0o755); mkErr != nil {
		return mkErr
	}
	mode := PlainRestoreDefaultMode
	if info, statErr := os.Stat(dest); statErr == nil {
		mode = info.Mode().Perm()
	}
	temp, tempErr := os.CreateTemp(filepath.Dir(dest), PlainRestoreTempPrefix+"*")
	if tempErr != nil {
		return tempErr
	}
	tempName := temp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tempName)
		}
	}()
	if _, writeErr := temp.Write(blob); writeErr != nil {
		_ = temp.Close()
		return writeErr
	}
	if closeErr := temp.Close(); closeErr != nil {
		return closeErr
	}
	if chmodErr := os.Chmod(tempName, mode); chmodErr != nil {
		return chmodErr
	}
	if renameErr := os.Rename(tempName, dest); renameErr != nil {
		return renameErr
	}
	cleanup = false
	return nil
}

// readBlobFromStore 按内容寻址读一个未跟踪文件。
//
// 存储布局是 `<store_root>/<digest[:2]>/<digest[2:]>`——与
// `IterCheckpointStoreFiles` 的扫描规则一致，两处必须同步。
func readBlobFromStore(storeRoot, digest string) ([]byte, error) {
	if len(digest) < 3 {
		return nil, fmt.Errorf("invalid digest: %s", digest)
	}
	path := filepath.Join(storeRoot, digest[:2], digest[2:])
	blob, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("checkpoint blob missing: %w", err)
	}
	sum := sha256.Sum256(blob)
	if hex.EncodeToString(sum[:]) != digest {
		return nil, fmt.Errorf("checkpoint blob digest mismatch for %s", digest)
	}
	return blob, nil
}

// fileSHA256 算一个文件的 sha256。
func fileSHA256(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// pruneEmptyDirs 自底向上删掉变空的目录，返回被删掉的相对路径。
//
// **只删因为本次删除而变空的目录**：从被删文件所在目录往上走，
// 遇到第一个非空目录就停。
func pruneEmptyDirs(root string, deleted []string) []string {
	if len(deleted) == 0 {
		return nil
	}
	seen := map[string]struct{}{}
	candidates := make([]string, 0, len(deleted))
	for _, rel := range deleted {
		dir := filepath.ToSlash(filepath.Dir(filepath.FromSlash(rel)))
		for dir != "." && dir != "/" && dir != "" {
			if _, ok := seen[dir]; ok {
				break
			}
			seen[dir] = struct{}{}
			candidates = append(candidates, dir)
			dir = filepath.ToSlash(filepath.Dir(filepath.FromSlash(dir)))
		}
	}
	// 深的先删。
	sort.Slice(candidates, func(i, j int) bool {
		return len(candidates[i]) > len(candidates[j])
	})

	pruned := make([]string, 0)
	for _, rel := range candidates {
		abs := filepath.Join(root, filepath.FromSlash(rel))
		entries, err := os.ReadDir(abs)
		if err != nil || len(entries) > 0 {
			continue
		}
		if removeErr := os.Remove(abs); removeErr == nil {
			pruned = append(pruned, rel)
		}
	}
	return pruned
}
