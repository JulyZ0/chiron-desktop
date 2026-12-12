package gateway

import (
	"fmt"
	"strings"
	"sync"
	"time"
)

// 观测的 tracer 名。对应 observability/genai.py:7 与 tool_spans.py:8。
const (
	// TracerNameGateway 是模型调用的 tracer 名。
	TracerNameGateway = "chiron.gateway"
	// TracerNameTools 是工具执行的 tracer 名。
	TracerNameTools = "chiron.tools"
)

// 模型调用的 span 属性名。
const (
	// AttrGenAIOperation 是操作类型。
	AttrGenAIOperation = "gen_ai.operation.name"
	// AttrGenAIRequestModel 是请求的模型。
	AttrGenAIRequestModel = "gen_ai.request.model"
	// AttrGenAISystem 是提供方。
	AttrGenAISystem = "gen_ai.system"
	// AttrGenAIResponseModel 是实际响应的模型。
	AttrGenAIResponseModel = "gen_ai.response.model"
	// AttrGenAIInputTokens 是输入 token 数。
	AttrGenAIInputTokens = "gen_ai.usage.input_tokens"
	// AttrGenAIOutputTokens 是输出 token 数。
	AttrGenAIOutputTokens = "gen_ai.usage.output_tokens"
	// AttrGenAIFinishReasons 是结束原因。
	//
	// **注意是复数形式**：OTel 的 genai 语义约定要求这个属性
	// 是数组，即使只有一个原因。
	AttrGenAIFinishReasons = "gen_ai.response.finish_reasons"
	// AttrCachedTokens 是缓存命中的 token 数。
	AttrCachedTokens = "chiron.usage.cached_tokens"
	// AttrTenantID 是租户标识。
	AttrTenantID = "chiron.tenant_id"
	// AttrUserID 是用户标识。
	AttrUserID = "chiron.user_id"
	// AttrStream 表示是否流式。
	AttrStream = "chiron.stream"
)

// 工具 span 的属性名。
const (
	// AttrToolName 是工具名。
	AttrToolName = "tool.name"
	// AttrToolSource 是工具来源。
	AttrToolSource = "tool.source"
	// AttrToolDurationMS 是执行耗时。
	AttrToolDurationMS = "tool.duration_ms"
	// AttrToolSuccess 表示工具成功。
	AttrToolSuccess = "tool.success"
	// AttrErrorType 是错误类型。
	AttrErrorType = "error.type"
	// AttrErrorMessage 是错误消息。
	AttrErrorMessage = "error.message"
)

// ToolSpanErrorMessageMaxChars 是 span 上错误消息的截断长度。
//
// 500：span 属性会被完整发送到后端，一条几 MB 的错误
// 堆栈会把 trace 后端压垮。
const ToolSpanErrorMessageMaxChars = 500

// ToolErrorTypeFallback 是没给错误类型时的兜底值。
const ToolErrorTypeFallback = "ToolError"

// TracerSpan 是一个 span 的最小接口。
//
// 定义最小面而不是直接依赖 OTel SDK：让属性构造逻辑
// 可以独立测试，真实实现只是薄适配层。
type TracerSpan interface {
	SetAttribute(key string, value any)
	RecordException(err error)
	End()
}

// SafeSetAttribute 设置属性并吞掉 panic。
//
// **观测失败不影响推理**：这条不变式在源实现里由
// 每个函数的 `try/except pass` 保证。Go 里对应的做法是
// recover 而不是让 span 实现的错误冒到业务层。
func SafeSetAttribute(span TracerSpan, key string, value any) {
	if span == nil {
		return
	}
	defer func() {
		_ = recover()
	}()
	span.SetAttribute(key, value)
}

// SafeRecordException 记录异常并吞掉 panic。
func SafeRecordException(span TracerSpan, err error) {
	if span == nil || err == nil {
		return
	}
	defer func() {
		_ = recover()
	}()
	span.RecordException(err)
}

