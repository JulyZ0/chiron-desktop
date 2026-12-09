package isolation

import (
	"fmt"
	"strings"
)

// 影子 git 守卫的常量。对应 shadow/git_guard.py:5-81 / 181。
const (
	// ShadowGitDeniedPrefix 是拒绝消息的前缀。
	ShadowGitDeniedPrefix = "shadow_git_denied: "
)

// ShadowGitValueOptions 是后面跟一个值、解析时要跳过的选项。
//
// **跳过的理由**：`git -C /path status` 里 `/path` 是值，
// 不跳过的话它会被当成子命令，而真正的子命令 `status` 就
// 永远不会被检查。
var ShadowGitValueOptions = map[string]struct{}{
	"-C": {}, "-c": {}, "--git-dir": {}, "--work-tree": {},
	"--namespace": {}, "--exec-path": {}, "--config": {},
	"--config-env": {}, "--super-prefix": {},
	"--upload-pack": {}, "--receive-pack": {},
}

// ShadowGitDestructiveSubcommands 是完全禁止的子命令及其理由。
var ShadowGitDestructiveSubcommands = map[string]string{
	"worktree":      "影子本身就是一个 linked worktree，增删 worktree 会改真实仓库的 .git/worktrees",
	"gc":            "会重写真实仓库的对象库，并可能回收影子正在引用的对象",
	"prune":         "会删除真实仓库的对象/refs 记录",
	"repack":        "会重写真实仓库的对象库",
	"filter-branch": "会重写真实仓库历史",
	"update-ref":    "会直接改真实仓库的 refs",
	"symbolic-ref":  "会改 HEAD/refs 指向",
	"checkout":      "切换分支后 apply 的内容可能来自另一个分支的上下文",
	"switch":        "切换分支后 apply 的内容可能来自另一个分支的上下文",
	"reset":         "会移动影子 HEAD 并丢弃工作区状态，apply 的基准随之失效",
	"stash":         "stash 写的是真实仓库共享的 refs/stash",
	"submodule":     "子模块操作会改真实仓库的工作区与配置",
	"clean":         "会删掉影子里的未跟踪文件（含密钥占位），使 base manifest 与磁盘脱节",
}

// ShadowGitDestructiveFlagGroup 是一组「子命令 + 危险选项」。
type ShadowGitDestructiveFlagGroup struct {
	Subcommand string
	Flags      map[string]struct{}
	Reason     string
}

// ShadowGitDestructiveFlags 是带危险选项的子命令。
var ShadowGitDestructiveFlags = []ShadowGitDestructiveFlagGroup{
	{
		Subcommand: "branch",
		Flags: map[string]struct{}{
			"-d": {}, "-D": {}, "-m": {}, "-M": {}, "-c": {}, "-C": {},
			"--delete": {}, "--move": {}, "--copy": {}, "--force": {},
		},
		Reason: "会改真实仓库的分支 refs",
	},
	{
		Subcommand: "tag",
		Flags: map[string]struct{}{
			"-d": {}, "--delete": {}, "-f": {}, "--force": {},
			"-a": {}, "-s": {}, "-u": {},
		},
		Reason: "会改真实仓库的 tag refs",
	},
	{
		Subcommand: "remote",
		Flags: map[string]struct{}{
			"add": {}, "remove": {}, "rm": {}, "set-url": {},
			"rename": {}, "prune": {}, "set-head": {},
		},
		Reason: "会改真实仓库的 remote 配置（含凭据 URL）",
	},
}

// ShadowGitCredentialSensitive 是能读历史内容的子命令。
var ShadowGitCredentialSensitive = map[string]string{
	"show":     "能直接读历史里的 blob（`git show HEAD:.env` 绕过影子里的占位文件）",
	"cat-file": "能直接读对象库里的历史内容",
	"config":   "能读到仓库配置（remote URL 里可能带 token）",
	"reflog":   "能读到历史操作与提交内容",
}

