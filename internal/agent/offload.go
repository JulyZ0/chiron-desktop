package agent

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/media"
)

// 媒体下放的常量。对应 media_offload.py:12-14。
const (
	// DefaultOffloadMinBytes 是触发下放的最小字节数。
	//
	// 8KB：比这小的 data URL 留在上下文里不影响多少预算，
	// 而下放要落一次盘。
	DefaultOffloadMinBytes = 8 * 1024
	// MaxInlineBytes 是允许内联的最大字节数。
	//
	// 8MB：超过这个大小即使下放也不划算——解码本身就要占内存。
	MaxInlineBytes = 8 * 1024 * 1024
	// TruncationMark 是参数截断的标记。
	TruncationMark = "...(argument truncated)"
)

// dataURLPattern 匹配 base64 的 data URL。
//
// payload 至少 64 个字符：更短的多半是误匹配（比如文字里恰好
// 出现 "data:xxx;base64," 后面跟几个字符）。
var dataURLPattern = regexp.MustCompile(
	`data:([A-Za-z0-9][A-Za-z0-9.+-]*/[A-Za-z0-9.+-]+);base64,([A-Za-z0-9+/=]{64,})`)

// EscapeAttr 转义 HTML 属性值。
//
// 对应 _attr。**四个字符都要转**：媒体引用标签是 XML 形态，
// 属性值里的引号会提前闭合标签。
func EscapeAttr(value string) string {
	replacer := strings.NewReplacer(
		"&", "&amp;",
		`"`, "&quot;",
		"<", "&lt;",
		">", "&gt;",
	)
	return replacer.Replace(value)
}

// ExtensionFor 返回 MIME 对应的扩展名。
//
// 对应 _ext_for。未知类型用 .bin——比猜一个错的扩展名好。
func ExtensionFor(mime string) string {
	known := map[string]string{
		"image/png":       ".png",
		"image/jpeg":      ".jpg",
		"image/webp":      ".webp",
		"image/gif":       ".gif",
		"application/pdf": ".pdf",
		"audio/mpeg":      ".mp3",
		"audio/wav":       ".wav",
		"text/plain":      ".txt",
	}
	if ext, ok := known[mime]; ok {
		return ext
	}
	return ".bin"
}

// Base64ApproxBytes 估算 base64 payload 的原始字节数。
//
// 对应 `len(payload) * 3 // 4`。每 4 个 base64 字符编码 3 字节。
//
// 这是**估算**：末尾的 padding 会让实际值略小。用于决定
// "要不要下放"足够了，用于精确统计则不行。
func Base64ApproxBytes(payloadLength int) int {
	return payloadLength * 3 / 4
}

// DataURL 是解析出来的 data URL。
type DataURL struct {
	Mime    string
	Payload string
	// ApproxBytes 是从 payload 长度估算的原始字节数。
	ApproxBytes int
}

// FindDataURLs 找出文本里所有足够大的 data URL。
//
// 对应 _rewrite_text 里的 finditer 循环。**小于 minBytes 的跳过**：
// 小图留在上下文里比下放更划算。
func FindDataURLs(text string, minBytes int) []DataURL {
	if minBytes <= 0 {
		minBytes = DefaultOffloadMinBytes
	}
	if !strings.Contains(text, "data:") {
		return nil
	}

	matches := dataURLPattern.FindAllStringSubmatchIndex(text, -1)
	if len(matches) == 0 {
		return nil
	}

	out := make([]DataURL, 0, len(matches))
	for _, match := range matches {
		// match: [fullStart fullEnd mimeStart mimeEnd payloadStart payloadEnd]
		if len(match) < 6 {
			continue
		}
		mime := text[match[2]:match[3]]
		payload := text[match[4]:match[5]]
		approx := Base64ApproxBytes(len(payload))
		if approx < minBytes {
			continue
		}
		out = append(out, DataURL{Mime: mime, Payload: payload, ApproxBytes: approx})
	}
	return out
}

// 媒体引用的失败原因。
const (
	// OmitTooLarge 表示文件太大无法内联。
	OmitTooLarge = "too_large"
	// OmitInvalidBase64 表示 base64 解码失败。
	OmitInvalidBase64 = "invalid_base64"
	// OmitOffloadFailed 表示落盘失败。
	OmitOffloadFailed = "offload_failed"
)

