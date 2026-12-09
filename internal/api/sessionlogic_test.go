package api

import (
	"strings"
	"testing"
)

// ---------- 归属键 ----------

// **租户转字符串**。
func TestSessionOwnerKeyOf(t *testing.T) {
	key := SessionOwnerKeyOf(7, "user-1", "sess-1")

	if key.TenantID != "7" {
		t.Fatalf("租户应字符串化：%q", key.TenantID)
	}
	if key.UserID != "user-1" || key.SessionID != "sess-1" {
		t.Fatalf("内容不对：%+v", key)
	}

	// 0 也字符串化
	if got := SessionOwnerKeyOf(0, "", ""); got.TenantID != "0" {
		t.Fatalf("0 应字符串化：%q", got.TenantID)
	}
}

// ---------- 错误载荷 ----------

// **四个基础字段**。
func TestSessionNotFoundPayload(t *testing.T) {
	payload := SessionNotFoundPayload("sess-1", "")

	if len(payload) != 4 {
		t.Fatalf("应有 4 个字段：%d (%v)", len(payload), payload)
	}
	if payload["success"] != false {
		t.Fatalf("success 应是 false：%v", payload["success"])
	}
	if payload["error_code"] != "not_found" {
		t.Fatalf("错误码不对：%v", payload["error_code"])
	}
	if payload["error"] != "Session not found" {
		t.Fatalf("消息不对：%v", payload["error"])
	}
	if payload["session_id"] != "sess-1" {
		t.Fatalf("会话 ID 不对：%v", payload["session_id"])
	}

	// **trace_id 非空才加**
	payload = SessionNotFoundPayload("s", "trace-abc")
	if payload["trace_id"] != "trace-abc" {
		t.Fatalf("应含 trace_id：%v", payload)
	}
	if len(payload) != 5 {
		t.Fatalf("应有 5 个字段：%d", len(payload))
	}
}

// **两个错误码必须不同**。
func TestSessionErrorCodesDistinct(t *testing.T) {
	notFound := SessionNotFoundPayload("s", "")
	unavailable := SessionUnavailablePayload("s", "")

	if notFound["error_code"] == unavailable["error_code"] {
		t.Fatal("错误码不该相同")
	}
	if notFound["error"] == unavailable["error"] {
		t.Fatal("消息不该相同")
	}

	if unavailable["error_code"] != "session_unavailable" {
		t.Fatalf("不可用错误码不对：%v", unavailable["error_code"])
	}
	if unavailable["error"] != "Session unavailable" {
		t.Fatalf("不可用消息不对：%v", unavailable["error"])
	}
}

// ---------- 归属判定 ----------

// **两处都用字符串比较**。
func TestSessionMatchesOwner(t *testing.T) {
	// 正常
	row := map[string]any{"tenant_id": 7, "user_id": "u1"}
	if !SessionMatchesOwner(row, 7, "u1") {
		t.Fatal("应匹配")
	}

	// **int64 也能匹配**
	row = map[string]any{"tenant_id": int64(7), "user_id": "u1"}
	if !SessionMatchesOwner(row, 7, "u1") {
		t.Fatal("int64 应能匹配")
	}

	// **字符串租户也能匹配**
	row = map[string]any{"tenant_id": "7", "user_id": "u1"}
	if !SessionMatchesOwner(row, 7, "u1") {
		t.Fatal("字符串租户应能匹配")
	}

	// **字节 user_id 也能匹配**
	row = map[string]any{"tenant_id": 7, "user_id": []byte("u1")}
	if !SessionMatchesOwner(row, 7, "u1") {
		t.Fatal("字节 user_id 应能匹配")
	}
}

// **不匹配的各种情形**。
func TestSessionMatchesOwnerMismatch(t *testing.T) {
	cases := []struct {
		row      map[string]any
		tenantID int64
		userID   string
	}{
		// 租户不同
		{map[string]any{"tenant_id": 8, "user_id": "u1"}, 7, "u1"},
		// 用户不同
		{map[string]any{"tenant_id": 7, "user_id": "u2"}, 7, "u1"},
		// 租户缺失
		{map[string]any{"user_id": "u1"}, 7, "u1"},
		// nil 行
		{nil, 7, "u1"},
	}

	for _, testCase := range cases {
		if SessionMatchesOwner(testCase.row, testCase.tenantID, testCase.userID) {
			t.Errorf("%v 不该匹配", testCase.row)
		}
	}
}

