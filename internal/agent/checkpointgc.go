package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	limits "github.com/JulyZ0/chiron-desktop/internal/config/limits"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// 检查点维护的常量。对应 agent/checkpoint_maintenance.py:17 / 267-271 / 301。
const (
	// CheckpointShaPattern 是提交哈希的模式（7 到 64 位十六进制）。
	CheckpointShaPattern = `^[0-9a-f]{7,64}$`
	// CheckpointDigestPattern 是存储文件相对路径的模式（分片/文件名）。
	CheckpointDigestPattern = `^[0-9a-f]{2}/[0-9a-f]{62}$`
	// CheckpointPatchShaPattern 是补丁摘要的模式。
	CheckpointPatchShaPattern = `^[0-9a-f]{64}$`
	// CheckpointDefaultRetentionDays 是默认保留天数。
	CheckpointDefaultRetentionDays = 90
	// CheckpointMaxRetentionDays 是保留天数上限。
	// CheckpointMinUnreferencedAgeSeconds 是未引用文件的硬下限。
	//
	// **3600 秒**：即使把保留天数设成 0，一小时内的文件也不删。
	// 没有这个下限，刚写入的 blob 会在下一次 GC 时被清掉——
	// 那是「写入成功但立刻丢失」的竞态。
	// CheckpointRefPrefix 是检查点引用的前缀。
	CheckpointRefPrefix = "refs/chiron/checkpoints/"
	// CheckpointSecondsPerDay 是一天的秒数。
	CheckpointSecondsPerDay = 86400.0
	// CheckpointPatchRetentionDays 是补丁的默认保留天数。
	CheckpointPatchRetentionDays = 30
	// CheckpointPatchIdMaxChars 是检查点 id 归一后的长度上限。
	CheckpointPatchIdMaxChars = 64
	// CheckpointGcPlannedMax 是报告里列出的计划删除上限。
	//
	// **200**：报告是给人看的，列几千条没人读得完。
)

// CheckpointGcPlannedMax 由 internal/config/limits 管理（config.toml 与环境变量可覆盖）。
var CheckpointGcPlannedMax = limits.Current.CheckpointGcPlannedMax

// CheckpointMinUnreferencedAgeSeconds 由 internal/config/limits 管理（config.toml 与环境变量可覆盖）。
var CheckpointMinUnreferencedAgeSeconds = limits.Current.CheckpointMinUnreferencedAgeSeconds

// 预编译的正则。RE2 兼容（无环视）。

// CheckpointMaxRetentionDays 由 internal/config/limits 管理（config.toml 与环境变量可覆盖）。
var CheckpointMaxRetentionDays = limits.Current.CheckpointMaxRetentionDays
var (
	checkpointShaRegex      = regexp.MustCompile(CheckpointShaPattern)
	checkpointDigestRegex   = regexp.MustCompile(CheckpointDigestPattern)
	checkpointPatchShaRegex = regexp.MustCompile(CheckpointPatchShaPattern)
	checkpointPatchIDUnsafe = regexp.MustCompile(`[^0-9a-zA-Z_-]`)
)

// ValidCheckpointSha 判断提交哈希是否合法。
func ValidCheckpointSha(value string) bool {
	return checkpointShaRegex.MatchString(strings.ToLower(strings.TrimSpace(value)))
}

// ValidCheckpointPatchSha 判断补丁摘要是否合法。
func ValidCheckpointPatchSha(value string) bool {
	return checkpointPatchShaRegex.MatchString(strings.ToLower(strings.TrimSpace(value)))
}

// ---------- 保留期钳制 ----------

// ClampRetentionDays 钳制保留天数。
//
// 对应 `clamp_retention_days`。**三处语义**：
//
//  1. 非数字类型 → 默认 90
//  2. **负数 → 默认 90**（不是 0）
//  3. 超过 3650 → 夹到 3650
//
// 第 2 条要留意：负的天数是配置错误，退回默认值而不是
// 「立即过期」——后者会把整个存储一次清空。
func ClampRetentionDays(value any) int {
	days, ok := coerceRetentionInt(value)
	if !ok {
		return CheckpointDefaultRetentionDays
	}
	if days < 0 {
		return CheckpointDefaultRetentionDays
	}
	if days > CheckpointMaxRetentionDays {
		return CheckpointMaxRetentionDays
	}
	return days
}

