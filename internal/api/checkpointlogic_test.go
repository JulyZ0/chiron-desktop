package api

import (
	"strings"
	"testing"
)

func TestCheckpointConstants(t *testing.T) {
	if CheckpointMaxRestorePaths != 2000 {
		t.Fatalf("路径上限不对：%d", CheckpointMaxRestorePaths)
	}
	if CheckpointMaxIndexPatchBytes != 2*1024*1024 {
		t.Fatalf("补丁上限不对：%d", CheckpointMaxIndexPatchBytes)
	}
	// **三种类型**
	for _, kind := range []string{CheckpointKindFile, CheckpointKindDir, CheckpointKindLink} {
		if kind == "" {
			t.Fatal("类型不该为空")
		}
	}
}

// ---------- 数值归一 ----------

// **bool 在整数之前排掉**。
func TestCheckpointAsInt(t *testing.T) {
	// **bool → 0**
	for _, value := range []any{true, false} {
		if got := CheckpointAsInt(value); got != 0 {
			t.Errorf("%v 应是 0：%d", value, got)
		}
	}

	// 整数
	if got := CheckpointAsInt(42); got != 42 {
		t.Fatalf("整数不对：%d", got)
	}
	if got := CheckpointAsInt(int64(43)); got != 43 {
		t.Fatalf("int64 不对：%d", got)
	}

	// **浮点截断**
	if got := CheckpointAsInt(42.9); got != 42 {
		t.Fatalf("浮点应截断：%d", got)
	}
	if got := CheckpointAsInt(-42.9); got != -42 {
		t.Fatalf("负浮点应向零截断：%d", got)
	}

	// 字符串
	if got := CheckpointAsInt("123"); got != 123 {
		t.Fatalf("字符串不对：%d", got)
	}
	if got := CheckpointAsInt("  456  "); got != 456 {
		t.Fatalf("应去空白：%d", got)
	}

	// **失败 → 0**
	for _, value := range []any{nil, "abc", "", []int{1}, map[string]any{}} {
		if got := CheckpointAsInt(value); got != 0 {
			t.Errorf("%v 应是 0：%d", value, got)
		}
	}
}

// ---------- git 配置 ----------

// **两个来源**。
func TestParseCheckpointGitConfig(t *testing.T) {
	// map 直接读
	config := ParseCheckpointGitConfig(map[string]any{
		"core.autocrlf": "true",
		"core.eol":      "lf",
	})
	if len(config) != 2 {
		t.Fatalf("应有 2 项：%v", config)
	}
	if config["core.autocrlf"] != "true" {
		t.Fatalf("值不对：%q", config["core.autocrlf"])
	}

	// **JSON 文本**
	config = ParseCheckpointGitConfig(`{"core.eol":"crlf"}`)
	if config["core.eol"] != "crlf" {
		t.Fatalf("应解析 JSON：%v", config)
	}

	// **字节**
	config = ParseCheckpointGitConfig([]byte(`{"a":"b"}`))
	if config["a"] != "b" {
		t.Fatalf("应解析字节：%v", config)
	}
}

// **两处过滤**。
func TestParseCheckpointGitConfigFiltering(t *testing.T) {
	// **空键丢弃**
	config := ParseCheckpointGitConfig(map[string]any{
		"":     "value",
		"good": "value",
	})
	if len(config) != 1 {
		t.Fatalf("空键应丢弃：%v", config)
	}

	// **nil 值丢弃**
	config = ParseCheckpointGitConfig(map[string]any{
		"nil_value": nil,
		"good":      "value",
	})
	if len(config) != 1 {
		t.Fatalf("nil 值应丢弃：%v", config)
	}

	// **空串值保留**
	config = ParseCheckpointGitConfig(map[string]any{
		"empty": "",
	})
	if len(config) != 1 {
		t.Fatalf("空串值应保留：%v", config)
	}
	// **值确实是空串**
	if value, exists := config["empty"]; !exists || value != "" {
		t.Fatalf("空串值不对：%v", config)
	}
}

// **坏输入 → 空**。
func TestParseCheckpointGitConfigBadInput(t *testing.T) {
	for _, raw := range []any{
		nil, "{broken", `"text"`, `[1,2]`, 42, []int{1},
	} {
		if got := ParseCheckpointGitConfig(raw); len(got) != 0 {
			t.Errorf("%v 应是空：%v", raw, got)
		}
	}
}

// ---------- 路径校验 ----------

// **nil 表示不筛选**。
func TestSplitCheckpointPathsNil(t *testing.T) {
	paths, err := SplitCheckpointPaths(nil)

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if paths != nil {
		t.Fatalf("应是 nil：%v", paths)
	}
}

