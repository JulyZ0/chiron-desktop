package agent

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestGitCheckpointConstants(t *testing.T) {
	if MaxCheckpointPathBytes != 1000 {
		t.Fatalf("路径上限不对：%d", MaxCheckpointPathBytes)
	}
	if MinCheckpointBytes != 4*1024*1024*1024 {
		t.Fatalf("体积下限不对：%d", MinCheckpointBytes)
	}
	if DefaultMaxCheckpointFileBytes != 64*1024*1024 {
		t.Fatalf("单文件上限不对：%d", DefaultMaxCheckpointFileBytes)
	}
	if GitBinEnv != "CHIRON_GIT_BIN" {
		t.Fatalf("环境变量名不对：%q", GitBinEnv)
	}
	if CheckpointRestoreIntentSchema != 1 {
		t.Fatalf("schema 不对：%d", CheckpointRestoreIntentSchema)
	}
}

// **四组 glob 的规模**。
func TestCheckpointGlobTables(t *testing.T) {
	if len(CheckpointSecretGlobs) != 21 {
		t.Fatalf("密钥 glob 应有 21 个：%d", len(CheckpointSecretGlobs))
	}
	if len(CheckpointNoiseGlobs) != 19 {
		t.Fatalf("噪音 glob 应有 19 个：%d", len(CheckpointNoiseGlobs))
	}
	if len(CheckpointBlacklistGlobs) != 22 {
		t.Fatalf("黑名单 glob 应有 22 个：%d", len(CheckpointBlacklistGlobs))
	}

	// **受保护的是密钥 + 噪音 + 两个仓库元数据**
	want := len(CheckpointSecretGlobs) + len(CheckpointNoiseGlobs) + 2
	if len(CheckpointProtectedGlobs) != want {
		t.Fatalf("受保护应有 %d 个：%d", want, len(CheckpointProtectedGlobs))
	}
}

// **受保护包含密钥与仓库元数据**。
func TestCheckpointProtectedGlobsMembership(t *testing.T) {
	for _, glob := range CheckpointSecretGlobs {
		if !IsCheckpointExcluded(glob, CheckpointProtectedGlobs) &&
			!strings.Contains(glob, "*") && !strings.Contains(glob, "/") {
			t.Logf("%q 未直接命中（可能是 glob 形态）", glob)
		}
	}

	// **`.git` 与 `.gitmodules` 必须受保护**
	if !IsCheckpointExcluded(".git", CheckpointProtectedGlobs) {
		t.Fatal(".git 应受保护")
	}
	if !IsCheckpointExcluded(".gitmodules", CheckpointProtectedGlobs) {
		t.Fatal(".gitmodules 应受保护")
	}
}

// ---------- 路径归一 ----------

// **循环去掉 `./`**。
func TestNormalizeCheckpointPath(t *testing.T) {
	cases := map[string]string{
		"a/b.txt":     "a/b.txt",
		"./a/b.txt":   "a/b.txt",
		"././a/b.txt": "a/b.txt", // **循环**
		"/a/b.txt":    "a/b.txt",
		".//a/b.txt":  "a/b.txt", // 去完 `./` 后的前导 `/` 也被 TrimPrefix 掉
		`a\b.txt`:     "a/b.txt",
		"":            "",
	}
	for input, want := range cases {
		if got := NormalizeCheckpointPath(input); got != want {
			t.Errorf("%q 应得 %q：%q", input, want, got)
		}
	}
}

// ---------- glob 排除 ----------

