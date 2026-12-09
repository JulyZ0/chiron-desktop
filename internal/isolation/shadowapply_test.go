package isolation

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestShadowApplyConstants(t *testing.T) {
	// **四种动作**
	actions := []string{ShadowApplyActionApply, ShadowApplyActionSkipSensitive,
		ShadowApplyActionSkipDelete, ShadowApplyActionConflict}
	for _, action := range actions {
		if action == "" {
			t.Error("动作不该为空")
		}
	}

	// **权限位**
	if ShadowModeRead != 0o444 {
		t.Fatalf("只读位不对：%o", ShadowModeRead)
	}
	if ShadowModeWrite != 0o222 {
		t.Fatalf("写位不对：%o", ShadowModeWrite)
	}
	if ShadowModeRW != 0o666 {
		t.Fatalf("读写位不对：%o", ShadowModeRW)
	}
}

// ---------- 结果 ----------

// **十二个字段，空切片不是 nil**。
func TestShadowApplyResult(t *testing.T) {
	result := NewShadowApplyResult()

	// **切片都非 nil**
	if result.Applied == nil || result.Conflicts == nil ||
		result.Errors == nil || result.PatchFiles == nil {
		t.Fatal("空切片不该是 nil")
	}

	dict := result.Dict()
	if len(dict) != 12 {
		t.Fatalf("应有 12 个字段：%d", len(dict))
	}
	// **空数组不是 null**
	if _, ok := dict["applied"].([]string); !ok {
		t.Fatalf("applied 应是切片：%T", dict["applied"])
	}
}

// ---------- 路径归一 ----------