// **五道**。
func TestSplitCheckpointPathsValidation(t *testing.T) {
	// 1. **空路径**
	for _, raw := range []string{"", "   ", "\t"} {
		_, err := SplitCheckpointPaths([]string{raw})
		if err == nil {
			t.Errorf("%q 应报错", raw)
		}
	}

	// 2. **绝对路径**
	for _, raw := range []string{"/etc/passwd", "/tmp/x"} {
		_, err := SplitCheckpointPaths([]string{raw})
		if err == nil {
			t.Errorf("%q 应报错", raw)
		}
	}

	// 3. **Windows 盘符**
	for _, raw := range []string{"C:/Windows", "c:/x", "Z:file"} {
		_, err := SplitCheckpointPaths([]string{raw})
		if err == nil {
			t.Errorf("%q 应报错", raw)
		}
	}

	// 4. **路径穿越**
	for _, raw := range []string{"../secret", "a/../../b", "a/../b", ".."} {
		_, err := SplitCheckpointPaths([]string{raw})
		if err == nil {
			t.Errorf("%q 应报错", raw)
		}
	}
}

// **合法路径通过**。
func TestSplitCheckpointPathsValid(t *testing.T) {
	paths, err := SplitCheckpointPaths([]string{
		"src/main.go",
		"a/b/c.txt",
		"README.md",
		"a..b.txt", // **含点点但不是 `..` 段**
	})

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(paths) != 4 {
		t.Fatalf("应有 4 条：%d", len(paths))
	}
}

// **反斜杠转正斜杠**。
func TestSplitCheckpointPathsBackslash(t *testing.T) {
	paths, err := SplitCheckpointPaths([]string{`a\b\c.txt`})
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	if paths[0] != "a/b/c.txt" {
		t.Fatalf("应转正斜杠：%q", paths[0])
	}
}

// **去空白**。
func TestSplitCheckpointPathsTrim(t *testing.T) {
	paths, _ := SplitCheckpointPaths([]string{"  src/main.go  "})

	if paths[0] != "src/main.go" {
		t.Fatalf("应去空白：%q", paths[0])
	}
}

// **超量拒绝**。
func TestSplitCheckpointPathsTooMany(t *testing.T) {
	paths := make([]string, CheckpointMaxRestorePaths+1)
	for index := range paths {
		paths[index] = "file.txt"
	}

	_, err := SplitCheckpointPaths(paths)
	if err == nil {
		t.Fatal("应报错")
	}
	if !strings.Contains(err.Error(), "too many paths") {
		t.Fatalf("消息不对：%v", err)
	}

	// **恰好到上限 → 通过**
	exact := make([]string, CheckpointMaxRestorePaths)
	for index := range exact {
		exact[index] = "file.txt"
	}
	if _, err := SplitCheckpointPaths(exact); err != nil {
		t.Fatalf("恰好应通过：%v", err)
	}
}

// **错误带下标**。
func TestSplitCheckpointPathsErrorIndex(t *testing.T) {
	_, err := SplitCheckpointPaths([]string{"good.txt", "/absolute", "also-good.txt"})

	if err == nil {
		t.Fatal("应报错")
	}
	if err.Index != 1 {
		t.Fatalf("下标应是 1：%d", err.Index)
	}
	if err.Raw != "/absolute" {
		t.Fatalf("原始值不对：%q", err.Raw)
	}
}

// 空切片（非 nil）。
func TestSplitCheckpointPathsEmpty(t *testing.T) {
	paths, err := SplitCheckpointPaths([]string{})

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	// **空切片不是 nil**（语义不同：空表示「一个都不选」）
	if paths == nil {
		t.Fatal("应返回空切片而不是 nil")
	}
	if len(paths) != 0 {
		t.Fatalf("应是空：%v", paths)
	}
}

// ---------- 补丁大小 ----------

func TestIsCheckpointPatchWithinLimit(t *testing.T) {
	// 未超
	if !IsCheckpointPatchWithinLimit(1024) {
		t.Fatal("不该超限")
	}
	// **恰好到上限**
	if !IsCheckpointPatchWithinLimit(CheckpointMaxIndexPatchBytes) {
		t.Fatal("恰好不该超限")
	}
	// 超 1 字节
	if IsCheckpointPatchWithinLimit(CheckpointMaxIndexPatchBytes + 1) {
		t.Fatal("应超限")
	}
	// 0
	if !IsCheckpointPatchWithinLimit(0) {
		t.Fatal("0 不该超限")
	}
}

// ---------- 文件系统元信息 ----------

// **三处关键**。
func TestParseCheckpointFsMetadata(t *testing.T) {
	rows := []map[string]any{
		{
			"path": "a.txt", "kind": "file", "mode": 420, "size": 100,
			"mtime_ns": float64(1700000000000000000),
		},
	}

	metas := ParseCheckpointFsMetadata(rows)

	if len(metas) != 1 {
		t.Fatalf("应有 1 条：%d", len(metas))
	}
	if metas[0].Path != "a.txt" {
		t.Fatalf("路径不对：%q", metas[0].Path)
	}
	if metas[0].MtimeNS == nil || *metas[0].MtimeNS == 0 {
		t.Fatal("mtime 应有值")
	}
}

