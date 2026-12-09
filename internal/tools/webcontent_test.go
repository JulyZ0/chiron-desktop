package tools

import (
	"strings"
	"testing"
)

func TestWebContentConstants(t *testing.T) {
	if WebSearchMaxResults != 8 {
		t.Fatalf("搜索条数不对：%d", WebSearchMaxResults)
	}
	if WebFetchMaxChars != 200_000 {
		t.Fatalf("抓取上限不对：%d", WebFetchMaxChars)
	}
	if WebNegativeOffsetThreshold != -100 {
		t.Fatalf("负偏移阈值不对：%d", WebNegativeOffsetThreshold)
	}
	// **10 个剥离标签**
	if len(WebStrippedTags) != 10 {
		t.Fatalf("应有 10 个：%v", WebStrippedTags)
	}
	// **7 个隐藏标签**
	if len(WebHiddenTags) != 7 {
		t.Fatalf("应有 7 个：%d", len(WebHiddenTags))
	}
}

// **隐藏标签是剥离标签的子集**。
func TestWebHiddenTagsSubset(t *testing.T) {
	for tag := range WebHiddenTags {
		if !ShouldStripWebTag(tag) {
			t.Errorf("%q 应在剥离列表里", tag)
		}
	}
	// **但反过来不成立**：nav/header/footer 是结构性噪音
	for _, tag := range []string{"nav", "header", "footer"} {
		if _, hidden := WebHiddenTags[tag]; hidden {
			t.Errorf("%q 不该在隐藏列表里", tag)
		}
		if !ShouldStripWebTag(tag) {
			t.Errorf("%q 应在剥离列表里", tag)
		}
	}
}

// ---------- 样式声明 ----------

// **四处归一**。
func TestParseStyleDeclarations(t *testing.T) {
	// 基本
	declarations := ParseStyleDeclarations("display:none; visibility:hidden")
	if declarations["display"] != "none" {
		t.Fatalf("display 不对：%q", declarations["display"])
	}
	if declarations["visibility"] != "hidden" {
		t.Fatalf("visibility 不对：%q", declarations["visibility"])
	}

	// **`!important` 要被切掉**
	declarations = ParseStyleDeclarations("display: none !important")
	if declarations["display"] != "none" {
		t.Fatalf("应去掉 !important：%q", declarations["display"])
	}

	// **大小写归一**
	declarations = ParseStyleDeclarations("DISPLAY: NONE")
	if declarations["display"] != "none" {
		t.Fatalf("应小写：%q", declarations["display"])
	}

	// **无冒号的块跳过**
	declarations = ParseStyleDeclarations("garbage; display:block")
	if len(declarations) != 1 {
		t.Fatalf("应只 1 条：%v", declarations)
	}

	// **空属性或空值跳过**
	declarations = ParseStyleDeclarations(":none; display:; ok:yes")
	if len(declarations) != 1 {
		t.Fatalf("应只 1 条：%v", declarations)
	}

	// **后者覆盖前者**
	declarations = ParseStyleDeclarations("display:block; display:none")
	if declarations["display"] != "none" {
		t.Fatalf("应后者优先：%q", declarations["display"])
	}

	// 空输入
	if got := ParseStyleDeclarations(""); len(got) != 0 {
		t.Fatalf("应是空：%v", got)
	}
}

// ---------- 单条声明 ----------