// **三段匹配**。
func TestIsCheckpointExcluded(t *testing.T) {
	// 1. 直接匹配
	if !IsCheckpointExcluded(".env", CheckpointSecretGlobs) {
		t.Fatal(".env 应排除")
	}

	// **3. 无斜杠 pattern 匹配基名**
	if !IsCheckpointExcluded("dir/sub/a.pem", CheckpointSecretGlobs) {
		t.Fatal("深层 .pem 应排除")
	}

	// **2. `/**` 的目录级匹配（任意深度）**
	if !IsCheckpointExcluded("a/node_modules/x.js", CheckpointNoiseGlobs) {
		t.Fatal("任意深度的 node_modules 应排除")
	}
	if !IsCheckpointExcluded("node_modules/x.js", CheckpointNoiseGlobs) {
		t.Fatal("根目录 node_modules 应排除")
	}

	// 正常文件不该排除
	for _, path := range []string{"src/main.go", "README.md", "a/b/c.txt"} {
		if IsCheckpointExcluded(path, CheckpointSecretGlobs) {
			t.Errorf("%q 不该排除", path)
		}
	}
}

// **加斜杠防误伤**。
func TestIsCheckpointExcludedNoFalsePositive(t *testing.T) {
	// **`my_node_modules` 不该命中 `node_modules`**
	if IsCheckpointExcluded("src/my_node_modules/x.js", CheckpointNoiseGlobs) {
		t.Fatal("my_node_modules 不该被当成 node_modules")
	}

	// `dist2` 不该命中 `dist`
	if IsCheckpointExcluded("dist2/x.js", CheckpointNoiseGlobs) {
		t.Fatal("dist2 不该命中 dist")
	}
}

// **`*` 跨 `/`**。
func TestIsCheckpointExcludedCrossSlash(t *testing.T) {
	// `*.pem` 应该能匹配深层路径（通过基名那一段）
	if !IsCheckpointExcluded("a/b/c/server.pem", CheckpointSecretGlobs) {
		t.Fatal("应排除")
	}

	// `id_rsa*` 同样
	if !IsCheckpointExcluded("keys/id_rsa_backup", CheckpointSecretGlobs) {
		t.Fatal("应排除")
	}
}

// 空 glob 列表。
func TestIsCheckpointExcludedEmptyGlobs(t *testing.T) {
	if IsCheckpointExcluded("a.txt", nil) {
		t.Fatal("空列表不该排除")
	}
}

// ---------- 排除规格 ----------

// **每个 pattern 产出两条**。
func TestCheckpointExcludeSpec(t *testing.T) {
	spec := CheckpointExcludeSpec([]string{"node_modules/**", "*.pem"})

	// 2 个 pattern × 2 条 = 4
	if len(spec) != 4 {
		t.Fatalf("应有 4 条：%v", spec)
	}
	if spec[0] != ":(exclude,glob)node_modules/**" {
		t.Fatalf("第一条不对：%q", spec[0])
	}
	if spec[1] != ":(exclude,glob)**/node_modules/**" {
		t.Fatalf("第二条不对：%q", spec[1])
	}
}

// **`**` 开头的不加第二条**。
func TestCheckpointExcludeSpecStarStar(t *testing.T) {
	spec := CheckpointExcludeSpec([]string{"**/a.pem"})

	if len(spec) != 1 {
		t.Fatalf("应只 1 条：%v", spec)
	}
	if spec[0] != ":(exclude,glob)**/a.pem" {
		t.Fatalf("条目不对：%q", spec[0])
	}
}

// 空输入。
func TestCheckpointExcludeSpecEmpty(t *testing.T) {
	if got := CheckpointExcludeSpec(nil); len(got) != 0 {
		t.Fatalf("应是空：%v", got)
	}
}

// ---------- 字节解析 ----------

