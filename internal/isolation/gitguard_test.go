package isolation

import (
	"strings"
	"testing"
)

func TestShadowGitGuardConstants(t *testing.T) {
	if ShadowGitDeniedPrefix != "shadow_git_denied: " {
		t.Fatalf("前缀不对：%q", ShadowGitDeniedPrefix)
	}
	// **11 个值选项**
	if len(ShadowGitValueOptions) != 11 {
		t.Fatalf("应有 11 个：%d", len(ShadowGitValueOptions))
	}
	// **13 个破坏性子命令**
	if len(ShadowGitDestructiveSubcommands) != 13 {
		t.Fatalf("应有 13 个：%d", len(ShadowGitDestructiveSubcommands))
	}
	// **3 组危险选项**
	if len(ShadowGitDestructiveFlags) != 3 {
		t.Fatalf("应有 3 组：%d", len(ShadowGitDestructiveFlags))
	}
	// **4 个凭据敏感子命令**
	if len(ShadowGitCredentialSensitive) != 4 {
		t.Fatalf("应有 4 个：%d", len(ShadowGitCredentialSensitive))
	}
	if ShadowGitShortRevisionMinChars != 7 {
		t.Fatalf("短哈希下限不对：%d", ShadowGitShortRevisionMinChars)
	}
}

// ---------- 激活判定 ----------

// **shadow_root 优先于 mode**。
func TestShadowGitActive(t *testing.T) {
	// shadow_root 有值
	if !ShadowGitActive("/shadow", "") {
		t.Fatal("有 shadow_root 应激活")
	}
	// **mode 是 shadow**
	if !ShadowGitActive("", "shadow") {
		t.Fatal("mode 应激活")
	}
	// **大小写与空白不敏感**
	if !ShadowGitActive("", "  SHADOW  ") {
		t.Fatal("应归一")
	}

	// 都不满足
	for _, testCase := range [][2]string{
		{"", ""},
		{"", "none"},
		{"", "full"},
		{"  ", "none"},
	} {
		if ShadowGitActive(testCase[0], testCase[1]) {
			t.Errorf("%v 不该激活", testCase)
		}
	}
}

// ---------- 子命令解析 ----------

// **值选项跳两格**。
func TestSplitGitSubcommand(t *testing.T) {
	// 普通
	sub, rest := SplitGitSubcommand([]string{"status", "--short"})
	if sub != "status" {
		t.Fatalf("子命令不对：%q", sub)
	}
	if len(rest) != 1 || rest[0] != "--short" {
		t.Fatalf("剩余不对：%v", rest)
	}

	// **`-C` 跳两格**
	sub, rest = SplitGitSubcommand([]string{"-C", "/path", "status", "-s"})
	if sub != "status" {
		t.Fatalf("应跳过 -C 的值：%q", sub)
	}
	if len(rest) != 1 {
		t.Fatalf("剩余不对：%v", rest)
	}

	// **`--git-dir` 跳两格**
	sub, _ = SplitGitSubcommand([]string{"--git-dir", "/repo/.git", "log"})
	if sub != "log" {
		t.Fatalf("应跳过 --git-dir 的值：%q", sub)
	}

	// 单格选项
	sub, _ = SplitGitSubcommand([]string{"--no-pager", "log"})
	if sub != "log" {
		t.Fatalf("应跳过 --no-pager：%q", sub)
	}

	// **`--` 之后的第一项**
	sub, rest = SplitGitSubcommand([]string{"--", "status", "-s"})
	if sub != "status" {
		t.Fatalf("`--` 后应是子命令：%q", sub)
	}
	if len(rest) != 1 {
		t.Fatalf("剩余不对：%v", rest)
	}

	// **没有子命令**
	sub, rest = SplitGitSubcommand([]string{"--version"})
	if sub != "" {
		t.Fatalf("不该有子命令：%q", sub)
	}
	if len(rest) != 0 {
		t.Fatalf("剩余应是空：%v", rest)
	}

	// 空 argv
	sub, rest = SplitGitSubcommand(nil)
	if sub != "" || len(rest) != 0 {
		t.Fatalf("应是空：%q %v", sub, rest)
	}

	// 全是选项
	sub, _ = SplitGitSubcommand([]string{"-C", "/p", "-c", "a=b"})
	if sub != "" {
		t.Fatalf("不该有子命令：%q", sub)
	}
}

// ---------- 版本识别 ----------

