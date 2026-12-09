package agent

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

func TestOffloadConstants(t *testing.T) {
	// 与 media_offload.py:12-14 一致
	if DefaultOffloadMinBytes != 8192 {
		t.Fatalf("最小字节应为 8KB，实际 %d", DefaultOffloadMinBytes)
	}
	if MaxInlineBytes != 8388608 {
		t.Fatalf("最大内联应为 8MB，实际 %d", MaxInlineBytes)
	}
	if TruncationMark != "...(argument truncated)" {
		t.Fatalf("截断标记不对：%q", TruncationMark)
	}
}

// ---------- 属性转义 ----------

// **四个字符都要转**：属性值里的引号会提前闭合标签。
func TestEscapeAttr(t *testing.T) {
	cases := map[string]string{
		"normal":      "normal",
		`a"b`:         "a&quot;b",
		"a<b":         "a&lt;b",
		"a>b":         "a&gt;b",
		"a&b":         "a&amp;b",
		`<script>"x"`: "&lt;script&gt;&quot;x&quot;",
	}

	for input, want := range cases {
		if got := EscapeAttr(input); got != want {
			t.Errorf("EscapeAttr(%q) = %q，期望 %q", input, got, want)
		}
	}
}

// & 要先转，否则会二次转义。
func TestEscapeAttrOrder(t *testing.T) {
	// `&quot;` 输入里的 & 应变成 &amp;
	got := EscapeAttr("&quot;")
	if got != "&amp;quot;" {
		t.Fatalf("应正确转义 &：%q", got)
	}
}

// ---------- 扩展名 ----------

func TestExtensionFor(t *testing.T) {
	cases := map[string]string{
		"image/png":       ".png",
		"image/jpeg":      ".jpg",
		"image/webp":      ".webp",
		"image/gif":       ".gif",
		"application/pdf": ".pdf",
		"audio/mpeg":      ".mp3",
		"audio/wav":       ".wav",
		"text/plain":      ".txt",
		"unknown/type":    ".bin",
		"":                ".bin",
	}

	for mime, want := range cases {
		if got := ExtensionFor(mime); got != want {
			t.Errorf("ExtensionFor(%q) = %q，期望 %q", mime, got, want)
		}
	}
}

// ---------- base64 估算 ----------

// 每 4 个 base64 字符编码 3 字节。
func TestBase64ApproxBytes(t *testing.T) {
	cases := map[int]int{
		0:   0,
		4:   3,
		8:   6,
		100: 75,
		64:  48,
	}
	for length, want := range cases {
		if got := Base64ApproxBytes(length); got != want {
			t.Errorf("Base64ApproxBytes(%d) = %d，期望 %d", length, got, want)
		}
	}
}

// ---------- data URL 解析 ----------

func makeDataURL(mime string, payloadLen int) string {
	payload := strings.Repeat("A", payloadLen)
	return "data:" + mime + ";base64," + payload
}

func TestFindDataURLs(t *testing.T) {
	text := "前缀 " + makeDataURL("image/png", 200) + " 后缀"

	urls := FindDataURLs(text, 100)
	if len(urls) != 1 {
		t.Fatalf("应找到 1 个：%v", urls)
	}
	if urls[0].Mime != "image/png" {
		t.Fatalf("MIME 不对：%q", urls[0].Mime)
	}
	// 200 字符 → 150 字节
	if urls[0].ApproxBytes != 150 {
		t.Fatalf("字节估算不对：%d", urls[0].ApproxBytes)
	}
}

// **小于 minBytes 的跳过**：小图留在上下文里比下放更划算。
func TestFindDataURLsBelowMin(t *testing.T) {
	text := makeDataURL("image/png", 100) // 约 75 字节

	if urls := FindDataURLs(text, 1000); len(urls) != 0 {
		t.Fatalf("小于阈值应跳过：%v", urls)
	}
}

// payload 至少要 64 字符才匹配。
func TestFindDataURLsShortPayload(t *testing.T) {
	text := "data:image/png;base64,short"

	if urls := FindDataURLs(text, 1); len(urls) != 0 {
		t.Fatalf("太短不该匹配：%v", urls)
	}
}

