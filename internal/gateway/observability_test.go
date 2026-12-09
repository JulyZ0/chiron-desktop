package gateway

import (
	"errors"
	"strings"
	"testing"
)

// stubSpan 记录所有属性写入。
type stubSpan struct {
	attributes map[string]any
	exceptions []error
	ended      bool
	// panicOn 让 SetAttribute 在指定键上 panic（测观测容错）。
	panicOn map[string]bool
}

func newStubSpan() *stubSpan {
	return &stubSpan{attributes: map[string]any{}, panicOn: map[string]bool{}}
}

func (s *stubSpan) SetAttribute(key string, value any) {
	if s.panicOn[key] {
		panic("span failure")
	}
	s.attributes[key] = value
}

func (s *stubSpan) RecordException(err error) {
	s.exceptions = append(s.exceptions, err)
}

func (s *stubSpan) End() {
	s.ended = true
}

func TestObservabilityConstants(t *testing.T) {
	if TracerNameGateway != "chiron.gateway" {
		t.Fatalf("gateway tracer 名不对：%q", TracerNameGateway)
	}
	if TracerNameTools != "chiron.tools" {
		t.Fatalf("tools tracer 名不对：%q", TracerNameTools)
	}
	if ToolSpanErrorMessageMaxChars != 500 {
		t.Fatalf("错误消息上限应为 500，实际 %d", ToolSpanErrorMessageMaxChars)
	}
	if MaxTraceLen != 64 {
		t.Fatalf("追踪 ID 上限应为 64，实际 %d", MaxTraceLen)
	}
	if TraceHeaderName != "x-chiron-trace-id" {
		t.Fatalf("头名不对：%q", TraceHeaderName)
	}
}

// ---------- 观测容错 ----------

// **观测失败不影响推理**。
func TestSafeSetAttributeRecovers(t *testing.T) {
	span := newStubSpan()
	span.panicOn["boom"] = true

	// 不该 panic
	SafeSetAttribute(span, "boom", 1)

	// nil span 也不该 panic
	SafeSetAttribute(nil, "k", 1)
}

func TestSafeRecordException(t *testing.T) {
	span := newStubSpan()
	SafeRecordException(span, errors.New("错误"))
	if len(span.exceptions) != 1 {
		t.Fatalf("应记录 1 个：%d", len(span.exceptions))
	}

	// nil 参数不 panic
	SafeRecordException(nil, errors.New("x"))
	SafeRecordException(span, nil)
}

func TestSafeEndSpan(t *testing.T) {
	span := newStubSpan()
	SafeEndSpan(span)
	if !span.ended {
		t.Fatal("应结束")
	}
	SafeEndSpan(nil)
}

// ---------- 模型 span ----------

func TestModelSpanName(t *testing.T) {
	if got := ModelSpanName("gpt-4o"); got != "chat gpt-4o" {
		t.Fatalf("span 名不对：%q", got)
	}
	// **空模型名用 unknown**
	if got := ModelSpanName(""); got != "chat unknown" {
		t.Fatalf("空模型应用 unknown：%q", got)
	}
}

func TestStartModelSpan(t *testing.T) {
	var capturedName string
	tracer := func(name string) TracerSpan {
		capturedName = name
		return newStubSpan()
	}

	span := StartModelSpan(tracer, ModelSpanOptions{
		Model:    "claude-3",
		Provider: "anthropic",
		TenantID: 7,
		Stream:   true,
	})

	if capturedName != "chat claude-3" {
		t.Fatalf("span 名不对：%q", capturedName)
	}

	attrs := span.(*stubSpan).attributes
	if attrs[AttrGenAIOperation] != "chat" {
		t.Fatalf("操作不对：%v", attrs[AttrGenAIOperation])
	}
	if attrs[AttrGenAIRequestModel] != "claude-3" {
		t.Fatalf("模型不对：%v", attrs[AttrGenAIRequestModel])
	}
	if attrs[AttrGenAISystem] != "anthropic" {
		t.Fatalf("提供方不对：%v", attrs[AttrGenAISystem])
	}
	if attrs[AttrTenantID] != 7 {
		t.Fatalf("租户不对：%v", attrs[AttrTenantID])
	}
	if attrs[AttrStream] != true {
		t.Fatalf("stream 不对：%v", attrs[AttrStream])
	}
}

