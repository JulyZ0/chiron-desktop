package api

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"strings"
)

// 语音转写的常量。对应 api/audio.py:19-23。
const (
	// AudioMaxBytes 是单次上传的音频大小上限。
	//
	// **25 MiB**：25 MB 的音频在常见压缩格式下约等于 30 分钟。
	// 转写是同步的（虽然在线程里跑），更长的音频会让请求
	// 挂到超时。
	AudioMaxBytes = 25 * 1024 * 1024
	// AudioReadChunk 是分块读取的块大小。
	//
	// **1 MiB**：上限检查在每块之后做，所以超出的部分最多
	// 多占一个块的内存。
	AudioReadChunk = 1 * 1024 * 1024
	// AudioModuleName 是本地转写依赖的模块名。
	AudioModuleName = "faster_whisper"
	// AudioDefaultModel 是缺省的模型。
	AudioDefaultModel = "small"
	// AudioDefaultDevice 是缺省的计算设备。
	AudioDefaultDevice = "cpu"
	// AudioDefaultComputeType 是缺省的计算精度。
	AudioDefaultComputeType = "int8"
)

// ---------- 可用性 ----------

// AudioModuleMissingReason 判断本地转写为何不可用。
//
// 对应 `_module_missing_reason`。**两处门控，顺序不能反**：
//
//  1. **配置开关关闭** → 报「已被 SPEECH_LOCAL_ENABLED 关闭」
//  2. 模块缺失 → 报「缺少 faster-whisper，请安装」
//
// 第 1 步在前的理由：反过来的话，一个**被显式关闭**的功能会报
// 「缺依赖」——用户会去装包，装完发现还是不能用，因为真正的
// 原因是配置。
//
// 返回空串表示可用。
func AudioModuleMissingReason(localEnabled, moduleAvailable bool) string {
	if !localEnabled {
		return "本地语音转写已被 SPEECH_LOCAL_ENABLED 关闭"
	}
	if !moduleAvailable {
		return "引擎环境缺少 faster-whisper（本地语音转写依赖）。" +
			"请在引擎 venv 中安装 requirements.txt 所声明的依赖后重启引擎。"
	}
	return ""
}

// AudioModelConfig 是加载模型时的配置。
type AudioModelConfig struct {
	Model       string
	Device      string
	ComputeType string
	// DownloadRoot 为空表示用默认缓存目录。
	DownloadRoot string
}

// ResolveAudioModelConfig 归一模型加载配置。
//
// 对应 `_load_model` 里的 `wanted` 与 `kwargs` 构造。**三处
// `strip() or 默认值`**：
//
//	model          → small
//	device         → cpu
//	compute_type   → int8
//
// `download_root` 是**条件字段**：只有非空时才加。给它空串会让
// 库把模型下载到当前工作目录。
//
// `int8` 作为缺省精度：它在 CPU 上最快，而缺省设备就是 CPU。
// 一个 CPU + float16 的组合会非常慢。
func ResolveAudioModelConfig(model, device, computeType, modelDir string) AudioModelConfig {
	return AudioModelConfig{
		Model:        audioOrDefault(model, AudioDefaultModel),
		Device:       audioOrDefault(device, AudioDefaultDevice),
		ComputeType:  audioOrDefault(computeType, AudioDefaultComputeType),
		DownloadRoot: strings.TrimSpace(modelDir),
	}
}

// audioOrDefault 去空白后取默认值。
func audioOrDefault(value, fallback string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return fallback
	}
	return trimmed
}

// AudioAvailability 是可用性查询的响应。
type AudioAvailability struct {
	Available bool
	Reason    string
	Model     string
	Loaded    bool
}

// BuildAudioAvailability 构造可用性响应。
//
// 对应 `availability`。**四个字段**，`available` 是 reason 的
// 反面——两者同时返回让前端既能显示状态也能显示原因。
func BuildAudioAvailability(localEnabled, moduleAvailable, modelLoaded bool,
	model string) AudioAvailability {

	reason := AudioModuleMissingReason(localEnabled, moduleAvailable)
	return AudioAvailability{
		Available: reason == "",
		Reason:    reason,
		Model:     audioOrDefault(model, AudioDefaultModel),
		Loaded:    modelLoaded,
	}
}

// Dict 转成对外字典。
func (a AudioAvailability) Dict() map[string]any {
	return map[string]any{
		"available": a.Available,
		"reason":    a.Reason,
		"model":     a.Model,
		"loaded":    a.Loaded,
	}
}