func TestFindDataURLsNoData(t *testing.T) {
	if urls := FindDataURLs("普通文本", 100); len(urls) != 0 {
		t.Fatalf("不该找到：%v", urls)
	}
}

// 多个 data URL。
func TestFindDataURLsMultiple(t *testing.T) {
	text := makeDataURL("image/png", 200) + " 中间 " + makeDataURL("image/jpeg", 300)

	urls := FindDataURLs(text, 100)
	if len(urls) != 2 {
		t.Fatalf("应找到 2 个：%v", urls)
	}
	if urls[0].Mime != "image/png" || urls[1].Mime != "image/jpeg" {
		t.Fatalf("MIME 不对：%v", urls)
	}
}

// ---------- 标签生成 ----------

func TestOmittedMediaTag(t *testing.T) {
	tag := OmittedMediaTag(OmitTooLarge, "image/png", 1000)

	if !strings.Contains(tag, `reason="too_large"`) {
		t.Fatalf("应含原因：%q", tag)
	}
	if !strings.Contains(tag, `mime="image/png"`) {
		t.Fatalf("应含 MIME：%q", tag)
	}
	if !strings.Contains(tag, `bytes="1000"`) {
		t.Fatalf("应含字节数：%q", tag)
	}
	if !strings.HasPrefix(tag, "<media_omitted ") {
		t.Fatalf("格式不对：%q", tag)
	}
}

// 属性值要转义。
func TestOmittedMediaTagEscapes(t *testing.T) {
	tag := OmittedMediaTag(`"evil"`, `a<b`, 1)

	if strings.Contains(tag, `reason=""evil""`) {
		t.Fatalf("应转义引号：%q", tag)
	}
	if !strings.Contains(tag, "&lt;") {
		t.Fatalf("应转义尖括号：%q", tag)
	}
}

// **带上工具提示**：模型看到就知道该怎么继续看这张图。
func TestMediaRefTag(t *testing.T) {
	// 图片
	tag := MediaRefTag("asset-1", "/path/a.png", "image/png", 5000)
	if !strings.Contains(tag, `tool="vision_analyze"`) {
		t.Fatalf("图片应用 vision_analyze：%q", tag)
	}
	if !strings.Contains(tag, `id="asset-1"`) {
		t.Fatalf("应含 ID：%q", tag)
	}

	// 非图片
	tag = MediaRefTag("asset-2", "/path/a.pdf", "application/pdf", 10000)
	if !strings.Contains(tag, `tool="file_analyzer"`) {
		t.Fatalf("非图片应用 file_analyzer：%q", tag)
	}
}

func TestIsMediaRef(t *testing.T) {
	refs := []string{
		`<media_ref id="a" path="b" />`,
		`  <media_ref id="a" />`,
		`<media_omitted reason="x" />`,
	}
	for _, text := range refs {
		if !IsMediaRef(text) {
			t.Errorf("%q 应是媒体标签", text)
		}
	}

	notRefs := []string{"普通文本", "<div>", "", "<media"}
	for _, text := range notRefs {
		if IsMediaRef(text) {
			t.Errorf("%q 不该是媒体标签", text)
		}
	}
}

// ---------- 改写 data URL ----------

// 成功的落盘。
func TestRewriteDataURLSuccess(t *testing.T) {
	payload := base64.StdEncoding.EncodeToString([]byte("fake image data"))
	persister := func(name, mime string, data []byte) (string, string, bool) {
		return "asset-1", "/files/a.png", true
	}
	_ = persister

	p := func(name string, data []byte, mime string) (string, string, bool) {
		return "asset-1", "/files/a.png", true
	}
	tag := RewriteDataURL("image/png", payload, p)

	if !strings.HasPrefix(tag, "<media_ref ") {
		t.Fatalf("应是引用标签：%q", tag)
	}
	if !strings.Contains(tag, `id="asset-1"`) {
		t.Fatalf("ID 不对：%q", tag)
	}
}

