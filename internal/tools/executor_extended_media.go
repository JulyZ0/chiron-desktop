package tools

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/csv"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// -------------------- 媒体 / 多模态组 --------------------

const (
	// imageInlineLimit 是 read_image 内联 data URL 的体积上限。
	imageInlineLimit = 5 * 1024 * 1024
	// fileAnalyzerLimit 是 file_analyzer 读取远程文件的体积上限。
	fileAnalyzerLimit = 10 * 1024 * 1024
)

func (e *Executor) execMediaTool(ctx context.Context, name string, args map[string]any) map[string]any {
	switch name {
	case "read_image":
		return e.execReadImage(args)
	case "file_analyzer":
		return e.execFileAnalyzer(ctx, args)
	case "media_create":
		return e.execMediaCreate(ctx, args)
	case "vision_analyze":
		return e.execVisionAnalyze(ctx, args)
	case "image_generate":
		return e.execImageGenerate(ctx, args)
	case "speech_to_text":
		return e.execSpeechToText(ctx, args)
	case "text_to_speech":
		return e.execTextToSpeech(ctx, args)
	case "video_analyze":
		return e.execVideoAnalyze(ctx, args)
	}
	return toolError("unknown media tool: %s", name)
}

// resolveReadable 解析工作区路径并读取文件。
func (e *Executor) resolveReadable(rel string) (string, []byte, error) {
	target, err := e.Resolve(rel)
	if err != nil {
		return "", nil, fmt.Errorf("path escapes sandbox: %s", rel)
	}
	data, readErr := os.ReadFile(target)
	if readErr != nil {
		return target, nil, readErr
	}
	return target, data, nil
}

// imageDataURL 把图片字节转成 data URL。
func imageDataURL(mime string, data []byte) string {
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data)
}

// imageDimensions 从文件头解析宽高（PNG/JPEG/GIF/WebP/BMP）。
func imageDimensions(data []byte) (int, int, bool) {
	if len(data) >= 24 && bytes.Equal(data[1:4], []byte("PNG")) {
		return int(binary.BigEndian.Uint32(data[16:20])), int(binary.BigEndian.Uint32(data[20:24])), true
	}
	if len(data) >= 10 && (string(data[0:6]) == "GIF87a" || string(data[0:6]) == "GIF89a") {
		return int(binary.LittleEndian.Uint16(data[6:8])), int(binary.LittleEndian.Uint16(data[8:10])), true
	}
	if len(data) >= 2 && data[0] == 0xFF && data[1] == 0xD8 {
		for index := 2; index+9 < len(data); {
			if data[index] != 0xFF {
				index++
				continue
			}
			marker := data[index+1]
			if marker == 0xD8 || marker == 0xD9 {
				index += 2
				continue
			}
			length := int(binary.BigEndian.Uint16(data[index+2 : index+4]))
			if length < 2 {
				break
			}
			if (marker >= 0xC0 && marker <= 0xCF) && marker != 0xC4 && marker != 0xC8 && marker != 0xCC {
				if index+9 < len(data) {
					height := int(binary.BigEndian.Uint16(data[index+5 : index+7]))
					width := int(binary.BigEndian.Uint16(data[index+7 : index+9]))
					return width, height, true
				}
			}
			index += 2 + length
		}
	}
	if len(data) >= 30 && string(data[0:4]) == "RIFF" && string(data[8:12]) == "WEBP" {
		chunk := string(data[12:16])
		switch chunk {
		case "VP8X":
			width := int(data[24]) | int(data[25])<<8 | int(data[26])<<16
			height := int(data[27]) | int(data[28])<<8 | int(data[29])<<16
			return width + 1, height + 1, true
		case "VP8 ":
			if len(data) >= 30 {
				return int(binary.LittleEndian.Uint16(data[26:28]) & 0x3FFF), int(binary.LittleEndian.Uint16(data[28:30]) & 0x3FFF), true
			}
		case "VP8L":
			if len(data) >= 25 {
				bits := binary.LittleEndian.Uint32(data[21:25])
				return int(bits&0x3FFF) + 1, int((bits>>14)&0x3FFF) + 1, true
			}
		}
	}
	if len(data) >= 26 && string(data[0:2]) == "BM" {
		width := int(int32(binary.LittleEndian.Uint32(data[18:22])))
		height := int(int32(binary.LittleEndian.Uint32(data[22:26])))
		return width, height, true
	}
	return 0, 0, false
}