// coerceInt 把值转成整数。
//
// 只接受字符串与数字；布尔不算（Python 的 `isinstance(True, int)`
// 为真，但把 `true` 当成「1 天保留期」显然不是调用方的意图）。
func coerceRetentionInt(value any) (int, bool) {
	switch typed := value.(type) {
	case int:
		return typed, true
	case int64:
		return int(typed), true
	case float64:
		if typed != float64(int64(typed)) {
			return 0, false
		}
		return int(typed), true
	case string:
		trimmed := strings.TrimSpace(typed)
		if trimmed == "" {
			return 0, false
		}
		parsed, err := strconv.Atoi(trimmed)
		if err != nil {
			return 0, false
		}
		return parsed, true
	default:
		return 0, false
	}
}

// ---------- 存储文件遍历 ----------

// CheckpointStoreFile 是存储里的一个文件。
type CheckpointStoreFile struct {
	// Digest 是完整的六十四位摘要（分片名 + 文件名）。
	Digest string
	Path   string
	Size   int64
	MTime  float64
}

// IterCheckpointStoreFiles 遍历内容寻址存储。
//
// 对应 `iter_store_files`。**四处校验**：
//
//  1. 根必须是目录
//  2. **只有两字符的分片目录才算**
//  3. **完整相对路径必须匹配 `分片/文件名` 的十六进制形态**
//  4. stat 失败跳过
//
// 第 3 条验的是完整相对路径而不是只验分片名：
// 分片名对但文件名是 `.tmp` 或别的垃圾时，那个文件不该被 GC
// 统计进来——它可能是别的进程正在写的临时文件。
//
// **按摘要排序**让遍历顺序确定。
func IterCheckpointStoreFiles(storeRoot string) []CheckpointStoreFile {
	out := make([]CheckpointStoreFile, 0, 64)
	info, err := os.Stat(storeRoot)
	if err != nil || !info.IsDir() {
		return out
	}

	shards, readErr := os.ReadDir(storeRoot)
	if readErr != nil {
		return out
	}

	for _, shard := range shards {
		if !shard.IsDir() || len(shard.Name()) != 2 {
			continue
		}
		shardPath := filepath.Join(storeRoot, shard.Name())
		entries, shardErr := os.ReadDir(shardPath)
		if shardErr != nil {
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			relative := shard.Name() + "/" + entry.Name()
			if !checkpointDigestRegex.MatchString(relative) {
				continue
			}
			fileInfo, statErr := entry.Info()
			if statErr != nil {
				continue
			}
			out = append(out, CheckpointStoreFile{
				Digest: shard.Name() + entry.Name(),
				Path:   filepath.Join(shardPath, entry.Name()),
				Size:   fileInfo.Size(),
				MTime:  float64(fileInfo.ModTime().UnixNano()) / 1e9,
			})
		}
	}

	sort.SliceStable(out, func(i, j int) bool {
		return out[i].Digest < out[j].Digest
	})
	return out
}

// ---------- GC 计划 ----------

// CheckpointGcCandidates 是一次 GC 的候选。
type CheckpointGcCandidates struct {
	Expired   []CheckpointStoreFile
	KeptYoung int
}

// GcPlanInput 是计划所需的信息。
type GcPlanInput struct {
	// Referenced 是被引用的摘要（来自清单）。
	Referenced []string
	// ManifestDigests 是清单里的全部摘要。
	//
	// **保留但当前未使用**：源实现里这个参数被赋值给
	// `all_manifest` 后立刻 `_ = all_manifest` 丢弃了。
	// 迁移保留这个形状（调用方在传），并在文档里记下这个缺陷：
	// 「被清单引用但已过保留期」的文件会被删掉。
	ManifestDigests []string
	RetentionDays   int
	Now             float64
}