// ShadowGitPatchFlags 是会输出文件内容的选项。
var ShadowGitPatchFlags = map[string]struct{}{
	"-p": {}, "--patch": {}, "-u": {}, "--full-diff": {},
	"--binary": {}, "--word-diff": {}, "-U": {},
}

// ShadowGitRevisionMarkers 是表示版本范围的标记。
var ShadowGitRevisionMarkers = []string{"~", "^", "..", "@{"}

// ShadowGitShortRevisionMinChars 是短哈希的最小长度。
//
// **7**：git 自己的短哈希下限。再短就无法保证唯一。
const ShadowGitShortRevisionMinChars = 7

// ShadowWholeTreeAddFlags 是会把整棵树暂存的选项。
var ShadowWholeTreeAddFlags = map[string]struct{}{
	"-A": {}, "--all": {}, "--no-ignore-removal": {}, ":/": {},
}

// ---------- 激活判定 ----------

// ShadowGitActive 判断当前是否在影子工作区里。
//
// 对应 `shadow_active`。**两条判据取或**：
//
//  1. `shadow_root` 有值
//  2. `workspace_mode` 等于 `shadow`（**大小写与空白不敏感**）
//
// 第 1 条优先：它说明影子**确实存在**，而模式只是配置意图。
// 只信模式的话，配置成 shadow 但影子还没建好时所有的 git
// 操作都会被拒——那时用户其实在真实仓库里。
func ShadowGitActive(shadowRoot, workspaceMode string) bool {
	if strings.TrimSpace(shadowRoot) != "" {
		return true
	}
	return strings.ToLower(strings.TrimSpace(workspaceMode)) == "shadow"
}

// ---------- 子命令解析 ----------

// SplitGitSubcommand 从 argv 里找出 git 子命令与它之后的参数。
//
// 对应 `split_subcommand`。**三种情况**：
//
//  1. `--` → 跳过它，**下一项就是子命令**
//  2. `-` 开头且在值选项表里 → **一次跳两格**（选项 + 值）
//  3. `-` 开头 → 跳一格
//  4. 其余 → 它就是子命令
//
// 第 2 条是关键：`git -C /path status` 不一次跳两格的话，
// `/path` 会被当成子命令，而真正的 `status` 永远不会被检查。
//
// 返回空子命令表示没有（比如 `git --version`）。
func SplitGitSubcommand(argv []string) (subcommand string, rest []string) {
	index := 0

	for index < len(argv) {
		token := argv[index]
		if token == "--" {
			index++
			break
		}
		if strings.HasPrefix(token, "-") {
			if _, needsValue := ShadowGitValueOptions[token]; needsValue {
				index += 2
				continue
			}
			index++
			continue
		}
		return token, argv[index+1:]
	}

	// `--` 之后的第一项
	if index < len(argv) {
		return argv[index], argv[index+1:]
	}
	return "", nil
}

// ---------- 版本识别 ----------

// LooksLikeGitRevision 判断一个参数是否像版本引用。
//
// 对应 `_looks_like_revision`。**两条判据取或**：
//
//  1. 含 `~` / `^` / `..` / `@{` 之一（`HEAD~1`、`a..b`、`@{upstream}`）
//  2. **去空白后至少 7 位且全十六进制**（短哈希）
//
// 第 2 条的长度下限是 git 自己的短哈希下限。少了它，`git log
// deadbeef` 这种历史访问会被放行。
func LooksLikeGitRevision(arg string) bool {
	for _, marker := range ShadowGitRevisionMarkers {
		if strings.Contains(arg, marker) {
			return true
		}
	}

	stripped := strings.TrimSpace(arg)
	if len(stripped) < ShadowGitShortRevisionMinChars {
		return false
	}
	for _, char := range stripped {
		isHex := (char >= '0' && char <= '9') ||
			(char >= 'a' && char <= 'f') || (char >= 'A' && char <= 'F')
		if !isHex {
			return false
		}
	}
	return true
}

