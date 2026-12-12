package isolation

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestShadowWorktreeConstants(t *testing.T) {
	if ShadowUntrackedMaxBytes != 64*1024*1024 {
		t.Fatalf("未跟踪上限不对：%d", ShadowUntrackedMaxBytes)
	}
	if ShadowTrackedMaxBytes != 64*1024*1024 {
		t.Fatalf("已跟踪上限不对：%d", ShadowTrackedMaxBytes)
	}
	if ShadowIgnoredConfigMaxBytes != 256*1024 {
		t.Fatalf("配置上限不对：%d", ShadowIgnoredConfigMaxBytes)
	}
	if ShadowMaxSkippedRecords != 200 {
		t.Fatalf("跳过记录上限不对：%d", ShadowMaxSkippedRecords)
	}
	// 六个跳过原因都有解释
	if len(ShadowSkipReasonMessages) != 6 {
		t.Fatalf("应有 6 条解释：%d", len(ShadowSkipReasonMessages))
	}
	// 噪音目录 24 个
	if len(ShadowNoiseDirs) != 24 {
		t.Fatalf("噪音目录应有 24 个：%d", len(ShadowNoiseDirs))
	}
	// 配置文件名 14 个
	if len(ShadowIgnoredConfigNames) != 14 {
		t.Fatalf("配置文件名应有 14 个：%d", len(ShadowIgnoredConfigNames))
	}
}

// ---------- 噪音判定 ----------

// **按路径段匹配**。
func TestIsShadowNoisePath(t *testing.T) {
	for _, noise := range []string{
		".git/config",
		"node_modules/pkg/index.js",
		"src/node_modules/x",
		"a/b/build/output",
		".venv/lib/python3.14/site-packages",
		"dist/bundle.js",
		".next/cache",
		"coverage/lcov.info",
	} {
		if !IsShadowNoisePath(noise) {
			t.Errorf("%q 应判为噪音", noise)
		}
	}

	for _, clean := range []string{
		"src/main.go",
		"README.md",
		"build.go",       // 名字含 build 但不是目录名
		"mydist/file.js", // 不是 dist 段
		"docs/coverage.md",
	} {
		if IsShadowNoisePath(clean) {
			t.Errorf("%q 不该判为噪音", clean)
		}
	}
}

// 反斜杠归一。
func TestIsShadowNoisePathBackslash(t *testing.T) {
	if !IsShadowNoisePath(`src\node_modules\x`) {
		t.Fatal("反斜杠应归一")
	}
}

// ---------- 配置文件名 ----------

// **只看基名，`.env.` 前缀一律算**。
func TestIsShadowIgnoredConfigName(t *testing.T) {
	for _, config := range []string{
		".env",
		".npmrc",
		".netrc",
		"src/.env",
		"a/b/.python-version",
		".env.local",
		".ENV",
		// **没在固定列表里的变体**
		".env.staging",
		".env.backup",
		".env.anything",
	} {
		if !IsShadowIgnoredConfigName(config) {
			t.Errorf("%q 应判为配置", config)
		}
	}

	for _, notConfig := range []string{
		"src/main.go",
		"environment.txt",
		"env",
		"",
	} {
		if IsShadowIgnoredConfigName(notConfig) {
			t.Errorf("%q 不该判为配置", notConfig)
		}
	}
}

// ---------- 超限判定 ----------