// **空 provider 与零 tenant 跳过**。
func TestStartModelSpanSkipsEmpty(t *testing.T) {
	tracer := func(string) TracerSpan { return newStubSpan() }

	span := StartModelSpan(tracer, ModelSpanOptions{Model: "x"})
	attrs := span.(*stubSpan).attributes

	if _, exists := attrs[AttrGenAISystem]; exists {
		t.Fatalf("不该有 provider：%v", attrs)
	}
	if _, exists := attrs[AttrTenantID]; exists {
		t.Fatalf("不该有 tenant：%v", attrs)
	}
	// **但 stream 总是写**（false 也是有意义的值）
	if _, exists := attrs[AttrStream]; !exists {
		t.Fatalf("应有 stream：%v", attrs)
	}
}

// nil tracer 返回 nil。
func TestStartModelSpanNilTracer(t *testing.T) {
	if span := StartModelSpan(nil, ModelSpanOptions{Model: "x"}); span != nil {
		t.Fatal("应返回 nil")
	}
}

// **四个用量字段只在非零时写**。
func TestRecordModelUsage(t *testing.T) {
	span := newStubSpan()

	RecordModelUsage(span, ModelUsage{
		InputTokens:   100,
		OutputTokens:  50,
		CachedTokens:  20,
		FinishReason:  "stop",
		ResponseModel: "gpt-4o-2024",
	})

	attrs := span.attributes
	if attrs[AttrGenAIInputTokens] != 100 {
		t.Fatalf("输入不对：%v", attrs[AttrGenAIInputTokens])
	}
	if attrs[AttrGenAIOutputTokens] != 50 {
		t.Fatalf("输出不对：%v", attrs[AttrGenAIOutputTokens])
	}
	if attrs[AttrCachedTokens] != 20 {
		t.Fatalf("缓存不对：%v", attrs[AttrCachedTokens])
	}
	if attrs[AttrGenAIResponseModel] != "gpt-4o-2024" {
		t.Fatalf("响应模型不对：%v", attrs[AttrGenAIResponseModel])
	}

	// **finish_reasons 应是数组**
	reasons, ok := attrs[AttrGenAIFinishReasons].([]string)
	if !ok {
		t.Fatalf("应是数组：%T", attrs[AttrGenAIFinishReasons])
	}
	if len(reasons) != 1 || reasons[0] != "stop" {
		t.Fatalf("数组内容不对：%v", reasons)
	}
}

// 全零时不写任何属性。
func TestRecordModelUsageSkipsZero(t *testing.T) {
	span := newStubSpan()

	RecordModelUsage(span, ModelUsage{})

	if len(span.attributes) != 0 {
		t.Fatalf("不该写属性：%v", span.attributes)
	}
}

func TestRecordModelError(t *testing.T) {
	span := newStubSpan()
	err := errors.New("超时")

	RecordModelError(span, err)

	if len(span.exceptions) != 1 {
		t.Fatalf("应记录异常：%d", len(span.exceptions))
	}
	// **错误类型应是 Go 类型名**
	errorType, ok := span.attributes[AttrErrorType].(string)
	if !ok || errorType == "" {
		t.Fatalf("应有错误类型：%v", span.attributes)
	}

	// nil 错误不写
	clean := newStubSpan()
	RecordModelError(clean, nil)
	if len(clean.attributes) != 0 {
		t.Fatalf("nil 错误不该写：%v", clean.attributes)
	}
}

func TestEndModelSpan(t *testing.T) {
	span := newStubSpan()
	EndModelSpan(span)
	if !span.ended {
		t.Fatal("应结束")
	}
}

// ---------- 工具 span ----------

func TestStartToolSpan(t *testing.T) {
	var capturedName string
	tracer := func(name string) TracerSpan {
		capturedName = name
		return newStubSpan()
	}

	span := StartToolSpan(tracer, ToolSpanOptions{
		Name:     "read_file",
		Source:   "builtin",
		TenantID: 3,
		UserID:   "u1",
	})

	if capturedName != "execute_tool read_file" {
		t.Fatalf("span 名不对：%q", capturedName)
	}

	attrs := span.(*stubSpan).attributes
	if attrs[AttrToolName] != "read_file" {
		t.Fatalf("工具名不对：%v", attrs[AttrToolName])
	}
	if attrs[AttrToolSource] != "builtin" {
		t.Fatalf("来源不对：%v", attrs[AttrToolSource])
	}
	if attrs[AttrTenantID] != 3 {
		t.Fatalf("租户不对：%v", attrs[AttrTenantID])
	}
	if attrs[AttrUserID] != "u1" {
		t.Fatalf("用户不对：%v", attrs[AttrUserID])
	}
}