// **path 为空整条跳过**。
func TestParseCheckpointFsMetadataEmptyPath(t *testing.T) {
	rows := []map[string]any{
		{"path": "", "kind": "file"},
		{"kind": "file"},
		{"path": "good.txt"},
		{"path": nil},
	}

	metas := ParseCheckpointFsMetadata(rows)

	// **只保留 1 条**
	if len(metas) != 1 {
		t.Fatalf("应只 1 条：%d", len(metas))
	}
	if metas[0].Path != "good.txt" {
		t.Fatalf("路径不对：%q", metas[0].Path)
	}
}

// **mtime 保持 nil 而不是 0**。
func TestParseCheckpointFsMetadataMtimeNil(t *testing.T) {
	// mtime 缺失
	metas := ParseCheckpointFsMetadata([]map[string]any{
		{"path": "a.txt"},
	})
	if metas[0].MtimeNS != nil {
		t.Fatalf("缺失应是 nil：%v", *metas[0].MtimeNS)
	}

	// **mtime 显式为 nil**
	metas = ParseCheckpointFsMetadata([]map[string]any{
		{"path": "a.txt", "mtime_ns": nil},
	})
	if metas[0].MtimeNS != nil {
		t.Fatalf("nil 应是 nil：%v", *metas[0].MtimeNS)
	}

	// **mtime 为 0 是有效值**
	metas = ParseCheckpointFsMetadata([]map[string]any{
		{"path": "a.txt", "mtime_ns": 0},
	})
	if metas[0].MtimeNS == nil {
		t.Fatal("0 应保持为值")
	}
	if *metas[0].MtimeNS != 0 {
		t.Fatalf("应是 0：%d", *metas[0].MtimeNS)
	}
}

// **kind 缺省 file**。
func TestParseCheckpointFsMetadataDefaultKind(t *testing.T) {
	metas := ParseCheckpointFsMetadata([]map[string]any{{"path": "a"}})

	if metas[0].Kind != CheckpointKindFile {
		t.Fatalf("应缺省 file：%q", metas[0].Kind)
	}

	// 显式 dir 保留
	metas = ParseCheckpointFsMetadata([]map[string]any{{"path": "a", "kind": "dir"}})
	if metas[0].Kind != CheckpointKindDir {
		t.Fatalf("应是 dir：%q", metas[0].Kind)
	}
}

// ---------- ADS ----------

// **两者都必须存在**。
func TestParseCheckpointADS(t *testing.T) {
	rows := []map[string]any{{
		"path": "a.txt",
		"ads_manifest": `[
			{"name":"Zone.Identifier","sha256":"abc","size":10},
			{"name":"","sha256":"def"},
			{"name":"onlyname"},
			{"sha256":"onlydigest"},
			{"name":"good2","sha256":"ghi"}
		]`,
	}}

	metas := ParseCheckpointFsMetadata(rows)

	// **只保留 2 条完整的**
	if len(metas[0].ADS) != 2 {
		t.Fatalf("应只 2 条：%v", metas[0].ADS)
	}
	if metas[0].ADS[0].Name != "Zone.Identifier" {
		t.Fatalf("首个不对：%+v", metas[0].ADS[0])
	}
	if metas[0].ADS[0].Size != 10 {
		t.Fatalf("大小不对：%d", metas[0].ADS[0].Size)
	}
}

// **坏输入 → 空**。
func TestParseCheckpointADSBadInput(t *testing.T) {
	for _, raw := range []any{
		nil, "", "not json", `{"not":"array"}`, 42, []byte("x"),
	} {
		metas := ParseCheckpointFsMetadata([]map[string]any{
			{"path": "a", "ads_manifest": raw},
		})
		if len(metas[0].ADS) != 0 {
			t.Errorf("%v 应是空：%v", raw, metas[0].ADS)
		}
	}
}

// Dict 形状。
func TestCheckpointFsMetadataDict(t *testing.T) {
	mtime := 12345
	meta := CheckpointFsMetadata{
		Path: "a.txt", Kind: CheckpointKindFile, Mode: 420, Size: 100,
		MtimeNS: &mtime, ADS: []CheckpointADSEntry{{Name: "ads", SHA256: "x", Size: 1}},
	}

	dict := meta.Dict()

	// **八个字段（有 mtime）**
	if len(dict) != 8 {
		t.Fatalf("应有 8 个字段：%d (%v)", len(dict), dict)
	}
	if dict["mtime_ns"] != mtime {
		t.Fatalf("mtime 不对：%v", dict["mtime_ns"])
	}

	// **无 mtime 时 7 个字段**
	meta.MtimeNS = nil
	dict = meta.Dict()
	if len(dict) != 7 {
		t.Fatalf("应有 7 个字段：%d", len(dict))
	}
	if _, exists := dict["mtime_ns"]; exists {
		t.Fatal("不该有 mtime_ns")
	}
}