// SafeEndSpan 结束 span 并吞掉 panic。
func SafeEndSpan(span TracerSpan) {
	if span == nil {
		return
	}
	defer func() {
		_ = recover()
	}()
	span.End()
}

// ModelSpanOptions 是模型 span 的入参。
type ModelSpanOptions struct {
	Model    string
	Provider string
	TenantID int
	Stream   bool
}

// ModelSpanName 构造 span 名。
//
// 对应 `f"chat {model or 'unknown'}"`。**空模型名用 `unknown`**：
// span 名不能为空，否则后端无法聚合。
func ModelSpanName(model string) string {
	if model == "" {
		return "chat unknown"
	}
	return "chat " + model
}

// StartModelSpan 开启一个模型调用 span。
//
// 对应 start_model_span。**属性设置顺序固定**，且
// **`provider` 与 `tenant_id` 为零值时跳过**——不写空属性，
// 避免 span 里出现一堆空值字段。
func StartModelSpan(tracer TracerSpanFactory, opts ModelSpanOptions) TracerSpan {
	if tracer == nil {
		return nil
	}
	span := tracer(ModelSpanName(opts.Model))

	SafeSetAttribute(span, AttrGenAIOperation, "chat")
	SafeSetAttribute(span, AttrGenAIRequestModel, opts.Model)
	if opts.Provider != "" {
		SafeSetAttribute(span, AttrGenAISystem, opts.Provider)
	}
	if opts.TenantID != 0 {
		SafeSetAttribute(span, AttrTenantID, opts.TenantID)
	}
	SafeSetAttribute(span, AttrStream, opts.Stream)

	return span
}

// ModelUsage 是一次模型调用的用量。
type ModelUsage struct {
	InputTokens   int
	OutputTokens  int
	CachedTokens  int
	FinishReason  string
	ResponseModel string
}

// RecordModelUsage 把用量写进 span。
//
// 对应 record_model_usage。**四个字段都只在非零/非空时写**：
// 0 的用量写进去会让后端的聚合查询多出一堆零值点。
//
// `finish_reasons` 写成单元素数组——语义约定要求数组形态。
func RecordModelUsage(span TracerSpan, usage ModelUsage) {
	if usage.InputTokens != 0 {
		SafeSetAttribute(span, AttrGenAIInputTokens, usage.InputTokens)
	}
	if usage.OutputTokens != 0 {
		SafeSetAttribute(span, AttrGenAIOutputTokens, usage.OutputTokens)
	}
	if usage.CachedTokens != 0 {
		SafeSetAttribute(span, AttrCachedTokens, usage.CachedTokens)
	}
	if usage.FinishReason != "" {
		SafeSetAttribute(span, AttrGenAIFinishReasons, []string{usage.FinishReason})
	}
	if usage.ResponseModel != "" {
		SafeSetAttribute(span, AttrGenAIResponseModel, usage.ResponseModel)
	}
}

// RecordModelError 记录模型调用异常。
//
// 对应 record_model_error。**错误类型用 Go 的类型名**：
// 后端的错误分类依赖这个值，给它一个稳定的标识。
func RecordModelError(span TracerSpan, err error) {
	if err == nil {
		return
	}
	SafeRecordException(span, err)
	SafeSetAttribute(span, AttrErrorType, fmt.Sprintf("%T", err))
}

// EndModelSpan 结束模型 span。
func EndModelSpan(span TracerSpan) {
	SafeEndSpan(span)
}

// TracerSpanFactory 按 span 名创建一个 span。
type TracerSpanFactory func(name string) TracerSpan

// ToolSpanOptions 是工具 span 的入参。
type ToolSpanOptions struct {
	Name     string
	Source   string
	TenantID int
	UserID   string
}

// ToolSpanName 构造工具 span 名。
func ToolSpanName(name string) string {
	return "execute_tool " + name
}