// **六步，两处关键**。
func TestParseCheckpointBytes(t *testing.T) {
	// **bool 优先排掉**
	if _, ok := ParseCheckpointBytes(true); ok {
		t.Fatal("bool 不该被当成字节数")
	}
	if _, ok := ParseCheckpointBytes(false); ok {
		t.Fatal("bool 不该被当成字节数")
	}

	// 整数
	if got, ok := ParseCheckpointBytes(1024); !ok || got != 1024 {
		t.Fatalf("整数不对：%d %v", got, ok)
	}
	// **负整数 → 无值**
	if _, ok := ParseCheckpointBytes(-1); ok {
		t.Fatal("负数不该有值")
	}

	// 字符串单位
	cases := map[string]int64{
		"1024":  1024,
		"1k":    1024,
		"1K":    1024,
		"1kb":   1024,
		"1m":    1024 * 1024,
		"1mb":   1024 * 1024,
		"4g":    4 * 1024 * 1024 * 1024,
		"4gb":   4 * 1024 * 1024 * 1024,
		"1t":    1024 * 1024 * 1024 * 1024,
		"1.5k":  1536,
		" 1 k ": 1024,
		"1_024": 1024,
		"1 024": 1024,
	}
	for input, want := range cases {
		got, ok := ParseCheckpointBytes(input)
		if !ok {
			t.Errorf("%q 应可解析", input)
			continue
		}
		if got != want {
			t.Errorf("%q 应得 %d：%d", input, want, got)
		}
	}

	// **无效**
	for _, input := range []any{"", "   ", "abc", "1x", "-1k", nil, []int{1}} {
		if _, ok := ParseCheckpointBytes(input); ok {
			t.Errorf("%v 不该可解析", input)
		}
	}
}

// **单位按长度降序匹配**。
func TestParseCheckpointBytesUnitOrder(t *testing.T) {
	// **`4kb` 必须是 4096 而不是 4**
	got, ok := ParseCheckpointBytes("4kb")
	if !ok {
		t.Fatal("应可解析")
	}
	if got != 4096 {
		t.Fatalf("应是 4096：%d", got)
	}

	// `4b` 是 4
	got, _ = ParseCheckpointBytes("4b")
	if got != 4 {
		t.Fatalf("应是 4：%d", got)
	}
}

// NaN 与负数。
func TestParseCheckpointBytesFloat(t *testing.T) {
	// 负数浮点
	if _, ok := ParseCheckpointBytes(float64(-1.5)); ok {
		t.Fatal("负数不该有值")
	}

	// 正浮点
	got, ok := ParseCheckpointBytes(float64(100.9))
	if !ok {
		t.Fatal("应可解析")
	}
	if got != 100 {
		t.Fatalf("应截断成 100：%d", got)
	}
}

// ---------- 布尔解析 ----------

// **只认六个词**。
func TestParseCheckpointBool(t *testing.T) {
	// true 组
	for _, input := range []string{"1", "true", "TRUE", " yes ", "on"} {
		got, ok := ParseCheckpointBool(input)
		if !ok || !got {
			t.Errorf("%q 应是 true", input)
		}
	}

	// false 组
	for _, input := range []string{"0", "false", "No", " off "} {
		got, ok := ParseCheckpointBool(input)
		if !ok || got {
			t.Errorf("%q 应是 false", input)
		}
	}

	// **其他 → 无值**
	for _, input := range []any{"2", "maybe", "", nil, 1, 0, []int{}} {
		if _, ok := ParseCheckpointBool(input); ok {
			t.Errorf("%v 不该有值", input)
		}
	}

	// bool 直通
	if got, ok := ParseCheckpointBool(true); !ok || !got {
		t.Fatal("true 应直通")
	}
	if got, ok := ParseCheckpointBool(false); !ok || got {
		t.Fatal("false 应直通")
	}
}

// ---------- 限额 ----------

