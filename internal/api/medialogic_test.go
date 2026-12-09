package api

import (
	"strings"
	"testing"
)

// ---------- 音频常量 ----------

func TestAudioConstants(t *testing.T) {
	if AudioMaxBytes != 25*1024*1024 {
		t.Fatalf("上限不对：%d", AudioMaxBytes)
	}
	if AudioReadChunk != 1*1024*1024 {
		t.Fatalf("块大小不对：%d", AudioReadChunk)
	}
	if AudioModuleName != "faster_whisper" {
		t.Fatalf("模块名不对：%q", AudioModuleName)
	}
	if AudioDefaultModel != "small" || AudioDefaultDevice != "cpu" ||
		AudioDefaultComputeType != "int8" {
		t.Fatal("默认值不对")
	}
}

// ---------- 可用性门控 ----------

// **顺序：先开关后模块**。
func TestAudioModuleMissingReason(t *testing.T) {
	// 都可用 → 空
	if got := AudioModuleMissingReason(true, true); got != "" {
		t.Fatalf("应是空：%q", got)
	}

	// **开关关闭**（即使模块在）
	got := AudioModuleMissingReason(false, true)
	if !strings.Contains(got, "SPEECH_LOCAL_ENABLED") {
		t.Fatalf("应说开关：%q", got)
	}

	// **模块缺失**（开关开着）
	got = AudioModuleMissingReason(true, false)
	if !strings.Contains(got, "faster-whisper") {
		t.Fatalf("应说模块：%q", got)
	}

	// **两者都不满足 → 报开关**（第 1 道先命中）
	got = AudioModuleMissingReason(false, false)
	if !strings.Contains(got, "SPEECH_LOCAL_ENABLED") {
		t.Fatalf("应优先报开关：%q", got)
	}
	if strings.Contains(got, "faster-whisper") {
		t.Fatalf("不该报模块：%q", got)
	}
}

// ---------- 模型配置 ----------

// **三处 strip + 默认**。
func TestResolveAudioModelConfig(t *testing.T) {
	// 全空 → 全默认
	config := ResolveAudioModelConfig("", "", "", "")
	if config.Model != AudioDefaultModel {
		t.Fatalf("model 应默认：%q", config.Model)
	}
	if config.Device != AudioDefaultDevice {
		t.Fatalf("device 应默认：%q", config.Device)
	}
	if config.ComputeType != AudioDefaultComputeType {
		t.Fatalf("compute_type 应默认：%q", config.ComputeType)
	}

	// **去空白**
	config = ResolveAudioModelConfig("  medium  ", " cuda ", " float16 ", "")
	if config.Model != "medium" {
		t.Fatalf("应去空白：%q", config.Model)
	}
	if config.Device != "cuda" {
		t.Fatalf("应去空白：%q", config.Device)
	}
	if config.ComputeType != "float16" {
		t.Fatalf("应去空白：%q", config.ComputeType)
	}

	// **纯空白 → 默认**
	config = ResolveAudioModelConfig("   ", "\t", "\n", "")
	if config.Model != AudioDefaultModel {
		t.Fatalf("空白应默认：%q", config.Model)
	}
}

// **download_root 是条件字段**。
func TestResolveAudioModelConfigDownloadRoot(t *testing.T) {
	// 空 → 空
	if got := ResolveAudioModelConfig("m", "", "", "").DownloadRoot; got != "" {
		t.Fatalf("应是空：%q", got)
	}

	// 非空 → 保留
	if got := ResolveAudioModelConfig("m", "", "", "/models").DownloadRoot; got != "/models" {
		t.Fatalf("应保留：%q", got)
	}

	// 空白 → 空
	if got := ResolveAudioModelConfig("m", "", "", "   ").DownloadRoot; got != "" {
		t.Fatalf("空白应是空：%q", got)
	}
}

// ---------- 可用性响应 ----------

// **四个字段**。
func TestBuildAudioAvailability(t *testing.T) {
	// 可用
	availability := BuildAudioAvailability(true, true, true, "medium")
	if !availability.Available {
		t.Fatal("应可用")
	}
	if availability.Reason != "" {
		t.Fatalf("不该有原因：%q", availability.Reason)
	}
	if availability.Model != "medium" {
		t.Fatalf("model 不对：%q", availability.Model)
	}
	if !availability.Loaded {
		t.Fatal("应已加载")
	}

	// **不可用**
	availability = BuildAudioAvailability(false, true, false, "")
	if availability.Available {
		t.Fatal("不该可用")
	}
	if availability.Reason == "" {
		t.Fatal("应有原因")
	}
	// **model 缺省**
	if availability.Model != AudioDefaultModel {
		t.Fatalf("model 应默认：%q", availability.Model)
	}

	// Dict
	dict := availability.Dict()
	if len(dict) != 4 {
		t.Fatalf("应有 4 个字段：%d", len(dict))
	}
}

