package tools

import (
	"strconv"
	"strings"
	"testing"
)

// ---------- 行切分 ----------

// **保留行尾换行符**。
func TestSplitKeepEnds(t *testing.T) {
	lines := SplitKeepEnds("a\nb\nc\n")

	if len(lines) != 3 {
		t.Fatalf("应有 3 行：%d", len(lines))
	}
	if lines[0] != "a\n" || lines[2] != "c\n" {
		t.Fatalf("应保留换行：%v", lines)
	}

	// 末尾没有换行
	lines = SplitKeepEnds("a\nb")
	if len(lines) != 2 {
		t.Fatalf("应有 2 行：%d", len(lines))
	}
	if lines[1] != "b" {
		t.Fatalf("最后一行不该有换行：%q", lines[1])
	}

	// 空文本
	if lines := SplitKeepEnds(""); lines != nil {
		t.Fatalf("空文本应返回 nil：%v", lines)
	}

	// CRLF
	lines = SplitKeepEnds("a\r\nb\r\n")
	if lines[0] != "a\r\n" {
		t.Fatalf("应保留 CRLF：%q", lines[0])
	}
}

// ---------- 字符串替换 ----------

func TestApplyOldStringEdit(t *testing.T) {
	modified, errMsg := ApplyOldStringEdit("hello world", "world", "there")

	if errMsg != "" {
		t.Fatalf("不该报错：%q", errMsg)
	}
	if modified != "hello there" {
		t.Fatalf("结果不对：%q", modified)
	}
}

// **0 次命中 → 找不到**。
func TestApplyOldStringEditNotFound(t *testing.T) {
	_, errMsg := ApplyOldStringEdit("hello", "xyz", "abc")

	if errMsg != ErrOldStringNotFound {
		t.Fatalf("应是找不到：%q", errMsg)
	}
}

// **多次命中 → 要求唯一**。这是防误改的核心。
func TestApplyOldStringEditNotUnique(t *testing.T) {
	original := "return nil\nx\nreturn nil\ny\nreturn nil"

	_, errMsg := ApplyOldStringEdit(original, "return nil", "return err")

	if errMsg == "" {
		t.Fatal("应报错")
	}
	if !strings.Contains(errMsg, "3 times") {
		t.Fatalf("应说明次数：%q", errMsg)
	}
	if !strings.Contains(errMsg, "must be unique") {
		t.Fatalf("应说明要求：%q", errMsg)
	}
}

// 空 new_string 是合法的删除。
func TestApplyOldStringEditDelete(t *testing.T) {
	modified, errMsg := ApplyOldStringEdit("a XX b", " XX", "")

	if errMsg != "" {
		t.Fatalf("不该报错：%q", errMsg)
	}
	if modified != "a b" {
		t.Fatalf("结果不对：%q", modified)
	}
}

// ---------- 行范围替换 ----------

func TestApplyLineRangeEdit(t *testing.T) {
	original := "line1\nline2\nline3\nline4\n"

	// 替换第 2-3 行
	modified, errMsg := ApplyLineRangeEdit(original, 2, 3, "new2\nnew3\n")

	if errMsg != "" {
		t.Fatalf("不该报错：%q", errMsg)
	}
	if modified != "line1\nnew2\nnew3\nline4\n" {
		t.Fatalf("结果不对：%q", modified)
	}
}

// **end_line 超过总行数时夹到总行数**（不报错）。
func TestApplyLineRangeEditClampsEnd(t *testing.T) {
	original := "a\nb\nc\n"

	modified, errMsg := ApplyLineRangeEdit(original, 2, 100, "X\n")

	if errMsg != "" {
		t.Fatalf("不该报错：%q", errMsg)
	}
	if modified != "a\nX\n" {
		t.Fatalf("结果不对：%q", modified)
	}
}

// **start_line > total 要报错**。
func TestApplyLineRangeEditInvalidStart(t *testing.T) {
	original := "a\nb\n"

	for _, c := range []struct {
		start, end int
	}{
		{10, 20}, // 超出
		{0, 1},   // 小于 1
		{2, 1},   // end < start
	} {
		_, errMsg := ApplyLineRangeEdit(original, c.start, c.end, "x\n")
		if errMsg == "" {
			t.Errorf("(%d,%d) 应报错", c.start, c.end)
		}
		if !strings.Contains(errMsg, "invalid range") {
			t.Errorf("应说明范围非法：%q", errMsg)
		}
	}
}

