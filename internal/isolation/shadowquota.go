package isolation

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// 影子配额的常量。对应 shadow/manager.py:143 / 156-165 / 448。
const (
	// ShadowMaxDiffBytes 是单个 diff 的大小上限。
	ShadowMaxDiffBytes = 2 * 1024 * 1024
	// ShadowDefaultQuotaMB 是单项目配额的默认值（MiB）。
	ShadowDefaultQuotaMB = 5120
	// ShadowDefaultGlobalQuotaMB 是全局配额的默认值（MiB）。
	ShadowDefaultGlobalQuotaMB = 20480
	// ShadowDefaultTTLDays 是保留天数的默认值。
	ShadowDefaultTTLDays = 14
	// ShadowDefaultMinFreeMB 是磁盘剩余的安全余量（MiB）。
	ShadowDefaultMinFreeMB = 2048
	// ShadowBytesPerMiB 是一 MiB 的字节数。
	ShadowBytesPerMiB = 1024 * 1024
	// ShadowSecondsPerDay 是一天的秒数。
	ShadowSecondsPerDay = 86400.0
	// ShadowStalePathsMax 是标记陈旧时记录的路径数上限。
	//
	// **50**：这个列表只用于诊断，记几千条没人读得完。
	ShadowStalePathsMax = 50
	// ShadowLazyEnv 是懒加载模式的环境变量。
	ShadowLazyEnv = "CHIRON_SHADOW_LAZY"
	// ShadowInternalGitDir 是目录体积统计时跳过的子目录。
	ShadowInternalGitDir = ".git"
	// ShadowNeedMultiplier 是磁盘空间需求的放大倍数。
	//
	// **2 倍**：影子要 checkout 一份工作树 + git 对象目录，
	// 两者大致各占估算量的一次。
	ShadowNeedMultiplier = 2
)

// ShadowSettingsInt 读取一个整数配置。
//
// 对应 `_settings_int`。**任何异常都退回默认值**：
// 配额组件读不到配置时不该阻断影子创建，那不划算——
// 少一道容量保护 vs 完全不能用影子，后者更糟。
func ShadowSettingsInt(value any, fallback int) int {
	parsed, ok := coerceShadowInt(value)
	if !ok {
		return fallback
	}
	return parsed
}