// execReadImage 读取图片元信息并可内联 data URL 供视觉模型使用。
func (e *Executor) execReadImage(args map[string]any) map[string]any {
	rel := stringArg(args, "path", stringArg(args, "image_path", ""))
	if rel == "" {
		return toolError("path is required")
	}
	target, data, err := e.resolveReadable(rel)
	if err != nil {
		return toolError("%v", err)
	}
	mime := InferMIME(target, true)
	width, height, known := imageDimensions(data)
	result := map[string]any{
		"path":       filepath.ToSlash(rel),
		"mime":       mime,
		"bytes":      len(data),
		"inline":     len(data) <= imageInlineLimit,
		"asset_type": InferAssetType(mime, target),
	}
	if known {
		result["width"] = width
		result["height"] = height
	}
	if len(data) <= imageInlineLimit {
		result["data_url"] = imageDataURL(mime, data)
	}
	return result
}

// execFileAnalyzer 按文件类型做结构化分析。
func (e *Executor) execFileAnalyzer(ctx context.Context, args map[string]any) map[string]any {
	source := strings.TrimSpace(stringArg(args, "file_url", stringArg(args, "path", "")))
	if source == "" {
		return toolError("file_url is required")
	}
	data, mime, name, err := e.readAnalyzerSource(source)
	if err != nil {
		return toolError("%v", err)
	}
	ext := strings.ToLower(filepath.Ext(name))
	result := map[string]any{"source": source, "name": filepath.Base(name), "mime": mime, "bytes": len(data)}

	switch {
	case strings.HasPrefix(mime, "image/"):
		result["kind"] = "image"
		if width, height, ok := imageDimensions(data); ok {
			result["width"] = width
			result["height"] = height
		}
		if e.Deps != nil && e.Deps.Vision != nil {
			prompt := stringArg(args, "prompt", "描述这张图片的内容、文字与关键信息。")
			if description, visionErr := e.Deps.Vision(ctx, imageDataURL(mime, data), prompt, stringArg(args, "detail", "auto")); visionErr == nil {
				result["description"] = description
			} else {
				result["vision_error"] = visionErr.Error()
			}
		}
	case strings.HasPrefix(mime, "text/") || isTextExtension(ext) || utf8.Valid(data):
		result["kind"] = "text"
		text := string(data)
		result["lines"] = strings.Count(text, "\n") + 1
		result["words"] = len(strings.Fields(text))
		result["chars"] = utf8.RuneCountInString(text)
		result["head"] = clipRunes(text, 4000)
		if ext == ".csv" {
			rows, columns, header := parseCSV(text, 100)
			result["csv_rows"] = rows
			result["csv_columns"] = columns
			result["csv_header"] = header
		}
	case ext == ".xlsx":
		result["kind"] = "spreadsheet"
		result["sheets"] = extractXLSXText(data)
	case ext == ".pdf":
		result["kind"] = "pdf"
		result["extracted_text"] = clipRunes(extractPDFText(data), 8000)
	default:
		result["kind"] = "binary"
		result["note"] = "二进制文件仅返回元信息；如需内容请用 vision_analyze 或专门工具。"
	}
	return result
}

// readAnalyzerSource 读取本地或 HTTP 文件。
func (e *Executor) readAnalyzerSource(source string) ([]byte, string, string, error) {
	if strings.HasPrefix(source, "http://") || strings.HasPrefix(source, "https://") {
		client := &http.Client{Timeout: 30 * time.Second}
		response, err := client.Get(source)
		if err != nil {
			return nil, "", "", fmt.Errorf("download failed: %w", err)
		}
		defer func() { _ = response.Body.Close() }()
		if response.StatusCode < 200 || response.StatusCode >= 300 {
			return nil, "", "", fmt.Errorf("download failed: HTTP %d", response.StatusCode)
		}
		data, err := io.ReadAll(io.LimitReader(response.Body, fileAnalyzerLimit+1))
		if err != nil {
			return nil, "", "", err
		}
		if len(data) > fileAnalyzerLimit {
			return nil, "", "", fmt.Errorf("file too large (>%d bytes)", fileAnalyzerLimit)
		}
		mime := response.Header.Get("Content-Type")
		if mime == "" {
			mime = http.DetectContentType(data)
		}
		name := path.Base(response.Request.URL.Path)
		return data, mime, name, nil
	}
	target, data, err := e.resolveReadable(source)
	if err != nil {
		return nil, "", "", err
	}
	if len(data) > fileAnalyzerLimit {
		return nil, "", "", fmt.Errorf("file too large (>%d bytes)", fileAnalyzerLimit)
	}
	return data, InferMIME(target, true), target, nil
}

