package tools

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestMediaConstants(t *testing.T) {
	// 与 media.py:19-25 一致
	if MaxAssetBytes != 32<<20 {
		t.Fatalf("资产上限应为 32MB，实际 %d", MaxAssetBytes)
	}
	if MaxNameChars != 200 {
		t.Fatalf("名字上限应为 200，实际 %d", MaxNameChars)
	}
	if MaxTagsTotalChars != 200 {
		t.Fatalf("标签总长应为 200，实际 %d", MaxTagsTotalChars)
	}
	if MaxTagChars != 48 {
		t.Fatalf("单标签上限应为 48，实际 %d", MaxTagChars)
	}
	if MaxCategoryChars != 48 {
		t.Fatalf("分类上限应为 48，实际 %d", MaxCategoryChars)
	}
	if MaxPathDepth != 16 {
		t.Fatalf("路径深度应为 16，实际 %d", MaxPathDepth)
	}
	if MaxDownloadSize != 100<<20 {
		t.Fatalf("下载上限应为 100MB，实际 %d", MaxDownloadSize)
	}

	// 六种资产类型
	if len(AssetTypes) != 6 {
		t.Fatalf("应有 6 种类型，实际 %d", len(AssetTypes))
	}
	for _, want := range []string{"image", "video", "audio", "document", "file", "text"} {
		if !IsValidAssetType(want) {
			t.Errorf("%q 应合法", want)
		}
	}
	if IsValidAssetType("bogus") {
		t.Fatal("非法类型不该通过")
	}
}

// ---------- MIME 推断 ----------

func TestInferMIME(t *testing.T) {
	cases := map[string]string{
		"a.png":  "image/png",
		"a.jpg":  "image/jpeg",
		"a.jpeg": "image/jpeg",
		"a.pdf":  "application/pdf",
		"a.json": "application/json",
		"a.md":   "text/markdown",
		"a.txt":  "text/plain",
		"a.csv":  "text/csv",
		"a.docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
		"a.mp4":  "video/mp4",
		"a.mp3":  "audio/mpeg",
	}

	for name, want := range cases {
		if got := InferMIME(name, false); got != want {
			t.Errorf("InferMIME(%q) = %q，期望 %q", name, got, want)
		}
	}
}

// 大小写不敏感。
func TestInferMIMECase(t *testing.T) {
	if got := InferMIME("A.PNG", false); got != "image/png" {
		t.Fatalf("应识别大写扩展名：%q", got)
	}
}

// **未知扩展名按 binary 参数区分**：同一个扩展名，内容可能是文本也可能是二进制。
func TestInferMIMEUnknown(t *testing.T) {
	// 二进制
	if got := InferMIME("a.xyz", true); got != "application/octet-stream" {
		t.Fatalf("二进制应用 octet-stream：%q", got)
	}
	// 文本
	if got := InferMIME("a.xyz", false); got != "text/plain" {
		t.Fatalf("文本应用 text/plain：%q", got)
	}
	// 无扩展名
	if got := InferMIME("noext", true); got != "application/octet-stream" {
		t.Fatalf("无扩展名应用 octet-stream：%q", got)
	}
}

// ---------- 类型推断 ----------

// **判断顺序很重要**：MIME 前缀最可靠。
func TestInferAssetTypeByMIME(t *testing.T) {
	cases := map[string]string{
		"image/png":  "image",
		"video/mp4":  "video",
		"audio/mpeg": "audio",
	}

	for mime, want := range cases {
		if got := InferAssetType(mime, "whatever"); got != want {
			t.Errorf("%q 应为 %q，实际 %q", mime, want, got)
		}
	}
}