// StartToolSpan 开启一个工具执行 span。
//
// 对应 start_tool_span。**空 source / 零 tenant / 空 user 都跳过**。
func StartToolSpan(tracer TracerSpanFactory, opts ToolSpanOptions) TracerSpan {
	if tracer == nil {
		return nil
	}
	span := tracer(ToolSpanName(opts.Name))

	SafeSetAttribute(span, AttrToolName, opts.Name)
	if opts.Source != "" {
		SafeSetAttribute(span, AttrToolSource, opts.Source)
	}
	if opts.TenantID != 0 {
		SafeSetAttribute(span, AttrTenantID, opts.TenantID)
	}
	if opts.UserID != "" {
		SafeSetAttribute(span, AttrUserID, opts.UserID)
	}
	return span
}

// ToolFinish 是一次工具结束的信息。
type ToolFinish struct {
	StartedAt float64
	Error     string
	ErrorType string
}

// FinishToolSpan 结束工具 span。
//
// 对应 finish_tool_span。**三条语义**：
//
//  1. 耗时为毫秒并**保留 2 位小数**
//  2. 有错误时写 `error.type` 与 `error.message`，
//     **消息截断到 500 字符**
//  3. 无错误时写 `tool.success=true`
//
// 错误消息截断是必需的：一条几 MB 的堆栈会把 trace 后端压垮。
// 而成功标志是布尔——后端据此算成功率，不需要别的信息。
func FinishToolSpan(span TracerSpan, finish ToolFinish, now float64) {
	elapsedMS := (now - finish.StartedAt) * 1000
	SafeSetAttribute(span, AttrToolDurationMS, roundToTwoDecimals(elapsedMS))

	if finish.Error != "" {
		errorType := finish.ErrorType
		if errorType == "" {
			errorType = ToolErrorTypeFallback
		}
		SafeSetAttribute(span, AttrErrorType, errorType)
		SafeSetAttribute(span, AttrErrorMessage,
			truncateRuneText(finish.Error, ToolSpanErrorMessageMaxChars))
	} else {
		SafeSetAttribute(span, AttrToolSuccess, true)
	}

	SafeEndSpan(span)
}

// roundToTwoDecimals 保留 2 位小数。
func roundToTwoDecimals(value float64) float64 {
	return float64(int64(value*100+0.5)) / 100
}

// truncateRuneText 按字符截断。
func truncateRuneText(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit])
}

// ---------- 请求追踪 ID ----------

// MaxTraceLen 是追踪 ID 的最大长度。
//
// 64：与 W3C traceparent 的 trace-id 段上限同量级。
// 再长的话日志行会被 ID 占满。
const MaxTraceLen = 64

// TraceHeaderName 是承载追踪 ID 的请求头。
const TraceHeaderName = "x-chiron-trace-id"

// NormalizeTraceID 归一追踪 ID。
//
// 对应 `str(value or "").strip()[:_MAX_TRACE_LEN]`。
// **先去空白再截断**：头值可能有前导空格，先截会把空格算进长度。
func NormalizeTraceID(value string) string {
	trimmed := strings.TrimSpace(value)
	runes := []rune(trimmed)
	if len(runes) <= MaxTraceLen {
		return trimmed
	}
	return string(runes[:MaxTraceLen])
}

// TraceIDFromHeader 从请求头里取追踪 ID。
//
// 对应中间件里遍历 headers 的逻辑。**只取第一个匹配的**：
// 重复头按 HTTP 语义应当拒绝，取第一个是宽容但有界的做法。
func TraceIDFromHeader(header map[string][]string) string {
	for key, values := range header {
		if strings.EqualFold(key, TraceHeaderName) && len(values) > 0 {
			return NormalizeTraceID(values[0])
		}
	}
	return ""
}

// TraceContext 是请求级的追踪上下文。
//
// 对应 contextvars.ContextVar。Go 侧用显式结构体 + mutex
// 承载，由请求作用域持有——比隐式全局更可测。
type TraceContext struct {
	mu      sync.Mutex
	traceID string
}