// 空值跳过。
func TestStartToolSpanSkipsEmpty(t *testing.T) {
	tracer := func(string) TracerSpan { return newStubSpan() }

	span := StartToolSpan(tracer, ToolSpanOptions{Name: "x"})
	attrs := span.(*stubSpan).attributes

	for _, key := range []string{AttrToolSource, AttrTenantID, AttrUserID} {
		if _, exists := attrs[key]; exists {
			t.Errorf("%q 不该出现：%v", key, attrs)
		}
	}
}

// **成功时写布尔标志**。
func TestFinishToolSpanSuccess(t *testing.T) {
	span := newStubSpan()

	FinishToolSpan(span, ToolFinish{StartedAt: 100}, 100.5)

	attrs := span.attributes
	if attrs[AttrToolSuccess] != true {
		t.Fatalf("应标记成功：%v", attrs[AttrToolSuccess])
	}
	// **耗时保留 2 位小数**
	duration, ok := attrs[AttrToolDurationMS].(float64)
	if !ok {
		t.Fatalf("耗时类型不对：%T", attrs[AttrToolDurationMS])
	}
	if duration != 500 {
		t.Fatalf("耗时不对：%v", duration)
	}
	if !span.ended {
		t.Fatal("应结束")
	}
}

// **失败时写错误类型与截断后的消息**。
func TestFinishToolSpanError(t *testing.T) {
	span := newStubSpan()
	long := strings.Repeat("e", ToolSpanErrorMessageMaxChars+100)

	FinishToolSpan(span, ToolFinish{
		StartedAt: 100,
		Error:     long,
		ErrorType: "PermissionError",
	}, 100.25)

	attrs := span.attributes
	if attrs[AttrErrorType] != "PermissionError" {
		t.Fatalf("错误类型不对：%v", attrs[AttrErrorType])
	}
	// **消息截断到 500**
	message, _ := attrs[AttrErrorMessage].(string)
	if len([]rune(message)) != ToolSpanErrorMessageMaxChars {
		t.Fatalf("应截到 500：%d", len([]rune(message)))
	}
	// 不该标记成功
	if _, exists := attrs[AttrToolSuccess]; exists {
		t.Fatalf("不该有成功标志：%v", attrs)
	}
	// 耗时 250ms
	if attrs[AttrToolDurationMS] != 250.0 {
		t.Fatalf("耗时不对：%v", attrs[AttrToolDurationMS])
	}
}

// **没给错误类型时用兜底**。
func TestFinishToolSpanErrorTypeFallback(t *testing.T) {
	span := newStubSpan()

	FinishToolSpan(span, ToolFinish{StartedAt: 100, Error: "出错了"}, 100)

	if span.attributes[AttrErrorType] != ToolErrorTypeFallback {
		t.Fatalf("应用兜底：%v", span.attributes[AttrErrorType])
	}
}

func TestRoundToTwoDecimals(t *testing.T) {
	cases := []struct {
		input float64
		want  float64
	}{
		{1.234, 1.23},
		{1.236, 1.24},
		{100, 100},
		{0, 0},
		{1234.5678, 1234.57},
	}
	for _, c := range cases {
		if got := roundToTwoDecimals(c.input); got != c.want {
			t.Errorf("%v 应是 %v，实际 %v", c.input, c.want, got)
		}
	}
}

// ---------- 追踪 ID ----------

// **先去空白再截断**。
func TestNormalizeTraceID(t *testing.T) {
	if got := NormalizeTraceID("  abc  "); got != "abc" {
		t.Fatalf("应去空白：%q", got)
	}

	// 超长截断
	long := strings.Repeat("x", MaxTraceLen+50)
	got := NormalizeTraceID(long)
	if len([]rune(got)) != MaxTraceLen {
		t.Fatalf("应截到 %d：%d", MaxTraceLen, len([]rune(got)))
	}

	// 空
	if got := NormalizeTraceID(""); got != "" {
		t.Fatalf("应是空：%q", got)
	}

	// **先 trim 再截断**：带空白的长串截断后应是 64 个非空白字符
	padded := "  " + strings.Repeat("y", MaxTraceLen+10) + "  "
	got = NormalizeTraceID(padded)
	if len([]rune(got)) != MaxTraceLen {
		t.Fatalf("应先 trim：%d", len([]rune(got)))
	}
}

