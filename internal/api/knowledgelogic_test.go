package api

import (
	"strings"
	"testing"
	"time"
)

func TestKBConstants(t *testing.T) {
	if KBMaxUploadBytes != 64*1024*1024 {
		t.Fatalf("上传上限不对：%d", KBMaxUploadBytes)
	}
	if KBPreviewChars != 10000 {
		t.Fatalf("默认预览字符不对：%d", KBPreviewChars)
	}
	if KBPreviewPageLimit != 5000 {
		t.Fatalf("分页上限不对：%d", KBPreviewPageLimit)
	}
	if KBPreviewMaxChars != 200000 {
		t.Fatalf("绝对上限不对：%d", KBPreviewMaxChars)
	}
	// **七个文本后缀**
	if len(KBTextPreviewSuffixes) != 7 {
		t.Fatalf("应有 7 个：%d", len(KBTextPreviewSuffixes))
	}
	// **三种可见性**
	if len(KBAllowedVisibility) != 3 {
		t.Fatalf("应有 3 种：%d", len(KBAllowedVisibility))
	}
	// **分页上限比默认预览小一半**
	if KBPreviewPageLimit >= KBPreviewChars {
		t.Fatal("分页上限应更小")
	}
}

// ---------- 启用判定 ----------

// **缺省启用**。
func TestKBRowEnabled(t *testing.T) {
	// **nil → 启用**
	if !KBRowEnabled(map[string]any{"enabled": nil}) {
		t.Fatal("nil 应启用")
	}
	// **缺失 → 启用**
	if !KBRowEnabled(map[string]any{}) {
		t.Fatal("缺失应启用")
	}

	// 显式 true / false
	if !KBRowEnabled(map[string]any{"enabled": true}) {
		t.Fatal("true 应启用")
	}
	if KBRowEnabled(map[string]any{"enabled": false}) {
		t.Fatal("false 应禁用")
	}

	// **其他真值**
	if !KBRowEnabled(map[string]any{"enabled": "yes"}) {
		t.Fatal("非空串应启用")
	}
	if KBRowEnabled(map[string]any{"enabled": ""}) {
		t.Fatal("空串应禁用")
	}
	if KBRowEnabled(map[string]any{"enabled": 0}) {
		t.Fatal("0 应禁用")
	}
}

// ---------- 时间归一 ----------

// **三支，第三支用真值判断**。
func TestKBRowISO(t *testing.T) {
	// nil → 空串
	if got := KBRowISO(nil); got != "" {
		t.Fatalf("nil 应是空：%q", got)
	}

	// time.Time
	moment := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	got := KBRowISO(moment)
	if !strings.Contains(got, "2026-12-10") {
		t.Fatalf("时间格式不对：%q", got)
	}

	// 字符串
	if got := KBRowISO("2026-01-01"); got != "2026-01-01" {
		t.Fatalf("字符串应原样：%q", got)
	}

	// **假值都是空串**
	for _, falsy := range []any{"", 0, false} {
		if got := KBRowISO(falsy); got != "" {
			t.Errorf("%v 应是空：%q", falsy, got)
		}
	}
}

// ---------- JSON 解码 ----------

// **四支**。
func TestKBMaybeJSON(t *testing.T) {
	// map 原样
	dict := map[string]any{"a": 1}
	if got, ok := KBMaybeJSON(dict).(map[string]any); !ok || got["a"] != 1 {
		t.Fatal("map 应原样")
	}

	// slice 原样
	if got, ok := KBMaybeJSON([]any{1, 2}).([]any); !ok || len(got) != 2 {
		t.Fatal("slice 应原样")
	}

	// **非空串 → 解析**
	if got, ok := KBMaybeJSON(`{"b":2}`).(map[string]any); !ok || got["b"] != float64(2) {
		t.Fatal("应解析")
	}

	// **坏 JSON → nil**
	if got := KBMaybeJSON("{broken"); got != nil {
		t.Fatalf("应是 nil：%v", got)
	}

	// **空串 → nil**
	if got := KBMaybeJSON(""); got != nil {
		t.Fatalf("空串应是 nil：%v", got)
	}

	// 其他类型
	for _, other := range []any{nil, 42, true} {
		if got := KBMaybeJSON(other); got != nil {
			t.Errorf("%v 应是 nil：%v", other, got)
		}
	}
}