// **坏 base64 留下痕迹但不猜内容**。
func TestRewriteDataURLBadBase64(t *testing.T) {
	tag := RewriteDataURL("image/png", "!!!not base64!!!", nil)

	if !strings.Contains(tag, OmitInvalidBase64) {
		t.Fatalf("应说明 base64 无效：%q", tag)
	}
}

// 落盘失败。
func TestRewriteDataURLPersistFailed(t *testing.T) {
	payload := base64.StdEncoding.EncodeToString([]byte("data"))
	failing := func(string, []byte, string) (string, string, bool) {
		return "", "", false
	}

	tag := RewriteDataURL("image/png", payload, failing)
	if !strings.Contains(tag, OmitOffloadFailed) {
		t.Fatalf("应说明落盘失败：%q", tag)
	}
}

// nil persister 也算落盘失败。
func TestRewriteDataURLNilPersister(t *testing.T) {
	payload := base64.StdEncoding.EncodeToString([]byte("data"))
	tag := RewriteDataURL("image/png", payload, nil)

	if !strings.Contains(tag, OmitOffloadFailed) {
		t.Fatalf("应说明落盘失败：%q", tag)
	}
}

// **超 8MB 直接拒绝**，不解码。
func TestRewriteDataURLTooLarge(t *testing.T) {
	// 构造一个估算超过 8MB 的 payload 长度
	// 8MB / 3 * 4 ≈ 11.2M 字符
	payloadLen := MaxInlineBytes/3*4 + 100
	payload := strings.Repeat("A", payloadLen)

	tag := RewriteDataURL("image/png", payload, nil)

	if !strings.Contains(tag, OmitTooLarge) {
		t.Fatalf("应说明太大：%q", tag)
	}
}

func TestRewriteText(t *testing.T) {
	payload := strings.Repeat("A", 400) // 300 字节
	text := "开头 " + "data:image/png;base64," + payload + " 结尾"

	p := func(string, []byte, string) (string, string, bool) {
		return "asset-1", "/a.png", true
	}

	rewritten := RewriteText(text, 100, p)
	if strings.Contains(rewritten, "base64,") {
		t.Fatalf("应被替换：%q", rewritten)
	}
	if !strings.Contains(rewritten, "<media_ref") {
		t.Fatalf("应含引用：%q", rewritten)
	}
	// 前后文保留
	if !strings.HasPrefix(rewritten, "开头 ") {
		t.Fatalf("前缀应保留：%q", rewritten)
	}
	if !strings.HasSuffix(rewritten, " 结尾") {
		t.Fatalf("后缀应保留：%q", rewritten)
	}
}

// 没有 data URL 时返回原串（让调用方能判断有没有变）。
func TestRewriteTextNoChange(t *testing.T) {
	text := "普通文本"
	if got := RewriteText(text, 100, nil); got != text {
		t.Fatalf("应原样返回：%q", got)
	}
}

// 小于阈值的不替换。
func TestRewriteTextBelowMin(t *testing.T) {
	text := "data:image/png;base64," + strings.Repeat("A", 100)
	if got := RewriteText(text, 10000, nil); got != text {
		t.Fatalf("小于阈值应原样返回：%q", got)
	}
}

func TestOffloadMinBytesFor(t *testing.T) {
	if got := OffloadMinBytesFor(0); got != DefaultOffloadMinBytes {
		t.Fatalf("应返回默认值：%d", got)
	}
	if got := OffloadMinBytesFor(-1); got != DefaultOffloadMinBytes {
		t.Fatalf("负值应返回默认值：%d", got)
	}
	if got := OffloadMinBytesFor(1234); got != 1234 {
		t.Fatalf("正常值应原样：%d", got)
	}
}

// ---------- 视觉适配 ----------

// **告诉模型该怎么做**，而不只是说"看不了"。
func TestVisionlessNote(t *testing.T) {
	note := VisionlessNote("gpt-3.5")

	if !strings.Contains(note, "gpt-3.5") {
		t.Fatalf("应含模型名：%q", note)
	}
	if !strings.Contains(note, "vision_analyze") {
		t.Fatalf("应指引调用工具：%q", note)
	}
}