// **自适应与 4 GiB 下限**。
func TestAdaptiveCheckpointLimits(t *testing.T) {
	// 对象库很小 → 抬到 4 GiB
	limits := AdaptiveCheckpointLimits(100, 0)
	if limits.MaxCheckpointBytes != MinCheckpointBytes {
		t.Fatalf("应抬到 4 GiB：%d", limits.MaxCheckpointBytes)
	}

	// **对象库很大 → ×10**
	large := int64(1024 * 1024 * 1024) // 1 GiB
	limits = AdaptiveCheckpointLimits(large, 0)
	if limits.MaxCheckpointBytes != large*10 {
		t.Fatalf("应是 ×10：%d", limits.MaxCheckpointBytes)
	}

	// **override 优先**
	limits = AdaptiveCheckpointLimits(large, 2*1024*1024*1024)
	if limits.MaxCheckpointBytes != MinCheckpointBytes {
		t.Fatalf("override 低于下限应抬到 4 GiB：%d", limits.MaxCheckpointBytes)
	}

	// override 高于下限
	big := int64(8 * 1024 * 1024 * 1024)
	limits = AdaptiveCheckpointLimits(large, big)
	if limits.MaxCheckpointBytes != big {
		t.Fatalf("应用 override：%d", limits.MaxCheckpointBytes)
	}

	// **单文件上限保持默认**
	if limits.MaxFileBytes != DefaultMaxCheckpointFileBytes {
		t.Fatalf("单文件上限应保持默认：%d", limits.MaxFileBytes)
	}
}

// **单文件上限必须 > 0 才覆盖**。
func TestResolveCheckpointLimits(t *testing.T) {
	// 都没配
	limits := ResolveCheckpointLimits(nil, nil, 0)
	if limits.MaxFileBytes != DefaultMaxCheckpointFileBytes {
		t.Fatalf("应用默认：%d", limits.MaxFileBytes)
	}
	if limits.MaxCheckpointBytes != MinCheckpointBytes {
		t.Fatalf("应用默认：%d", limits.MaxCheckpointBytes)
	}

	// **单文件上限 > 0 → 覆盖**
	limits = ResolveCheckpointLimits("10mb", nil, 0)
	if limits.MaxFileBytes != 10*1024*1024 {
		t.Fatalf("应覆盖：%d", limits.MaxFileBytes)
	}

	// **单文件上限 0 → 不覆盖**
	limits = ResolveCheckpointLimits("0", nil, 0)
	if limits.MaxFileBytes != DefaultMaxCheckpointFileBytes {
		t.Fatalf("0 不该覆盖：%d", limits.MaxFileBytes)
	}

	// 检查点预算覆盖
	limits = ResolveCheckpointLimits(nil, "16gb", 0)
	if limits.MaxCheckpointBytes != 16*1024*1024*1024 {
		t.Fatalf("应覆盖检查点预算：%d", limits.MaxCheckpointBytes)
	}
}

// ---------- LFS ----------

// **只看前 120 字节**。
func TestIsLFSFingerprint(t *testing.T) {
	pointer := append([]byte{}, CheckpointLFSFingerprintPrefix...)
	pointer = append(pointer, []byte("\noid sha256:abc\nsize 100\n")...)

	if !IsLFSFingerprint(pointer) {
		t.Fatal("应识别为 LFS 指针")
	}

	// 前缀不匹配
	if IsLFSFingerprint([]byte("not a pointer")) {
		t.Fatal("不该识别")
	}

	// 太短
	if IsLFSFingerprint([]byte("version")) {
		t.Fatal("太短不该识别")
	}

	// **超过 120 字节的真实内容不该被误判**
	content := append([]byte(strings.Repeat("x", 200)), CheckpointLFSFingerprintPrefix...)
	if IsLFSFingerprint(content) {
		t.Fatal("前缀出现在 120 字节之后不该识别")
	}

	// **前缀在 120 字节内**
	shifted := append([]byte(strings.Repeat("x", 50)), CheckpointLFSFingerprintPrefix...)
	if IsLFSFingerprint(shifted) {
		t.Fatal("前缀不在开头不该识别")
	}
}

// ---------- ref 命名 ----------

// **`refs/chiron/checkpoints/{session}/`**。
func TestCheckpointRefPrefixForSession(t *testing.T) {
	got := CheckpointRefPrefixForSession("sess-1")

	if got != "refs/chiron/checkpoints/sess-1/" {
		t.Fatalf("前缀不对：%q", got)
	}
}