func TestTraceIDFromHeader(t *testing.T) {
	// 标准头
	headers := map[string][]string{
		TraceHeaderName: {"abc-123"},
	}
	if got := TraceIDFromHeader(headers); got != "abc-123" {
		t.Fatalf("应取到：%q", got)
	}

	// **大小写不敏感**
	headers = map[string][]string{
		"X-Chiron-Trace-Id": {"abc"},
	}
	if got := TraceIDFromHeader(headers); got != "abc" {
		t.Fatalf("应大小写不敏感：%q", got)
	}

	// 无头
	if got := TraceIDFromHeader(map[string][]string{"other": {"x"}}); got != "" {
		t.Fatalf("应是空：%q", got)
	}

	// 空值列表
	if got := TraceIDFromHeader(map[string][]string{TraceHeaderName: {}}); got != "" {
		t.Fatalf("空列表应是空：%q", got)
	}
}

// **Set 返回恢复函数**。
func TestTraceContext(t *testing.T) {
	context := NewTraceContext()

	if context.Current() != "" {
		t.Fatalf("初始应是空：%q", context.Current())
	}

	restore := context.Set("trace-1")
	if context.Current() != "trace-1" {
		t.Fatalf("应设置：%q", context.Current())
	}

	// 嵌套设置
	restore2 := context.Set("trace-2")
	if context.Current() != "trace-2" {
		t.Fatalf("应覆盖：%q", context.Current())
	}

	// 恢复回外层
	restore2()
	if context.Current() != "trace-1" {
		t.Fatalf("应恢复外层：%q", context.Current())
	}

	// 恢复回空
	restore()
	if context.Current() != "" {
		t.Fatalf("应恢复为空：%q", context.Current())
	}
}

// Set 会归一传入值。
func TestTraceContextNormalizes(t *testing.T) {
	context := NewTraceContext()

	context.Set("   padded   ")

	if context.Current() != "padded" {
		t.Fatalf("应归一：%q", context.Current())
	}
}

// ---------- 追踪配置 ----------

// **只认三个真值**。
func TestParseTracingInsecure(t *testing.T) {
	for _, truthy := range []string{"1", "true", "yes", "TRUE", "Yes", " 1 "} {
		if !ParseTracingInsecure(truthy) {
			t.Errorf("%q 应解析为 true", truthy)
		}
	}
	for _, falsy := range []string{"0", "false", "no", "", "  ", "maybe", "on"} {
		if ParseTracingInsecure(falsy) {
			t.Errorf("%q 应解析为 false", falsy)
		}
	}
}

// **空 endpoint 即禁用**。
func TestResolveTracingConfigDisabled(t *testing.T) {
	config := ResolveTracingConfig("", "", nil, nil)

	if config.Enabled {
		t.Fatal("应禁用")
	}
	if config.ServiceName != DefaultTracingServiceName {
		t.Fatalf("应用默认服务名：%q", config.ServiceName)
	}

	desc := DescribeTracingConfig(config)
	if !strings.Contains(desc, "disabled") {
		t.Fatalf("描述应说明禁用：%q", desc)
	}
}

func TestResolveTracingConfigEnabled(t *testing.T) {
	config := ResolveTracingConfig("my-service", "http://collector:4317", nil,
		func(string) string { return "" })

	if !config.Enabled {
		t.Fatal("应启用")
	}
	if config.ServiceName != "my-service" {
		t.Fatalf("服务名不对：%q", config.ServiceName)
	}
	if config.Endpoint != "http://collector:4317" {
		t.Fatalf("endpoint 不对：%q", config.Endpoint)
	}
	// 环境变量为空 → 默认 true
	if !config.Insecure {
		t.Fatal("应默认 insecure")
	}
}

// **insecure 三级优先级**。
func TestResolveTracingConfigInsecure(t *testing.T) {
	// 1. 显式值优先
	explicitFalse := false
	config := ResolveTracingConfig("s", "http://x", &explicitFalse,
		func(string) string { return "1" })
	if config.Insecure {
		t.Fatal("显式 false 应优先")
	}

	explicitTrue := true
	config = ResolveTracingConfig("s", "http://x", &explicitTrue,
		func(string) string { return "0" })
	if !config.Insecure {
		t.Fatal("显式 true 应优先")
	}

	// 2. 环境变量
	config = ResolveTracingConfig("s", "http://x", nil,
		func(name string) string {
			if name == TracingInsecureEnv {
				return "false"
			}
			return ""
		})
	if config.Insecure {
		t.Fatal("环境变量应生效")
	}

	// 3. 默认
	config = ResolveTracingConfig("s", "http://x", nil, nil)
	if !config.Insecure {
		t.Fatal("应默认 true")
	}
}

