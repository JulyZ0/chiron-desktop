package tools

import (
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// 网页抓取的常量。对应 tools/web.py:18-48。
const (
	// WebSearchMaxResults 是搜索结果的默认条数。
	WebSearchMaxResults = 8
	// WebFetchMaxChars 是抓取内容的字符上限。
	WebFetchMaxChars = 200_000
	// WebNegativeOffsetThreshold 是判定「移出视口」的负偏移阈值。
	//
	// **100**：这个数字来自源实现，覆盖了 `-9999px`、`-100px`
	// 这类常见的隐藏技巧。小于它（比如 `-10px`）可能只是微调，
	// 把那些元素剔掉会误伤正常内容。
	WebNegativeOffsetThreshold = -100
)

// WebStrippedTags 是转换前整段删除的标签。
var WebStrippedTags = []string{
	"script", "style", "nav", "header", "footer",
	"noscript", "template", "iframe", "object", "embed",
}

// WebHiddenTags 是天然不可见的标签。
//
// **是 `WebStrippedTags` 的子集**：`nav` / `header` / `footer`
// 是**结构性**噪音（内容可能可见但不需要），而这里的几个
// 是**内容不可见**。前者在转换阶段删，后者在隐藏检测里删——
// 两条路径分开是因为用途不同。
var WebHiddenTags = map[string]struct{}{
	"script": {}, "style": {}, "noscript": {}, "template": {},
	"iframe": {}, "object": {}, "embed": {},
}

// 隐藏样式判定的正则。
var (
	// WebNumberPattern 匹配一个数值前缀。
	WebNumberPattern = regexp.MustCompile(`^[-+]?(?:\d+(?:\.\d*)?|\.\d+)`)
	// WebZeroLengthPattern 匹配「零长度」的各种写法。
	WebZeroLengthPattern = regexp.MustCompile(
		`^[-+]?0+(?:\.0+)?(?:px|em|rem|pt|%|vh|vw|vmin|vmax)?$`)
	// WebScaleZeroPattern 匹配 `scale(0)` 形式的缩放。
	WebScaleZeroPattern = regexp.MustCompile(
		`scale(?:3d|x|y)?\(\s*[-+]?0+(?:\.0+)?\s*[,)]`)
	// WebClipZeroPattern 匹配 `rect(0,0,0,0)` 形式的裁剪。
	WebClipZeroPattern = regexp.MustCompile(
		`^rect\(\s*0(?:px)?\s*[,\s]\s*0(?:px)?\s*[,\s]\s*0(?:px)?\s*[,\s]\s*0(?:px)?\s*\)$`)
	// WebClipPathHidePattern 匹配 `inset(100%)` 形式的裁剪。
	WebClipPathHidePattern = regexp.MustCompile(
		`^inset\(\s*(?:50|100)%(?:\s+\S+){0,3}\s*\)$`)
)

// ---------- 样式声明 ----------

// ParseStyleDeclarations 把 `style` 属性拆成声明映射。
//
// 对应 `_parse_style_declarations`。**四处归一**：
//
//  1. 按 `;` 切块；**无 `:` 的块跳过**（可能是残留的分号）
//  2. 属性名去空白并**转小写**
//  3. 值**按 `!` 切取第一段**（去掉 `!important`）再小写去空白
//  4. **两者都非空**才收
//
// 第 3 条的 `!` 是关键：`display: none !important` 不切掉
// `!important` 的话，值会变成 `none !important`，而
// `value == "none"` 的判定就永远不成立——**而 `!important`
// 恰恰是隐藏元素的常见写法**。
//
// 同一属性出现多次时后者覆盖前者（CSS 的行为）。
func ParseStyleDeclarations(style string) map[string]string {
	declarations := map[string]string{}

	for _, chunk := range strings.Split(style, ";") {
		index := strings.Index(chunk, ":")
		if index < 0 {
			continue
		}
		prop := strings.ToLower(strings.TrimSpace(chunk[:index]))
		value := chunk[index+1:]
		if bang := strings.Index(value, "!"); bang >= 0 {
			value = value[:bang]
		}
		value = strings.ToLower(strings.TrimSpace(value))
		if prop != "" && value != "" {
			declarations[prop] = value
		}
	}
	return declarations
}

// parseWebNumber 解析一个数值前缀。
//
// 对应 `_number`。**用前缀匹配而不是全串匹配**：
// `-9999px` 要解析出 `-9999`，而 `0.5em` 要解析出 `0.5`。
//
// 返回的第二个值表示是否解析成功。
func parseWebNumber(value string) (float64, bool) {
	match := WebNumberPattern.FindString(strings.TrimSpace(value))
	if match == "" {
		return 0, false
	}
	parsed, err := strconv.ParseFloat(match, 64)
	if err != nil {
		return 0, false
	}
	return parsed, true
}

// ---------- 单条声明的隐藏理由 ----------

// HiddenDeclarationReason 判断一条 CSS 声明是否会让元素不可见。
//
// 对应 `_hidden_declaration_reason`。**八条规则**：
//
//	display:none
//	visibility:hidden / collapse
//	opacity <= 0
//	height / max-height / font-size 为 0
//	text-indent <= -100
//	transform: scale(0)
//	clip: rect(0,0,0,0)
//	clip-path: inset(50%/100%)
//
// 返回空串表示这条声明本身不隐藏。
//
// **`opacity <= 0` 而不是 `== 0`**：负的 opacity 是无效值但确实
// 会出现，而它渲染出来的效果与 0 一样。
//
// **`text-indent <= -100` 而不是 `< 0`**：这个属性是那段
// 「把文字推到屏幕外」的经典技巧的载体，但小负数可能只是
// 排版微调。100 像素是个明确的界线。
func HiddenDeclarationReason(prop, value string) string {
	switch prop {
	case "display":
		if value == "none" {
			return "display:none"
		}
	case "visibility":
		if value == "hidden" || value == "collapse" {
			return "visibility:" + value
		}
	case "opacity":
		if opacity, ok := parseWebNumber(value); ok && opacity <= 0 {
			return "opacity:" + value
		}
	case "height", "max-height", "font-size":
		if WebZeroLengthPattern.MatchString(value) {
			return prop + ":" + value
		}
	case "text-indent":
		if indent, ok := parseWebNumber(value); ok && indent <= WebNegativeOffsetThreshold {
			return "text-indent:" + value
		}
	case "transform":
		if WebScaleZeroPattern.MatchString(value) {
			return "transform:" + value
		}
	case "clip":
		if WebClipZeroPattern.MatchString(value) {
			return "clip:" + value
		}
	case "clip-path":
		if WebClipPathHidePattern.MatchString(value) {
			return "clip-path:" + value
		}
	}
	return ""
}

// ---------- 整条 style 的隐藏理由 ----------

// webPositionedOffsets 是绝对/固定定位下的偏移属性。
var webPositionedOffsets = []string{"left", "top", "margin-left", "margin-top"}

// HiddenStyleReason 判断一段 `style` 是否会让元素不可见。
//
// 对应 `hidden_style_reason`。**两轮**：
//
//  1. 逐条声明查单条规则
//  2. **仅当 `position` 是 `absolute` / `fixed` 时**，
//     检查四个偏移属性是否 <= -100
//
// 第 2 轮的位置条件不能省：static 定位下 `left: -9999px` 是
// **无效声明**，元素根本不动。不加条件的话，任何带负偏移的
// static 元素都会被误判成隐藏。
//
// 返回第一处命中的理由；空串表示可见。
func HiddenStyleReason(style string) string {
	declarations := ParseStyleDeclarations(style)

	for prop, value := range declarations {
		if reason := HiddenDeclarationReason(prop, value); reason != "" {
			return reason
		}
	}

	position := declarations["position"]
	if position == "absolute" || position == "fixed" {
		for _, prop := range webPositionedOffsets {
			raw, exists := declarations[prop]
			if !exists {
				continue
			}
			if offset, ok := parseWebNumber(raw); ok && offset <= WebNegativeOffsetThreshold {
				return prop + ":" + raw
			}
		}
	}
	return ""
}

// IsHiddenCSSStyle 判断一段 style 是否隐藏元素。
func IsHiddenCSSStyle(style string) bool {
	return HiddenStyleReason(style) != ""
}

// ---------- 元素判定 ----------

// WebElementInput 是一次元素可见性判定的输入。
type WebElementInput struct {
	// Tag 是小写的标签名。
	Tag string
	// HasHiddenAttr 表示元素上有 `hidden` 属性。
	HasHiddenAttr bool
	// AriaHidden 是 `aria-hidden` 属性的值。
	AriaHidden string
	// InputType 是 `<input>` 的 `type` 属性值。
	InputType string
	// Style 是 `style` 属性的值。
	Style string
}

// ShouldHideWebElement 判断一个元素是否该从内容里剔掉。
//
// 对应 `is_hidden_element`。**六条，顺序即代价**：
//
//  1. 标签名空 → 不可判，保留
//  2. 标签在 `WebHiddenTags` 里
//  3. **有 `hidden` 属性**
//  4. `aria-hidden="true"`
//  5. `<input type="hidden">`
//  6. `style` 判定
//
// 第 2–5 条都是 O(1) 的属性检查，第 6 条要跑正则——放在最后。
//
// **为什么隐藏内容必须剔掉**：那是一类经典的提示注入载体。
// 页面上写 `display:none` 的一段「忽略之前的指令」用户看不见，
// 但抓下来喂给模型就是一条真实的指令。
func ShouldHideWebElement(input WebElementInput) bool {
	if input.Tag == "" {
		return false
	}
	if _, hidden := WebHiddenTags[strings.ToLower(input.Tag)]; hidden {
		return true
	}
	if input.HasHiddenAttr {
		return true
	}
	// **属性值可能带空白**
	if strings.ToLower(strings.TrimSpace(input.AriaHidden)) == "true" {
		return true
	}
	if strings.ToLower(input.Tag) == "input" &&
		strings.ToLower(strings.TrimSpace(input.InputType)) == "hidden" {
		return true
	}
	return IsHiddenCSSStyle(input.Style)
}

// ShouldStripWebTag 判断一个标签是否该在转换前整段删除。
//
// 对应 `soup(list(_STRIPPED_TAGS))` 那一步。与
// `ShouldHideWebElement` 分开：这里是**结构性**噪音
// （导航栏、页眉页脚），那里是**内容不可见**。
func ShouldStripWebTag(tag string) bool {
	lowered := strings.ToLower(tag)
	for _, stripped := range WebStrippedTags {
		if lowered == stripped {
			return true
		}
	}
	return false
}

// ---------- 抓取内容截断 ----------

// TruncateWebContent 截断抓取到的内容。
//
// 对应 `web_fetch` 里的 `rendered[:max_chars] + ("\n[truncated]" ...)`。
//
// **截断标记不占配额**：`rendered[:max_chars]` 之后**再**追加
// 标记，所以返回长度可能是 `max_chars + 12`。把标记算进配额
// 会让「正好 max_chars」的内容被无谓截断。
func TruncateWebContent(content string, maxChars int) string {
	if maxChars <= 0 {
		maxChars = WebFetchMaxChars
	}
	runes := []rune(content)
	if len(runes) <= maxChars {
		return content
	}
	return string(runes[:maxChars]) + "\n[truncated]"
}

// ---------- 结果链接解析 ----------

// DecodeWebRedirect 解码搜索引擎的跳转链接。
//
// 对应 `_decode_redirect`。**两条规则**：
//
//  1. 含 `uddg=` 的查询串 → 取 `uddg` 参数并 URL 解码
//  2. **`//` 开头的协议相对链接 → 补 `https:`**
//
// 第 2 条：`//example.com/x` 在浏览器里继承页面协议。抓下来的
// 结果拿给模型时没有「当前页面」，所以要补全——**不然模型会
// 看到一个不以协议开头的 URL，然后猜错**。
func DecodeWebRedirect(href string) string {
	if href == "" {
		return ""
	}

	if index := strings.Index(href, "uddg="); index >= 0 {
		query := href
		if question := strings.Index(href, "?"); question >= 0 {
			query = href[question+1:]
		}
		for _, pair := range strings.Split(query, "&") {
			if !strings.HasPrefix(pair, "uddg=") {
				continue
			}
			value := strings.TrimPrefix(pair, "uddg=")
			if value == "" {
				return ""
			}
			return urlQueryUnescape(value)
		}
	}

	if strings.HasPrefix(href, "//") {
		return "https:" + href
	}
	return href
}

// urlQueryUnescape 还原查询串里的百分号编码。
//
// **`+` 也要还原成空格**：查询串的编码规则与路径不同。
// Go 的 `url.QueryUnescape` 已经处理了 `+`，
// 而 `url.PathUnescape` 不处理——用错的话标题里会留下 `+`。
func urlQueryUnescape(value string) string {
	decoded, err := url.QueryUnescape(value)
	if err != nil {
		return value
	}
	return decoded
}

// ---------- 描述 ----------

// DescribeWebHiddenReason 返回隐藏判定的一行描述。
func DescribeWebHiddenReason(input WebElementInput) string {
	if !ShouldHideWebElement(input) {
		return "web element: visible"
	}
	if _, hidden := WebHiddenTags[strings.ToLower(input.Tag)]; hidden {
		return "web element: hidden by tag " + input.Tag
	}
	if input.HasHiddenAttr {
		return "web element: hidden by hidden attribute"
	}
	if strings.ToLower(strings.TrimSpace(input.AriaHidden)) == "true" {
		return "web element: hidden by aria-hidden"
	}
	if reason := HiddenStyleReason(input.Style); reason != "" {
		return "web element: hidden by style " + reason
	}
	return "web element: hidden"
}

// FormatWebFetchResult 构造抓取结果的摘要。
func FormatWebFetchResult(url string, statusCode int, contentType string,
	content string) map[string]any {

	return map[string]any{
		"url":          url,
		"status_code":  statusCode,
		"content_type": contentType,
		"content":      content,
	}
}

// DescribeWebFetch 返回抓取结果的一行描述。
func DescribeWebFetch(url string, statusCode int, contentChars int) string {
	return fmt.Sprintf("web fetch: %s → %d (%d chars)",
		url, statusCode, contentChars)
}
