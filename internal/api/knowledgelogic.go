package api

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// 知识库的常量。对应 api/knowledge.py:32-42。
const (
	// KBMaxUploadBytes 是单次上传的大小上限。
	//
	// **64 MiB**：知识库文档里最大的是扫描版 PDF。64 MiB 能容纳
	// 几百页的高清扫描，而更大的文件通常意味着上传错了东西
	// （视频、磁盘镜像）。
	KBMaxUploadBytes = 64 * 1024 * 1024
	// KBPreviewChars 是文本预览的默认字符数。
	KBPreviewChars = 10000
	// KBPreviewPageLimit 是分页预览的单页上限。
	//
	// **5000**：分页时用户会连续翻页，每页小一点响应更快。
	// 而首屏不分页时用 `KBPreviewChars`（10000）。
	KBPreviewPageLimit = 5000
	// KBPreviewMaxChars 是预览的绝对上限。
	//
	// **200000**：超过这个长度的文本已经没法在界面上读了，
	// 而把它全传过去只会卡住前端。
	KBPreviewMaxChars = 200_000
)

// KBTextPreviewSuffixes 是支持文本预览的扩展名。
var KBTextPreviewSuffixes = map[string]struct{}{
	".txt": {}, ".md": {}, ".csv": {}, ".json": {},
	".html": {}, ".htm": {}, ".log": {},
}

// KBAllowedVisibility 是合法的可见性取值。
var KBAllowedVisibility = []string{"public", "private", "tenant"}

// KBVisibility 的单个取值。
const (
	KBVisibilityPublic  = "public"
	KBVisibilityPrivate = "private"
	KBVisibilityTenant  = "tenant"
)

// ---------- 行归一 ----------

// KBRowEnabled 判断一行是否启用。
//
// 对应 `_row_enabled`。**缺省是启用**：
//
//	value 为 nil → true
//	其他         → 按真值判定
//
// `nil` 走了「启用」而不是「禁用」：数据库里没写这个字段说明
// 这条记录是在加这个字段之前创建的，而那些知识库一直是可用的。
// 把缺失当成禁用会让所有老知识库在上线后突然失效。
func KBRowEnabled(data map[string]any) bool {
	value, exists := data["enabled"]
	if !exists || value == nil {
		return true
	}
	return kbTruthy(value)
}

// kbTruthy 按 Python 的真值规则判断。
func kbTruthy(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case bool:
		return typed
	case string:
		return typed != ""
	case int:
		return typed != 0
	case int64:
		return typed != 0
	case float64:
		return typed != 0
	case []any:
		return len(typed) > 0
	case map[string]any:
		return len(typed) > 0
	default:
		return true
	}
}

// KBRowISO 把时间值格式化成字符串。
//
// 对应 `_iso`：`value.isoformat() if isinstance(datetime) else
// (str(value) if value else "")`。
//
// **三支，第三支用真值判断**：`0` 与空串都变成空串。这与
// 「nil 变空串」不同——一个 `created_at: 0` 也会消失。源实现
// 就是这个语义，保持它：前端对空串显示「未记录」，对 `"0"`
// 会显示一个荒谬的日期。
func KBRowISO(value any) string {
	if value == nil {
		return ""
	}
	if moment, ok := value.(time.Time); ok {
		return moment.Format(time.RFC3339Nano)
	}
	if !kbTruthy(value) {
		return ""
	}
	return fmt.Sprint(value)
}

// KBMaybeJSON 解码一个可能是 JSON 文本的列值。
//
// 对应 `_maybe_json`。**四支**：
//
//	map / slice      → 原样
//	**非空字符串**   → 尝试解析，失败 nil
//	其他（含空串）   → nil
//
// 与 `DecodeJSONColumn` 的差别：那边把空串也交给 JSON 解析器
// （结果是 nil），这边显式排除空串。结果一样，但源实现分开
// 写了两个函数——一个是通用的列解码，一个是知识库专用的。
func KBMaybeJSON(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		return typed
	case []any:
		return typed
	case string:
		if typed == "" {
			return nil
		}
		var decoded any
		if err := json.Unmarshal([]byte(typed), &decoded); err != nil {
			return nil
		}
		return decoded
	default:
		return nil
	}
}