// **user_id 缺失与空串等价**。
func TestSessionMatchesOwnerEmptyUser(t *testing.T) {
	row := map[string]any{"tenant_id": 7}
	if !SessionMatchesOwner(row, 7, "") {
		t.Fatal("缺失应等价于空串")
	}

	row = map[string]any{"tenant_id": 7, "user_id": nil}
	if !SessionMatchesOwner(row, 7, "") {
		t.Fatal("nil 应等价于空串")
	}
}

// ---------- 时间转换 ----------

// **nil 用当前时刻**。
func TestSessionTimestamp(t *testing.T) {
	// nil → 当前时刻
	now := SessionTimestamp(nil)
	if now < 1577836800 { // 2020 之后
		t.Fatalf("应是当前时刻：%v", now)
	}

	// 数字
	if got := SessionTimestamp(1700000000); got != 1700000000 {
		t.Fatalf("整数不对：%v", got)
	}
	if got := SessionTimestamp(float64(1700000000.5)); got != 1700000000.5 {
		t.Fatalf("浮点不对：%v", got)
	}

	// 字符串
	if got := SessionTimestamp("1700000000"); got != 1700000000 {
		t.Fatalf("字符串不对：%v", got)
	}

	// **坏字符串 → 0**
	if got := SessionTimestamp("not a number"); got != 0 {
		t.Fatalf("应是 0：%v", got)
	}
}

// ---------- JSON 列解码 ----------

// **四支**。
func TestDecodeJSONColumn(t *testing.T) {
	// nil
	if got := DecodeJSONColumn(nil); got != nil {
		t.Fatalf("nil 应是 nil：%v", got)
	}

	// **已是对象 → 原样**
	dict := map[string]any{"a": 1}
	got := DecodeJSONColumn(dict)
	if decoded, ok := got.(map[string]any); !ok || decoded["a"] != 1 {
		t.Fatalf("对象应原样：%v", got)
	}

	// **已是列表 → 原样**
	list := []any{1, 2}
	if decoded, ok := DecodeJSONColumn(list).([]any); !ok || len(decoded) != 2 {
		t.Fatal("列表应原样")
	}

	// **JSON 文本 → 解析**
	// 注意：JSON 里的数字解成 `float64`，与 `int` 字面量不相等
	got = DecodeJSONColumn(`{"b":2}`)
	if decoded, ok := got.(map[string]any); !ok || decoded["b"] != float64(2) {
		t.Fatalf("应解析：%v", got)
	}

	// **字节 → 解析**
	got = DecodeJSONColumn([]byte(`[1,2,3]`))
	if decoded, ok := got.([]any); !ok || len(decoded) != 3 {
		t.Fatalf("应解析字节：%v", got)
	}

	// **坏 JSON → nil**
	for _, bad := range []any{"{broken", []byte("{broken"), ""} {
		if got := DecodeJSONColumn(bad); got != nil {
			t.Errorf("%v 应返回 nil：%v", bad, got)
		}
	}

	// 其他类型
	for _, other := range []any{42, 3.14, true} {
		if got := DecodeJSONColumn(other); got != nil {
			t.Errorf("%v 应返回 nil：%v", other, got)
		}
	}
}

// ---------- 字符串列表 ----------

// **三层过滤**。
func TestDecodeStringList(t *testing.T) {
	// 正常
	got := DecodeStringList(`["a","b"]`)
	if len(got) != 2 || got[0] != "a" {
		t.Fatalf("不对：%v", got)
	}

	// **非数组 → 空**
	for _, value := range []any{`{"a":1}`, `"text"`, `42`, nil} {
		if got := DecodeStringList(value); len(got) != 0 {
			t.Errorf("%v 应是空：%v", value, got)
		}
	}

	// **非字符串元素跳过**
	got = DecodeStringList(`["a",1,null,"b"]`)
	if len(got) != 2 {
		t.Fatalf("应跳过非字符串：%v", got)
	}

	// **strip 后为空的跳过**
	got = DecodeStringList(`["a","   ","\t\n","b"]`)
	if len(got) != 2 {
		t.Fatalf("应跳过空白：%v", got)
	}

	// **元素去空白**
	got = DecodeStringList(`["  a  "]`)
	if len(got) != 1 || got[0] != "a" {
		t.Fatalf("应去空白：%v", got)
	}
}