func TestIsImagePart(t *testing.T) {
	image := map[string]any{
		"image_url": map[string]any{"url": "data:image/png;base64,x"},
	}
	if !IsImagePart(image) {
		t.Fatal("应是图片")
	}

	// 各种不是的
	notImage := []map[string]any{
		{"type": "text", "text": "hi"},
		{"image_url": "not a dict"},
		{"image_url": map[string]any{}},
		{"image_url": map[string]any{"url": 42}},
	}
	for _, part := range notImage {
		if IsImagePart(part) {
			t.Errorf("%v 不该是图片", part)
		}
	}
}

func TestAdaptImagesForModel(t *testing.T) {
	messages := []map[string]any{
		{
			"role": "user",
			"content": []any{
				map[string]any{"type": "text", "text": "看图"},
				map[string]any{
					"image_url": map[string]any{"url": "data:image/png;base64,x"},
				},
			},
		},
	}

	// 支持视觉：原样返回
	same := AdaptImagesForModel(messages, "gpt-4o", true)
	if len(same) != 1 {
		t.Fatalf("应原样返回：%v", same)
	}

	// 不支持视觉：替换
	adapted := AdaptImagesForModel(messages, "gpt-3.5", false)
	blocks := adapted[0]["content"].([]any)
	if len(blocks) != 2 {
		t.Fatalf("应有 2 个块：%v", blocks)
	}
	// 第二个块应变成文字
	second := blocks[1].(map[string]any)
	if second["type"] != "text" {
		t.Fatalf("应变成文字块：%v", second)
	}
	if !strings.Contains(second["text"].(string), "vision_analyze") {
		t.Fatalf("应含工具指引：%v", second)
	}
}

// 没有图片的消息原样通过。
func TestAdaptImagesNoImages(t *testing.T) {
	messages := []map[string]any{{"role": "user", "content": "纯文本"}}
	adapted := AdaptImagesForModel(messages, "m", false)

	if len(adapted) != 1 {
		t.Fatalf("应原样返回：%v", adapted)
	}
}

// ---------- 值截断 ----------

// **按 rune 截断**：按字节算中文会被截掉三分之二。
func TestTrimValues(t *testing.T) {
	// 字符串
	long := strings.Repeat("中", 100)
	got := TrimValues(long, 10).(string)

	runes := []rune(got)
	if len(runes) != 10+len([]rune(TruncationMark)) {
		t.Fatalf("应截到 10 个字符加标记，实际 %d", len(runes))
	}
	if !strings.HasSuffix(got, TruncationMark) {
		t.Fatalf("应带标记：%q", got)
	}

	// 未超预算原样返回
	if got := TrimValues("短", 10).(string); got != "短" {
		t.Fatalf("不该截断：%q", got)
	}

	// 嵌套结构
	nested := map[string]any{
		"list": []any{long, "短"},
		"map":  map[string]any{"k": long},
	}
	trimmed := TrimValues(nested, 5).(map[string]any)

	list := trimmed["list"].([]any)
	if !strings.HasSuffix(list[0].(string), TruncationMark) {
		t.Fatalf("列表里的长串应截断：%v", list[0])
	}
	if list[1].(string) != "短" {
		t.Fatalf("短串不该动：%v", list[1])
	}

	innerMap := trimmed["map"].(map[string]any)
	if !strings.HasSuffix(innerMap["k"].(string), TruncationMark) {
		t.Fatalf("map 里的长串应截断：%v", innerMap["k"])
	}

	// 非字符串原样
	if got := TrimValues(42, 5); got != 42 {
		t.Fatalf("数字不该动：%v", got)
	}
	if got := TrimValues(nil, 5); got != nil {
		t.Fatalf("nil 不该动：%v", got)
	}
}

// ---------- 骨架降级 ----------

// 短 JSON 原样返回。
func TestSkeletonJSONShort(t *testing.T) {
	raw := `{"a":1}`
	if got := SkeletonJSON(raw, 100); got != raw {
		t.Fatalf("短 JSON 应原样：%q", got)
	}
}

// limit <= 0 时不动。
func TestSkeletonJSONNoLimit(t *testing.T) {
	raw := `{"long":"` + strings.Repeat("x", 1000) + `"}`
	if got := SkeletonJSON(raw, 0); got != raw {
		t.Fatalf("无限制应原样：%q", got)
	}
}