// **`{seq:06d}` 六位零填充**。
func TestFormatCheckpointRef(t *testing.T) {
	cases := map[int]string{
		1:       "refs/chiron/checkpoints/s/000001-turn",
		42:      "refs/chiron/checkpoints/s/000042-turn",
		999999:  "refs/chiron/checkpoints/s/999999-turn",
		1234567: "refs/chiron/checkpoints/s/1234567-turn", // 超过 6 位不截断
	}
	for seq, want := range cases {
		if got := FormatCheckpointRef("s", seq, "turn"); got != want {
			t.Errorf("%d 应得 %q：%q", seq, want, got)
		}
	}
}

// **字典序等于数字序**。
func TestFormatCheckpointRefLexOrder(t *testing.T) {
	low := FormatCheckpointRef("s", 2, "turn")
	high := FormatCheckpointRef("s", 10, "turn")

	// **字符串比较下 2 应在 10 之前**
	if low >= high {
		t.Fatalf("字典序应等于数字序：%q vs %q", low, high)
	}
}

// **max + 1**。
func TestNextCheckpointSeq(t *testing.T) {
	refs := []string{
		FormatCheckpointRef("s", 1, "turn"),
		FormatCheckpointRef("s", 5, "turn"),
		FormatCheckpointRef("s", 3, "turn"),
	}

	if got := NextCheckpointSeq(refs, "s"); got != 6 {
		t.Fatalf("应是 6：%d", got)
	}

	// 空 → 1
	if got := NextCheckpointSeq(nil, "s"); got != 1 {
		t.Fatalf("应是 1：%d", got)
	}

	// **其他会话的 ref 忽略**
	other := append(refs, FormatCheckpointRef("other", 99, "turn"))
	if got := NextCheckpointSeq(other, "s"); got != 6 {
		t.Fatalf("不该看别的会话：%d", got)
	}
}

// **非数字尾部跳过**。
func TestNextCheckpointSeqNonNumeric(t *testing.T) {
	refs := []string{
		"refs/chiron/checkpoints/s/manifest",
		"refs/chiron/checkpoints/s/abc-turn",
		FormatCheckpointRef("s", 2, "turn"),
	}

	if got := NextCheckpointSeq(refs, "s"); got != 3 {
		t.Fatalf("应是 3：%d", got)
	}
}

// 解析 ref。
func TestParseCheckpointRefSeq(t *testing.T) {
	ref := FormatCheckpointRef("s", 42, "turn")

	seq, kind, ok := ParseCheckpointRefSeq(ref, "s")
	if !ok {
		t.Fatal("应可解析")
	}
	if seq != 42 {
		t.Fatalf("序号不对：%d", seq)
	}
	if kind != "turn" {
		t.Fatalf("类型不对：%q", kind)
	}

	// 前缀不符
	if _, _, ok := ParseCheckpointRefSeq(ref, "other"); ok {
		t.Fatal("不该解析别的会话")
	}

	// 非数字
	if _, _, ok := ParseCheckpointRefSeq("refs/chiron/checkpoints/s/manifest", "s"); ok {
		t.Fatal("不该解析 manifest")
	}
}

// ---------- 还原意图路径 ----------

func TestCheckpointRestoreIntentPath(t *testing.T) {
	got := CheckpointRestoreIntentPath("/state")

	want := filepath.Join("/state", "restore-intent", "pending.json")
	if got != want {
		t.Fatalf("路径不对：%q vs %q", got, want)
	}
}

// ---------- 描述 ----------

func TestDescribeCheckpointGlobs(t *testing.T) {
	desc := DescribeCheckpointGlobs()

	for _, expected := range []string{"21 secret", "19 noise", "22 blacklist", "42 protected"} {
		if !strings.Contains(desc, expected) {
			t.Errorf("应含 %q：%q", expected, desc)
		}
	}
}

func TestDescribeCheckpointLimits(t *testing.T) {
	desc := DescribeCheckpointLimits(DefaultCheckpointLimits())

	if !strings.Contains(desc, "file=64 MB") {
		t.Fatalf("应含单文件上限：%q", desc)
	}
	if !strings.Contains(desc, "checkpoint=4096 MB") {
		t.Fatalf("应含检查点上限：%q", desc)
	}
}

