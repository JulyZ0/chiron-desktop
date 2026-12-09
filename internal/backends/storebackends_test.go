package backends

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestStoreBackendConstants(t *testing.T) {
	if FilestoreListPath != "/v1/internal/storage/list" {
		t.Fatalf("列举路径不对：%q", FilestoreListPath)
	}
	if FilestoreReadPath != "/v1/internal/storage/read" {
		t.Fatalf("读取路径不对：%q", FilestoreReadPath)
	}
	if FilestoreInternalTokenHeader != "X-Internal-Token" {
		t.Fatalf("头名不对：%q", FilestoreInternalTokenHeader)
	}
	if SkillMount != "/skills/" {
		t.Fatalf("挂载点不对：%q", SkillMount)
	}
	if SkillFlatFileName != "SKILL.md" {
		t.Fatalf("扁平文件名不对：%q", SkillFlatFileName)
	}
	if GlobStarSlashReplacement != `(?:.*/)?` {
		t.Fatalf("星号斜杠形态不对：%q", GlobStarSlashReplacement)
	}
}

// ---------- glob 转正则 ----------

// **`**/` 允许零个目录**。
func TestGlobToRegexDoubleStarSlash(t *testing.T) {
	// 有目录
	if !GlobMatches("**/*.go", "src/main.go") {
		t.Fatal("应匹配有目录的情况")
	}
	// **顶层文件也要匹配**
	if !GlobMatches("**/*.go", "main.go") {
		t.Fatal("应匹配顶层文件")
	}
	// 多层
	if !GlobMatches("**/*.go", "a/b/c/d.go") {
		t.Fatal("应匹配多层")
	}
	// 扩展名不符
	if GlobMatches("**/*.go", "main.py") {
		t.Fatal("不该匹配别的扩展名")
	}
}

// **`*` 不跨目录**。
func TestGlobToRegexStar(t *testing.T) {
	if !GlobMatches("*.go", "main.go") {
		t.Fatal("应匹配")
	}
	// **不该跨目录**
	if GlobMatches("*.go", "src/main.go") {
		t.Fatal("`*` 不该跨目录")
	}
	// 中间位置的星号
	if !GlobMatches("a/*/c.go", "a/b/c.go") {
		t.Fatal("应匹配单层")
	}
	if GlobMatches("a/*/c.go", "a/b/x/c.go") {
		t.Fatal("`*` 不该跨两层")
	}
}

// **`?` 匹配单个非分隔符**。
func TestGlobToRegexQuestion(t *testing.T) {
	if !GlobMatches("a?.go", "ab.go") {
		t.Fatal("应匹配单个字符")
	}
	if GlobMatches("a?.go", "a.go") {
		t.Fatal("不该匹配零个字符")
	}
	if GlobMatches("a?.go", "a/.go") {
		t.Fatal("不该匹配分隔符")
	}
}

// **字符类原样透传**。
func TestGlobToRegexClass(t *testing.T) {
	if !GlobMatches("[abc].go", "a.go") {
		t.Fatal("应匹配字符类内")
	}
	if GlobMatches("[abc].go", "d.go") {
		t.Fatal("不该匹配字符类外")
	}
	// 范围
	if !GlobMatches("[a-z].go", "m.go") {
		t.Fatal("应匹配范围")
	}
}

// **源实现限制：`[!x]` 不是否定**。
//
// glob 习惯里 `[!x]` 表示否定，但源实现把字符类原样透传给
// Python 正则，而正则的否定是 `[^x]`。所以 `[!x]` 实际匹配
// 「`!` 或 `x`」。
//
// Go 侧保留同样行为——统一语义会改变可观测结果。
func TestGlobToRegexClassNegation(t *testing.T) {
	// `[!a]` 匹配 '!' 或 'a'
	if !GlobMatches("[!a].go", "!.go") {
		t.Fatal("应匹配 !")
	}
	if !GlobMatches("[!a].go", "a.go") {
		t.Fatal("应匹配 a")
	}
	// **不该匹配其他字母**
	if GlobMatches("[!a].go", "b.go") {
		t.Fatal("不该匹配 b（否定语义未实现）")
	}
}

// **未闭合的 `[` 按字面处理**。
func TestGlobToRegexUnclosedClass(t *testing.T) {
	compiled, err := GlobToRegex("a[b.go")
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	// 应匹配字面的 `[`
	if !compiled.MatchString("a[b.go") {
		t.Fatalf("应匹配字面 [：%q", compiled.String())
	}
}