// **忽略型配置分支优先且不管 tracked**。
func TestShadowOversizeReasonIgnoredConfig(t *testing.T) {
	// 小文件通过
	if got := ShadowOversizeReason(".npmrc", 1024, false); got != "" {
		t.Fatalf("不该超限：%q", got)
	}

	// **超过 256 KiB → ignored_config_too_large**
	got := ShadowOversizeReason(".npmrc", ShadowIgnoredConfigMaxBytes+1, false)
	if got != ShadowSkipIgnoredConfigTooLarge {
		t.Fatalf("原因不对：%q", got)
	}

	// **被 tracked 也一样用 256 KiB 上限**
	got = ShadowOversizeReason(".npmrc", ShadowIgnoredConfigMaxBytes+1, true)
	if got != ShadowSkipIgnoredConfigTooLarge {
		t.Fatalf("tracked 也该用配置上限：%q", got)
	}

	// **恰好 256 KiB 通过**
	if got := ShadowOversizeReason(".npmrc", ShadowIgnoredConfigMaxBytes, false); got != "" {
		t.Fatalf("恰好不该超限：%q", got)
	}
}

// **普通文件用 64 MiB。**
func TestShadowOversizeReasonNormal(t *testing.T) {
	// 未跟踪
	if got := ShadowOversizeReason("a.bin", ShadowUntrackedMaxBytes, false); got != "" {
		t.Fatalf("恰好不该超限：%q", got)
	}
	if got := ShadowOversizeReason("a.bin", ShadowUntrackedMaxBytes+1, false); got !=
		ShadowSkipUntrackedTooLarge {
		t.Fatalf("原因不对：%q", got)
	}

	// 已跟踪
	if got := ShadowOversizeReason("a.bin", ShadowTrackedMaxBytes+1, true); got !=
		ShadowSkipTrackedTooLarge {
		t.Fatalf("原因不对：%q", got)
	}
}

// ---------- 跳过记录 ----------

// **达到上限不再追加**。
func TestRecordShadowSkip(t *testing.T) {
	sink := make([]ShadowSkipRecord, 0, 8)

	RecordShadowSkip(&sink, "a.txt", ShadowSkipUnsafePath, 0)
	if len(sink) != 1 {
		t.Fatalf("应记录 1 条：%d", len(sink))
	}
	if sink[0].Path != "a.txt" {
		t.Fatalf("路径不对：%q", sink[0].Path)
	}

	// **路径归一**
	RecordShadowSkip(&sink, `src\a.txt`, ShadowSkipReadFailed, 10)
	if sink[1].Path != "src/a.txt" {
		t.Fatalf("应归一斜杠：%q", sink[1].Path)
	}

	// **超过 200 不追加**
	for index := 0; index < ShadowMaxSkippedRecords+50; index++ {
		RecordShadowSkip(&sink, "f"+strconv.Itoa(index), ShadowSkipReadFailed, 1)
	}
	if len(sink) != ShadowMaxSkippedRecords {
		t.Fatalf("应封顶在 200：%d", len(sink))
	}

	// nil 安全
	RecordShadowSkip(nil, "x", ShadowSkipReadFailed, 0)
}

// ---------- 普通相对路径 ----------

// **四道拒绝**。
func TestIsShadowPlainRelativePath(t *testing.T) {
	for _, safe := range []string{
		"src/main.go",
		"a/b/c.txt",
		"file.txt",
		"src\\main.go",
	} {
		if !IsShadowPlainRelativePath(safe) {
			t.Errorf("%q 应安全", safe)
		}
	}

	for _, unsafe := range []string{
		"",               // 空
		"/etc/passwd",    // 绝对
		"../outside",     // 上跳
		"a/../../b",      // 中间上跳
		"C:/Windows",     // **盘符**
		"C:relative",     // **盘符相对形式**
		`C:\Windows\win`, // 盘符反斜杠
	} {
		if IsShadowPlainRelativePath(unsafe) {
			t.Errorf("%q 应拒绝", unsafe)
		}
	}
}

// ---------- 源路径解析 ----------