// ---------- 序列化 ----------

// **十六个字段**。
func TestKBSerializeKB(t *testing.T) {
	data := map[string]any{
		"id":             "kb-1",
		"name":           "My KB",
		"description":    nil,
		"provider":       "pageindex",
		"visibility":     "private",
		"status":         "ready",
		"enabled":        true,
		"document_count": 5,
		"config":         `{"chunk":512}`,
		"created_at":     "2026-01-01",
	}

	result := KBSerializeKB(data, "index-model", "chat-model")

	if len(result) != 16 {
		t.Fatalf("应有 16 个字段：%d (%v)", len(result), result)
	}
	// **nil description 变空串**
	if result["description"] != "" {
		t.Fatalf("description 应是空串：%v", result["description"])
	}
	// **模型覆盖**
	if result["index_model"] != "index-model" {
		t.Fatalf("index_model 不对：%v", result["index_model"])
	}
	// **config 已解析**
	if _, ok := result["config"].(map[string]any); !ok {
		t.Fatalf("config 应解析：%v", result["config"])
	}
}

// nil 行不 panic。
func TestKBSerializeKBNil(t *testing.T) {
	result := KBSerializeKB(nil, "", "")

	if len(result) != 16 {
		t.Fatalf("应有 16 个字段：%d", len(result))
	}
	// **缺省启用**
	if result["enabled"] != true {
		t.Fatalf("缺省应启用：%v", result["enabled"])
	}
}

// **十二个字段**。
func TestKBSerializeDoc(t *testing.T) {
	data := map[string]any{
		"id":                "doc-1",
		"knowledge_base_id": "kb-1",
		"name":              "file.pdf",
		"file_size_bytes":   1024,
		"status":            "ready",
		"metadata":          `{"pages":10}`,
	}

	result := KBSerializeDoc(data)

	if len(result) != 12 {
		t.Fatalf("应有 12 个字段：%d (%v)", len(result), result)
	}
	if result["file_size_bytes"] != 1024 {
		t.Fatalf("大小不对：%v", result["file_size_bytes"])
	}
	if _, ok := result["metadata"].(map[string]any); !ok {
		t.Fatalf("metadata 应解析：%v", result["metadata"])
	}
	// **缺失字段变零值**
	if result["page_count"] != 0 {
		t.Fatalf("缺失应是 0：%v", result["page_count"])
	}
	if result["file_type"] != "" {
		t.Fatalf("缺失应是空串：%v", result["file_type"])
	}
}

// ---------- MIME 推断 ----------

// **六种映射 + 兜底**。
func TestKBContentType(t *testing.T) {
	cases := map[string]string{
		"pdf":  "application/pdf",
		"docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
		"doc":  "application/msword",
		"pptx": "application/vnd.openxmlformats-officedocument.presentationml.presentation",
		"txt":  "text/plain",
		"md":   "text/markdown",
	}
	for suffix, want := range cases {
		if got := KBContentType("file."+suffix, ""); got != want {
			t.Errorf("%q 应是 %q：%q", suffix, want, got)
		}
	}

	// **未知后缀兜底**
	for _, suffix := range []string{"exe", "xyz", ""} {
		if got := KBContentType("file."+suffix, ""); got != "application/octet-stream" {
			t.Errorf("%q 应兜底：%q", suffix, got)
		}
	}
}

// **file_type 优先**。
func TestKBContentTypeFileTypePriority(t *testing.T) {
	// 文件名说是 pdf，但显式类型说是 txt
	got := KBContentType("file.pdf", "txt")
	if got != "text/plain" {
		t.Fatalf("应 file_type 优先：%q", got)
	}

	// **显式类型为空时才看文件名**
	got = KBContentType("file.pdf", "")
	if got != "application/pdf" {
		t.Fatalf("应看文件名：%q", got)
	}
}

