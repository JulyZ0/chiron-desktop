package isolation

import (
	"os"
	"path/filepath"
	"strings"
)

// 影子工作树的常量。对应 shadow/worktree.py:18-42 与 shadow/manifest.py:15-63。
const (
	// ShadowUntrackedMaxBytes 是未跟踪文件的复制上限。
	ShadowUntrackedMaxBytes = 64 * 1024 * 1024
	// ShadowTrackedMaxBytes 是已跟踪文件的复制上限。
	ShadowTrackedMaxBytes = 64 * 1024 * 1024
	// ShadowIgnoredConfigMaxBytes 是忽略型配置文件的上限。
	//
	// **256 KiB**：这个上限比普通文件小得多。那些文件是凭证
	// 与工具链配置，正常只有几 KB；超过 256 KiB 说明它被
	// 当成了日志或数据文件，不该进影子。
	ShadowIgnoredConfigMaxBytes = 256 * 1024
	// ShadowMaxSkippedRecords 是跳过记录的上限。
	ShadowMaxSkippedRecords = 200
)

// 跳过原因。对应 SKIP_REASONS。
const (
	// ShadowSkipTrackedTooLarge 表示已跟踪文件超限。
	ShadowSkipTrackedTooLarge = "tracked_too_large"
	// ShadowSkipUntrackedTooLarge 表示未跟踪文件超限。
	ShadowSkipUntrackedTooLarge = "untracked_too_large"
	// ShadowSkipIgnoredConfigTooLarge 表示忽略型配置超限。
	ShadowSkipIgnoredConfigTooLarge = "ignored_config_too_large"
	// ShadowSkipSymlinkOrDir 表示符号链接或子模块。
	ShadowSkipSymlinkOrDir = "symlink_or_dir"
	// ShadowSkipUnsafePath 表示路径逃出项目根。
	ShadowSkipUnsafePath = "unsafe_path"
	// ShadowSkipReadFailed 表示读取失败。
	ShadowSkipReadFailed = "read_failed"
)

// ShadowSkipReasonMessages 是跳过原因的人话解释。
var ShadowSkipReasonMessages = map[string]string{
	ShadowSkipTrackedTooLarge:       "tracked file exceeds the shadow copy limit",
	ShadowSkipUntrackedTooLarge:     "untracked file exceeds the shadow copy limit",
	ShadowSkipIgnoredConfigTooLarge: "ignored config exceeds the shadow copy limit",
	ShadowSkipSymlinkOrDir:          "symlink or submodule is not expanded in a shadow",
	ShadowSkipUnsafePath:            "path escapes the project root",
	ShadowSkipReadFailed:            "file could not be read while copying",
}

// ShadowNoiseDirs 是影子复制时跳过的目录名。
//
// **按路径段匹配而不是只看目录名**：`src/node_modules/x` 也算噪音。
var ShadowNoiseDirs = map[string]struct{}{
	".git":          {},
	".chiron":       {},
	"node_modules":  {},
	"__pycache__":   {},
	"venv":          {},
	".venv":         {},
	"dist":          {},
	"build":         {},
	"target":        {},
	"out":           {},
	".idea":         {},
	".vscode":       {},
	".pytest_cache": {},
	".mypy_cache":   {},
	".ruff_cache":   {},
	".next":         {},
	".nuxt":         {},
	".turbo":        {},
	".cache":        {},
	".svelte-kit":   {},
	".parcel-cache": {},
	".gradle":       {},
	".m2":           {},
	"coverage":      {},
}

// ShadowIgnoredConfigNames 是需要特殊处理的忽略型配置文件名。
var ShadowIgnoredConfigNames = map[string]struct{}{
	".env":             {},
	".npmrc":           {},
	".netrc":           {},
	".python-version":  {},
	".tool-versions":   {},
	".nvmrc":           {},
	".node-version":    {},
	".ruby-version":    {},
	".go-version":      {},
	".editorconfig":    {},
	".env.local":       {},
	".env.development": {},
	".env.test":        {},
	".env.production":  {},
}

// NormalizeShadowRel 归一一个相对路径。
func NormalizeShadowRel(rel string) string {
	return strings.Trim(strings.ReplaceAll(rel, "\\", "/"), "/")
}

// IsShadowNoisePath 判断路径是否落在噪音目录里。
//
// 对应 `is_noise`。**按路径段匹配**：只看最后一段的话，
// `src/node_modules/pkg/index.js` 会被当成正常文件复制进影子。
func IsShadowNoisePath(relative string) bool {
	for _, part := range strings.Split(NormalizeShadowRel(relative), "/") {
		if part == "" {
			continue
		}
		if _, isNoise := ShadowNoiseDirs[part]; isNoise {
			return true
		}
	}
	return false
}