// KBSerializeKB 序列化一个知识库行。
//
// 对应 `_serialize_kb`。**十六个字段，三处细节**：
//
//   - `enabled` 走 `KBRowEnabled`（缺省启用）
//   - `index_model` / `chat_model` 来自配置里的模型覆盖
//   - `description` / `error_message` 的 nil 变空串（不是 null）
//
// 后者的意义：前端对 `description` 直接渲染，null 会显示成
// 「null」字样。
func KBSerializeKB(data map[string]any, indexModel, chatModel string) map[string]any {
	if data == nil {
		data = map[string]any{}
	}
	return map[string]any{
		"id":               kbText(data["id"]),
		"name":             kbText(data["name"]),
		"description":      kbText(data["description"]),
		"provider":         kbText(data["provider"]),
		"visibility":       kbText(data["visibility"]),
		"status":           kbText(data["status"]),
		"enabled":          KBRowEnabled(data),
		"document_count":   kbDefaultInt(data["document_count"], 0),
		"total_size_bytes": kbDefaultInt(data["total_size_bytes"], 0),
		"credits_consumed": kbDefaultInt(data["credits_consumed"], 0),
		"error_message":    kbText(data["error_message"]),
		"index_model":      indexModel,
		"chat_model":       chatModel,
		"config":           KBMaybeJSON(data["config"]),
		"created_at":       KBRowISO(data["created_at"]),
		"updated_at":       KBRowISO(data["updated_at"]),
	}
}

// KBSerializeDoc 序列化一个文档行。
//
// 对应 `_serialize_doc`。**十二个字段**，与 KB 同构的归一规则。
func KBSerializeDoc(data map[string]any) map[string]any {
	if data == nil {
		data = map[string]any{}
	}
	return map[string]any{
		"id":                kbText(data["id"]),
		"knowledge_base_id": kbText(data["knowledge_base_id"]),
		"name":              kbText(data["name"]),
		"file_type":         kbText(data["file_type"]),
		"file_size_bytes":   kbDefaultInt(data["file_size_bytes"], 0),
		"page_count":        kbDefaultInt(data["page_count"], 0),
		"status":            kbText(data["status"]),
		"pageindex_doc_id":  kbText(data["pageindex_doc_id"]),
		"error_message":     kbText(data["error_message"]),
		"metadata":          KBMaybeJSON(data["metadata"]),
		"created_at":        KBRowISO(data["created_at"]),
		"updated_at":        KBRowISO(data["updated_at"]),
	}
}

// kbText 把值转成字符串，nil 变空串。
func kbText(value any) string {
	if value == nil {
		return ""
	}
	if text, ok := value.(string); ok {
		return text
	}
	return fmt.Sprint(value)
}

// kbDefaultInt 把值转成整数，失败用默认值。
func kbDefaultInt(value any, fallback int) int {
	switch typed := value.(type) {
	case int:
		return typed
	case int64:
		return int(typed)
	case float64:
		return int(typed)
	case string:
		var parsed int
		if _, err := fmt.Sscanf(strings.TrimSpace(typed), "%d", &parsed); err != nil {
			return fallback
		}
		return parsed
	default:
		return fallback
	}
}

// ---------- MIME 推断 ----------

// kbContentTypes 是扩展名到 MIME 的映射。
var kbContentTypes = map[string]string{
	"pdf":  "application/pdf",
	"docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
	"doc":  "application/msword",
	"pptx": "application/vnd.openxmlformats-officedocument.presentationml.presentation",
	"txt":  "text/plain",
	"md":   "text/markdown",
}

