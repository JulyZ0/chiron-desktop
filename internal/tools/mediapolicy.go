package tools

import (
	"encoding/base64"
	"fmt"
	"path/filepath"
	"strings"
)

// 媒体的常量。对应 tools/media.py:19-27 / 82。
const (
	// MediaMaxAssetBytes 是单个资产的大小上限。
	MediaMaxAssetBytes = 32 * 1024 * 1024
	// MediaMaxNameChars 是资产名的字符上限。
	MediaMaxNameChars = 200
	// MediaMaxTagsTotalChars 是标签总长的字符上限。
	MediaMaxTagsTotalChars = 200
	// MediaMaxTagChars 是单个标签的字符上限。
	MediaMaxTagChars = 48
	// MediaMaxCategoryChars 是分类名的字符上限。
	MediaMaxCategoryChars = 48
	// MediaMaxPathDepth 是路径深度上限。
	MediaMaxPathDepth = 16
	// MediaMaxDownloadSize 是下载的大小上限。
	MediaMaxDownloadSize = 100 * 1024 * 1024

	// MediaTypeImage 是图片类型。
	MediaTypeImage = "image"
	// MediaTypeVideo 是视频类型。
	MediaTypeVideo = "video"
	// MediaTypeAudio 是音频类型。
	MediaTypeAudio = "audio"
	// MediaTypeDocument 是文档类型。
	MediaTypeDocument = "document"
	// MediaTypeFile 是普通文件类型。
	MediaTypeFile = "file"
	// MediaTypeText 是文本类型。
	MediaTypeText = "text"

	// MediaDefaultFilename 是文件名清洗后的兜底。
	MediaDefaultFilename = "image"
	// MediaFilenameMaxChars 是文件名清洗后的长度上限。
	MediaFilenameMaxChars = 48
	// MediaErrorTextMaxChars 是网关错误文本的长度上限。
	MediaErrorTextMaxChars = 200
	// MediaOctetStream 是未知二进制类型的 MIME。
	MediaOctetStream = "application/octet-stream"
	// MediaPlainText 是未知文本类型的 MIME。
	MediaPlainText = "text/plain"
)

// MediaAssetTypes 是合法的资产类型。
var MediaAssetTypes = []string{
	MediaTypeImage, MediaTypeVideo, MediaTypeAudio,
	MediaTypeDocument, MediaTypeFile, MediaTypeText,
}

// MediaExtToType 把扩展名映射到资产类型。
var MediaExtToType = map[string]string{
	".png": MediaTypeImage, ".jpg": MediaTypeImage, ".jpeg": MediaTypeImage,
	".gif": MediaTypeImage, ".webp": MediaTypeImage, ".bmp": MediaTypeImage,
	".svg": MediaTypeImage, ".ico": MediaTypeImage, ".tif": MediaTypeImage,
	".tiff": MediaTypeImage,

	".mp4": MediaTypeVideo, ".mov": MediaTypeVideo, ".webm": MediaTypeVideo,
	".avi": MediaTypeVideo, ".mkv": MediaTypeVideo,

	".mp3": MediaTypeAudio, ".wav": MediaTypeAudio, ".m4a": MediaTypeAudio,
	".flac": MediaTypeAudio, ".ogg": MediaTypeAudio, ".aac": MediaTypeAudio,

	".pdf": MediaTypeDocument, ".doc": MediaTypeDocument, ".docx": MediaTypeDocument,
	".xls": MediaTypeDocument, ".xlsx": MediaTypeDocument, ".ppt": MediaTypeDocument,
	".pptx": MediaTypeDocument, ".odt": MediaTypeDocument, ".ods": MediaTypeDocument,
	".odp": MediaTypeDocument, ".rtf": MediaTypeDocument, ".epub": MediaTypeDocument,

	".txt": MediaTypeText, ".md": MediaTypeText, ".markdown": MediaTypeText,
	".csv": MediaTypeText, ".tsv": MediaTypeText, ".json": MediaTypeText,
	".yaml": MediaTypeText, ".yml": MediaTypeText, ".xml": MediaTypeText,
	".log": MediaTypeText, ".html": MediaTypeText, ".htm": MediaTypeText,
	".css": MediaTypeText, ".sql": MediaTypeText, ".toml": MediaTypeText,
	".ini": MediaTypeText, ".conf": MediaTypeText, ".env": MediaTypeText,
	".py": MediaTypeText, ".js": MediaTypeText, ".ts": MediaTypeText,
	".jsx": MediaTypeText, ".tsx": MediaTypeText, ".vue": MediaTypeText,
	".go": MediaTypeText, ".java": MediaTypeText, ".c": MediaTypeText,
	".h": MediaTypeText, ".cpp": MediaTypeText, ".rs": MediaTypeText,
	".rb": MediaTypeText, ".php": MediaTypeText, ".sh": MediaTypeText,
}

