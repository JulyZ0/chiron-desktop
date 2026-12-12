package backends

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// newTempLocal 构造一个以临时目录为根的本地后端。
func newTempLocal(t *testing.T) (*LocalBackend, string) {
	t.Helper()
	root := t.TempDir()
	backend := NewLocalBackend(LocalOptions{
		SafeJoin: func(path string) (string, error) {
			if filepath.IsAbs(path) {
				return filepath.Clean(path), nil
			}
			return filepath.Join(root, path), nil
		},
		Cache: NewTotalLinesCache(),
	})
	return backend, root
}

func TestLocalConstants(t *testing.T) {
	if LocalInternalDir != ".chiron" {
		t.Fatalf("内部目录不对：%q", LocalInternalDir)
	}
	if BinaryPeekBytes != 8*1024 {
		t.Fatalf("探测字节数不对：%d", BinaryPeekBytes)
	}
	if TotalLinesCacheMax != 256 {
		t.Fatalf("缓存上限不对：%d", TotalLinesCacheMax)
	}
	if GrepTruncatedReasonBudget != "budget" {
		t.Fatalf("截断原因不对：%q", GrepTruncatedReasonBudget)
	}
	if LocalDefaultExecuteTimeout != 120 {
		t.Fatalf("默认超时不对：%d", LocalDefaultExecuteTimeout)
	}
}

// ---------- 内部路径 ----------

// **只看相对路径的第一段**。
func TestIsInternalPath(t *testing.T) {
	base := filepath.Join("work")

	// 第一段是 .chiron
	if !IsInternalPath(base, filepath.Join(base, ".chiron", "snap.json")) {
		t.Fatal("应判为内部")
	}
	if !IsInternalPath(base, filepath.Join(base, ".chiron")) {
		t.Fatal("目录自身应判为内部")
	}

	// **`docs/.chiron.md` 不是内部**
	if IsInternalPath(base, filepath.Join(base, "docs", ".chiron.md")) {
		t.Fatal("深层同名不该判为内部")
	}
	// 根自身不是内部
	if IsInternalPath(base, base) {
		t.Fatal("根自身不该判为内部")
	}
	// 不在 base 下
	if IsInternalPath(base, filepath.Join("other", "x")) {
		t.Fatal("外部路径不该判为内部")
	}
}

// ---------- 二进制探测 ----------

// **UTF-16 BOM 不算二进制**。
func TestLooksBinary(t *testing.T) {
	dir := t.TempDir()

	// 纯文本
	textFile := filepath.Join(dir, "a.txt")
	_ = os.WriteFile(textFile, []byte("hello 世界"), 0o644)
	if LooksBinary(textFile) {
		t.Fatal("文本不该判为二进制")
	}

	// 含 NUL
	binFile := filepath.Join(dir, "b.bin")
	_ = os.WriteFile(binFile, []byte{'a', 0x00, 'b'}, 0o644)
	if !LooksBinary(binFile) {
		t.Fatal("含 NUL 应判为二进制")
	}

	// **UTF-16 LE BOM**
	utf16LE := filepath.Join(dir, "c.txt")
	_ = os.WriteFile(utf16LE, []byte{0xff, 0xfe, 'h', 0x00, 'i', 0x00}, 0o644)
	if LooksBinary(utf16LE) {
		t.Fatal("UTF-16 LE 不该判为二进制")
	}

	// **UTF-16 BE BOM**
	utf16BE := filepath.Join(dir, "d.txt")
	_ = os.WriteFile(utf16BE, []byte{0xfe, 0xff, 0x00, 'h', 0x00, 'i'}, 0o644)
	if LooksBinary(utf16BE) {
		t.Fatal("UTF-16 BE 不该判为二进制")
	}
}

// 读不到按文本对待。
func TestLooksBinaryMissing(t *testing.T) {
	if LooksBinary(filepath.Join(t.TempDir(), "missing.txt")) {
		t.Fatal("读不到不该判为二进制")
	}
}

// NUL 在探测范围之外不算。
func TestLooksBinaryBeyondPeek(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "far.bin")

	data := make([]byte, BinaryPeekBytes+100)
	for i := range data {
		data[i] = 'a'
	}
	// NUL 放在探测范围之后
	data[BinaryPeekBytes+50] = 0x00
	_ = os.WriteFile(target, data, 0o644)

	if LooksBinary(target) {
		t.Fatal("探测范围外不该判为二进制")
	}
}

