package isolation

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestShadowQuotaConstants(t *testing.T) {
	if ShadowMaxDiffBytes != 2*1024*1024 {
		t.Fatalf("diff 上限不对：%d", ShadowMaxDiffBytes)
	}
	if ShadowDefaultQuotaMB != 5120 {
		t.Fatalf("单项目默认配额不对：%d", ShadowDefaultQuotaMB)
	}
	if ShadowDefaultGlobalQuotaMB != 20480 {
		t.Fatalf("全局默认配额不对：%d", ShadowDefaultGlobalQuotaMB)
	}
	if ShadowDefaultTTLDays != 14 {
		t.Fatalf("默认保留天数不对：%d", ShadowDefaultTTLDays)
	}
	if ShadowStalePathsMax != 50 {
		t.Fatalf("陈旧路径上限不对：%d", ShadowStalePathsMax)
	}
	if ShadowNeedMultiplier != 2 {
		t.Fatalf("需求倍数不对：%d", ShadowNeedMultiplier)
	}
	if ShadowInternalGitDir != ".git" {
		t.Fatalf("内部目录名不对：%q", ShadowInternalGitDir)
	}
}

// ---------- 配置转字节 ----------

// **0 表示不限，负数夹到 0**。
func TestShadowQuotaBytes(t *testing.T) {
	// 正常
	if got := ShadowQuotaBytes(100); got != 100*ShadowBytesPerMiB {
		t.Fatalf("换算不对：%d", got)
	}

	// **0 保留为 0**（不限）
	if got := ShadowQuotaBytes(0); got != 0 {
		t.Fatalf("0 应保留：%d", got)
	}

	// **负数夹到 0**
	if got := ShadowQuotaBytes(-5); got != 0 {
		t.Fatalf("负数应夹到 0：%d", got)
	}

	// 无效值用默认
	if got := ShadowQuotaBytes(nil); got != ShadowDefaultQuotaMB*ShadowBytesPerMiB {
		t.Fatalf("应用默认：%d", got)
	}
	if got := ShadowQuotaBytes("abc"); got != ShadowDefaultQuotaMB*ShadowBytesPerMiB {
		t.Fatalf("无效应用默认：%d", got)
	}
}

func TestShadowGlobalQuotaBytes(t *testing.T) {
	if got := ShadowGlobalQuotaBytes(1000); got != 1000*ShadowBytesPerMiB {
		t.Fatalf("换算不对：%d", got)
	}
	if got := ShadowGlobalQuotaBytes(0); got != 0 {
		t.Fatalf("0 应保留：%d", got)
	}
	if got := ShadowGlobalQuotaBytes(nil); got != ShadowDefaultGlobalQuotaMB*ShadowBytesPerMiB {
		t.Fatalf("应用默认：%d", got)
	}
}

func TestShadowTTLSeconds(t *testing.T) {
	if got := ShadowTTLSeconds(1); got != 86400 {
		t.Fatalf("一天应是 86400 秒：%v", got)
	}
	if got := ShadowTTLSeconds(0); got != 0 {
		t.Fatalf("0 应保留：%v", got)
	}
	if got := ShadowTTLSeconds(-3); got != 0 {
		t.Fatalf("负数应夹到 0：%v", got)
	}
	if got := ShadowTTLSeconds(nil); got != ShadowDefaultTTLDays*86400 {
		t.Fatalf("应用默认：%v", got)
	}
}

// 字符串解析。
func TestShadowSettingsInt(t *testing.T) {
	if got := ShadowSettingsInt("42", 0); got != 42 {
		t.Fatalf("应解析字符串：%d", got)
	}
	if got := ShadowSettingsInt(float64(7), 0); got != 7 {
		t.Fatalf("应解析浮点整数：%d", got)
	}
	// **非整数浮点拒绝**
	if got := ShadowSettingsInt(7.5, 99); got != 99 {
		t.Fatalf("非整数应用默认：%d", got)
	}
	// 空白字符串
	if got := ShadowSettingsInt("  ", 99); got != 99 {
		t.Fatalf("空白应用默认：%d", got)
	}
}

