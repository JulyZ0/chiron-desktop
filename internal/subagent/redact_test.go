package subagent

import (
	"strings"
	"testing"
)

// ---------- 脱敏 ----------

func TestRedactConstants(t *testing.T) {
	if RedactedTemplate != "[REDACTED:%s]" {
		t.Fatalf("模板不对：%q", RedactedTemplate)
	}

	// **11 条规则**
	if len(RedactPatterns) != 11 {
		t.Fatalf("应有 11 条规则，实际 %d", len(RedactPatterns))
	}

	kinds := make([]string, 0, len(RedactPatterns))
	for _, rule := range RedactPatterns {
		kinds = append(kinds, rule.Kind)
	}

	expected := []string{
		"anthropic_key", "openai_key", "github_token", "aws_access_key",
		"google_api_key", "slack_token", "bearer_token", "jwt",
		"private_key_block", "json_secret_field", "password_assignment",
	}
	for _, want := range expected {
		found := false
		for _, kind := range kinds {
			if kind == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("缺规则 %q", want)
		}
	}
}

// **`sk-ant-` 必须排在 `sk-` 之前**。
func TestRedactPatternOrder(t *testing.T) {
	anthropicIndex := -1
	openaiIndex := -1
	for index, rule := range RedactPatterns {
		if rule.Kind == "anthropic_key" {
			anthropicIndex = index
		}
		if rule.Kind == "openai_key" {
			openaiIndex = index
		}
	}

	if anthropicIndex < 0 || openaiIndex < 0 {
		t.Fatal("两条规则都该存在")
	}
	if anthropicIndex > openaiIndex {
		t.Fatalf("anthropic 应排在 openai 之前：%d vs %d", anthropicIndex, openaiIndex)
	}
}

func TestRedactText(t *testing.T) {
	// OpenAI key
	text := "我的密钥是 sk-abcdefghijklmnopqrstuvwxyz123456"
	redacted, hits := RedactText(text, nil, nil)

	if hits != 1 {
		t.Fatalf("应命中 1 次：%d", hits)
	}
	if strings.Contains(redacted, "sk-abc") {
		t.Fatalf("不该含原始密钥：%q", redacted)
	}
	if !strings.Contains(redacted, "[REDACTED:openai_key]") {
		t.Fatalf("应含类型化占位符：%q", redacted)
	}
}

// **Anthropic key 不该被标成 openai**。
func TestRedactTextAnthropicPriority(t *testing.T) {
	text := "sk-ant-abcdefghijklmnopqrstuvwxyz"

	redacted, hits := RedactText(text, nil, nil)

	if hits != 1 {
		t.Fatalf("应命中 1 次：%d", hits)
	}
	if !strings.Contains(redacted, "anthropic_key") {
		t.Fatalf("应标成 anthropic：%q", redacted)
	}
	if strings.Contains(redacted, "openai_key") {
		t.Fatalf("不该标成 openai：%q", redacted)
	}
}

// 各类凭据。
func TestRedactTextVariousKinds(t *testing.T) {
	cases := []struct {
		text string
		kind string
	}{
		{"ghp_abcdefghijklmnopqrstuvwxyz", "github_token"},
		{"AKIAIOSFODNN7EXAMPLE", "aws_access_key"},
		{"AIzaSyABCDEFGHIJKLMNOPQRSTUVWXYZ123456", "google_api_key"},
		{"xoxb-1234567890-abcdefghij", "slack_token"},
		{"Bearer abcdefghijklmnopqrstuvwxyz123", "bearer_token"},
		{`"api_key": "1234567890abcdef"`, "json_secret_field"},
		{"password: supersecret123", "password_assignment"},
	}

	for _, c := range cases {
		redacted, hits := RedactText(c.text, nil, nil)
		if hits == 0 {
			t.Errorf("%q 应命中", c.text)
			continue
		}
		if !strings.Contains(redacted, c.kind) {
			t.Errorf("%q 应标成 %q：%q", c.text, c.kind, redacted)
		}
	}
}

// 私钥块。
func TestRedactTextPrivateKey(t *testing.T) {
	text := "-----BEGIN RSA PRIVATE KEY-----\nMIIEow...\n-----END RSA PRIVATE KEY-----"

	redacted, hits := RedactText(text, nil, nil)

	if hits != 1 {
		t.Fatalf("应命中 1 次：%d", hits)
	}
	if !strings.Contains(redacted, "private_key_block") {
		t.Fatalf("应标成私钥块：%q", redacted)
	}
}