// 文档类 MIME 的关键词。
//
// 注意：关键词列表是 pdf / document / officedocument / oasis。
// `application/msword` 不含其中任何一个，所以光靠 MIME
// 会落到 file——这时靠扩展名兜底。
func TestInferAssetTypeDocument(t *testing.T) {
	cases := []string{
		"application/pdf",
		"application/vnd.openxmlformats-officedocument.wordprocessingml.document",
		"application/vnd.oasis.opendocument.text",
	}

	for _, mime := range cases {
		if got := InferAssetType(mime, "a"); got != "document" {
			t.Errorf("%q 应是 document，实际 %q", mime, got)
		}
	}

	// 不含关键词的文档 MIME：靠扩展名兜底
	if got := InferAssetType("application/msword", "a.doc"); got != "document" {
		t.Errorf("a.doc 应靠扩展名判为 document，实际 %q", got)
	}
	// 既无关键词也无扩展名时落到 file（记录这个行为）
	if got := InferAssetType("application/msword", "a"); got != "file" {
		t.Errorf("无扩展名时应落到 file，实际 %q", got)
	}
}

// MIME 缺失时靠扩展名。
func TestInferAssetTypeByExtension(t *testing.T) {
	cases := map[string]string{
		"a.png": "image",
		"a.mp4": "video",
		"a.mp3": "audio",
		"a.pdf": "document",
		"a.py":  "text",
		"a.md":  "text",
	}

	for name, want := range cases {
		if got := InferAssetType("", name); got != want {
			t.Errorf("%q 应为 %q，实际 %q", name, want, got)
		}
	}
}

// 文本类 MIME。
func TestInferAssetTypeTextMIME(t *testing.T) {
	cases := []string{
		"text/plain",
		"application/json",
		"application/xml",
		"text/csv",
	}

	for _, mime := range cases {
		got := InferAssetType(mime, "noext")
		if got != "text" {
			t.Errorf("%q 应是 text，实际 %q", mime, got)
		}
	}
}

// **兜底**：有 MIME 就是 file，没 MIME 就是 text。
func TestInferAssetTypeFallback(t *testing.T) {
	if got := InferAssetType("application/octet-stream", "noext"); got != "file" {
		t.Fatalf("有 MIME 应是 file，实际 %q", got)
	}
	if got := InferAssetType("", "noext"); got != "text" {
		t.Fatalf("无 MIME 应是 text，实际 %q", got)
	}
}

// ---------- base64 解码 ----------

func TestDecodeBase64(t *testing.T) {
	original := []byte("hello world")
	encoded := base64.StdEncoding.EncodeToString(original)

	decoded, err := DecodeBase64(encoded)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if string(decoded) != "hello world" {
		t.Fatalf("内容不对：%q", decoded)
	}
}

// **先去空白**：模型常在长 base64 里插换行。
func TestDecodeBase64Whitespace(t *testing.T) {
	original := []byte("hello world")
	encoded := base64.StdEncoding.EncodeToString(original)

	// 插入换行与空格
	messy := encoded[:4] + "\n" + encoded[4:8] + " " + encoded[8:]

	decoded, err := DecodeBase64(messy)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if string(decoded) != "hello world" {
		t.Fatalf("内容不对：%q", decoded)
	}
}

// 空内容要报错。
func TestDecodeBase64Empty(t *testing.T) {
	for _, raw := range []string{"", "   ", "\n\t"} {
		if _, err := DecodeBase64(raw); err == nil {
			t.Errorf("%q 应报错", raw)
		}
	}
}

// **后备：urlsafe 变体 + 补 padding**。
func TestDecodeBase64URLSafe(t *testing.T) {
	// 构造含 - 和 _ 的内容
	original := []byte{0xfb, 0xff, 0xbf}
	urlsafe := base64.URLEncoding.EncodeToString(original)

	decoded, err := DecodeBase64(urlsafe)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(decoded) != len(original) {
		t.Fatalf("长度不对：%d vs %d", len(decoded), len(original))
	}
}

// padding 缺失也要能解。
func TestDecodeBase64NoPadding(t *testing.T) {
	original := []byte("hi")
	encoded := base64.StdEncoding.EncodeToString(original)
	noPadding := strings.TrimRight(encoded, "=")

	decoded, err := DecodeBase64(noPadding)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if string(decoded) != "hi" {
		t.Fatalf("内容不对：%q", decoded)
	}
}

// 损坏的内容要报错。
func TestDecodeBase64Invalid(t *testing.T) {
	if _, err := DecodeBase64("!!!not base64!!!"); err == nil {
		t.Fatal("应报错")
	}
}