// ---------- 行尾处理 ----------

func TestStripLineEnding(t *testing.T) {
	cases := map[string]string{
		"abc\n":   "abc",
		"abc\r\n": "abc",
		"abc\r":   "abc",
		"abc":     "abc",
		"abc\n\r": "abc\n",
		"":        "",
		"\n":      "",
	}
	for input, want := range cases {
		if got := StripLineEnding(input); got != want {
			t.Errorf("%q 应是 %q，实际 %q", input, want, got)
		}
	}
}

// ---------- 行数缓存 ----------

// **戳变化即失效**。
func TestTotalLinesCache(t *testing.T) {
	cache := NewTotalLinesCache()

	if _, hit := cache.Lookup("a", 100, 10); hit {
		t.Fatal("空缓存不该命中")
	}

	cache.Remember("a", 100, 10, 5)

	// 戳一致 → 命中
	if total, hit := cache.Lookup("a", 100, 10); !hit || total != 5 {
		t.Fatalf("应命中：%d/%v", total, hit)
	}

	// **mtime 变化 → 失效**
	if _, hit := cache.Lookup("a", 200, 10); hit {
		t.Fatal("mtime 变化应失效")
	}
	// **大小变化 → 失效**
	if _, hit := cache.Lookup("a", 100, 20); hit {
		t.Fatal("大小变化应失效")
	}
}

// **满时整体清空**。
func TestTotalLinesCacheClearOnFull(t *testing.T) {
	cache := NewTotalLinesCache()

	for i := 0; i < TotalLinesCacheMax; i++ {
		cache.Remember(string(rune('a'+i%26))+string(rune('0'+i/26)), 1, 1, i)
	}
	if cache.Size() != TotalLinesCacheMax {
		t.Logf("写入后大小：%d", cache.Size())
	}

	// 再写一条触发清空
	cache.Remember("overflow", 1, 1, 1)

	if cache.Size() != 1 {
		t.Fatalf("应清空后只剩 1 条：%d", cache.Size())
	}
}

// ---------- 读窗口 ----------

func TestReadWindow(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "f.txt")
	_ = os.WriteFile(target, []byte("l1\nl2\nl3\nl4\nl5\n"), 0o644)

	cache := NewTotalLinesCache()

	// 前两行
	page, total, err := ReadWindow(target, 0, 2, cache)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(page) != 2 || page[0] != "l1" || page[1] != "l2" {
		t.Fatalf("内容不对：%v", page)
	}
	if total != 5 {
		t.Fatalf("总行数不对：%d", total)
	}

	// 从第 3 行起
	page, _, _ = ReadWindow(target, 2, 10, cache)
	if len(page) != 3 || page[0] != "l3" {
		t.Fatalf("偏移不对：%v", page)
	}
}

// 空文件。
func TestReadWindowEmpty(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "empty.txt")
	_ = os.WriteFile(target, nil, 0o644)

	page, total, err := ReadWindow(target, 0, 10, NewTotalLinesCache())

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(page) != 0 {
		t.Fatalf("应是空：%v", page)
	}
	if total != 0 {
		t.Fatalf("总行数应是 0：%d", total)
	}
}

// **非法字节替换而不是报错**。
func TestReadWindowInvalidUTF8(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "bad.txt")
	_ = os.WriteFile(target, []byte{'a', 0xff, '\n', 'b', '\n'}, 0o644)

	page, _, err := ReadWindow(target, 0, 10, NewTotalLinesCache())

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(page) != 2 {
		t.Fatalf("应有两行：%v", page)
	}
	// 应含替换字符
	if !strings.ContainsRune(page[0], '\uFFFD') {
		t.Fatalf("应替换非法字节：%q", page[0])
	}
}

// 缺文件返回错误。
func TestReadWindowMissing(t *testing.T) {
	_, _, err := ReadWindow(filepath.Join(t.TempDir(), "nope"), 0, 10, nil)

	if err == nil {
		t.Fatal("应报错")
	}
}

// ---------- grep ----------

