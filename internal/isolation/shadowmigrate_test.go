package isolation

import (
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestShadowMigrateConstants(t *testing.T) {
	if ShadowMigratePathsListedMax != 20 {
		t.Fatalf("路径上限不对：%d", ShadowMigratePathsListedMax)
	}
	if ShadowCancelledMessage != "shadow creation cancelled" {
		t.Fatalf("取消消息不对：%q", ShadowCancelledMessage)
	}
	// 十个错误码
	errs := []string{
		ShadowErrNotReady, ShadowErrBusy, ShadowErrRepoDrift,
		ShadowErrAlreadyApplied, ShadowErrNoBaseCommit, ShadowErrHeadUnreadable,
		ShadowErrNoCommits, ShadowErrSecretPaths, ShadowErrDirtyWorktree,
		ShadowErrCherryPick,
	}
	if len(errs) != 10 {
		t.Fatalf("应有 10 个错误码：%d", len(errs))
	}
}

// ---------- git 计数 ----------

// **空与非法都返回 0**。
func TestParseShadowGitCount(t *testing.T) {
	cases := map[string]int{
		"0":     0,
		"3":     3,
		"  12 ": 12,
		"":      0,
		"abc":   0,
		"\n":    0,
		"-1":    -1,
	}
	for raw, want := range cases {
		if got := ParseShadowGitCount(raw); got != want {
			t.Errorf("%q 应得 %d：%d", raw, want, got)
		}
	}
}

// **基线为空 → 0**。
func TestCountUnmigratedShadowCommits(t *testing.T) {
	called := false
	gitCount := func(string) int {
		called = true
		return 5
	}

	// 空基线
	if got := CountUnmigratedShadowCommits("", gitCount); got != 0 {
		t.Fatalf("空基线应得 0：%d", got)
	}
	// **不该调用 git**
	if called {
		t.Fatal("空基线不该调 git")
	}

	// 空白基线
	if got := CountUnmigratedShadowCommits("   ", gitCount); got != 0 {
		t.Fatalf("空白基线应得 0：%d", got)
	}

	// 正常
	var receivedRange string
	gitCount = func(revisionRange string) int {
		receivedRange = revisionRange
		return 5
	}
	if got := CountUnmigratedShadowCommits("abc123", gitCount); got != 5 {
		t.Fatalf("应得 5：%d", got)
	}
	// **范围格式**
	if receivedRange != "abc123..HEAD" {
		t.Fatalf("范围不对：%q", receivedRange)
	}

	// nil gitCount 安全
	if got := CountUnmigratedShadowCommits("abc", nil); got != 0 {
		t.Fatalf("nil 应得 0：%d", got)
	}
}

// **跳过空白行**。
func TestSplitShadowGitLines(t *testing.T) {
	got := SplitShadowGitLines("a.txt\nb.txt\n\nc.txt\n  \n")

	if len(got) != 3 {
		t.Fatalf("应有 3 条：%v", got)
	}
	if got[0] != "a.txt" || got[2] != "c.txt" {
		t.Fatalf("内容不对：%v", got)
	}

	// 空输入
	if got := SplitShadowGitLines(""); got != nil {
		t.Fatalf("应是 nil：%v", got)
	}

	// CRLF
	got = SplitShadowGitLines("a.txt\r\nb.txt\r\n")
	if len(got) != 2 || got[0] != "a.txt" {
		t.Fatalf("CRLF 处理不对：%v", got)
	}
}

// **相对路径要拼回仓库根**。
func TestResolveShadowGitPath(t *testing.T) {
	root := filepath.Join("repo")

	// 空 → 空
	if got := ResolveShadowGitPath(root, ""); got != "" {
		t.Fatalf("应是空：%q", got)
	}
	if got := ResolveShadowGitPath(root, "   "); got != "" {
		t.Fatalf("应是空：%q", got)
	}

	// **绝对路径原样返回**
	abs := filepath.Join(root, ".git", "CHERRY_PICK_HEAD")
	if !filepath.IsAbs(abs) {
		abs, _ = filepath.Abs(abs)
	}
	if got := ResolveShadowGitPath(root, abs); got != abs {
		t.Fatalf("绝对路径应原样：%q vs %q", got, abs)
	}

	// **相对路径拼回根**
	rel := filepath.Join(".git", "CHERRY_PICK_HEAD")
	got := ResolveShadowGitPath(root, rel)
	if got != filepath.Join(root, rel) {
		t.Fatalf("应拼回根：%q", got)
	}
}

// ---------- 创建失败清理 ----------

// **清理顺序：worktree 先，目录后**。
func TestPlanShadowCreateCleanup(t *testing.T) {
	steps := PlanShadowCreateCleanup()

	if len(steps) != 4 {
		t.Fatalf("应有 4 步：%v", steps)
	}
	// **第一步必须是移除 worktree**
	if steps[0] != "remove-worktree" {
		t.Fatalf("第一步应移除 worktree：%v", steps)
	}
	// **第二步才是删目录**
	if steps[1] != "remove-shadow-dir" {
		t.Fatalf("第二步应删目录：%v", steps)
	}
	// 顺序断言：worktree 在 shadow-dir 之前
	worktreeIndex := shadowIndex(steps, "remove-worktree")
	dirIndex := shadowIndex(steps, "remove-shadow-dir")
	if worktreeIndex > dirIndex {
		t.Fatalf("worktree 应先于目录：%v", steps)
	}
}

// shadowIndex 查找元素下标。
func shadowIndex(items []string, target string) int {
	for index, item := range items {
		if item == target {
			return index
		}
	}
	return -1
}

// **取消优先于底层细节**。
func TestFormatShadowCreateFailure(t *testing.T) {
	// 取消
	if got := FormatShadowCreateFailure(ShadowCreateFailure{
		Cancelled: true, Detail: "internal: cancelled flag observed",
	}); got != ShadowCancelledMessage {
		t.Fatalf("应说取消：%q", got)
	}

	// 非取消
	if got := FormatShadowCreateFailure(ShadowCreateFailure{
		Detail: "git worktree add failed",
	}); got != "git worktree add failed" {
		t.Fatalf("应透传：%q", got)
	}

	// **空细节给兜底**
	if got := FormatShadowCreateFailure(ShadowCreateFailure{}); got == "" {
		t.Fatal("应有兜底消息")
	}
	if got := FormatShadowCreateFailure(ShadowCreateFailure{Detail: "  "}); got == "" {
		t.Fatal("空白也应有兜底")
	}
}

// **只在目录存在时清理**。
func TestShouldReplaceExistingShadow(t *testing.T) {
	if !ShouldReplaceExistingShadow(true) {
		t.Fatal("存在应清理")
	}
	if ShouldReplaceExistingShadow(false) {
		t.Fatal("不存在不该清理")
	}
}

// ---------- 迁移门控 ----------

// **十道门控，顺序即优先级**。
func TestGateShadowMigrationOrder(t *testing.T) {
	// 1. 影子不存在
	gate := GateShadowMigration(ShadowMigrateGateInput{HasMeta: false})
	if gate.Error != ShadowErrNotReady {
		t.Fatalf("应 not_ready：%q", gate.Error)
	}
	gate = GateShadowMigration(ShadowMigrateGateInput{HasMeta: true, WorktreeExists: false})
	if gate.Error != ShadowErrNotReady {
		t.Fatalf("应 not_ready：%q", gate.Error)
	}

	// 2. 占用
	gate = GateShadowMigration(ShadowMigrateGateInput{
		HasMeta: true, WorktreeExists: true, TurnActive: true,
	})
	if gate.Error != ShadowErrBusy {
		t.Fatalf("应 busy：%q", gate.Error)
	}

	// 3. 漂移
	gate = GateShadowMigration(ShadowMigrateGateInput{
		HasMeta: true, WorktreeExists: true,
		Drift: map[string]string{"head": "a -> b"},
	})
	if gate.Error != ShadowErrRepoDrift {
		t.Fatalf("应 drift：%q", gate.Error)
	}
	if len(gate.Drift) != 1 {
		t.Fatalf("应带漂移详情：%v", gate.Drift)
	}

	// **force 可越过漂移**
	gate = GateShadowMigration(ShadowMigrateGateInput{
		HasMeta: true, WorktreeExists: true, Force: true,
		Drift: map[string]string{"head": "a -> b"},
	})
	if gate.Error == ShadowErrRepoDrift {
		t.Fatalf("force 应越过漂移：%q", gate.Error)
	}

	// 4. **已迁移过**
	gate = GateShadowMigration(ShadowMigrateGateInput{
		HasMeta: true, WorktreeExists: true, RecordedUnmigrated: true,
		RecordedPatchDir: "/patches", RecordedCommits: 3,
	})
	if gate.Error != ShadowErrAlreadyApplied {
		t.Fatalf("应 already_applied：%q", gate.Error)
	}
	if gate.PatchDir != "/patches" {
		t.Fatalf("应带 patch 目录：%q", gate.PatchDir)
	}
	if gate.Commits != 3 {
		t.Fatalf("应带提交数：%d", gate.Commits)
	}
	if !strings.Contains(gate.Hint, "git am") {
		t.Fatalf("应指路：%q", gate.Hint)
	}

	// 5. 无基线
	gate = GateShadowMigration(ShadowMigrateGateInput{
		HasMeta: true, WorktreeExists: true,
	})
	if gate.Error != ShadowErrNoBaseCommit {
		t.Fatalf("应 no_base_commit：%q", gate.Error)
	}

	// 6. HEAD 读不到
	gate = GateShadowMigration(ShadowMigrateGateInput{
		HasMeta: true, WorktreeExists: true, BaseCommit: "abc",
	})
	if gate.Error != ShadowErrHeadUnreadable {
		t.Fatalf("应 head_unreadable：%q", gate.Error)
	}

	// 7. 无提交
	gate = GateShadowMigration(ShadowMigrateGateInput{
		HasMeta: true, WorktreeExists: true,
		BaseCommit: "abc", ShadowHead: "def", Ahead: 0,
	})
	if gate.Error != ShadowErrNoCommits {
		t.Fatalf("应 no_commits：%q", gate.Error)
	}
}

// **已迁移过优先于「无提交」**。
func TestGateShadowMigrationAlreadyAppliedBeforeNoCommits(t *testing.T) {
	gate := GateShadowMigration(ShadowMigrateGateInput{
		HasMeta: true, WorktreeExists: true,
		RecordedUnmigrated: true,
		// 下面三项都会各自触发错误
		BaseCommit: "", ShadowHead: "", Ahead: 0,
	})

	// **应报 already_applied 而不是 no_base_commit**
	if gate.Error != ShadowErrAlreadyApplied {
		t.Fatalf("应先报已迁移：%q", gate.Error)
	}
}

// **提交里含密钥路径**。
func TestGateShadowMigrationSecretPaths(t *testing.T) {
	gate := GateShadowMigration(ShadowMigrateGateInput{
		HasMeta: true, WorktreeExists: true,
		BaseCommit: "abc", ShadowHead: "def", Ahead: 2,
		Touched: []string{"src/a.go", ".env", "id_rsa", "server.pem"},
	})

	if gate.Error != ShadowErrSecretPaths {
		t.Fatalf("应报密钥路径：%q", gate.Error)
	}
	if len(gate.Paths) != 3 {
		t.Fatalf("应列出 3 个密钥路径：%v", gate.Paths)
	}
	if !strings.Contains(gate.Hint, "写进真实仓库历史") {
		t.Fatalf("应说明后果：%q", gate.Hint)
	}
}

// **工作区冲突：已跟踪与未跟踪都算**。
func TestGateShadowMigrationDirtyWorktree(t *testing.T) {
	touched := []string{"a.go", "b.go", "c.go"}

	// 已跟踪脏文件重叠
	gate := GateShadowMigration(ShadowMigrateGateInput{
		HasMeta: true, WorktreeExists: true,
		BaseCommit: "abc", ShadowHead: "def", Ahead: 1,
		Touched:      touched,
		DirtyTracked: []string{"a.go", "unrelated.go"},
	})
	if gate.Error != ShadowErrDirtyWorktree {
		t.Fatalf("应报脏工作区：%q", gate.Error)
	}
	if len(gate.Paths) != 1 || gate.Paths[0] != "a.go" {
		t.Fatalf("应只列重叠的：%v", gate.Paths)
	}

	// **未跟踪同名文件也算**
	gate = GateShadowMigration(ShadowMigrateGateInput{
		HasMeta: true, WorktreeExists: true,
		BaseCommit: "abc", ShadowHead: "def", Ahead: 1,
		Touched:   touched,
		Untracked: []string{"b.go"},
	})
	if gate.Error != ShadowErrDirtyWorktree {
		t.Fatalf("未跟踪也应报：%q", gate.Error)
	}
	if gate.Paths[0] != "b.go" {
		t.Fatalf("路径不对：%v", gate.Paths)
	}

	// **两者都重叠时去重合并**
	gate = GateShadowMigration(ShadowMigrateGateInput{
		HasMeta: true, WorktreeExists: true,
		BaseCommit: "abc", ShadowHead: "def", Ahead: 1,
		Touched:      touched,
		DirtyTracked: []string{"a.go", "c.go"},
		Untracked:    []string{"c.go", "b.go"},
	})
	if len(gate.Paths) != 3 {
		t.Fatalf("应去重合并成 3 个：%v", gate.Paths)
	}
}

// **cherry-pick 未完成**。
func TestGateShadowMigrationCherryPick(t *testing.T) {
	gate := GateShadowMigration(ShadowMigrateGateInput{
		HasMeta: true, WorktreeExists: true,
		BaseCommit: "abc", ShadowHead: "def", Ahead: 1,
		CherryPickInProgress: true,
	})

	if gate.Error != ShadowErrCherryPick {
		t.Fatalf("应报 cherry-pick：%q", gate.Error)
	}
	if !strings.Contains(gate.Hint, "--continue") {
		t.Fatalf("应指路：%q", gate.Hint)
	}
}

// **全部通过**。
func TestGateShadowMigrationPasses(t *testing.T) {
	gate := GateShadowMigration(ShadowMigrateGateInput{
		HasMeta: true, WorktreeExists: true,
		BaseCommit: "abc", ShadowHead: "def", Ahead: 2,
		Touched:      []string{"a.go"},
		DirtyTracked: []string{"unrelated.go"},
		Untracked:    []string{"other.go"},
	})

	if !gate.OK() {
		t.Fatalf("应通过：%q", gate.Error)
	}
}

// **路径列表截到 20 条**。
func TestGateShadowMigrationBoundsPaths(t *testing.T) {
	secrets := make([]string, 50)
	for index := range secrets {
		secrets[index] = ".env"
	}
	// 造 50 个不同的密钥路径
	secrets = secrets[:0]
	for index := 0; index < 50; index++ {
		secrets = append(secrets, filepath.Join("dir", strconv.Itoa(index), ".env"))
	}

	gate := GateShadowMigration(ShadowMigrateGateInput{
		HasMeta: true, WorktreeExists: true,
		BaseCommit: "abc", ShadowHead: "def", Ahead: 1,
		Touched: secrets,
	})

	if len(gate.Paths) != ShadowMigratePathsListedMax {
		t.Fatalf("应截到 20：%d", len(gate.Paths))
	}
}

// ---------- diff 大小 ----------

// **取两边的较大值**。
func TestDecideShadowDiffSize(t *testing.T) {
	// 都小
	decision := DecideShadowDiffSize(1000, 500)
	if decision.TooLarge {
		t.Fatal("不该超限")
	}
	// **Size 取大值**
	if decision.Size != 1000 {
		t.Fatalf("应取大值：%d", decision.Size)
	}

	// **基线大、当前是 0（文件被删）→ 仍超限**
	decision = DecideShadowDiffSize(0, ShadowMaxDiffBytes+1)
	if !decision.TooLarge {
		t.Fatal("基线大也该超限")
	}
	if decision.Size != ShadowMaxDiffBytes+1 {
		t.Fatalf("应取基线值：%d", decision.Size)
	}

	// 当前大
	decision = DecideShadowDiffSize(ShadowMaxDiffBytes+1, 0)
	if !decision.TooLarge {
		t.Fatal("应超限")
	}

	// **恰好上限通过**
	decision = DecideShadowDiffSize(ShadowMaxDiffBytes, 0)
	if decision.TooLarge {
		t.Fatal("恰好不该超限")
	}
	if decision.Limit != ShadowMaxDiffBytes {
		t.Fatalf("上限不对：%d", decision.Limit)
	}
}

// ---------- 活跃根 ----------

// **模式不是 shadow → 真实根**。
func TestResolveShadowActiveRoot(t *testing.T) {
	// 模式不是 shadow
	for _, mode := range []string{"none", "", "  ", "full", "SHADOWISH"} {
		if got := ResolveShadowActiveRoot("/real", "/wt", true, true, mode); got != "/real" {
			t.Errorf("%q 应返回真实根：%q", mode, got)
		}
	}

	// **模式是 shadow 且影子存在 → worktree**
	if got := ResolveShadowActiveRoot("/real", "/wt", true, true, "shadow"); got != "/wt" {
		t.Fatalf("应返回 worktree：%q", got)
	}

	// **大小写与空白不敏感**
	if got := ResolveShadowActiveRoot("/real", "/wt", true, true, "  SHADOW  "); got != "/wt" {
		t.Fatalf("应返回 worktree：%q", got)
	}

	// **模式是 shadow 但影子不存在 → 退回真实根**
	if got := ResolveShadowActiveRoot("/real", "/wt", true, false, "shadow"); got != "/real" {
		t.Fatalf("影子不存在应退回：%q", got)
	}
	if got := ResolveShadowActiveRoot("/real", "/wt", false, false, "shadow"); got != "/real" {
		t.Fatalf("无 meta 应退回：%q", got)
	}
}

// ---------- 描述 ----------

func TestDescribeShadowMigrateGate(t *testing.T) {
	desc := DescribeShadowMigrateGate(ShadowMigrateGate{})
	if !strings.Contains(desc, "ok") {
		t.Fatalf("应说通过：%q", desc)
	}

	desc = DescribeShadowMigrateGate(ShadowMigrateGate{
		Error:   ShadowErrDirtyWorktree,
		Paths:   []string{"a", "b"},
		Drift:   map[string]string{"head": "x"},
		Commits: 2,
	})
	for _, expected := range []string{
		"error=dirty_worktree", "paths=2", "drift=1", "commits=2",
	} {
		if !strings.Contains(desc, expected) {
			t.Errorf("应含 %q：%q", expected, desc)
		}
	}
}

// ---------- 端到端 ----------

// 创建失败清理的完整链路。
func TestShadowCreateCleanupEndToEnd(t *testing.T) {
	// 1. 创建前：目录已存在 → 要清理
	if !ShouldReplaceExistingShadow(true) {
		t.Fatal("应清理旧影子")
	}

	// 2. 创建失败（用户取消）
	steps := PlanShadowCreateCleanup()
	executed := make([]string, 0, len(steps))

	// 模拟执行：先移除 worktree，再删目录
	worktreeRemoved := false
	dirRemoved := false
	for _, step := range steps {
		switch step {
		case "remove-worktree":
			// **目录还在，可以正常移除**
			if dirRemoved {
				t.Fatal("移除 worktree 时目录不该已被删除")
			}
			worktreeRemoved = true
		case "remove-shadow-dir":
			dirRemoved = true
		}
		executed = append(executed, step)
	}

	if !worktreeRemoved || !dirRemoved {
		t.Fatalf("两步都应执行：%v", executed)
	}

	// 3. 消息
	msg := FormatShadowCreateFailure(ShadowCreateFailure{Cancelled: true})
	if msg != ShadowCancelledMessage {
		t.Fatalf("消息不对：%q", msg)
	}
}

// 迁移门控的完整链路。
func TestShadowMigrateEndToEnd(t *testing.T) {
	// 一个就绪、有两处提交、无冲突的影子
	input := ShadowMigrateGateInput{
		HasMeta:        true,
		WorktreeExists: true,
		BaseCommit:     "base123",
		ShadowHead:     "shadow456",
		Ahead:          2,
		Touched:        []string{"src/main.go", "docs/readme.md"},
		DirtyTracked:   []string{"src/other.go"},
	}

	// 1. 门控通过
	gate := GateShadowMigration(input)
	if !gate.OK() {
		t.Fatalf("应通过：%q", gate.Error)
	}

	// 2. 未迁移提交数
	count := CountUnmigratedShadowCommits("base123", func(revisionRange string) int {
		if revisionRange != "base123..HEAD" {
			t.Errorf("范围不对：%q", revisionRange)
		}
		return 2
	})
	if count != 2 {
		t.Fatalf("提交数不对：%d", count)
	}

	// 3. **一旦有提交碰了密钥 → 立刻拦**
	input.Touched = append(input.Touched, ".env")
	gate = GateShadowMigration(input)
	if gate.Error != ShadowErrSecretPaths {
		t.Fatalf("应拦密钥：%q", gate.Error)
	}

	// 4. 一旦真实工作区有同名脏文件 → 拦
	input.Touched = []string{"src/main.go"}
	input.DirtyTracked = []string{"src/main.go"}
	gate = GateShadowMigration(input)
	if gate.Error != ShadowErrDirtyWorktree {
		t.Fatalf("应拦脏工作区：%q", gate.Error)
	}
}

// diff 大小判定的完整链路。
func TestShadowDiffSizeEndToEnd(t *testing.T) {
	cases := []struct {
		name         string
		current      int64
		base         int64
		wantTooLarge bool
	}{
		{"两边都小", 100, 200, false},
		{"当前大", ShadowMaxDiffBytes + 1, 0, true},
		{"基线大", 0, ShadowMaxDiffBytes + 1, true},
		{"两边都大", ShadowMaxDiffBytes + 1, ShadowMaxDiffBytes + 2, true},
		{"恰好在当前", ShadowMaxDiffBytes, 0, false},
		{"恰好在基线", 0, ShadowMaxDiffBytes, false},
		{"都在上限内", ShadowMaxDiffBytes / 2, ShadowMaxDiffBytes / 2, false},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			decision := DecideShadowDiffSize(testCase.current, testCase.base)
			if decision.TooLarge != testCase.wantTooLarge {
				t.Fatalf("预期超限=%v，实际=%v（size=%d）",
					testCase.wantTooLarge, decision.TooLarge, decision.Size)
			}
		})
	}
}