// **两条判据取或**。
func TestLooksLikeGitRevision(t *testing.T) {
	// markers
	for _, arg := range []string{
		"HEAD~1", "HEAD^", "main..dev", "@{upstream}", "a~2", "x^",
	} {
		if !LooksLikeGitRevision(arg) {
			t.Errorf("%q 应判为版本", arg)
		}
	}

	// **短哈希（>= 7 位十六进制）**
	for _, arg := range []string{
		"deadbeef", "abc1234", "1234567", "DEADBEEF", "abcdef0123456789",
	} {
		if !LooksLikeGitRevision(arg) {
			t.Errorf("%q 应判为版本", arg)
		}
	}

	// **不是版本**
	for _, arg := range []string{
		"abc",    // 太短
		"abcdef", // 6 位，仍太短
		"main",   // 非十六进制
		"",       // 空
		"--stat", // 选项
		"a.go",   // 文件名（含点但不是 ..）
		"hello!", // 非十六进制
	} {
		if LooksLikeGitRevision(arg) {
			t.Errorf("%q 不该判为版本", arg)
		}
	}
}

// ---------- 拒绝文本 ----------

// **三段 + 出口**。
func TestGitDenialText(t *testing.T) {
	text := GitDenialText("reset", "会移动影子 HEAD")

	if !strings.HasPrefix(text, ShadowGitDeniedPrefix) {
		t.Fatalf("应有前缀：%q", text)
	}
	if !strings.Contains(text, "`git reset`") {
		t.Fatalf("应含命令：%q", text)
	}
	if !strings.Contains(text, "会移动影子 HEAD") {
		t.Fatalf("应含理由：%q", text)
	}
	// **出口**
	if !strings.Contains(text, "真实项目里自行执行") {
		t.Fatalf("应给出出口：%q", text)
	}
	if !strings.Contains(text, "影子共享真实仓库的 .git") {
		t.Fatalf("应说明成因：%q", text)
	}
}

// ---------- 破坏性判定 ----------

// **子命令本身**。
func TestGitDestructiveReasonSubcommand(t *testing.T) {
	for _, subcommand := range []string{
		"worktree", "gc", "prune", "repack", "filter-branch",
		"update-ref", "symbolic-ref", "checkout", "switch",
		"reset", "stash", "submodule", "clean",
	} {
		reason := GitDestructiveReason(subcommand, nil)
		if reason == "" {
			t.Errorf("%q 应被拒", subcommand)
		}
		if !strings.HasPrefix(reason, ShadowGitDeniedPrefix) {
			t.Errorf("%q 消息前缀不对：%q", subcommand, reason)
		}
	}

	// 安全子命令
	for _, subcommand := range []string{"status", "diff", "log", "add", "commit"} {
		if reason := GitDestructiveReason(subcommand, nil); reason != "" {
			t.Errorf("%q 不该被拒：%q", subcommand, reason)
		}
	}
}

// **子命令 + 危险选项**。
func TestGitDestructiveReasonFlags(t *testing.T) {
	// branch -D
	reason := GitDestructiveReason("branch", []string{"-D", "feature"})
	if reason == "" {
		t.Fatal("应被拒")
	}
	if !strings.Contains(reason, "branch -D") {
		t.Fatalf("应含具体选项：%q", reason)
	}

	// tag -d
	if reason := GitDestructiveReason("tag", []string{"-d", "v1"}); reason == "" {
		t.Fatal("tag -d 应被拒")
	}

	// remote add
	if reason := GitDestructiveReason("remote", []string{"add", "origin", "url"}); reason == "" {
		t.Fatal("remote add 应被拒")
	}

	// **`--force` 长选项**
	if reason := GitDestructiveReason("branch", []string{"--force"}); reason == "" {
		t.Fatal("--force 应被拒")
	}

	// 安全选项
	if reason := GitDestructiveReason("branch", []string{"--list"}); reason != "" {
		t.Fatalf("不该拒：%q", reason)
	}
}

// **`--flag=value` 只对长选项**。
func TestGitDestructiveReasonFlagEquals(t *testing.T) {
	// **`--delete=force` 形式**
	reason := GitDestructiveReason("branch", []string{"--delete=force"})
	if reason == "" {
		t.Fatal("长选项的 = 形式应被拒")
	}

	// 安全检查（不是危险选项的长选项）
	if reason := GitDestructiveReason("branch", []string{"--contains=main"}); reason != "" {
		t.Fatalf("不该拒：%q", reason)
	}
}

// **短选项不做前缀匹配**。
func TestGitDestructiveReasonShortNoPrefix(t *testing.T) {
	// `-Dfile` 不该被当成 `-d`（`-d` 是 2 字符，长度不大于 2）
	// 但它本身也不在 flags 里，所以应放行
	reason := GitDestructiveReason("branch", []string{"-Dnewname"})

	if reason != "" {
		t.Fatalf("短选项不该前缀匹配：%q", reason)
	}
}

// ---------- 凭据敏感 ----------