// ---------- 分块读取 ----------

// AudioReadOutcome 是一次分块读取的结果。
type AudioReadOutcome struct {
	// Size 是已读入的字节数。
	Size int
	// TooLarge 表示超过上限。
	TooLarge bool
	// Message 是超限时的用户消息。
	Message string
}

// CheckAudioChunk 在每读入一块后检查大小。
//
// 对应 `_read_limited` 里的 `if len(buf) > MAX_AUDIO_BYTES`。
// **判据是严格大于**：恰好等于 25 MiB 是合法的。
//
// **检查在读入之后**：调用方必须先 append 再调用这个函数。
// 那样超出的部分最多多占一个块（1 MiB）的内存，而换来的是
// 一个简单的循环。
//
// 消息里的 MB 用**整数除法**：`25 * 1024 * 1024 // (1024*1024)` = 25。
func CheckAudioChunk(size int) AudioReadOutcome {
	if size <= AudioMaxBytes {
		return AudioReadOutcome{Size: size}
	}
	return AudioReadOutcome{
		Size:     size,
		TooLarge: true,
		Message: fmt.Sprintf("音频过大（上限 %d MB），请缩短录音后重试",
			AudioMaxBytes/(1024*1024)),
	}
}

// IsEmptyAudio 判断读到的内容是否为空。
//
// 对应 `if not data` —— 空内容返回 400 而不是 500：那是调用方
// 的问题（上传了一个空文件），不是服务端故障。
func IsEmptyAudio(size int) bool { return size == 0 }

// ---------- 转写结果 ----------

// AudioTranscribeResult 是一次转写的结果。
type AudioTranscribeResult struct {
	Text     string
	Language string
	Duration float64
}

// BuildAudioTranscribeResult 构造转写结果。
//
// 对应 `_transcribe_sync` 的返回。**两处归一**：
//
//	text     = 所有片段的 text **拼接后**整体 strip
//	duration = float(值 or 0.0)
//
// 第 1 条是关键：**每个片段单独 strip 会在句子之间多出空格**。
// 拼接后整体 strip 只去掉首尾空白，片段之间的连接保持原样。
func BuildAudioTranscribeResult(segments []string, language string,
	duration float64) AudioTranscribeResult {

	return AudioTranscribeResult{
		Text:     strings.TrimSpace(strings.Join(segments, "")),
		Language: language,
		Duration: duration,
	}
}

// Dict 转成对外字典。
func (r AudioTranscribeResult) Dict() map[string]any {
	return map[string]any{
		"text":     r.Text,
		"language": r.Language,
		"duration": r.Duration,
	}
}

// ---------- 市场抓取的常量 ----------

const (
	// MarketMaxDocumentBytes 是单个文档的抓取上限。
	//
	// **1 MiB**：市场里的文档是配置片段、模型清单、插件元数据，
	// 一兆足够。而它是**请求方可以调小的**，不能调大。
	MarketMaxDocumentBytes = 1_048_576
	// MarketMaxCollectionBytes 是知识库导入的抓取上限。
	//
	// **64 MiB**：导入的是完整文档（PDF、手册），与元数据不是
	// 一个量级。
	MarketMaxCollectionBytes = 64 * 1024 * 1024
	// MarketMaxRedirects 是重定向的最大跟随次数。
	//
	// **5**：超过 5 次跳转的下载源通常在做某种反爬或追踪，
	// 而每一次跳转都要重新做 SSRF 检查。
	MarketMaxRedirects = 5
)

// MarketRedirectStatuses 是需要跟随的重定向状态码。
var MarketRedirectStatuses = map[int]struct{}{
	301: {}, 302: {}, 303: {}, 307: {}, 308: {},
}

// ---------- 错误分类 ----------

// MarketKBErrorCode 把 HTTP 状态码映射成知识库导入的错误码。
//
// 对应 `_kb_error_code`。**六个映射 + 兜底**。
//
// 兜底是 `kb_upload_failed` 而不是空串：调用方总要有个错误码
// 可以分支处理。
func MarketKBErrorCode(statusCode int) string {
	switch statusCode {
	case 400:
		return "unsupported_document"
	case 403:
		return "kb_forbidden"
	case 404:
		return "kb_not_found"
	case 409:
		return "provider_mismatch"
	case 413:
		return "payload_too_large"
	case 503:
		return "provider_unavailable"
	default:
		return "kb_upload_failed"
	}
}

