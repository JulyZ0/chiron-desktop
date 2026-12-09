package isolation

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
)

// 影子创建的阶段名。对应 manager.py 里 `_write_progress_meta` 的 phase 取值。
const (
	// ShadowPhasePrepare 是准备阶段。
	ShadowPhasePrepare = "prepare"
	// ShadowPhaseCopy 是复制阶段。
	ShadowPhaseCopy = "copy"
	// ShadowPhaseSecrets 是密钥刷新阶段。
	ShadowPhaseSecrets = "secrets"
	// ShadowPhaseManifest 是清单落盘阶段。
	ShadowPhaseManifest = "manifest"
)

// 影子工作的错误码。对应 manager.py 里各处返回的 error 字段。
const (
	// ShadowErrNotReady 表示影子还没有就绪。
	ShadowErrNotReady = "shadow_not_ready"
	// ShadowErrBusy 表示影子被占用。
	ShadowErrBusy = "shadow_busy"
	// ShadowErrRepoDrift 表示真实仓库漂移。
	ShadowErrRepoDrift = "shadow_repo_drift"
	// ShadowErrAlreadyApplied 表示已迁移过。
	ShadowErrAlreadyApplied = "already_applied"
	// ShadowErrNoBaseCommit 表示没有基线提交。
	ShadowErrNoBaseCommit = "no_base_commit"
	// ShadowErrHeadUnreadable 表示影子的 HEAD 读不到。
	ShadowErrHeadUnreadable = "shadow_head_unreadable"
	// ShadowErrNoCommits 表示没有待迁移的提交。
	ShadowErrNoCommits = "no_commits"
	// ShadowErrSecretPaths 表示提交里含密钥路径。
	ShadowErrSecretPaths = "secret_paths_in_commits"
	// ShadowErrDirtyWorktree 表示真实工作区有冲突改动。
	ShadowErrDirtyWorktree = "dirty_worktree"
	// ShadowErrCherryPick 表示 cherry-pick 未完成。
	ShadowErrCherryPick = "cherry_pick_in_progress"
)

// ShadowMigratePathsListedMax 是错误里列出的冲突路径数上限。
//
// **20**：迁移错误的路径列表可能很长（一次改动几百个文件），
// 但诊断只需要知道「大概是什么范围」。
const ShadowMigratePathsListedMax = 20

// ShadowCancelledMessage 是创建被取消时的消息。
const ShadowCancelledMessage = "shadow creation cancelled"

// ---------- git 计数与输出 ----------

// ParseShadowGitCount 解析 `git rev-list --count` 的输出。
//
// 对应 `_git_count`。**两处容错**：
//
//  1. 空输出 → 0
//  2. 解析失败 → 0
//
// 计数失败不该让调用方拿到一个错误——「不知道有多少个提交」
// 在门控里等价于「没有」，而那个门控只是为了避免白跑一趟。
func ParseShadowGitCount(raw string) int {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0
	}
	parsed, err := strconv.Atoi(trimmed)
	if err != nil {
		return 0
	}
	return parsed
}

// CountUnmigratedShadowCommits 统计影子相对基线的未迁移提交数。
//
// 对应 `unmigrated_commits`。**基线为空 → 0**：
//
//	没有基线就没有「未迁移」这个概念。返回 0 表示「无需迁移」，
//	而不是「未知」——调用方据此跳过整个迁移流程。
func CountUnmigratedShadowCommits(baseCommit string,
	gitCount func(revisionRange string) int) int {

	if strings.TrimSpace(baseCommit) == "" {
		return 0
	}
	if gitCount == nil {
		return 0
	}
	return gitCount(baseCommit + "..HEAD")
}

// SplitShadowGitLines 拆分 `_git_lines` 的输出。
//
// 对应 `_git_lines`。**跳过空白行**：git 的路径列表偶尔带
// 空行（尤其在 Windows 上），空路径会让下游把它当成
// 项目根去操作。
func SplitShadowGitLines(raw string) []string {
	if raw == "" {
		return nil
	}
	out := make([]string, 0, 8)
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		out = append(out, line)
	}
	return out
}