// ---------- 描述 ----------

func TestDescribeCheckpointFsMetadata(t *testing.T) {
	mtime := 12345
	meta := CheckpointFsMetadata{
		Path: "src/main.go", Kind: CheckpointKindFile, Size: 100,
		MtimeNS: &mtime,
	}

	desc := DescribeCheckpointFsMetadata(meta)

	for _, expected := range []string{"src/main.go", "file", "100", "12345"} {
		if !strings.Contains(desc, expected) {
			t.Errorf("应含 %q：%q", expected, desc)
		}
	}

	// **无 mtime 时说 unknown**
	meta.MtimeNS = nil
	if got := DescribeCheckpointFsMetadata(meta); !strings.Contains(got, "unknown") {
		t.Fatalf("应说 unknown：%q", got)
	}
}

func TestDescribeCheckpointPaths(t *testing.T) {
	if got := DescribeCheckpointPaths(nil); !strings.Contains(got, "all") {
		t.Fatalf("应说全部：%q", got)
	}

	desc := DescribeCheckpointPaths([]string{"a", "b"})
	if !strings.Contains(desc, "2 selected") {
		t.Fatalf("应说数量：%q", desc)
	}
}

// ---------- 端到端 ----------

// 一次部分恢复的路径校验链。
func TestCheckpointPartialRestoreEndToEnd(t *testing.T) {
	// 1. **合法的部分路径**
	paths, err := SplitCheckpointPaths([]string{`src\main.go`, "README.md"})
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(paths) != 2 {
		t.Fatalf("应有 2 条：%d", len(paths))
	}
	// **反斜杠已转**
	if paths[0] != "src/main.go" {
		t.Fatalf("应转正斜杠：%q", paths[0])
	}

	// 2. **穿越尝试被拒**
	for _, evil := range []string{
		"../../../etc/passwd",
		"/etc/shadow",
		"C:/Windows/System32/config",
		"a/../../b",
	} {
		if _, err := SplitCheckpointPaths([]string{evil}); err == nil {
			t.Errorf("%q 应被拒", evil)
		}
	}

	// 3. 描述
	if !strings.Contains(DescribeCheckpointPaths(paths), "2 selected") {
		t.Fatal("描述不对")
	}
}

// 一次元信息应用的完整链。
func TestCheckpointMetadataEndToEnd(t *testing.T) {
	// 1. **从行提取**
	rows := []map[string]any{
		{
			"path": "src/main.go", "kind": "file", "mode": 420, "size": 1024,
			"mtime_ns":     float64(1700000000000000000),
			"ads_manifest": `[{"name":"Zone.Identifier","sha256":"abc","size":26}]`,
		},
		{
			"path": "logs", "kind": "dir", "mode": 493,
			// **mtime 缺失**
		},
	}

	metas := ParseCheckpointFsMetadata(rows)

	if len(metas) != 2 {
		t.Fatalf("应有 2 条：%d", len(metas))
	}
	// **第一条有 mtime 与 ADS**
	if metas[0].MtimeNS == nil {
		t.Fatal("应有 mtime")
	}
	if len(metas[0].ADS) != 1 {
		t.Fatalf("应有 1 条 ADS：%d", len(metas[0].ADS))
	}
	// **第二条 mtime 为 nil**
	if metas[1].MtimeNS != nil {
		t.Fatal("mtime 应是 nil")
	}
	if metas[1].Kind != CheckpointKindDir {
		t.Fatalf("应是 dir：%q", metas[1].Kind)
	}

	// 2. **git 配置**
	config := ParseCheckpointGitConfig(map[string]any{
		"core.autocrlf": "false",
		"core.eol":      "lf",
	})
	if len(config) != 2 {
		t.Fatalf("配置应有 2 项：%v", config)
	}
	if !strings.Contains(DescribeCheckpointFsMetadata(metas[1]), "unknown") {
		t.Fatal("描述应说 mtime 未知")
	}
}

// 补丁请求的大小检查。
func TestCheckpointPatchSizeEndToEnd(t *testing.T) {
	// 小补丁
	small := strings.Repeat("x", 1024)
	if !IsCheckpointPatchWithinLimit(len(small)) {
		t.Fatal("小补丁应通过")
	}

	// 大补丁
	large := strings.Repeat("x", CheckpointMaxIndexPatchBytes+1)
	if IsCheckpointPatchWithinLimit(len(large)) {
		t.Fatal("大补丁应被拒")
	}
}
