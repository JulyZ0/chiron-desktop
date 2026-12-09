package knowledge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// 各 provider 模式支持的文件后缀。对应 remote.py:30-31。
//
// 本地只支持 PDF：本地索引器只解析 PDF。
// 云端多三种 Office 格式：那是云端服务的解析能力。
var (
	// localSuffixes 是本地模式支持的后缀。
	localSuffixes = map[string]struct{}{".pdf": {}}
	// cloudSuffixes 是云端模式支持的后缀。
	cloudSuffixes = map[string]struct{}{
		".pdf": {}, ".pptx": {}, ".ppt": {}, ".docx": {}, ".doc": {},
	}
)

// TokenFingerprint 返回内部令牌的短指纹。
//
// 对应 _token_fingerprint：SHA256 前 12 个十六进制字符。
//
// 用于**排障**：两个服务的 token 不一致时，比对指纹能立刻看出问题，
// 而打印 token 本身会在日志里留下凭据。12 个字符足以区分。
func TokenFingerprint(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])[:12]
}

// DisplayEndpoint 把服务地址脱敏成可展示的形式。
//
// 对应 _display_endpoint。**只保留 scheme://host:port**，
// 去掉 path、query 与 userinfo——那些位置可能有 token 或其它敏感值，
// 而这个字符串会出现在错误消息里（前端可见）。
//
// IPv6 地址要加方括号，否则 `::1:8080` 无法区分哪部分是端口。
func DisplayEndpoint(rawURL string) string {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return "(invalid endpoint)"
	}

	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme == "" || parsed.Hostname() == "" {
		return "(invalid endpoint)"
	}

	host := parsed.Hostname()
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
		host = "[" + host + "]"
	}

	port := ""
	if value := parsed.Port(); value != "" {
		port = ":" + value
	}

	return parsed.Scheme + "://" + host + port
}

// SupportsFile 判断该模式下是否支持这种文件。
//
// 对应 supports。后缀取最后一个点之后的部分（含点）。
// 没有点说明没有扩展名，不支持。
func SupportsFile(mode, filename string) bool {
	index := strings.LastIndex(filename, ".")
	if index < 0 {
		return false
	}
	suffix := strings.ToLower(filename[index:])

	suffixes := localSuffixes
	if mode == ProviderCloud {
		suffixes = cloudSuffixes
	}
	_, ok := suffixes[suffix]
	return ok
}

// SupportedSuffixes 返回该模式支持的后缀列表（已排序）。
//
// 给前端做 accept 属性用：让文件选择器只显示能上传的类型，
// 比让用户选完再报错好。
func SupportedSuffixes(mode string) []string {
	suffixes := localSuffixes
	if mode == ProviderCloud {
		suffixes = cloudSuffixes
	}

	out := make([]string, 0, len(suffixes))
	for suffix := range suffixes {
		out = append(out, suffix)
	}
	// 固定顺序：map 遍历是无序的，前端依赖顺序做展示
	sortStrings(out)
	return out
}

func sortStrings(values []string) {
	for i := 1; i < len(values); i++ {
		for j := i; j > 0 && values[j] < values[j-1]; j-- {
			values[j], values[j-1] = values[j-1], values[j]
		}
	}
}

// RemoteConfig 是构造远程 provider 的配置。
type RemoteConfig struct {
	// Mode 是 selfhosted 或 cloud。
	Mode string
	// APIKey 是云端模式的密钥。
	APIKey string
	// FolderID 是默认的索引文件夹。
	FolderID string
	// UserFolderID 是用户级文件夹。
	UserFolderID string
	// BaseURL 是服务地址。
	BaseURL string
	// InternalToken 是内部服务互信令牌。
	InternalToken string
	// TimeoutSeconds 是请求超时。
	TimeoutSeconds float64
}

// HealthCheck 检查配置是否足以调用远程服务。
//
// 对应 health()。**只做配置检查，不发请求**——真正的连通性检查是
// Probe 的事。分开的理由：health 会被频繁调用（每次列表都查），
// 不该每次都发一个 HTTP 请求。
//
// 三处检查对应三种「配了但没配全」的情形，每处都给出可执行的建议。
func HealthCheck(config RemoteConfig) HealthResult {
	if strings.TrimSpace(config.BaseURL) == "" {
		return HealthResult{
			OK:     false,
			Status: StatusDisabled,
			Detail: "内置检索服务未启动（KNOWLEDGE_SERVICE_URL 未配置）：" +
				"重启应用会自动拉起，或手动运行 pageindex-service",
		}
	}

	if strings.TrimSpace(config.InternalToken) == "" {
		return HealthResult{
			OK:     false,
			Status: StatusDisabled,
			Detail: "内部凭据未就绪（INTERNAL_TOKEN 未配置），引擎与检索服务无法互信；请重启应用",
		}
	}

	if config.Mode == ProviderCloud && strings.TrimSpace(config.APIKey) == "" {
		return HealthResult{
			OK:     false,
			Status: StatusDisabled,
			Detail: "未配置 PageIndex Cloud API key",
		}
	}

	return HealthResult{OK: true, Status: StatusReady}
}