// 特殊字符要转义。
func TestGlobToRegexEscapes(t *testing.T) {
	// 点号是字面量，不是通配
	if GlobMatches("a.go", "axgo") {
		t.Fatal("点号不该当通配")
	}
	if !GlobMatches("a.go", "a.go") {
		t.Fatal("应匹配字面点号")
	}

	// 正则元字符
	if !GlobMatches("a+b.txt", "a+b.txt") {
		t.Fatal("应匹配字面加号")
	}
	if !GlobMatches("a(b).txt", "a(b).txt") {
		t.Fatal("应匹配字面括号")
	}
}

// 锚定整个字符串。
func TestGlobToRegexAnchored(t *testing.T) {
	// 不该匹配前缀
	if GlobMatches("main.go", "main.go.bak") {
		t.Fatal("应锚定末尾")
	}
	// 不该匹配后缀
	if GlobMatches("main.go", "xmain.go") {
		t.Fatal("应锚定开头")
	}
}

// 无效正则返回错误。
func TestGlobToRegexInvalid(t *testing.T) {
	// `[a-` 未闭合 → 字面处理，不报错
	if _, err := GlobToRegex("[a-"); err != nil {
		t.Fatalf("不该报错：%v", err)
	}
}

// ---------- filestore 前缀与门控 ----------

func TestIsRootPath(t *testing.T) {
	for _, value := range []string{".", "./", ""} {
		if !IsRootPath(value) {
			t.Errorf("%q 应是根", value)
		}
	}
	for _, value := range []string{"src", "/src", "a/b"} {
		if IsRootPath(value) {
			t.Errorf("%q 不该是根", value)
		}
	}
}

// **根路径归一成空串**。
func TestFilestorePrefix(t *testing.T) {
	for _, root := range []string{".", "./", ""} {
		if got := FilestorePrefix(root); got != "" {
			t.Errorf("%q 应是空：%q", root, got)
		}
	}

	if got := FilestorePrefix("/src/"); got != "src" {
		t.Fatalf("应去斜杠：%q", got)
	}
	if got := FilestorePrefix("a/b/"); got != "a/b" {
		t.Fatalf("应去尾斜杠：%q", got)
	}
}

// **两个条件都要满足**。
func TestShouldUseFilestore(t *testing.T) {
	// 都满足
	if !ShouldUseFilestore("filestore", "http://gw") {
		t.Fatal("应启用")
	}

	// **只有配置没地址**
	if ShouldUseFilestore("filestore", "") {
		t.Fatal("无地址不该启用")
	}
	// **只有地址没配置**
	if ShouldUseFilestore("local", "http://gw") {
		t.Fatal("非 filestore 不该启用")
	}
	// 空配置默认 local
	if ShouldUseFilestore("", "http://gw") {
		t.Fatal("空配置应按 local")
	}
	// 空白也算空
	if !ShouldUseFilestore("  filestore  ", "  http://gw  ") {
		t.Fatal("应去空白")
	}
}

func TestFilestoreIdentity(t *testing.T) {
	// 正常值
	tenant, user := FilestoreIdentity("t1", "u1")
	if tenant != "t1" || user != "u1" {
		t.Fatalf("不该替换：%q/%q", tenant, user)
	}

	// **空值用兜底**
	tenant, user = FilestoreIdentity("", "")
	if tenant != "default" {
		t.Fatalf("租户应用 default：%q", tenant)
	}
	if user != "anonymous" {
		t.Fatalf("用户应用 anonymous：%q", user)
	}
}

func TestNormalizedFilestoreBaseURL(t *testing.T) {
	if got := NormalizedFilestoreBaseURL("http://gw/"); got != "http://gw" {
		t.Fatalf("应去尾斜杠：%q", got)
	}
	if got := NormalizedFilestoreBaseURL("  http://gw  "); got != "http://gw" {
		t.Fatalf("应去空白：%q", got)
	}
}

// ---------- filestore 正文解码 ----------

func TestDecodeFilestoreText(t *testing.T) {
	// 纯文本
	if got := DecodeFilestoreText(map[string]any{"content": "hello"}); got != "hello" {
		t.Fatalf("纯文本不对：%q", got)
	}

	// base64
	encoded := base64.StdEncoding.EncodeToString([]byte("中文内容"))
	if got := DecodeFilestoreText(map[string]any{
		"encoding": "base64", "content": encoded,
	}); got != "中文内容" {
		t.Fatalf("base64 不对：%q", got)
	}

	// **base64 失败返回空串**
	if got := DecodeFilestoreText(map[string]any{
		"encoding": "base64", "content": "!!!not-base64!!!",
	}); got != "" {
		t.Fatalf("应为空：%q", got)
	}

	// 缺字段
	if got := DecodeFilestoreText(map[string]any{}); got != "" {
		t.Fatalf("应是空：%q", got)
	}
}