// ---------- 拒绝文本 ----------

// GitDenialText 构造一条拒绝消息。
//
// 对应 `_denial_text`。**三段**：被拒的具体命令、理由、以及
// 「该怎么办」——包括「需要这类操作时请在真实项目里自行执行」。
//
// 最后那句是**出口**：完全堵死会让用户去想办法绕过守卫，
// 给出正当路径才让人愿意遵守。
func GitDenialText(hit, reason string) string {
	return ShadowGitDeniedPrefix + "`git " + hit + "` is not allowed inside a " +
		"shadow workspace — " + reason + ". " +
		"影子共享真实仓库的 .git，请改用文件工具或直接修改工作区文件；" +
		"需要这类操作时请在真实项目里自行执行"
}

// ---------- 危险子命令 ----------

// GitDestructiveReason 判断一个子命令是否破坏影子与真实仓库的关系。
//
// 对应 `_destructive_reason`。**两轮**：
//
//  1. 子命令本身在禁止表里 → 拒
//  2. 子命令 + 危险选项 → 拒
//
// 第 2 轮支持 `--flag=value` 形式，但**只对长度大于 2 的选项
// 做前缀匹配**：短选项 `-d` 不能前缀匹配，否则 `-Dfile` 会被
// 当成 `-d` 的变体——而 `-D` 与 `-d` 的语义完全不同。
func GitDestructiveReason(subcommand string, args []string) string {
	if reason, blocked := ShadowGitDestructiveSubcommands[subcommand]; blocked {
		return GitDenialText(subcommand, reason)
	}

	for _, group := range ShadowGitDestructiveFlags {
		if subcommand != group.Subcommand {
			continue
		}
		for _, arg := range args {
			if _, exact := group.Flags[arg]; exact {
				return GitDenialText(subcommand+" "+arg, group.Reason)
			}
			// **`--flag=value` 形式，仅限长选项**
			for flag := range group.Flags {
				if len(flag) > 2 && strings.HasPrefix(arg, flag+"=") {
					return GitDenialText(subcommand+" "+arg, group.Reason)
				}
			}
		}
	}
	return ""
}

// ---------- 凭据敏感 ----------

// GitCredentialReason 判断一个子命令是否会泄露历史里的密钥。
//
// 对应 `_credential_reason`。**两轮**：
//
//  1. 子命令在敏感表里（`show` / `cat-file` / `config` / `reflog`）
//  2. **`log` / `diff` 的三种危险形态**：
//     - `-p` / `--patch` 等会输出文件内容
//     - 含版本引用（历史 blob 里可能还有真密钥）
//     - `-U` 开头的差异上下文
//
// 成因：影子里的密钥文件被替换成了占位内容，但**真实仓库的
// 历史里还是原文**。所以任何能读历史的手段都绕过了脱敏。
func GitCredentialReason(subcommand string, args []string) string {
	if reason, sensitive := ShadowGitCredentialSensitive[subcommand]; sensitive {
		return ShadowGitDeniedPrefix + "`git " + subcommand + "` is blocked while " +
			"credential policy is isolated — " + reason +
			". 切换会话凭证策略为 standard 才能读仓库历史/配置"
	}

	if subcommand != "log" && subcommand != "diff" {
		return ""
	}

	for _, arg := range args {
		if _, patchy := ShadowGitPatchFlags[arg]; patchy {
			return ShadowGitDeniedPrefix + "`git " + subcommand + " " + arg +
				"` can print committed file content, which bypasses the redacted " +
				"secret files in the shadow. " +
				"切换会话凭证策略为 standard 才能读仓库历史/配置"
		}
		if strings.HasPrefix(arg, "--patch") || strings.HasPrefix(arg, "--word-diff") ||
			strings.HasPrefix(arg, "-U") {
			return ShadowGitDeniedPrefix + "`git " + subcommand + " " + arg +
				"` can print committed file content, which bypasses the redacted " +
				"secret files in the shadow. " +
				"切换会话凭证策略为 standard 才能读仓库历史/配置"
		}
		if LooksLikeGitRevision(arg) {
			return ShadowGitDeniedPrefix + "`git " + subcommand + " " + arg +
				"` targets a historical commit whose blob may still contain real " +
				"secrets. 切换会话凭证策略为 standard 才能读仓库历史/配置"
		}
	}
	return ""
}