// **第一级：截断值**。
func TestSkeletonJSONTrimsValues(t *testing.T) {
	raw := `{"content":"` + strings.Repeat("x", 500) + `"}`

	skeleton := SkeletonJSON(raw, 200)

	if len([]rune(skeleton)) > 200 {
		t.Fatalf("不应超过 200：%d", len([]rune(skeleton)))
	}
	// 应该还是合法 JSON
	var parsed map[string]any
	if err := json.Unmarshal([]byte(skeleton), &parsed); err != nil {
		t.Fatalf("应是合法 JSON：%q", skeleton)
	}
	// 应保留 content 键
	if _, ok := parsed["content"]; !ok {
		t.Fatalf("应保留键：%v", parsed)
	}
}

// **结果一定是合法 JSON**。
func TestSkeletonJSONAlwaysValid(t *testing.T) {
	cases := []string{
		`{"a":"` + strings.Repeat("x", 500) + `"}`,
		`["` + strings.Repeat("y", 500) + `"]`,
		`{"a":1,"b":"` + strings.Repeat("z", 300) + `"}`,
		"not json at all " + strings.Repeat("w", 500),
	}

	for _, raw := range cases {
		skeleton := SkeletonJSON(raw, 100)
		var parsed any
		if err := json.Unmarshal([]byte(skeleton), &parsed); err != nil {
			t.Errorf("输出应是合法 JSON：%q（输入 %d 字符）", skeleton, len(raw))
		}
	}
}

// **长度一定不超过 limit**。
func TestSkeletonJSONRespectsLimit(t *testing.T) {
	limits := []int{50, 100, 200, 500}

	raw := `{"big":"` + strings.Repeat("x", 2000) + `"}`
	for _, limit := range limits {
		skeleton := SkeletonJSON(raw, limit)
		if len([]rune(skeleton)) > limit {
			t.Errorf("limit=%d 时输出 %d 字符超限：%q",
				limit, len([]rune(skeleton)), skeleton)
		}
	}
}

// 非 JSON 输入走 placeholder 路径。
func TestSkeletonJSONNonJSON(t *testing.T) {
	raw := strings.Repeat("not json ", 200)

	skeleton := SkeletonJSON(raw, 100)

	var parsed map[string]any
	if err := json.Unmarshal([]byte(skeleton), &parsed); err != nil {
		t.Fatalf("应是合法 JSON：%q", skeleton)
	}
	if _, ok := parsed["_raw"]; !ok {
		t.Fatalf("应含 _raw：%v", parsed)
	}
	if parsed["_note"] != TruncationMark {
		t.Fatalf("应含标记：%v", parsed)
	}
}

// 极小的 limit 返回 "{}"。
func TestSkeletonJSONTinyLimit(t *testing.T) {
	raw := strings.Repeat("x", 10000)
	got := SkeletonJSON(raw, 5)

	// 兜底是 "{}"
	if len([]rune(got)) > 5 {
		t.Fatalf("应不超过 5 字符：%q", got)
	}
}

// ---------- 参数截断 ----------

func TestTruncateToolCallArguments(t *testing.T) {
	longArgs := `{"content":"` + strings.Repeat("x", 1000) + `"}`
	messages := []map[string]any{
		{
			"role": "assistant",
			"tool_calls": []any{
				map[string]any{
					"id":        "call-1",
					"name":      "write_file",
					"arguments": longArgs,
				},
			},
		},
	}

	truncated := TruncateToolCallArguments(messages, 200)
	calls := truncated[0]["tool_calls"].([]any)
	call := calls[0].(map[string]any)
	newArgs := call["arguments"].(string)

	if len([]rune(newArgs)) > 200 {
		t.Fatalf("应截到 200，实际 %d", len([]rune(newArgs)))
	}
	if !strings.Contains(newArgs, TruncationMark) {
		t.Fatalf("应含标记：%q", newArgs)
	}
	// ID 与 name 保留
	if call["id"] != "call-1" || call["name"] != "write_file" {
		t.Fatalf("其他字段应保留：%v", call)
	}
}