func TestGrepSync(t *testing.T) {
	root := t.TempDir()
	_ = os.WriteFile(filepath.Join(root, "a.txt"), []byte("needle here\nother\n"), 0o644)
	_ = os.WriteFile(filepath.Join(root, "b.txt"), []byte("no match\n"), 0o644)

	pattern := regexp.MustCompile("needle")
	result := GrepSync(root, pattern, 100)

	if len(result.Matches) != 1 {
		t.Fatalf("应有 1 条：%v", result.Matches)
	}
	if !strings.Contains(result.Matches[0].Line, "needle") {
		t.Fatalf("内容不对：%q", result.Matches[0].Line)
	}
	if result.Matches[0].LineNumber != 1 {
		t.Fatalf("行号不对：%d", result.Matches[0].LineNumber)
	}
	if result.Truncated {
		t.Fatal("不该截断")
	}
}

// **跳过内部目录**。
func TestGrepSyncSkipsInternal(t *testing.T) {
	root := t.TempDir()
	internal := filepath.Join(root, LocalInternalDir)
	_ = os.MkdirAll(internal, 0o755)
	_ = os.WriteFile(filepath.Join(internal, "snap.json"), []byte("needle\n"), 0o644)
	_ = os.WriteFile(filepath.Join(root, "ok.txt"), []byte("needle\n"), 0o644)

	result := GrepSync(root, regexp.MustCompile("needle"), 100)

	if len(result.Matches) != 1 {
		t.Fatalf("应只 1 条：%v", result.Matches)
	}
	if strings.Contains(result.Matches[0].Path, LocalInternalDir) {
		t.Fatalf("不该含内部路径：%q", result.Matches[0].Path)
	}
}

// **预算耗尽标记截断**。
func TestGrepSyncTruncates(t *testing.T) {
	root := t.TempDir()
	_ = os.WriteFile(filepath.Join(root, "many.txt"), []byte("x\nx\nx\nx\nx\n"), 0o644)

	result := GrepSync(root, regexp.MustCompile("x"), 2)

	if len(result.Matches) != 2 {
		t.Fatalf("应截到 2：%d", len(result.Matches))
	}
	if !result.Truncated {
		t.Fatal("应标记截断")
	}
	if result.Reason != GrepTruncatedReasonBudget {
		t.Fatalf("原因不对：%q", result.Reason)
	}
}

// **某行含 NUL 就停止读该文件**。
func TestGrepSyncStopsAtNul(t *testing.T) {
	root := t.TempDir()
	// 第一行正常，第二行含 NUL，第三行本该匹配
	_ = os.WriteFile(filepath.Join(root, "mixed.txt"),
		[]byte("needle\n\x00binary\nneedle after\n"), 0o644)

	result := GrepSync(root, regexp.MustCompile("needle"), 100)

	// 只应命中第一行
	if len(result.Matches) != 1 {
		t.Fatalf("应只 1 条：%v", result.Matches)
	}
}

// 单文件作为 base。
func TestGrepSyncSingleFile(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "single.txt")
	_ = os.WriteFile(target, []byte("hit\n"), 0o644)

	result := GrepSync(target, regexp.MustCompile("hit"), 100)

	if len(result.Matches) != 1 {
		t.Fatalf("应有 1 条：%v", result.Matches)
	}
}

// 不存在的 base 返回空。
func TestGrepSyncMissing(t *testing.T) {
	result := GrepSync(filepath.Join(t.TempDir(), "nope"), regexp.MustCompile("x"), 100)

	if len(result.Matches) != 0 {
		t.Fatalf("应是空：%v", result.Matches)
	}
	if result.HasError() {
		t.Fatal("不该报错")
	}
}

// ---------- 合并 ----------