// **resolve 在包含检查之前**。
func TestSafeShadowSourcePath(t *testing.T) {
	root := t.TempDir()
	_ = os.MkdirAll(filepath.Join(root, "src"), 0o755)
	_ = os.WriteFile(filepath.Join(root, "src", "a.go"), []byte("x"), 0o644)

	// 正常
	resolved := SafeShadowSourcePath(root, "src/a.go")
	if resolved == "" {
		t.Fatal("应解析成功")
	}
	if !strings.HasSuffix(resolved, "a.go") {
		t.Fatalf("路径不对：%q", resolved)
	}

	// **各种不安全**
	for _, unsafe := range []string{"", "..", "../outside", "a/../../b"} {
		if got := SafeShadowSourcePath(root, unsafe); got != "" {
			t.Errorf("%q 应返回空：%q", unsafe, got)
		}
	}
}

// **符号链接逃逸被挡住**。
func TestSafeShadowSourcePathSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	_ = os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("x"), 0o644)

	// 造一个指向外部的符号链接
	linkPath := filepath.Join(root, "escape")
	if err := os.Symlink(outside, linkPath); err != nil {
		t.Skip("本平台不支持符号链接")
	}

	got := SafeShadowSourcePath(root, "escape/secret.txt")

	// **应返回空**（解析后落在根外）
	if got != "" {
		t.Fatalf("符号链接逃逸应被挡住：%q", got)
	}
}

// ---------- git 环境 ----------

// **白名单 + 六个固定值**。
func TestBuildShadowGitEnv(t *testing.T) {
	source := map[string]string{
		"PATH":         "/usr/bin",
		"HOME":         "/home/user",   // 不在白名单
		"GIT_DIR":      "/evil",        // 不在白名单
		"HTTP_PROXY":   "http://proxy", // 不在白名单
		"SYSTEMROOT":   `C:\Windows`,
		"RANDOM_OTHER": "x",
	}

	env := BuildShadowGitEnv(source, "/dev/null", false)

	// **白名单内保留**
	if env["PATH"] != "/usr/bin" {
		t.Fatalf("应保留 PATH：%q", env["PATH"])
	}
	if env["SYSTEMROOT"] != `C:\Windows` {
		t.Fatalf("应保留 SYSTEMROOT：%q", env["SYSTEMROOT"])
	}

	// **白名单外丢弃**
	for _, dropped := range []string{"HOME", "GIT_DIR", "HTTP_PROXY", "RANDOM_OTHER"} {
		if _, exists := env[dropped]; exists {
			t.Errorf("%q 不该保留", dropped)
		}
	}

	// **固定值**
	if env["GIT_CONFIG_NOSYSTEM"] != "1" {
		t.Fatalf("应设 NOSYSTEM：%q", env["GIT_CONFIG_NOSYSTEM"])
	}
	if env["GIT_CONFIG_GLOBAL"] != "/dev/null" {
		t.Fatalf("应设 GLOBAL：%q", env["GIT_CONFIG_GLOBAL"])
	}
	if env["GIT_TERMINAL_PROMPT"] != "0" {
		t.Fatalf("应关交互：%q", env["GIT_TERMINAL_PROMPT"])
	}
	// **禁止一切协议**
	if _, exists := env["GIT_ALLOW_PROTOCOL"]; !exists {
		t.Fatal("应设 GIT_ALLOW_PROTOCOL")
	}
	if env["GIT_ALLOW_PROTOCOL"] != "" {
		t.Fatalf("应为空串（禁止全部）：%q", env["GIT_ALLOW_PROTOCOL"])
	}
	if env["GIT_LFS_SKIP_SMUDGE"] != "1" {
		t.Fatalf("应跳 LFS：%q", env["GIT_LFS_SKIP_SMUDGE"])
	}
}