// ---------- 分块检查 ----------

// **严格大于才超限**。
func TestCheckAudioChunk(t *testing.T) {
	// 未超
	outcome := CheckAudioChunk(1024)
	if outcome.TooLarge {
		t.Fatal("不该超限")
	}
	if outcome.Size != 1024 {
		t.Fatalf("size 不对：%d", outcome.Size)
	}

	// **恰好等于上限 → 不超**
	outcome = CheckAudioChunk(AudioMaxBytes)
	if outcome.TooLarge {
		t.Fatal("恰好不该超限")
	}

	// **超 1 字节 → 超限**
	outcome = CheckAudioChunk(AudioMaxBytes + 1)
	if !outcome.TooLarge {
		t.Fatal("应超限")
	}
	// **消息含整数 MB**
	if !strings.Contains(outcome.Message, "25 MB") {
		t.Fatalf("消息不对：%q", outcome.Message)
	}
}

// 空音频判定。
func TestIsEmptyAudio(t *testing.T) {
	if !IsEmptyAudio(0) {
		t.Fatal("0 应是空")
	}
	if IsEmptyAudio(1) {
		t.Fatal("1 不该是空")
	}
}

// ---------- 转写结果 ----------

// **拼接后整体 strip**。
func TestBuildAudioTranscribeResult(t *testing.T) {
	result := BuildAudioTranscribeResult(
		[]string{" Hello", " world", " again "}, "en", 12.5)

	// **片段之间不加空格，整体去首尾空白**
	if result.Text != "Hello world again" {
		t.Fatalf("文本不对：%q", result.Text)
	}
	if result.Language != "en" {
		t.Fatalf("语言不对：%q", result.Language)
	}
	if result.Duration != 12.5 {
		t.Fatalf("时长不对：%v", result.Duration)
	}
}

// **不是每个片段单独 strip**。
func TestBuildAudioTranscribeResultNoPerSegmentTrim(t *testing.T) {
	// 片段自带的尾部空格是拼接的一部分
	result := BuildAudioTranscribeResult([]string{"a ", "b"}, "", 0)

	// **拼接结果是 "a b"**（片段间的空格被保留）
	if result.Text != "a b" {
		t.Fatalf("应保留片段间空格：%q", result.Text)
	}
}

// 空片段列表。
func TestBuildAudioTranscribeResultEmpty(t *testing.T) {
	result := BuildAudioTranscribeResult(nil, "", 0)

	if result.Text != "" {
		t.Fatalf("应是空：%q", result.Text)
	}
}

// Dict。
func TestAudioTranscribeResultDict(t *testing.T) {
	result := AudioTranscribeResult{Text: "hi", Language: "en", Duration: 1.5}
	dict := result.Dict()

	if len(dict) != 3 {
		t.Fatalf("应有 3 个字段：%d", len(dict))
	}
}

// ---------- 市场常量 ----------

func TestMarketConstants(t *testing.T) {
	if MarketMaxDocumentBytes != 1_048_576 {
		t.Fatalf("文档上限不对：%d", MarketMaxDocumentBytes)
	}
	if MarketMaxCollectionBytes != 64*1024*1024 {
		t.Fatalf("集合上限不对：%d", MarketMaxCollectionBytes)
	}
	if MarketMaxRedirects != 5 {
		t.Fatalf("重定向上限不对：%d", MarketMaxRedirects)
	}
	// **五个重定向状态码**
	if len(MarketRedirectStatuses) != 5 {
		t.Fatalf("应有 5 个：%d", len(MarketRedirectStatuses))
	}
	// **304 不在里面**（它没有 Location）
	if _, exists := MarketRedirectStatuses[304]; exists {
		t.Fatal("304 不该在")
	}
}

// ---------- 错误码映射 ----------

func TestMarketKBErrorCode(t *testing.T) {
	cases := map[int]string{
		400: "unsupported_document",
		403: "kb_forbidden",
		404: "kb_not_found",
		409: "provider_mismatch",
		413: "payload_too_large",
		503: "provider_unavailable",
	}
	for status, want := range cases {
		if got := MarketKBErrorCode(status); got != want {
			t.Errorf("%d 应是 %q：%q", status, want, got)
		}
	}

	// **兜底**
	for _, status := range []int{200, 500, 0, 999} {
		if got := MarketKBErrorCode(status); got != "kb_upload_failed" {
			t.Errorf("%d 应兜底：%q", status, got)
		}
	}
}