// IsShadowIgnoredConfigName 判断是否是需要特殊对待的配置文件名。
//
// 对应 `is_ignored_config_name`。**只看基名**，且
// **`.env.` 前缀一律算**：`.env.staging`、`.env.backup` 这些
// 没在固定列表里的变体同样是凭证文件。
func IsShadowIgnoredConfigName(relative string) bool {
	normalized := NormalizeShadowRel(relative)
	if normalized == "" {
		return false
	}
	base := strings.ToLower(normalized)
	if index := strings.LastIndex(base, "/"); index >= 0 {
		base = base[index+1:]
	}
	if _, known := ShadowIgnoredConfigNames[base]; known {
		return true
	}
	return strings.HasPrefix(base, ".env.")
}

// ShadowOversizeReason 判断一个文件是否超过复制上限。
//
// 对应 `oversize_reason`。**忽略型配置分支优先且不管 tracked**：
//
//	这让 `.npmrc` 无论有没有被 git 跟踪，都用 256 KiB 的小上限。
//	走 tracked 分支的话它会拿到 64 MiB 的额度，而那个额度
//	是为源码文件设的。
func ShadowOversizeReason(relative string, size int64, tracked bool) string {
	if IsShadowIgnoredConfigName(relative) {
		if size > ShadowIgnoredConfigMaxBytes {
			return ShadowSkipIgnoredConfigTooLarge
		}
		return ""
	}

	limit := int64(ShadowUntrackedMaxBytes)
	reason := ShadowSkipUntrackedTooLarge
	if tracked {
		limit = ShadowTrackedMaxBytes
		reason = ShadowSkipTrackedTooLarge
	}
	if size <= limit {
		return ""
	}
	return reason
}

// ShadowSkipRecord 是一条跳过记录。
type ShadowSkipRecord struct {
	Path   string
	Reason string
	Size   int64
}

// RecordShadowSkip 追加一条跳过记录。
//
// 对应 `record_skip`。**达到上限就不再追加**（不是替换）：
// 保留最先被跳过的那些。最早的几条通常最能说明「为什么
// 这个影子不完整」，后面的几千条是同一个原因的重复。
func RecordShadowSkip(sink *[]ShadowSkipRecord, relative, reason string, size int64) {
	if sink == nil {
		return
	}
	if len(*sink) >= ShadowMaxSkippedRecords {
		return
	}
	*sink = append(*sink, ShadowSkipRecord{
		Path:   NormalizeShadowRel(relative),
		Reason: reason,
		Size:   size,
	})
}

// IsShadowPlainRelativePath 判断路径是否是安全的普通相对路径。
//
// 对应 `_is_plain_relative`。**四道拒绝**：
//
//  1. 空
//  2. 以 `/` 开头（绝对路径）
//  3. **`^[A-Za-z]:` 盘符开头**：`C:foo` 在 Windows 上是相对
//     路径，但它跨了盘符语义，落到影子里会指向别处
//  4. 任一段是 `..`
//
// 返回 false 的路径要用 `unsafe_path` 记录并跳过。
func IsShadowPlainRelativePath(relative string) bool {
	normalized := strings.ReplaceAll(relative, "\\", "/")

	if normalized == "" {
		return false
	}
	if strings.HasPrefix(normalized, "/") || strings.HasPrefix(normalized, "../") {
		return false
	}
	// **盘符开头**
	if len(normalized) >= 2 && normalized[1] == ':' &&
		((normalized[0] >= 'A' && normalized[0] <= 'Z') ||
			(normalized[0] >= 'a' && normalized[0] <= 'z')) {
		return false
	}
	for _, part := range strings.Split(normalized, "/") {
		if part == ".." {
			return false
		}
	}
	return true
}