// ---------- 目录体积 ----------

// **跳过 .git + 不跟随符号链接**。
func TestShadowDirBytes(t *testing.T) {
	root := t.TempDir()
	_ = os.WriteFile(filepath.Join(root, "a.txt"), make([]byte, 100), 0o644)
	_ = os.MkdirAll(filepath.Join(root, "sub"), 0o755)
	_ = os.WriteFile(filepath.Join(root, "sub", "b.txt"), make([]byte, 50), 0o644)

	// **.git 应被跳过**
	_ = os.MkdirAll(filepath.Join(root, ShadowInternalGitDir), 0o755)
	_ = os.WriteFile(filepath.Join(root, ShadowInternalGitDir, "objects"), make([]byte, 999), 0o644)

	got := ShadowDirBytes(root)

	if got != 150 {
		t.Fatalf("应只算 150 字节：%d", got)
	}
}

// 不存在返回 0。
func TestShadowDirBytesMissing(t *testing.T) {
	if got := ShadowDirBytes(filepath.Join(t.TempDir(), "missing")); got != 0 {
		t.Fatalf("应是 0：%d", got)
	}
}

// 空目录。
func TestShadowDirBytesEmpty(t *testing.T) {
	if got := ShadowDirBytes(t.TempDir()); got != 0 {
		t.Fatalf("应是 0：%d", got)
	}
}

// ---------- 容量估算 ----------

// **超限的计入 excluded，噪音跳过**。
func TestEstimateShadowBreakdown(t *testing.T) {
	tracked := []ShadowSizeEntry{
		{Relative: "src/a.go", Size: 100, Tracked: true},
		{Relative: "big.bin", Size: 5000, Tracked: true},
	}
	untracked := []ShadowSizeEntry{
		{Relative: "notes.md", Size: 50},
		{Relative: ".DS_Store", Size: 999},
		{Relative: "huge.iso", Size: 8000},
	}

	oversize := func(relative string, size int64, tracked bool) string {
		if size > 1000 {
			return "over copy limit"
		}
		return ""
	}
	isNoise := func(relative string) bool {
		return strings.HasSuffix(relative, ".DS_Store")
	}

	estimate := EstimateShadowBreakdown(tracked, untracked, true, oversize, isNoise)

	// 会复制的：src/a.go(100) + notes.md(50)
	if estimate.Total != 150 {
		t.Fatalf("Total 不对：%d", estimate.Total)
	}
	// 排除的：big.bin(5000) + huge.iso(8000)
	if estimate.Excluded != 13000 {
		t.Fatalf("Excluded 不对：%d", estimate.Excluded)
	}
}

// **trackedContent 为假时不算跟踪文件**。
func TestEstimateShadowBreakdownNoTracked(t *testing.T) {
	tracked := []ShadowSizeEntry{{Relative: "a.go", Size: 100, Tracked: true}}
	untracked := []ShadowSizeEntry{{Relative: "b.md", Size: 50}}

	estimate := EstimateShadowBreakdown(tracked, untracked, false, nil, nil)

	if estimate.Total != 50 {
		t.Fatalf("只该算未跟踪：%d", estimate.Total)
	}
}

// nil 检查函数安全。
func TestEstimateShadowBreakdownNilChecks(t *testing.T) {
	estimate := EstimateShadowBreakdown(
		[]ShadowSizeEntry{{Relative: "a", Size: 10}},
		[]ShadowSizeEntry{{Relative: "b", Size: 20}},
		true, nil, nil)

	if estimate.Total != 30 {
		t.Fatalf("应全部计入：%d", estimate.Total)
	}
	if estimate.Excluded != 0 {
		t.Fatalf("不该排除：%d", estimate.Excluded)
	}
}

// ---------- 空间检查 ----------