// ResolveShadowGitPath 把 `git rev-parse --git-path` 的输出解析成绝对路径。
//
// 对应 `_cherry_pick_in_progress` 里的路径处理。**两处细节**：
//
//  1. 空输出 → 空串（调用方据此判「不在进行中」）
//  2. **相对路径要拼回仓库根**：`--git-path` 对普通仓库返回
//     相对路径（如 `.git/CHERRY_PICK_HEAD`），对 worktree 返回
//     绝对路径。不拼的话 `exists()` 会在进程的工作目录下找
func ResolveShadowGitPath(realRoot, gitPath string) string {
	trimmed := strings.TrimSpace(gitPath)
	if trimmed == "" {
		return ""
	}
	if filepath.IsAbs(trimmed) {
		return trimmed
	}
	return filepath.Join(realRoot, trimmed)
}

// ---------- 创建失败清理 ----------

// ShadowCreateFailure 是一次创建失败。
type ShadowCreateFailure struct {
	// Cancelled 表示是用户请求取消的。
	Cancelled bool
	// Detail 是底层错误描述。
	Detail string
}

// PlanShadowCreateCleanup 规划创建失败后的清理顺序。
//
// 对应 `_create_locked` 的 `except` 分支。**返回的步骤顺序是
// 有讲究的**：
//
//  1. `git worktree remove`（**必须先**）
//  2. `rmtree` 影子目录
//  3. 清理进度表
//  4. 消费取消标志
//
// 第 1 步必须先于第 2 步：`git worktree remove` 需要目录还在
// 才能工作。先 `rmtree` 的话它会因为找不到路径失败，**留下
// git 的 worktree 记录**——那些记录会让后续 `git worktree add`
// 报「路径已被注册」，而用户看到的是一个再也建不出来的项目。
//
// 返回的切片元素是步骤名，供调用方按序执行并记录日志。
func PlanShadowCreateCleanup() []string {
	return []string{
		"remove-worktree",
		"remove-shadow-dir",
		"drop-progress",
		"consume-cancel",
	}
}

// FormatShadowCreateFailure 构造创建失败的错误消息。
//
// 对应 `raise wt.ShadowError("shadow creation cancelled" if cancelled else str(exc))`。
//
// **取消优先**：底层错误往往就是「读到取消标志后主动抛出」，
// 直接透传那个内部消息会让用户看到一句他无法理解的实现细节。
func FormatShadowCreateFailure(failure ShadowCreateFailure) string {
	if failure.Cancelled {
		return ShadowCancelledMessage
	}
	if strings.TrimSpace(failure.Detail) == "" {
		return "shadow creation failed"
	}
	return failure.Detail
}

// ShouldReplaceExistingShadow 判断创建前是否要先清掉旧影子。
//
// 对应 `_create_locked` 开头：
//
//	if shadow_dir.exists():
//	    wt.remove_worktree(real_root, worktree)
//	    shutil.rmtree(shadow_dir, ignore_errors=True)
//
// **只在目录存在时清理**：目录不存在却去 `git worktree remove`
// 会抛错，而那个错会把一次正常的首次创建变成失败。
func ShouldReplaceExistingShadow(shadowDirExists bool) bool {
	return shadowDirExists
}

// ---------- 迁移门控 ----------

// ShadowMigrateGateInput 是迁移门控的输入。
type ShadowMigrateGateInput struct {
	HasMeta        bool
	WorktreeExists bool
	TurnActive     bool
	// Drift 是仓库漂移（空表示无）。
	Drift map[string]string
	Force bool
	// RecordedUnmigrated 表示之前已记录过迁移结果。
	RecordedUnmigrated bool
	RecordedPatchDir   string
	RecordedCommits    int
	BaseCommit         string
	ShadowHead         string
	// Ahead 是影子相对基线的提交数。
	Ahead int
	// Touched 是待迁移提交涉及的文件。
	Touched []string
	// DirtyTracked 是真实工作区里已跟踪的脏文件。
	DirtyTracked []string
	// Untracked 是真实工作区里的未跟踪文件。
	Untracked []string
	// CherryPickInProgress 表示真实仓库有未完成的 cherry-pick。
	CherryPickInProgress bool
}