// **按路径去重**。
func TestMergeGrepResults(t *testing.T) {
	primary := GrepResult{
		Matches: []GrepMatch{
			{Path: "a.txt", LineNumber: 1, Line: "x"},
			{Path: "a.txt", LineNumber: 2, Line: "y"},
		},
	}
	secondary := GrepResult{
		Matches: []GrepMatch{
			{Path: "a.txt", LineNumber: 1, Line: "x"}, // 重复路径
			{Path: "b.txt", LineNumber: 1, Line: "z"},
		},
	}

	merged := MergeGrepResults(primary, secondary, 100)

	// a.txt 的两条 + b.txt 的一条
	if len(merged.Matches) != 3 {
		t.Fatalf("应有 3 条：%v", merged.Matches)
	}
	// b.txt 应被加入
	found := false
	for _, match := range merged.Matches {
		if match.Path == "b.txt" {
			found = true
		}
	}
	if !found {
		t.Fatal("应含 b.txt")
	}
}

// 合并时超预算标记截断。
func TestMergeGrepResultsBudget(t *testing.T) {
	primary := GrepResult{Matches: []GrepMatch{{Path: "a"}}}
	secondary := GrepResult{Matches: []GrepMatch{{Path: "b"}, {Path: "c"}}}

	merged := MergeGrepResults(primary, secondary, 2)

	if len(merged.Matches) != 2 {
		t.Fatalf("应截到 2：%d", len(merged.Matches))
	}
	if !merged.Truncated {
		t.Fatal("应标记截断")
	}
}

// **主结果的截断状态要保留**。
func TestMergeGrepResultsKeepsPrimaryTruncation(t *testing.T) {
	primary := GrepResult{
		Matches:   []GrepMatch{{Path: "a"}},
		Truncated: true,
		Reason:    "budget",
	}

	merged := MergeGrepResults(primary, GrepResult{}, 100)

	if !merged.Truncated {
		t.Fatal("应保留截断")
	}
	if merged.Reason != "budget" {
		t.Fatalf("应保留原因：%q", merged.Reason)
	}
}

func TestMergeSortedUnique(t *testing.T) {
	merged := MergeSortedUnique(
		[]string{"b", "a"},
		[]string{"c", "a"},
		[]string{"d"},
	)

	want := []string{"a", "b", "c", "d"}
	if len(merged) != len(want) {
		t.Fatalf("数量不对：%v", merged)
	}
	for i, value := range want {
		if merged[i] != value {
			t.Fatalf("第 %d 位应是 %q：%v", i, value, merged)
		}
	}
}

// ---------- 后端操作 ----------

func TestLocalRead(t *testing.T) {
	backend, root := newTempLocal(t)
	_ = os.WriteFile(filepath.Join(root, "f.txt"), []byte("a\nb\nc\n"), 0o644)

	// 读窗口
	result := backend.Read("f.txt", 0, 2)
	if result.HasError() {
		t.Fatalf("不该报错：%q", result.Error)
	}
	if result.Content != "a\nb" {
		t.Fatalf("内容不对：%q", result.Content)
	}
	if result.TotalLines != 3 {
		t.Fatalf("总行数不对：%d", result.TotalLines)
	}
	if !result.Truncated {
		t.Fatal("应标记截断")
	}

	// **limit<=0 读全部**
	result = backend.Read("f.txt", 0, 0)
	if result.Content != "a\nb\nc\n" {
		t.Fatalf("应读全部：%q", result.Content)
	}
	if result.Truncated {
		t.Fatal("读全部不该截断")
	}
}

// 缺文件。
func TestLocalReadMissing(t *testing.T) {
	backend, _ := newTempLocal(t)

	result := backend.Read("nope.txt", 0, 10)

	if !result.HasError() {
		t.Fatal("应报错")
	}
	if !strings.Contains(result.Error, "file not found") {
		t.Fatalf("错误不对：%q", result.Error)
	}
}

// **二进制要明确报错**。
func TestLocalReadBinary(t *testing.T) {
	backend, root := newTempLocal(t)
	_ = os.WriteFile(filepath.Join(root, "b.bin"), []byte{'a', 0x00, 'b'}, 0o644)

	result := backend.Read("b.bin", 0, 10)

	if !result.HasError() {
		t.Fatal("应报错")
	}
	if !strings.Contains(result.Error, "binary") {
		t.Fatalf("应说明二进制：%q", result.Error)
	}
}

// **读全部时不查二进制**。
func TestLocalReadAllSkipsBinaryCheck(t *testing.T) {
	backend, root := newTempLocal(t)
	_ = os.WriteFile(filepath.Join(root, "b.bin"), []byte{'a', 0x00, 'b'}, 0o644)

	result := backend.Read("b.bin", 0, 0)

	if result.HasError() {
		t.Fatalf("读全部不该报错：%q", result.Error)
	}
}