// ---------- 智能体载荷 ----------

// **八处条件字段**。
func TestAgentPayloadFromRow(t *testing.T) {
	row := map[string]any{
		"name":          "  my-agent  ",
		"system_prompt": "be helpful",
		"max_turns":     5,
		"llm_config":    `{"model":"gpt-4"}`,
		"tools":         `[{"name":"read"},{"name":"write"}]`,
		"kb_id":         "kb-1",
		"skills":        `["skill1"]`,
		"plugins":       `["plugin1"]`,
	}

	payload := AgentPayloadFromRow(row)

	// **八项全有**
	if len(payload) != 8 {
		t.Fatalf("应有 8 项：%d (%v)", len(payload), payload)
	}
	// **name 已 strip**
	if payload["name"] != "my-agent" {
		t.Fatalf("name 应去空白：%v", payload["name"])
	}
	if payload["max_turns"] != 5 {
		t.Fatalf("max_turns 不对：%v", payload["max_turns"])
	}
	if payload["model"] != "gpt-4" {
		t.Fatalf("model 不对：%v", payload["model"])
	}
}

// **空行 → 空载荷**。
func TestAgentPayloadFromRowEmpty(t *testing.T) {
	payload := AgentPayloadFromRow(map[string]any{})

	if len(payload) != 0 {
		t.Fatalf("应是空：%v", payload)
	}

	// nil 行
	if got := AgentPayloadFromRow(nil); len(got) != 0 {
		t.Fatalf("nil 应是空：%v", got)
	}
}

// **空白字段被剔除**。
func TestAgentPayloadFromRowBlankFields(t *testing.T) {
	payload := AgentPayloadFromRow(map[string]any{
		"name":          "   ",
		"system_prompt": "\t\n",
		"kb_id":         "  ",
		"skills":        `["  ",""]`,
		"plugins":       `[]`,
		"tools":         `[1,2]`, // 没有对象
	})

	if len(payload) != 0 {
		t.Fatalf("空白字段应剔除：%v", payload)
	}
}

// **`max_turns` 的布尔陷阱**。
func TestAgentPayloadFromRowMaxTurnsBool(t *testing.T) {
	// **布尔被拒绝**
	payload := AgentPayloadFromRow(map[string]any{"max_turns": true})
	if _, exists := payload["max_turns"]; exists {
		t.Fatalf("布尔不该被接受：%v", payload)
	}

	// **0 与负数被拒绝**
	for _, value := range []any{0, -1, -100} {
		payload = AgentPayloadFromRow(map[string]any{"max_turns": value})
		if _, exists := payload["max_turns"]; exists {
			t.Errorf("%v 不该被接受", value)
		}
	}

	// **正浮点被接受**
	payload = AgentPayloadFromRow(map[string]any{"max_turns": float64(7)})
	if payload["max_turns"] != 7 {
		t.Fatalf("正浮点应被接受：%v", payload["max_turns"])
	}

	// **非整数浮点被拒绝**
	payload = AgentPayloadFromRow(map[string]any{"max_turns": 7.5})
	if _, exists := payload["max_turns"]; exists {
		t.Fatalf("非整数不该被接受：%v", payload)
	}
}

// **tools 只保留对象**。
func TestAgentPayloadFromRowTools(t *testing.T) {
	payload := AgentPayloadFromRow(map[string]any{
		"tools": `[{"name":"a"},1,"text",null,{"name":"b"}]`,
	})

	tools, ok := payload["tools"].([]any)
	if !ok {
		t.Fatalf("应有 tools：%v", payload)
	}
	if len(tools) != 2 {
		t.Fatalf("应只保留 2 个对象：%d", len(tools))
	}
}

