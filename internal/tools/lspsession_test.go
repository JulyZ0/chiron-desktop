package tools

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLspSessionConstants(t *testing.T) {
	// 与 session.py:18-22 一致
	if LSPInitializeTimeout != 30.0 {
		t.Fatalf("握手超时应为 30.0，实际 %v", LSPInitializeTimeout)
	}
	if LSPDefaultDiagnosticsWait != 5.0 {
		t.Fatalf("诊断等待应为 5.0，实际 %v", LSPDefaultDiagnosticsWait)
	}
	if LSPStderrTailLines != 20 {
		t.Fatalf("stderr 行数应为 20，实际 %d", LSPStderrTailLines)
	}
}

// ---------- URI 转换 ----------

// **必须先绝对化**：LSP 的 rootUri 不能是相对路径。
func TestPathToURI(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.py")

	uri := PathToURI(path)

	if !strings.HasPrefix(uri, "file://") {
		t.Fatalf("应是 file URI：%q", uri)
	}
	// 不该有反斜杠
	if strings.Contains(uri, `\`) {
		t.Fatalf("不该含反斜杠：%q", uri)
	}
	// 应含文件名
	if !strings.Contains(uri, "a.py") {
		t.Fatalf("应含文件名：%q", uri)
	}
}

// Windows 盘符前要有额外的斜杠。
func TestPathToURIWindowsDrive(t *testing.T) {
	uri := PathToURI(`C:\Users\test\a.py`)

	// 应是 file:///C:/... 形态
	if !strings.HasPrefix(uri, "file:///") {
		t.Fatalf("Windows 盘符路径应是 file:///：%q", uri)
	}
	if !strings.Contains(uri, "C:/") {
		t.Fatalf("应含盘符：%q", uri)
	}
}

// POSIX 绝对路径。
//
// 注意：`/home/user/a.py` 在 Windows 上不是绝对路径，
// filepath.Abs 会把它变成 `D:\\home\\user\\a.py`。
// 所以这里只验证两件下面都成立的事：
// 前缀是 file://、没有反斜杠。
func TestPathToURIPosix(t *testing.T) {
	uri := PathToURI("/home/user/a.py")

	if !strings.HasPrefix(uri, "file://") {
		t.Fatalf("URI 应以 file:// 开头：%q", uri)
	}
	if strings.Contains(uri, `\`) {
		t.Fatalf("不该含反斜杠：%q", uri)
	}
	if !strings.HasSuffix(uri, "a.py") {
		t.Fatalf("应以文件名结尾：%q", uri)
	}
}

func TestURIToPath(t *testing.T) {
	// 正常
	path, ok := URIToPath("file:///home/user/a.py")
	if !ok {
		t.Fatal("应能解析")
	}
	if filepath.Base(path) != "a.py" {
		t.Fatalf("路径不对：%q", path)
	}

	// Windows 形态
	path, ok = URIToPath("file:///C:/Users/test/a.py")
	if !ok {
		t.Fatal("应能解析")
	}
	if !strings.HasSuffix(path, "a.py") {
		t.Fatalf("路径不对：%q", path)
	}
}

// **非 file 协议返回 false**：虚拟文档没有磁盘路径。
func TestURIToPathRejectsOtherSchemes(t *testing.T) {
	rejects := []string{
		"untitled:Untitled-1",
		"http://example.com/a.py",
		"https://example.com",
		"vscode-notebook://x",
		"",
	}

	for _, uri := range rejects {
		if _, ok := URIToPath(uri); ok {
			t.Errorf("%q 不该被接受", uri)
		}
	}
}

// URL 编码要解码。
func TestURIToPathDecodes(t *testing.T) {
	path, ok := URIToPath("file:///home/user/a%20b.py")
	if !ok {
		t.Fatal("应能解析")
	}
	if !strings.Contains(path, "a b.py") {
		t.Fatalf("应解码空格：%q", path)
	}
}

// 往返：路径 → URI → 路径。
func TestURIRoundTrip(t *testing.T) {
	dir := t.TempDir()
	original := filepath.Join(dir, "test.py")

	uri := PathToURI(original)
	restored, ok := URIToPath(uri)

	if !ok {
		t.Fatalf("应能还原：%q", uri)
	}

	// 比较清理后的路径
	if filepath.Clean(restored) != filepath.Clean(original) {
		t.Fatalf("往返不一致：%q vs %q", restored, original)
	}
}

// ---------- 会话键 ----------

func TestSessionKey(t *testing.T) {
	dir := t.TempDir()

	root, language := SessionKey(dir, "python")
	if language != "python" {
		t.Fatalf("语言不对：%q", language)
	}
	// 应是绝对路径
	if !filepath.IsAbs(root) {
		t.Fatalf("应是绝对路径：%q", root)
	}
}

// 同一个项目可以同时有多个语言的服务器。
func TestSessionKeyDifferentLanguages(t *testing.T) {
	dir := t.TempDir()

	pythonKey := SessionKeyString(dir, "python")
	tsKey := SessionKeyString(dir, "typescript")

	if pythonKey == tsKey {
		t.Fatal("不同语言应有不同键")
	}
}

func TestSessionKeyString(t *testing.T) {
	dir := t.TempDir()

	first := SessionKeyString(dir, "python")
	second := SessionKeyString(dir, "python")

	if first != second {
		t.Fatalf("同一输入应得同一键：%q vs %q", first, second)
	}
}

// ---------- 初始化参数 ----------

// **rootUri 与 rootPath 都要给**：老服务器只认 rootPath。
func TestInitializeParams(t *testing.T) {
	dir := t.TempDir()
	params := InitializeParams(dir, 1234)

	if params["processId"] != 1234 {
		t.Fatalf("processId 不对：%v", params["processId"])
	}

	rootURI, ok := params["rootUri"].(string)
	if !ok || !strings.HasPrefix(rootURI, "file://") {
		t.Fatalf("rootUri 不对：%v", params["rootUri"])
	}

	if params["rootPath"] != dir {
		t.Fatalf("rootPath 不对：%v", params["rootPath"])
	}
}

func TestInitializeParamsCapabilities(t *testing.T) {
	params := InitializeParams(t.TempDir(), 1)

	capabilities, ok := params["capabilities"].(map[string]any)
	if !ok {
		t.Fatalf("应有 capabilities：%v", params)
	}

	textDocument, ok := capabilities["textDocument"].(map[string]any)
	if !ok {
		t.Fatalf("应有 textDocument：%v", capabilities)
	}

	// linkSupport 要开
	definition, ok := textDocument["definition"].(map[string]any)
	if !ok || definition["linkSupport"] != true {
		t.Fatalf("definition.linkSupport 应为 true：%v", textDocument["definition"])
	}

	// 关掉 relatedInformation 与 versionSupport
	diagnostics, ok := textDocument["publishDiagnostics"].(map[string]any)
	if !ok {
		t.Fatalf("应有 publishDiagnostics：%v", textDocument)
	}
	if diagnostics["relatedInformation"] != false || diagnostics["versionSupport"] != false {
		t.Fatalf("应关闭两个选项：%v", diagnostics)
	}

	// workspace 能力
	workspace, ok := capabilities["workspace"].(map[string]any)
	if !ok || workspace["configuration"] != true {
		t.Fatalf("应有 workspace.configuration：%v", capabilities["workspace"])
	}
}

func TestInitializeParamsWorkspaceFolders(t *testing.T) {
	dir := t.TempDir()
	params := InitializeParams(dir, 1)

	folders, ok := params["workspaceFolders"].([]any)
	if !ok || len(folders) != 1 {
		t.Fatalf("应有 1 个工作区：%v", params["workspaceFolders"])
	}

	folder := folders[0].(map[string]any)
	if !strings.HasPrefix(folder["uri"].(string), "file://") {
		t.Fatalf("folder.uri 不对：%v", folder)
	}
}

// ---------- 位置归一化 ----------

// 形态 1：Location（`{uri, range}`）。
func TestNormalizeLocationsLocation(t *testing.T) {
	result := map[string]any{
		"uri": "file:///a.py",
		"range": map[string]any{
			"start": map[string]any{"line": 10, "character": 5},
			"end":   map[string]any{"line": 10, "character": 15},
		},
	}

	locations := NormalizeLocations(result)
	if len(locations) != 1 {
		t.Fatalf("应有 1 个：%v", locations)
	}

	loc := locations[0]
	if loc.URI != "file:///a.py" {
		t.Fatalf("URI 不对：%q", loc.URI)
	}
	if loc.StartLine != 10 || loc.StartCharacter != 5 {
		t.Fatalf("起点不对：%+v", loc)
	}
	if loc.EndLine != 10 || loc.EndCharacter != 15 {
		t.Fatalf("终点不对：%+v", loc)
	}
}

// 形态 2：LocationLink（`{targetUri, targetSelectionRange}`）。
//
// 这是声明了 linkSupport 之后服务器返回的形态。
func TestNormalizeLocationsLocationLink(t *testing.T) {
	result := map[string]any{
		"targetUri": "file:///b.py",
		"targetSelectionRange": map[string]any{
			"start": map[string]any{"line": 3, "character": 0},
			"end":   map[string]any{"line": 3, "character": 10},
		},
	}

	locations := NormalizeLocations(result)
	if len(locations) != 1 {
		t.Fatalf("应有 1 个：%v", locations)
	}
	if locations[0].URI != "file:///b.py" {
		t.Fatalf("URI 不对：%q", locations[0].URI)
	}
	if locations[0].StartLine != 3 {
		t.Fatalf("起点不对：%+v", locations[0])
	}
}

// 列表形态。
func TestNormalizeLocationsList(t *testing.T) {
	result := []any{
		map[string]any{
			"uri": "file:///a.py",
			"range": map[string]any{
				"start": map[string]any{"line": 1, "character": 0},
				"end":   map[string]any{"line": 2, "character": 5},
			},
		},
		map[string]any{
			"uri": "file:///b.py",
			"range": map[string]any{
				"start": map[string]any{"line": 3, "character": 0},
				"end":   map[string]any{"line": 4, "character": 5},
			},
		},
	}

	locations := NormalizeLocations(result)
	if len(locations) != 2 {
		t.Fatalf("应有 2 个：%v", locations)
	}
}

// nil 返回空。
func TestNormalizeLocationsNil(t *testing.T) {
	if got := NormalizeLocations(nil); len(got) != 0 {
		t.Fatalf("应是空：%v", got)
	}
}

// 缺 uri 或 range 的条目跳过。
func TestNormalizeLocationsSkipsInvalid(t *testing.T) {
	result := []any{
		map[string]any{"range": map[string]any{}},                         // 缺 uri
		map[string]any{"uri": "file:///a.py"},                             // 缺 range
		"not a dict",                                                      // 不是对象
		map[string]any{"uri": "file:///ok.py", "range": map[string]any{}}, // 有效
	}

	locations := NormalizeLocations(result)
	if len(locations) != 1 {
		t.Fatalf("应只剩 1 个：%v", locations)
	}
	if locations[0].URI != "file:///ok.py" {
		t.Fatalf("保留的不对：%q", locations[0].URI)
	}
}

// end 缺失时用 start（零长度范围）。
func TestNormalizeLocationsMissingEnd(t *testing.T) {
	result := map[string]any{
		"uri": "file:///a.py",
		"range": map[string]any{
			"start": map[string]any{"line": 5, "character": 3},
		},
	}

	locations := NormalizeLocations(result)
	if len(locations) != 1 {
		t.Fatalf("应有 1 个：%v", locations)
	}
	// end 应用 start
	if locations[0].EndLine != 5 || locations[0].EndCharacter != 3 {
		t.Fatalf("end 应用 start：%+v", locations[0])
	}
}

// targetRange 作为后备。
func TestNormalizeLocationsTargetRange(t *testing.T) {
	result := map[string]any{
		"targetUri": "file:///c.py",
		"targetRange": map[string]any{
			"start": map[string]any{"line": 7, "character": 0},
			"end":   map[string]any{"line": 8, "character": 2},
		},
	}

	locations := NormalizeLocations(result)
	if len(locations) != 1 {
		t.Fatalf("应有 1 个：%v", locations)
	}
	if locations[0].StartLine != 7 {
		t.Fatalf("应用 targetRange：%+v", locations[0])
	}
}

func TestLspLocationDict(t *testing.T) {
	loc := LspLocation{
		URI:            "file:///a.py",
		StartLine:      1,
		StartCharacter: 2,
		EndLine:        3,
		EndCharacter:   4,
	}

	dict := loc.Dict()
	if dict["uri"] != "file:///a.py" {
		t.Fatalf("uri 不对：%v", dict)
	}
	if dict["start_line"] != 1 || dict["start_character"] != 2 {
		t.Fatalf("起点不对：%v", dict)
	}
	if dict["end_line"] != 3 || dict["end_character"] != 4 {
		t.Fatalf("终点不对：%v", dict)
	}
}

// ---------- 整数取值 ----------

// **bool 不算整数**：JSON 解码后 true 与 1 都是 any。
func TestIntOrZero(t *testing.T) {
	cases := []struct {
		value any
		want  int
	}{
		{1, 1},
		{int64(2), 2},
		{float64(3), 3},
		{true, 0}, // bool 不算
		{false, 0},
		{"5", 0}, // 字符串不算
		{nil, 0},
		{[]any{1}, 0},
	}

	for _, c := range cases {
		if got := IntOrZero(c.value); got != c.want {
			t.Errorf("IntOrZero(%v) = %d，期望 %d", c.value, got, c.want)
		}
	}
}

// ---------- 条目提取 ----------

func TestPullItems(t *testing.T) {
	raw := map[string]any{
		"items": []any{
			map[string]any{"a": 1},
			"not a dict",
			map[string]any{"b": 2},
		},
	}

	items := PullItems(raw)
	if len(items) != 2 {
		t.Fatalf("应有 2 条：%v", items)
	}

	// 非对象输入
	for _, invalid := range []any{nil, "x", []any{1}, map[string]any{}} {
		if got := PullItems(invalid); len(got) != 0 {
			t.Errorf("%v 应返回空：%v", invalid, got)
		}
	}
}

// ---------- 诊断结果 ----------

func TestDiagnosticsResultDict(t *testing.T) {
	result := DiagnosticsResult{
		Items:  []map[string]any{{"message": "警告"}},
		Source: DiagnosticsSourcePush,
		Stale:  false,
	}

	dict := result.Dict()
	if dict["source"] != DiagnosticsSourcePush {
		t.Fatalf("source 不对：%v", dict)
	}
	if dict["stale"] != false {
		t.Fatalf("stale 不对：%v", dict)
	}

	// nil items 应变空数组
	empty := DiagnosticsResult{}
	if len(empty.Dict()["items"].([]map[string]any)) != 0 {
		t.Fatal("nil items 应是空数组")
	}
}

// ---------- stderr 缓冲 ----------

// **保留最后 N 行**：启动失败时最后几行才是关键。
func TestStderrTail(t *testing.T) {
	tail := NewStderrTail(3)

	tail.Append("第一行")
	tail.Append("第二行")
	if tail.Len() != 2 {
		t.Fatalf("应有 2 行：%d", tail.Len())
	}

	tail.Append("第三行")
	tail.Append("第四行")
	tail.Append("第五行")

	// 只保留最后 3 行
	if tail.Len() != 3 {
		t.Fatalf("应保留 3 行：%d", tail.Len())
	}

	text := tail.String()
	if strings.Contains(text, "第一行") || strings.Contains(text, "第二行") {
		t.Fatalf("早期的行应被丢弃：%q", text)
	}
	if !strings.Contains(text, "第五行") {
		t.Fatalf("应保留最新的：%q", text)
	}
}

func TestStderrTailDefault(t *testing.T) {
	tail := NewStderrTail(0)
	if tail.max != LSPStderrTailLines {
		t.Fatalf("应用默认值：%d", tail.max)
	}
}

func TestStderrTailEmpty(t *testing.T) {
	tail := NewStderrTail(5)
	if tail.String() != "" {
		t.Fatalf("空缓冲应是空串：%q", tail.String())
	}
}

// ---------- 错误消息 ----------

// **带上语言与命令名**：启动失败时用户最需要知道的是
// 「哪个服务器的哪个命令挂了」。
func TestSpawnErrorMessage(t *testing.T) {
	message := SpawnErrorMessage("python", "pylsp", errors.New("找不到命令"))

	if !strings.Contains(message, "python") {
		t.Fatalf("应含语言：%q", message)
	}
	if !strings.Contains(message, "pylsp") {
		t.Fatalf("应含命令：%q", message)
	}
	if !strings.Contains(message, "找不到命令") {
		t.Fatalf("应含错误：%q", message)
	}

	// nil 错误
	message = SpawnErrorMessage("go", "gopls", nil)
	if message == "" {
		t.Fatal("不该是空")
	}
}

// **附带 stderr 尾部**：初始化失败的原因几乎总在 stderr 里。
func TestInitErrorMessage(t *testing.T) {
	message := InitErrorMessage("python", "pylsp", "握手超时", "ImportError: xxx")

	if !strings.Contains(message, "握手超时") {
		t.Fatalf("应含原因：%q", message)
	}
	if !strings.Contains(message, "ImportError") {
		t.Fatalf("应含 stderr：%q", message)
	}

	// 无 stderr
	message = InitErrorMessage("python", "pylsp", "握手超时", "")
	if strings.Contains(message, "stderr") {
		t.Fatalf("无 stderr 时不该提：%q", message)
	}
}

// ---------- 文档比较 ----------

// **先转路径再比**：URI 的编码差异会让字符串比较误判。
func TestSameDocument(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.py")

	uri := PathToURI(path)

	// 同一个 URI
	if !SameDocument(uri, uri) {
		t.Fatal("同一 URI 应相等")
	}

	// 编码差异：空格 vs %20
	spacePath := filepath.Join(dir, "a b.py")
	encodedURI := PathToURI(spacePath)
	if !SameDocument(encodedURI, encodedURI) {
		t.Fatal("应相等")
	}

	// 不同文件
	other := PathToURI(filepath.Join(dir, "b.py"))
	if SameDocument(uri, other) {
		t.Fatal("不同文件不该相等")
	}
}

// 无法转换的 URI 只做字符串比较。
func TestSameDocumentNonFile(t *testing.T) {
	// 字符串相同 → true（第一个 if 分支）
	if !SameDocument("untitled:1", "untitled:1") {
		t.Fatal("相同字符串应返回 true")
	}
	// 字符串不同且无法转路径 → false
	if SameDocument("untitled:1", "untitled:2") {
		t.Fatal("不同字符串不该相等")
	}
}

func TestMyDocumentURI(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.py")

	if MyDocumentURI(path) != PathToURI(path) {
		t.Fatal("应与 PathToURI 一致")
	}
}

// ---------- 端到端 ----------

// 从文件路径到初始化参数的完整链路。
func TestLspSessionEndToEnd(t *testing.T) {
	dir := t.TempDir()

	// 1. 路径转 URI
	uri := PathToURI(filepath.Join(dir, "main.py"))
	if !strings.HasPrefix(uri, "file://") {
		t.Fatalf("URI 不对：%q", uri)
	}

	// 2. 构造初始化参数
	params := InitializeParams(dir, os.Getpid())

	// 3. 参数里的 rootUri 应与直接转换一致
	rootURI, _ := params["rootUri"].(string)
	if rootURI != PathToURI(dir) {
		t.Fatalf("rootUri 不一致：%q", rootURI)
	}

	// 4. 模拟服务器返回 LocationLink
	result := map[string]any{
		"targetUri": uri,
		"targetSelectionRange": map[string]any{
			"start": map[string]any{"line": 0, "character": 0},
			"end":   map[string]any{"line": 0, "character": 10},
		},
	}

	// 5. 归一化
	locations := NormalizeLocations(result)
	if len(locations) != 1 {
		t.Fatalf("应归一化出 1 个：%v", locations)
	}

	// 6. 位置能转回路径
	path, ok := URIToPath(locations[0].URI)
	if !ok {
		t.Fatal("应能转回路径")
	}
	if filepath.Base(path) != "main.py" {
		t.Fatalf("路径不对：%q", path)
	}
}