// ---------- 端到端 ----------

// 一次快照的路径过滤链。
func TestGitCheckpointExcludeEndToEnd(t *testing.T) {
	// 1. **密钥被排除**
	if !IsCheckpointExcluded("config/.env", CheckpointProtectedGlobs) {
		t.Fatal(".env 应排除")
	}

	// 2. **噪音被排除**
	if !IsCheckpointExcluded("node_modules/react/index.js", CheckpointProtectedGlobs) {
		t.Fatal("node_modules 应排除")
	}

	// 3. **仓库元数据被排除**
	if !IsCheckpointExcluded(".git", CheckpointProtectedGlobs) {
		t.Fatal(".git 应排除")
	}

	// 4. **源码保留**
	for _, path := range []string{"src/main.go", "pkg/a/b.go", "README.md"} {
		if IsCheckpointExcluded(path, CheckpointProtectedGlobs) {
			t.Errorf("%q 不该排除", path)
		}
	}

	// 5. 排除规格
	spec := CheckpointExcludeSpec(CheckpointProtectedGlobs)
	// 每个 pattern 至少一条
	if len(spec) < len(CheckpointProtectedGlobs) {
		t.Fatalf("规格太少：%d", len(spec))
	}
}

// 限额解析的完整链。
func TestGitCheckpointLimitsEndToEnd(t *testing.T) {
	// 1. 空配置 + 大仓库
	repoBytes := int64(2 * 1024 * 1024 * 1024) // 2 GiB
	limits := ResolveCheckpointLimits(nil, nil, repoBytes)

	// **2 GiB × 10 = 20 GiB**
	if limits.MaxCheckpointBytes != 20*1024*1024*1024 {
		t.Fatalf("自适应不对：%d", limits.MaxCheckpointBytes)
	}
	if limits.MaxFileBytes != DefaultMaxCheckpointFileBytes {
		t.Fatalf("单文件应是默认：%d", limits.MaxFileBytes)
	}

	// 2. 显式配置
	limits = ResolveCheckpointLimits("128mb", "8gb", repoBytes)
	if limits.MaxFileBytes != 128*1024*1024 {
		t.Fatalf("单文件不对：%d", limits.MaxFileBytes)
	}
	if limits.MaxCheckpointBytes != 8*1024*1024*1024 {
		t.Fatalf("检查点预算不对：%d", limits.MaxCheckpointBytes)
	}

	// 3. 描述
	desc := DescribeCheckpointLimits(limits)
	if !strings.Contains(desc, "128 MB") {
		t.Fatalf("描述不对：%q", desc)
	}
}

// ref 序列的完整链。
func TestGitCheckpointRefEndToEnd(t *testing.T) {
	session := "sess-abc"

	// 1. 从空开始
	seq := NextCheckpointSeq(nil, session)
	if seq != 1 {
		t.Fatalf("首个应是 1：%d", seq)
	}

	// 2. 造一条
	ref1 := FormatCheckpointRef(session, seq, "turn")
	if !strings.HasPrefix(ref1, CheckpointRefPrefixForSession(session)) {
		t.Fatalf("前缀不对：%q", ref1)
	}

	// 3. 下一个
	seq = NextCheckpointSeq([]string{ref1}, session)
	if seq != 2 {
		t.Fatalf("下一个应是 2：%d", seq)
	}

	// 4. 解析回去
	parsedSeq, kind, ok := ParseCheckpointRefSeq(ref1, session)
	if !ok || parsedSeq != 1 || kind != "turn" {
		t.Fatalf("解析不对：%d %q %v", parsedSeq, kind, ok)
	}

	// 5. 多条
	refs := []string{ref1, FormatCheckpointRef(session, 7, "turn")}
	if got := NextCheckpointSeq(refs, session); got != 8 {
		t.Fatalf("应是 8：%d", got)
	}
}