// **检查 1：单项目配额（0 表示不限）**。
func TestCheckShadowCreateSpaceQuota(t *testing.T) {
	quotaMB := int64(100)

	// 未超
	msg := CheckShadowCreateSpace(ShadowSpaceInput{
		Estimate:         50 * ShadowBytesPerMiB,
		QuotaBytes:       quotaMB * ShadowBytesPerMiB,
		GlobalQuotaBytes: 0,
	})
	if msg != "" {
		t.Fatalf("不该报错：%q", msg)
	}

	// **超了**
	msg = CheckShadowCreateSpace(ShadowSpaceInput{
		Estimate:   150 * ShadowBytesPerMiB,
		QuotaBytes: quotaMB * ShadowBytesPerMiB,
	})
	if msg == "" {
		t.Fatal("应报错")
	}
	if !strings.Contains(msg, "shadow quota exceeded") {
		t.Fatalf("消息不对：%q", msg)
	}
	if !strings.Contains(msg, "150 MB") {
		t.Fatalf("应含需求：%q", msg)
	}
	if !strings.Contains(msg, "100 MB") {
		t.Fatalf("应含配额：%q", msg)
	}

	// **配额 0 = 不限**
	msg = CheckShadowCreateSpace(ShadowSpaceInput{
		Estimate:   999999 * ShadowBytesPerMiB,
		QuotaBytes: 0,
	})
	if msg != "" {
		t.Fatalf("0 配额应不限：%q", msg)
	}
}

// **excluded 非零时要附注**。
func TestCheckShadowCreateSpaceExcludedNote(t *testing.T) {
	msg := CheckShadowCreateSpace(ShadowSpaceInput{
		Estimate:   150 * ShadowBytesPerMiB,
		Excluded:   30 * ShadowBytesPerMiB,
		QuotaBytes: 100 * ShadowBytesPerMiB,
	})

	if !strings.Contains(msg, "30 MB more was excluded") {
		t.Fatalf("应附注排除量：%q", msg)
	}
	if !strings.Contains(msg, "skipped, not copied") {
		t.Fatalf("应说明跳过：%q", msg)
	}

	// excluded 为 0 时不附注
	msg = CheckShadowCreateSpace(ShadowSpaceInput{
		Estimate:   150 * ShadowBytesPerMiB,
		QuotaBytes: 100 * ShadowBytesPerMiB,
	})
	if strings.Contains(msg, "excluded") {
		t.Fatalf("不该附注：%q", msg)
	}
}

// **检查 2：全局配额**。
func TestCheckShadowCreateSpaceGlobal(t *testing.T) {
	globalMB := int64(1000)

	// 未超
	msg := CheckShadowCreateSpace(ShadowSpaceInput{
		Estimate:            100 * ShadowBytesPerMiB,
		GlobalQuotaBytes:    globalMB * ShadowBytesPerMiB,
		UsedByOtherProjects: 800 * ShadowBytesPerMiB,
	})
	if msg != "" {
		t.Fatalf("不该报错：%q", msg)
	}

	// **超了**
	msg = CheckShadowCreateSpace(ShadowSpaceInput{
		Estimate:            100 * ShadowBytesPerMiB,
		GlobalQuotaBytes:    globalMB * ShadowBytesPerMiB,
		UsedByOtherProjects: 950 * ShadowBytesPerMiB,
	})
	if msg == "" {
		t.Fatal("应报错")
	}
	if !strings.Contains(msg, "global quota exceeded") {
		t.Fatalf("消息不对：%q", msg)
	}
	if !strings.Contains(msg, "950 MB") {
		t.Fatalf("应含已用：%q", msg)
	}

	// **全局 0 = 不限**
	msg = CheckShadowCreateSpace(ShadowSpaceInput{
		Estimate:            999999 * ShadowBytesPerMiB,
		GlobalQuotaBytes:    0,
		UsedByOtherProjects: 999999 * ShadowBytesPerMiB,
	})
	if msg != "" {
		t.Fatalf("0 全局配额应不限：%q", msg)
	}
}