// isTextExtension 判断常见文本扩展名。
func isTextExtension(ext string) bool {
	switch ext {
	case ".txt", ".md", ".markdown", ".json", ".yaml", ".yml", ".toml", ".xml",
		".html", ".css", ".scss", ".js", ".ts", ".tsx", ".jsx", ".go", ".py",
		".rs", ".java", ".kt", ".cs", ".c", ".h", ".cpp", ".hpp", ".sh", ".ps1",
		".sql", ".ini", ".cfg", ".conf", ".log", ".csv", ".tsv":
		return true
	}
	return false
}

// clipRunes 按 rune 截断并标注。
func clipRunes(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + fmt.Sprintf("\n... [%d chars truncated]", len(runes)-limit)
}

// parseCSV 返回行数、列数与前 3 行。
func parseCSV(text string, maxRows int) (int, int, []string) {
	reader := csv.NewReader(strings.NewReader(text))
	reader.FieldsPerRecord = -1
	rows := 0
	columns := 0
	header := make([]string, 0, 3)
	for {
		record, err := reader.Read()
		if err != nil {
			break
		}
		rows++
		if len(record) > columns {
			columns = len(record)
		}
		if len(header) < 3 {
			header = append(header, strings.Join(record, " | "))
		}
		if rows >= maxRows {
			break
		}
	}
	return rows, columns, header
}

// extractXLSXText 用标准库解压 xlsx 并抽取共享字符串与单元格值。
func extractXLSXText(data []byte) map[string]any {
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return map[string]any{"error": err.Error()}
	}
	shared := make([]string, 0, 64)
	values := make([]string, 0, 256)
	for _, file := range reader.File {
		switch {
		case strings.HasSuffix(file.Name, "sharedStrings.xml"):
			raw, readErr := readZipFile(file, 2*1024*1024)
			if readErr != nil {
				continue
			}
			decoder := xml.NewDecoder(bytes.NewReader(raw))
			for {
				token, tokenErr := decoder.Token()
				if tokenErr != nil {
					break
				}
				if start, ok := token.(xml.StartElement); ok && start.Name.Local == "t" {
					var text string
					if decodeErr := decoder.DecodeElement(&text, &start); decodeErr == nil {
						shared = append(shared, text)
					}
				}
			}
		case strings.HasPrefix(file.Name, "xl/worksheets/") && strings.HasSuffix(file.Name, ".xml"):
			raw, readErr := readZipFile(file, 4*1024*1024)
			if readErr != nil {
				continue
			}
			for _, match := range regexp.MustCompile(`<v>([^<]*)</v>`).FindAllStringSubmatch(string(raw), -1) {
				value := match[1]
				if index, convErr := parseInt(value); convErr == nil && index >= 0 && index < len(shared) {
					value = shared[index]
				}
				values = append(values, value)
			}
		}
	}
	return map[string]any{
		"shared_strings": truncateStrings(shared, 100),
		"cell_values":    truncateStrings(values, 200),
		"sheet_count":    countSheets(reader),
	}
}

func readZipFile(file *zip.File, limit int64) ([]byte, error) {
	opened, err := file.Open()
	if err != nil {
		return nil, err
	}
	defer func() { _ = opened.Close() }()
	return io.ReadAll(io.LimitReader(opened, limit))
}

func countSheets(reader *zip.Reader) int {
	count := 0
	for _, file := range reader.File {
		if strings.HasPrefix(file.Name, "xl/worksheets/") && strings.HasSuffix(file.Name, ".xml") {
			count++
		}
	}
	return count
}

func truncateStrings(values []string, limit int) []string {
	if len(values) <= limit {
		return values
	}
	return values[:limit]
}

func parseInt(text string) (int, error) {
	value := 0
	_, err := fmt.Sscanf(strings.TrimSpace(text), "%d", &value)
	return value, err
}

// extractPDFText 从 PDF 的内容流里抽取可见文本（尽力而为）。
func extractPDFText(data []byte) string {
	text := string(data)
	parts := make([]string, 0, 128)
	for _, pattern := range []*regexp.Regexp{
		regexp.MustCompile(`\((?:\\.|[^()\\])*\)\s*Tj`),
		regexp.MustCompile(`\[(.*?)\]\s*TJ`),
	} {
		for _, match := range pattern.FindAllString(text, 400) {
			cleaned := regexp.MustCompile(`[()\[\]]`).ReplaceAllString(match, "")
			cleaned = strings.TrimSpace(cleaned)
			if cleaned != "" {
				parts = append(parts, cleaned)
			}
		}
	}
	joined := strings.Join(parts, " ")
	if joined == "" {
		return "(no extractable text; the PDF may be scanned images)"
	}
	return joined
}