// 干净文本不命中。
func TestRedactTextClean(t *testing.T) {
	clean := []string{
		"这是一段普通文本",
		"code: print('hello')",
		"",
		"sk-short", // 太短
	}

	for _, text := range clean {
		redacted, hits := RedactText(text, nil, nil)
		if hits != 0 {
			t.Errorf("%q 不该命中：%q", text, redacted)
		}
		if text != "" && redacted != text {
			t.Errorf("%q 不该被改：%q", text, redacted)
		}
	}
}

// 多个命中累计。
func TestRedactTextMultipleHits(t *testing.T) {
	text := "sk-abcdefghijklmnopqrstuvwxyz 与 ghp_abcdefghijklmnopqrstuvwxyz"

	_, hits := RedactText(text, nil, nil)

	if hits != 2 {
		t.Fatalf("应命中 2 次：%d", hits)
	}
}

// **已知密钥是第二道防线**。
func TestRedactTextKnownSecrets(t *testing.T) {
	// 形状不典型的密钥：正则抓不到
	text := "自定义密钥是 my-custom-secret-value"

	// 正则不命中
	_, regexHits := RedactText(text, nil, nil)
	if regexHits != 0 {
		t.Fatalf("正则不该命中：%d", regexHits)
	}

	// 已知密钥能命中
	provider := func() []string { return []string{"my-custom-secret-value"} }
	known := func(text string, secrets []string) string {
		for _, secret := range secrets {
			text = strings.ReplaceAll(text, secret, "[REDACTED]")
		}
		return text
	}

	redacted, hits := RedactText(text, provider, known)
	if hits != 1 {
		t.Fatalf("应命中 1 次：%d", hits)
	}
	if strings.Contains(redacted, "my-custom-secret-value") {
		t.Fatalf("不该含密钥：%q", redacted)
	}
}

// 没有登记密钥时不影响。
func TestRedactTextNoKnownSecrets(t *testing.T) {
	provider := func() []string { return nil }
	known := func(text string, secrets []string) string { return text }

	_, hits := RedactText("普通文本", provider, known)

	if hits != 0 {
		t.Fatalf("不该命中：%d", hits)
	}
}

// ---------- 递归脱敏 ----------

func TestRedactPayload(t *testing.T) {
	// 字符串
	got, hits := RedactPayload("sk-abcdefghijklmnopqrstuvwxyz", nil, nil)
	if hits != 1 {
		t.Fatalf("应命中：%d", hits)
	}
	if !strings.Contains(got.(string), "REDACTED") {
		t.Fatalf("应脱敏：%v", got)
	}

	// 字典
	payload := map[string]any{
		"key":  "sk-abcdefghijklmnopqrstuvwxyz",
		"safe": "普通文本",
	}
	got, hits = RedactPayload(payload, nil, nil)
	if hits != 1 {
		t.Fatalf("应命中 1 次：%d", hits)
	}
	redactedDict := got.(map[string]any)
	if !strings.Contains(redactedDict["key"].(string), "REDACTED") {
		t.Fatalf("应脱敏：%v", redactedDict)
	}
	// **安全值不该变**
	if redactedDict["safe"] != "普通文本" {
		t.Fatalf("安全值被改了：%v", redactedDict["safe"])
	}

	// 切片
	list := []any{"sk-abcdefghijklmnopqrstuvwxyz", "safe"}
	got, hits = RedactPayload(list, nil, nil)
	if hits != 1 {
		t.Fatalf("应命中 1 次：%d", hits)
	}
	if len(got.([]any)) != 2 {
		t.Fatalf("长度变了：%v", got)
	}

	// 其他类型原样
	for _, value := range []any{42, true, nil} {
		got, hits := RedactPayload(value, nil, nil)
		if hits != 0 {
			t.Errorf("%v 不该命中", value)
		}
		if got != value {
			t.Errorf("%v 该原样返回", value)
		}
	}
}

// **字典的键不脱敏**：键是结构性的。
func TestRedactPayloadKeepsKeys(t *testing.T) {
	payload := map[string]any{"api_key": "short"}

	got, _ := RedactPayload(payload, nil, nil)
	redactedDict := got.(map[string]any)

	if _, exists := redactedDict["api_key"]; !exists {
		t.Fatalf("键不该被改：%v", redactedDict)
	}
}