// **检查 3：磁盘剩余，need = 2×estimate + minFree**。
func TestCheckShadowCreateSpaceDisk(t *testing.T) {
	estimateMB := int64(100)

	// 充足：need = 200 + 2048 = 2248 MB
	msg := CheckShadowCreateSpace(ShadowSpaceInput{
		Estimate:     estimateMB * ShadowBytesPerMiB,
		HasFree:      true,
		FreeBytes:    3000 * ShadowBytesPerMiB,
		MinFreeMB:    ShadowDefaultMinFreeMB,
		ShadowVolume: "/vol",
	})
	if msg != "" {
		t.Fatalf("不该报错：%q", msg)
	}

	// **不足**
	msg = CheckShadowCreateSpace(ShadowSpaceInput{
		Estimate:     estimateMB * ShadowBytesPerMiB,
		HasFree:      true,
		FreeBytes:    1000 * ShadowBytesPerMiB,
		MinFreeMB:    ShadowDefaultMinFreeMB,
		ShadowVolume: "/vol",
	})
	if msg == "" {
		t.Fatal("应报错")
	}
	if !strings.Contains(msg, "not enough disk space") {
		t.Fatalf("消息不对：%q", msg)
	}
	if !strings.Contains(msg, "2248 MB") {
		t.Fatalf("应含需求量：%q", msg)
	}
	if !strings.Contains(msg, "/vol") {
		t.Fatalf("应含卷路径：%q", msg)
	}
}

// **查不到剩余空间时检查通过**。
func TestCheckShadowCreateSpaceNoFreeInfo(t *testing.T) {
	msg := CheckShadowCreateSpace(ShadowSpaceInput{
		Estimate:   999999 * ShadowBytesPerMiB,
		HasFree:    false,
		QuotaBytes: 0,
	})

	if msg != "" {
		t.Fatalf("查不到剩余空间不该阻断：%q", msg)
	}
}

// **检查顺序：单项目先于全局**。
func TestCheckShadowCreateSpaceOrder(t *testing.T) {
	// 两个都超，应先报单项目
	msg := CheckShadowCreateSpace(ShadowSpaceInput{
		Estimate:            500 * ShadowBytesPerMiB,
		QuotaBytes:          100 * ShadowBytesPerMiB,
		GlobalQuotaBytes:    200 * ShadowBytesPerMiB,
		UsedByOtherProjects: 150 * ShadowBytesPerMiB,
	})

	if !strings.Contains(msg, "shadow quota exceeded") {
		t.Fatalf("应先报单项目：%q", msg)
	}
	if strings.Contains(msg, "global") {
		t.Fatalf("不该提到全局：%q", msg)
	}
}

// 全部通过。
func TestCheckShadowCreateSpacePasses(t *testing.T) {
	msg := CheckShadowCreateSpace(ShadowSpaceInput{
		Estimate:            10 * ShadowBytesPerMiB,
		QuotaBytes:          100 * ShadowBytesPerMiB,
		GlobalQuotaBytes:    1000 * ShadowBytesPerMiB,
		UsedByOtherProjects: 100 * ShadowBytesPerMiB,
		HasFree:             true,
		FreeBytes:           5000 * ShadowBytesPerMiB,
		MinFreeMB:           ShadowDefaultMinFreeMB,
	})

	if msg != "" {
		t.Fatalf("应通过：%q", msg)
	}
}

// ---------- 不支持原因 ----------