// ---------- 标签归一 ----------

func TestNormalizeTags(t *testing.T) {
	tags := NormalizeTags([]string{"a", "b", "c"})

	if len(tags) != 3 {
		t.Fatalf("应有 3 个：%v", tags)
	}
}

// 去重保留首次出现。
func TestNormalizeTagsDedup(t *testing.T) {
	tags := NormalizeTags([]string{"a", "b", "a", "c"})

	if len(tags) != 3 {
		t.Fatalf("应去重：%v", tags)
	}
	if tags[0] != "a" || tags[1] != "b" || tags[2] != "c" {
		t.Fatalf("顺序不对：%v", tags)
	}
}

// 单标签截断到 48 字符。
func TestNormalizeTagsTruncates(t *testing.T) {
	long := strings.Repeat("x", 100)
	tags := NormalizeTags([]string{long})

	if len(tags) != 1 {
		t.Fatalf("应有 1 个：%v", tags)
	}
	if len([]rune(tags[0])) != MaxTagChars {
		t.Fatalf("应截到 %d，实际 %d", MaxTagChars, len([]rune(tags[0])))
	}
}

// 空白与空标签跳过。
func TestNormalizeTagsSkipsEmpty(t *testing.T) {
	tags := NormalizeTags([]string{"", "  ", "a", ""})

	if len(tags) != 1 || tags[0] != "a" {
		t.Fatalf("应只剩 a：%v", tags)
	}
}

// **总长超限时停止添加，而不是截断最后一个**。
func TestNormalizeTagsTotalLimit(t *testing.T) {
	// 每个标签 40 字符，5 个 = 200 + 4 个分隔符 = 204 > 200
	tags := make([]string, 6)
	for i := range tags {
		tags[i] = strings.Repeat(string(rune('a'+i)), 40)
	}

	normalized := NormalizeTags(tags)

	// 5 个标签 = 200 + 4 = 204 超了；4 个 = 160 + 3 = 163 OK
	if len(normalized) != 4 {
		t.Fatalf("应只保留 4 个：%d（%v）", len(normalized), normalized)
	}
	// 每个都应是完整的 40 字符，不是被截断的
	for _, tag := range normalized {
		if len([]rune(tag)) != 40 {
			t.Fatalf("标签不该被截断：%d", len([]rune(tag)))
		}
	}
}

func TestNormalizeTagsNil(t *testing.T) {
	if tags := NormalizeTags(nil); len(tags) != 0 {
		t.Fatalf("nil 应返回空：%v", tags)
	}
}

// ---------- 文件名清理 ----------

// **提示词全是中文时用兜底**。
func TestSanitizeFilenameFallback(t *testing.T) {
	if got := SanitizeFilename("一只可爱的猫"); got != "image" {
		t.Fatalf("中文提示词应用兜底 image，实际 %q", got)
	}
	if got := SanitizeFilename(""); got != "image" {
		t.Fatalf("空提示词应用兜底：%q", got)
	}
}

func TestSanitizeFilename(t *testing.T) {
	cases := map[string]string{
		"a cat":      "a_cat",
		"a  cat":     "a_cat", // 多空格折叠
		"a-cat":      "a-cat",
		"a_cat":      "a_cat",
		"a@#$cat":    "acat",   // 特殊字符被删
		"  spaces  ": "spaces", // 前后空白
		"a/b\\c":     "abc",    // 路径分隔符被删
	}

	for input, want := range cases {
		if got := SanitizeFilename(input); got != want {
			t.Errorf("SanitizeFilename(%q) = %q，期望 %q", input, got, want)
		}
	}
}

// 截到 48 字符。
func TestSanitizeFilenameTruncates(t *testing.T) {
	long := strings.Repeat("a", 100)
	got := SanitizeFilename(long)

	if len([]rune(got)) != 48 {
		t.Fatalf("应截到 48，实际 %d", len([]rune(got)))
	}
}

// ---------- 其他归一化 ----------

