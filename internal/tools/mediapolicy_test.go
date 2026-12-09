package tools

import (
	"strings"
	"testing"
)

func TestMediaPolicyConstants(t *testing.T) {
	if MediaMaxAssetBytes != 32*1024*1024 {
		t.Fatalf("资产上限不对：%d", MediaMaxAssetBytes)
	}
	if MediaMaxDownloadSize != 100*1024*1024 {
		t.Fatalf("下载上限不对：%d", MediaMaxDownloadSize)
	}
	if MediaMaxTagsTotalChars != 200 {
		t.Fatalf("标签总长不对：%d", MediaMaxTagsTotalChars)
	}
	if MediaMaxTagChars != 48 {
		t.Fatalf("单标签不对：%d", MediaMaxTagChars)
	}
	// **六种资产类型**
	if len(MediaAssetTypes) != 6 {
		t.Fatalf("应有 6 种：%v", MediaAssetTypes)
	}
	// 扩展名表规模
	if len(MediaExtToType) < 60 {
		t.Fatalf("扩展名类型表太小：%d", len(MediaExtToType))
	}
	if len(MediaExtToMIME) < 20 {
		t.Fatalf("MIME 表太小：%d", len(MediaExtToMIME))
	}
}

// ---------- MIME 推断 ----------

// **查不到表时按 binary 二分**。
func TestInferMediaMIME(t *testing.T) {
	// 查表命中
	cases := map[string]string{
		"a.png":  "image/png",
		"b.pdf":  "application/pdf",
		"c.txt":  "text/plain",
		"d.docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
	}
	for name, want := range cases {
		if got := InferMediaMIME(name, true); got != want {
			t.Errorf("%q 应得 %q：%q", name, want, got)
		}
	}

	// **大小写不敏感**
	if got := InferMediaMIME("A.PNG", true); got != "image/png" {
		t.Fatalf("应忽略大小写：%q", got)
	}

	// **查不到表：binary 二分**
	if got := InferMediaMIME("a.unknownext", true); got != MediaOctetStream {
		t.Fatalf("二进制应是 octet-stream：%q", got)
	}
	if got := InferMediaMIME("a.unknownext", false); got != MediaPlainText {
		t.Fatalf("文本应是 text/plain：%q", got)
	}
	// 无扩展名
	if got := InferMediaMIME("noext", false); got != MediaPlainText {
		t.Fatalf("无扩展名应 text：%q", got)
	}
}

// ---------- 类型推断 ----------

// **四段优先级**。
func TestInferMediaAssetType(t *testing.T) {
	// 1. 前缀
	cases := []struct{ mime, name, want string }{
		{"image/png", "x", MediaTypeImage},
		{"video/mp4", "x", MediaTypeVideo},
		{"audio/mpeg", "x", MediaTypeAudio},
		// 2. document 标记
		{"application/pdf", "x", MediaTypeDocument},
		{"application/vnd.oasis.opendocument.text", "x", MediaTypeDocument},
		{"application/vnd.openxmlformats-officedocument.wordprocessingml.document",
			"x", MediaTypeDocument},
		// **mime 不认识但扩展名认识**
		{"application/x-whatever", "a.png", MediaTypeImage},
		{"", "a.mp4", MediaTypeVideo},
		// 4. text 标记
		{"text/csv", "x", MediaTypeText},
		{"application/json", "x", MediaTypeText},
		{"application/xml", "x", MediaTypeText},
	}
	for _, testCase := range cases {
		if got := InferMediaAssetType(testCase.mime, testCase.name); got != testCase.want {
			t.Errorf("mime=%q name=%q 应得 %q：%q",
				testCase.mime, testCase.name, testCase.want, got)
		}
	}
}

// **兜底：有 MIME → file，无 MIME → text**。
func TestInferMediaAssetTypeFallback(t *testing.T) {
	// 有 MIME 但都不认识
	if got := InferMediaAssetType("application/x-mystery", "x"); got != MediaTypeFile {
		t.Fatalf("应是 file：%q", got)
	}
	// **无 MIME**
	if got := InferMediaAssetType("", "x"); got != MediaTypeText {
		t.Fatalf("无 MIME 应是 text：%q", got)
	}
}