// OmittedMediaTag 生成"媒体已省略"的标签。
//
// 对应 _offload_one 里的三个 `<media_omitted>` 分支。
// **每个分支都给具体原因**：模型看到 too_large 会改策略，
// 看到 invalid_base64 会意识到源数据坏了。
func OmittedMediaTag(reason, mime string, byteCount int) string {
	return fmt.Sprintf(`<media_omitted reason="%s" mime="%s" bytes="%d" />`,
		EscapeAttr(reason), EscapeAttr(mime), byteCount)
}

// MediaRefTag 生成"媒体引用"的标签。
//
// 对应 _offload_one 的成功分支。**带上工具提示**：
// 模型看到 tool="vision_analyze" 就知道该怎么继续看这张图。
func MediaRefTag(assetID, path, mime string, byteCount int) string {
	hint := "file_analyzer"
	if strings.HasPrefix(mime, "image/") {
		hint = "vision_analyze"
	}
	return fmt.Sprintf(`<media_ref id="%s" path="%s" mime="%s" bytes="%d" tool="%s" />`,
		EscapeAttr(assetID), EscapeAttr(path), EscapeAttr(mime), byteCount, hint)
}

// IsMediaRef 判断一段文本是不是媒体标签。
func IsMediaRef(text string) bool {
	trimmed := strings.TrimSpace(text)
	return strings.HasPrefix(trimmed, "<media_ref ") ||
		strings.HasPrefix(trimmed, "<media_omitted ")
}

// MediaPersister 负责把数据落盘。
//
// 返回 (assetID, url, 是否成功)。
type MediaPersister func(name string, data []byte, mime string) (string, string, bool)

// RewriteDataURL 把一条 data URL 转成媒体标签。
//
// 对应 _offload_one 的完整分支链：
//
//  1. 超过 MaxInlineBytes → too_large
//  2. base64 解码失败 → invalid_base64
//  3. 落盘失败 → offload_failed
//  4. 成功 → media_ref
func RewriteDataURL(mime, payload string, persister MediaPersister) string {
	approx := Base64ApproxBytes(len(payload))

	if approx > MaxInlineBytes {
		// 用估算值：真解码一遍才知道确切大小，但那样已经浪费了内存
		return OmittedMediaTag(OmitTooLarge, mime, approx)
	}

	data, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		// 留下痕迹但不猜内容
		return OmittedMediaTag(OmitInvalidBase64, mime, approx)
	}

	// 给视觉模型的图片先压到 MaxDim 内：超限图会超出模型输入上限。
	// Fit 对合法且不超限的图原样返回；压不动（格式不支持/像素超限）保持原图，
	// 落盘行为与之前一致。
	if media.IsAccepted(mime) {
		if fitted, fittedMime, fitErr := media.Fit(data, mime); fitErr == nil {
			data, mime = fitted, fittedMime
		}
	}

	if persister == nil {
		return OmittedMediaTag(OmitOffloadFailed, mime, len(data))
	}

	name := "inline-" + shortID() + ExtensionFor(mime)
	assetID, url, ok := persister(name, data, mime)
	if !ok {
		return OmittedMediaTag(OmitOffloadFailed, mime, len(data))
	}
	return MediaRefTag(assetID, url, mime, len(data))
}

// shortID 生成 8 位的短 ID。
//
// 对应 `uuid.uuid4().hex[:8]`。碰撞概率对文件名足够了
// （同一进程里的下放几乎不会撞）。
var idCounter struct {
	mu   chan struct{}
	next uint64
}

func init() {
	idCounter.mu = make(chan struct{}, 1)
}

func shortID() string {
	idCounter.mu <- struct{}{}
	idCounter.next++
	value := idCounter.next * 2654435761 // 黄金比例散列
	<-idCounter.mu
	return fmt.Sprintf("%08x", value&0xffffffff)
}