// coerceShadowInt 把值转成整数。
func coerceShadowInt(value any) (int, bool) {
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

// ShadowQuotaBytes 把 MiB 配置转成字节。
//
// 对应 `quota_bytes`。**负值夹到 0，而 0 表示「不限」**：
// 后续判定写的是 `if quota != 0 && estimate > quota`。
// 把 0 当成「一个字节都不给」会让负配置直接禁掉所有影子。
func ShadowQuotaBytes(megabytes any) int64 {
	return int64(maxIntShadow(0, ShadowSettingsInt(megabytes, ShadowDefaultQuotaMB))) *
		ShadowBytesPerMiB
}

// ShadowGlobalQuotaBytes 把全局 MiB 配置转成字节。
func ShadowGlobalQuotaBytes(megabytes any) int64 {
	return int64(maxIntShadow(0,
		ShadowSettingsInt(megabytes, ShadowDefaultGlobalQuotaMB))) * ShadowBytesPerMiB
}

// ShadowTTLSeconds 把天数配置转成秒。
func ShadowTTLSeconds(days any) float64 {
	return float64(maxIntShadow(0, ShadowSettingsInt(days, ShadowDefaultTTLDays))) *
		ShadowSecondsPerDay
}

// maxIntShadow 取较大值。
func maxIntShadow(left, right int) int {
	if left > right {
		return left
	}
	return right
}

// ShadowDirBytes 统计一个目录的字节数。
//
// 对应 `dir_bytes`。**两处细节**：
//
//  1. 跳过 `.git` 目录：影子工作树里的 git 元数据不该计入
//     用户内容配额，否则配额会被对象数据库吃掉
//  2. **用 `lstat` 而不是 `stat`**：不跟随符号链接。
//     跟随的话，一个指向自身的链接会让遍历无限进行，
//     一个指向大目录的链接会重复计入别人的体积
func ShadowDirBytes(root string) int64 {
	total := int64(0)

	walkErr := filepath.WalkDir(root, func(path string, entry fs.DirEntry,
		walkFailure error) error {
		if walkFailure != nil {
			return nil
		}
		if entry.IsDir() {
			if entry.Name() == ShadowInternalGitDir && path != root {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return nil
		}
		// Go 的 DirEntry.Info 不跟随符号链接（等价于 lstat）
		total += info.Size()
		return nil
	})
	if walkErr != nil {
		return total
	}
	return total
}

// ---------- 容量估算 ----------

// ShadowSizeEntry 是被估算的一个文件。
type ShadowSizeEntry struct {
	// Relative 是相对工作区根的路径。
	Relative string
	// Size 是字节数。
	Size int64
	// Tracked 表示是否由 git 跟踪。
	Tracked bool
}

// ShadowOversizeCheck 判断一个文件是否超过复制上限。
//
// 返回非空表示应排除，内容是原因。
type ShadowOversizeCheck func(relative string, size int64, tracked bool) string

// ShadowNoiseCheck 判断一个路径是否是噪音（如 `.DS_Store`）。
type ShadowNoiseCheck func(relative string) bool

// ShadowEstimate 是一次容量估算的结果。
type ShadowEstimate struct {
	// Total 是会被复制的字节数。
	Total int64
	// Excluded 是被排除的字节数。
	//
	// **这个数字要出现在错误信息里**：超限文件被跳过不复制，
	// 用户看到「需要 X MB」而实际工作区更大时会困惑。
	Excluded int64
}

// EstimateShadowBreakdown 估算一个工作区需要的影子容量。
//
// 对应 `estimate_breakdown`。**三段来源**：
//
//  1. git 跟踪的文件（`trackedContent` 为真时）
//  2. 未跟踪的文件，**跳过噪音路径**
//  3. 两处都按 `oversize` 判断，超限的计入 Excluded
//
// **git 跟踪部分失败不影响未跟踪部分**：源实现里那段是
// `try/except` 后继续，退化成「只查未跟踪」。少估一些容量
// 比完全不给创建好。
func EstimateShadowBreakdown(tracked []ShadowSizeEntry, untracked []ShadowSizeEntry,
	trackedContent bool, oversize ShadowOversizeCheck, isNoise ShadowNoiseCheck) ShadowEstimate {

	out := ShadowEstimate{}

	add := func(entry ShadowSizeEntry) {
		if oversize != nil {
			if reason := oversize(entry.Relative, entry.Size, entry.Tracked); reason != "" {
				out.Excluded += entry.Size
				return
			}
		}
		out.Total += entry.Size
	}

	if trackedContent {
		for _, entry := range tracked {
			add(entry)
		}
	}

	for _, entry := range untracked {
		if isNoise != nil && isNoise(entry.Relative) {
			continue
		}
		add(entry)
	}
	return out
}

// ---------- 创建前的空间检查 ----------

// ShadowSpaceInput 是空间检查所需的一切。
type ShadowSpaceInput struct {
	// Estimate 是本次需要的字节数。
	Estimate int64
	// Excluded 是被排除的字节数（用于错误信息）。
	Excluded int64
	// QuotaBytes 是单项目配额（**0 表示不限**）。
	QuotaBytes int64
	// GlobalQuotaBytes 是全局配额（**0 表示不限**）。
	GlobalQuotaBytes int64
	// UsedByOtherProjects 是其他项目已占用的字节数。
	UsedByOtherProjects int64
	// FreeBytes 是影子卷的剩余空间。
	FreeBytes int64
	// HasFree 表示 FreeBytes 有效。
	//
	// **查不到剩余空间时 HasFree 为假，检查直接通过**：
	// 一次 `disk_usage` 失败不该阻断创建。
	HasFree bool
	// MinFreeMB 是安全余量（MiB）。
	MinFreeMB int
	// ShadowVolume 是影子卷的路径（用于错误信息）。
	ShadowVolume string
}

// CheckShadowCreateSpace 检查是否有空间创建影子。
//
// 对应 `check_create_space`。**三道检查，顺序固定**：
//
//  1. **单项目配额**：`quota != 0 && estimate > quota`
//  2. **全局配额**：`global != 0 && used + estimate > global`
//  3. **磁盘剩余**：`free < 2×estimate + minFreeMB`
//
// 顺序的意义：先报「项目本身就太大」比先报「全局满了」更
// 可操作——前者用户能删自己的文件，后者要他去清理别人的。
//
// 返回空串表示通过。
func CheckShadowCreateSpace(input ShadowSpaceInput) string {
	// 检查 1：单项目配额
	if input.QuotaBytes != 0 && input.Estimate > input.QuotaBytes {
		extra := ""
		if input.Excluded > 0 {
			extra = fmt.Sprintf(
				" (%d MB more was excluded: individual files over the copy limit "+
					"are skipped, not copied)", input.Excluded/ShadowBytesPerMiB)
		}
		return fmt.Sprintf(
			"shadow quota exceeded: this project needs about %d MB but the per-project "+
				"quota is %d MB (see settings.shadow_quota_mb)%s",
			input.Estimate/ShadowBytesPerMiB, input.QuotaBytes/ShadowBytesPerMiB, extra)
	}

	// 检查 2：全局配额
	if input.GlobalQuotaBytes != 0 &&
		input.UsedByOtherProjects+input.Estimate > input.GlobalQuotaBytes {
		return fmt.Sprintf(
			"shadow global quota exceeded: shadows already use %d MB of %d MB "+
				"(settings.shadow_global_quota_mb). 清理旧项目影子后再试",
			input.UsedByOtherProjects/ShadowBytesPerMiB,
			input.GlobalQuotaBytes/ShadowBytesPerMiB)
	}

	// 检查 3：磁盘剩余
	if !input.HasFree {
		return ""
	}
	minFreeMB := input.MinFreeMB
	if minFreeMB <= 0 {
		minFreeMB = ShadowDefaultMinFreeMB
	}
	need := int64(ShadowNeedMultiplier)*input.Estimate +
		int64(minFreeMB)*ShadowBytesPerMiB
	if input.FreeBytes < need {
		volume := input.ShadowVolume
		if volume == "" {
			volume = "-"
		}
		return fmt.Sprintf(
			"not enough disk space for a shadow: need about %d MB free, "+
				"only %d MB available on the shadow volume (%s)",
			need/ShadowBytesPerMiB, input.FreeBytes/ShadowBytesPerMiB, volume)
	}
	return ""
}

// ---------- 不支持原因 ----------

// ShadowUnsupportedReason 返回影子模式不可用的原因。
//
// 对应 `shadow_unsupported_reason`。**复制实例模式不可用**：
//
// 多副本部署时 `SANDBOX_ROOT` 可能不是共享存储，同一个项目的
// 影子在另一个副本上看不见——于是两个副本对同一个项目看到
// 不同的文件内容。那是**静默的不一致**，比报错危险得多。
func ShadowUnsupportedReason(replica bool) string {
	if !replica {
		return ""
	}
	return "shadow mode is not available on a pooled engine replica " +
		"(ENGINE_REPLICA=true): replicas may not share SANDBOX_ROOT, so the same " +
		"project's shadow can be invisible to another replica. " +
		"请把工作区模式切回 none"
}

// ShadowLazyEnabled 判断是否启用懒加载模式。
//
// 对应 `lazy_enabled`。**只认 `1` / `true` / `yes`**（大小写不敏感）：
// `0`、`false`、空串、其他任何值都是关闭。
// 宽松解析会让 `CHIRON_SHADOW_LAZY=no` 意外开启懒加载。
func ShadowLazyEnabled(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes":
		return true
	default:
		return false
	}
}

// ---------- 陈旧标记 ----------

// ShadowStaleMark 是一次陈旧标记。
type ShadowStaleMark struct {
	Reason string
	At     float64
	Paths  []string
}

// BuildShadowStaleMark 构造陈旧标记。
//
// 对应 `mark_stale` 里的载荷。**路径截到 50 条**：
// 这个列表只用于诊断，记几千条没人读得完，还会让元数据文件膨胀。
func BuildShadowStaleMark(reason string, paths []string, now float64) ShadowStaleMark {
	limit := len(paths)
	if limit > ShadowStalePathsMax {
		limit = ShadowStalePathsMax
	}
	trimmed := make([]string, 0, limit)
	for index := 0; index < limit; index++ {
		trimmed = append(trimmed, paths[index])
	}
	return ShadowStaleMark{Reason: reason, At: now, Paths: trimmed}
}

// ---------- 仓库漂移 ----------

// ShadowRepoDrift 描述真实仓库相对基线的漂移。
//
// 对应 `repo_drift`。**三种情况**：
//
//  1. 读不到当前 HEAD 且**没有基线** → 无漂移（全新项目）
//  2. 读不到当前 HEAD 但**有基线** → 报「仓库移动或不可读」
//  3. 分支或 HEAD 变化 → 各报一条
//
// 第 1 与第 2 的区别是关键：从来没有基线就没什么可漂的，
// 有基线却读不到才是真问题。
func ShadowRepoDrift(head, branch, baseHead, baseBranch string) map[string]string {
	drift := map[string]string{}

	if head == "" {
		if baseHead == "" {
			return drift
		}
		drift["head"] = "cannot read the real repository HEAD (repo moved or not readable)"
		return drift
	}

	if baseBranch != "" && branch != "" && baseBranch != branch {
		drift["branch"] = baseBranch + " -> " + branch
	}
	if baseHead != "" && baseHead != head {
		drift["head"] = shortenShadowSha(baseHead) + " -> " + shortenShadowSha(head)
	}
	return drift
}

// shortenShadowSha 把提交哈希截到 12 位。
func shortenShadowSha(sha string) string {
	if len(sha) <= 12 {
		return sha
	}
	return sha[:12]
}

// DescribeShadowDrift 返回漂移的一行描述。
func DescribeShadowDrift(drift map[string]string) string {
	if len(drift) == 0 {
		return "shadow drift: none"
	}
	parts := make([]string, 0, len(drift))
	for _, key := range []string{"branch", "head"} {
		if value, exists := drift[key]; exists {
			parts = append(parts, key+"="+value)
		}
	}
	if len(parts) == 0 {
		for key, value := range drift {
			parts = append(parts, key+"="+value)
		}
	}
	return "shadow drift: " + strings.Join(parts, ", ")
}

// ListShadowProjectIDs 列出影子根下的项目目录名。
//
// 对应 `_known_projects`。**只取目录**：影子根里可能有
// 临时文件或锁文件，它们不是项目。
func ListShadowProjectIDs(shadowRoot string) []string {
	entries, err := os.ReadDir(shadowRoot)
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			out = append(out, entry.Name())
		}
	}
	return out
}