// PlanCheckpointGc 计算哪些存储文件可以删。
//
// 对应 `gc_plan`。**三级判断**：
//
//  1. 摘要被引用 → 跳过
//  2. **`mtime >= cutoff`（保留期边界）→ 保留**
//  3. **`mtime >= now - 3600`（硬下限）→ 保留**
//
// 第 3 条是独立于保留期的：保留期设成 0 时它仍然生效。
// 两个条件是「或」关系——任一满足就保留。
func PlanCheckpointGc(storeRoot string, input GcPlanInput) CheckpointGcCandidates {
	live := make(map[string]struct{}, len(input.Referenced))
	for _, digest := range input.Referenced {
		if digest != "" {
			live[digest] = struct{}{}
		}
	}

	now := input.Now
	if now <= 0 {
		now = float64(time.Now().UnixNano()) / 1e9
	}
	cutoff := now - float64(ClampRetentionDays(input.RetentionDays))*CheckpointSecondsPerDay
	floorCutoff := now - CheckpointMinUnreferencedAgeSeconds

	out := CheckpointGcCandidates{}
	for _, item := range IterCheckpointStoreFiles(storeRoot) {
		if _, isLive := live[item.Digest]; isLive {
			continue
		}
		if item.MTime >= cutoff || item.MTime >= floorCutoff {
			out.KeptYoung++
			continue
		}
		out.Expired = append(out.Expired, item)
	}
	return out
}

// ---------- 补丁存储 ----------

// CheckpointPatchDir 返回某个检查点的补丁目录。
//
// 对应 `patch_dir`。**白名单归一并截断**：
// 检查点 id 来自外部输入，只保留字母数字下划线连字符。
//
// 归一后为空 → 报错：那说明 id 里全是非法字符，
// 用空串当目录名会把所有补丁混在一起。
func CheckpointPatchDir(patchRoot, checkpointID string) (string, error) {
	safe := checkpointPatchIDUnsafe.ReplaceAllString(checkpointID, "")
	runes := []rune(safe)
	if len(runes) > CheckpointPatchIdMaxChars {
		safe = string(runes[:CheckpointPatchIdMaxChars])
	}
	if safe == "" {
		return "", fmt.Errorf("invalid checkpoint id for patch store")
	}
	return filepath.Join(patchRoot, safe), nil
}

// PutCheckpointPatch 写入一个补丁。
//
// 对应 `put_patch`。**内容寻址 + 原子替换**：
//
//   - 摘要即文件名，重复写天然幂等（已存在直接返回）
//   - 先写临时文件再 `rename`：直接写目标文件在中途崩溃时
//     会留下半个补丁，而它的大小是对的、摘要却对不上
//
// 空数据返回空串：没有内容就没有补丁，不产生一个空的摘要文件。
func PutCheckpointPatch(patchRoot, checkpointID string, data []byte) (string, error) {
	if len(data) == 0 {
		return "", nil
	}

	folder, err := CheckpointPatchDir(patchRoot, checkpointID)
	if err != nil {
		return "", err
	}
	if mkErr := os.MkdirAll(folder, 0o755); mkErr != nil {
		return "", mkErr
	}

	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])
	destination := filepath.Join(folder, digest)
	if _, statErr := os.Stat(destination); statErr == nil {
		// **已存在 → 幂等返回**
		return digest, nil
	}

	tmpPath := filepath.Join(folder, digest+".tmp")
	writeErr := os.WriteFile(tmpPath, data, 0o644)
	if writeErr == nil {
		writeErr = os.Rename(tmpPath, destination)
	}
	// **无论如何清掉临时文件**（rename 成功后它已不存在）
	_ = os.Remove(tmpPath)
	if writeErr != nil {
		return "", writeErr
	}
	return digest, nil
}

// GetCheckpointPatch 读取一个补丁。
//
// 对应 `get_patch`。**先验摘要形态再读**：
// 非法摘要直接返回 nil，不去拼一个可能逃出目录的路径。
func GetCheckpointPatch(patchRoot, checkpointID, sha string) []byte {
	digest := strings.ToLower(strings.TrimSpace(sha))
	if !ValidCheckpointPatchSha(digest) {
		return nil
	}
	folder, err := CheckpointPatchDir(patchRoot, checkpointID)
	if err != nil {
		return nil
	}
	data, readErr := os.ReadFile(filepath.Join(folder, digest))
	if readErr != nil {
		return nil
	}
	return data
}

// CheckpointPatchGcResult 是补丁 GC 的结果。
type CheckpointPatchGcResult struct {
	Scanned    int
	Deleted    int
	FreedBytes int64
}