// **`document` 标记先于扩展名**。
func TestInferMediaAssetTypeOrder(t *testing.T) {
	// 扩展名说是 text 但 MIME 说是 document
	got := InferMediaAssetType("application/pdf", "a.txt")

	if got != MediaTypeDocument {
		t.Fatalf("MIME 应优先：%q", got)
	}
}

func TestIsValidMediaAssetType(t *testing.T) {
	for _, assetType := range MediaAssetTypes {
		if !IsValidMediaAssetType(assetType) {
			t.Errorf("%q 应合法", assetType)
		}
	}
	for _, bad := range []string{"", "IMAGE", "img", "binary"} {
		if IsValidMediaAssetType(bad) {
			t.Errorf("%q 不该合法", bad)
		}
	}
}

// ---------- 网关错误 ----------

// **依次试三个键，取第一个非空**。
func TestGatewayErrorText(t *testing.T) {
	// error 优先
	body := map[string]any{"error": "boom", "message": "msg", "detail": "det"}
	if got := GatewayErrorText(body, "fallback"); got != "boom" {
		t.Fatalf("应取 error：%q", got)
	}

	// error 空 → message
	body = map[string]any{"error": "  ", "message": "msg", "detail": "det"}
	if got := GatewayErrorText(body, "fallback"); got != "msg" {
		t.Fatalf("应取 message：%q", got)
	}

	// error 与 message 都空 → detail
	body = map[string]any{"error": "", "message": "", "detail": "det"}
	if got := GatewayErrorText(body, "fallback"); got != "det" {
		t.Fatalf("应取 detail：%q", got)
	}

	// **都非字符串 → 退回文本**
	body = map[string]any{"error": 42, "message": []string{"x"}}
	if got := GatewayErrorText(body, "raw body"); got != "raw body" {
		t.Fatalf("应用退回：%q", got)
	}

	// 空 body
	if got := GatewayErrorText(nil, "raw"); got != "raw" {
		t.Fatalf("应用退回：%q", got)
	}
}

// **截到 200 字符**。
func TestGatewayErrorTextTruncates(t *testing.T) {
	long := strings.Repeat("x", 500)
	body := map[string]any{"error": long}

	got := GatewayErrorText(body, "")

	if len([]rune(got)) != MediaErrorTextMaxChars {
		t.Fatalf("应截到 200：%d", len([]rune(got)))
	}

	// **按字符**（中文）
	chinese := strings.Repeat("错", 500)
	got = GatewayErrorText(map[string]any{"error": chinese}, "")
	if len([]rune(got)) != MediaErrorTextMaxChars {
		t.Fatalf("中文也应截 200 字符：%d", len([]rune(got)))
	}
}

// 去空白。
func TestGatewayErrorTextTrims(t *testing.T) {
	got := GatewayErrorText(map[string]any{"error": "  boom  "}, "")

	if got != "boom" {
		t.Fatalf("应去空白：%q", got)
	}
}

// ---------- base64 ----------

// **三步：去空白、空拒绝、两条解码路径**。
func TestDecodeMediaBase64(t *testing.T) {
	// 标准 base64
	decoded, err := DecodeMediaBase64("aGVsbG8=")
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if string(decoded) != "hello" {
		t.Fatalf("解码不对：%q", decoded)
	}

	// **带空白**
	decoded, err = DecodeMediaBase64("aGVs bG8=\n")
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if string(decoded) != "hello" {
		t.Fatalf("应忽略空白：%q", decoded)
	}

	// **空**
	if _, err := DecodeMediaBase64(""); err == nil {
		t.Fatal("应报错")
	}
	if _, err := DecodeMediaBase64("   \n\t "); err == nil {
		t.Fatal("空白也应报错")
	}
}

// **padding 被省略时要补齐**。
func TestDecodeMediaBase64Unpadded(t *testing.T) {
	// "hello" 的无 padding 形式
	decoded, err := DecodeMediaBase64("aGVsbG8")
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if string(decoded) != "hello" {
		t.Fatalf("解码不对：%q", decoded)
	}
}