func TestDescribeTracingConfig(t *testing.T) {
	// 明文
	desc := DescribeTracingConfig(TracingConfig{
		ServiceName: "s", Endpoint: "http://x", Insecure: true, Enabled: true,
	})
	if !strings.Contains(desc, "grpc") || strings.Contains(desc, "grpc+tls") {
		t.Fatalf("应说明明文：%q", desc)
	}

	// TLS
	desc = DescribeTracingConfig(TracingConfig{
		ServiceName: "s", Endpoint: "https://x", Insecure: false, Enabled: true,
	})
	if !strings.Contains(desc, "grpc+tls") {
		t.Fatalf("应说明 TLS：%q", desc)
	}
}

func TestNowSeconds(t *testing.T) {
	first := nowSeconds()
	if first <= 0 {
		t.Fatalf("应返回正数：%v", first)
	}
}

// ---------- 端到端 ----------

// 模型调用的完整 span 链路。
func TestModelSpanEndToEnd(t *testing.T) {
	span := newStubSpan()
	tracer := func(string) TracerSpan { return span }

	// 1. 开启
	started := StartModelSpan(tracer, ModelSpanOptions{
		Model: "gpt-4o", Provider: "openai", TenantID: 1, Stream: false,
	})

	// 2. 记录用量
	RecordModelUsage(started, ModelUsage{
		InputTokens: 1000, OutputTokens: 200, FinishReason: "stop",
	})

	// 3. 结束
	EndModelSpan(started)

	attrs := span.attributes
	if attrs[AttrGenAIRequestModel] != "gpt-4o" {
		t.Fatalf("模型不对：%v", attrs)
	}
	if attrs[AttrGenAIInputTokens] != 1000 {
		t.Fatalf("输入不对：%v", attrs)
	}
	if !span.ended {
		t.Fatal("应结束")
	}
}

// 工具执行的完整 span 链路。
func TestToolSpanEndToEnd(t *testing.T) {
	span := newStubSpan()
	tracer := func(string) TracerSpan { return span }

	// 1. 开启
	started := StartToolSpan(tracer, ToolSpanOptions{
		Name: "write_file", Source: "builtin", TenantID: 2,
	})

	// 2. 结束（成功）
	FinishToolSpan(started, ToolFinish{StartedAt: 0}, 1.5)

	attrs := span.attributes
	if attrs[AttrToolName] != "write_file" {
		t.Fatalf("工具名不对：%v", attrs)
	}
	if attrs[AttrToolSuccess] != true {
		t.Fatalf("应成功：%v", attrs)
	}
	if attrs[AttrToolDurationMS] != 1500.0 {
		t.Fatalf("耗时应是 1500ms：%v", attrs[AttrToolDurationMS])
	}
	if !span.ended {
		t.Fatal("应结束")
	}
}

// **观测失败不影响业务**：span 全维度失败时主流程照常。
func TestObservationFailureDoesNotBreakFlow(t *testing.T) {
	span := newStubSpan()
	span.panicOn[AttrToolSuccess] = true
	span.panicOn[AttrErrorType] = true

	tracer := func(string) TracerSpan { return span }

	// 不 panic
	started := StartToolSpan(tracer, ToolSpanOptions{Name: "x"})
	FinishToolSpan(started, ToolFinish{StartedAt: 0, Error: "失败"}, 1)

	// 业务代码继续执行到这里即通过
	if !span.ended {
		t.Fatal("结束应仍然调用")
	}
}

// 追踪上下文与头解析的配合。
func TestTraceContextWithHeaderEndToEnd(t *testing.T) {
	context := NewTraceContext()
	headers := map[string][]string{
		TraceHeaderName: {"  incoming-trace  "},
	}

	// 1. 从请求头解析
	traceID := TraceIDFromHeader(headers)
	if traceID != "incoming-trace" {
		t.Fatalf("应归一：%q", traceID)
	}

	// 2. 设置到上下文
	restore := context.Set(traceID)
	if context.Current() != "incoming-trace" {
		t.Fatalf("应设置：%q", context.Current())
	}

	// 3. 请求结束恢复
	restore()
	if context.Current() != "" {
		t.Fatalf("应恢复：%q", context.Current())
	}
}