// **八条规则**。
func TestHiddenDeclarationReason(t *testing.T) {
	hidden := []struct{ prop, value string }{
		{"display", "none"},
		{"visibility", "hidden"},
		{"visibility", "collapse"},
		{"opacity", "0"},
		{"opacity", "0.0"},
		{"opacity", "-1"}, // **负值也算**
		{"height", "0"},
		{"height", "0px"},
		{"max-height", "0"},
		{"font-size", "0"},
		{"font-size", "0em"},
		{"text-indent", "-9999px"},
		{"text-indent", "-100px"}, // **恰好阈值**
		{"transform", "scale(0)"},
		{"transform", "scalex(0)"}, // **单条函数要求值已小写**
		{"transform", "scale3d(0, 0, 0)"},
		{"clip", "rect(0,0,0,0)"},
		{"clip", "rect(0px, 0px, 0px, 0px)"},
		{"clip-path", "inset(100%)"},
		{"clip-path", "inset(50%)"},
	}
	for _, testCase := range hidden {
		reason := HiddenDeclarationReason(testCase.prop, testCase.value)
		if reason == "" {
			t.Errorf("%s:%s 应判隐藏", testCase.prop, testCase.value)
		}
	}

	visible := []struct{ prop, value string }{
		{"display", "block"},
		{"display", "flex"},
		{"visibility", "visible"},
		{"opacity", "1"},
		{"opacity", "0.5"},
		{"text-indent", "-10px"}, // **太小，可能只是排版**
		{"text-indent", "0"},
		{"height", "10px"},
		{"transform", "scale(1)"},
		{"transform", "rotate(45deg)"},
		{"clip", "rect(0,10,10,0)"},
		{"clip-path", "circle(50%)"},
		{"color", "red"},
	}
	for _, testCase := range visible {
		if reason := HiddenDeclarationReason(testCase.prop, testCase.value); reason != "" {
			t.Errorf("%s:%s 不该判隐藏：%q", testCase.prop, testCase.value, reason)
		}
	}
}

// **单条函数要求值已小写**。
//
// `HiddenDeclarationReason` 对应的是 `_hidden_declaration_reason`，
// 它在源实现里**只被 `_parse_style_declarations`
// 小写过的值调用**。所以 `scaleX(0)` 这种大写形式
// 在这一层**不匹配**——那不是 bug，是分层。
//
// 要验证完整链路用 `HiddenStyleReason`（它会先归一）。
func TestHiddenDeclarationRequiresLowercase(t *testing.T) {
	// **大写在这一层不匹配**
	if reason := HiddenDeclarationReason("transform", "scaleX(0)"); reason != "" {
		t.Fatalf("这一层不应匹配大写：%q", reason)
	}

	// **走完整链路就能匹配**
	if reason := HiddenStyleReason("transform:scaleX(0)"); reason == "" {
		t.Fatal("归一后应匹配")
	}
	// 同理：大写的 `DISPLAY: NONE`
	if reason := HiddenStyleReason("DISPLAY: NONE"); reason == "" {
		t.Fatal("归一后应匹配大写属性")
	}
}

// **`opacity` 用 `<= 0` 而不是 `== 0`**。
func TestHiddenDeclarationOpacityBoundary(t *testing.T) {
	// 0 隐藏
	if HiddenDeclarationReason("opacity", "0") == "" {
		t.Fatal("0 应隐藏")
	}
	// **0.01 可见**
	if reason := HiddenDeclarationReason("opacity", "0.01"); reason != "" {
		t.Fatalf("0.01 不该隐藏：%q", reason)
	}
	// 负数隐藏
	if HiddenDeclarationReason("opacity", "-0.5") == "" {
		t.Fatal("负数应隐藏")
	}
}

// **`text-indent` 的 -100 边界**。
func TestHiddenDeclarationTextIndentBoundary(t *testing.T) {
	// 恰好 -100 → 隐藏
	if HiddenDeclarationReason("text-indent", "-100") == "" {
		t.Fatal("-100 应隐藏")
	}
	// **-99 → 可见**
	if reason := HiddenDeclarationReason("text-indent", "-99px"); reason != "" {
		t.Fatalf("-99 不该隐藏：%q", reason)
	}
}

// ---------- 整条 style ----------