// **大小写与前导点**。
func TestKBContentTypeNormalization(t *testing.T) {
	// 大写
	if got := KBContentType("FILE.PDF", ""); got != "application/pdf" {
		t.Fatalf("应大小写不敏感：%q", got)
	}

	// **带前导点的 file_type**
	if got := KBContentType("file", ".md"); got != "text/markdown" {
		t.Fatalf("应去前导点：%q", got)
	}

	// 大写 file_type
	if got := KBContentType("file", "DOCX"); !strings.Contains(got, "wordprocessing") {
		t.Fatalf("应大小写不敏感：%q", got)
	}
}

// **无扩展名的文件名**。
func TestKBContentTypeNoExtension(t *testing.T) {
	// **rsplit 返回整个 name → 兜底**
	got := KBContentType("README", "")
	if got != "application/octet-stream" {
		t.Fatalf("应兜底：%q", got)
	}

	// 空文件名
	if got := KBContentType("", ""); got != "application/octet-stream" {
		t.Fatalf("应兜底：%q", got)
	}
}

// **多点的文件名取最后一段**。
func TestKBContentTypeMultipleDots(t *testing.T) {
	if got := KBContentType("archive.tar.gz", ""); got != "application/octet-stream" {
		t.Fatalf("应取最后一段：%q", got)
	}
	if got := KBContentType("my.file.md", ""); got != "text/markdown" {
		t.Fatalf("应取最后一段：%q", got)
	}
}

// ---------- 预览窗口 ----------

// **首屏：两者都为 nil**。
func TestKBPreviewWindowFirstPage(t *testing.T) {
	text := strings.Repeat("x", 100)

	result := KBPreviewWindow(text, nil, nil, 50)

	// **取 hardCap 长度**
	if len(result.Content) != 50 {
		t.Fatalf("应取 50：%d", len(result.Content))
	}
	if result.Offset != 0 {
		t.Fatalf("offset 应是 0：%d", result.Offset)
	}
	// **atCap = total >= hardCap → 100 >= 50 为真**
	if !result.PreviewTruncated {
		t.Fatal("应标记截断")
	}
	// **atCap 时 eof 永远为假**
	if result.EOF {
		t.Fatal("截断时不该报 eof")
	}
}

// **分页默认长度**。
func TestKBPreviewWindowPageDefault(t *testing.T) {
	text := strings.Repeat("x", 20000)
	offset := 0

	result := KBPreviewWindow(text, &offset, nil, KBPreviewMaxChars)

	// **limit 为 nil → 用 PageLimit**
	if len(result.Content) != KBPreviewPageLimit {
		t.Fatalf("应用分页上限：%d", len(result.Content))
	}
}

// **limit 的钳制**。
func TestKBPreviewWindowLimitClamp(t *testing.T) {
	text := strings.Repeat("x", 20000)
	offset := 0

	// **超上限 → 夹到 PageLimit**
	big := 999999
	result := KBPreviewWindow(text, &offset, &big, KBPreviewMaxChars)
	if len(result.Content) != KBPreviewPageLimit {
		t.Fatalf("应夹到上限：%d", len(result.Content))
	}

	// **0 → 夹到 1**
	zero := 0
	result = KBPreviewWindow(text, &offset, &zero, KBPreviewMaxChars)
	if len(result.Content) != 1 {
		t.Fatalf("应夹到 1：%d", len(result.Content))
	}

	// **负数 → 夹到 1**
	negative := -5
	result = KBPreviewWindow(text, &offset, &negative, KBPreviewMaxChars)
	if len(result.Content) != 1 {
		t.Fatalf("负数应夹到 1：%d", len(result.Content))
	}
}

// **offset 的钳制**。
func TestKBPreviewWindowOffsetClamp(t *testing.T) {
	text := strings.Repeat("x", 100)
	limit := 10

	// **负数 offset → 0**
	negative := -5
	result := KBPreviewWindow(text, &negative, &limit, KBPreviewMaxChars)
	if result.Offset != 0 {
		t.Fatalf("负数 offset 应是 0：%d", result.Offset)
	}

	// **超过全文 → 夹到 total**
	big := 999
	result = KBPreviewWindow(text, &big, &limit, KBPreviewMaxChars)
	if result.Offset != 100 {
		t.Fatalf("应夹到 total：%d", result.Offset)
	}
	// **越界时内容为空且 eof**
	if result.Content != "" {
		t.Fatalf("内容应是空：%q", result.Content)
	}
	if !result.EOF {
		t.Fatal("应报 eof")
	}
}