// **Windows 上加 core.longpaths**。
func TestBuildShadowGitEnvWindows(t *testing.T) {
	env := BuildShadowGitEnv(map[string]string{}, "NUL", true)

	if env["GIT_CONFIG_COUNT"] != "1" {
		t.Fatalf("应设 COUNT：%q", env["GIT_CONFIG_COUNT"])
	}
	if env["GIT_CONFIG_KEY_0"] != "core.longpaths" {
		t.Fatalf("键不对：%q", env["GIT_CONFIG_KEY_0"])
	}
	if env["GIT_CONFIG_VALUE_0"] != "true" {
		t.Fatalf("值不对：%q", env["GIT_CONFIG_VALUE_0"])
	}

	// 非 Windows 不设
	nonWindows := BuildShadowGitEnv(map[string]string{}, "/dev/null", false)
	if _, exists := nonWindows["GIT_CONFIG_COUNT"]; exists {
		t.Fatal("非 Windows 不该设")
	}
}

// ---------- porcelain 解析 ----------

// **R/C 状态要多跳一项**。
func TestParsePorcelainTrackedChanges(t *testing.T) {
	// 普通修改
	got := ParsePorcelainTrackedChanges([]string{
		" M src/a.go",
		"M  src/b.go",
		" D src/c.go",
	})
	if len(got) != 3 {
		t.Fatalf("应有 3 条：%v", got)
	}
	if got[0] != "src/a.go" {
		t.Fatalf("路径不对：%q", got[0])
	}

	// **重命名：带原路径**
	got = ParsePorcelainTrackedChanges([]string{
		"R  new/path.go",
		"old/path.go", // ← 原路径，要跳过
		" M after.go",
	})
	if len(got) != 2 {
		t.Fatalf("应有 2 条（跳过原路径）：%v", got)
	}
	if got[0] != "new/path.go" {
		t.Fatalf("第一条不对：%q", got[0])
	}
	if got[1] != "after.go" {
		t.Fatalf("第二条不对：%q", got[1])
	}

	// **复制：同样带原路径**
	got = ParsePorcelainTrackedChanges([]string{
		"C  copy.go",
		"original.go",
	})
	if len(got) != 1 {
		t.Fatalf("应有 1 条：%v", got)
	}
	if got[0] != "copy.go" {
		t.Fatalf("路径不对：%q", got[0])
	}
}

// 短项与空项被跳过。
func TestParsePorcelainTrackedChangesEdge(t *testing.T) {
	got := ParsePorcelainTrackedChanges([]string{"", "M", "M  ", " M ok.go"})

	if len(got) != 1 {
		t.Fatalf("应只 1 条：%v", got)
	}
	if got[0] != "ok.go" {
		t.Fatalf("路径不对：%q", got[0])
	}
}

// ---------- 仓库状态 ----------

// **detached HEAD 归一成空串**。
func TestNormalizeShadowBranch(t *testing.T) {
	if got := NormalizeShadowBranch("HEAD"); got != "" {
		t.Fatalf("应归成空串：%q", got)
	}
	if got := NormalizeShadowBranch("main"); got != "main" {
		t.Fatalf("应保留：%q", got)
	}
	if got := NormalizeShadowBranch(""); got != "" {
		t.Fatalf("应保留空：%q", got)
	}
	// **大小写敏感**：`"head"` 不是 git 的哨兵值
	if got := NormalizeShadowBranch("head"); got != "head" {
		t.Fatalf("小写不该归一：%q", got)
	}
}

// ---------- 仓库根校验 ----------

// **根必须等于项目根**。
func TestDiscoverShadowRepoRoot(t *testing.T) {
	root := t.TempDir()

	// 相同
	got, err := DiscoverShadowRepoRoot(root, root)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if got == "" {
		t.Fatal("应返回路径")
	}

	// **不同（monorepo 子目录）**
	sub := filepath.Join(root, "packages", "app")
	_ = os.MkdirAll(sub, 0o755)
	_, err = DiscoverShadowRepoRoot(root, sub)
	if err == nil {
		t.Fatal("应报错")
	}
	if !strings.Contains(err.Error(), "monorepo subdirectories are not supported") {
		t.Fatalf("消息不对：%v", err)
	}

	// **空报告**
	_, err = DiscoverShadowRepoRoot("", root)
	if err == nil {
		t.Fatal("应报错")
	}
	if !strings.Contains(err.Error(), "did not report") {
		t.Fatalf("消息不对：%v", err)
	}
}