// **两轮：声明 + 定位偏移**。
func TestHiddenStyleReason(t *testing.T) {
	// 单条声明
	if got := HiddenStyleReason("display:none"); got != "display:none" {
		t.Fatalf("不对：%q", got)
	}

	// **absolute + 负 left**
	got := HiddenStyleReason("position:absolute; left:-9999px")
	if got == "" {
		t.Fatal("应判隐藏")
	}
	if !strings.Contains(got, "left") {
		t.Fatalf("应指出属性：%q", got)
	}

	// **fixed + 负 top**
	if got := HiddenStyleReason("position:fixed; top:-9999px"); got == "" {
		t.Fatal("fixed 也应判隐藏")
	}

	// **margin-left**
	if got := HiddenStyleReason("position:absolute; margin-left:-200px"); got == "" {
		t.Fatal("margin-left 也应判隐藏")
	}

	// 可见
	for _, style := range []string{
		"",
		"color:red",
		"position:absolute; left:100px",
		"position:relative; left:-9999px", // **relative 不算**
		"position:static; left:-9999px",   // **static 不算**
	} {
		if reason := HiddenStyleReason(style); reason != "" {
			t.Errorf("%q 不该判隐藏：%q", style, reason)
		}
	}
}

// **位置条件不能省**。
func TestHiddenStyleReasonPositionGate(t *testing.T) {
	// static 下的负偏移是无效声明
	if reason := HiddenStyleReason("left:-9999px"); reason != "" {
		t.Fatalf("无 position 不该判隐藏：%q", reason)
	}
	// **absolute 下才判**
	if reason := HiddenStyleReason("position:absolute; left:-9999px"); reason == "" {
		t.Fatal("有 position 应判隐藏")
	}
}

func TestIsHiddenCSSStyle(t *testing.T) {
	if IsHiddenCSSStyle("display:none") != true {
		t.Fatal("应隐藏")
	}
	if IsHiddenCSSStyle("color:red") != false {
		t.Fatal("不该隐藏")
	}
}

// ---------- 元素判定 ----------

// **六条顺序**。
func TestShouldHideWebElement(t *testing.T) {
	// 1. 空标签 → 保留
	if ShouldHideWebElement(WebElementInput{}) {
		t.Fatal("空标签不该判隐藏")
	}

	// 2. 隐藏标签
	for tag := range WebHiddenTags {
		if !ShouldHideWebElement(WebElementInput{Tag: tag}) {
			t.Errorf("%q 应判隐藏", tag)
		}
	}
	// **大小写不敏感**
	if !ShouldHideWebElement(WebElementInput{Tag: "SCRIPT"}) {
		t.Fatal("大写也应判隐藏")
	}

	// 3. hidden 属性
	if !ShouldHideWebElement(WebElementInput{Tag: "div", HasHiddenAttr: true}) {
		t.Fatal("hidden 属性应判隐藏")
	}

	// 4. **aria-hidden**
	if !ShouldHideWebElement(WebElementInput{Tag: "div", AriaHidden: "true"}) {
		t.Fatal("aria-hidden 应判隐藏")
	}
	// **带空白**
	if !ShouldHideWebElement(WebElementInput{Tag: "div", AriaHidden: " TRUE "}) {
		t.Fatal("应去空白并小写")
	}
	// aria-hidden=false → 不隐藏
	if ShouldHideWebElement(WebElementInput{Tag: "div", AriaHidden: "false"}) {
		t.Fatal("false 不该判隐藏")
	}

	// 5. **input type=hidden**
	if !ShouldHideWebElement(WebElementInput{Tag: "input", InputType: "hidden"}) {
		t.Fatal("应判隐藏")
	}
	// 非 input 标签的 type 不算
	if ShouldHideWebElement(WebElementInput{Tag: "div", InputType: "hidden"}) {
		t.Fatal("非 input 不该判隐藏")
	}

	// 6. style
	if !ShouldHideWebElement(WebElementInput{Tag: "div", Style: "display:none"}) {
		t.Fatal("style 应判隐藏")
	}

	// 可见元素
	if ShouldHideWebElement(WebElementInput{
		Tag: "div", Style: "color:red",
	}) {
		t.Fatal("可见元素不该判隐藏")
	}
}