// SafeShadowSourcePath 解析一个影子复制的源路径。
//
// 对应 `_safe_source`。**先归一，再 resolve，再验包含**：
//
//	resolve 必须在包含检查之前——符号链接可以指向根外面，
//	字符串层面看不出来。
//
// 返回空串表示不安全。
func SafeShadowSourcePath(realRoot, relative string) string {
	normalized := strings.Trim(strings.ReplaceAll(relative, "\\", "/"), "/")
	if normalized == "" || normalized == ".." || strings.HasPrefix(normalized, "../") {
		return ""
	}

	candidate := filepath.Join(realRoot, filepath.FromSlash(normalized))
	resolved, err := filepath.Abs(candidate)
	if err != nil {
		return ""
	}
	resolvedRoot, err := filepath.Abs(realRoot)
	if err != nil {
		return ""
	}
	if realResolved, evalErr := filepath.EvalSymlinks(resolved); evalErr == nil {
		resolved = realResolved
	}
	if realRootResolved, evalErr := filepath.EvalSymlinks(resolvedRoot); evalErr == nil {
		resolvedRoot = realRootResolved
	}

	if !isPathInside(resolved, resolvedRoot) {
		return ""
	}
	return resolved
}

// ---------- git 环境 ----------

// ShadowGitEnvAllowList 是 git 子进程保留的环境变量白名单。
//
// **只保留 6 个**：PATH 与系统基本变量。其余全部丢弃——
// 环境里可能有 `GIT_*` 覆盖项、凭证变量、代理设置，
// 让它们进到影子操作里会改变行为且难以复现。
var ShadowGitEnvAllowList = []string{
	"PATH", "SYSTEMROOT", "WINDIR", "COMSPEC", "TEMP", "TMP",
}

// ShadowGitEnvFixed 是 git 子进程的固定环境变量。
var ShadowGitEnvFixed = map[string]string{
	// 不读系统级配置
	"GIT_CONFIG_NOSYSTEM": "1",
	// 不读全局配置（值由调用方补成 os.DevNull）
	"GIT_CONFIG_GLOBAL": "",
	// 绝不交互式提示
	"GIT_TERMINAL_PROMPT": "0",
	// 不做可选加锁（避免锁文件残留）
	"GIT_OPTIONAL_LOCKS": "0",
	// 不自动下载 LFS 对象
	"GIT_LFS_SKIP_SMUDGE": "1",
	// **禁止一切协议**：影子操作不该访问网络
	"GIT_ALLOW_PROTOCOL": "",
}

// BuildShadowGitEnv 构造 git 子进程的环境。
//
// 对应 `_git_env`。**白名单 + 六个固定值**；Windows 上
// 额外打开 `core.longpaths`——路径超过 260 字符时 git 会失败，
// 而影子目录的路径本来就长。
func BuildShadowGitEnv(source map[string]string, devNull string, isWindows bool) map[string]string {
	env := make(map[string]string, len(ShadowGitEnvAllowList)+8)

	for _, name := range ShadowGitEnvAllowList {
		if value, exists := source[name]; exists {
			env[name] = value
		}
	}
	for name, value := range ShadowGitEnvFixed {
		env[name] = value
	}
	env["GIT_CONFIG_GLOBAL"] = devNull

	if isWindows {
		env["GIT_CONFIG_COUNT"] = "1"
		env["GIT_CONFIG_KEY_0"] = "core.longpaths"
		env["GIT_CONFIG_VALUE_0"] = "true"
	}
	return env
}

// ---------- porcelain 解析 ----------

// ParsePorcelainTrackedChanges 解析 `git status --porcelain -z` 的已跟踪变更。
//
// 对应 `dirty_tracked_paths`。**`-z` 格式的两处陷阱**：
//
//  1. 每项形如 `XY <path>`，前两字节是状态，第三字节是空格
//  2. **状态含 `R`（重命名）或 `C`（复制）时会跟一个额外项**
//     ——那是原路径。不跳过它的话，那个原路径会被当成一条
//     独立记录，而它的前两字节是路径的一部分，解析出垃圾
func ParsePorcelainTrackedChanges(output []string) []string {
	out := make([]string, 0, len(output))
	index := 0
	for index < len(output) {
		raw := output[index]
		index++
		if raw == "" {
			continue
		}
		if len(raw) < 4 {
			continue
		}
		status := raw[:2]
		path := raw[3:]
		if path == "" {
			continue
		}
		if strings.ContainsAny(status, "RC") {
			// **跳过原路径那一项**
			index++
		}
		out = append(out, path)
	}
	return out
}

// ---------- 仓库状态 ----------

// ShadowRepoState 是真实仓库的状态。
type ShadowRepoState struct {
	Head   string
	Branch string
}

// NormalizeShadowBranch 归一分支名。
//
// `git rev-parse --abbrev-ref HEAD` 在 detached HEAD 时返回
// 字面量 `"HEAD"`。那不是分支名，转成空串——否则它会被
// 当成一个叫 "HEAD" 的分支，而漂移检测会永远报「分支变了」。
func NormalizeShadowBranch(branch string) string {
	if branch == "HEAD" {
		return ""
	}
	return branch
}