// **非法字节替换**。
func TestDecodeFilestoreTextInvalidUTF8(t *testing.T) {
	encoded := base64.StdEncoding.EncodeToString([]byte{'a', 0xff, 'b'})

	got := DecodeFilestoreText(map[string]any{
		"encoding": "base64", "content": encoded,
	})

	if !strings.Contains(got, "a") || !strings.Contains(got, "b") {
		t.Fatalf("应保留可读部分：%q", got)
	}
	if !strings.ContainsRune(got, '\uFFFD') {
		t.Fatalf("应含替换字符：%q", got)
	}
}

// ---------- filestore 切片 ----------

// **truncated 用 `offset+limit`**（与 local 后端不同）。
func TestSliceFilestoreText(t *testing.T) {
	text := "l1\nl2\nl3\nl4\nl5"

	result := SliceFilestoreText(text, 0, 2)

	if result.Content != "l1\nl2" {
		t.Fatalf("内容不对：%q", result.Content)
	}
	if result.TotalLines != 5 {
		t.Fatalf("总行数不对：%d", result.TotalLines)
	}
	if !result.Truncated {
		t.Fatal("应标记截断")
	}
}

// **文件比窗口短时不报截断**。
//
// 第一版我把这里写成了「源实现会误报」，
// 测试证明那个判断是错的：`(0+100) < 3` 为 false。
func TestSliceFilestoreTextShortFile(t *testing.T) {
	text := "only\nthree\nlines"

	// 请求 100 行，只有 3 行
	result := SliceFilestoreText(text, 0, 100)

	if result.Truncated {
		t.Fatal("不该报截断")
	}
	if result.Content != text {
		t.Fatalf("内容应是全部：%q", result.Content)
	}
}

// **两个后端的 truncated 判定等价**。
//
// filestore 用 `(offset+limit) < total`，local 用
// `(offset+len(page)) < total`。切片后两者数值相等。
func TestSliceTruncationEquivalence(t *testing.T) {
	text := "a\nb\nc\nd\ne"

	for _, c := range []struct{ offset, limit int }{
		{0, 1}, {0, 2}, {0, 5}, {0, 10},
		{2, 2}, {3, 10}, {10, 5},
	} {
		result := SliceFilestoreText(text, c.offset, c.limit)
		pageLines := 0
		if result.Content != "" {
			pageLines = len(strings.Split(result.Content, "\n"))
		}
		filestoreSays := (c.offset + c.limit) < result.TotalLines
		localSays := (c.offset + pageLines) < result.TotalLines

		if filestoreSays != localSays {
			t.Errorf("offset=%d limit=%d 结果不等价：filestore=%v local=%v",
				c.offset, c.limit, filestoreSays, localSays)
		}
	}
}

// limit<=0 读全部。
func TestSliceFilestoreTextAll(t *testing.T) {
	result := SliceFilestoreText("a\nb\n", 0, 0)

	if result.Content != "a\nb\n" {
		t.Fatalf("应读全部：%q", result.Content)
	}
	if result.TotalLines != 2 {
		t.Fatalf("总行数不对：%d", result.TotalLines)
	}
	if result.Truncated {
		t.Fatal("读全部不该截断")
	}
}

// 偏移。
func TestSliceFilestoreTextOffset(t *testing.T) {
	result := SliceFilestoreText("a\nb\nc\nd", 2, 1)

	if result.Content != "c" {
		t.Fatalf("内容不对：%q", result.Content)
	}
	if result.Offset != 2 {
		t.Fatalf("偏移不对：%d", result.Offset)
	}
}

// 偏移超出范围。
func TestSliceFilestoreTextBeyondEnd(t *testing.T) {
	result := SliceFilestoreText("a\nb", 100, 10)

	if result.Content != "" {
		t.Fatalf("应是空：%q", result.Content)
	}
}

// ---------- skill 路径归一 ----------

