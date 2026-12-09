package isolation

import (
	"fmt"
	"github.com/JulyZ0/chiron-desktop/internal/pathresolve"
	"path/filepath"
	"strings"
)

// 变更种类的常量在 shadowreconcile.go 里已有定义
// （ShadowChangeAdded / Modified / Deleted），这里直接复用。

// 一条变更的处理结果。
const (
	// ShadowApplyActionApply 表示应当应用。
	ShadowApplyActionApply = "apply"
	// ShadowApplyActionSkipSensitive 表示因敏感而跳过。
	ShadowApplyActionSkipSensitive = "skip_sensitive"
	// ShadowApplyActionSkipDelete 表示因禁止删除而跳过。
	ShadowApplyActionSkipDelete = "skip_delete"
	// ShadowApplyActionConflict 表示有冲突。
	ShadowApplyActionConflict = "conflict"
)

// ShadowApplyResult 是一次变更应用的结果。
type ShadowApplyResult struct {
	Applied           []string
	SkippedSensitive  []string
	SkippedDelete     []string
	Conflicts         []string
	Errors            []string
	RolledBack        bool
	RollbackBackupDir string
	ShadowCommits     int
	PatchDir          string
	PatchFiles        []string
	CommitFrom        string
	CommitTo          string
}

// NewShadowApplyResult 构造一个空结果。
//
// **切片初始化成空而不是 nil**：`as_dict()` 返回的 JSON 里，
// 空数组与 `null` 对前端是不同的。前者可以用 `.length` 判断，
// 后者会让前端抛错。
func NewShadowApplyResult() ShadowApplyResult {
	return ShadowApplyResult{
		Applied:          []string{},
		SkippedSensitive: []string{},
		SkippedDelete:    []string{},
		Conflicts:        []string{},
		Errors:           []string{},
		PatchFiles:       []string{},
	}
}

// Dict 转成对外字典。
func (r ShadowApplyResult) Dict() map[string]any {
	return map[string]any{
		"applied":             r.Applied,
		"skipped_sensitive":   r.SkippedSensitive,
		"skipped_delete":      r.SkippedDelete,
		"conflicts":           r.Conflicts,
		"errors":              r.Errors,
		"rolled_back":         r.RolledBack,
		"rollback_backup_dir": r.RollbackBackupDir,
		"shadow_commits":      r.ShadowCommits,
		"patch_dir":           r.PatchDir,
		"patch_files":         r.PatchFiles,
		"commit_from":         r.CommitFrom,
		"commit_to":           r.CommitTo,
	}
}

// ---------- 路径 ----------

// NormalizeShadowRelativePath 归一一个相对路径。
//
// 对应 `_norm`：`rel.replace("\\", "/").strip("/")`。
//
// **反斜杠转正斜杠**：Windows 上产生的清单里是反斜杠，而真实
// 根（在 Linux 上作为一个镜像）期望正斜杠。
//
// **去掉首尾斜杠**：用户从 URL 或资源管理器复制的路径常带前导
// `/` 或尾随 `/`，那不该被当成绝对路径。
func NormalizeShadowRelativePath(relative string) string {
	slashed := strings.ReplaceAll(relative, "\\", "/")
	return strings.Trim(slashed, "/")
}

// ShadowApplyTarget 把一个相对路径解析成项目根下的绝对路径。
//
// 对应 `_target`。**四道**：
//
//  1. 归一
//  2. **空 → 报错**
//  3. **以 `../` 开头 或 等于 `..` → 报错**
//  4. **解析后必须仍在根内**
//
// 第 3 道拦的是最直观的穿越；第 4 道拦的是**符号链接穿越**——
// 一个已存在的链接 `link -> /etc` 让 `link/passwd` 在字符串上
// 没有 `..` 但在解析后跑到了根外。
//
// 这是写操作的最后一道防线：`apply` 会按返回的路径**写文件**。
func ShadowApplyTarget(root, relative string) (string, error) {
	normalized := NormalizeShadowRelativePath(relative)

	// **空路径**
	if normalized == "" {
		return "", fmt.Errorf("unsafe relative path: %q", relative)
	}
	// **显式穿越**
	if normalized == ".." || strings.HasPrefix(normalized, "../") {
		return "", fmt.Errorf("unsafe relative path: %q", relative)
	}

	resolvedRoot, err := pathresolve.Resolve(root)
	if err != nil {
		return "", fmt.Errorf("project root unresolvable: %v", err)
	}

	candidate := filepath.Join(resolvedRoot, filepath.FromSlash(normalized))
	resolvedCandidate, err := pathresolve.Resolve(candidate)
	if err != nil {
		return "", fmt.Errorf("path unresolvable: %v", err)
	}

	// **必须仍在根内**
	if !shadowIsWithin(resolvedRoot, resolvedCandidate) {
		return "", fmt.Errorf("path escapes project root: %q", relative)
	}
	return resolvedCandidate, nil
}