// ShadowMigrateGate 是门控结果。
type ShadowMigrateGate struct {
	// Error 是错误码（空表示通过）。
	Error string
	// Paths 是相关的路径列表（已截到 20 条）。
	Paths []string
	// Hint 是给用户的建议。
	Hint string
	// Drift 是漂移详情。
	Drift map[string]string
	// PatchDir / Commits 用于 already_applied。
	PatchDir string
	Commits  int
}

// OK 判断是否通过门控。
func (g ShadowMigrateGate) OK() bool { return g.Error == "" }

// GateShadowMigration 判定迁移是否可以进行。
//
// 对应 `migrate_commits` 的前十道门控。**顺序即诊断优先级**：
//
//  1. 影子不存在        → 最基础的前置
//  2. 影子被占用        → 并发保护
//  3. 仓库漂移          → 基线可能已失效（force 可越过）
//  4. **已迁移过**      → 最有用的提示：内容已在项目里
//  5. 无基线提交        → 无法界定迁移范围
//  6. 影子 HEAD 读不到  → 无法界定迁移终点
//  7. 无提交            → 白跑一趟
//  8. **提交含密钥路径** → 会把密钥写进真实历史
//  9. 工作区冲突        → 会覆盖用户的未提交改动
//  10. cherry-pick 未完成 → 上一次迁移停在冲突处
//
// 第 4 道放在第 5–7 道之前：已经迁移过是最有信息量的答复，
// 报「无提交」会让用户以为迁移没生效而反复重试。
func GateShadowMigration(input ShadowMigrateGateInput) ShadowMigrateGate {
	if !input.HasMeta || !input.WorktreeExists {
		return ShadowMigrateGate{Error: ShadowErrNotReady}
	}

	if input.TurnActive {
		return ShadowMigrateGate{Error: ShadowErrBusy}
	}

	if len(input.Drift) > 0 && !input.Force {
		drift := make(map[string]string, len(input.Drift))
		for key, value := range input.Drift {
			drift[key] = value
		}
		return ShadowMigrateGate{Error: ShadowErrRepoDrift, Drift: drift}
	}

	// **已迁移过：最有信息量的答复**
	if input.RecordedUnmigrated {
		return ShadowMigrateGate{
			Error:    ShadowErrAlreadyApplied,
			PatchDir: input.RecordedPatchDir,
			Commits:  input.RecordedCommits,
			Hint: "内容已经应用到项目，提交历史已导出为 patch；" +
				"用 `git am`（或 `git apply`）把它们接到你的分支上",
		}
	}

	if strings.TrimSpace(input.BaseCommit) == "" {
		return ShadowMigrateGate{Error: ShadowErrNoBaseCommit}
	}

	if strings.TrimSpace(input.ShadowHead) == "" {
		return ShadowMigrateGate{Error: ShadowErrHeadUnreadable}
	}

	if input.Ahead <= 0 {
		return ShadowMigrateGate{Error: ShadowErrNoCommits, Commits: 0}
	}

	// **提交里含密钥路径**
	secretTouched := make([]string, 0, 4)
	for _, relative := range input.Touched {
		if IsSecretPath(relative) {
			secretTouched = append(secretTouched, relative)
		}
	}
	if len(secretTouched) > 0 {
		return ShadowMigrateGate{
			Error: ShadowErrSecretPaths,
			Paths: boundShadowPaths(secretTouched),
			Hint: "待迁移的提交里含密钥文件；迁移会把它们写进真实仓库历史。" +
				"请先在影子里改写/移除这些提交，或放弃迁移改用 patch 自行处理",
		}
	}

	// **工作区冲突**：已跟踪的脏文件与未跟踪的同名文件都算
	overlap := shadowIntersect(input.DirtyTracked, input.Touched)
	untrackedOverlap := shadowIntersect(input.Untracked, input.Touched)
	if len(overlap) > 0 || len(untrackedOverlap) > 0 {
		merged := make([]string, 0, len(overlap)+len(untrackedOverlap))
		seen := map[string]struct{}{}
		for _, relative := range append(append([]string{}, overlap...), untrackedOverlap...) {
			if _, exists := seen[relative]; exists {
				continue
			}
			seen[relative] = struct{}{}
			merged = append(merged, relative)
		}
		return ShadowMigrateGate{
			Error: ShadowErrDirtyWorktree,
			Paths: boundShadowPaths(merged),
			Hint: "真实项目里这些文件有未提交改动（或未跟踪同名文件），" +
				"与待迁移的提交冲突；先提交/stash/清理它们，或改用导出的 patch",
		}
	}

	if input.CherryPickInProgress {
		return ShadowMigrateGate{
			Error: ShadowErrCherryPick,
			Hint:  "上一次迁移停在冲突处；先 `git cherry-pick --continue` 或调用 abort",
		}
	}

	return ShadowMigrateGate{}
}