// GcCheckpointPatches 清理过期补丁。
//
// 对应 `gc_patches`。**三处语义**：
//
//  1. **`scanned` 统计所有文件**（含未过期的）——它是分母
//  2. `retention_days` 负值按 0 处理（不是默认值）
//  3. **dry run 只累计 freed 不删**，且删完才收空目录
func GcCheckpointPatches(patchRoot string, retentionDays int, dryRun bool,
	now float64) CheckpointPatchGcResult {

	out := CheckpointPatchGcResult{}

	info, err := os.Stat(patchRoot)
	if err != nil || !info.IsDir() {
		return out
	}

	if now <= 0 {
		now = float64(time.Now().UnixNano()) / 1e9
	}
	days := retentionDays
	if days < 0 {
		days = 0
	}
	cutoff := now - float64(days)*CheckpointSecondsPerDay

	var stale []string
	_ = filepath.WalkDir(patchRoot, func(path string, entry os.DirEntry,
		walkFailure error) error {
		if walkFailure != nil || entry.IsDir() {
			return nil
		}
		out.Scanned++
		fileInfo, statErr := entry.Info()
		if statErr != nil {
			return nil
		}
		if float64(fileInfo.ModTime().UnixNano())/1e9 >= cutoff {
			return nil
		}
		out.FreedBytes += fileInfo.Size()
		stale = append(stale, path)
		return nil
	})

	if dryRun {
		return out
	}

	for _, path := range stale {
		if removeErr := os.Remove(path); removeErr != nil {
			continue
		}
		out.Deleted++
	}
	pruneEmptyDirectoriesDeepestFirst(patchRoot)
	return out
}

// pruneEmptyDirectoriesDeepestFirst 自下而上删空目录。
//
// **按路径深度降序**：先删最深的，父目录才可能变空。
// 顺序反了的话第一轮一个都删不掉。
func pruneEmptyDirectoriesDeepestFirst(root string) {
	var directories []string
	_ = filepath.WalkDir(root, func(path string, entry os.DirEntry,
		walkFailure error) error {
		if walkFailure != nil || !entry.IsDir() || path == root {
			return nil
		}
		directories = append(directories, path)
		return nil
	})

	sort.SliceStable(directories, func(i, j int) bool {
		left := strings.Count(filepath.ToSlash(directories[i]), "/")
		right := strings.Count(filepath.ToSlash(directories[j]), "/")
		return left > right
	})

	for _, directory := range directories {
		_ = os.Remove(directory)
	}
}

// ---------- GC 报告 ----------

// CheckpointRefScan 是引用扫描的结果。
type CheckpointRefScan struct {
	Refs      int
	Sessions  []string
	Commits   int
	TreePaths int
	Dangling  []string
}

// CheckpointGcFailure 是一次删除失败。
type CheckpointGcFailure struct {
	Path  string
	Error string
}

// CheckpointGcReport 是一次 GC 的报告。
type CheckpointGcReport struct {
	Scanned      int
	Referenced   int
	Deleted      int
	FreedBytes   int64
	DryRun       bool
	Expired      int
	Orphan       int
	KeptYoung    int
	StoreFiles   int
	StoreBytes   int64
	Refs         int
	Commits      int
	TreePaths    int
	DanglingRefs []string
	Failed       []CheckpointGcFailure
	Planned      []string
}

// AsDict 把报告转成映射。
func (r CheckpointGcReport) AsDict() map[string]any {
	failed := make([]map[string]any, 0, len(r.Failed))
	for _, item := range r.Failed {
		failed = append(failed, map[string]any{"path": item.Path, "error": item.Error})
	}
	return map[string]any{
		"scanned":       r.Scanned,
		"referenced":    r.Referenced,
		"deleted":       r.Deleted,
		"freed_bytes":   r.FreedBytes,
		"dry_run":       r.DryRun,
		"expired":       r.Expired,
		"orphan":        r.Orphan,
		"kept_young":    r.KeptYoung,
		"store_files":   r.StoreFiles,
		"store_bytes":   r.StoreBytes,
		"refs":          r.Refs,
		"commits":       r.Commits,
		"tree_paths":    r.TreePaths,
		"dangling_refs": r.DanglingRefs,
		"failed":        failed,
		"planned":       r.Planned,
	}
}

// CheckpointGcExecuteInput 是执行 GC 的参数。
type CheckpointGcExecuteInput struct {
	StoreRoot       string
	Scan            CheckpointRefScan
	Referenced      []string
	ManifestDigests []string
	RetentionDays   int
	DryRun          bool
	Now             float64
}