// ---------- 错误分类 ----------

// **关键词顺序很重要**。
func TestClassifyMarketError(t *testing.T) {
	// **`blocked scheme` 必须先于 `blocked`**
	if got := ClassifyMarketError("blocked scheme: ftp", false, false); got != "insecure_scheme" {
		t.Fatalf("应是 insecure_scheme：%q", got)
	}
	if got := ClassifyMarketError("url is blocked by policy", false, false); got != "blocked_url" {
		t.Fatalf("应是 blocked_url：%q", got)
	}

	// 其他关键词
	if got := ClassifyMarketError("cannot resolve host", false, false); got != "source_unreachable" {
		t.Fatalf("不对：%q", got)
	}
	if got := ClassifyMarketError("too many redirects: x", false, false); got != "too_many_redirects" {
		t.Fatalf("不对：%q", got)
	}

	// 其他消息 → invalid_url
	if got := ClassifyMarketError("some parse error", false, false); got != "invalid_url" {
		t.Fatalf("应是 invalid_url：%q", got)
	}

	// **空消息 → source_unreachable**
	if got := ClassifyMarketError("", false, false); got != "source_unreachable" {
		t.Fatalf("空消息应是 source_unreachable：%q", got)
	}
}

// **标志优先于消息**。
func TestClassifyMarketErrorFlags(t *testing.T) {
	// **超时优先**
	if got := ClassifyMarketError("blocked", true, false); got != "source_timeout" {
		t.Fatalf("超时应优先：%q", got)
	}

	// **超载优先于消息（但不优先于超时）**
	if got := ClassifyMarketError("blocked", false, true); got != "payload_too_large" {
		t.Fatalf("超载应优先：%q", got)
	}
	// 两者同时 → 超时
	if got := ClassifyMarketError("", true, true); got != "source_timeout" {
		t.Fatalf("超时应最优先：%q", got)
	}
}

// 大小写不敏感。
func TestClassifyMarketErrorCase(t *testing.T) {
	if got := ClassifyMarketError("BLOCKED SCHEME: ftp", false, false); got != "insecure_scheme" {
		t.Fatalf("应大小写不敏感：%q", got)
	}
}

// ---------- HTTPS 门控 ----------

// **两处放行**。
func TestValidateMarketURL(t *testing.T) {
	allowed := map[string]struct{}{"localhost": {}, "dev.local": {}}

	// **https 直接放行**
	for _, rawURL := range []string{
		"https://example.com/doc",
		"https://example.com:8443/doc",
		"HTTPS://EXAMPLE.COM/doc",
	} {
		if err := ValidateMarketURL(rawURL, allowed); err != nil {
			t.Errorf("%q 应通过：%v", rawURL, err)
		}
	}

	// **http + 白名单主机**
	for _, rawURL := range []string{
		"http://localhost/doc",
		"http://LOCALHOST/doc",
		"http://dev.local:8080/doc",
	} {
		if err := ValidateMarketURL(rawURL, allowed); err != nil {
			t.Errorf("%q 应通过：%v", rawURL, err)
		}
	}

	// **http + 非白名单 → 拒**
	if err := ValidateMarketURL("http://evil.com/doc", allowed); err == nil {
		t.Fatal("应被拒")
	}

	// **其他协议 → 拒（即使主机在白名单）**
	for _, rawURL := range []string{
		"ftp://localhost/doc",
		"file:///etc/passwd",
		"gopher://localhost/x",
		"javascript:alert(1)",
	} {
		if err := ValidateMarketURL(rawURL, allowed); err == nil {
			t.Errorf("%q 应被拒", rawURL)
		}
	}

	// **无 scheme → 拒**
	if err := ValidateMarketURL("//example.com/doc", allowed); err == nil {
		t.Fatal("无 scheme 应拒")
	}
	if err := ValidateMarketURL("example.com/doc", allowed); err == nil {
		t.Fatal("无 scheme 应拒")
	}
}

// 错误消息含实际 scheme。
func TestValidateMarketURLErrorMessage(t *testing.T) {
	err := ValidateMarketURL("ftp://x.com/doc", nil)

	if !strings.Contains(err.Error(), "blocked scheme") {
		t.Fatalf("消息不对：%v", err)
	}
	if !strings.Contains(err.Error(), "ftp") {
		t.Fatalf("应含 scheme：%v", err)
	}
}

// ---------- 白名单解析 ----------