// shadowIntersect 求两个字符串切片的交集（**去重且保持 left 顺序**）。
func shadowIntersect(left, right []string) []string {
	if len(left) == 0 || len(right) == 0 {
		return nil
	}
	inRight := make(map[string]struct{}, len(right))
	for _, item := range right {
		inRight[item] = struct{}{}
	}
	out := make([]string, 0, 4)
	seen := map[string]struct{}{}
	for _, item := range left {
		if _, exists := seen[item]; exists {
			continue
		}
		if _, found := inRight[item]; !found {
			continue
		}
		seen[item] = struct{}{}
		out = append(out, item)
	}
	return out
}

// boundShadowPaths 把路径列表截到 20 条。
func boundShadowPaths(paths []string) []string {
	limit := len(paths)
	if limit > ShadowMigratePathsListedMax {
		limit = ShadowMigratePathsListedMax
	}
	out := make([]string, limit)
	copy(out, paths[:limit])
	return out
}

// ---------- diff 大小判定 ----------

// ShadowDiffDecision 是 diff 渲染的判定结果。
type ShadowDiffDecision struct {
	// TooLarge 表示超过上限，不渲染 diff。
	TooLarge bool
	// Size 是参与判定的尺寸。
	Size int64
	// Limit 是上限。
	Limit int64
}

// DecideShadowDiffSize 判断是否渲染一个文件的 diff。
//
// 对应 `diff_file` 里的大小门控。**取两边的较大值**：
//
//	oversized = max(current_size, base_size)
//
// 只比当前大小的话，一个 100 MB 的基线文件被删掉后当前大小是 0，
// 判定为「小」然后去渲染 diff——而渲染需要**两边**的文本。
func DecideShadowDiffSize(currentSize, baseSize int64) ShadowDiffDecision {
	size := currentSize
	if baseSize > size {
		size = baseSize
	}
	return ShadowDiffDecision{
		TooLarge: size > ShadowMaxDiffBytes,
		Size:     size,
		Limit:    ShadowMaxDiffBytes,
	}
}

// ---------- 活跃根 ----------

// ResolveShadowActiveRoot 返回当前该用哪个根。
//
// 对应 `active_root`。**只有 `workspace_mode == "shadow"` 且
// 影子确实存在时才用影子**：
//
//	工作区模式不是 shadow → 真实根
//	模式是 shadow 但影子不存在 → **真实根**（不是报错）
//
// 后者是「降级到可工作状态」：模式配置为影子但影子还没建好时，
// 让 Agent 在真实根上干活比直接失败有用。
func ResolveShadowActiveRoot(realRoot, worktree string, hasMeta,
	worktreeExists bool, workspaceMode string) string {

	if strings.ToLower(strings.TrimSpace(workspaceMode)) != "shadow" {
		return realRoot
	}
	if hasMeta && worktreeExists {
		return worktree
	}
	return realRoot
}

// DescribeShadowMigrateGate 返回门控结果的一行描述。
func DescribeShadowMigrateGate(gate ShadowMigrateGate) string {
	if gate.OK() {
		return "shadow migrate: ok"
	}
	parts := []string{"error=" + gate.Error}
	if len(gate.Paths) > 0 {
		parts = append(parts, fmt.Sprintf("paths=%d", len(gate.Paths)))
	}
	if len(gate.Drift) > 0 {
		parts = append(parts, fmt.Sprintf("drift=%d", len(gate.Drift)))
	}
	if gate.Commits > 0 {
		parts = append(parts, fmt.Sprintf("commits=%d", gate.Commits))
	}
	return "shadow migrate: " + strings.Join(parts, " ")
}