// ClassifyMarketError 把一次抓取失败分类。
//
// 对应 `_classify`。**消息关键词的匹配顺序很重要**：
//
//	"blocked scheme"    → insecure_scheme
//	"cannot resolve"    → source_unreachable
//	"blocked"           → blocked_url
//	"too many redirects"→ too_many_redirects
//	其他                → invalid_url
//
// `"blocked scheme"` 必须在 `"blocked"` **之前**：两者都含
// `blocked`，先判短的会把「协议被拒」归成「地址被拒」——
// 那是两条完全不同的修复路径（改协议 vs 换域名）。
//
// `blocked_url` 是**正常的 SSRF 拦截**而不是故障：调用方看到
// 它该知道「这条 URL 被策略拒了」而不是「网络出问题了」。
func ClassifyMarketError(message string, isTimeout, isPayloadTooLarge bool) string {
	lowered := strings.ToLower(message)

	if isTimeout {
		return "source_timeout"
	}
	if isPayloadTooLarge {
		return "payload_too_large"
	}

	switch {
	case strings.Contains(lowered, "blocked scheme"):
		return "insecure_scheme"
	case strings.Contains(lowered, "cannot resolve"):
		return "source_unreachable"
	case strings.Contains(lowered, "blocked"):
		return "blocked_url"
	case strings.Contains(lowered, "too many redirects"):
		return "too_many_redirects"
	case lowered == "":
		return "source_unreachable"
	default:
		return "invalid_url"
	}
}

// ---------- HTTPS 门控 ----------

// ValidateMarketURL 校验一个市场抓取 URL。
//
// 对应 `_require_https`。**两处放行**：
//
//  1. scheme 是 `https` → 直接放行
//  2. **scheme 是 `http` 且主机在白名单里** → 放行
//
// 第 2 条的白名单来自 `SSRF_ALLOW_PRIVATE_HOSTS`，它是给本地
// 开发与内网部署用的。**只对 `http` 生效**：一个 `ftp://` 或
// `file://` 即使主机在白名单里也要拒。
//
// 为什么需要这道检查：市场 URL 来自**用户提供的内容**（插件
// 清单里的下载地址）。不校验协议的话，`file:///etc/passwd`
// 会读到本机文件。
func ValidateMarketURL(rawURL string, allowedHosts map[string]struct{}) error {
	scheme, host := marketURLParts(rawURL)

	if scheme == "https" {
		return nil
	}

	loweredHost := strings.ToLower(host)
	if scheme == "http" && loweredHost != "" {
		if _, allowed := allowedHosts[loweredHost]; allowed {
			return nil
		}
	}

	return fmt.Errorf("blocked scheme: %s (market sources must use https)", scheme)
}

// ParseMarketAllowedHosts 解析白名单环境变量。
//
// 对应 `{h.strip().lower() for h in os.getenv(...).split(",") if h.strip()}`。
// **去空白 + 小写 + 丢弃空项**：`"A.com, , b.com"` 应得到两个。
func ParseMarketAllowedHosts(raw string) map[string]struct{} {
	out := map[string]struct{}{}
	for _, part := range strings.Split(raw, ",") {
		trimmed := strings.ToLower(strings.TrimSpace(part))
		if trimmed == "" {
			continue
		}
		out[trimmed] = struct{}{}
	}
	return out
}

// marketURLParts 拆出 scheme 与 host。
//
// **不用 `net/url`**：市场 URL 可能来自不可信内容，而
// `url.Parse` 对畸形输入的行为（返回 error 还是部分结果）
// 与源实现里的 `urlparse` 不同。这里手写是为了让「畸形输入
// → 空 scheme」这条路径确定。
func marketURLParts(rawURL string) (string, string) {
	trimmed := strings.TrimSpace(rawURL)
	colon := strings.Index(trimmed, "://")
	if colon < 0 {
		return "", ""
	}
	scheme := strings.ToLower(trimmed[:colon])
	rest := trimmed[colon+3:]

	// 取到第一个 `/` `?` `#` 之前
	end := len(rest)
	for index, char := range rest {
		if char == '/' || char == '?' || char == '#' {
			end = index
			break
		}
	}
	authority := rest[:end]

	// 去掉 userinfo
	if at := strings.LastIndex(authority, "@"); at >= 0 {
		authority = authority[at+1:]
	}
	// 去掉端口（注意 IPv6 的方括号）
	if strings.HasPrefix(authority, "[") {
		if close := strings.Index(authority, "]"); close >= 0 {
			return scheme, strings.Trim(authority[:close+1], "[]")
		}
	}
	if port := strings.LastIndex(authority, ":"); port >= 0 {
		authority = authority[:port]
	}
	return scheme, authority
}