// **复制实例不可用**。
func TestShadowUnsupportedReason(t *testing.T) {
	// 非复制实例
	if got := ShadowUnsupportedReason(false); got != "" {
		t.Fatalf("应是空：%q", got)
	}

	// 复制实例
	got := ShadowUnsupportedReason(true)
	if got == "" {
		t.Fatal("应报不支持")
	}
	if !strings.Contains(got, "ENGINE_REPLICA=true") {
		t.Fatalf("应含环境变量：%q", got)
	}
	if !strings.Contains(got, "may not share SANDBOX_ROOT") {
		t.Fatalf("应说明原因：%q", got)
	}
	if !strings.Contains(got, "invisible to another replica") {
		t.Fatalf("应说明后果：%q", got)
	}
	if !strings.Contains(got, "切回 none") {
		t.Fatalf("应指路：%q", got)
	}
}

// ---------- 懒加载 ----------

// **只认 1 / true / yes**。
func TestShadowLazyEnabled(t *testing.T) {
	for _, enabled := range []string{"1", "true", "TRUE", "True", "yes", "YES", " 1 ", " yes "} {
		if !ShadowLazyEnabled(enabled) {
			t.Errorf("%q 应开启", enabled)
		}
	}

	for _, disabled := range []string{
		"", "0", "false", "FALSE", "no", "NO", "off", "on", "2", "y",
	} {
		if ShadowLazyEnabled(disabled) {
			t.Errorf("%q 应关闭", disabled)
		}
	}
}

// ---------- 陈旧标记 ----------

// **路径截到 50 条**。
func TestBuildShadowStaleMark(t *testing.T) {
	paths := make([]string, 100)
	for index := range paths {
		paths[index] = "p" + string(rune('a'+index%26))
	}

	mark := BuildShadowStaleMark("repo-moved", paths, 1000.5)

	if mark.Reason != "repo-moved" {
		t.Fatalf("原因不对：%q", mark.Reason)
	}
	if mark.At != 1000.5 {
		t.Fatalf("时间不对：%v", mark.At)
	}
	if len(mark.Paths) != ShadowStalePathsMax {
		t.Fatalf("应截到 50：%d", len(mark.Paths))
	}

	// 少量路径全保留
	mark = BuildShadowStaleMark("x", []string{"a", "b"}, 1)
	if len(mark.Paths) != 2 {
		t.Fatalf("应全保留：%d", len(mark.Paths))
	}
	// nil 安全
	mark = BuildShadowStaleMark("x", nil, 1)
	if len(mark.Paths) != 0 {
		t.Fatalf("应是空：%d", len(mark.Paths))
	}
}

// ---------- 仓库漂移 ----------

// **三种情况**。
func TestShadowRepoDrift(t *testing.T) {
	// 1. **无基线且读不到 HEAD → 无漂移**
	drift := ShadowRepoDrift("", "", "", "")
	if len(drift) != 0 {
		t.Fatalf("全新项目不该有漂移：%v", drift)
	}

	// 2. **有基线但读不到 HEAD → 报错**
	drift = ShadowRepoDrift("", "", "abc123def456", "main")
	if len(drift) != 1 {
		t.Fatalf("应有 1 条：%v", drift)
	}
	if !strings.Contains(drift["head"], "cannot read") {
		t.Fatalf("应说明读不到：%q", drift["head"])
	}

	// 3. **分支变化**
	drift = ShadowRepoDrift("abc123def456", "feature", "abc123def456", "main")
	if drift["branch"] != "main -> feature" {
		t.Fatalf("分支漂移不对：%q", drift["branch"])
	}

	// 3'. **HEAD 变化（截 12 位）**
	longHead := "1234567890abcdef123"
	drift = ShadowRepoDrift(longHead, "main", "abcdef1234567890", "main")
	if !strings.Contains(drift["head"], "->") {
		t.Fatalf("应报 HEAD 变化：%v", drift)
	}
	if !strings.Contains(drift["head"], "1234567890ab") {
		t.Fatalf("应截 12 位：%q", drift["head"])
	}

	// 无变化
	drift = ShadowRepoDrift("abc123", "main", "abc123", "main")
	if len(drift) != 0 {
		t.Fatalf("不该有漂移：%v", drift)
	}
}