// **三段**。
func TestNormalizeShadowRelativePath(t *testing.T) {
	cases := map[string]string{
		"a/b.txt":     "a/b.txt",
		`a\b.txt`:     "a/b.txt", // **反斜杠转正斜杠**
		"/a/b.txt":    "a/b.txt", // **去首斜杠**
		"a/b.txt/":    "a/b.txt", // **去尾斜杠**
		`\a\b.txt\`:   "a/b.txt", // 两者都去
		"":            "",
		"  a/b.txt  ": "  a/b.txt  ", // **不去空白**（只处理斜杠）
	}
	for input, want := range cases {
		if got := NormalizeShadowRelativePath(input); got != want {
			t.Errorf("%q 应是 %q：%q", input, want, got)
		}
	}
}

// ---------- 目标路径 ----------

// **四道**。
func TestShadowApplyTarget(t *testing.T) {
	root := t.TempDir()

	// 合法
	got, err := ShadowApplyTarget(root, "src/main.go")
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if !strings.HasSuffix(got, "main.go") {
		t.Fatalf("路径不对：%q", got)
	}

	// **归一后合作**
	got, err = ShadowApplyTarget(root, `src\main.go`)
	if err != nil {
		t.Fatalf("反斜杠应合作：%v", err)
	}
	if !strings.HasSuffix(got, "main.go") {
		t.Fatalf("路径不对：%q", got)
	}

	// **空路径**
	for _, input := range []string{"", "/", "///"} {
		if _, err := ShadowApplyTarget(root, input); err == nil {
			t.Errorf("%q 应报错", input)
		}
	}

	// **显式穿越**
	for _, input := range []string{"..", "../escape", "../../etc/passwd", `..\escape`} {
		if _, err := ShadowApplyTarget(root, input); err == nil {
			t.Errorf("%q 应报错", input)
		}
	}
}

// **符号链接穿越**。
func TestShadowApplyTargetSymlink(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "root")
	outside := filepath.Join(parent, "outside")
	for _, dir := range []string{root, outside} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(root, "escape")
	if err := os.Symlink(outside, link); err != nil {
		t.Skip("此平台不支持符号链接")
	}

	// **`escape/x.txt` 字符串上没有 `..`，但解析后在根外**
	_, err := ShadowApplyTarget(root, "escape/x.txt")

	if err == nil {
		t.Fatal("符号链接逃逸应被拒")
	}
	if !strings.Contains(err.Error(), "escapes project root") {
		t.Fatalf("消息不对：%v", err)
	}
}

// 嵌套路径。
func TestShadowApplyTargetNested(t *testing.T) {
	root := t.TempDir()

	got, err := ShadowApplyTarget(root, "a/b/c/d.txt")

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if !strings.HasSuffix(got, filepath.Join("a", "b", "c", "d.txt")) {
		t.Fatalf("路径不对：%q", got)
	}
}

// ---------- 模式 ----------

// **平台分支**。
func TestShadowApplyMode(t *testing.T) {
	// **无模式 → 不改**
	if _, ok := ShadowApplyMode(0o644, false, false); ok {
		t.Fatal("无模式不该改")
	}

	// **非 Windows：取低 9 位**
	for _, mode := range []int{0o644, 0o755, 0o600} {
		got, ok := ShadowApplyMode(mode, true, false)
		if !ok || got != mode {
			t.Errorf("mode=%o 应原样：%o", mode, got)
		}
	}
	// **高位被掩掉**
	got, _ := ShadowApplyMode(0o7777, true, false)
	if got != 0o777 {
		t.Fatalf("应掩掉高位：%o", got)
	}
}

// **Windows 只看写位**。
func TestShadowApplyModeWindows(t *testing.T) {
	// **有写位 → 读写**
	for _, mode := range []int{0o644, 0o666, 0o755, 0o200} {
		got, ok := ShadowApplyMode(mode, true, true)
		if !ok || got != ShadowModeRW {
			t.Errorf("mode=%o 应是读写：%o", mode, got)
		}
	}

	// **无写位 → 只读**
	for _, mode := range []int{0o444, 0o400, 0o000} {
		got, ok := ShadowApplyMode(mode, true, true)
		if !ok || got != ShadowModeRead {
			t.Errorf("mode=%o 应是只读：%o", mode, got)
		}
	}
}

// **0o644 与 0o755 在 Windows 上等价**。
func TestShadowApplyModeWindowsCollapse(t *testing.T) {
	got644, _ := ShadowApplyMode(0o644, true, true)
	got755, _ := ShadowApplyMode(0o755, true, true)

	if got644 != got755 {
		t.Fatalf("Windows 上两者应等价：%o vs %o", got644, got755)
	}
}

// ---------- 变更决策 ----------

// helper：造一个变更。
func change(kind, path string, sensitive bool) ShadowChange {
	return ShadowChange{Path: path, Kind: kind, Sensitive: sensitive}
}

// helper：造一个输入。
func applyInput(kind string, sensitive, isolated, allowDelete,
	baseHasEntry, targetExists bool, matches *bool) ShadowApplyInput {
	return ShadowApplyInput{
		Change:             change(kind, "a.txt", sensitive),
		CredentialIsolated: isolated,
		AllowDelete:        allowDelete,
		BaseHasEntry:       baseHasEntry,
		TargetExists:       targetExists,
		EntryMatchesTarget: matches,
	}
}

func boolPtr(value bool) *bool { return &value }

// **顺序：敏感 → 删除 → 冲突**。
func TestDecideShadowApplyChangeOrder(t *testing.T) {
	// **敏感 + 隔离 → 跳过（即使也有冲突）**
	action := DecideShadowApplyChange(applyInput(
		ShadowChangeAdded, true, true, true, false, true, nil))
	if action != ShadowApplyActionSkipSensitive {
		t.Fatalf("敏感应优先：%q", action)
	}

	// **敏感但不隔离 → 正常走冲突判定**
	action = DecideShadowApplyChange(applyInput(
		ShadowChangeAdded, true, false, true, false, false, nil))
	if action != ShadowApplyActionApply {
		t.Fatalf("不隔离应正常应用：%q", action)
	}

	// **删除 + 不允许 → 跳过**
	action = DecideShadowApplyChange(applyInput(
		ShadowChangeDeleted, false, false, false, true, true, boolPtr(true)))
	if action != ShadowApplyActionSkipDelete {
		t.Fatalf("应跳过删除：%q", action)
	}
}

// **三支冲突判定**。
func TestDecideShadowApplyChangeAdded(t *testing.T) {
	// **目标不存在 → 应用**
	action := DecideShadowApplyChange(applyInput(
		ShadowChangeAdded, false, false, true, false, false, nil))
	if action != ShadowApplyActionApply {
		t.Fatalf("应应用：%q", action)
	}

	// **目标已存在 → 冲突（不管基线）**
	action = DecideShadowApplyChange(applyInput(
		ShadowChangeAdded, false, false, true, true, true, boolPtr(true)))
	if action != ShadowApplyActionConflict {
		t.Fatalf("应冲突：%q", action)
	}
}

func TestDecideShadowApplyChangeModified(t *testing.T) {
	// **基线有记录 + 匹配 → 应用**
	action := DecideShadowApplyChange(applyInput(
		ShadowChangeModified, false, false, true, true, true, boolPtr(true)))
	if action != ShadowApplyActionApply {
		t.Fatalf("应应用：%q", action)
	}

	// **基线无记录 → 冲突**
	action = DecideShadowApplyChange(applyInput(
		ShadowChangeModified, false, false, true, false, true, boolPtr(true)))
	if action != ShadowApplyActionConflict {
		t.Fatalf("基线无记录应冲突：%q", action)
	}

	// **不匹配 → 冲突**
	action = DecideShadowApplyChange(applyInput(
		ShadowChangeModified, false, false, true, true, true, boolPtr(false)))
	if action != ShadowApplyActionConflict {
		t.Fatalf("不匹配应冲突：%q", action)
	}

	// **无法判断 → 冲突**
	action = DecideShadowApplyChange(applyInput(
		ShadowChangeModified, false, false, true, true, true, nil))
	if action != ShadowApplyActionConflict {
		t.Fatalf("无法判断应冲突：%q", action)
	}
}

func TestDecideShadowApplyChangeDeleted(t *testing.T) {
	// **目标不存在 → 应用**（已经删了，正好）
	action := DecideShadowApplyChange(applyInput(
		ShadowChangeDeleted, false, false, true, true, false, nil))
	if action != ShadowApplyActionApply {
		t.Fatalf("已不存在应应用：%q", action)
	}

	// **目标存在 + 匹配 → 应用**
	action = DecideShadowApplyChange(applyInput(
		ShadowChangeDeleted, false, false, true, true, true, boolPtr(true)))
	if action != ShadowApplyActionApply {
		t.Fatalf("匹配应应用：%q", action)
	}

	// **目标存在 + 不匹配 → 冲突**
	action = DecideShadowApplyChange(applyInput(
		ShadowChangeDeleted, false, false, true, true, true, boolPtr(false)))
	if action != ShadowApplyActionConflict {
		t.Fatalf("不匹配应冲突：%q", action)
	}

	// **目标存在 + 基线无记录 → 冲突**
	action = DecideShadowApplyChange(applyInput(
		ShadowChangeDeleted, false, false, true, false, true, boolPtr(true)))
	if action != ShadowApplyActionConflict {
		t.Fatalf("基线无记录应冲突：%q", action)
	}
}

// ---------- 分批 ----------

// **四组分开**。
func TestPartitionShadowChanges(t *testing.T) {
	inputs := []ShadowApplyInput{
		// 敏感
		applyInput(ShadowChangeAdded, true, true, true, false, false, nil),
		// 删除被禁
		applyInput(ShadowChangeDeleted, false, false, false, true, true, boolPtr(true)),
		// 冲突
		applyInput(ShadowChangeAdded, false, false, true, false, true, nil),
		// 可应用
		applyInput(ShadowChangeModified, false, false, true, true, true, boolPtr(true)),
	}

	result := PartitionShadowChanges(inputs)

	if len(result.SkippedSensitive) != 1 {
		t.Fatalf("敏感数不对：%v", result.SkippedSensitive)
	}
	if len(result.SkippedDelete) != 1 {
		t.Fatalf("删除数不对：%v", result.SkippedDelete)
	}
	if len(result.Conflicts) != 1 {
		t.Fatalf("冲突数不对：%v", result.Conflicts)
	}
}

// **有冲突 → 清空待应用**（全有或全无）。
func TestPartitionShadowChangesAtomic(t *testing.T) {
	inputs := []ShadowApplyInput{
		// 三条可应用
		applyInput(ShadowChangeModified, false, false, true, true, true, boolPtr(true)),
		applyInput(ShadowChangeAdded, false, false, true, false, false, nil),
		applyInput(ShadowChangeModified, false, false, true, true, true, boolPtr(true)),
		// 一条冲突
		applyInput(ShadowChangeAdded, false, false, true, false, true, nil),
	}

	result := PartitionShadowChanges(inputs)

	// **冲突存在**
	if len(result.Conflicts) != 1 {
		t.Fatalf("应有 1 个冲突：%v", result.Conflicts)
	}
	// **待应用被清空**
	if len(result.Applied) != 0 {
		t.Fatalf("有冲突时不该应用任何变更：%v", result.Applied)
	}
}

// **无冲突时保留待应用**。
func TestPartitionShadowChangesNoConflict(t *testing.T) {
	inputs := []ShadowApplyInput{
		applyInput(ShadowChangeAdded, false, false, true, false, false, nil),
		applyInput(ShadowChangeAdded, false, false, true, false, false, nil),
	}

	result := PartitionShadowChanges(inputs)

	if len(result.Applied) != 2 {
		t.Fatalf("应保留 2 条：%v", result.Applied)
	}
}

// 空输入。
func TestPartitionShadowChangesEmpty(t *testing.T) {
	result := PartitionShadowChanges(nil)

	if len(result.Applied) != 0 || len(result.Conflicts) != 0 {
		t.Fatalf("应全空：%+v", result)
	}
}

// ---------- 白名单过滤 ----------

// **归一后比较**。
func TestFilterShadowChangesByPaths(t *testing.T) {
	changes := []ShadowChange{
		change(ShadowChangeModified, "a/b.txt", false),
		change(ShadowChangeModified, "c/d.txt", false),
	}

	// **nil 不过滤**
	if got := FilterShadowChangesByPaths(changes, nil); len(got) != 2 {
		t.Fatalf("nil 应不过滤：%d", len(got))
	}

	// **白名单过滤**
	got := FilterShadowChangesByPaths(changes, []string{"a/b.txt"})
	if len(got) != 1 {
		t.Fatalf("应有 1 条：%v", got)
	}

	// **反斜杠归一后匹配**
	got = FilterShadowChangesByPaths(changes, []string{`a\b.txt`})
	if len(got) != 1 {
		t.Fatalf("反斜杠应匹配：%v", got)
	}

	// **前导斜杠归一后匹配**
	got = FilterShadowChangesByPaths(changes, []string{"/a/b.txt"})
	if len(got) != 1 {
		t.Fatalf("前导斜杠应匹配：%v", got)
	}

	// **空白名单 → 空结果**（不是全部）
	got = FilterShadowChangesByPaths(changes, []string{})
	if len(got) != 0 {
		t.Fatalf("空白名单应得空：%v", got)
	}
}

// ---------- 描述 ----------

func TestDescribeShadowApplyResult(t *testing.T) {
	// 回滚
	desc := DescribeShadowApplyResult(ShadowApplyResult{
		RolledBack: true, Errors: []string{"x"},
	})
	if !strings.Contains(desc, "rolled back") {
		t.Fatalf("应说回滚：%q", desc)
	}

	// 正常
	result := NewShadowApplyResult()
	result.Applied = append(result.Applied, "a.txt")
	desc = DescribeShadowApplyResult(result)
	if !strings.Contains(desc, "1 applied") {
		t.Fatalf("应报应用数：%q", desc)
	}
}

func TestDescribeShadowApplyDecision(t *testing.T) {
	desc := DescribeShadowApplyDecision("a.txt", ShadowApplyActionApply)

	if !strings.Contains(desc, "a.txt") || !strings.Contains(desc, "apply") {
		t.Fatalf("描述不对：%q", desc)
	}
}

// ---------- 端到端 ----------

// 一次干净应用的完整链。
func TestShadowApplyCleanEndToEnd(t *testing.T) {
	root := t.TempDir()

	// 1. **归一与目标解析**
	target, err := ShadowApplyTarget(root, "src/new.go")
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	// 2. **模式计算**
	mode, ok := ShadowApplyMode(0o644, true, false)
	if !ok || mode != 0o644 {
		t.Fatalf("模式不对：%o", mode)
	}

	// 3. **决策**
	decision := DecideShadowApplyChange(ShadowApplyInput{
		Change:             change(ShadowChangeAdded, "src/new.go", false),
		AllowDelete:        true,
		TargetExists:       false,
		EntryMatchesTarget: nil,
	})
	if decision != ShadowApplyActionApply {
		t.Fatalf("应应用：%q", decision)
	}

	// 4. **实际写入**
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("package main"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 5. **确认写入位置正确**
	if _, err := os.Stat(filepath.Join(root, "src", "new.go")); err != nil {
		t.Fatalf("文件应在根内：%v", err)
	}
}

// 一次冲突中止的完整链。
func TestShadowApplyConflictEndToEnd(t *testing.T) {
	// **三条变更：两条可应用，一条冲突**
	inputs := []ShadowApplyInput{
		{
			Change:             change(ShadowChangeModified, "a.txt", false),
			AllowDelete:        true,
			BaseHasEntry:       true,
			TargetExists:       true,
			EntryMatchesTarget: boolPtr(true),
		},
		{
			// **真实文件已被别人改过**
			Change:             change(ShadowChangeModified, "b.txt", false),
			AllowDelete:        true,
			BaseHasEntry:       true,
			TargetExists:       true,
			EntryMatchesTarget: boolPtr(false),
		},
		{
			Change:             change(ShadowChangeAdded, "c.txt", false),
			AllowDelete:        true,
			TargetExists:       false,
			EntryMatchesTarget: nil,
		},
	}

	result := PartitionShadowChanges(inputs)

	// 1. **冲突被找到**
	if len(result.Conflicts) != 1 || result.Conflicts[0] != "b.txt" {
		t.Fatalf("冲突不对：%v", result.Conflicts)
	}

	// 2. **一条都不应用**
	if len(result.Applied) != 0 {
		t.Fatalf("有冲突时不该应用：%v", result.Applied)
	}

	// 3. 描述
	if !strings.Contains(DescribeShadowApplyResult(result), "1 conflict") {
		t.Fatal("描述应说冲突")
	}
}

// 凭据策略切换的完整链。
func TestShadowApplyCredentialEndToEnd(t *testing.T) {
	// **敏感文件 + 隔离策略 → 跳过**
	action := DecideShadowApplyChange(ShadowApplyInput{
		Change:             change(ShadowChangeModified, ".env", true),
		CredentialIsolated: true,
		AllowDelete:        true,
		BaseHasEntry:       true,
		TargetExists:       true,
		EntryMatchesTarget: boolPtr(true),
	})
	if action != ShadowApplyActionSkipSensitive {
		t.Fatalf("应跳过敏感：%q", action)
	}

	// **敏感文件 + 非隔离 → 正常应用**
	action = DecideShadowApplyChange(ShadowApplyInput{
		Change:             change(ShadowChangeModified, ".env", true),
		CredentialIsolated: false,
		AllowDelete:        true,
		BaseHasEntry:       true,
		TargetExists:       true,
		EntryMatchesTarget: boolPtr(true),
	})
	if action != ShadowApplyActionApply {
		t.Fatalf("非隔离应应用：%q", action)
	}

	// **对比 DetectShadowConflicts：敏感文件它一律跳过**
	// （见 shadowreconcile.go——那是预检查，语义不同）
}