func TestLocalWriteAndEdit(t *testing.T) {
	backend, root := newTempLocal(t)

	// 写
	writeResult := backend.Write("sub/f.txt", "hello world")
	if writeResult.HasError() {
		t.Fatalf("写失败：%q", writeResult.Error)
	}
	if writeResult.BytesWritten != len("hello world") {
		t.Fatalf("字节数不对：%d", writeResult.BytesWritten)
	}

	// **自动建目录**
	if _, err := os.Stat(filepath.Join(root, "sub", "f.txt")); err != nil {
		t.Fatalf("应已创建：%v", err)
	}

	// 编辑
	editResult := backend.Edit("sub/f.txt", "world", "there")
	if editResult.HasError() {
		t.Fatalf("编辑失败：%q", editResult.Error)
	}
	if editResult.Occurrences != 1 {
		t.Fatalf("次数不对：%d", editResult.Occurrences)
	}

	content, _ := os.ReadFile(filepath.Join(root, "sub", "f.txt"))
	if string(content) != "hello there" {
		t.Fatalf("内容不对：%q", content)
	}
}

// 编辑找不到原文要报错。
func TestLocalEditNotFound(t *testing.T) {
	backend, root := newTempLocal(t)
	_ = os.WriteFile(filepath.Join(root, "f.txt"), []byte("abc"), 0o644)

	result := backend.Edit("f.txt", "xyz", "123")

	if !result.HasError() {
		t.Fatal("应报错")
	}
	if !strings.Contains(result.Error, "old text not found") {
		t.Fatalf("错误不对：%q", result.Error)
	}
}

// **重复替换全部命中**。
func TestLocalEditAllOccurrences(t *testing.T) {
	backend, root := newTempLocal(t)
	_ = os.WriteFile(filepath.Join(root, "f.txt"), []byte("a a a"), 0o644)

	result := backend.Edit("f.txt", "a", "b")

	if result.Occurrences != 3 {
		t.Fatalf("应是 3 次：%d", result.Occurrences)
	}
	content, _ := os.ReadFile(filepath.Join(root, "f.txt"))
	if string(content) != "b b b" {
		t.Fatalf("内容不对：%q", content)
	}
}

func TestLocalAppend(t *testing.T) {
	backend, root := newTempLocal(t)

	backend.Append("f.txt", "first")
	backend.Append("f.txt", "second")

	content, _ := os.ReadFile(filepath.Join(root, "f.txt"))
	if string(content) != "firstsecond" {
		t.Fatalf("追加不对：%q", content)
	}
}

// **不存在不算错误**（幂等）。
func TestLocalDeleteMissing(t *testing.T) {
	backend, _ := newTempLocal(t)

	result := backend.Delete("nope.txt")

	if result.HasError() {
		t.Fatalf("不该报错：%q", result.Error)
	}
	if result.Deleted {
		t.Fatal("应是 false")
	}
}

// **目录要报错**。
func TestLocalDeleteDirectory(t *testing.T) {
	backend, root := newTempLocal(t)
	_ = os.MkdirAll(filepath.Join(root, "adir"), 0o755)

	result := backend.Delete("adir")

	if !result.HasError() {
		t.Fatal("应报错")
	}
	if !strings.Contains(result.Error, "directory") {
		t.Fatalf("应说明是目录：%q", result.Error)
	}
}

func TestLocalDeleteFile(t *testing.T) {
	backend, root := newTempLocal(t)
	_ = os.WriteFile(filepath.Join(root, "f.txt"), []byte("x"), 0o644)

	result := backend.Delete("f.txt")

	if result.HasError() {
		t.Fatalf("不该报错：%q", result.Error)
	}
	if !result.Deleted {
		t.Fatal("应是 true")
	}
	if _, err := os.Stat(filepath.Join(root, "f.txt")); err == nil {
		t.Fatal("应已删除")
	}
}