// **model 从 llm_config 里取**。
func TestAgentPayloadFromRowModel(t *testing.T) {
	// model 非空
	payload := AgentPayloadFromRow(map[string]any{
		"llm_config": map[string]any{"model": "claude"},
	})
	if payload["model"] != "claude" {
		t.Fatalf("model 不对：%v", payload["model"])
	}

	// **model 为空 → 不写**
	payload = AgentPayloadFromRow(map[string]any{
		"llm_config": map[string]any{"model": ""},
	})
	if _, exists := payload["model"]; exists {
		t.Fatalf("不该有 model：%v", payload)
	}

	// **llm_config 不是对象 → 不写**
	payload = AgentPayloadFromRow(map[string]any{"llm_config": "text"})
	if _, exists := payload["model"]; exists {
		t.Fatalf("不该有 model：%v", payload)
	}
}

// ---------- 绑定应用 ----------

// **只在空的时候填**。
func TestApplyAgentBindingsFromPayload(t *testing.T) {
	context := map[string]any{}
	payload := map[string]any{
		"kb_id":   "kb-from-agent",
		"skills":  []any{"skill-a"},
		"plugins": []any{"plugin-a"},
	}

	ApplyAgentBindingsFromPayload(context, payload)

	if context["kb_id"] != "kb-from-agent" {
		t.Fatalf("kb_id 应填：%v", context["kb_id"])
	}
	if context["skill_names"] == nil {
		t.Fatal("skill_names 应填")
	}
	if context["plugin_names"] == nil {
		t.Fatal("plugin_names 应填")
	}
}

// **已有值不覆盖**。
func TestApplyAgentBindingsFromPayloadNoOverride(t *testing.T) {
	context := map[string]any{
		"kb_id":        "user-choice",
		"skill_names":  []string{"user-skill"},
		"plugin_names": []string{"user-plugin"},
	}
	payload := map[string]any{
		"kb_id":   "agent-default",
		"skills":  []any{"agent-skill"},
		"plugins": []any{"agent-plugin"},
	}

	ApplyAgentBindingsFromPayload(context, payload)

	// **用户的选则优先**
	if context["kb_id"] != "user-choice" {
		t.Fatalf("不该覆盖 kb_id：%v", context["kb_id"])
	}
	if got := context["skill_names"].([]string); got[0] != "user-skill" {
		t.Fatalf("不该覆盖 skills：%v", got)
	}
	if got := context["plugin_names"].([]string); got[0] != "user-plugin" {
		t.Fatalf("不该覆盖 plugins：%v", got)
	}
}

// **空白 kb_id 视为空**。
func TestApplyAgentBindingsFromPayloadBlankKB(t *testing.T) {
	context := map[string]any{"kb_id": "   "}
	payload := map[string]any{"kb_id": "agent-kb"}

	ApplyAgentBindingsFromPayload(context, payload)

	if context["kb_id"] != "agent-kb" {
		t.Fatalf("空白应被视为空：%v", context["kb_id"])
	}
}

// **payload 缺字段时不填**。
func TestApplyAgentBindingsFromPayloadMissing(t *testing.T) {
	context := map[string]any{}
	ApplyAgentBindingsFromPayload(context, map[string]any{})

	if len(context) != 0 {
		t.Fatalf("不该填任何东西：%v", context)
	}
}

// **空列表不填**。
func TestApplyAgentBindingsFromPayloadEmptyLists(t *testing.T) {
	context := map[string]any{}
	payload := map[string]any{"skills": []any{}, "plugins": []string{}}

	ApplyAgentBindingsFromPayload(context, payload)

	if _, exists := context["skill_names"]; exists {
		t.Fatalf("空列表不该填：%v", context)
	}
	if _, exists := context["plugin_names"]; exists {
		t.Fatalf("空列表不该填：%v", context)
	}
}

// nil 安全。
func TestApplyAgentBindingsFromPayloadNil(t *testing.T) {
	// 都不该 panic
	ApplyAgentBindingsFromPayload(nil, map[string]any{"kb_id": "k"})
	ApplyAgentBindingsFromPayload(map[string]any{}, nil)
	ApplyAgentBindingsFromPayload(nil, nil)
}