func TestShadowWorktreeExistsError(t *testing.T) {
	err := ShadowWorktreeExistsError("/path/to/wt")

	if err == nil {
		t.Fatal("应报错")
	}
	if !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("消息不对：%v", err)
	}
	if !strings.Contains(err.Error(), "/path/to/wt") {
		t.Fatalf("应含路径：%v", err)
	}
}

// ---------- 描述 ----------

func TestDescribeShadowSkip(t *testing.T) {
	desc := DescribeShadowSkip(ShadowSkipRecord{
		Path:   "big.bin",
		Reason: ShadowSkipTrackedTooLarge,
		Size:   999,
	})

	if !strings.Contains(desc, "big.bin") {
		t.Fatalf("应含路径：%q", desc)
	}
	if !strings.Contains(desc, "exceeds the shadow copy limit") {
		t.Fatalf("应含解释：%q", desc)
	}

	// 未知原因直接用原文
	desc = DescribeShadowSkip(ShadowSkipRecord{Path: "x", Reason: "mystery"})
	if !strings.Contains(desc, "mystery") {
		t.Fatalf("应用原文：%q", desc)
	}
}

// **摘要按固定顺序**。
func TestSummarizeShadowSkips(t *testing.T) {
	// 无跳过
	got := SummarizeShadowSkips(nil, 100)
	if !strings.Contains(got, "100 copied") {
		t.Fatalf("应含复制数：%q", got)
	}
	if !strings.Contains(got, "0 skipped") {
		t.Fatalf("应含跳过数：%q", got)
	}

	// 有跳过
	records := []ShadowSkipRecord{
		{Path: "a", Reason: ShadowSkipReadFailed},
		{Path: "b", Reason: ShadowSkipTrackedTooLarge},
		{Path: "c", Reason: ShadowSkipTrackedTooLarge},
	}
	got = SummarizeShadowSkips(records, 50)
	if !strings.Contains(got, "3 skipped") {
		t.Fatalf("应含跳过数：%q", got)
	}
	// **tracked_too_large 在 read_failed 前**
	if strings.Index(got, ShadowSkipTrackedTooLarge) > strings.Index(got, ShadowSkipReadFailed) {
		t.Fatalf("顺序不对：%q", got)
	}
	if !strings.Contains(got, ShadowSkipTrackedTooLarge+"=2") {
		t.Fatalf("应含计数：%q", got)
	}

	// **达到 200 时标注封顶**
	big := make([]ShadowSkipRecord, ShadowMaxSkippedRecords)
	for index := range big {
		big[index] = ShadowSkipRecord{Path: "f", Reason: ShadowSkipReadFailed}
	}
	got = SummarizeShadowSkips(big, 10)
	if !strings.Contains(got, "capped at 200") {
		t.Fatalf("应标注封顶：%q", got)
	}
}

func TestDescribeShadowRepoState(t *testing.T) {
	// 正常
	desc := DescribeShadowRepoState(ShadowRepoState{
		Head:   "1234567890abcdef123456",
		Branch: "main",
	})
	if !strings.Contains(desc, "head=1234567890ab") {
		t.Fatalf("应截 12 位：%q", desc)
	}
	if !strings.Contains(desc, "branch=main") {
		t.Fatalf("应含分支：%q", desc)
	}

	// 无 HEAD
	desc = DescribeShadowRepoState(ShadowRepoState{})
	if !strings.Contains(desc, "(no HEAD)") {
		t.Fatalf("应说明无 HEAD：%q", desc)
	}
	// **detached**
	if !strings.Contains(desc, "(detached)") {
		t.Fatalf("应说明 detached：%q", desc)
	}
}