// **new_content 缺尾换行时自动补**。
func TestApplyLineRangeEditAddsNewline(t *testing.T) {
	original := "a\nb\nc\n"

	// 不给尾换行
	modified, errMsg := ApplyLineRangeEdit(original, 2, 2, "X")

	if errMsg != "" {
		t.Fatalf("不该报错：%q", errMsg)
	}
	// 应补上换行，不与 c 粘连
	if modified != "a\nX\nc\n" {
		t.Fatalf("应补换行：%q", modified)
	}
	if strings.Contains(modified, "Xc") {
		t.Fatalf("不该粘连：%q", modified)
	}
}

// 空 new_content 是合法删除。
func TestApplyLineRangeEditDelete(t *testing.T) {
	original := "a\nb\nc\n"

	modified, errMsg := ApplyLineRangeEdit(original, 2, 2, "")

	if errMsg != "" {
		t.Fatalf("不该报错：%q", errMsg)
	}
	if modified != "a\nc\n" {
		t.Fatalf("结果不对：%q", modified)
	}
}

// 替换到文件末尾。
func TestApplyLineRangeEditToEnd(t *testing.T) {
	original := "a\nb\nc\n"

	modified, errMsg := ApplyLineRangeEdit(original, 2, 3, "b2\nc2\n")

	if errMsg != "" {
		t.Fatalf("不该报错：%q", errMsg)
	}
	if modified != "a\nb2\nc2\n" {
		t.Fatalf("结果不对：%q", modified)
	}
}

// ---------- 模式检测 ----------

// **old_string 优先**：两种都给了时按字符串替换走。
func TestDetectEditMode(t *testing.T) {
	oldStr := "x"
	start, end := 1, 2

	// 只有字符串
	if mode := DetectEditMode(&oldStr, nil, nil); mode != EditModeString {
		t.Fatalf("应是字符串模式：%q", mode)
	}

	// 只有行范围
	if mode := DetectEditMode(nil, &start, &end); mode != EditModeLines {
		t.Fatalf("应是行模式：%q", mode)
	}

	// **两个都有 → 字符串优先**
	if mode := DetectEditMode(&oldStr, &start, &end); mode != EditModeString {
		t.Fatalf("应优先字符串：%q", mode)
	}

	// 都没有
	if mode := DetectEditMode(nil, nil, nil); mode != EditModeNone {
		t.Fatalf("应是 none：%q", mode)
	}

	// 只有 start 没有 end
	if mode := DetectEditMode(nil, &start, nil); mode != EditModeNone {
		t.Fatalf("缺 end 应是 none：%q", mode)
	}
}

func TestResolveEdit(t *testing.T) {
	original := "hello"
	oldStr := "hello"
	newStr := "world"

	modified, errMsg := ResolveEdit(original, EditRequest{
		OldString: &oldStr,
		NewString: &newStr,
	})
	if errMsg != "" {
		t.Fatalf("不该报错：%q", errMsg)
	}
	if modified != "world" {
		t.Fatalf("结果不对：%q", modified)
	}
}

// 字符串模式缺 new_string。
func TestResolveEditMissingNewString(t *testing.T) {
	original := "hello"
	oldStr := "hello"

	_, errMsg := ResolveEdit(original, EditRequest{OldString: &oldStr})

	if errMsg != ErrOldStringNeedsNew {
		t.Fatalf("应是缺 new_string：%q", errMsg)
	}
}

// 行模式缺 new_content。
func TestResolveEditMissingNewContent(t *testing.T) {
	original := "a\nb\n"
	start, end := 1, 1

	_, errMsg := ResolveEdit(original, EditRequest{StartLine: &start, EndLine: &end})

	if errMsg != ErrNewContentRequired {
		t.Fatalf("应是缺 new_content：%q", errMsg)
	}
}

// 两种都没给。
func TestResolveEditNoMode(t *testing.T) {
	_, errMsg := ResolveEdit("x", EditRequest{})

	if errMsg != ErrEditModeRequired {
		t.Fatalf("应是缺模式：%q", errMsg)
	}
}

// ---------- unified diff ----------

func TestUnifiedDiff(t *testing.T) {
	original := "line1\nline2\nline3\n"
	modified := "line1\nCHANGED\nline3\n"

	diff := UnifiedDiff(original, modified, "a.txt", 3)

	if !strings.HasPrefix(diff, "--- a/a.txt\n") {
		t.Fatalf("应含旧文件头：%q", diff)
	}
	if !strings.Contains(diff, "+++ b/a.txt\n") {
		t.Fatalf("应含新文件头：%q", diff)
	}
	if !strings.Contains(diff, "-line2\n") {
		t.Fatalf("应含删除行：%q", diff)
	}
	if !strings.Contains(diff, "+CHANGED\n") {
		t.Fatalf("应含新增行：%q", diff)
	}
	// 应含上下文
	if !strings.Contains(diff, " line1\n") {
		t.Fatalf("应含上下文：%q", diff)
	}
	// 应含 hunk 头
	if !strings.Contains(diff, "@@ ") {
		t.Fatalf("应含 hunk 头：%q", diff)
	}
}

