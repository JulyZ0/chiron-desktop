package isolation

import (
	"fmt"
	"strings"
)

// 影子状态归并的常量。对应 shadow/manager.py。
const (
	// ShadowConflictsListedMax 是错误消息里最多列出的冲突路径数。
	//
	// **5**：错误消息有长度预算。列 200 条路径的报错没人读得完，
	// 而「还有 N 个」这半句已经给出了规模。
	ShadowConflictsListedMax = 5
	// ShadowProgressThrottleSeconds 是进度落盘的节流窗口。
	//
	// **0.5 秒**：进度是按文件推进的，一棵大树上每秒可能推进
	// 几百次。每次都写元数据会把磁盘打满，而 UI 只需要
	// 每半秒看到一次变化。
	ShadowProgressThrottleSeconds = 0.5
)

// 变更种类。对应 `mf.diff` 产出的 kind。
const (
	// ShadowChangeAdded 表示新增。
	ShadowChangeAdded = "added"
	// ShadowChangeModified 表示修改。
	ShadowChangeModified = "modified"
	// ShadowChangeDeleted 表示删除。
	ShadowChangeDeleted = "deleted"
)

// 影子状态。对应 `status()` 返回的 state 取值。
const (
	// ShadowStateMissing 表示还没有影子。
	ShadowStateMissing = "missing"
	// ShadowStateCreating 表示正在创建。
	ShadowStateCreating = "creating"
	// ShadowStateReady 表示就绪且干净。
	ShadowStateReady = "ready"
	// ShadowStateDirty 表示有未提交的改动。
	ShadowStateDirty = "dirty"
	// ShadowStateError 表示无法判断。
	ShadowStateError = "error"
)

// ShadowChange 是影子与基线的一处差异。
type ShadowChange struct {
	Path      string
	Kind      string
	Tracked   bool
	Sensitive bool
	Size      int64
}

// ShadowConflictInput 是一次冲突检查所需的信息。
type ShadowConflictInput struct {
	// Changes 是本次扫描出的差异。
	Changes []ShadowChange
	// BaseFiles 是基线的记录（路径 → 记录）。
	BaseFiles map[string]ShadowFileEntry
	// RealState 返回真实仓库里某个路径的当前状态。
	//
	// `Exists` 表示路径是否存在；`IsRegular` 表示是否是普通文件；
	// `Size`/`MTIMENS` 是元信息；`Digest` 用于算摘要（可能失败）。
	RealState func(relative string) ShadowRealFileState
}

// ShadowRealFileState 是真实仓库里一个文件的状态。
type ShadowRealFileState struct {
	Exists    bool
	IsRegular bool
	Size      int64
	MTIMENS   int64
	Digest    string
	// DigestOK 表示 Digest 有效。
	DigestOK bool
}

// DetectShadowConflicts 判断哪些改动会覆盖真实仓库的并发修改。
//
// 对应 `_conflicts`。**四条规则，第一条最容易被忽略**：
//
//  1. **敏感文件一律跳过** —— 密钥文件的内容变更通常不是
//     「用户在同一时间也改了它」，而是凭证策略切换造成的。
//     把它报成冲突会让每次切换策略都炸。
//  2. `added`：真实仓库里**已经存在**同名文件 → 冲突
//  3. `modified`：基线里有旧记录，且真实文件**已不匹配** → 冲突
//  4. `deleted`：基线里有旧记录，且真实文件**仍存在**且已不匹配 → 冲突
//
// 第 4 条的后半是关键：真实文件已经不见了说明用户自己删了，
// 与影子的删除**一致**，不该报冲突。
//
// 返回按路径排序的冲突列表。
func DetectShadowConflicts(input ShadowConflictInput) []string {
	conflicts := make([]string, 0, 4)

	for _, change := range input.Changes {
		// **敏感文件不检查冲突**
		if change.Sensitive {
			continue
		}

		real := ShadowRealFileState{}
		if input.RealState != nil {
			real = input.RealState(change.Path)
		}

		switch change.Kind {
		case ShadowChangeAdded:
			if real.Exists {
				conflicts = append(conflicts, change.Path)
			}

		case ShadowChangeModified:
			baseEntry, hasBase := input.BaseFiles[change.Path]
			if !hasBase {
				continue
			}
			if !matchesRealFile(baseEntry, real) {
				conflicts = append(conflicts, change.Path)
			}

		case ShadowChangeDeleted:
			baseEntry, hasBase := input.BaseFiles[change.Path]
			if !hasBase {
				continue
			}
			// **真实文件已不存在 → 与影子的删除一致，不冲突**
			if real.Exists && !matchesRealFile(baseEntry, real) {
				conflicts = append(conflicts, change.Path)
			}
		}
	}
	return conflicts
}