// **四个子命令全拦**。
func TestGitCredentialReasonSensitive(t *testing.T) {
	for _, subcommand := range []string{"show", "cat-file", "config", "reflog"} {
		reason := GitCredentialReason(subcommand, nil)
		if reason == "" {
			t.Errorf("%q 应被拒", subcommand)
		}
		if !strings.Contains(reason, "credential policy is isolated") {
			t.Errorf("%q 应说明策略：%q", subcommand, reason)
		}
		if !strings.Contains(reason, "standard") {
			t.Errorf("%q 应给出切换方式：%q", subcommand, reason)
		}
	}
}

// **`log` / `diff` 的三种危险形态**。
func TestGitCredentialReasonLogDiff(t *testing.T) {
	// patch 选项
	for _, arg := range []string{"-p", "--patch", "-u", "--word-diff", "-U5"} {
		reason := GitCredentialReason("log", []string{arg})
		if reason == "" {
			t.Errorf("log %q 应被拒", arg)
		}
		if !strings.Contains(reason, "print committed file content") {
			t.Errorf("log %q 消息不对：%q", arg, reason)
		}
	}

	// **版本引用**
	reason := GitCredentialReason("diff", []string{"HEAD~1"})
	if reason == "" {
		t.Fatal("版本引用应被拒")
	}
	if !strings.Contains(reason, "historical commit") {
		t.Fatalf("消息不对：%q", reason)
	}

	// **短哈希**
	if reason := GitCredentialReason("log", []string{"deadbeef"}); reason == "" {
		t.Fatal("短哈希应被拒")
	}

	// 安全参数
	for _, arg := range []string{"--stat", "--oneline", "5"} {
		if reason := GitCredentialReason("log", []string{arg}); reason != "" {
			t.Errorf("log %q 不该拒：%q", arg, reason)
		}
	}

	// **其他子命令不查 patch**
	if reason := GitCredentialReason("status", []string{"-p"}); reason != "" {
		t.Fatalf("status 不该查 patch：%q", reason)
	}
}

// ---------- 总入口 ----------

// **四步顺序**。
func TestShadowGitDenial(t *testing.T) {
	// 1. 空 argv
	if got := ShadowGitDenial(nil, true); got != "" {
		t.Fatalf("空 argv 应放行：%q", got)
	}

	// 2. **拆不出子命令**
	if got := ShadowGitDenial([]string{"--version"}, true); got != "" {
		t.Fatalf("无子命令应放行：%q", got)
	}

	// 3. **破坏性：与凭据策略无关**
	for _, isolated := range []bool{true, false} {
		got := ShadowGitDenial([]string{"reset", "--hard"}, isolated)
		if got == "" {
			t.Errorf("reset 应被拒（isolated=%v）", isolated)
		}
	}

	// 4. **凭据检查只在隔离策略下**
	if got := ShadowGitDenial([]string{"show", "HEAD:.env"}, false); got != "" {
		t.Fatalf("standard 策略不该拦 show：%q", got)
	}
	if got := ShadowGitDenial([]string{"show", "HEAD:.env"}, true); got == "" {
		t.Fatal("isolated 策略应拦 show")
	}
}

// **安全命令放行**。
func TestShadowGitDenialAllowed(t *testing.T) {
	for _, argv := range [][]string{
		{"status"},
		{"diff"},
		{"add", "src/main.go"},
		{"commit", "-m", "msg"},
		{"-C", "/repo", "status"},
	} {
		if got := ShadowGitDenial(argv, true); got != "" {
			t.Errorf("%v 不该拒：%q", argv, got)
		}
	}
}

// **带激活判定的完整入口**。
func TestFullShadowGitDenial(t *testing.T) {
	// 不在影子 → 放行
	if got := FullShadowGitDenial([]string{"reset", "--hard"}, "", "none", true); got != "" {
		t.Fatalf("不在影子应放行：%q", got)
	}

	// 在影子 → 拒
	if got := FullShadowGitDenial([]string{"reset", "--hard"}, "/shadow", "", true); got == "" {
		t.Fatal("在影子应拒")
	}

	// mode 是 shadow
	if got := FullShadowGitDenial([]string{"gc"}, "", "shadow", false); got == "" {
		t.Fatal("mode=shadow 应拒")
	}
}

// ---------- 整树暂存 ----------