// KBContentType 推断一个文档的 MIME 类型。
//
// 对应 `_content_type`。**两步归一，一处容易忽略**：
//
//  1. **`file_type` 优先**，它为空才从文件名取后缀
//  2. 取后缀的方式是 `name.rsplit(".", 1)[-1]` —— **没有点时
//     返回整个 name**
//
// 第 2 条的行为：`name = "README"` → suffix = `"readme"` →
// 不在映射里 → 兜底 `application/octet-stream`。结果正确
// （无扩展名的文件确实是二进制流），但过程值得注意：
// **它不会返回空串**。
//
// 第 1 条优先 `file_type`：上传时客户端会显式给类型，
// 那个值比从文件名猜的更可靠（文件名可能被改过）。
//
// 兜底是 `application/octet-stream` 而不是空串：HTTP 响应
// 需要一个合法的 Content-Type，空串会让浏览器按自己的猜测处理。
func KBContentType(name, fileType string) string {
	suffix := fileType
	if suffix == "" {
		// **没有点时 rsplit 返回整个 name**
		if index := strings.LastIndex(name, "."); index >= 0 {
			suffix = name[index+1:]
		} else {
			suffix = name
		}
	}
	suffix = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(suffix)), ".")

	if mime, exists := kbContentTypes[suffix]; exists {
		return mime
	}
	return "application/octet-stream"
}

// ---------- 预览窗口 ----------

// KBPreviewWindowResult 是一个预览窗口。
type KBPreviewWindowResult struct {
	Content string
	Offset  int
	// NextOffset 是下一页的起始位置。
	NextOffset int
	// EOF 表示已经看到末尾。
	EOF bool
	// TotalChars 是全文长度。
	TotalChars int
	// PreviewTruncated 表示内容在 hardCap 处被截断。
	PreviewTruncated bool
}

// KBPreviewWindow 计算一个预览窗口。
//
// 对应 `_preview_window`。**六步，三处边界**：
//
//  1. `offset` 与 `limit` **都为 nil** → 首屏：从 0 开始，整页
//     就取 `hardCap`
//  2. 否则：`start = max(0, offset)`，`size = max(1, min(limit, PageLimit))`
//  3. `start` 夹到 `total`
//  4. `end = min(start + size, total)`
//  5. **`atCap = total >= hardCap`** —— 用**全文长度**与上限比，
//     不是窗口长度
//  6. **`eof = 内容为空 或 (end >= total 且 未 atCap)`**
//
// 第 5 步与第 6 步的关系是这里最微妙的地方：**`previewTruncated`
// 为真时 `eof` 永远为假**。因为那说明全文还有没显示的部分
// （被 hardCap 截断了），此时报「到底了」是错的——用户会以为
// 文档就这么点内容。
//
// `size` 的下限是 **1** 而不是 0：`limit=0` 或负数会得到一个
// 零长度窗口，然后 `end == start`，前端会陷入无限翻页循环。
func KBPreviewWindow(text string, offset, limit *int, hardCap int) KBPreviewWindowResult {
	total := utf8.RuneCountInString(text)

	start := 0
	size := hardCap
	if offset != nil || limit != nil {
		if offset != nil && *offset > 0 {
			start = *offset
		}
		if limit == nil {
			size = KBPreviewPageLimit
		} else {
			size = *limit
			if size > KBPreviewPageLimit {
				size = KBPreviewPageLimit
			}
			if size < 1 {
				size = 1
			}
		}
	}

	if start > total {
		start = total
	}
	end := start + size
	if end > total {
		end = total
	}

	runes := []rune(text)
	content := string(runes[start:end])

	atCap := total >= hardCap
	eof := content == "" || (end >= total && !atCap)

	return KBPreviewWindowResult{
		Content:          content,
		Offset:           start,
		NextOffset:       end,
		EOF:              eof,
		TotalChars:       total,
		PreviewTruncated: atCap,
	}
}

// Dict 转成对外字典。
func (r KBPreviewWindowResult) Dict() map[string]any {
	return map[string]any{
		"content":           r.Content,
		"offset":            r.Offset,
		"next_offset":       r.NextOffset,
		"eof":               r.EOF,
		"total_chars":       r.TotalChars,
		"preview_truncated": r.PreviewTruncated,
	}
}

