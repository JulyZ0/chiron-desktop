package tools

import (
	"encoding/base64"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

// 媒体资产的常量。对应 media.py:19-25 与 82。
const (
	// MaxAssetBytes 是单个资产的大小上限（32MB）。
	MaxAssetBytes = 32 * 1024 * 1024
	// MaxNameChars 是资产名的字符上限。
	MaxNameChars = 200
	// MaxTagsTotalChars 是全部标签的总字符上限。
	//
	// 200：标签用于检索，太长会让索引膨胀且检索效果变差。
	MaxTagsTotalChars = 200
	// MaxTagChars 是单个标签的字符上限。
	MaxTagChars = 48
	// MaxCategoryChars 是分类名的字符上限。
	MaxCategoryChars = 48
	// MaxPathDepth 是资产路径的深度上限。
	//
	// 16 层：正常分类不会这么深，超了说明是异常输入。
	MaxPathDepth = 16
	// MaxDownloadSize 是下载的大小上限（100MB）。
	MaxDownloadSize = 100 * 1024 * 1024
)

// AssetTypes 是六种资产类型。对应 ASSET_TYPES。
var AssetTypes = []string{"image", "video", "audio", "document", "file", "text"}

// ExtToType 是扩展名到资产类型的映射。对应 _EXT_TO_TYPE。
var ExtToType = map[string]string{
	// 图片
	".png": "image", ".jpg": "image", ".jpeg": "image", ".gif": "image", ".webp": "image",
	".bmp": "image", ".svg": "image", ".ico": "image", ".tif": "image", ".tiff": "image",
	// 视频
	".mp4": "video", ".mov": "video", ".webm": "video", ".avi": "video", ".mkv": "video",
	// 音频
	".mp3": "audio", ".wav": "audio", ".m4a": "audio", ".flac": "audio", ".ogg": "audio",
	".aac": "audio",
	// 文档
	".pdf": "document", ".doc": "document", ".docx": "document", ".xls": "document",
	".xlsx": "document", ".ppt": "document", ".pptx": "document", ".odt": "document",
	".ods": "document", ".odp": "document", ".rtf": "document", ".epub": "document",
	// 文本
	".txt": "text", ".md": "text", ".markdown": "text", ".csv": "text", ".tsv": "text",
	".json": "text", ".yaml": "text", ".yml": "text", ".xml": "text", ".log": "text",
	".html": "text", ".htm": "text", ".css": "text", ".sql": "text", ".toml": "text",
	".ini": "text", ".conf": "text", ".env": "text",
	".py": "text", ".js": "text", ".ts": "text", ".jsx": "text", ".tsx": "text",
	".vue": "text", ".go": "text", ".java": "text", ".c": "text", ".h": "text",
	".cpp": "text", ".rs": "text", ".rb": "text", ".php": "text", ".sh": "text",
}

// ExtToMIME 是扩展名到 MIME 的映射。对应 _EXT_TO_MIME。
var ExtToMIME = map[string]string{
	".docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
	".xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
	".pptx": "application/vnd.openxmlformats-officedocument.presentationml.presentation",
	".pdf":  "application/pdf",
	".png":  "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif",
	".webp": "image/webp", ".svg": "image/svg+xml", ".bmp": "image/bmp",
	".mp3": "audio/mpeg", ".wav": "audio/wav", ".m4a": "audio/mp4", ".flac": "audio/flac",
	".mp4": "video/mp4", ".webm": "video/webm",
	".csv": "text/csv", ".json": "application/json", ".md": "text/markdown",
	".txt": "text/plain", ".html": "text/html", ".xml": "application/xml",
}

// InferMIME 按扩展名推断 MIME。
//
// 对应 _infer_mime。推不出来时用 `application/octet-stream`（二进制）
// 或 `text/plain`（文本）。**binary 参数是必须的**：同一个未知扩展名，
// 内容可能是文本也可能是二进制，只有调用方知道。
func InferMIME(name string, binary bool) string {
	ext := strings.ToLower(filepath.Ext(name))
	if mime, ok := ExtToMIME[ext]; ok {
		return mime
	}
	if binary {
		return "application/octet-stream"
	}
	return "text/plain"
}

// InferAssetType 按 MIME 与扩展名推断资产类型。
//
// 对应 _infer_asset_type。**判断顺序很重要**：
//
//  1. MIME 主类型前缀（`image/` 等）——最可靠
//  2. MIME 里含 pdf / document / officedocument / oasis
//     ——覆盖 Office 与 PDF 的长 MIME
//  3. 扩展名映射——MIME 缺失时的后备
//  4. MIME 是文本类（text/ json xml）——覆盖没有映射的文本格式
//  5. 兜底：有 MIME 就是 file，没 MIME 就是 text
func InferAssetType(mime, name string) string {
	lower := strings.ToLower(mime)

	// 第 1 道：MIME 主类型
	for _, rule := range []struct{ prefix, kind string }{
		{"image/", "image"},
		{"video/", "video"},
		{"audio/", "audio"},
	} {
		if strings.HasPrefix(lower, rule.prefix) {
			return rule.kind
		}
	}

	// 第 2 道：文档类 MIME 的关键词
	for _, keyword := range []string{"pdf", "document", "officedocument", "oasis"} {
		if strings.Contains(lower, keyword) {
			return "document"
		}
	}

	// 第 3 道：扩展名
	ext := strings.ToLower(filepath.Ext(name))
	if kind, ok := ExtToType[ext]; ok {
		return kind
	}

	// 第 4 道：文本类 MIME
	if strings.HasPrefix(lower, "text/") ||
		strings.Contains(lower, "json") ||
		strings.Contains(lower, "xml") {
		return "text"
	}

	// 第 5 道：兜底
	if lower != "" {
		return "file"
	}
	return "text"
}

// DecodeBase64 解码 base64 内容。
//
// 对应 _decode_base64。**两级容错**：
//
//  1. 标准 base64（先去空白——模型常在长 base64 里插换行）
//  2. 失败则按 urlsafe 变体解码并补 padding
//
// 第 2 级的理由：data URL 里的 base64 有两种变体
// （`+/` 与 `-_`），且 padding 可能被省略。模型生成的字符串
// 经常不完全规范，一次解码失败就报错太脆。
func DecodeBase64(raw string) ([]byte, error) {
	// 去掉所有空白字符
	compact := strings.Join(strings.Fields(raw), "")
	if compact == "" {
		return nil, fmt.Errorf("content_base64 is empty")
	}

	if data, err := base64.StdEncoding.DecodeString(compact); err == nil {
		return data, nil
	}

	// 后备：urlsafe + 补 padding
	padded := strings.TrimRight(compact, "=")
	if remainder := len(padded) % 4; remainder != 0 {
		padded += strings.Repeat("=", 4-remainder)
	}

	data, err := base64.URLEncoding.DecodeString(padded)
	if err != nil {
		return nil, fmt.Errorf("base64 内容无法解码：%v", err)
	}
	return data, nil
}

// NormalizeTags 归一化标签列表。
//
// 对应 _normalize_tags。四处处理：
//   - 单个标签截断到 48 字符
//   - 去重（保留首次出现）
//   - 总长限制 200 字符（**含分隔符**）
//   - 超总长时**停止添加而不是截断最后一个标签**
//
// 最后一处的理由：半个标签比没有标签更糟——它会污染检索。
func NormalizeTags(tags []string) []string {
	out := make([]string, 0, len(tags))
	total := 0

	for _, raw := range tags {
		tag := strings.TrimSpace(raw)
		// 按 rune 截断
		if runes := []rune(tag); len(runes) > MaxTagChars {
			tag = string(runes[:MaxTagChars])
		}
		if tag == "" {
			continue
		}

		// 去重
		duplicate := false
		for _, existing := range out {
			if existing == tag {
				duplicate = true
				break
			}
		}
		if duplicate {
			continue
		}

		extra := len([]rune(tag))
		if len(out) > 0 {
			extra++ // 分隔符占一个字符
		}
		if total+extra > MaxTagsTotalChars {
			break
		}

		out = append(out, tag)
		total += extra
	}
	return out
}

// sanitizePattern 匹配文件名里不允许的字符。
//
// 只留字母数字、空格、下划线、连字符。
var sanitizePattern = regexp.MustCompile(`[^a-zA-Z0-9 _\-]`)

// whitespacePattern 匹配连续的空白。
var whitespacePattern = regexp.MustCompile(`\s+`)

// SanitizeFilename 把提示词变成安全的文件名。
//
// 对应 _sanitize_filename。三处：
//   - 只留字母数字空格下划线连字符
//   - 连续空白折叠成单个下划线
//   - 截到 48 字符，**空了就用 "image"**
//
// 最后一条是兜底：提示词全是中文时，过滤后什么都不剩，
// 没有兜底会生成一个空文件名的资产。
func SanitizeFilename(prompt string) string {
	name := sanitizePattern.ReplaceAllString(prompt, "")
	name = strings.TrimSpace(name)
	name = whitespacePattern.ReplaceAllString(name, "_")

	runes := []rune(name)
	if len(runes) > 48 {
		name = string(runes[:48])
	}
	if name == "" {
		return "image"
	}
	return name
}

// NormalizeCategory 归一化分类名。
//
// 与标签同样的截断规则，但分类只有一个。
func NormalizeCategory(category string) string {
	name := strings.TrimSpace(category)
	if runes := []rune(name); len(runes) > MaxCategoryChars {
		return string(runes[:MaxCategoryChars])
	}
	return name
}

// NormalizeAssetName 归一化资产名。
func NormalizeAssetName(name string) string {
	trimmed := strings.TrimSpace(name)
	if runes := []rune(trimmed); len(runes) > MaxNameChars {
		return string(runes[:MaxNameChars])
	}
	return trimmed
}

// ValidateAssetSize 校验资产大小。
func ValidateAssetSize(byteCount int) string {
	if byteCount <= 0 {
		return "asset content is empty"
	}
	if byteCount > MaxAssetBytes {
		return fmt.Sprintf("asset too large (%d bytes > %d bytes limit)",
			byteCount, MaxAssetBytes)
	}
	return ""
}

// ValidateDownloadSize 校验下载大小。
func ValidateDownloadSize(byteCount int) string {
	if byteCount > MaxDownloadSize {
		return fmt.Sprintf("download too large (%d bytes > %d bytes limit)",
			byteCount, MaxDownloadSize)
	}
	return ""
}

// ValidatePathDepth 校验资产路径的深度。
//
// 对应 MAX_PATH_DEPTH 的用途。**按分段数算**：
// `a/b/c` 是 3 层。
func ValidatePathDepth(path string) string {
	depth := 0
	for _, segment := range strings.FieldsFunc(path, func(char rune) bool {
		return char == '/' || char == '\\'
	}) {
		if segment != "" {
			depth++
		}
	}
	if depth > MaxPathDepth {
		return fmt.Sprintf("category path too deep (%d levels > %d)", depth, MaxPathDepth)
	}
	return ""
}

// IsValidAssetType 判断资产类型是否合法。
func IsValidAssetType(assetType string) bool {
	for _, known := range AssetTypes {
		if assetType == known {
			return true
		}
	}
	return false
}

// AssetRef 是一个资产引用。
type AssetRef struct {
	ID       string
	Name     string
	Type     string
	MIME     string
	Bytes    int
	URL      string
	Category string
	Tags     []string
}

// Dict 转成对外字典。
func (a AssetRef) Dict() map[string]any {
	tags := a.Tags
	if tags == nil {
		tags = []string{}
	}
	return map[string]any{
		"id":       a.ID,
		"name":     a.Name,
		"type":     a.Type,
		"mime":     a.MIME,
		"bytes":    a.Bytes,
		"url":      a.URL,
		"category": a.Category,
		"tags":     tags,
	}
}

// DescribeAsset 返回资产的一行摘要。
func DescribeAsset(asset AssetRef) string {
	return fmt.Sprintf("%s (%s, %d bytes)", asset.Name, asset.Type, asset.Bytes)
}

// WorkspaceAssetError 构造工作区资产读取失败的说明。
//
// 对应 _read_workspace_asset 里的三种错误。**给出可操作的指引**：
// 只说「文件不存在」会让模型反复重试，告诉它「先生成再传相对路径」
// 它才知道下一步做什么。
func WorkspaceAssetError(kind, target string) string {
	switch kind {
	case "outside":
		return fmt.Sprintf("path is outside the sandbox workspace: %s", target)
	case "missing":
		return fmt.Sprintf("no such file in the workspace: %q — generate it first "+
			"(e.g. with execute_python) and pass its path relative to the workspace", target)
	case "directory":
		return fmt.Sprintf("%q is a directory; pass a single file", target)
	default:
		return fmt.Sprintf("cannot read workspace asset: %s", target)
	}
}

// SniffBinaryAssetKind 判断扩展名是否属于二进制资产。
//
// 用于 InferMIME 的 binary 参数：图片/视频/音频/文档/压缩包
// 都是二进制，其余当文本。
func SniffBinaryAssetKind(name string) bool {
	assetType := InferAssetType("", name)
	switch assetType {
	case "image", "video", "audio", "document":
		return true
	default:
		return false
	}
}

// InferredAsset 返回 (MIME, 类型) 的组合推断。
//
// 便捷函数：大多数调用点两个都要。
func InferredAsset(name string) (string, string) {
	binary := SniffBinaryAssetKind(name)
	mime := InferMIME(name, binary)
	return mime, InferAssetType(mime, name)
}