// **两种前缀都要剥**。
func TestNormalizeSkillPath(t *testing.T) {
	// 挂载点形式
	if got := NormalizeSkillPath("/skills/foo/bar.md"); got != "foo/bar.md" {
		t.Fatalf("挂载点形式不对：%q", got)
	}
	// **相对形式**
	if got := NormalizeSkillPath("skills/foo/bar.md"); got != "foo/bar.md" {
		t.Fatalf("相对形式不对：%q", got)
	}
	// 只有名字
	if got := NormalizeSkillPath("/skills/foo"); got != "foo" {
		t.Fatalf("只有名字不对：%q", got)
	}
	// 去空白
	if got := NormalizeSkillPath("  /skills/foo  "); got != "foo" {
		t.Fatalf("应去空白：%q", got)
	}
	// 空
	if got := NormalizeSkillPath(""); got != "" {
		t.Fatalf("应是空：%q", got)
	}
	if got := NormalizeSkillPath("/skills/"); got != "" {
		t.Fatalf("挂载点自身应是空：%q", got)
	}
}

func TestSplitSkillPath(t *testing.T) {
	// 有内部路径
	name, inner := SplitSkillPath("foo/bar/baz.md")
	if name != "foo" || inner != "bar/baz.md" {
		t.Fatalf("拆分不对：%q/%q", name, inner)
	}

	// 只有名字
	name, inner = SplitSkillPath("foo")
	if name != "foo" || inner != "" {
		t.Fatalf("拆分不对：%q/%q", name, inner)
	}
}

// ---------- skill 文件解析 ----------

// **用路径段比较，不是前缀**。
func TestResolveSkillFilePath(t *testing.T) {
	// 正常
	filePath, errMsg := ResolveSkillFilePath("/skills/foo", "SKILL.md")
	if errMsg != "" {
		t.Fatalf("不该拒绝：%q", errMsg)
	}
	if filePath != "/skills/foo/SKILL.md" {
		t.Fatalf("路径不对：%q", filePath)
	}

	// 子目录
	filePath, errMsg = ResolveSkillFilePath("/skills/foo", "docs/a.md")
	if errMsg != "" {
		t.Fatalf("不该拒绝：%q", errMsg)
	}
	if !strings.HasSuffix(filePath, "docs/a.md") {
		t.Fatalf("路径不对：%q", filePath)
	}
}

// **逃逸要拒绝**。
func TestResolveSkillFilePathEscape(t *testing.T) {
	cases := []string{"../other/file", "../../etc/passwd", "a/../../b"}
	for _, inner := range cases {
		_, errMsg := ResolveSkillFilePath("/skills/foo", inner)
		if errMsg == "" {
			t.Errorf("%q 应被拒绝", inner)
		}
		if !strings.Contains(errMsg, "escapes") {
			t.Errorf("%q 应说明逃逸：%q", inner, errMsg)
		}
	}
}

// **前缀相同但不是后代要拒绝**。
func TestResolveSkillFilePathSiblingPrefix(t *testing.T) {
	// `/skills/abc` 不是 `/skills/foo` 的后代
	_, errMsg := ResolveSkillFilePath("/skills/foo", "../abc/x")

	if errMsg == "" {
		t.Fatal("应拒绝同级前缀")
	}
}

// 空内部路径要报错。
func TestResolveSkillFilePathEmpty(t *testing.T) {
	_, errMsg := ResolveSkillFilePath("/skills/foo", "")

	if errMsg != SkillNeedsInnerFile {
		t.Fatalf("消息不对：%q", errMsg)
	}
}

// 根路径自身允许（ls 会用到）。
func TestResolveSkillFilePathRoot(t *testing.T) {
	filePath, errMsg := ResolveSkillFilePath("/skills/foo", ".")

	if errMsg != "" {
		t.Fatalf("不该拒绝：%q", errMsg)
	}
	if filePath != "/skills/foo" {
		t.Fatalf("应是根本身：%q", filePath)
	}
}

// **扁平技能只能读 SKILL.md**。
func TestSkillFlatReadable(t *testing.T) {
	if !SkillFlatReadable("SKILL.md") {
		t.Fatal("应可读")
	}
	if !SkillFlatReadable("/SKILL.md") {
		t.Fatal("带斜杠也应可读")
	}
	if SkillFlatReadable("other.md") {
		t.Fatal("其他文件不该可读")
	}
	if SkillFlatReadable("") {
		t.Fatal("空路径不该可读")
	}
}