// RewriteText 替换文本里的 data URL。
//
// 对应 _rewrite_text。只替换足够大的；没有命中就返回原串
// （让调用方能判断"有没有变"）。
func RewriteText(text string, minBytes int, persister MediaPersister) string {
	if !strings.Contains(text, "data:") {
		return text
	}
	if minBytes <= 0 {
		minBytes = DefaultOffloadMinBytes
	}

	matches := dataURLPattern.FindAllStringSubmatchIndex(text, -1)
	if len(matches) == 0 {
		return text
	}

	var builder strings.Builder
	builder.Grow(len(text))
	cursor := 0
	hit := false

	for _, match := range matches {
		if len(match) < 6 {
			continue
		}
		mime := text[match[2]:match[3]]
		payload := text[match[4]:match[5]]
		if Base64ApproxBytes(len(payload)) < minBytes {
			continue
		}

		builder.WriteString(text[cursor:match[0]])
		builder.WriteString(RewriteDataURL(mime, payload, persister))
		cursor = match[1]
		hit = true
	}

	if !hit {
		return text
	}
	builder.WriteString(text[cursor:])
	return builder.String()
}

// OffloadMinBytesFor 归一化最小字节阈值。
func OffloadMinBytesFor(minBytes int) int {
	if minBytes <= 0 {
		return DefaultOffloadMinBytes
	}
	return minBytes
}

// VisionlessNote 生成"模型不支持图片"的提示。
//
// 对应 _visionless_note。**告诉模型该怎么做**（调用 vision_analyze），
// 而不只是说"看不了"。
func VisionlessNote(model string) string {
	return fmt.Sprintf(
		"[图片未交给模型：当前模型 %s 不支持图片输入。"+
			"如需理解图片内容，请调用 vision_analyze（传 image_url 或图片路径）。]",
		model)
}

// IsImagePart 判断消息块是不是图片。
func IsImagePart(part map[string]any) bool {
	image, ok := part["image_url"].(map[string]any)
	if !ok {
		return false
	}
	url, ok := image["url"].(string)
	return ok && url != ""
}

// AdaptImagesForModel 把图片块替换成提示文字（模型不支持视觉时）。
//
// 对应 adapt_images_for_model。**不支持视觉的模型收到图片块会报错**，
// 所以必须替换——而不是让它自己忽略。
func AdaptImagesForModel(messages []map[string]any, model string, supportsVision bool) []map[string]any {
	if supportsVision {
		return messages
	}

	note := VisionlessNote(model)
	out := make([]map[string]any, 0, len(messages))

	for _, message := range messages {
		blocks, ok := message["content"].([]any)
		if !ok {
			out = append(out, message)
			continue
		}

		parts := make([]any, 0, len(blocks))
		replaced := false
		for _, raw := range blocks {
			part, ok := raw.(map[string]any)
			if ok && IsImagePart(part) {
				parts = append(parts, map[string]any{"type": "text", "text": note})
				replaced = true
				continue
			}
			parts = append(parts, raw)
		}

		if replaced {
			copied := copyDict(message)
			copied["content"] = parts
			out = append(out, copied)
			continue
		}
		out = append(out, message)
	}
	return out
}

// TrimValues 递归截断值里的长字符串。
//
// 对应 _trim_values。**按 rune 截断**：Python 的 len 是字符数，
// 按字节算中文会被截掉三分之二。
func TrimValues(value any, budget int) any {
	switch typed := value.(type) {
	case string:
		runes := []rune(typed)
		if len(runes) > budget {
			return string(runes[:budget]) + TruncationMark
		}
		return typed
	case []any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, TrimValues(item, budget))
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, item := range typed {
			out[key] = TrimValues(item, budget)
		}
		return out
	default:
		return value
	}
}