// DescribeShadowSkip 返回一条跳过记录的人话描述。
func DescribeShadowSkip(record ShadowSkipRecord) string {
	message := ShadowSkipReasonMessages[record.Reason]
	if message == "" {
		message = record.Reason
	}
	return record.Path + ": " + message
}

// SummarizeShadowSkips 返回跳过记录的一行摘要。
func SummarizeShadowSkips(records []ShadowSkipRecord, copied int) string {
	if len(records) == 0 {
		return "shadow copy: " + itoaShadow(copied) + " copied, 0 skipped"
	}

	counts := map[string]int{}
	for _, record := range records {
		counts[record.Reason]++
	}
	parts := make([]string, 0, len(counts))
	// **按固定顺序输出**：map 遍历无序，日志要可比
	for _, reason := range []string{
		ShadowSkipTrackedTooLarge, ShadowSkipUntrackedTooLarge,
		ShadowSkipIgnoredConfigTooLarge, ShadowSkipSymlinkOrDir,
		ShadowSkipUnsafePath, ShadowSkipReadFailed,
	} {
		if count, exists := counts[reason]; exists {
			parts = append(parts, reason+"="+itoaShadow(count))
		}
	}
	note := ""
	if len(records) >= ShadowMaxSkippedRecords {
		note = " (capped at " + itoaShadow(ShadowMaxSkippedRecords) + ")"
	}
	return "shadow copy: " + itoaShadow(copied) + " copied, " +
		itoaShadow(len(records)) + " skipped" + note + " [" + strings.Join(parts, " ") + "]"
}

// itoaShadow 整数转字符串。
func itoaShadow(value int) string {
	if value == 0 {
		return "0"
	}
	negative := value < 0
	if negative {
		value = -value
	}
	digits := make([]byte, 0, 8)
	for value > 0 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
		value /= 10
	}
	if negative {
		return "-" + string(digits)
	}
	return string(digits)
}

// DiscoverShadowRepoRoot 解析项目的 git 仓库根。
//
// 对应 `repo_root` + `require_repo_root`。**根必须等于项目根**：
// monorepo 的子目录不是仓库根，那种布局在 v1 不支持——影子的
// 基线提交会以子目录为界，而 git 的 tree 是整个仓库的。
func DiscoverShadowRepoRoot(reportedRoot, projectRoot string) (string, error) {
	if strings.TrimSpace(reportedRoot) == "" {
		return "", ShadowRepoError("git did not report a repository root")
	}

	resolvedReported, err := filepath.Abs(reportedRoot)
	if err != nil {
		return "", ShadowRepoError("git did not report a repository root")
	}
	resolvedProject, err := filepath.Abs(projectRoot)
	if err != nil {
		return "", ShadowRepoError("project root is not resolvable")
	}

	if !sameFoldedPath(resolvedReported, resolvedProject) {
		return "", ShadowRepoError(
			"shadow mode requires the project root to be the git repository root; " +
				"monorepo subdirectories are not supported in v1")
	}
	return resolvedReported, nil
}

// ShadowRepoError 是影子仓库的错误。
type ShadowRepoError string

// Error 实现 error。
func (e ShadowRepoError) Error() string { return string(e) }

// sameFoldedPath 大小写不敏感地比较路径。
func sameFoldedPath(left, right string) bool {
	return strings.EqualFold(filepath.Clean(left), filepath.Clean(right))
}

// ShadowWorktreeExistsError 构造「工作树已存在」的错误。
func ShadowWorktreeExistsError(worktree string) error {
	return ShadowRepoError("shadow worktree already exists: " + worktree)
}

// DescribeShadowRepoState 返回仓库状态的一行描述。
func DescribeShadowRepoState(state ShadowRepoState) string {
	head := state.Head
	if head == "" {
		head = "(no HEAD)"
	} else if len(head) > 12 {
		head = head[:12]
	}
	branch := state.Branch
	if branch == "" {
		branch = "(detached)"
	}
	return "shadow repo: head=" + head + " branch=" + branch
}

// ReadShadowRepoStateFile 从磁盘读取一个文件的字节数（用于估算）。
//
// 这里只用它做「大小是否可读」，读不到返回 0——
// 影子复制不该因为一次 stat 失败就整体失败。
func ShadowFileSize(path string) int64 {
	info, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return info.Size()
}