// SumOtherShadowBytes 累加除当前项目外其他影子的体积。
//
// 对应 `check_create_space` 里 `used` 的计算。**排除当前项目**：
// 它的影子还没建，把它的旧体积算进来会让全局配额误判。
func SumOtherShadowBytes(shadowRoot, currentProjectID string) int64 {
	total := int64(0)
	for _, projectID := range ListShadowProjectIDs(shadowRoot) {
		if projectID == currentProjectID {
			continue
		}
		total += ShadowDirBytes(ProjectShadowDir(shadowRoot, projectID))
	}
	return total
}

// DescribeShadowSpace 返回空间检查的一行描述。
func DescribeShadowSpace(input ShadowSpaceInput) string {
	free := "unknown"
	if input.HasFree {
		free = fmt.Sprintf("%d MB", input.FreeBytes/ShadowBytesPerMiB)
	}
	return fmt.Sprintf("shadow space: need %d MB (+%d MB excluded), quota %d MB, "+
		"global %d MB used by others %d MB, free %s",
		input.Estimate/ShadowBytesPerMiB, input.Excluded/ShadowBytesPerMiB,
		input.QuotaBytes/ShadowBytesPerMiB, input.GlobalQuotaBytes/ShadowBytesPerMiB,
		input.UsedByOtherProjects/ShadowBytesPerMiB, free)
}