// execMediaCreate 生成可下载资产。
func (e *Executor) execMediaCreate(ctx context.Context, args map[string]any) map[string]any {
	name := strings.TrimSpace(stringArg(args, "name", ""))
	sourcePath := stringArg(args, "source_path", stringArg(args, "path", ""))
	encoded := stringArg(args, "data_base64", stringArg(args, "content_base64", ""))
	content := stringArg(args, "content", "")
	mime := strings.TrimSpace(stringArg(args, "mime", ""))

	var data []byte
	switch {
	case sourcePath != "":
		_, payload, err := e.resolveReadable(sourcePath)
		if err != nil {
			return toolError("%v", err)
		}
		data = payload
		if name == "" {
			name = filepath.Base(sourcePath)
		}
	case encoded != "":
		decoded, err := DecodeBase64(encoded)
		if err != nil {
			return toolError("invalid base64: %v", err)
		}
		data = decoded
	case content != "":
		data = []byte(content)
		if mime == "" {
			mime = "text/plain; charset=utf-8"
		}
	default:
		return toolError("one of source_path / data_base64 / content is required")
	}
	if msg := ValidateAssetSize(len(data)); msg != "" {
		return toolError("%s", msg)
	}
	if name == "" {
		name = "asset-" + time.Now().Format("20060102-150405")
	}
	if mime == "" {
		mime = InferMIME(name, !utf8.Valid(data))
	}

	if e.Deps != nil && e.Deps.Media != nil {
		result, err := e.Deps.Media.Create(ctx, name, data, mime)
		if err != nil {
			return toolError("media create failed: %v", err)
		}
		if result == nil {
			result = map[string]any{}
		}
		if _, ok := result["name"]; !ok {
			result["name"] = name
		}
		return result
	}

	// 本地兜底：写到工作区 media 目录，至少用户能从工作区取走。
	safeName := SanitizeFilename(name)
	if filepath.Ext(safeName) == "" {
		switch {
		case strings.HasPrefix(mime, "text/"):
			safeName += ".txt"
		case strings.HasPrefix(mime, "image/png"):
			safeName += ".png"
		case strings.HasPrefix(mime, "image/jpeg"):
			safeName += ".jpg"
		}
	}
	dir := filepath.Join(e.Root, "media")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return toolError("prepare media dir failed: %v", err)
	}
	target := filepath.Join(dir, safeName)
	if err := os.WriteFile(target, data, 0o644); err != nil {
		return toolError("write media failed: %v", err)
	}
	rel := filepath.ToSlash(filepath.Join("media", safeName))
	return map[string]any{
		"asset_id":   "local:" + safeName,
		"name":       safeName,
		"path":       rel,
		"size":       len(data),
		"mime":       mime,
		"asset_type": InferAssetType(mime, safeName),
	}
}

// execVisionAnalyze 调用视觉模型。
func (e *Executor) execVisionAnalyze(ctx context.Context, args map[string]any) map[string]any {
	imageURL := strings.TrimSpace(stringArg(args, "image_url", stringArg(args, "path", "")))
	if imageURL == "" {
		return toolError("image_url is required")
	}
	if !strings.HasPrefix(imageURL, "http://") && !strings.HasPrefix(imageURL, "https://") && !strings.HasPrefix(imageURL, "data:") {
		_, data, err := e.resolveReadable(imageURL)
		if err != nil {
			return toolError("%v", err)
		}
		imageURL = imageDataURL(InferMIME(imageURL, true), data)
	}
	if e.Deps == nil || e.Deps.Vision == nil {
		return toolError("vision_analyze unavailable: no vision backend is configured")
	}
	prompt := stringArg(args, "prompt", "描述这张图片的内容、文字与关键信息。")
	description, err := e.Deps.Vision(ctx, imageURL, prompt, stringArg(args, "detail", "auto"))
	if err != nil {
		return toolError("vision failed: %v", err)
	}
	return map[string]any{"description": description, "prompt": prompt}
}