func TestDescribeShadowDrift(t *testing.T) {
	if got := DescribeShadowDrift(nil); !strings.Contains(got, "none") {
		t.Fatalf("应说无：%q", got)
	}

	got := DescribeShadowDrift(map[string]string{
		"head":   "a -> b",
		"branch": "main -> dev",
	})
	// **branch 在 head 前**
	if strings.Index(got, "branch=") > strings.Index(got, "head=") {
		t.Fatalf("顺序不对：%q", got)
	}
}

// ---------- 项目列表与体积累加 ----------

func TestListShadowProjectIDs(t *testing.T) {
	root := t.TempDir()
	_ = os.MkdirAll(filepath.Join(root, "proj-a"), 0o755)
	_ = os.MkdirAll(filepath.Join(root, "proj-b"), 0o755)
	// **文件不是项目**
	_ = os.WriteFile(filepath.Join(root, "lockfile"), []byte("x"), 0o644)

	ids := ListShadowProjectIDs(root)

	if len(ids) != 2 {
		t.Fatalf("应有 2 个：%v", ids)
	}

	// 不存在返回空
	if got := ListShadowProjectIDs(filepath.Join(root, "missing")); len(got) != 0 {
		t.Fatalf("应是空：%v", got)
	}
}

// **排除当前项目**。
func TestSumOtherShadowBytes(t *testing.T) {
	root := t.TempDir()

	// 造两个项目
	for _, name := range []string{"current", "other"} {
		dir := ProjectShadowDir(root, name)
		_ = os.MkdirAll(filepath.Join(dir, "worktree"), 0o755)
		_ = os.WriteFile(filepath.Join(dir, "worktree", "f.txt"), make([]byte, 100), 0o644)
	}

	total := SumOtherShadowBytes(root, "current")

	// **只算 other**
	if total != 100 {
		t.Fatalf("应只算其他项目：%d", total)
	}

	// 不排除时两个都算
	if got := SumOtherShadowBytes(root, ""); got != 200 {
		t.Fatalf("应算两个：%d", got)
	}
}

func TestDescribeShadowSpace(t *testing.T) {
	desc := DescribeShadowSpace(ShadowSpaceInput{
		Estimate:            50 * ShadowBytesPerMiB,
		Excluded:            10 * ShadowBytesPerMiB,
		QuotaBytes:          100 * ShadowBytesPerMiB,
		GlobalQuotaBytes:    1000 * ShadowBytesPerMiB,
		UsedByOtherProjects: 500 * ShadowBytesPerMiB,
		HasFree:             true,
		FreeBytes:           2000 * ShadowBytesPerMiB,
	})

	for _, expected := range []string{
		"need 50 MB", "+10 MB excluded", "quota 100 MB",
		"global 1000 MB", "used by others 500 MB", "free 2000 MB",
	} {
		if !strings.Contains(desc, expected) {
			t.Errorf("应含 %q：%q", expected, desc)
		}
	}

	// 无剩余信息
	desc = DescribeShadowSpace(ShadowSpaceInput{HasFree: false})
	if !strings.Contains(desc, "free unknown") {
		t.Fatalf("应说未知：%q", desc)
	}
}

// ---------- 端到端 ----------