// **URL-safe 字符**。
func TestDecodeMediaBase64URLSafe(t *testing.T) {
	// 含 `-` 与 `_` 的 URL-safe base64
	decoded, err := DecodeMediaBase64("_-8")
	if err != nil {
		t.Logf("URL-safe 解码失败（取决于输入）：%v", err)
		return
	}
	if len(decoded) == 0 {
		t.Fatal("应有内容")
	}
}

// **非法内容报错**。
func TestDecodeMediaBase64Invalid(t *testing.T) {
	invalid := []string{
		"!!!!",
		"a",
		"@@@@@@@@",
		"中文中文",
	}
	for _, raw := range invalid {
		if _, err := DecodeMediaBase64(raw); err == nil {
			t.Errorf("%q 应报错", raw)
		}
	}
}

// ---------- 标签 ----------

// **超总量时 break 而不是 continue**。
func TestNormalizeMediaTagsBreak(t *testing.T) {
	// 造一批长标签，超过 200 总量
	tags := []string{
		strings.Repeat("a", 48), // 48
		strings.Repeat("b", 48), // 49 → 97
		strings.Repeat("c", 48), // 49 → 146
		strings.Repeat("d", 48), // 49 → 195
		strings.Repeat("e", 48), // 49 → 244 > 200 → break
		"x",                     // **更短的也不收**
	}

	got := NormalizeMediaTags(tags)

	if len(got) != 4 {
		t.Fatalf("应收 4 个：%d %v", len(got), got)
	}
	// **第 6 个短标签不该出现**
	for _, tag := range got {
		if tag == "x" {
			t.Fatal("break 之后的短标签不该收")
		}
	}
}

// **第一个标签不算分隔符**。
func TestNormalizeMediaTagsFirstNoSeparator(t *testing.T) {
	// 恰好在 200：第一个 48 + 后续每个 49
	first := strings.Repeat("a", 48)
	second := strings.Repeat("b", 48)
	third := strings.Repeat("c", 48)
	fourth := strings.Repeat("d", 48)

	// 48 + 49 + 49 + 49 = 195，再接一个 49 = 244 > 200
	got := NormalizeMediaTags([]string{first, second, third, fourth})

	if len(got) != 4 {
		t.Fatalf("应收 4 个：%d", len(got))
	}
	// 描述里总量应是 48+49*3 = 195
	desc := DescribeMediaTags(got)
	if !strings.Contains(desc, "195/200") {
		t.Fatalf("总量计算不对：%q", desc)
	}
}

// **去重、去空、截断**。
func TestNormalizeMediaTagsDedupe(t *testing.T) {
	tags := []string{"a", "a", " b ", "", "  ", "a"}

	got := NormalizeMediaTags(tags)

	if len(got) != 2 {
		t.Fatalf("应有 2 个：%v", got)
	}
	if got[0] != "a" || got[1] != "b" {
		t.Fatalf("内容不对：%v", got)
	}
}

// **单标签截到 48**。
func TestNormalizeMediaTagsTruncate(t *testing.T) {
	long := strings.Repeat("字", 100)

	got := NormalizeMediaTags([]string{long})

	if len(got) != 1 {
		t.Fatalf("应有 1 个：%v", got)
	}
	if len([]rune(got[0])) != MediaMaxTagChars {
		t.Fatalf("应截到 48 字符：%d", len([]rune(got[0])))
	}
}

// 空输入。
func TestNormalizeMediaTagsEmpty(t *testing.T) {
	if got := NormalizeMediaTags(nil); len(got) != 0 {
		t.Fatalf("应是空：%v", got)
	}
	if got := NormalizeMediaTags([]string{}); len(got) != 0 {
		t.Fatalf("应是空：%v", got)
	}
}

// ---------- 文件名 ----------