// **eof 的三种情形**。
func TestKBPreviewWindowEOF(t *testing.T) {
	// 1. **内容为空 → eof**
	result := KBPreviewWindow("", nil, nil, 100)
	if !result.EOF {
		t.Fatal("空文本应 eof")
	}

	// 2. **未到末尾 → 不是 eof**
	text := strings.Repeat("x", 1000)
	offset := 0
	limit := 10
	result = KBPreviewWindow(text, &offset, &limit, KBPreviewMaxChars)
	if result.EOF {
		t.Fatal("未到末尾不该 eof")
	}

	// 3. **到末尾且未截断 → eof**
	result = KBPreviewWindow("short", nil, nil, KBPreviewMaxChars)
	if !result.EOF {
		t.Fatal("到末尾应 eof")
	}
}

// **atCap 用全文长度**。
func TestKBPreviewWindowAtCap(t *testing.T) {
	// **全文恰好等于 hardCap → atCap**
	text := strings.Repeat("x", 100)
	result := KBPreviewWindow(text, nil, nil, 100)
	if !result.PreviewTruncated {
		t.Fatal("恰好等于应标记截断")
	}

	// 全文略小于 hardCap
	text = strings.Repeat("x", 99)
	result = KBPreviewWindow(text, nil, nil, 100)
	if result.PreviewTruncated {
		t.Fatal("小于不该标记截断")
	}
	// **未截断且到末尾 → eof**
	if !result.EOF {
		t.Fatal("应 eof")
	}
}

// **按字符而不是字节**。
func TestKBPreviewWindowRunes(t *testing.T) {
	text := strings.Repeat("中", 100)

	result := KBPreviewWindow(text, nil, nil, 50)

	// **50 个字符 = 150 字节，但按字符算是 50**
	if len([]rune(result.Content)) != 50 {
		t.Fatalf("应按字符：%d", len([]rune(result.Content)))
	}
	if result.TotalChars != 100 {
		t.Fatalf("总字符数不对：%d", result.TotalChars)
	}
}

// Dict 形状。
func TestKBPreviewWindowDict(t *testing.T) {
	result := KBPreviewWindow("hello", nil, nil, 100)
	dict := result.Dict()

	// **六个键**
	if len(dict) != 6 {
		t.Fatalf("应有 6 个键：%d", len(dict))
	}
	for _, key := range []string{
		"content", "offset", "next_offset", "eof", "total_chars", "preview_truncated",
	} {
		if _, exists := dict[key]; !exists {
			t.Errorf("应含 %q", key)
		}
	}
}

// ---------- 预览文本 ----------

// **两步截断**。
func TestKBPreviewTextTwoStageTruncate(t *testing.T) {
	// 10000 个字符的文本
	raw := []byte(strings.Repeat("a", KBPreviewChars+5000))

	outcome := KBPreviewText(".txt", raw, KBPreviewChars, "")

	// **按字符截到 maxChars**
	if len([]rune(outcome.Text)) != KBPreviewChars {
		t.Fatalf("应截到 10000 字符：%d", len([]rune(outcome.Text)))
	}
	if outcome.Note != "" {
		t.Fatalf("不该有说明：%q", outcome.Note)
	}
}

// **先按字节截到 4 倍**。
func TestKBPreviewTextByteCap(t *testing.T) {
	// 一个巨大的输入
	raw := []byte(strings.Repeat("x", KBPreviewChars*10))

	outcome := KBPreviewText(".txt", raw, 100, "")

	// **只取前 100 字符**
	if len([]rune(outcome.Text)) != 100 {
		t.Fatalf("应截到 100：%d", len([]rune(outcome.Text)))
	}
}

// **中文不被截坏**。
func TestKBPreviewTextRuneBoundary(t *testing.T) {
	// 100 个中文字符
	raw := []byte(strings.Repeat("中", 100))

	outcome := KBPreviewText(".txt", raw, 50, "")

	// **50 个完整的中文字符**
	text := []rune(outcome.Text)
	if len(text) != 50 {
		t.Fatalf("应是 50 字符：%d", len(text))
	}
	// **不该有替换字符**
	if strings.Contains(outcome.Text, "\uFFFD") {
		t.Fatalf("不该有替换字符：%q", outcome.Text)
	}
	if text[0] != '中' {
		t.Fatalf("首字符不对：%q", text[0])
	}
}