// ---------- 大小归一 ----------

// ClampMarketMaxBytes 归一请求方的抓取上限。
//
// 对应 `max(1, min(requested, MAX_DOCUMENT_BYTES))`。**两步**：
//
//  1. 上限：**请求方可以调小但不能调大**
//  2. 下限 1：`max_bytes = 0` 会得到一个永远失败的抓取
//
// 上限的意义：这个接口只该抓元数据。放行更大的值会让它变成
// 一个通用的下载代理。
func ClampMarketMaxBytes(requested int) int {
	if requested > MarketMaxDocumentBytes {
		return MarketMaxDocumentBytes
	}
	if requested < 1 {
		return 1
	}
	return requested
}

// MarketDeclaredSizeExceeds 判断声明的 content-length 是否超限。
//
// 对应 `declared and declared.isdigit() and int(declared) > max_bytes`。
// **三处条件**：
//
//  1. 有 content-length
//  2. **它是纯数字**（`isdigit`）
//  3. 值超限
//
// 第 2 条不能省：有些服务端发 `chunked` 或垃圾值。对一个非
// 数字的 content-length 调 `Atoi` 会失败，而把失败当成「超限」
// 会误拒合法的下载。
//
// 这是**提前拒绝**：在开始下载前就基于声明值判断，省掉一次
// 白费的传输。真正的防护是流式累积检查。
func MarketDeclaredSizeExceeds(declared string, maxBytes int) bool {
	trimmed := strings.TrimSpace(declared)
	if trimmed == "" {
		return false
	}
	// **必须是纯数字**
	for _, char := range trimmed {
		if char < '0' || char > '9' {
			return false
		}
	}
	value := 0
	for _, char := range trimmed {
		value = value*10 + int(char-'0')
		if value > maxBytes {
			return true
		}
	}
	return false
}

// MarketFetchSuccess 构造一次成功抓取的响应。
//
// 对应 `internal_market_fetch` 的返回。**五个字段**，其中
// `body` 是 base64：JSON 无法直接承载二进制。
//
// `sha256` 让下游能校验内容没被中间环节改动——这个接口的
// 数据来自第三方站点。
func MarketFetchSuccess(raw []byte, contentType string) map[string]any {
	digest := sha256.Sum256(raw)
	return map[string]any{
		"ok":           true,
		"body":         base64.StdEncoding.EncodeToString(raw),
		"sha256":       fmt.Sprintf("%x", digest),
		"content_type": contentType,
		"bytes":        len(raw),
	}
}

// MarketFetchFailure 构造一次失败抓取的响应。
//
// 对应 `internal_market_fetch` 的错误返回。**detail 截断到 300
// 字符**：底层异常消息可能带很长的 URL 或响应片段。
func MarketFetchFailure(code, detail string, maxBytes int) map[string]any {
	return map[string]any{
		"ok":        false,
		"error":     code,
		"detail":    truncateMarketText(detail, 300),
		"max_bytes": maxBytes,
	}
}

// truncateMarketText 按字符截断。
func truncateMarketText(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit])
}

// ---------- 描述 ----------

// DescribeAudioAvailability 返回可用性的一行描述。
func DescribeAudioAvailability(availability AudioAvailability) string {
	if !availability.Available {
		return "audio: unavailable (" + availability.Reason + ")"
	}
	loaded := "not loaded"
	if availability.Loaded {
		loaded = "loaded"
	}
	return fmt.Sprintf("audio: available, model=%s %s",
		availability.Model, loaded)
}

// DescribeMarketFetch 返回抓取结果的一行描述。
//
// **不含 body 内容**：那可能是任意第三方文档。
func DescribeMarketFetch(payload map[string]any) string {
	ok, _ := payload["ok"].(bool)
	if !ok {
		code, _ := payload["error"].(string)
		return "market fetch: failed (" + code + ")"
	}
	size, _ := payload["bytes"].(int)
	contentType, _ := payload["content_type"].(string)
	return fmt.Sprintf("market fetch: %d bytes, %s", size, contentType)
}