func TestLocalLs(t *testing.T) {
	backend, root := newTempLocal(t)
	_ = os.WriteFile(filepath.Join(root, "a.txt"), []byte("x"), 0o644)
	_ = os.WriteFile(filepath.Join(root, "b.txt"), []byte("y"), 0o644)

	result := backend.Ls(".")

	if result.HasError() {
		t.Fatalf("不该报错：%q", result.Error)
	}
	if len(result.Entries) != 2 {
		t.Fatalf("应有两项：%v", result.Entries)
	}
	// 应排序
	if !strings.HasSuffix(result.Entries[0], "a.txt") {
		t.Fatalf("应排序：%v", result.Entries)
	}
}

// **文件返回单条**。
func TestLocalLsFile(t *testing.T) {
	backend, root := newTempLocal(t)
	_ = os.WriteFile(filepath.Join(root, "f.txt"), []byte("x"), 0o644)

	result := backend.Ls("f.txt")

	if len(result.Entries) != 1 {
		t.Fatalf("应是单条：%v", result.Entries)
	}
}

func TestLocalLsMissing(t *testing.T) {
	backend, _ := newTempLocal(t)

	result := backend.Ls("nope")

	if !result.HasError() {
		t.Fatal("应报错")
	}
}

func TestLocalGlob(t *testing.T) {
	backend, root := newTempLocal(t)
	_ = os.WriteFile(filepath.Join(root, "a.go"), []byte("x"), 0o644)
	_ = os.WriteFile(filepath.Join(root, "b.go"), []byte("y"), 0o644)
	_ = os.WriteFile(filepath.Join(root, "c.txt"), []byte("z"), 0o644)

	result := backend.Glob("*.go", ".")

	if result.HasError() {
		t.Fatalf("不该报错：%q", result.Error)
	}
	if len(result.Paths) != 2 {
		t.Fatalf("应有 2 个：%v", result.Paths)
	}
}

func TestLocalGrep(t *testing.T) {
	backend, root := newTempLocal(t)
	_ = os.WriteFile(filepath.Join(root, "a.txt"), []byte("needle\n"), 0o644)

	result := backend.Grep("needle", ".", 100)

	if result.HasError() {
		t.Fatalf("不该报错：%q", result.Error)
	}
	if len(result.Matches) != 1 {
		t.Fatalf("应有 1 条：%v", result.Matches)
	}
}

// **非法正则要报错**。
func TestLocalGrepInvalidPattern(t *testing.T) {
	backend, _ := newTempLocal(t)

	result := backend.Grep("[invalid", ".", 100)

	if !result.HasError() {
		t.Fatal("应报错")
	}
	if !strings.Contains(result.Error, "invalid pattern") {
		t.Fatalf("错误不对：%q", result.Error)
	}
}

// ---------- 执行 ----------

func TestLocalExecute(t *testing.T) {
	backend, _ := newTempLocal(t)

	// 未配置执行器
	result := backend.Execute("ls", 0)
	if !result.HasError() {
		t.Fatal("应报错")
	}
	if !strings.Contains(result.Error, "not configured") {
		t.Fatalf("错误不对：%q", result.Error)
	}

	// 安装执行器
	var capturedTimeout int
	SetLocalExecutor(func(command string, timeoutSeconds int) ExecuteResult {
		capturedTimeout = timeoutSeconds
		return ExecuteResult{Output: "ok", HasExitCode: true, ExitCode: 0}
	})
	defer SetLocalExecutor(nil)

	// **非正超时用默认 120**
	result = backend.Execute("ls", 0)
	if result.HasError() {
		t.Fatalf("不该报错：%q", result.Error)
	}
	if capturedTimeout != LocalDefaultExecuteTimeout {
		t.Fatalf("应用默认超时：%d", capturedTimeout)
	}

	// 显式超时
	backend.Execute("ls", 30)
	if capturedTimeout != 30 {
		t.Fatalf("应用显式超时：%d", capturedTimeout)
	}
}

func TestLocalSupportsExecution(t *testing.T) {
	backend, _ := newTempLocal(t)

	if !backend.SupportsExecution() {
		t.Fatal("本地后端应支持执行")
	}
}

// ---------- 影子合并 ----------