// **无效 UTF-8 用替换字符**。
func TestKBPreviewTextInvalidUTF8(t *testing.T) {
	raw := []byte{0xff, 0xfe, 'a', 'b'}

	outcome := KBPreviewText(".txt", raw, 100, "")

	// **不报错，用替换字符**
	if outcome.Text == "" {
		t.Fatal("应有内容")
	}
	if !strings.Contains(outcome.Text, "ab") {
		t.Fatalf("应保留有效部分：%q", outcome.Text)
	}
}

// **七个文本后缀都支持**。
func TestKBPreviewTextAllTextSuffixes(t *testing.T) {
	raw := []byte("content")

	for suffix := range KBTextPreviewSuffixes {
		outcome := KBPreviewText(suffix, raw, 100, "")
		if outcome.Text != "content" {
			t.Errorf("%q 应支持：%q", suffix, outcome.Text)
		}
		if outcome.Note != "" {
			t.Errorf("%q 不该有说明：%q", suffix, outcome.Note)
		}
	}
}

// **非文本非 PDF → 不支持**。
func TestKBPreviewTextUnsupported(t *testing.T) {
	for _, suffix := range []string{".exe", ".zip", ".docx", ""} {
		outcome := KBPreviewText(suffix, []byte("data"), 100, "")

		if outcome.Text != "" {
			t.Errorf("%q 不该有文本：%q", suffix, outcome.Text)
		}
		if !strings.Contains(outcome.Note, "暂不支持") {
			t.Errorf("%q 应说明不支持：%q", suffix, outcome.Note)
		}
	}
}

// **未知后缀的说明**。
func TestKBPreviewTextUnknownSuffix(t *testing.T) {
	outcome := KBPreviewText("", []byte("data"), 100, "")

	if !strings.Contains(outcome.Note, "未知") {
		t.Fatalf("应说未知：%q", outcome.Note)
	}
}

// **PDF 提取为空 → 扫描件提示**。
func TestKBPreviewTextPDFEmpty(t *testing.T) {
	outcome := KBPreviewText(".pdf", []byte("%PDF"), 100, "")

	if outcome.Text != "" {
		t.Fatalf("不该有文本：%q", outcome.Text)
	}
	if !strings.Contains(outcome.Note, "OCR") {
		t.Fatalf("应提 OCR：%q", outcome.Note)
	}
}

// **PDF 提取成功**。
func TestKBPreviewTextPDFSuccess(t *testing.T) {
	outcome := KBPreviewText(".pdf", []byte("%PDF"), 100, "extracted text")

	if outcome.Text != "extracted text" {
		t.Fatalf("文本不对：%q", outcome.Text)
	}
	if outcome.Note != "" {
		t.Fatalf("不该有说明：%q", outcome.Note)
	}
}

// maxChars <= 0 用默认。
func TestKBPreviewTextDefaultMaxChars(t *testing.T) {
	raw := []byte(strings.Repeat("x", KBPreviewChars+1000))

	outcome := KBPreviewText(".txt", raw, 0, "")

	if len([]rune(outcome.Text)) != KBPreviewChars {
		t.Fatalf("应用默认：%d", len([]rune(outcome.Text)))
	}
}

// ---------- 后缀归一 ----------

func TestKBSuffixOf(t *testing.T) {
	// 从 fileType
	if got := KBSuffixOf("file.xyz", "pdf"); got != ".pdf" {
		t.Fatalf("应加前导点：%q", got)
	}
	// 已有前导点
	if got := KBSuffixOf("file.xyz", ".pdf"); got != ".pdf" {
		t.Fatalf("不该重复加点：%q", got)
	}
	// **从文件名**
	if got := KBSuffixOf("document.md", ""); got != ".md" {
		t.Fatalf("应从文件名取：%q", got)
	}
	// 大小写
	if got := KBSuffixOf("FILE.PDF", ""); got != ".pdf" {
		t.Fatalf("应小写：%q", got)
	}
}