// MediaExtToMIME 把扩展名映射到 MIME 类型。
var MediaExtToMIME = map[string]string{
	".docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
	".xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
	".pptx": "application/vnd.openxmlformats-officedocument.presentationml.presentation",
	".pdf":  "application/pdf",
	".png":  "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg",
	".gif": "image/gif", ".webp": "image/webp", ".svg": "image/svg+xml",
	".bmp": "image/bmp",
	".mp3": "audio/mpeg", ".wav": "audio/wav", ".m4a": "audio/mp4",
	".flac": "audio/flac",
	".mp4":  "video/mp4", ".webm": "video/webm",
	".csv": "text/csv", ".json": "application/json", ".md": "text/markdown",
	".txt": "text/plain", ".html": "text/html", ".xml": "application/xml",
}

// ---------- 类型推断 ----------

// InferMediaMIME 按文件名推断 MIME。
//
// 对应 `_infer_mime`。**查不到表时按 binary 二分**：
//
//	binary → application/octet-stream
//	否则 → text/plain
//
// 二分而不是一律 octet-stream：把一段纯文本标成二进制会让
// 前端拒绝预览它。
func InferMediaMIME(name string, binary bool) string {
	ext := strings.ToLower(filepath.Ext(name))
	if mime, known := MediaExtToMIME[ext]; known {
		return mime
	}
	if binary {
		return MediaOctetStream
	}
	return MediaPlainText
}

// InferMediaAssetType 按 MIME 与文件名推断资产类型。
//
// 对应 `_infer_asset_type`。**四段优先级**：
//
//  1. `image/` / `video/` / `audio/` 前缀
//  2. MIME 里含 `pdf` / `document` / `officedocument` / `oasis`
//  3. **扩展名查表**
//  4. `text/` 或含 `json` / `xml`
//
// 兜底：**有 MIME → file，无 MIME → text**。
//
// 那个兜底是保守选择：MIME 完全缺失时按文本处理，把未知内容
// 当文本至少能看；当 `file` 会让前端拒绝预览。
func InferMediaAssetType(mime, name string) string {
	lowered := strings.ToLower(mime)

	for _, prefix := range []struct{ prefix, kind string }{
		{"image/", MediaTypeImage},
		{"video/", MediaTypeVideo},
		{"audio/", MediaTypeAudio},
	} {
		if strings.HasPrefix(lowered, prefix.prefix) {
			return prefix.kind
		}
	}

	for _, marker := range []string{"pdf", "document", "officedocument", "oasis"} {
		if strings.Contains(lowered, marker) {
			return MediaTypeDocument
		}
	}

	ext := strings.ToLower(filepath.Ext(name))
	if kind, known := MediaExtToType[ext]; known {
		return kind
	}

	if strings.HasPrefix(lowered, "text/") ||
		strings.Contains(lowered, "json") || strings.Contains(lowered, "xml") {
		return MediaTypeText
	}

	if lowered == "" {
		return MediaTypeText
	}
	return MediaTypeFile
}

// IsValidMediaAssetType 判断一个类型是否合法。
func IsValidMediaAssetType(assetType string) bool {
	for _, known := range MediaAssetTypes {
		if assetType == known {
			return true
		}
	}
	return false
}

// ---------- 网关错误 ----------