// ProbeResult 是远程健康探测的解析结果。
//
// 对应 probe 里对 /healthz 响应的处理。
type ProbeResult struct {
	OK          bool   `json:"ok"`
	Status      string `json:"status"`
	Detail      string `json:"detail"`
	WorkerAlive *bool  `json:"worker_alive"`
}

// InterpretProbe 把 /healthz 的响应体解释成健康结果。
//
// 对应 probe 的判定逻辑。三条规则：
//  1. ok 为 false → 用响应里的状态（只接受 disabled / error），
//     其他值一律当 error——未知状态不该被当成健康
//  2. 非云端模式下 worker_alive 为 false → error
//     索引执行器没心跳说明能连上但干不了活
//  3. 其余 → ready
func InterpretProbe(body ProbeResult, mode, endpoint string) HealthResult {
	display := DisplayEndpoint(endpoint)

	if !body.OK {
		status := body.Status
		if status != StatusDisabled && status != StatusError {
			status = StatusError
		}
		detail := strings.TrimSpace(body.Detail)
		if detail == "" {
			detail = "检索服务自报不可用"
		}
		return HealthResult{OK: false, Status: status, Detail: detail + "（" + display + "）"}
	}

	// 云端模式没有本地 worker
	if mode != ProviderCloud && body.WorkerAlive != nil && !*body.WorkerAlive {
		return HealthResult{
			OK:     false,
			Status: StatusError,
			Detail: "索引执行器未运行（pageindex-worker 没有心跳）：请重启知识库服务，" +
				"或查看后台「服务 / 诊断」中的组件状态",
		}
	}

	return HealthResult{OK: true, Status: StatusReady}
}

// ClassifyHTTPStatus 把 HTTP 状态码映射成知识库错误。
//
// 对应 _post 里对 401 与其他 >=400 的处理。
//
// 401 单独处理：它说明的是**令牌不一致**，不是服务故障。
// 这两种情况要采取的动作完全不同——前者要改配置，后者要重启服务。
func ClassifyHTTPStatus(statusCode int, detail, endpoint, token string) error {
	if statusCode == 401 {
		return fmt.Errorf("%w: 检索服务拒绝内部令牌（HTTP 401，"+
			"endpoint=%s，engine_token_sha256=%s）："+
			"引擎与 pageindex-service 的 INTERNAL_TOKEN 不一致；"+
			"请确认两者使用同一 APP_SECRET 派生（chiron-internal），或显式配置相同的 INTERNAL_TOKEN",
			ErrProviderUnavailable, DisplayEndpoint(endpoint), TokenFingerprint(token))
	}

	if statusCode >= 400 {
		message := strings.TrimSpace(detail)
		if message == "" {
			message = fmt.Sprintf("知识库服务返回 %d", statusCode)
		}
		return fmt.Errorf("%w: %s", ErrProviderFailed, message)
	}

	return nil
}

// ExtractDetail 从错误响应体里提取 detail 字段。
//
// 对应 _post 里 `(resp.json() or {}).get("detail")`。
// 拿不到就退回响应的前 200 字符——原始 JSON 不好读，
// 但总比只给一个状态码强。
func ExtractDetail(body []byte, maxChars int) string {
	if maxChars <= 0 {
		maxChars = 200
	}

	var parsed map[string]any
	if err := json.Unmarshal(body, &parsed); err == nil {
		if detail, ok := parsed["detail"].(string); ok && strings.TrimSpace(detail) != "" {
			return detail
		}
	}

	runes := []rune(string(body))
	if len(runes) > maxChars {
		return string(runes[:maxChars])
	}
	return string(runes)
}

// ContextPayload 构造发给远程服务的请求体。
//
// 对应 _ctx_payload。三处细节：
//   - tenant_id 用字符串而不是数字：它可能超出 JS 的安全整数范围
//   - index_ref 为空时退回 folder_id
//   - doc_ids 为空时发空数组而不是 null
func ContextPayload(ctx ProviderContext, config RemoteConfig, models map[string]any) map[string]any {
	tenantID := ""
	if ctx.TenantID != 0 {
		tenantID = fmt.Sprint(ctx.TenantID)
	}

	indexRef := ctx.IndexRef
	if indexRef == "" {
		indexRef = config.FolderID
	}

	docIDs := ctx.DocIDs
	if docIDs == nil {
		docIDs = []string{}
	}

	if models == nil {
		models = map[string]any{}
	}

	return map[string]any{
		"mode":           config.Mode,
		"kb_id":          ctx.KBID,
		"tenant_id":      tenantID,
		"user_id":        ctx.UserID,
		"doc_ids":        docIDs,
		"index_ref":      indexRef,
		"user_folder_id": config.UserFolderID,
		"api_key":        config.APIKey,
		"llm":            map[string]any{},
		"models":         models,
	}
}