// **去空白 + 小写 + 丢空项**。
func TestParseMarketAllowedHosts(t *testing.T) {
	hosts := ParseMarketAllowedHosts(" A.com , , B.COM ,  c.com  ")

	if len(hosts) != 3 {
		t.Fatalf("应有 3 个：%v", hosts)
	}
	for _, want := range []string{"a.com", "b.com", "c.com"} {
		if _, exists := hosts[want]; !exists {
			t.Errorf("应含 %q：%v", want, hosts)
		}
	}

	// 空串
	if got := ParseMarketAllowedHosts(""); len(got) != 0 {
		t.Fatalf("应是空：%v", got)
	}
	// 全是逗号
	if got := ParseMarketAllowedHosts(",,,"); len(got) != 0 {
		t.Fatalf("应是空：%v", got)
	}
}

// ---------- 大小归一 ----------

// **请求方可以调小但不能调大**。
func TestClampMarketMaxBytes(t *testing.T) {
	// 小值保留
	if got := ClampMarketMaxBytes(1024); got != 1024 {
		t.Fatalf("应保留：%d", got)
	}

	// **大值被夹到上限**
	if got := ClampMarketMaxBytes(999999999); got != MarketMaxDocumentBytes {
		t.Fatalf("应夹到上限：%d", got)
	}

	// **恰好到上限**
	if got := ClampMarketMaxBytes(MarketMaxDocumentBytes); got != MarketMaxDocumentBytes {
		t.Fatalf("恰好应保留：%d", got)
	}

	// **0 与负数 → 1**
	for _, value := range []int{0, -1, -999} {
		if got := ClampMarketMaxBytes(value); got != 1 {
			t.Errorf("%d 应是 1：%d", value, got)
		}
	}
}

// ---------- 声明大小 ----------

// **三处条件**。
func TestMarketDeclaredSizeExceeds(t *testing.T) {
	// **非数字 → false**
	for _, declared := range []string{"", "chunked", "abc", "  ", "12abc", "-1"} {
		if MarketDeclaredSizeExceeds(declared, 100) {
			t.Errorf("%q 不该判超限", declared)
		}
	}

	// **超限**
	if !MarketDeclaredSizeExceeds("200", 100) {
		t.Fatal("应超限")
	}
	// **恰好不超**
	if MarketDeclaredSizeExceeds("100", 100) {
		t.Fatal("恰好不该超")
	}
	// 未超
	if MarketDeclaredSizeExceeds("50", 100) {
		t.Fatal("不该超")
	}
}

// **大数字不溢出**。
func TestMarketDeclaredSizeExceedsHuge(t *testing.T) {
	// 一个巨大的声明值
	huge := strings.Repeat("9", 30)

	// **应判超限而不是溢出成负数**
	if !MarketDeclaredSizeExceeds(huge, 100) {
		t.Fatal("应判超限")
	}
}

// ---------- 响应构造 ----------

// **五个字段**。
func TestMarketFetchSuccess(t *testing.T) {
	payload := MarketFetchSuccess([]byte("hello"), "text/plain")

	if len(payload) != 5 {
		t.Fatalf("应有 5 个字段：%d", len(payload))
	}
	if payload["ok"] != true {
		t.Fatal("ok 应是 true")
	}
	if payload["bytes"] != 5 {
		t.Fatalf("bytes 不对：%v", payload["bytes"])
	}
	// **sha256 是 64 个十六进制字符**
	digest, _ := payload["sha256"].(string)
	if len(digest) != 64 {
		t.Fatalf("sha256 长度不对：%d (%q)", len(digest), digest)
	}
	// **base64 可解码**
	if payload["body"] == "" {
		t.Fatal("body 不该为空")
	}
}

// **detail 截断到 300**。
func TestMarketFetchFailure(t *testing.T) {
	long := strings.Repeat("x", 500)
	payload := MarketFetchFailure("invalid_url", long, 1024)

	detail, _ := payload["detail"].(string)
	if len([]rune(detail)) != 300 {
		t.Fatalf("应截断到 300：%d", len([]rune(detail)))
	}
	if payload["error"] != "invalid_url" {
		t.Fatalf("error 不对：%v", payload["error"])
	}
	if payload["max_bytes"] != 1024 {
		t.Fatalf("max_bytes 不对：%v", payload["max_bytes"])
	}
}

// ---------- 描述 ----------

func TestDescribeAudioAvailability(t *testing.T) {
	// 不可用
	desc := DescribeAudioAvailability(AudioAvailability{
		Available: false, Reason: "disabled",
	})
	if !strings.Contains(desc, "unavailable") {
		t.Fatalf("应说不可用：%q", desc)
	}

	// 可用且已加载
	desc = DescribeAudioAvailability(AudioAvailability{
		Available: true, Model: "small", Loaded: true,
	})
	if !strings.Contains(desc, "available") {
		t.Fatalf("应说可用：%q", desc)
	}
	if !strings.Contains(desc, "loaded") {
		t.Fatalf("应说已加载：%q", desc)
	}
}