func TestSkillMessages(t *testing.T) {
	msg := SkillFlatMissingMessage("foo", "x.md")
	if !strings.Contains(msg, "foo") || !strings.Contains(msg, "x.md") {
		t.Fatalf("消息不对：%q", msg)
	}

	if !strings.Contains(SkillNotDirectoryMessage("a/b"), "not a directory") {
		t.Fatalf("消息不对：%q", SkillNotDirectoryMessage("a/b"))
	}

	// 长详情要截断到 120
	long := strings.Repeat("x", 200)
	msg = SkillStoreUnavailableMessage(long)
	if len([]rune(msg)) > len("skill store unavailable: ")+120 {
		t.Fatalf("应截断：%d", len([]rune(msg)))
	}

	if !strings.Contains(SkillNotFoundMessageInBackend("x"), "skill not found") {
		t.Fatal("消息不对")
	}
}

func TestSkillReadOnlyMessage(t *testing.T) {
	if !strings.Contains(SkillReadOnlyMessage, "read-only") {
		t.Fatalf("应说明只读：%q", SkillReadOnlyMessage)
	}
	// **应指出正确做法**
	if !strings.Contains(SkillReadOnlyMessage, "skill management API") {
		t.Fatalf("应指路：%q", SkillReadOnlyMessage)
	}
}

// ---------- 端到端 ----------

// glob 在真实文件名上的匹配链路。
func TestGlobEndToEnd(t *testing.T) {
	paths := []string{
		"main.go",
		"src/app.go",
		"src/deep/nested/x.go",
		"src/readme.md",
		"docs/guide.md",
	}

	cases := []struct {
		pattern string
		want    int
	}{
		{"**/*.go", 3},     // 三个 .go
		{"*.go", 1},        // 只有顶层
		{"src/*.go", 1},    // src 下第一层
		{"**/*.md", 2},     // 两个 .md
		{"src/**/*.go", 2}, // src 下的 .go（含深层）
	}

	for _, c := range cases {
		count := 0
		for _, p := range paths {
			if GlobMatches(c.pattern, p) {
				count++
			}
		}
		if count != c.want {
			t.Errorf("%q 应匹配 %d 个，实际 %d", c.pattern, c.want, count)
		}
	}
}

// 技能路径解析的完整链路。
func TestSkillPathEndToEnd(t *testing.T) {
	// 1. 挂载点形式的请求
	normalized := NormalizeSkillPath("/skills/my-skill/docs/readme.md")
	if normalized != "my-skill/docs/readme.md" {
		t.Fatalf("归一不对：%q", normalized)
	}

	// 2. 拆分
	name, inner := SplitSkillPath(normalized)
	if name != "my-skill" {
		t.Fatalf("技能名不对：%q", name)
	}
	if inner != "docs/readme.md" {
		t.Fatalf("内部路径不对：%q", inner)
	}

	// 3. 解析并检查逃逸
	root := "/skills/my-skill"
	filePath, errMsg := ResolveSkillFilePath(root, inner)
	if errMsg != "" {
		t.Fatalf("不该拒绝：%q", errMsg)
	}
	if filePath != "/skills/my-skill/docs/readme.md" {
		t.Fatalf("最终路径不对：%q", filePath)
	}
}

// filestore 门控与解码的完整链路。
func TestFilestoreEndToEnd(t *testing.T) {
	// 1. 门控
	if !ShouldUseFilestore("filestore", "http://gateway:8080/") {
		t.Fatal("应启用")
	}

	// 2. 基地址归一
	baseURL := NormalizedFilestoreBaseURL("http://gateway:8080/")
	if baseURL != "http://gateway:8080" {
		t.Fatalf("归一不对：%q", baseURL)
	}

	// 3. 身份
	tenant, user := FilestoreIdentity("", "")
	if tenant != "default" || user != "anonymous" {
		t.Fatalf("身份不对：%q/%q", tenant, user)
	}

	// 4. 前缀
	prefix := FilestorePrefix(".")
	if prefix != "" {
		t.Fatalf("前缀应是空：%q", prefix)
	}

	// 5. 解码 + 切片
	payload := map[string]any{
		"encoding": "base64",
		"content":  base64.StdEncoding.EncodeToString([]byte("第一行\n第二行\n第三行")),
	}
	text := DecodeFilestoreText(payload)
	if !strings.Contains(text, "第二行") {
		t.Fatalf("解码不对：%q", text)
	}

	result := SliceFilestoreText(text, 1, 1)
	if result.Content != "第二行" {
		t.Fatalf("切片不对：%q", result.Content)
	}
	if result.TotalLines != 3 {
		t.Fatalf("总行数不对：%d", result.TotalLines)
	}
}