// **三种形态**。
func TestStagesWholeTree(t *testing.T) {
	// 1. 整树选项
	for _, flag := range []string{"-A", "--all", "--no-ignore-removal", ":/"} {
		if !StagesWholeTree([]string{"add", flag}) {
			t.Errorf("add %q 应判整树", flag)
		}
	}

	// 2. **单独 `.`**
	if !StagesWholeTree([]string{"add", "."}) {
		t.Fatal("add . 应判整树")
	}

	// 3. **组合短选项**
	if !StagesWholeTree([]string{"add", "-vA"}) {
		t.Fatal("add -vA 应判整树")
	}
	if !StagesWholeTree([]string{"add", "-Av"}) {
		t.Fatal("add -Av 应判整树")
	}

	// 显式路径不算
	for _, argv := range [][]string{
		{"add", "src/main.go"},
		{"add", "-v", "a.go"},
		{"add", "--", "a.go"},
	} {
		if StagesWholeTree(argv) {
			t.Errorf("%v 不该判整树", argv)
		}
	}

	// **非 add 子命令**
	for _, argv := range [][]string{
		{"commit", "-a", "-m", "x"},
		{"status", "-A"},
		{"log", "."},
	} {
		if StagesWholeTree(argv) {
			t.Errorf("%v 不该判整树", argv)
		}
	}
}

// `--` 之后的 `.` 也算。
func TestStagesWholeTreeAfterSeparator(t *testing.T) {
	if !StagesWholeTree([]string{"add", "--", "."}) {
		t.Fatal("`--` 之后的 . 仍是整树")
	}
}

// ---------- 描述 ----------

func TestDescribeShadowGitPolicy(t *testing.T) {
	// 未激活
	desc := DescribeShadowGitPolicy(false, true)
	if !strings.Contains(desc, "inactive") {
		t.Fatalf("应说未激活：%q", desc)
	}

	// 激活 + 隔离
	desc = DescribeShadowGitPolicy(true, true)
	if !strings.Contains(desc, "active") {
		t.Fatalf("应说激活：%q", desc)
	}
	if !strings.Contains(desc, "policy=isolated") {
		t.Fatalf("应说策略：%q", desc)
	}
	if !strings.Contains(desc, "13 destructive") {
		t.Fatalf("应含破坏性数量：%q", desc)
	}
	if !strings.Contains(desc, "4 credentialed") {
		t.Fatalf("应含凭据数量：%q", desc)
	}

	// standard
	desc = DescribeShadowGitPolicy(true, false)
	if !strings.Contains(desc, "policy=standard") {
		t.Fatalf("应说 standard：%q", desc)
	}
}

// ---------- 端到端 ----------

// 影子里的危险 git 操作被逐层拦下。
func TestShadowGitGuardEndToEnd(t *testing.T) {
	shadowRoot := "/shadow/abc"
	mode := "shadow"

	// 1. **破坏性：reset**
	reason := FullShadowGitDenial([]string{"reset", "--hard", "HEAD"},
		shadowRoot, mode, false)
	if reason == "" {
		t.Fatal("reset 应被拒")
	}
	if !strings.Contains(reason, "移动影子 HEAD") {
		t.Fatalf("应含理由：%q", reason)
	}

	// 2. **凭据：show**
	reason = FullShadowGitDenial([]string{"show", "HEAD:.env"},
		shadowRoot, mode, true)
	if reason == "" {
		t.Fatal("show 应被拒")
	}
	if !strings.Contains(reason, "blob") {
		t.Fatalf("应说明风险：%q", reason)
	}

	// 3. **组合选项绕过尝试**
	reason = FullShadowGitDenial([]string{"add", "-vA"},
		shadowRoot, mode, false)
	// 注意：add -vA 本身不被 shadow_git_denial 拦（那是
	// stages_whole_tree 的职责），但应能被 StagesWholeTree 识别
	if reason != "" {
		t.Fatalf("add 不该被守卫直接拒：%q", reason)
	}
	if !StagesWholeTree([]string{"add", "-vA"}) {
		t.Fatal("应被整树检查识别")
	}

	// 4. **安全操作**
	for _, argv := range [][]string{
		{"status"}, {"diff", "--stat"}, {"add", "a.go"},
		{"-C", "/repo", "status"},
	} {
		if reason := FullShadowGitDenial(argv, shadowRoot, mode, true); reason != "" {
			t.Errorf("%v 不该拒：%q", argv, reason)
		}
	}
}

// 影子 git 守卫与前一轮 sandboxcheck 的挂钩。
func TestShadowGitGuardHookWiring(t *testing.T) {
	// 模拟 sandboxcheck 的 ShadowGitDenial 钩子
	hook := func(args []string) string {
		return ShadowGitDenial(args, true)
	}

	// 危险
	if got := hook([]string{"reset", "--hard"}); got == "" {
		t.Fatal("钩子应拒绝")
	}
	// 安全
	if got := hook([]string{"status"}); got != "" {
		t.Fatalf("钩子应放行：%q", got)
	}

	// 整树暂存钩子
	wholeTreeHook := func(argv []string) bool {
		return StagesWholeTree(argv)
	}
	if !wholeTreeHook([]string{"add", "-A"}) {
		t.Fatal("应识别整树")
	}
	if wholeTreeHook([]string{"add", "a.go"}) {
		t.Fatal("显式路径不该识别")
	}
}