// 目录体积 → 估算 → 三道检查的完整链路。
func TestShadowQuotaEndToEnd(t *testing.T) {
	shadowRoot := t.TempDir()

	// 1. 造一个已有项目（占 1 MiB）
	existing := ProjectShadowDir(shadowRoot, "existing")
	_ = os.MkdirAll(filepath.Join(existing, "worktree"), 0o755)
	_ = os.WriteFile(filepath.Join(existing, "worktree", "big.bin"),
		make([]byte, ShadowBytesPerMiB), 0o644)

	// 2. 算其他项目占用
	used := SumOtherShadowBytes(shadowRoot, "new-project")
	if used != ShadowBytesPerMiB {
		t.Fatalf("应算 1 MiB：%d", used)
	}

	// 3. 估算新项目
	estimate := EstimateShadowBreakdown(
		[]ShadowSizeEntry{{Relative: "a.go", Size: 1000, Tracked: true}},
		[]ShadowSizeEntry{
			{Relative: "b.md", Size: 500},
			{Relative: ".DS_Store", Size: 99999},
		},
		true,
		func(relative string, size int64, tracked bool) string {
			if size > 100000 {
				return "too big"
			}
			return ""
		},
		func(relative string) bool { return strings.HasSuffix(relative, ".DS_Store") },
	)
	if estimate.Total != 1500 {
		t.Fatalf("估算不对：%d", estimate.Total)
	}

	// 4. 三道检查全通过
	msg := CheckShadowCreateSpace(ShadowSpaceInput{
		Estimate:            estimate.Total,
		Excluded:            estimate.Excluded,
		QuotaBytes:          100 * ShadowBytesPerMiB,
		GlobalQuotaBytes:    1000 * ShadowBytesPerMiB,
		UsedByOtherProjects: used,
		HasFree:             true,
		FreeBytes:           10000 * ShadowBytesPerMiB,
		MinFreeMB:           ShadowDefaultMinFreeMB,
	})
	if msg != "" {
		t.Fatalf("应通过：%q", msg)
	}
}

// 全局配额耗尽后的完整链路。
func TestShadowGlobalQuotaEndToEnd(t *testing.T) {
	shadowRoot := t.TempDir()

	// 已有项目占 900 MiB
	existing := ProjectShadowDir(shadowRoot, "existing")
	_ = os.MkdirAll(filepath.Join(existing, "worktree"), 0o755)
	// 用 1 MiB 文件 × 不行，直接写 900 MiB 太大。
	// 改用小配额来验证逻辑
	_ = os.WriteFile(filepath.Join(existing, "worktree", "f.bin"),
		make([]byte, ShadowBytesPerMiB), 0o644)

	used := SumOtherShadowBytes(shadowRoot, "new")
	if used == 0 {
		t.Fatal("应算出占用")
	}

	// 全局配额 1 MiB，已用 1 MiB，新项目要 1 MiB → 超
	msg := CheckShadowCreateSpace(ShadowSpaceInput{
		Estimate:            ShadowBytesPerMiB,
		GlobalQuotaBytes:    ShadowBytesPerMiB,
		UsedByOtherProjects: used,
	})
	if msg == "" {
		t.Fatal("应报全局超限")
	}
	if !strings.Contains(msg, "global quota exceeded") {
		t.Fatalf("消息不对：%q", msg)
	}
	if !strings.Contains(msg, "清理旧项目影子") {
		t.Fatalf("应指路：%q", msg)
	}
}

// 漂移检测的完整链路。
func TestShadowDriftEndToEnd(t *testing.T) {
	// 基线
	baseHead := "abcdef1234567890abcdef"
	baseBranch := "main"

	// 1. 无变化
	if drift := ShadowRepoDrift(baseHead, baseBranch, baseHead, baseBranch); len(drift) != 0 {
		t.Fatalf("不该有漂移：%v", drift)
	}

	// 2. 分支切换
	drift := ShadowRepoDrift(baseHead, "dev", baseHead, baseBranch)
	if drift["branch"] != "main -> dev" {
		t.Fatalf("分支漂移不对：%v", drift)
	}

	// 3. 提交前进
	newHead := "1234567890abcdef123456"
	drift = ShadowRepoDrift(newHead, baseBranch, baseHead, baseBranch)
	if !strings.Contains(drift["head"], "abcdef123456 -> 1234567890ab") {
		t.Fatalf("HEAD 漂移不对：%v", drift)
	}

	// 4. 仓库消失
	drift = ShadowRepoDrift("", "", baseHead, baseBranch)
	if !strings.Contains(drift["head"], "repo moved or not readable") {
		t.Fatalf("应报仓库不可读：%v", drift)
	}
}