// GatewayErrorText 从一次失败响应里提取错误文本。
//
// 对应 `_gateway_error_text`。**两步**：
//
//  1. 响应是 JSON 对象 → 依次试 `error` / `message` / `detail`，
//     取第一个**非空字符串**
//  2. 都不行 → 退回响应体文本
//
// 第 1 步的三个键是不同服务端的惯例，取第一个非空而不是
// 把它们拼起来——拼接会让同一条错误在不同服务上读起来不同。
// 末尾都截到 200 字符。
func GatewayErrorText(body map[string]any, fallback string) string {
	for _, key := range []string{"error", "message", "detail"} {
		if value, ok := body[key].(string); ok {
			if trimmed := strings.TrimSpace(value); trimmed != "" {
				return truncateMediaText(trimmed, MediaErrorTextMaxChars)
			}
		}
	}
	return truncateMediaText(strings.TrimSpace(fallback), MediaErrorTextMaxChars)
}

// truncateMediaText 按字符截断。
func truncateMediaText(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit])
}

// ---------- base64 ----------

// DecodeMediaBase64 解码 base64 内容。
//
// 对应 `_decode_base64`。**三步**：
//
//  1. **去掉所有空白**
//  2. 空 → 错误
//  3. 先严格解码；**失败则去掉原有 padding 再按 4 的倍数补齐**
//     走 URL-safe 解码
//
// 第 3 步的 `rstrip("=")` 在补齐之前是关键：`abc==` 先补成
// `abc====` 再解码会失败。去掉原有 padding 才是对的。
//
// 两条路径覆盖了两种常见情况：标准 base64（带正确 padding）
// 与 URL-safe base64（可能带 `-_` 且 padding 被省略）。
func DecodeMediaBase64(raw string) ([]byte, error) {
	compact := strings.Join(strings.Fields(raw), "")
	if compact == "" {
		return nil, fmt.Errorf("content_base64 is empty")
	}

	if decoded, err := base64.StdEncoding.DecodeString(compact); err == nil {
		return decoded, nil
	}

	// **先去掉原有 padding 再补齐**
	unpadded := strings.TrimRight(compact, "=")
	padding := (4 - len(unpadded)%4) % 4
	padded := unpadded + strings.Repeat("=", padding)

	decoded, err := base64.URLEncoding.DecodeString(padded)
	if err != nil {
		return nil, fmt.Errorf("content_base64 is not valid base64: %w", err)
	}
	return decoded, nil
}

// ---------- 标签 ----------

// NormalizeMediaTags 归一标签列表。
//
// 对应 `_normalize_tags`。**四步**：
//
//  1. 每个标签去空白后截到 48 字符
//  2. 空 或 已存在 → 跳过
//  3. `extra = len(tag) + (1 if 已有标签 else 0)` ——
//     **第一个标签不算分隔符的 1 字节**
//  4. `total + extra > 200` → **break，不是 continue**
//
// 第 4 步用 break 而不是 continue：总量超了之后**后面更短的
// 标签也不收**。continue 会让长标签被跳过而短标签继续进来，
// 结果依赖标签顺序，用户看到的标签集不可预测。
//
// 第 3 步的 `+1` 让「200 字符」这个上限精确可预测——它算的是
// 最终拼接串的长度（含逗号分隔符）。
func NormalizeMediaTags(tags []string) []string {
	out := make([]string, 0, len(tags))
	total := 0

	for _, raw := range tags {
		tag := truncateMediaText(strings.TrimSpace(raw), MediaMaxTagChars)
		if tag == "" || containsMediaTag(out, tag) {
			continue
		}
		extra := len([]rune(tag))
		if len(out) > 0 {
			extra++
		}
		if total+extra > MediaMaxTagsTotalChars {
			break
		}
		out = append(out, tag)
		total += extra
	}
	return out
}

// containsMediaTag 判断标签是否已在列表里。
func containsMediaTag(tags []string, target string) bool {
	for _, tag := range tags {
		if tag == target {
			return true
		}
	}
	return false
}

// ---------- 文件名 ----------