// 剥离标签判定。
func TestShouldStripWebTag(t *testing.T) {
	for _, tag := range WebStrippedTags {
		if !ShouldStripWebTag(tag) {
			t.Errorf("%q 应剥离", tag)
		}
	}
	// 大小写
	if !ShouldStripWebTag("SCRIPT") {
		t.Fatal("大写也应剥离")
	}
	// 不该剥离
	for _, tag := range []string{"div", "p", "span", ""} {
		if ShouldStripWebTag(tag) {
			t.Errorf("%q 不该剥离", tag)
		}
	}
}

// ---------- 截断 ----------

// **截断标记不占配额**。
func TestTruncateWebContent(t *testing.T) {
	// 不超限
	if got := TruncateWebContent("short", 100); got != "short" {
		t.Fatalf("不该改：%q", got)
	}

	// 恰好上限
	exact := strings.Repeat("a", 100)
	if got := TruncateWebContent(exact, 100); got != exact {
		t.Fatalf("恰好不该改")
	}

	// **超限：内容截到 100 + 标记**
	long := strings.Repeat("a", 200)
	got := TruncateWebContent(long, 100)
	if !strings.HasPrefix(got, strings.Repeat("a", 100)) {
		t.Fatal("应保留前 100")
	}
	if !strings.HasSuffix(got, "\n[truncated]") {
		t.Fatalf("应有标记：%q", got[len(got)-20:])
	}
	// **总长是 100 + 12**
	if len([]rune(got)) != 100+len([]rune("\n[truncated]")) {
		t.Fatalf("标记不该占配额：%d", len([]rune(got)))
	}
}

// **按字符而不是字节**。
func TestTruncateWebContentRunes(t *testing.T) {
	chinese := strings.Repeat("中", 200)

	got := TruncateWebContent(chinese, 100)

	body := strings.SplitN(got, "\n[truncated]", 2)[0]
	if len([]rune(body)) != 100 {
		t.Fatalf("应按字符截断：%d", len([]rune(body)))
	}
}

// maxChars <= 0 用默认。
func TestTruncateWebContentDefault(t *testing.T) {
	got := TruncateWebContent("short", 0)

	if got != "short" {
		t.Fatalf("不该改：%q", got)
	}
}

// ---------- 跳转解码 ----------

// **两条规则**。
func TestDecodeWebRedirect(t *testing.T) {
	// **uddg 参数**
	href := "/l/?uddg=https%3A%2F%2Fexample.com%2Fpage&rut=abc"
	got := DecodeWebRedirect(href)
	if got != "https://example.com/page" {
		t.Fatalf("应解码：%q", got)
	}

	// **`+` 还原成空格**
	href = "?uddg=https%3A%2F%2Fexample.com%2Fa+b"
	got = DecodeWebRedirect(href)
	if !strings.Contains(got, "a b") {
		t.Fatalf("应还原 +：%q", got)
	}

	// **协议相对链接**
	if got := DecodeWebRedirect("//example.com/x"); got != "https://example.com/x" {
		t.Fatalf("应补协议：%q", got)
	}

	// 普通链接原样
	if got := DecodeWebRedirect("https://example.com"); got != "https://example.com" {
		t.Fatalf("应原样：%q", got)
	}

	// 空
	if got := DecodeWebRedirect(""); got != "" {
		t.Fatalf("应是空：%q", got)
	}
}

// uddg 为空值的边界。
func TestDecodeWebRedirectEmptyUddg(t *testing.T) {
	got := DecodeWebRedirect("/l/?uddg=")

	// 空 uddg 返回空串（源实现的行为）
	if got != "" {
		t.Fatalf("应是空：%q", got)
	}
}

// ---------- 描述 ----------