func TestNormalizeCategory(t *testing.T) {
	long := strings.Repeat("x", 100)
	got := NormalizeCategory(long)

	if len([]rune(got)) != MaxCategoryChars {
		t.Fatalf("应截到 %d，实际 %d", MaxCategoryChars, len([]rune(got)))
	}

	if got := NormalizeCategory("  test  "); got != "test" {
		t.Fatalf("应去空白：%q", got)
	}
}

func TestNormalizeAssetName(t *testing.T) {
	long := strings.Repeat("x", 300)
	got := NormalizeAssetName(long)

	if len([]rune(got)) != MaxNameChars {
		t.Fatalf("应截到 %d，实际 %d", MaxNameChars, len([]rune(got)))
	}
}

// ---------- 校验 ----------

func TestValidateAssetSize(t *testing.T) {
	// 空内容
	if reason := ValidateAssetSize(0); reason == "" {
		t.Fatal("空内容应报错")
	}
	// 负数
	if reason := ValidateAssetSize(-1); reason == "" {
		t.Fatal("负数应报错")
	}
	// 正常
	if reason := ValidateAssetSize(1024); reason != "" {
		t.Fatalf("不该报错：%q", reason)
	}
	// 超限
	reason := ValidateAssetSize(MaxAssetBytes + 1)
	if reason == "" {
		t.Fatal("超限应报错")
	}
	if !strings.Contains(reason, "too large") {
		t.Fatalf("原因应说明：%q", reason)
	}
	// 恰好上限
	if reason := ValidateAssetSize(MaxAssetBytes); reason != "" {
		t.Fatalf("恰好上限应通过：%q", reason)
	}
}

func TestValidateDownloadSize(t *testing.T) {
	if reason := ValidateDownloadSize(1024); reason != "" {
		t.Fatalf("不该报错：%q", reason)
	}
	if reason := ValidateDownloadSize(MaxDownloadSize + 1); reason == "" {
		t.Fatal("超限应报错")
	}
}

// **按分段数算深度**。
func TestValidatePathDepth(t *testing.T) {
	// 正常深度
	if reason := ValidatePathDepth("a/b/c"); reason != "" {
		t.Fatalf("不该报错：%q", reason)
	}

	// 超深
	deep := strings.TrimSuffix(strings.Repeat("a/", MaxPathDepth+1), "/")
	reason := ValidatePathDepth(deep)
	if reason == "" {
		t.Fatal("超深应报错")
	}
	if !strings.Contains(reason, "too deep") {
		t.Fatalf("原因应说明：%q", reason)
	}

	// 恰好上限
	exact := strings.TrimSuffix(strings.Repeat("a/", MaxPathDepth), "/")
	if reason := ValidatePathDepth(exact); reason != "" {
		t.Fatalf("恰好上限应通过：%q", reason)
	}
}

// ---------- 资产引用 ----------

func TestAssetRefDict(t *testing.T) {
	asset := AssetRef{
		ID:       "asset-1",
		Name:     "cat.png",
		Type:     "image",
		MIME:     "image/png",
		Bytes:    1024,
		URL:      "/files/cat.png",
		Category: "pets",
		Tags:     []string{"cat"},
	}

	dict := asset.Dict()
	if dict["id"] != "asset-1" {
		t.Fatalf("id 不对：%v", dict)
	}
	if dict["type"] != "image" {
		t.Fatalf("type 不对：%v", dict)
	}

	// nil tags 应变空数组
	empty := AssetRef{}
	if len(empty.Dict()["tags"].([]string)) != 0 {
		t.Fatal("nil tags 应是空数组")
	}
}

func TestDescribeAsset(t *testing.T) {
	asset := AssetRef{Name: "cat.png", Type: "image", Bytes: 1024}
	desc := DescribeAsset(asset)

	if !strings.Contains(desc, "cat.png") {
		t.Fatalf("应含名字：%q", desc)
	}
	if !strings.Contains(desc, "image") {
		t.Fatalf("应含类型：%q", desc)
	}
	if !strings.Contains(desc, "1024") {
		t.Fatalf("应含大小：%q", desc)
	}
}

// ---------- 工作区资产错误 ----------