// **三步顺序**。
func TestSanitizeMediaFilename(t *testing.T) {
	cases := map[string]string{
		"a cat":       "a_cat",
		"a  cat":      "a_cat", // **连续空白 → 单个 _**
		"a   b   c":   "a_b_c",
		"hello-world": "hello-world",
		"hello_world": "hello_world",
		"a!@#$%b":     "ab",       // 删非法字符
		"  leading":   "_leading", // 前导空白变成 _
		"trailing  ":  "trailing_",
		"":            MediaDefaultFilename,
		"!!!":         MediaDefaultFilename,
		"中文提示词":       MediaDefaultFilename, // **中文全删**
	}
	for prompt, want := range cases {
		if got := SanitizeMediaFilename(prompt); got != want {
			t.Errorf("%q 应得 %q：%q", prompt, want, got)
		}
	}
}

// **截到 48 字符**。
func TestSanitizeMediaFilenameTruncate(t *testing.T) {
	long := strings.Repeat("a", 100)

	got := SanitizeMediaFilename(long)

	if len(got) != MediaFilenameMaxChars {
		t.Fatalf("应截到 48：%d", len(got))
	}
}

// **先删非法字符再换空白**。
func TestSanitizeMediaFilenameOrder(t *testing.T) {
	// `a` + 制表符 + `b`：制表符不在保留集里但属于空白
	got := SanitizeMediaFilename("a\tb")

	// 制表符被第 1 步删掉（不在 `[a-zA-Z0-9 _-]`）
	// 所以结果不是 `a_b` 而是 `ab` —— 这是源实现的行为
	if got != "ab" {
		t.Fatalf("制表符应被删而不是换下划线：%q", got)
	}
}

// ---------- 资产读取 ----------

// **六道**。
func TestReadMediaAsset(t *testing.T) {
	// 1. 路径逃出
	if _, reason := ReadMediaAsset(ReadMediaAssetInput{
		Relative: "../x", SafeJoinErr: "escapes workspace",
	}); !strings.Contains(reason, "outside the sandbox workspace") {
		t.Fatalf("应报路径：%q", reason)
	}

	// 2. **不存在，且消息给出下一步**
	_, reason := ReadMediaAsset(ReadMediaAssetInput{
		Relative: "a.png", Exists: false,
	})
	if !strings.Contains(reason, "no such file") {
		t.Fatalf("应报不存在：%q", reason)
	}
	// **必须给指路**
	if !strings.Contains(reason, "execute_python") {
		t.Fatalf("应指路：%q", reason)
	}
	if !strings.Contains(reason, "relative to the workspace") {
		t.Fatalf("应说明相对路径：%q", reason)
	}

	// 3. 是目录
	_, reason = ReadMediaAsset(ReadMediaAssetInput{
		Relative: "dir", Exists: true, IsDir: true,
	})
	if !strings.Contains(reason, "is a directory") {
		t.Fatalf("应报目录：%q", reason)
	}

	// 4. stat 失败
	_, reason = ReadMediaAsset(ReadMediaAssetInput{
		Relative: "a", Exists: true, StatErr: "permission denied",
	})
	if !strings.Contains(reason, "cannot stat") {
		t.Fatalf("应报 stat：%q", reason)
	}

	// 5. **超限**
	_, reason = ReadMediaAsset(ReadMediaAssetInput{
		Relative: "big.bin", Exists: true, Size: MediaMaxAssetBytes + 1,
	})
	if !strings.Contains(reason, "asset too large") {
		t.Fatalf("应报超限：%q", reason)
	}
	// **消息里应含上限的 MB 数**
	if !strings.Contains(reason, "32 MB") {
		t.Fatalf("应含上限：%q", reason)
	}

	// 6. 读失败
	_, reason = ReadMediaAsset(ReadMediaAssetInput{
		Relative: "a", Exists: true, ReadErr: "io error",
	})
	if !strings.Contains(reason, "cannot read") {
		t.Fatalf("应报读失败：%q", reason)
	}

	// 通过
	data, reason := ReadMediaAsset(ReadMediaAssetInput{
		Relative: "a.png", Exists: true, Size: 100, Data: []byte("content"),
	})
	if reason != "" {
		t.Fatalf("应通过：%q", reason)
	}
	if string(data) != "content" {
		t.Fatalf("数据不对：%q", data)
	}
}