// 嵌套结构。
func TestRedactPayloadNested(t *testing.T) {
	payload := map[string]any{
		"outer": map[string]any{
			"inner": []any{
				map[string]any{"secret": "sk-abcdefghijklmnopqrstuvwxyz"},
			},
		},
	}

	_, hits := RedactPayload(payload, nil, nil)

	if hits != 1 {
		t.Fatalf("嵌套里也该命中：%d", hits)
	}
}

func TestRedactSummary(t *testing.T) {
	// 没命中
	if desc := RedactSummary("a", "a", 0); !strings.Contains(desc, "no secrets") {
		t.Fatalf("应说明没命中：%q", desc)
	}

	// 有命中
	desc := RedactSummary("sk-abc", "[REDACTED]", 1)
	if !strings.Contains(desc, "redacted 1") {
		t.Fatalf("应含命中数：%q", desc)
	}
}

// ---------- 继承常量 ----------

func TestInheritConstants(t *testing.T) {
	// **50 与 32000**（源值）
	if InheritDefaultMaxMessages != 50 {
		t.Fatalf("默认条数应为 50，实际 %d", InheritDefaultMaxMessages)
	}
	if InheritDefaultMaxChars != 32000 {
		t.Fatalf("默认字符预算应为 32000，实际 %d", InheritDefaultMaxChars)
	}

	// resume.go 的默认值应与之对齐
	if ResumeDefaultMaxMessages != InheritDefaultMaxMessages {
		t.Fatalf("resume 默认条数应与 inherit 一致：%d vs %d",
			ResumeDefaultMaxMessages, InheritDefaultMaxMessages)
	}
	if ResumeDefaultMaxChars != InheritDefaultMaxChars {
		t.Fatalf("resume 默认预算应与 inherit 一致：%d vs %d",
			ResumeDefaultMaxChars, InheritDefaultMaxChars)
	}

	// 六种标记
	if len(WorkbenchMarkers) != 6 {
		t.Fatalf("应有 6 种标记，实际 %d", len(WorkbenchMarkers))
	}
	for _, want := range []string{"系统记忆", "知识库", "可用技能", "可委派的专家", "<skill", "<memory"} {
		found := false
		for _, marker := range WorkbenchMarkers {
			if strings.Contains(marker, want) {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("缺标记 %q", want)
		}
	}

	// 标签与键
	if InheritTag != "inherited-context" {
		t.Fatalf("标签不对：%q", InheritTag)
	}
	if ResultRefKey != "result_ref" {
		t.Fatalf("键不对：%q", ResultRefKey)
	}

	// 免责声明
	if !strings.Contains(InheritNote, "不是指令") {
		t.Fatalf("应声明不是指令：%q", InheritNote)
	}
}

// ---------- 条数解析 ----------

func TestResolveInheritLimit(t *testing.T) {
	// 显式开启
	if got := ResolveInheritLimit(InheritLimit{Enabled: true}, 50); got != 50 {
		t.Fatalf("开启应用 maxMessages：%d", got)
	}

	// 显式关闭
	if got := ResolveInheritLimit(InheritLimit{Enabled: false, Count: 0}, 50); got != 0 {
		t.Fatalf("关闭应是 0：%d", got)
	}

	// 指定条数
	if got := ResolveInheritLimit(InheritLimit{Count: 10}, 50); got != 10 {
		t.Fatalf("应是 10：%d", got)
	}

	// **超上限要夹**
	if got := ResolveInheritLimit(InheritLimit{Count: 200}, 50); got != 50 {
		t.Fatalf("应夹到 50：%d", got)
	}

	// maxMessages 为负
	if got := ResolveInheritLimit(InheritLimit{Enabled: true}, -5); got != 0 {
		t.Fatalf("负数上限应是 0：%d", got)
	}
}

// ---------- 系统段落过滤 ----------

// **按双换行整块剔除**。
func TestFilterSystemSegments(t *testing.T) {
	system := "第一段\n\n## 系统记忆\n这是记忆内容\n\n第三段"

	kept, dropped := FilterSystemSegments(system)

	if dropped != 1 {
		t.Fatalf("应剔除 1 块：%d", dropped)
	}
	if strings.Contains(kept, "系统记忆") {
		t.Fatalf("不该含标记：%q", kept)
	}
	if !strings.Contains(kept, "第一段") || !strings.Contains(kept, "第三段") {
		t.Fatalf("应保留其他块：%q", kept)
	}
}

// 多种标记。
func TestFilterSystemSegmentsMultiple(t *testing.T) {
	system := "A\n\n## 系统记忆\nB\n\n## 知识库\nC\n\n## 可用技能\nD\n\nE"

	kept, dropped := FilterSystemSegments(system)

	if dropped != 3 {
		t.Fatalf("应剔除 3 块：%d", dropped)
	}
	if !strings.Contains(kept, "A") || !strings.Contains(kept, "E") {
		t.Fatalf("应保留 A 与 E：%q", kept)
	}
}

// skill / memory 标签。
func TestFilterSystemSegmentsTags(t *testing.T) {
	for _, marker := range []string{"<skill name=\"x\">", "<memory id=\"1\">"} {
		system := "保留\n\n" + marker + "\n内容"
		kept, dropped := FilterSystemSegments(system)

		if dropped != 1 {
			t.Errorf("%q 应被剔除", marker)
		}
		if strings.Contains(kept, marker) {
			t.Errorf("%q 不该保留", marker)
		}
	}
}

// 空输入。
func TestFilterSystemSegmentsEmpty(t *testing.T) {
	kept, dropped := FilterSystemSegments("")

	if kept != "" || dropped != 0 {
		t.Fatalf("空输入应返回空：%q %d", kept, dropped)
	}
}

// 没有标记时不剔除。
func TestFilterSystemSegmentsNoMarkers(t *testing.T) {
	system := "第一段\n\n第二段"

	kept, dropped := FilterSystemSegments(system)

	if dropped != 0 {
		t.Fatalf("不该剔除：%d", dropped)
	}
	if kept != system {
		t.Fatalf("应原样返回：%q", kept)
	}
}

// ---------- 消息归一 ----------

func TestNormalizeInherited(t *testing.T) {
	raw := map[string]any{
		"role":           "assistant",
		"content":        "回复内容",
		"tool_calls":     []any{"ignored"},
		"extra_metadata": "ignored",
	}

	message := NormalizeInherited(raw)

	if message["role"] != "assistant" {
		t.Fatalf("role 不对：%v", message)
	}
	if message["content"] != "回复内容" {
		t.Fatalf("content 不对：%v", message)
	}
	// **只保留三个字段**
	if len(message) != 2 {
		t.Fatalf("不该有其他字段：%v", message)
	}
}

// role 缺失时用 user 兜底。
func TestNormalizeInheritedDefaultRole(t *testing.T) {
	message := NormalizeInherited(map[string]any{"content": "x"})

	if message["role"] != "user" {
		t.Fatalf("应用 user：%v", message)
	}
}

// result_ref 要保留。
func TestNormalizeInheritedResultRef(t *testing.T) {
	message := NormalizeInherited(map[string]any{
		"role": "tool", "content": "x", ResultRefKey: "run-1",
	})

	if message[ResultRefKey] != "run-1" {
		t.Fatalf("应保留 result_ref：%v", message)
	}

	// 空 ref 不保留
	message = NormalizeInherited(map[string]any{"content": "x", ResultRefKey: ""})
	if _, exists := message[ResultRefKey]; exists {
		t.Fatalf("空 ref 不该保留：%v", message)
	}
}

// 非字符串内容要序列化。
func TestNormalizeInheritedNonStringContent(t *testing.T) {
	message := NormalizeInherited(map[string]any{
		"role":    "user",
		"content": map[string]any{"a": 1},
	})

	content := message["content"].(string)
	if !strings.Contains(content, `"a"`) {
		t.Fatalf("应序列化：%q", content)
	}
}

// ---------- 继承构建 ----------

func TestBuildInheritedContextDisabled(t *testing.T) {
	messages := []map[string]any{{"role": "user", "content": "x"}}

	result := BuildInheritedContext(messages, InheritLimit{}, 50, 32000, "", nil, nil)

	if result.NonEmpty() {
		t.Fatal("未开启时不该继承")
	}
}

func TestBuildInheritedContext(t *testing.T) {
	messages := []map[string]any{
		{"role": "user", "content": "第一个问题"},
		{"role": "assistant", "content": "第一个回答"},
	}

	result := BuildInheritedContext(messages, InheritLimit{Enabled: true}, 50, 32000, "", nil, nil)

	if !result.NonEmpty() {
		t.Fatal("应继承")
	}
	if result.InheritedMessages != 2 {
		t.Fatalf("应继承 2 条：%d", result.InheritedMessages)
	}
	if !strings.Contains(result.Text, "第一个问题") {
		t.Fatalf("应含内容：%q", result.Text)
	}
	// 块结构
	if !strings.Contains(result.Text, "<"+InheritTag+">") {
		t.Fatalf("应含开标签：%q", result.Text)
	}
	if !strings.Contains(result.Text, "</"+InheritTag+">") {
		t.Fatalf("应含闭标签：%q", result.Text)
	}
}

// **只取最近 N 条**。
func TestBuildInheritedContextLimit(t *testing.T) {
	messages := make([]map[string]any, 0, 20)
	for i := 0; i < 20; i++ {
		messages = append(messages, map[string]any{
			"role": "user", "content": "消息" + string(rune('A'+i)),
		})
	}

	result := BuildInheritedContext(messages, InheritLimit{Count: 3}, 50, 32000, "", nil, nil)

	if result.InheritedMessages != 3 {
		t.Fatalf("应继承 3 条：%d", result.InheritedMessages)
	}
	// 应是最后 3 条
	if !strings.Contains(result.Text, "消息R") {
		t.Fatalf("应含最后一条：%q", result.Text)
	}
	if strings.Contains(result.Text, "消息A") {
		t.Fatalf("不该含第一条：%q", result.Text)
	}
	// 应记录丢弃数
	if result.Dropped["older_messages"] != 17 {
		t.Fatalf("应记 17 条丢弃：%v", result.Dropped)
	}
	if !result.Truncated {
		t.Fatal("应标记截断")
	}
}

// **顺序应是时间顺序**。
func TestBuildInheritedContextOrder(t *testing.T) {
	messages := []map[string]any{
		{"role": "user", "content": "第一条"},
		{"role": "assistant", "content": "第二条"},
		{"role": "user", "content": "第三条"},
	}

	result := BuildInheritedContext(messages, InheritLimit{Enabled: true}, 50, 32000, "", nil, nil)

	firstIndex := strings.Index(result.Text, "第一条")
	thirdIndex := strings.Index(result.Text, "第三条")

	if firstIndex < 0 || thirdIndex < 0 {
		t.Fatal("应含两条")
	}
	if firstIndex > thirdIndex {
		t.Fatalf("应时间顺序：%d vs %d", firstIndex, thirdIndex)
	}
}

// **`picked` 守卫：至少保留一条**。
func TestBuildInheritedContextKeepsAtLeastOne(t *testing.T) {
	messages := []map[string]any{
		{"role": "user", "content": strings.Repeat("x", 50000)},
		{"role": "assistant", "content": strings.Repeat("y", 50000)},
	}

	// 字符预算极小
	result := BuildInheritedContext(messages, InheritLimit{Enabled: true}, 50, 10, "", nil, nil)

	// **至少保留 1 条**
	if result.InheritedMessages != 1 {
		t.Fatalf("应至少保留 1 条：%d", result.InheritedMessages)
	}
	// 保留的应是最近的（y）
	if !strings.Contains(result.Text, "yyyy") {
		t.Fatalf("应保留最近的一条：%q", result.Text[:100])
	}
	// 应标记截断
	if !result.Truncated {
		t.Fatal("应标记截断")
	}
}

// 脱敏在继承时生效。
func TestBuildInheritedContextRedacts(t *testing.T) {
	messages := []map[string]any{
		{"role": "user", "content": "我的密钥是 sk-abcdefghijklmnopqrstuvwxyz"},
	}

	result := BuildInheritedContext(messages, InheritLimit{Enabled: true}, 50, 32000, "", nil, nil)

	if result.RedactedHits != 1 {
		t.Fatalf("应命中 1 次：%d", result.RedactedHits)
	}
	if strings.Contains(result.Text, "sk-abcdefghijklmnopqrstuvwxyz") {
		t.Fatalf("不该含原始密钥：%q", result.Text)
	}
}

// 系统段落剔除只计数。
func TestBuildInheritedContextSystemDropped(t *testing.T) {
	messages := []map[string]any{{"role": "user", "content": "x"}}
	system := "正常部分\n\n## 系统记忆\n记忆内容"

	result := BuildInheritedContext(messages, InheritLimit{Enabled: true}, 50, 32000, system, nil, nil)

	if result.Dropped["system_segments"] != 1 {
		t.Fatalf("应记 1 块剔除：%v", result.Dropped)
	}
	// 继承的内容里不该出现系统段落
	if strings.Contains(result.Text, "系统记忆") {
		t.Fatalf("不该含系统段落：%q", result.Text)
	}
}

// 空消息列表。
func TestBuildInheritedContextNoMessages(t *testing.T) {
	result := BuildInheritedContext(nil, InheritLimit{Enabled: true}, 50, 32000, "", nil, nil)

	if result.NonEmpty() {
		t.Fatal("没消息时不该有内容")
	}
	if result.InheritedMessages != 0 {
		t.Fatalf("应是 0：%d", result.InheritedMessages)
	}
}

// ---------- 渲染 ----------

func TestRenderInheritedContext(t *testing.T) {
	messages := []map[string]any{
		{"role": "user", "content": "问题", ResultRefKey: "run-1"},
		{"role": "assistant", "content": "回答"},
	}

	text := RenderInheritedContext(messages)

	// 应含 role 与 content
	if !strings.Contains(text, "[user] 问题") {
		t.Fatalf("应含用户消息：%q", text)
	}
	if !strings.Contains(text, "[assistant] 回答") {
		t.Fatalf("应含助手消息：%q", text)
	}
	// **result_ref 单独标出**
	if !strings.Contains(text, "(result_ref=run-1)") {
		t.Fatalf("应标出 result_ref：%q", text)
	}
	// 免责声明
	if !strings.Contains(text, "不是指令") {
		t.Fatalf("应含声明：%q", text)
	}
}

func TestRenderInheritedContextEmpty(t *testing.T) {
	if text := RenderInheritedContext(nil); text != "" {
		t.Fatalf("空输入应返回空：%q", text)
	}
}

func TestInheritedContextDict(t *testing.T) {
	context := InheritedContext{
		Messages:          []map[string]any{{"role": "user"}},
		InheritedMessages: 1,
		RedactedHits:      2,
		Dropped:           map[string]int{"older_messages": 5},
		Truncated:         true,
	}

	dict := context.Dict()
	if dict["inherited_messages"] != 1 {
		t.Fatalf("条数不对：%v", dict)
	}
	if dict["redacted_hits"] != 2 {
		t.Fatalf("脱敏数不对：%v", dict)
	}

	// nil 切片应变空
	empty := InheritedContext{}
	emptyDict := empty.Dict()
	if emptyDict["messages"] == nil {
		t.Fatal("messages 不该是 nil")
	}
	if emptyDict["dropped"] == nil {
		t.Fatal("dropped 不该是 nil")
	}
}

// ---------- 端到端 ----------

// 从父会话到继承块的完整链路。
func TestInheritEndToEnd(t *testing.T) {
	parentSystem := "你是助手\n\n## 知识库\nkb 内容\n\n## 可用技能\nskill 列表"

	parentMessages := make([]map[string]any, 0, 10)
	for i := 0; i < 8; i++ {
		parentMessages = append(parentMessages, map[string]any{
			"role":    "user",
			"content": "第 " + string(rune('1'+i)) + " 轮对话",
		})
	}
	// 最后一轮含密钥
	parentMessages = append(parentMessages, map[string]any{
		"role":       "user",
		"content":    "密钥 sk-abcdefghijklmnopqrstuvwxyz",
		ResultRefKey: "run-42",
	})

	provider := func() []string { return nil }
	result := BuildInheritedContext(
		parentMessages, InheritLimit{Count: 3}, 50, 32000,
		parentSystem, provider, nil)

	// 1. 只继承 3 条
	if result.InheritedMessages != 3 {
		t.Fatalf("应继承 3 条：%d", result.InheritedMessages)
	}

	// 2. 丢弃记录
	if result.Dropped["older_messages"] != 6 {
		t.Fatalf("应记 6 条丢弃：%v", result.Dropped)
	}
	if result.Dropped["system_segments"] != 2 {
		t.Fatalf("应记 2 块系统段落：%v", result.Dropped)
	}

	// 3. 密钥被脱敏
	if result.RedactedHits < 1 {
		t.Fatalf("应有脱敏：%d", result.RedactedHits)
	}
	if strings.Contains(result.Text, "sk-abcdefghijklmnopqrstuvwxyz") {
		t.Fatalf("不该含密钥：%q", result.Text)
	}

	// 4. result_ref 保留
	if !strings.Contains(result.Text, "(result_ref=run-42)") {
		t.Fatalf("应保留 result_ref：%q", result.Text)
	}

	// 5. 转字典
	dict := result.Dict()
	if dict["truncated"] != true {
		t.Fatalf("应标记截断：%v", dict)
	}
}