// ---------- 描述 ----------

func TestDescribeKBPreviewWindow(t *testing.T) {
	result := KBPreviewWindow("hello world", nil, nil, 100)
	desc := DescribeKBPreviewWindow(result)

	for _, expected := range []string{"0..11", "11 chars"} {
		if !strings.Contains(desc, expected) {
			t.Errorf("应含 %q：%q", expected, desc)
		}
	}
}

func TestDescribeKBContentType(t *testing.T) {
	desc := DescribeKBContentType("doc.pdf", "")

	if !strings.Contains(desc, "application/pdf") {
		t.Fatalf("应含 MIME：%q", desc)
	}
}

// ---------- 端到端 ----------

// 一次文档预览的完整链。
func TestKBPreviewEndToEnd(t *testing.T) {
	// 1. **推断 MIME**
	contentType := KBContentType("notes.md", "")
	if contentType != "text/markdown" {
		t.Fatalf("MIME 不对：%q", contentType)
	}

	// 2. **取后缀**
	suffix := KBSuffixOf("notes.md", "")
	if suffix != ".md" {
		t.Fatalf("后缀不对：%q", suffix)
	}

	// 3. **提取文本**
	raw := []byte("# Title\n\nSome content here.")
	outcome := KBPreviewText(suffix, raw, 100, "")
	if !strings.Contains(outcome.Text, "Title") {
		t.Fatalf("文本不对：%q", outcome.Text)
	}

	// 4. **算首屏窗口**
	window := KBPreviewWindow(outcome.Text, nil, nil, KBPreviewMaxChars)
	if window.Content != outcome.Text {
		t.Fatal("首屏应含全部")
	}
	if !window.EOF {
		t.Fatal("短文本应 eof")
	}

	// 5. 描述
	desc := DescribeKBPreviewWindow(window)
	if !strings.Contains(desc, "eof=true") {
		t.Fatalf("描述不对：%q", desc)
	}
}

// 一次大文本分页的完整链。
func TestKBPaginationEndToEnd(t *testing.T) {
	text := strings.Repeat("abcdefghij", 2000) // 20000 字符

	// **第一页**
	offset := 0
	window := KBPreviewWindow(text, &offset, nil, KBPreviewMaxChars)

	if window.Offset != 0 {
		t.Fatalf("首页 offset 应是 0：%d", window.Offset)
	}
	if window.EOF {
		t.Fatal("首页不该 eof")
	}
	if window.PreviewTruncated {
		t.Fatal("未超 hardCap 不该标记截断")
	}

	// **第二页**
	next := window.NextOffset
	window = KBPreviewWindow(text, &next, nil, KBPreviewMaxChars)

	if window.Offset != KBPreviewPageLimit {
		t.Fatalf("第二页 offset 不对：%d", window.Offset)
	}
	// **20000 / 5000 = 4 页**
	if window.NextOffset != KBPreviewPageLimit*2 {
		t.Fatalf("next_offset 不对：%d", window.NextOffset)
	}

	// **翻到最后一页**
	last := KBPreviewPageLimit * 3
	window = KBPreviewWindow(text, &last, nil, KBPreviewMaxChars)
	if !window.EOF {
		t.Fatalf("最后一页应 eof：offset=%d next=%d total=%d",
			window.Offset, window.NextOffset, window.TotalChars)
	}
}

// 超 hardCap 的文档。
func TestKBHardCapEndToEnd(t *testing.T) {
	// 300000 字符，超过 200000 的 hardCap
	text := strings.Repeat("x", 300000)

	offset := 0
	window := KBPreviewWindow(text, &offset, nil, KBPreviewMaxChars)

	// **标记截断**
	if !window.PreviewTruncated {
		t.Fatal("应标记截断")
	}
	// **即使翻到 hardCap 之后也不报 eof**
	deepOffset := KBPreviewMaxChars - KBPreviewPageLimit
	window = KBPreviewWindow(text, &deepOffset, nil, KBPreviewMaxChars)

	// 这个位置 end 会超过 hardCap 但 total 更大
	if window.EOF && window.PreviewTruncated {
		t.Fatal("截断时不该报 eof")
	}
}