// 无差异返回空串。
func TestUnifiedDiffNoChange(t *testing.T) {
	text := "same\nlines\n"

	if diff := UnifiedDiff(text, text, "a.txt", 3); diff != "" {
		t.Fatalf("无差异应返回空：%q", diff)
	}
}

// 纯新增。
func TestUnifiedDiffPureAdd(t *testing.T) {
	diff := UnifiedDiff("a\n", "a\nb\n", "a.txt", 3)

	if !strings.Contains(diff, "+b\n") {
		t.Fatalf("应含新增：%q", diff)
	}
}

// 纯删除。
func TestUnifiedDiffPureDelete(t *testing.T) {
	diff := UnifiedDiff("a\nb\n", "a\n", "a.txt", 3)

	if !strings.Contains(diff, "-b\n") {
		t.Fatalf("应含删除：%q", diff)
	}
}

// 空文件到有内容。
func TestUnifiedDiffFromEmpty(t *testing.T) {
	diff := UnifiedDiff("", "new\n", "a.txt", 3)

	if !strings.Contains(diff, "+new\n") {
		t.Fatalf("应含新增：%q", diff)
	}
}

// **大文件退化成整块替换**。
func TestUnifiedDiffLargeFile(t *testing.T) {
	// 超过 MaxDiffLines
	var builder strings.Builder
	for i := 0; i < MaxDiffLines+100; i++ {
		builder.WriteString("line\n")
	}
	original := builder.String()
	modified := original + "extra\n"

	diff := UnifiedDiff(original, modified, "big.txt", 3)

	// 应仍有 diff 输出（退化成整体）
	if diff == "" {
		t.Fatal("应输出 diff")
	}
	if !strings.Contains(diff, "+extra\n") {
		t.Fatalf("应含新增：%q", diff[:200])
	}
}

// 多处改动应分成多个 hunk 或一个大的。
func TestUnifiedDiffMultipleChanges(t *testing.T) {
	var builder strings.Builder
	for i := 0; i < 20; i++ {
		builder.WriteString("line" + strconv.Itoa(i) + "\n")
	}
	original := builder.String()
	modified := strings.Replace(original, "line2\n", "CHANGED2\n", 1)
	modified = strings.Replace(modified, "line18\n", "CHANGED18\n", 1)

	diff := UnifiedDiff(original, modified, "a.txt", 3)

	if !strings.Contains(diff, "+CHANGED2\n") || !strings.Contains(diff, "+CHANGED18\n") {
		t.Fatalf("应含两处改动：%q", diff)
	}
}

func TestFormatRange(t *testing.T) {
	// 单行只写行号
	if got := formatRange(5, 1); got != "5" {
		t.Fatalf("单行格式不对：%q", got)
	}
	// 多行写 start,count
	if got := formatRange(5, 3); got != "5,3" {
		t.Fatalf("多行格式不对：%q", got)
	}
	// 零行
	if got := formatRange(5, 0); got != "5,0" {
		t.Fatalf("零行格式不对：%q", got)
	}
}

// ---------- 目录列表 ----------

// **空路径用 "."**。
func TestBuildListDirResult(t *testing.T) {
	result := BuildListDirResult("", []any{"a", "b"})

	if result.Path != "." {
		t.Fatalf("空路径应用 .：%q", result.Path)
	}
	if result.Count != 2 {
		t.Fatalf("count 不对：%d", result.Count)
	}

	dict := result.Dict()
	if dict["path"] != "." {
		t.Fatalf("字典路径不对：%v", dict)
	}
}

func TestBuildListDirResultNilEntries(t *testing.T) {
	result := BuildListDirResult("src", nil)

	if result.Entries == nil {
		t.Fatal("entries 不该是 nil")
	}
	if result.Count != 0 {
		t.Fatalf("应是 0：%d", result.Count)
	}
}

func TestBuildListDirError(t *testing.T) {
	result := BuildListDirError(ErrGlobEscapesSandbox)

	dict := result.Dict()
	if dict["error"] != ErrGlobEscapesSandbox {
		t.Fatalf("错误不对：%v", dict)
	}
	if dict["count"] != 0 {
		t.Fatalf("count 应是 0：%v", dict)
	}
}

// ---------- 删除 ----------