// ExecuteCheckpointGc 执行一次 GC。
//
// 对应 `gc_execute`。**三处语义**：
//
//  1. **dry run 时 `Deleted` 仍是「将要删除的数量」**，不是 0
//  2. **`orphan` 只统计过期且不在清单里的**——不是「所有不在清单里的」
//  3. 非 dry run 时 **`FileNotFoundError` 不算失败也不算删除**：
//     那说明别人已经删了，不是我们的错
func ExecuteCheckpointGc(input CheckpointGcExecuteInput) CheckpointGcReport {
	files := IterCheckpointStoreFiles(input.StoreRoot)

	storeBytes := int64(0)
	for _, file := range files {
		storeBytes += file.Size
	}

	plan := PlanCheckpointGc(input.StoreRoot, GcPlanInput{
		Referenced:      input.Referenced,
		ManifestDigests: input.ManifestDigests,
		RetentionDays:   input.RetentionDays,
		Now:             input.Now,
	})

	manifest := make(map[string]struct{}, len(input.ManifestDigests))
	for _, digest := range input.ManifestDigests {
		if digest != "" {
			manifest[digest] = struct{}{}
		}
	}
	orphan := 0
	for _, item := range plan.Expired {
		if _, inManifest := manifest[item.Digest]; !inManifest {
			orphan++
		}
	}

	report := CheckpointGcReport{
		Scanned:      input.Scan.Refs,
		Referenced:   countNonEmpty(input.Referenced),
		DryRun:       input.DryRun,
		Expired:      len(plan.Expired),
		Orphan:       orphan,
		KeptYoung:    plan.KeptYoung,
		StoreFiles:   len(files),
		StoreBytes:   storeBytes,
		Refs:         input.Scan.Refs,
		Commits:      input.Scan.Commits,
		TreePaths:    input.Scan.TreePaths,
		DanglingRefs: input.Scan.Dangling,
	}

	if input.DryRun {
		// **dry run 报的是「将会删除」的数量**
		report.Deleted = len(plan.Expired)
		for _, item := range plan.Expired {
			report.FreedBytes += item.Size
		}
	} else {
		for _, item := range plan.Expired {
			if removeErr := os.Remove(item.Path); removeErr != nil {
				if os.IsNotExist(removeErr) {
					// **别人已经删了：不算失败**
					continue
				}
				report.Failed = append(report.Failed, CheckpointGcFailure{
					Path:  item.Digest,
					Error: removeErr.Error(),
				})
				continue
			}
			report.Deleted++
			report.FreedBytes += item.Size
		}
		pruneShardDirectories(input.StoreRoot)
	}

	limit := CheckpointGcPlannedMax
	if len(plan.Expired) < limit {
		limit = len(plan.Expired)
	}
	report.Planned = make([]string, 0, limit)
	for index := 0; index < limit; index++ {
		report.Planned = append(report.Planned, plan.Expired[index].Digest)
	}
	return report
}

// countNonEmpty 统计非空字符串。
func countNonEmpty(values []string) int {
	count := 0
	for _, value := range values {
		if value != "" {
			count++
		}
	}
	return count
}

// pruneShardDirectories 删掉空的两位分片目录。
func pruneShardDirectories(storeRoot string) {
	entries, err := os.ReadDir(storeRoot)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !entry.IsDir() || len(entry.Name()) != 2 {
			continue
		}
		_ = os.Remove(filepath.Join(storeRoot, entry.Name()))
	}
}

// ---------- 引用名解析 ----------

// CheckpointRefName 是一个检查点引用的解析结果。
type CheckpointRefName struct {
	// Session 是会话 id。
	Session string
	// Seq 是序号。
	Seq int
	// Kind 是种类（如 `auto` / `manual`）。
	Kind string
	// Full 是完整引用名。
	Full string
}