// SkeletonJSON 生成参数的"骨架"版本。
//
// 对应 _skeleton。**四级降级**，每一级都比上一级信息更少
// 但更短：
//
//  1. 只截断每个字符串值到 limit/2 → 保留结构与部分内容
//  2. 只保留键名，值换成截断标记 → 保留结构
//  3. 只保留 `_keys` 列表 → 只保留有哪些字段
//  4. `{"_raw": 前缀, "_note": 标记}` → 只保留开头一点原文
//
// 每一级之后都检查长度，够了就停。这样可以保证**输出的长度
// 一定不超过 limit**（最后一级有兜底）。
func SkeletonJSON(raw string, limit int) string {
	if limit <= 0 {
		return raw
	}
	if len([]rune(raw)) <= limit {
		return raw
	}

	var parsed any
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return placeholderJSON(raw, limit)
	}

	// 第一级：截断值
	budget := limit / 2
	if budget < 64 {
		budget = 64
	}
	trimmed, err := marshalNoEscape(TrimValues(parsed, budget))
	if err == nil && len([]rune(trimmed)) <= limit {
		return trimmed
	}

	// 第二级与第三级：只对对象有意义
	if object, ok := parsed.(map[string]any); ok {
		skeleton := make(map[string]any, len(object))
		for key := range object {
			skeleton[key] = TruncationMark
		}
		if text, err := marshalNoEscape(skeleton); err == nil && len([]rune(text)) <= limit {
			return text
		}

		keys := make([]string, 0, len(object))
		for key := range object {
			keys = append(keys, key)
		}
		keysOnly := map[string]any{"_keys": keys, "_note": TruncationMark}
		if text, err := marshalNoEscape(keysOnly); err == nil && len([]rune(text)) <= limit {
			return text
		}
	}

	// 第四级：只保留原文前缀
	return placeholderJSON(raw, limit)
}

// placeholderJSON 生成 `{"_raw": 前缀, "_note": 标记}` 形态。
//
// 对应 _placeholder_json。**用收敛式迭代**：每次按超出的量
// 缩短前缀，最多 8 次。收敛而不是一次算准的原因：JSON 转义会
// 改变字符数（引号变 `\"`），没法直接算。
func placeholderJSON(raw string, limit int) string {
	build := func(keep int) string {
		runes := []rune(raw)
		if keep > len(runes) {
			keep = len(runes)
		}
		encoded, err := marshalNoEscape(map[string]any{
			"_raw":  string(runes[:keep]),
			"_note": TruncationMark,
		})
		if err != nil {
			return ""
		}
		return encoded
	}

	text := build(len([]rune(raw)))
	if len([]rune(text)) <= limit {
		return text
	}

	keep := len([]rune(raw)) - (len([]rune(text)) - limit)
	if keep < 0 {
		keep = 0
	}

	for i := 0; i < 8; i++ {
		text = build(keep)
		if len([]rune(text)) <= limit || keep == 0 {
			break
		}
		keep -= len([]rune(text)) - limit
		if keep < 0 {
			keep = 0
		}
	}

	if len([]rune(text)) <= limit {
		return text
	}
	return "{}"
}

// marshalNoEscape 序列化但不转义中文。
func marshalNoEscape(value any) (string, error) {
	buffer := &strings.Builder{}
	encoder := json.NewEncoder(buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return "", err
	}
	return strings.TrimSuffix(buffer.String(), "\n"), nil
}

// TruncateToolCallArguments 截断工具调用的参数。
//
// 对应 truncate_tool_call_arguments。只处理 assistant 消息里的
// tool_calls：那种消息的参数往往是完整的文件内容或大 JSON。
//
// limit <= 0 时不动（表示不限制）。
func TruncateToolCallArguments(messages []map[string]any, limit int) []map[string]any {
	if limit <= 0 {
		return messages
	}

	out := make([]map[string]any, 0, len(messages))

	for _, message := range messages {
		if role, _ := message["role"].(string); role != "assistant" {
			out = append(out, message)
			continue
		}

		calls, ok := message["tool_calls"].([]any)
		if !ok || len(calls) == 0 {
			out = append(out, message)
			continue
		}

		newCalls := make([]any, 0, len(calls))
		truncated := false
		for _, raw := range calls {
			call, ok := raw.(map[string]any)
			if !ok {
				newCalls = append(newCalls, raw)
				continue
			}
			args, ok := call["arguments"].(string)
			if !ok || len([]rune(args)) <= limit {
				newCalls = append(newCalls, raw)
				continue
			}

			copied := copyDict(call)
			copied["arguments"] = SkeletonJSON(args, limit)
			newCalls = append(newCalls, copied)
			truncated = true
		}

		if truncated {
			copied := copyDict(message)
			copied["tool_calls"] = newCalls
			out = append(out, copied)
			continue
		}
		out = append(out, message)
	}
	return out
}