// SanitizeMediaFilename 把一段提示词清洗成文件名。
//
// 对应 `_sanitize_filename`。**三步，顺序固定**：
//
//  1. 删掉所有不在 `[a-zA-Z0-9 _-]` 里的字符
//  2. **把连续空白换成 `_`**
//  3. 截到 48 字符；**空则用 `image`**
//
// 第 1 步在第 2 步之前：反过来的话先产生的 `_` 会被第 1 步的
// 保留规则留下，而原本的空白也已经没了——结果一样但中间态
// 不同。先删后换保证「空白 → `_`」这条规则看到的是原始空白。
//
// 中文提示词会被第 1 步整段删掉，于是落到兜底的 `image`。
// 那是刻意的：文件名要能跨平台安全使用。
func SanitizeMediaFilename(prompt string) string {
	var builder strings.Builder
	builder.Grow(len(prompt))
	for _, char := range prompt {
		if (char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z') ||
			(char >= '0' && char <= '9') || char == ' ' || char == '_' ||
			char == '-' {
			builder.WriteRune(char)
		}
	}

	// **连续空白 → 单个 `_`**
	var collapsed strings.Builder
	collapsed.Grow(builder.Len())
	inSpace := false
	for _, char := range builder.String() {
		if char == ' ' || char == '\t' || char == '\n' || char == '\r' ||
			char == '\v' || char == '\f' {
			if !inSpace {
				collapsed.WriteByte('_')
				inSpace = true
			}
			continue
		}
		inSpace = false
		collapsed.WriteRune(char)
	}

	name := truncateMediaText(collapsed.String(), MediaFilenameMaxChars)
	if name == "" {
		return MediaDefaultFilename
	}
	return name
}

// ---------- 工作区资产读取 ----------

// ReadMediaAssetInput 是资产读取判定所需的观测值。
type ReadMediaAssetInput struct {
	// Relative 是请求的相对路径。
	Relative string
	// SafeJoinErr 是路径校验的错误（空表示通过）。
	SafeJoinErr string
	// Exists 表示文件存在。
	Exists bool
	// IsDir 表示路径是目录。
	IsDir bool
	// StatErr 是取大小的错误。
	StatErr string
	// Size 是文件大小。
	Size int64
	// ReadErr 是读内容的错误。
	ReadErr string
	// Data 是读到的内容。
	Data []byte
}

// ReadMediaAsset 判定一次工作区资产读取。
//
// 对应 `_read_workspace_asset`。**六道，顺序即诊断质量**：
//
//  1. 路径逃出工作区
//  2. 文件不存在（**消息里给出下一步怎么做**）
//  3. 是目录
//  4. 取不到大小
//  5. 超过 32 MiB
//  6. 读失败
//
// 第 2 道的消息专门写了「先把它生成出来（比如用 execute_python）
// 再传相对路径」：模型最常犯的错是**直接传一个它以为存在的
// 路径**，只说「文件不存在」它会再传一次同样的路径。
func ReadMediaAsset(input ReadMediaAssetInput) ([]byte, string) {
	if input.SafeJoinErr != "" {
		return nil, "path is outside the sandbox workspace: " + input.SafeJoinErr
	}
	if !input.Exists {
		return nil, fmt.Sprintf(
			"no such file in the workspace: %q — generate it first (e.g. with "+
				"execute_python) and pass its path relative to the workspace",
			input.Relative)
	}
	if input.IsDir {
		return nil, fmt.Sprintf("%q is a directory; pass a single file", input.Relative)
	}
	if input.StatErr != "" {
		return nil, fmt.Sprintf("cannot stat %q: %s", input.Relative, input.StatErr)
	}
	if input.Size > MediaMaxAssetBytes {
		return nil, fmt.Sprintf("asset too large: %d bytes (max %d MB)",
			input.Size, MediaMaxAssetBytes/(1024*1024))
	}
	if input.ReadErr != "" {
		return nil, fmt.Sprintf("cannot read %q: %s", input.Relative, input.ReadErr)
	}
	return input.Data, ""
}

// ---------- 描述 ----------

// DescribeMediaAsset 返回一次资产推断的一行描述。
func DescribeMediaAsset(mime, assetType, name string) string {
	return fmt.Sprintf("media asset: type=%s mime=%s name=%s",
		assetType, mime, name)
}

// DescribeMediaTags 返回标签列表的一行描述。
func DescribeMediaTags(tags []string) string {
	if len(tags) == 0 {
		return "media tags: none"
	}
	total := 0
	for index, tag := range tags {
		total += len([]rune(tag))
		if index > 0 {
			total++
		}
	}
	return fmt.Sprintf("media tags: %d tag(s), %d/%d chars [%s]",
		len(tags), total, MediaMaxTagsTotalChars, strings.Join(tags, ","))
}