// **没删到也算成功**：幂等语义。
func TestBuildDeleteFileResult(t *testing.T) {
	// 删掉了
	result := BuildDeleteFileResult("/abs/a.txt", true, "undo-1")

	if result.Message != DeleteMessageDeleted {
		t.Fatalf("消息不对：%q", result.Message)
	}
	dict := result.Dict()
	if dict["deleted"] != true {
		t.Fatalf("deleted 不对：%v", dict)
	}
	if dict["undo"] != "undo-1" {
		t.Fatalf("undo 不对：%v", dict)
	}

	// 本来就不存在
	result = BuildDeleteFileResult("/abs/a.txt", false, "")
	if result.Message != DeleteMessageNotExist {
		t.Fatalf("消息不对：%q", result.Message)
	}
	// 没有 undo 时不该出现该键
	if _, exists := result.Dict()["undo"]; exists {
		t.Fatal("不该有 undo")
	}
}

// **凭据拒绝要带错误码**。
func TestBuildCredentialDenial(t *testing.T) {
	result := BuildCredentialDenial("cannot write to .env: credential file")

	dict := result.Dict()

	if dict["error"] == nil {
		t.Fatal("应有错误")
	}
	if dict["error_code"] != ErrCredentialWriteDenied {
		t.Fatalf("错误码不对：%v", dict)
	}
	if dict["deleted"] != false {
		t.Fatalf("deleted 应是 false：%v", dict)
	}
}

func TestBuildDeleteFileError(t *testing.T) {
	result := BuildDeleteFileError("删除失败")

	dict := result.Dict()
	if dict["error"] != "删除失败" {
		t.Fatalf("错误不对：%v", dict)
	}
	// 普通错误不该有错误码
	if _, exists := dict["error_code"]; exists {
		t.Fatalf("不该有错误码：%v", dict)
	}
}

// ---------- 编辑结果 ----------

func TestEditResultDict(t *testing.T) {
	result := EditResult{
		Path: "/abs/a.txt",
		Diff: "--- a/a.txt\n+++ b/a.txt\n",
	}

	dict := result.Dict()
	if dict["success"] != true {
		t.Fatalf("success 不对：%v", dict)
	}
	if dict["diff"] == nil {
		t.Fatalf("应有 diff：%v", dict)
	}
	// 无 undo 警告时不该有该键
	if _, exists := dict["undo_warning"]; exists {
		t.Fatalf("不该有 undo_warning：%v", dict)
	}

	// 有警告
	withWarning := EditResult{Path: "a", UndoWarning: "快照失败"}
	if withWarning.Dict()["undo_warning"] != "快照失败" {
		t.Fatal("应有警告")
	}
}

// ---------- 端到端 ----------

// 完整编辑链路：字符串替换 → 生成 diff。
func TestEditFileEndToEnd(t *testing.T) {
	original := "def foo():\n    return 1\n\ndef bar():\n    return 2\n"

	oldStr := "return 1"
	newStr := "return 42"

	// 1. 替换
	modified, errMsg := ResolveEdit(original, EditRequest{
		OldString: &oldStr,
		NewString: &newStr,
	})
	if errMsg != "" {
		t.Fatalf("编辑失败：%q", errMsg)
	}

	// 2. 生成 diff
	diff := UnifiedDiff(original, modified, "main.py", 3)

	if !strings.Contains(diff, "-    return 1\n") {
		t.Fatalf("应含删除：%q", diff)
	}
	if !strings.Contains(diff, "+    return 42\n") {
		t.Fatalf("应含新增：%q", diff)
	}
	// 上下文应包含函数定义
	if !strings.Contains(diff, " def foo():\n") {
		t.Fatalf("应含上下文：%q", diff)
	}

	// 3. 构造结果
	result := EditResult{Path: "/abs/main.py", Diff: diff}
	if result.Dict()["success"] != true {
		t.Fatal("应成功")
	}
}

// 行范围编辑的完整链路。
func TestEditFileLineRangeEndToEnd(t *testing.T) {
	original := "line1\nline2\nline3\nline4\nline5\n"

	start, end := 2, 4
	newContent := "replaced2\nreplaced3\nreplaced4\n"

	modified, errMsg := ResolveEdit(original, EditRequest{
		StartLine:  &start,
		EndLine:    &end,
		NewContent: &newContent,
	})
	if errMsg != "" {
		t.Fatalf("编辑失败：%q", errMsg)
	}

	expected := "line1\nreplaced2\nreplaced3\nreplaced4\nline5\n"
	if modified != expected {
		t.Fatalf("结果不对：\n得到 %q\n期望 %q", modified, expected)
	}

	diff := UnifiedDiff(original, modified, "f.txt", 1)
	if !strings.Contains(diff, "+replaced2\n") {
		t.Fatalf("应含新增：%q", diff)
	}
}