// NewTraceContext 返回一个空的追踪上下文。
func NewTraceContext() *TraceContext {
	return &TraceContext{}
}

// Current 返回当前追踪 ID。
func (c *TraceContext) Current() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.traceID
}

// Set 设置追踪 ID，返回恢复函数。
//
// 对应 `set_request_trace_id` + `reset_request_trace_id`。
// **返回恢复函数而不是 token**：调用方忘记恢复的代价是
// 上下文泄漏到后续请求，恢复函数让 `defer restore()` 成为默认写法。
func (c *TraceContext) Set(value string) func() {
	c.mu.Lock()
	previous := c.traceID
	c.traceID = NormalizeTraceID(value)
	c.mu.Unlock()

	return func() {
		c.mu.Lock()
		c.traceID = previous
		c.mu.Unlock()
	}
}

// ---------- 追踪配置 ----------

// 追踪配置的常量。对应 observability/tracing.py。
const (
	// DefaultTracingServiceName 是默认的服务名。
	DefaultTracingServiceName = "chiron-desktop"
	// TracingInsecureEnv 是控制是否用明文连接的环境变量。
	TracingInsecureEnv = "OTEL_EXPORTER_OTLP_INSECURE"
	// TracingInsecureDefault 是 `insecure` 未指定时的默认值。
	//
	// **默认 true**：本地开发与内网 collector 是绝大多数场景，
	// 默认要求 TLS 会让「只是想看一眼 trace」变得麻烦。
	TracingInsecureDefault = true
)

// TracingConfig 是追踪的配置。
type TracingConfig struct {
	ServiceName string
	Endpoint    string
	Insecure    bool
	// Enabled 表示是否应启用追踪。
	Enabled bool
}

// ParseTracingInsecure 解析「是否明文连接」。
//
// 对应 `os.getenv(...).lower() in ("1", "true", "yes")`。
// **只认这三个值**：`0`、`false`、`no`、空串、乱写都算 false。
//
// 这是「显式开启」而不是「显式关闭」的语义——
// 与默认值 true 搭配时要注意：只有 `insecure=nil` 才走默认。
func ParseTracingInsecure(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes":
		return true
	default:
		return false
	}
}

// ResolveTracingConfig 解析追踪配置。
//
// 对应 configure_tracing 的前半段。**空 endpoint 即禁用**：
// 没有 collector 地址时连 provider 都不建。
//
// `insecure` 的三级优先级：显式值 → 环境变量 → 默认 true。
func ResolveTracingConfig(serviceName, endpoint string, insecure *bool,
	lookup func(string) string) TracingConfig {

	if serviceName == "" {
		serviceName = DefaultTracingServiceName
	}

	config := TracingConfig{
		ServiceName: serviceName,
		Endpoint:    strings.TrimSpace(endpoint),
	}
	if config.Endpoint == "" {
		return config
	}
	config.Enabled = true

	if insecure != nil {
		config.Insecure = *insecure
		return config
	}

	if lookup == nil {
		config.Insecure = TracingInsecureDefault
		return config
	}
	raw := lookup(TracingInsecureEnv)
	if strings.TrimSpace(raw) == "" {
		config.Insecure = TracingInsecureDefault
		return config
	}
	config.Insecure = ParseTracingInsecure(raw)
	return config
}

// DescribeTracingConfig 返回追踪配置的一行描述。
func DescribeTracingConfig(config TracingConfig) string {
	if !config.Enabled {
		return "tracing disabled (no OTLP endpoint configured)"
	}
	scheme := "grpc+tls"
	if config.Insecure {
		scheme = "grpc"
	}
	return fmt.Sprintf("tracing enabled → %s (%s, service=%s)",
		config.Endpoint, scheme, config.ServiceName)
}

// nowSeconds 是默认时钟。
func nowSeconds() float64 {
	return float64(time.Now().UnixNano()) / 1e9
}