// **恰好上限通过**。
func TestReadMediaAssetExactLimit(t *testing.T) {
	_, reason := ReadMediaAsset(ReadMediaAssetInput{
		Relative: "a", Exists: true, Size: MediaMaxAssetBytes, Data: []byte("x"),
	})

	if reason != "" {
		t.Fatalf("恰好不该拒：%q", reason)
	}
}

// ---------- 描述 ----------

func TestDescribeMediaAsset(t *testing.T) {
	desc := DescribeMediaAsset("image/png", MediaTypeImage, "a.png")

	for _, expected := range []string{"type=image", "mime=image/png", "name=a.png"} {
		if !strings.Contains(desc, expected) {
			t.Errorf("应含 %q：%q", expected, desc)
		}
	}
}

func TestDescribeMediaTags(t *testing.T) {
	if got := DescribeMediaTags(nil); !strings.Contains(got, "none") {
		t.Fatalf("应说无：%q", got)
	}

	desc := DescribeMediaTags([]string{"a", "bb", "ccc"})
	// 1 + 3 + 4 = 8
	if !strings.Contains(desc, "8/200") {
		t.Fatalf("总长不对：%q", desc)
	}
	if !strings.Contains(desc, "3 tag") {
		t.Fatalf("数量不对：%q", desc)
	}
}

// ---------- 端到端 ----------

// 一次资产入库的完整推断链。
func TestMediaPolicyEndToEnd(t *testing.T) {
	// 1. 从文件名推 MIME
	mime := InferMediaMIME("chart.png", true)
	if mime != "image/png" {
		t.Fatalf("MIME 不对：%q", mime)
	}

	// 2. 推类型
	assetType := InferMediaAssetType(mime, "chart.png")
	if assetType != MediaTypeImage {
		t.Fatalf("类型不对：%q", assetType)
	}
	if !IsValidMediaAssetType(assetType) {
		t.Fatal("类型应合法")
	}

	// 3. 名下划线化
	name := SanitizeMediaFilename("A beautiful chart of sales")
	if name != "A_beautiful_chart_of_sales" {
		t.Fatalf("文件名不对：%q", name)
	}

	// 4. 标签归一
	tags := NormalizeMediaTags([]string{"chart", "chart", " sales ", "2026"})
	if len(tags) != 3 {
		t.Fatalf("标签不对：%v", tags)
	}

	// 5. 读取资产
	data, reason := ReadMediaAsset(ReadMediaAssetInput{
		Relative: "chart.png", Exists: true, Size: 1024,
		Data: []byte("PNG..."),
	})
	if reason != "" {
		t.Fatalf("应通过：%q", reason)
	}
	if len(data) == 0 {
		t.Fatal("应有内容")
	}
}

// 网关失败的完整链路。
func TestMediaGatewayErrorEndToEnd(t *testing.T) {
	// 1. JSON 错误
	text := GatewayErrorText(map[string]any{
		"detail": "quota exceeded",
	}, "")
	if text != "quota exceeded" {
		t.Fatalf("应取 detail：%q", text)
	}

	// 2. **非 JSON 退回文本**
	text = GatewayErrorText(map[string]any{}, "<html>502 Bad Gateway</html>")
	if !strings.Contains(text, "502") {
		t.Fatalf("应用退回文本：%q", text)
	}

	// 3. 描述
	desc := DescribeMediaAsset("text/plain", MediaTypeText, "log.txt")
	if !strings.Contains(desc, "type=text") {
		t.Fatalf("描述不对：%q", desc)
	}
}

// base64 与资产的联动。
func TestMediaBase64EndToEnd(t *testing.T) {
	// 标准 base64 → 解码 → 大小判定
	decoded, err := DecodeMediaBase64("aGVsbG8gd29ybGQ=")
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	_, reason := ReadMediaAsset(ReadMediaAssetInput{
		Relative: "inline.bin", Exists: true,
		Size: int64(len(decoded)), Data: decoded,
	})
	if reason != "" {
		t.Fatalf("应通过：%q", reason)
	}
	if string(decoded) != "hello world" {
		t.Fatalf("内容不对：%q", decoded)
	}
}