// ---------- 预览文本 ----------

// KBPreviewOutcome 是一次文本预览的结果。
type KBPreviewOutcome struct {
	// Text 是提取出的文本。
	Text string
	// Note 是给用户看的说明（空表示没有）。
	Note string
}

// KBSuffixOf 从 fileType 或文件名里取后缀（带点）。
//
// 对应 `_preview_text` 里 `suffix.lstrip('.') or '未知'` 的
// 逆向：预览函数收到的是带点的后缀。
func KBSuffixOf(name, fileType string) string {
	raw := fileType
	if raw == "" {
		if index := strings.LastIndex(name, "."); index >= 0 {
			raw = name[index:]
		} else {
			raw = name
		}
	}
	raw = strings.ToLower(strings.TrimSpace(raw))
	if raw == "" {
		return ""
	}
	if !strings.HasPrefix(raw, ".") {
		return "." + raw
	}
	return raw
}

// KBPreviewText 从原始字节里提取预览文本。
//
// 对应 `_preview_text`。**三支**：
//
//  1. 文本类后缀 → 解码
//  2. **非 PDF** → 不支持的说明
//  3. PDF → 交给提取器（这里只处理「提取不出」的两种结论）
//
// 第 1 支的**两步截断**很关键：
//
//	raw[:maxChars*4].decode("utf-8", "replace")[:maxChars]
//
// 先按字节截到 4 倍，再按字符截到目标值。**UTF-8 最多 4 字节/
// 字符**，所以 4 倍字节一定够解码出 maxChars 个字符。
//
// 为什么要先截字节：一个 50 MB 的日志文件全量解码会占几百 MB
// 内存，而我们只要前一万个字符。
//
// `pdfExtracted` 是 PDF 提取的结果（调用方负责实际提取）。
// 传空串表示没提取到文本——那通常是扫描件。
func KBPreviewText(suffix string, raw []byte, maxChars int,
	pdfExtracted string) KBPreviewOutcome {

	if maxChars <= 0 {
		maxChars = KBPreviewChars
	}

	if _, isText := KBTextPreviewSuffixes[suffix]; isText {
		// **先按字节截到 4 倍**
		byteCap := maxChars * 4
		if len(raw) > byteCap {
			raw = raw[:byteCap]
		}
		decoded := strings.ToValidUTF8(string(raw), "\uFFFD")
		runes := []rune(decoded)
		if len(runes) > maxChars {
			decoded = string(runes[:maxChars])
		}
		return KBPreviewOutcome{Text: decoded}
	}

	// **非 PDF 一律不支持**
	if suffix != ".pdf" {
		kind := strings.TrimPrefix(suffix, ".")
		if kind == "" {
			kind = "未知"
		}
		return KBPreviewOutcome{
			Note: fmt.Sprintf("该文件类型（%s）暂不支持文本预览，可下载查看。", kind),
		}
	}

	if strings.TrimSpace(pdfExtracted) == "" {
		return KBPreviewOutcome{
			Note: "PDF 未提取到文本（可能是扫描件，需要 OCR 才能预览）。",
		}
	}
	return KBPreviewOutcome{Text: pdfExtracted}
}

// ---------- 描述 ----------

// DescribeKBPreviewWindow 返回预览窗口的一行描述。
func DescribeKBPreviewWindow(result KBPreviewWindowResult) string {
	return fmt.Sprintf("kb preview: %d..%d of %d chars (eof=%v, truncated=%v)",
		result.Offset, result.NextOffset, result.TotalChars,
		result.EOF, result.PreviewTruncated)
}

// DescribeKBContentType 返回 MIME 推断的一行描述。
func DescribeKBContentType(name, fileType string) string {
	return fmt.Sprintf("kb content type: %q (%s) → %s",
		name, fileType, KBContentType(name, fileType))
}