// ParseCheckpointRefName 解析一个检查点引用名。
//
// 对应 `prune_orphan_refs` 里的名字解析。**三段拆分**：
//
//	refs/chiron/checkpoints/<session>/<seq>-<kind>
//	                     └ tail ─┘
//	tail.rpartition("/") → session / leaf
//	leaf.partition("-")  → seq / kind
//
// **`seq` 必须是纯数字**：不是数字的名字不是检查点引用，
// 直接跳过而不是猜一个序号。
func ParseCheckpointRefName(full string) (CheckpointRefName, bool) {
	if !strings.HasPrefix(full, CheckpointRefPrefix) {
		return CheckpointRefName{}, false
	}
	tail := full[len(CheckpointRefPrefix):]
	if tail == "" {
		return CheckpointRefName{}, false
	}

	// 从右边拆：session 可以在中间，但 leaf 一定在最后
	lastSlash := strings.LastIndex(tail, "/")
	if lastSlash < 0 {
		return CheckpointRefName{}, false
	}
	session := tail[:lastSlash]
	leaf := tail[lastSlash+1:]
	if session == "" {
		return CheckpointRefName{}, false
	}

	dash := strings.Index(leaf, "-")
	if dash < 0 {
		return CheckpointRefName{}, false
	}
	seqText := leaf[:dash]
	kind := leaf[dash+1:]
	if kind == "" {
		return CheckpointRefName{}, false
	}
	seq, err := strconv.Atoi(seqText)
	if err != nil || seq < 0 {
		return CheckpointRefName{}, false
	}

	return CheckpointRefName{
		Session: session,
		Seq:     seq,
		Kind:    kind,
		Full:    full,
	}, true
}

// CheckpointRefKey 是「活引用」集合的键。
type CheckpointRefKey struct {
	Session string
	Seq     int
	Kind    string
}

// ShouldPruneCheckpointRef 判断一个引用是否可删。
//
// 对应 `prune_orphan_refs` 的过滤。**三条**：
//
//  1. 在 `liveKeys` 里 → 不删
//  2. **`ts` 非 0 且晚于 cutoff → 不删**
//  3. 否则可删
//
// 第 2 条的 `ts != 0` 前置是**危险的宽容**：git 报不出提交时间时
// `ts` 为 0，此时**不保护**——未知时间被视为可删。
// 保留这个行为但要知道它：一个损坏的引用会被清掉。
func ShouldPruneCheckpointRef(ref CheckpointRefName, commitTimestamp int64,
	liveKeys map[CheckpointRefKey]struct{}, cutoff int64) bool {

	key := CheckpointRefKey{Session: ref.Session, Seq: ref.Seq, Kind: ref.Kind}
	if _, isLive := liveKeys[key]; isLive {
		return false
	}
	if commitTimestamp != 0 && commitTimestamp > cutoff {
		return false
	}
	return true
}

// PruneOrphanRefsResult 是引用清理的结果。
type PruneOrphanRefsResult struct {
	Planned []string
	Deleted []string
}

// ---------- 预览结果 ----------

// CheckpointPreviewResult 是一次恢复预览的结果。
type CheckpointPreviewResult struct {
	Restored         []string
	Added            []string
	Removed          []string
	ProtectedRemoved []string
	Unsupported      []string
	SparseSkipped    []string
	UntrackedOmitted bool
	CurrentFiles     int
	CurrentBytes     int64
	TargetFiles      int
	TargetBytes      int64
}

// AsDict 把预览结果转成映射。
func (r CheckpointPreviewResult) AsDict() map[string]any {
	return map[string]any{
		"restored":          r.Restored,
		"added":             r.Added,
		"removed":           r.Removed,
		"protected_removed": r.ProtectedRemoved,
		"unsupported":       r.Unsupported,
		"sparse_skipped":    r.SparseSkipped,
		"untracked_omitted": r.UntrackedOmitted,
		"current_files":     r.CurrentFiles,
		"current_bytes":     r.CurrentBytes,
		"target_files":      r.TargetFiles,
		"target_bytes":      r.TargetBytes,
	}
}

// DescribeCheckpointGc 返回 GC 报告的一行摘要。
func DescribeCheckpointGc(report CheckpointGcReport) string {
	mode := "execute"
	if report.DryRun {
		mode = "dry-run"
	}
	return fmt.Sprintf(
		"checkpoint gc (%s): %d/%d expired, %d deleted, %d orphan, %d kept-young, "+
			"%d freed bytes, %d/%d store files",
		mode, report.Expired, report.StoreFiles, report.Deleted, report.Orphan,
		report.KeptYoung, report.FreedBytes, report.StoreFiles, report.StoreFiles)
}