// matchesRealFile 判断基线记录是否仍匹配真实文件。
func matchesRealFile(entry ShadowFileEntry, real ShadowRealFileState) bool {
	if !real.Exists || !real.IsRegular {
		return false
	}
	if entry.SHA256 != "" {
		// **有哈希时必须验证哈希**
		if !real.DigestOK {
			return false
		}
		return real.Digest == entry.SHA256
	}
	return ShadowFingerprintMatches(entry, real.Size, real.MTIMENS)
}

// FormatShadowConflictsMessage 构造冲突错误消息。
//
// 对应 `_reconcile_credentials_locked` 里那段消息格式。
// **最多列 5 条 + 「等 N 个」**：错误消息有长度预算。
func FormatShadowConflictsMessage(conflicts []string) string {
	if len(conflicts) == 0 {
		return ""
	}
	shown := conflicts
	if len(shown) > ShadowConflictsListedMax {
		shown = shown[:ShadowConflictsListedMax]
	}
	listed := strings.Join(shown, ", ")
	more := ""
	if len(conflicts) > ShadowConflictsListedMax {
		more = fmt.Sprintf(" 等 %d 个", len(conflicts))
	}
	return "shadow has pending edits to secret files (" + listed + more + "); " +
		"switching credential policy would overwrite them — " +
		"apply or discard the shadow first"
}

// ---------- 跳过记录载荷 ----------

// ShadowSkippedPayload 是「被跳过的路径」的报告载荷。
type ShadowSkippedPayload struct {
	Total     int
	Truncated bool
	Items     []string
}

// AsDict 把载荷转成映射。
func (p ShadowSkippedPayload) AsDict() map[string]any {
	items := make([]string, len(p.Items))
	copy(items, p.Items)
	return map[string]any{
		"total":     p.Total,
		"truncated": p.Truncated,
		"items":     items,
	}
}

// BuildShadowSkippedPayload 构造跳过记录载荷。
//
// 对应 `_skipped_payload`。**`total` 可能大于 `items` 的长度**：
//
//	元数据里存的是「总数」与「前 N 条的样本」。让调用方同时
//	看到「一共有多少」与「这里只列了前面几条」，比只给样本
//	或者只给总数都有用。
//
// `truncated = total > len(items)`。`total` 缺失或非整数时
// 退化成 `len(items)`。
func BuildShadowSkippedPayload(rawItems []string, rawTotal any) ShadowSkippedPayload {
	items := make([]string, len(rawItems))
	copy(items, rawItems)

	total := len(items)
	if parsed, ok := coerceShadowInt(rawTotal); ok && parsed >= 0 {
		total = parsed
	}
	return ShadowSkippedPayload{
		Total:     total,
		Truncated: total > len(items),
		Items:     items,
	}
}

// ---------- 卷载荷 ----------

// ShadowVolumePayload 是卷信息的报告载荷。
type ShadowVolumePayload struct {
	Info map[string]any
	// ConfigError 是影子根配置错误（空表示没有）。
	ConfigError string
	// QuotaExceedsFree 表示配额超过剩余空间。
	QuotaExceedsFree bool
}

// BuildShadowVolumePayload 构造卷载荷。
//
// 对应 `_volume_payload`。**两个非零前置**：
//
//	quota != 0  且  free != 0  且  free < quota
//
// `quota` 为 0 表示「不限」，`free` 为 0 表示「探测失败」。
// 少了任一个前置都会在「不限配额」或「探测失败」时报出一条
// 「配额超过剩余空间」的假警报。
func BuildShadowVolumePayload(info ShadowVolumeInfo, configError string) ShadowVolumePayload {
	payload := info.AsDict()

	quota := ShadowQuotaBytes(nil)
	freeBytes := info.FreeBytes
	exceeds := quota != 0 && freeBytes != 0 && freeBytes < quota

	if configError != "" {
		payload["config_error"] = configError
	}
	payload["quota_exceeds_free"] = exceeds

	return ShadowVolumePayload{
		Info:             payload,
		ConfigError:      configError,
		QuotaExceedsFree: exceeds,
	}
}