// **不含 body 内容**。
func TestDescribeMarketFetch(t *testing.T) {
	// 失败
	desc := DescribeMarketFetch(map[string]any{"ok": false, "error": "invalid_url"})
	if !strings.Contains(desc, "failed") {
		t.Fatalf("应说失败：%q", desc)
	}

	// 成功
	desc = DescribeMarketFetch(map[string]any{
		"ok": true, "bytes": 1024, "content_type": "text/plain",
		"body": "c2VjcmV0IGNvbnRlbnQ=",
	})
	if !strings.Contains(desc, "1024 bytes") {
		t.Fatalf("应含大小：%q", desc)
	}
	// **不含 body**
	if strings.Contains(desc, "c2VjcmV0") {
		t.Fatalf("不该含 body：%q", desc)
	}
}

// ---------- 端到端 ----------

// 一次语音转写的完整链。
func TestAudioTranscribeEndToEnd(t *testing.T) {
	// 1. **可用性检查**
	availability := BuildAudioAvailability(true, true, false, "")
	if !availability.Available {
		t.Fatalf("应可用：%q", availability.Reason)
	}

	// 2. **模型配置**
	config := ResolveAudioModelConfig("", "", "", "")
	if config.Model != AudioDefaultModel {
		t.Fatal("model 应默认")
	}

	// 3. **分块读取检查**
	for total := 0; total <= AudioMaxBytes+AudioReadChunk; total += AudioReadChunk {
		outcome := CheckAudioChunk(total)
		if total > AudioMaxBytes && !outcome.TooLarge {
			t.Fatalf("%d 应超限", total)
		}
		if total <= AudioMaxBytes && outcome.TooLarge {
			t.Fatalf("%d 不该超限", total)
		}
	}

	// 4. **转写结果**
	result := BuildAudioTranscribeResult([]string{"你好", "世界"}, "zh", 3.5)
	if result.Text != "你好世界" {
		t.Fatalf("文本不对：%q", result.Text)
	}

	// 5. Dict
	if len(result.Dict()) != 3 {
		t.Fatal("Dict 字段数不对")
	}
}

// 一次市场抓取的完整链。
func TestMarketFetchEndToEnd(t *testing.T) {
	allowed := ParseMarketAllowedHosts("localhost")

	// 1. **URL 校验**
	if err := ValidateMarketURL("https://market.example.com/plugin.json", allowed); err != nil {
		t.Fatalf("应通过：%v", err)
	}

	// 2. **恶意 URL 被拒**
	for _, evil := range []string{
		"file:///etc/passwd",
		"http://evil.com/x",
		"ftp://market.example.com/x",
	} {
		if err := ValidateMarketURL(evil, allowed); err == nil {
			t.Errorf("%q 应被拒", evil)
		}
	}

	// 3. **大小归一**
	maxBytes := ClampMarketMaxBytes(0)
	if maxBytes != 1 {
		t.Fatalf("应夹到 1：%d", maxBytes)
	}

	// 4. **声明大小检查**
	if !MarketDeclaredSizeExceeds("9999999", maxBytes) {
		t.Fatal("应判超限")
	}

	// 5. **成功响应**
	payload := MarketFetchSuccess([]byte(`{"name":"plugin"}`), "application/json")
	if payload["ok"] != true {
		t.Fatal("应成功")
	}

	// 6. 描述
	desc := DescribeMarketFetch(payload)
	if !strings.Contains(desc, "bytes") {
		t.Fatalf("描述不对：%q", desc)
	}
}

// 一次导入失败的完整链。
func TestMarketKBImportFailureEndToEnd(t *testing.T) {
	// 1. **抓取失败分类**
	code := ClassifyMarketError("blocked scheme: file", false, false)
	if code != "insecure_scheme" {
		t.Fatalf("分类不对：%q", code)
	}

	// 2. **上传失败映射**
	uploadCode := MarketKBErrorCode(413)
	if uploadCode != "payload_too_large" {
		t.Fatalf("映射不对：%q", uploadCode)
	}

	// 3. **两个错误码不同**
	if code == uploadCode {
		t.Fatal("抓取失败与上传失败该是不同的错误码")
	}

	// 4. **失败响应**
	payload := MarketFetchFailure(code, "detail", 1024)
	if payload["ok"] != false {
		t.Fatal("应失败")
	}
}