// ---------- 描述 ----------

func TestDescribeSessionOwnerKey(t *testing.T) {
	desc := DescribeSessionOwnerKey(SessionOwnerKeyOf(7, "u1", "s1"))

	for _, expected := range []string{"tenant=7", "user=u1", "session=s1"} {
		if !strings.Contains(desc, expected) {
			t.Errorf("应含 %q：%q", expected, desc)
		}
	}
}

// **只报字段名不报值**。
func TestDescribeAgentPayload(t *testing.T) {
	// 空
	if got := DescribeAgentPayload(nil); !strings.Contains(got, "empty") {
		t.Fatalf("应说空：%q", got)
	}

	payload := map[string]any{
		"name":          "secret-agent-name",
		"system_prompt": "you are a secret prompt",
	}

	desc := DescribeAgentPayload(payload)

	// **含字段名**
	if !strings.Contains(desc, "name") || !strings.Contains(desc, "system_prompt") {
		t.Fatalf("应含字段名：%q", desc)
	}
	// **不含值**
	if strings.Contains(desc, "secret-agent-name") {
		t.Fatalf("不该含值：%q", desc)
	}
	if strings.Contains(desc, "secret prompt") {
		t.Fatalf("不该含值：%q", desc)
	}
}

// ---------- 端到端 ----------

// 一次会话归属校验的完整链。
func TestSessionOwnershipEndToEnd(t *testing.T) {
	// 1. **构造归属键**
	key := SessionOwnerKeyOf(7, "user-1", "sess-1")
	if key.TenantID != "7" {
		t.Fatal("租户应字符串化")
	}

	// 2. **从数据库行验证归属**
	row := map[string]any{"tenant_id": int64(7), "user_id": "user-1"}
	if !SessionMatchesOwner(row, 7, "user-1") {
		t.Fatal("应匹配")
	}

	// 3. **别人的行不匹配**
	other := map[string]any{"tenant_id": int64(7), "user_id": "user-2"}
	if SessionMatchesOwner(other, 7, "user-1") {
		t.Fatal("不该匹配")
	}

	// 4. **不匹配时用哪个错误码**
	// 会话 ID 存在但归属不同 → 按「不存在」处理（不泄露存在性）
	payload := SessionNotFoundPayload("sess-1", "trace-1")
	if payload["error_code"] != "not_found" {
		t.Fatalf("应用 not_found：%v", payload["error_code"])
	}
}

// 一次智能体载荷构造到绑定的完整链。
func TestAgentPayloadEndToEnd(t *testing.T) {
	// 1. **从行构造载荷**
	row := map[string]any{
		"name":       "coder",
		"kb_id":      "kb-default",
		"skills":     `["review","test"]`,
		"max_turns":  int64(10),
		"llm_config": `{"model":"gpt-4o"}`,
	}
	payload := AgentPayloadFromRow(row)

	if payload["max_turns"] != 10 {
		t.Fatalf("max_turns 不对：%v", payload["max_turns"])
	}
	if payload["model"] != "gpt-4o" {
		t.Fatalf("model 不对：%v", payload["model"])
	}

	// 2. **空 context → 全部绑定**
	context := map[string]any{}
	ApplyAgentBindingsFromPayload(context, payload)

	if context["kb_id"] != "kb-default" {
		t.Fatalf("kb_id 应绑定：%v", context["kb_id"])
	}

	// 3. **用户已选 → 不覆盖**
	userContext := map[string]any{
		"kb_id":       "kb-user",
		"skill_names": []string{"user-skill"},
	}
	ApplyAgentBindingsFromPayload(userContext, payload)

	if userContext["kb_id"] != "kb-user" {
		t.Fatalf("不该覆盖：%v", userContext["kb_id"])
	}

	// 4. 描述安全
	desc := DescribeAgentPayload(payload)
	if strings.Contains(desc, "gpt-4o") {
		t.Fatalf("描述不该含值：%q", desc)
	}
}