// **ls 合并主根与影子根**。
func TestLocalLsMergesShadow(t *testing.T) {
	mainRoot := t.TempDir()
	shadowRoot := t.TempDir()

	_ = os.WriteFile(filepath.Join(mainRoot, "real.txt"), []byte("x"), 0o644)
	_ = os.WriteFile(filepath.Join(shadowRoot, "shadow.txt"), []byte("y"), 0o644)

	backend := NewLocalBackend(LocalOptions{
		SafeJoin: func(path string) (string, error) {
			return filepath.Join(mainRoot, path), nil
		},
		ReadRoots: func() (string, string) { return mainRoot, shadowRoot },
		Cache:     NewTotalLinesCache(),
	})

	result := backend.Ls(".")

	if result.HasError() {
		t.Fatalf("不该报错：%q", result.Error)
	}
	// **两边都在**
	joined := strings.Join(result.Entries, ",")
	if !strings.Contains(joined, "real.txt") {
		t.Fatalf("应含主根文件：%v", result.Entries)
	}
	if !strings.Contains(joined, "shadow.txt") {
		t.Fatalf("应含影子文件：%v", result.Entries)
	}
}

// grep 合并两处结果。
func TestLocalGrepMergesShadow(t *testing.T) {
	mainRoot := t.TempDir()
	shadowRoot := t.TempDir()

	_ = os.WriteFile(filepath.Join(mainRoot, "a.txt"), []byte("needle\n"), 0o644)
	_ = os.MkdirAll(filepath.Join(shadowRoot), 0o755)
	_ = os.WriteFile(filepath.Join(shadowRoot, "b.txt"), []byte("needle\n"), 0o644)

	backend := NewLocalBackend(LocalOptions{
		SafeJoin: func(path string) (string, error) {
			return filepath.Join(mainRoot, path), nil
		},
		ReadRoots: func() (string, string) { return mainRoot, shadowRoot },
		Cache:     NewTotalLinesCache(),
	})

	result := backend.Grep("needle", ".", 100)

	if result.HasError() {
		t.Fatalf("不该报错：%q", result.Error)
	}
	// **两处都有命中**
	if len(result.Matches) < 2 {
		t.Fatalf("应合并两处：%v", result.Matches)
	}
}

// ---------- 端到端 ----------

// 完整读写链路。
func TestLocalEndToEnd(t *testing.T) {
	backend, _ := newTempLocal(t)

	// 1. 写入
	backend.Write("notes/todo.md", "# 标题\n第一条\n第二条\n")

	// 2. 读取
	read := backend.Read("notes/todo.md", 0, 2)
	if read.HasError() {
		t.Fatalf("读失败：%q", read.Error)
	}
	if read.Content != "# 标题\n第一条" {
		t.Fatalf("内容不对：%q", read.Content)
	}

	// 3. 编辑
	edit := backend.Edit("notes/todo.md", "第一条", "改过的")
	if edit.Occurrences != 1 {
		t.Fatalf("编辑次数不对：%d", edit.Occurrences)
	}

	// 4. 追加
	backend.Append("notes/todo.md", "追加行\n")

	// 5. 读全部验证
	all := backend.Read("notes/todo.md", 0, 0)
	if !strings.Contains(all.Content, "改过的") {
		t.Fatalf("应含编辑结果：%q", all.Content)
	}
	if !strings.Contains(all.Content, "追加行") {
		t.Fatalf("应含追加结果：%q", all.Content)
	}

	// 6. 统计
	stat := backend.Stat("notes/todo.md")
	if stat == nil || !stat.IsFile {
		t.Fatalf("stat 不对：%+v", stat)
	}

	// 7. 删除
	if !backend.Delete("notes/todo.md").Deleted {
		t.Fatal("应删除")
	}
	// 8. 再删不报错
	if backend.Delete("notes/todo.md").HasError() {
		t.Fatal("重复删除不该报错")
	}
}

// 后端满足协议。
func TestLocalSatisfiesProtocol(t *testing.T) {
	backend, _ := newTempLocal(t)

	var _ Backend = backend
	var _ AppendingBackend = backend
	var _ ExecutingBackend = backend

	// 通过类型断言也能查出来
	if _, ok := AsAppender(backend); !ok {
		t.Fatal("应可追加")
	}
	if _, ok := AsExecutor(backend); !ok {
		t.Fatal("应可执行")
	}
}