// limit <= 0 时不动。
func TestTruncateToolCallArgumentsNoLimit(t *testing.T) {
	longArgs := strings.Repeat("x", 1000)
	messages := []map[string]any{
		{"role": "assistant", "tool_calls": []any{
			map[string]any{"arguments": longArgs},
		}},
	}

	truncated := TruncateToolCallArguments(messages, 0)
	calls := truncated[0]["tool_calls"].([]any)
	if calls[0].(map[string]any)["arguments"] != longArgs {
		t.Fatal("无限制不该改动")
	}
}

// 只处理 assistant 消息。
func TestTruncateOnlyAssistant(t *testing.T) {
	longArgs := strings.Repeat("x", 1000)
	messages := []map[string]any{
		{"role": "user", "tool_calls": []any{
			map[string]any{"arguments": longArgs},
		}},
	}

	truncated := TruncateToolCallArguments(messages, 100)
	calls := truncated[0]["tool_calls"].([]any)
	if calls[0].(map[string]any)["arguments"] != longArgs {
		t.Fatal("非 assistant 消息不该改动")
	}
}

// 短参数不动。
func TestTruncateShortArgs(t *testing.T) {
	messages := []map[string]any{
		{"role": "assistant", "tool_calls": []any{
			map[string]any{"arguments": `{"a":1}`},
		}},
	}

	truncated := TruncateToolCallArguments(messages, 100)
	calls := truncated[0]["tool_calls"].([]any)
	if calls[0].(map[string]any)["arguments"] != `{"a":1}` {
		t.Fatal("短参数不该改动")
	}
}

// 没有 tool_calls 的消息原样通过。
func TestTruncateNoToolCalls(t *testing.T) {
	messages := []map[string]any{{"role": "assistant", "content": "hi"}}
	truncated := TruncateToolCallArguments(messages, 10)

	if len(truncated) != 1 {
		t.Fatalf("应原样返回：%v", truncated)
	}
}

// 不改动输入。
func TestTruncateNoMutation(t *testing.T) {
	longArgs := strings.Repeat("x", 1000)
	messages := []map[string]any{
		{"role": "assistant", "tool_calls": []any{
			map[string]any{"arguments": longArgs},
		}},
	}

	_ = TruncateToolCallArguments(messages, 100)

	calls := messages[0]["tool_calls"].([]any)
	if calls[0].(map[string]any)["arguments"] != longArgs {
		t.Fatal("不该修改输入")
	}
}

// ---------- 端到端 ----------

// 下放 → 截断，两个操作合起来能显著缩小上下文。
func TestOffloadEndToEnd(t *testing.T) {
	payload := strings.Repeat("A", 4000) // 3000 字节
	content := "图片：" + "data:image/png;base64," + payload

	messages := []map[string]any{
		{"role": "user", "content": content},
	}

	p := func(name string, data []byte, mime string) (string, string, bool) {
		return "asset-1", "/files/a.png", true
	}

	// 下放
	rewritten := RewriteText(messages[0]["content"].(string), 1000, p)
	if len(rewritten) >= len(content) {
		t.Fatalf("下放后应更短：%d vs %d", len(rewritten), len(content))
	}
	if !strings.Contains(rewritten, "<media_ref") {
		t.Fatalf("应含引用：%q", rewritten)
	}
}

// 骨架截断对嵌套大对象也要生效。
func TestSkeletonNested(t *testing.T) {
	nested := map[string]any{
		"files": []any{
			map[string]any{"path": "/a.txt", "content": strings.Repeat("x", 300)},
			map[string]any{"path": "/b.txt", "content": strings.Repeat("y", 300)},
		},
	}
	raw, _ := json.Marshal(nested)

	skeleton := SkeletonJSON(string(raw), 300)

	if len([]rune(skeleton)) > 300 {
		t.Fatalf("应不超过 300：%d", len([]rune(skeleton)))
	}
	var parsed any
	if err := json.Unmarshal([]byte(skeleton), &parsed); err != nil {
		t.Fatalf("应是合法 JSON：%q", skeleton)
	}
}