// ---------- 状态判定 ----------

// ShadowStatusCounts 是改动的分类计数。
type ShadowStatusCounts struct {
	Modified  int
	Added     int
	Deleted   int
	Sensitive int
}

// AsDict 把计数转成映射。
func (c ShadowStatusCounts) AsDict() map[string]any {
	return map[string]any{
		"modified":  c.Modified,
		"added":     c.Added,
		"deleted":   c.Deleted,
		"sensitive": c.Sensitive,
	}
}

// Total 返回计数总和（不含 sensitive，它与其他三类正交）。
func (c ShadowStatusCounts) Total() int {
	return c.Modified + c.Added + c.Deleted
}

// CountShadowChanges 统计改动的分类。
//
// **`sensitive` 是正交维度**：一个改动可以既是 `modified`
// 又是 `sensitive`。所以总数不能用四者相加。
func CountShadowChanges(changes []ShadowChange) ShadowStatusCounts {
	counts := ShadowStatusCounts{}
	for _, change := range changes {
		switch change.Kind {
		case ShadowChangeModified:
			counts.Modified++
		case ShadowChangeAdded:
			counts.Added++
		case ShadowChangeDeleted:
			counts.Deleted++
		}
		if change.Sensitive {
			counts.Sensitive++
		}
	}
	return counts
}

// DecideShadowState 判定影子状态。
//
// 对应 `status()` 里的 state 判定。**五级**：
//
//	meta 缺失 → missing
//	worktree 不存在 + state 是 creating → creating
//	worktree 不存在 → missing
//	有改动 → dirty
//	否则 → ready
//
// `tracked` 不可用是调用方单独处理的 error 分支（它要先于
// 这里的判定发生），所以不在这个函数里。
func DecideShadowState(hasMeta bool, worktreeExists bool, metaState string,
	changeCount int) string {

	if !hasMeta {
		return ShadowStateMissing
	}
	if !worktreeExists {
		if metaState == ShadowStateCreating {
			return ShadowStateCreating
		}
		return ShadowStateMissing
	}
	if changeCount > 0 {
		return ShadowStateDirty
	}
	return ShadowStateReady
}

// IsShadowCancelable 判断当前能否请求取消。
//
// 对应 `request_cancel` 的门控。**只允许 `creating` 状态**：
//
//	已经建好的影子没有「取消创建」这回事——那个词只在
//	创建进行中有意义。
func IsShadowCancelable(hasMeta bool, metaState string) bool {
	return hasMeta && metaState == ShadowStateCreating
}

// ---------- 进度节流 ----------

// ShadowProgressThrottle 是进度落盘的节流决策。
//
// 对应 `_write_progress_meta` 里的判断。**完成时无条件写**：
//
//	if now - last < 0.5 and done < total:
//	    return
//
// `done < total` 那个附加条件是为「最后那一条」留的通道。
// 丢掉它的话，状态会永远停在 99%——因为最后一条恰好落在
// 节流窗口里。
type ShadowProgressThrottle struct {
	LastWrite    float64
	HasLastWrite bool
}

// ShouldWriteShadowProgress 判断是否该落盘进度。
func (t *ShadowProgressThrottle) ShouldWriteShadowProgress(now float64, done, total int) bool {
	// **完成时无条件写**
	if total > 0 && done >= total {
		return true
	}
	if !t.HasLastWrite {
		return true
	}
	return (now - t.LastWrite) >= ShadowProgressThrottleSeconds
}

// RecordWrite 记录一次落盘。
func (t *ShadowProgressThrottle) RecordWrite(now float64) {
	t.LastWrite = now
	t.HasLastWrite = true
}

// ---------- 描述 ----------

// DescribeShadowStatus 返回影子状态的一行描述。
func DescribeShadowStatus(state string, counts ShadowStatusCounts) string {
	return fmt.Sprintf("shadow %s: %d modified, %d added, %d deleted, %d sensitive",
		state, counts.Modified, counts.Added, counts.Deleted, counts.Sensitive)
}

// DescribeShadowConflicts 返回冲突的一行描述。
func DescribeShadowConflicts(conflicts []string) string {
	if len(conflicts) == 0 {
		return "shadow conflicts: none"
	}
	return fmt.Sprintf("shadow conflicts: %d path(s) [%s]",
		len(conflicts), strings.Join(conflicts, ", "))
}