// ---------- 总入口 ----------

// ShadowGitDenial 判断一条 git 命令在影子工作区里是否被拒。
//
// 对应 `shadow_git_denial`。**四步，顺序即优先级**：
//
//  1. 空 argv 或不在影子 → 放行
//  2. 拆子命令；**拆不出子命令 → 放行**（比如 `git --version`）
//  3. **破坏性检查 → 拒**（与凭据策略无关）
//  4. **仅在隔离凭据策略下**才做凭据检查
//
// 第 3 步先于第 4 步且不受策略影响：破坏性操作会改真实仓库的
// 结构，那是**无论什么凭据策略都不该发生**的。
//
// 第 4 步只在隔离策略下：standard 策略下用户明确要读密钥，
// 影子里的占位也不是他要的。
func ShadowGitDenial(argv []string, isolatedCredentials bool) string {
	if len(argv) == 0 {
		return ""
	}

	subcommand, rest := SplitGitSubcommand(argv)
	if subcommand == "" {
		return ""
	}

	if blocked := GitDestructiveReason(subcommand, rest); blocked != "" {
		return blocked
	}
	if isolatedCredentials {
		return GitCredentialReason(subcommand, rest)
	}
	return ""
}

// FullShadowGitDenial 是带影子激活判定的完整入口。
func FullShadowGitDenial(argv []string, shadowRoot, workspaceMode string,
	isolatedCredentials bool) string {

	if !ShadowGitActive(shadowRoot, workspaceMode) {
		return ""
	}
	return ShadowGitDenial(argv, isolatedCredentials)
}

// ---------- 整树暂存 ----------

// StagesWholeTree 判断一条 git 命令是否会把整棵树暂存。
//
// 对应 `stages_whole_tree`。**三种形态**：
//
//  1. 整树选项本身（`-A` / `--all` / `--no-ignore-removal` / `:/`）
//  2. **单独一个 `.`**
//  3. **组合短选项里含 `A`**（`-vA` 与 `-A -v` 等价）
//
// 第 3 条最容易被漏：`git add -vA` 会把所有文件加进去，而只
// 比对完整选项的话它会被放行。
//
// 只对 `add` 子命令返回真：其他子命令没有这个概念。
func StagesWholeTree(argv []string) bool {
	subcommand, rest := SplitGitSubcommand(argv)
	if subcommand != "add" {
		return false
	}

	for _, token := range rest {
		if token == "--" {
			continue
		}
		if _, wholeTree := ShadowWholeTreeAddFlags[token]; wholeTree {
			return true
		}
		if token == "." {
			return true
		}
		// **组合短选项里含 A**
		if strings.HasPrefix(token, "-") && !strings.HasPrefix(token, "--") &&
			strings.Contains(token[1:], "A") {
			return true
		}
	}
	return false
}

// ---------- 描述 ----------

// DescribeShadowGitPolicy 返回守卫策略的一行描述。
func DescribeShadowGitPolicy(active, isolatedCredentials bool) string {
	if !active {
		return "shadow git guard: inactive (not in a shadow workspace)"
	}
	credentials := "standard"
	if isolatedCredentials {
		credentials = "isolated"
	}
	return fmt.Sprintf(
		"shadow git guard: active, %d destructive subcommand(s), "+
			"%d credentialed subcommand(s), policy=%s",
		len(ShadowGitDestructiveSubcommands), len(ShadowGitCredentialSensitive),
		credentials)
}