func TestDescribeWebHiddenReason(t *testing.T) {
	// 可见
	if got := DescribeWebHiddenReason(WebElementInput{Tag: "div"}); !strings.Contains(got, "visible") {
		t.Fatalf("应说可见：%q", got)
	}

	// 按标签
	desc := DescribeWebHiddenReason(WebElementInput{Tag: "script"})
	if !strings.Contains(desc, "hidden by tag") {
		t.Fatalf("应说标签：%q", desc)
	}

	// 按属性
	desc = DescribeWebHiddenReason(WebElementInput{Tag: "div", HasHiddenAttr: true})
	if !strings.Contains(desc, "hidden attribute") {
		t.Fatalf("应说属性：%q", desc)
	}

	// 按 style
	desc = DescribeWebHiddenReason(WebElementInput{Tag: "div", Style: "display:none"})
	if !strings.Contains(desc, "hidden by style") {
		t.Fatalf("应说样式：%q", desc)
	}
}

func TestDescribeWebFetch(t *testing.T) {
	desc := DescribeWebFetch("https://example.com", 200, 1234)

	for _, expected := range []string{"example.com", "200", "1234"} {
		if !strings.Contains(desc, expected) {
			t.Errorf("应含 %q：%q", expected, desc)
		}
	}
}

func TestFormatWebFetchResult(t *testing.T) {
	result := FormatWebFetchResult("https://x", 200, "text/html", "content")

	// **四个键**
	if len(result) != 4 {
		t.Fatalf("应有 4 个键：%d", len(result))
	}
	if result["status_code"] != 200 {
		t.Fatalf("状态码不对：%v", result["status_code"])
	}
}

// ---------- 端到端 ----------

// 一次抓取的完整内容处理链。
func TestWebContentEndToEnd(t *testing.T) {
	// 1. **结构性噪音剥离**
	if !ShouldStripWebTag("nav") {
		t.Fatal("nav 应剥离")
	}

	// 2. **提示注入载体识别**
	injection := WebElementInput{
		Tag:   "div",
		Style: "position:absolute; left:-9999px",
	}
	if !ShouldHideWebElement(injection) {
		t.Fatal("移出视口的内容应剔除")
	}
	desc := DescribeWebHiddenReason(injection)
	if !strings.Contains(desc, "left") {
		t.Fatalf("应指出具体原因：%q", desc)
	}

	// 3. 正常内容保留
	content := WebElementInput{Tag: "p", Style: "color:#333"}
	if ShouldHideWebElement(content) {
		t.Fatal("正常段落不该剔除")
	}

	// 4. 截断
	long := strings.Repeat("正", WebFetchMaxChars+1000)
	truncated := TruncateWebContent(long, WebFetchMaxChars)
	if !strings.HasSuffix(truncated, "\n[truncated]") {
		t.Fatal("应标记截断")
	}

	// 5. 结果形状
	result := FormatWebFetchResult("https://x", 200, "text/html", truncated)
	if result["content"] == "" {
		t.Fatal("应含内容")
	}
}

// `!important` 隐藏的完整链路。
//
// 这是最容易绕过检测的写法：不加 `!important` 的版本能被识别，
// 加了之后如果解析器不切掉它，`value == "none"` 就永远不成立。
func TestWebContentImportantEndToEnd(t *testing.T) {
	// **带 !important**
	element := WebElementInput{
		Tag:   "div",
		Style: "display: none !important",
	}
	if !ShouldHideWebElement(element) {
		t.Fatal("`display:none !important` 应被识别")
	}

	// 对照：普通写法
	if !ShouldHideWebElement(WebElementInput{Tag: "div", Style: "display:none"}) {
		t.Fatal("普通写法应被识别")
	}

	// **解析结果确认**
	declarations := ParseStyleDeclarations("display: none !important")
	if declarations["display"] != "none" {
		t.Fatalf("值应是 none：%q", declarations["display"])
	}
}

// 搜索引擎结果链接的完整链。
func TestWebSearchRedirectEndToEnd(t *testing.T) {
	redirects := map[string]string{
		"/l/?uddg=https%3A%2F%2Fgo.dev%2Fdoc": "https://go.dev/doc",
		"//go.dev/x":                          "https://go.dev/x",
		"https://direct.example/":             "https://direct.example/",
	}

	for href, want := range redirects {
		if got := DecodeWebRedirect(href); got != want {
			t.Errorf("%q 应得 %q：%q", href, want, got)
		}
	}
}