// **给出可操作的指引**：只说「文件不存在」会让模型反复重试。
func TestWorkspaceAssetError(t *testing.T) {
	// 越界
	message := WorkspaceAssetError("outside", "a.txt")
	if !strings.Contains(message, "outside") {
		t.Fatalf("应说明越界：%q", message)
	}

	// 缺失——应有行动指引
	message = WorkspaceAssetError("missing", "a.txt")
	if !strings.Contains(message, "generate it first") {
		t.Fatalf("应给出指引：%q", message)
	}
	if !strings.Contains(message, "relative to the workspace") {
		t.Fatalf("应说明相对路径：%q", message)
	}

	// 目录
	message = WorkspaceAssetError("directory", "dir")
	if !strings.Contains(message, "directory") {
		t.Fatalf("应说明是目录：%q", message)
	}

	// 未知
	message = WorkspaceAssetError("bogus", "x")
	if message == "" {
		t.Fatal("不该是空")
	}
}

// ---------- 二进制判断 ----------

func TestSniffBinaryAssetKind(t *testing.T) {
	binary := []string{"a.png", "a.mp4", "a.mp3", "a.pdf", "a.docx"}
	for _, name := range binary {
		if !SniffBinaryAssetKind(name) {
			t.Errorf("%q 应是二进制", name)
		}
	}

	text := []string{"a.txt", "a.py", "a.md", "a.json", "a.csv"}
	for _, name := range text {
		if SniffBinaryAssetKind(name) {
			t.Errorf("%q 不该是二进制", name)
		}
	}
}

// ---------- 组合推断 ----------

func TestInferredAsset(t *testing.T) {
	cases := []struct {
		name     string
		wantMIME string
		wantType string
	}{
		{"a.png", "image/png", "image"},
		{"a.pdf", "application/pdf", "document"},
		{"a.json", "application/json", "text"},
		{"a.py", "text/plain", "text"}, // .py 无 MIME 映射，按文本
	}

	for _, c := range cases {
		mime, assetType := InferredAsset(c.name)
		if mime != c.wantMIME {
			t.Errorf("%q 的 MIME 应为 %q，实际 %q", c.name, c.wantMIME, mime)
		}
		if assetType != c.wantType {
			t.Errorf("%q 的类型应为 %q，实际 %q", c.name, c.wantType, assetType)
		}
	}
}

// ---------- 端到端 ----------

// 从提示词到资产引用的完整链路。
func TestMediaEndToEnd(t *testing.T) {
	// 1. 提示词 → 文件名
	name := SanitizeFilename("a beautiful cat") + ".png"
	if name != "a_beautiful_cat.png" {
		t.Fatalf("文件名不对：%q", name)
	}

	// 2. 推断 MIME 与类型
	mime, assetType := InferredAsset(name)
	if mime != "image/png" || assetType != "image" {
		t.Fatalf("推断不对：%q %q", mime, assetType)
	}

	// 3. 归一化标签
	tags := NormalizeTags([]string{"cat", "cute", "cat", ""})
	if len(tags) != 2 {
		t.Fatalf("标签应去重后 2 个：%v", tags)
	}

	// 4. 校验大小
	if reason := ValidateAssetSize(1024); reason != "" {
		t.Fatalf("大小应通过：%q", reason)
	}

	// 5. 构造引用
	asset := AssetRef{
		ID:    "asset-1",
		Name:  name,
		Type:  assetType,
		MIME:  mime,
		Bytes: 1024,
		Tags:  tags,
	}

	dict := asset.Dict()
	if dict["name"] != "a_beautiful_cat.png" {
		t.Fatalf("最终名字不对：%v", dict["name"])
	}
}

// base64 解码后的大小校验。
func TestMediaBase64SizeFlow(t *testing.T) {
	// 构造 100 字节的内容
	content := make([]byte, 100)
	for i := range content {
		content[i] = byte(i)
	}
	encoded := base64.StdEncoding.EncodeToString(content)

	decoded, err := DecodeBase64(encoded)
	if err != nil {
		t.Fatalf("解码失败：%v", err)
	}

	if reason := ValidateAssetSize(len(decoded)); reason != "" {
		t.Fatalf("大小应通过：%q", reason)
	}
}