// ScopeCitations 过滤掉不在范围内的引用。
//
// 把 base.go 里的引用判断套到整个引用列表上。远程服务返回的引用
// 可能包含其他知识库的文档（多租户部署下的常见串味），
// 不过滤会让用户看到别人的文档片段。
func ScopeCitations(citations []Citation, docIDs []string) []Citation {
	if len(docIDs) == 0 {
		return citations
	}

	kept := make([]Citation, 0, len(citations))
	for _, citation := range citations {
		if !CitationInScope(citation.DocName, docIDs) {
			continue
		}
		// 补全 doc_id
		if citation.DocID == "" {
			citation.DocID = CitationDocKey(citation.DocName, docIDs)
		}
		kept = append(kept, citation)
	}
	return kept
}

// ProbeOutcome 是一次 /healthz 探测的结果。
//
// 对应 Python `_probe()` 返回的 `{ok, status_code, detail}`。
// **它不是 `HealthResult`**：`HealthResult` 是「配置够不够用」的判断，
// `ProbeOutcome` 是「刚才那一次 HTTP 到底发生了什么」。两者服务于
// 不同的问题，不该合并。
type ProbeOutcome struct {
	OK         bool   `json:"ok"`
	StatusCode int    `json:"status_code"`
	Detail     string `json:"detail"`
}

// ProbeTimeout 是 /healthz 探测的超时。
//
// 对应 Python 的 `httpx.AsyncClient(base_url=url, timeout=10.0)`。
const ProbeTimeout = 10 * time.Second

// probeBodyLimit 限制读多少响应体。
//
// /healthz 的响应很小，但不该假设对面一定小。
const probeBodyLimit = 64 << 10

// ProbeEndpoint 探测 `{baseURL}/healthz`。
//
// 对应 Python 的 `_probe(url)`。三个值得注意的语义：
//
//  1. **不可达不是错误**。它是业务结果，返回
//     `{ok: false, status_code: 0, detail: "服务不可达: ..."}`。
//  2. **`ok` 缺失时默认为 `true`**。Python 写的是
//     `body.get("ok", True)`——响应不是 JSON、或 JSON 里没有 `ok`
//     字段时，只要状态码 < 400 就算健康。Go 的 `bool` 零值是
//     `false`，所以不能直接解析到 `ProbeResult`——那会把「没写 ok」
//     当成「ok 为 false」。
//  3. **`detail` 只在不健康时取**。健康时忽略响应里的 detail。
func ProbeEndpoint(
	ctx context.Context, baseURL, internalToken string, timeout time.Duration,
) ProbeOutcome {
	if timeout <= 0 {
		timeout = ProbeTimeout
	}
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		return ProbeOutcome{OK: false, StatusCode: 0, Detail: "服务不可达: 地址为空"}
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/healthz", nil)
	if err != nil {
		return ProbeOutcome{OK: false, StatusCode: 0, Detail: "服务不可达: " + err.Error()}
	}
	if internalToken != "" {
		req.Header.Set("X-Internal-Token", internalToken)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return ProbeOutcome{OK: false, StatusCode: 0, Detail: "服务不可达: " + err.Error()}
	}
	defer func() { _ = resp.Body.Close() }()

	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, probeBodyLimit))

	// **默认 true**，与 Python 的 `body.get("ok", True)` 对齐
	healthy := true
	detail := ""
	if readErr == nil && len(raw) > 0 {
		var parsed map[string]any
		if unmarshalErr := json.Unmarshal(raw, &parsed); unmarshalErr == nil {
			if value, exists := parsed["ok"]; exists {
				if flag, isBool := value.(bool); isBool {
					healthy = flag
				}
			}
			if value, exists := parsed["detail"]; exists {
				if text, isString := value.(string); isString {
					detail = strings.TrimSpace(text)
				}
			}
		}
		// **非 JSON 也照样报状态码**，所以解析失败不改变 healthy
	}

	ok := resp.StatusCode < 400 && healthy
	if ok {
		// **健康时不报 detail**
		detail = ""
	}
	return ProbeOutcome{OK: ok, StatusCode: resp.StatusCode, Detail: detail}
}