func TestShadowFileSize(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "f.txt")
	_ = os.WriteFile(path, make([]byte, 42), 0o644)

	if got := ShadowFileSize(path); got != 42 {
		t.Fatalf("大小不对：%d", got)
	}
	// **读不到返回 0**
	if got := ShadowFileSize(filepath.Join(dir, "missing")); got != 0 {
		t.Fatalf("应是 0：%d", got)
	}
}

// ---------- 端到端 ----------

// 复制决策的完整链路：噪音 → 超限 → 跳过记录。
func TestShadowCopyDecisionEndToEnd(t *testing.T) {
	sink := make([]ShadowSkipRecord, 0, 8)
	copied := 0

	files := []struct {
		relative string
		size     int64
		tracked  bool
	}{
		{"src/main.go", 1024, true},                        // 正常
		{"node_modules/pkg/index.js", 512, true},           // **噪音**
		{".env", 100, false},                               // 配置（正常）
		{".npmrc", ShadowIgnoredConfigMaxBytes + 1, false}, // **配置超限**
		{"huge.bin", ShadowTrackedMaxBytes + 1, true},      // **超限**
		{"escape/../../x", 100, true},                      // **不安全**
		{"README.md", 2048, false},                         // 正常
	}

	for _, file := range files {
		// 1. 噪音跳过
		if IsShadowNoisePath(file.relative) {
			continue
		}
		// 2. 不安全跳过
		if !IsShadowPlainRelativePath(file.relative) {
			RecordShadowSkip(&sink, file.relative, ShadowSkipUnsafePath, 0)
			continue
		}
		// 3. 超限跳过
		if reason := ShadowOversizeReason(file.relative, file.size, file.tracked); reason != "" {
			RecordShadowSkip(&sink, file.relative, reason, file.size)
			continue
		}
		copied++
	}

	// **正常的有 2 个：src/main.go 与 README.md**
	// `.env` 也算正常（100 字节 < 256 KiB）
	if copied != 3 {
		t.Fatalf("应有 3 个正常：%d", copied)
	}
	// **跳过 3 个：配置超限 + 超限 + 不安全**
	if len(sink) != 3 {
		t.Fatalf("应有 3 条跳过：%v", sink)
	}

	reasons := map[string]int{}
	for _, record := range sink {
		reasons[record.Reason]++
	}
	if reasons[ShadowSkipIgnoredConfigTooLarge] != 1 {
		t.Fatalf("应有 1 条配置超限：%v", reasons)
	}
	if reasons[ShadowSkipTrackedTooLarge] != 1 {
		t.Fatalf("应有 1 条超限：%v", reasons)
	}
	if reasons[ShadowSkipUnsafePath] != 1 {
		t.Fatalf("应有 1 条不安全：%v", reasons)
	}

	// **摘要可读**
	summary := SummarizeShadowSkips(sink, copied)
	if !strings.Contains(summary, "3 copied") || !strings.Contains(summary, "3 skipped") {
		t.Fatalf("摘要不对：%q", summary)
	}
}

// 目录统计 → 噪音过滤的完整链路。
func TestShadowNoiseFilterEndToEnd(t *testing.T) {
	root := t.TempDir()

	// 造一个真实目录树
	mustWrite := func(relative string, size int) {
		full := filepath.Join(root, filepath.FromSlash(relative))
		_ = os.MkdirAll(filepath.Dir(full), 0o755)
		if err := os.WriteFile(full, make([]byte, size), 0o644); err != nil {
			t.Fatalf("写文件失败：%v", err)
		}
	}
	mustWrite("src/main.go", 100)
	mustWrite("node_modules/pkg/index.js", 500)
	mustWrite("dist/bundle.js", 300)

	// 统计：应只算 src/main.go
	total := int64(0)
	_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		relative, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return nil
		}
		if IsShadowNoisePath(relative) {
			return nil
		}
		total += info.Size()
		return nil
	})

	if total != 100 {
		t.Fatalf("应只算 100 字节：%d", total)
	}
}