// execImageGenerate 生成图片；后端返回 base64 时自动落到媒体库。
func (e *Executor) execImageGenerate(ctx context.Context, args map[string]any) map[string]any {
	prompt := strings.TrimSpace(stringArg(args, "prompt", ""))
	if prompt == "" {
		return toolError("prompt is required")
	}
	if e.Deps == nil || e.Deps.ImageGen == nil {
		return toolError("image_generate unavailable: no image backend is configured")
	}
	width := clampInt(intArg(args, "width", 1024), 64, 4096)
	height := clampInt(intArg(args, "height", 1024), 64, 4096)
	result, err := e.Deps.ImageGen(ctx, prompt, stringArg(args, "category", ""), width, height)
	if err != nil {
		return toolError("image generation failed: %v", err)
	}
	return e.persistGeneratedAsset(ctx, "image-"+time.Now().Format("20060102-150405")+".png", "image/png", result)
}

// execSpeechToText 转写音频。
func (e *Executor) execSpeechToText(ctx context.Context, args map[string]any) map[string]any {
	source := strings.TrimSpace(stringArg(args, "audio_url", stringArg(args, "path", "")))
	if source == "" {
		return toolError("audio_url is required")
	}
	if e.Deps == nil || e.Deps.Transcribe == nil {
		return toolError("speech_to_text unavailable: no transcription backend is configured")
	}
	text, err := e.Deps.Transcribe(ctx, source, stringArg(args, "language", ""), stringArg(args, "prompt", ""))
	if err != nil {
		return toolError("transcription failed: %v", err)
	}
	return map[string]any{"text": text, "audio_url": source}
}

// execTextToSpeech 合成语音。
func (e *Executor) execTextToSpeech(ctx context.Context, args map[string]any) map[string]any {
	text := stringArg(args, "text", "")
	if strings.TrimSpace(text) == "" {
		return toolError("text is required")
	}
	if e.Deps == nil || e.Deps.Speech == nil {
		return toolError("text_to_speech unavailable: no TTS backend is configured")
	}
	format := stringArg(args, "output_format", stringArg(args, "format", "mp3"))
	result, err := e.Deps.Speech(ctx, text, stringArg(args, "voice", ""), format, floatArg(args, "speed", 1.0))
	if err != nil {
		return toolError("speech synthesis failed: %v", err)
	}
	return e.persistGeneratedAsset(ctx, "speech-"+time.Now().Format("20060102-150405")+"."+format,
		"audio/"+format, result)
}

// execVideoAnalyze 抽帧 + 视觉模型（由注入的后端完成）。
func (e *Executor) execVideoAnalyze(ctx context.Context, args map[string]any) map[string]any {
	source := strings.TrimSpace(stringArg(args, "path", stringArg(args, "video_url", "")))
	if source == "" {
		return toolError("path is required")
	}
	if e.Deps == nil || e.Deps.VideoAnalyze == nil {
		return toolError("video_analyze unavailable: no video backend is configured")
	}
	prompt := stringArg(args, "prompt", "描述视频内容，并按时间标注关键画面。")
	result, err := e.Deps.VideoAnalyze(ctx, source, prompt)
	if err != nil {
		return toolError("video analysis failed: %v", err)
	}
	if result == nil {
		result = map[string]any{}
	}
	result["source"] = source
	return result
}

// persistGeneratedAsset 把后端返回的 base64 资产保存到媒体库。
func (e *Executor) persistGeneratedAsset(ctx context.Context, name, mime string, result map[string]any) map[string]any {
	if result == nil {
		return map[string]any{}
	}
	encoded := stringArg(result, "data_base64", stringArg(result, "b64_json", ""))
	if encoded == "" || e.Deps == nil || e.Deps.Media == nil {
		return result
	}
	decoded, err := DecodeBase64(encoded)
	if err != nil {
		result["asset_error"] = err.Error()
		return result
	}
	asset, err := e.Deps.Media.Create(ctx, name, decoded, mime)
	if err != nil {
		result["asset_error"] = err.Error()
		return result
	}
	result["asset"] = asset
	return result
}

// floatArg 读取浮点参数。
func floatArg(args map[string]any, key string, fallback float64) float64 {
	value, ok := args[key]
	if !ok {
		return fallback
	}
	switch typed := value.(type) {
	case float64:
		return typed
	case int:
		return float64(typed)
	case string:
		parsed := fallback
		if _, err := fmt.Sscanf(strings.TrimSpace(typed), "%f", &parsed); err == nil {
			return parsed
		}
	}
	return fallback
}