// shadowIsWithin 判断 candidate 是否在 root 之内。
func shadowIsWithin(root, candidate string) bool {
	if root == candidate {
		return true
	}
	relative, err := filepath.Rel(root, candidate)
	if err != nil {
		return false
	}
	if relative == ".." {
		return false
	}
	return !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

// ---------- 模式 ----------

// 文件权限位。
const (
	// ShadowModeRead 是只读位。
	ShadowModeRead = 0o444
	// ShadowModeWrite 是写位。
	ShadowModeWrite = 0o222
	// ShadowModeRW 是读写位。
	ShadowModeRW = 0o666
	// ShadowModeMask 是权限掩码。
	ShadowModeMask = 0o777
)

// ShadowApplyMode 计算要恢复的文件权限。
//
// 对应 `_apply_mode`。**平台分支，行为不同**：
//
//	Windows: 只看写位 —— 有写位就给「读写」，否则只给「只读」
//	其他:    原样取低 9 位
//
// Windows 分支的理由：NTFS 上的 POSIX 位只有一个「只读」属性有
// 意义。传一个 `0o755` 进去会被解释成「可写」，而传 `0o644` 也会
// 被解释成「可写」——两者的区别在 Windows 上不存在。所以显式
// 归一到两个值，让行为可预测。
//
// 返回 `(0, false)` 表示不该改权限。
func ShadowApplyMode(mode int, hasMode bool, isWindows bool) (int, bool) {
	if !hasMode {
		return 0, false
	}
	if isWindows {
		writable := mode&ShadowModeWrite != 0
		if writable {
			return ShadowModeRW, true
		}
		return ShadowModeRead, true
	}
	return mode & ShadowModeMask, true
}

// ---------- 变更决策 ----------

// ShadowChange 的定义在 shadowreconcile.go 里（Path / Kind / Tracked /
// Sensitive / Size），这里直接复用。

// ShadowApplyInput 是判定一条变更所需的全部事实。
type ShadowApplyInput struct {
	Change ShadowChange
	// CredentialIsolated 表示凭据策略是「隔离」。
	CredentialIsolated bool
	// AllowDelete 表示允许把删除应用到真实根。
	AllowDelete bool
	// BaseHasEntry 表示基线清单里有这个路径。
	BaseHasEntry bool
	// TargetExists 表示真实根里已经有这个文件。
	TargetExists bool
	// EntryMatchesTarget 表示基线记录的指纹与真实文件一致。
	//
	// 为 nil 表示「无法判断」（读取失败）。
	EntryMatchesTarget *bool
}

// DecideShadowApplyChange 判断一条变更该怎么处理。
//
// 对应 `apply_changes` 里的三道跳过与三支冲突判定。**顺序即优先级**：
//
//  1. **敏感 + 隔离策略** → 跳过（不报冲突）
//  2. **删除 + 不允许删除** → 跳过（不报冲突）
//  3. 三支冲突判定
//
// 前两道是「按策略跳过」而不是「冲突」——它们不是错误，只是这个
// 配置下不做。把它们报成冲突会让用户以为自己的文件被改过。
//
// **三支冲突判定的差异是这里最需要看清的地方**：
//
//	added    → **目标已存在**就冲突（我们想新建，但那里已有东西）
//	modified → **基线无记录** 或 **真实文件已被改过** 就冲突
//	deleted  → **目标存在** 且（基线无记录 或 已被改过）才冲突
//
// `deleted` 的两段判定：目标不存在时**不算冲突**——已经删了，
// 正好是想要的结果。
//
// `modified` 与 `deleted` 的第二段（`EntryMatchesTarget`）是
// **避免覆盖别人的修改**的核心：真实文件与基线记录不一致，
// 说明有人在我们创建影子之后改过它。
//
// **与 `DetectShadowConflicts` 的区别**（两者都在本包，不要合并）：
//
//	DetectShadowConflicts  ← shadow/manager.py 的 `_conflicts`
//	                       只回答「哪些有冲突」；**敏感文件一律跳过**
//	DecideShadowApplyChange ← shadow/apply.py 内联的分流
//	                       回答「这条该跳过还是应用还是冲突」；
//	                       **敏感文件是一个独立的「跳过」分支**，
//	                       而且跳过的条件是「凭据策略是隔离」
//
// 前者是**预检查**，后者是**分流**。合并会丢掉「敏感但不隔离」这个
// 状态——那时敏感文件该正常应用。
func DecideShadowApplyChange(input ShadowApplyInput) string {
	// **1. 敏感**
	if input.Change.Sensitive && input.CredentialIsolated {
		return ShadowApplyActionSkipSensitive
	}
	// **2. 删除**
	if input.Change.Kind == ShadowChangeDeleted && !input.AllowDelete {
		return ShadowApplyActionSkipDelete
	}

	// **3. 三支冲突判定**
	switch input.Change.Kind {
	case ShadowChangeAdded:
		if input.TargetExists {
			return ShadowApplyActionConflict
		}
		return ShadowApplyActionApply

	case ShadowChangeModified:
		if !input.BaseHasEntry || !shadowEntryMatches(input.EntryMatchesTarget) {
			return ShadowApplyActionConflict
		}
		return ShadowApplyActionApply

	default: // deleted
		if !input.TargetExists {
			// **已不存在 → 不冲突**
			return ShadowApplyActionApply
		}
		if !input.BaseHasEntry || !shadowEntryMatches(input.EntryMatchesTarget) {
			return ShadowApplyActionConflict
		}
		return ShadowApplyActionApply
	}
}

// shadowEntryMatches 解释 `EntryMatchesTarget` 的三态。
//
// **nil（无法判断）按「不匹配」处理**——保守的选择。一个读不出
// 指纹的文件可能是权限问题，也可能是它正在被改；两种情形都
// 不该被覆盖。
func shadowEntryMatches(matches *bool) bool {
	if matches == nil {
		return false
	}
	return *matches
}

// PartitionShadowChanges 把一批变更分成四组。
//
// 对应 `apply_changes` 里遍历 `changes` 的那个循环。
//
// **有冲突时整批中止**：`apply_changes` 里有
// `if result.conflicts: return result`——那是「全有或全无」的语义。
//
// 半应用的影子是最糟的状态：一部分改动进了真实根，一部分没进，
// 而用户看到的是「部分应用」的错误消息。回滚起来也无从下手。
func PartitionShadowChanges(inputs []ShadowApplyInput) ShadowApplyResult {
	result := NewShadowApplyResult()

	for _, input := range inputs {
		switch DecideShadowApplyChange(input) {
		case ShadowApplyActionSkipSensitive:
			result.SkippedSensitive = append(result.SkippedSensitive, input.Change.Path)
		case ShadowApplyActionSkipDelete:
			result.SkippedDelete = append(result.SkippedDelete, input.Change.Path)
		case ShadowApplyActionConflict:
			result.Conflicts = append(result.Conflicts, input.Change.Path)
		default:
			result.Applied = append(result.Applied, input.Change.Path)
		}
	}

	// **有冲突 → 清空待应用列表**（全有或全无）
	if len(result.Conflicts) > 0 {
		result.Applied = []string{}
	}
	return result
}

// FilterShadowChangesByPaths 按白名单过滤变更。
//
// 对应 `only_paths` 的处理：`wanted` 为 nil 时不过滤（全部路径）。
//
// **路径先归一再比较**：`only_paths` 里的 `a\b.txt` 与清单里的
// `a/b.txt` 是同一个文件。
func FilterShadowChangesByPaths(changes []ShadowChange,
	onlyPaths []string) []ShadowChange {

	if onlyPaths == nil {
		return changes
	}
	wanted := make(map[string]struct{}, len(onlyPaths))
	for _, path := range onlyPaths {
		wanted[NormalizeShadowRelativePath(path)] = struct{}{}
	}

	out := make([]ShadowChange, 0, len(changes))
	for _, change := range changes {
		if _, exists := wanted[NormalizeShadowRelativePath(change.Path)]; exists {
			out = append(out, change)
		}
	}
	return out
}

// ---------- 描述 ----------

// DescribeShadowApplyResult 返回应用结果的一行描述。
func DescribeShadowApplyResult(result ShadowApplyResult) string {
	if result.RolledBack {
		return fmt.Sprintf("shadow apply: rolled back (%d err)", len(result.Errors))
	}
	return fmt.Sprintf(
		"shadow apply: %d applied, %d sensitive skipped, %d delete skipped, %d conflict",
		len(result.Applied), len(result.SkippedSensitive),
		len(result.SkippedDelete), len(result.Conflicts))
}

// DescribeShadowApplyDecision 返回一条决策的一行描述。
//
// **只报路径与动作**。
func DescribeShadowApplyDecision(path, action string) string {
	return fmt.Sprintf("shadow apply: %s -> %s", path, action)
}
