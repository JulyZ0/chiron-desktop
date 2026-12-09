package agent

import (
	"strings"
	"testing"
)

func TestRuntimeConfigConstants(t *testing.T) {
	// 与 runtime_config.py:10-23 一致
	if SettingsChangedChannel != "chiron:settings:changed" {
		t.Fatalf("频道不对：%q", SettingsChangedChannel)
	}
	if AgentCategory != "agent" {
		t.Fatalf("分类不对：%q", AgentCategory)
	}
	if ConfigReconnectDelaySeconds != 5.0 {
		t.Fatalf("重连延迟应为 5.0，实际 %v", ConfigReconnectDelaySeconds)
	}

	// 两个审批选项
	if len(PlanApprovals) != 2 {
		t.Fatalf("应有 2 个审批选项：%v", PlanApprovals)
	}
	// 三个叙述选项
	if len(Narrations) != 3 {
		t.Fatalf("应有 3 个叙述选项：%v", Narrations)
	}

	// 取值范围
	if NoProgressThresholdMin != 0 || NoProgressThresholdMax != 100 {
		t.Fatalf("阈值范围不对：%d..%d", NoProgressThresholdMin, NoProgressThresholdMax)
	}
	if TokenWindowRatioMin != 0.5 || TokenWindowRatioMax != 100.0 {
		t.Fatalf("比例范围不对：%v..%v", TokenWindowRatioMin, TokenWindowRatioMax)
	}
	if InteractionWaitMin != 1.0 || InteractionWaitMax != 86400.0 {
		t.Fatalf("等待范围不对：%v..%v", InteractionWaitMin, InteractionWaitMax)
	}
}

func TestDefaultAgentSettings(t *testing.T) {
	// 与 state() 的 getattr 默认值一致
	defaults := DefaultAgentSettings()

	if defaults.PlanApproval != PlanApprovalNever {
		t.Fatalf("审批默认应是 never：%q", defaults.PlanApproval)
	}
	if defaults.InteractionWait != 240.0 {
		t.Fatalf("等待默认应是 240：%v", defaults.InteractionWait)
	}
	if defaults.Narration != NarrationOff {
		t.Fatalf("叙述默认应是 off：%q", defaults.Narration)
	}
	if defaults.NoProgressNotice != true {
		t.Fatal("提示默认应是 true")
	}
	if defaults.NoProgressThreshold != 3 {
		t.Fatalf("阈值默认应是 3：%d", defaults.NoProgressThreshold)
	}
	if defaults.TokenWindowRatio != 8.0 {
		t.Fatalf("比例默认应是 8.0：%v", defaults.TokenWindowRatio)
	}
}

// ---------- 强制转换 ----------

func TestCoerceChoice(t *testing.T) {
	allowed := []string{"a", "b"}

	// 正常
	if got, ok := coerceChoice("a", allowed); !ok || got != "a" {
		t.Fatalf("应接受 a：%q %v", got, ok)
	}

	// **大小写不敏感**
	if got, ok := coerceChoice("A", allowed); !ok || got != "a" {
		t.Fatalf("应接受大写：%q %v", got, ok)
	}

	// 去空白
	if got, ok := coerceChoice("  b  ", allowed); !ok || got != "b" {
		t.Fatalf("应去空白：%q %v", got, ok)
	}

	// 非法
	for _, raw := range []any{"c", "", nil, 42} {
		if _, ok := coerceChoice(raw, allowed); ok {
			t.Errorf("%v 不该被接受", raw)
		}
	}
}

func TestCoerceBool(t *testing.T) {
	trues := []any{true, 1, int64(5), 1.5, "true", "TRUE", "1", "yes", "on", " True "}
	for _, raw := range trues {
		got, ok := coerceBool(raw)
		if !ok || !got {
			t.Errorf("%v 应转 true：%v %v", raw, got, ok)
		}
	}

	falses := []any{false, 0, int64(0), 0.0, "false", "FALSE", "0", "no", "off"}
	for _, raw := range falses {
		got, ok := coerceBool(raw)
		if !ok || got {
			t.Errorf("%v 应转 false：%v %v", raw, got, ok)
		}
	}

	// 无法判断
	for _, raw := range []any{"maybe", "", nil, []any{1}} {
		if _, ok := coerceBool(raw); ok {
			t.Errorf("%v 不该被接受", raw)
		}
	}
}

// **bool 不算数字**。
func TestCoerceInt(t *testing.T) {
	// 正常
	if got, ok := coerceInt(5, 0, 10); !ok || got != 5 {
		t.Fatalf("应接受 5：%d %v", got, ok)
	}

	// 字符串
	if got, ok := coerceInt("7", 0, 10); !ok || got != 7 {
		t.Fatalf("应接受字符串：%d %v", got, ok)
	}

	// 越界
	if _, ok := coerceInt(11, 0, 10); ok {
		t.Fatal("越界应失败")
	}
	if _, ok := coerceInt(-1, 0, 10); ok {
		t.Fatal("负数应失败")
	}

	// **bool 被排除**
	if _, ok := coerceInt(true, 0, 10); ok {
		t.Fatal("bool 不该被接受")
	}

	// 非法字符串
	if _, ok := coerceInt("abc", 0, 10); ok {
		t.Fatal("非法字符串应失败")
	}

	// 浮点形态的字符串
	if got, ok := coerceInt("5.0", 0, 10); !ok || got != 5 {
		t.Fatalf("应接受 5.0：%d %v", got, ok)
	}
}

func TestCoerceFloat(t *testing.T) {
	// 正常
	if got, ok := coerceFloat(5.5, 0, 10); !ok || got != 5.5 {
		t.Fatalf("应接受 5.5：%v %v", got, ok)
	}

	// 字符串
	if got, ok := coerceFloat("7.5", 0, 10); !ok || got != 7.5 {
		t.Fatalf("应接受字符串：%v %v", got, ok)
	}

	// 整数也能转
	if got, ok := coerceFloat(5, 0, 10); !ok || got != 5.0 {
		t.Fatalf("应接受整数：%v %v", got, ok)
	}

	// 越界
	if _, ok := coerceFloat(11.0, 0, 10); ok {
		t.Fatal("越界应失败")
	}

	// **bool 被排除**
	if _, ok := coerceFloat(true, 0, 10); ok {
		t.Fatal("bool 不该被接受")
	}
}

// ---------- 配置应用 ----------

// makeStore 返回一个带熟悉默认值的存储。
func makeStore() *MemorySettingsStore {
	return NewMemorySettingsStore(DefaultAgentSettings())
}

func TestApplyAgentConfig(t *testing.T) {
	store := makeStore()

	result := ApplyAgentConfig(map[string]any{
		ConfigKeyPlanApproval: "always",
		ConfigKeyNarration:    "brief",
	}, store)

	if !result.Changed {
		t.Fatal("应有改动")
	}
	if len(result.Applied) != 2 {
		t.Fatalf("应应用 2 个：%v", result.Applied)
	}
	if len(result.Rejected) != 0 {
		t.Fatalf("不该有拒绝：%v", result.Rejected)
	}

	current := store.Get()
	if current.PlanApproval != PlanApprovalAlways {
		t.Fatalf("审批不对：%q", current.PlanApproval)
	}
	if current.Narration != NarrationBrief {
		t.Fatalf("叙述不对：%q", current.Narration)
	}
}

// 空配置不做任何事。
func TestApplyAgentConfigEmpty(t *testing.T) {
	store := makeStore()

	for _, config := range []map[string]any{nil, {}} {
		result := ApplyAgentConfig(config, store)
		if result.Changed {
			t.Errorf("%v 不该有改动", config)
		}
	}

	// nil store
	result := ApplyAgentConfig(map[string]any{ConfigKeyNarration: "brief"}, nil)
	if result.Changed {
		t.Fatal("nil store 不该有改动")
	}
}

// **键不在 config 里 → 跳过（不是拒绝）**。
func TestApplyAgentConfigMissingKeys(t *testing.T) {
	store := makeStore()

	result := ApplyAgentConfig(map[string]any{
		ConfigKeyNarration: "detailed",
	}, store)

	if len(result.Rejected) != 0 {
		t.Fatalf("缺失的键不该被拒绝：%v", result.Rejected)
	}
	if len(result.Applied) != 1 {
		t.Fatalf("应只应用 1 个：%v", result.Applied)
	}
}

// **值为 nil → 跳过（不是拒绝）**。
//
// 「显式传了 null」与「传了非法值」是两回事。
func TestApplyAgentConfigNilValues(t *testing.T) {
	store := makeStore()

	result := ApplyAgentConfig(map[string]any{
		ConfigKeyPlanApproval: nil,
		ConfigKeyNarration:    nil,
	}, store)

	if len(result.Rejected) != 0 {
		t.Fatalf("nil 值不该被拒绝：%v", result.Rejected)
	}
	if len(result.Applied) != 0 {
		t.Fatalf("nil 值不该被应用：%v", result.Applied)
	}
	if result.Changed {
		t.Fatal("不该有改动")
	}
}

// **值非法 → 拒绝并保持当前值**。
func TestApplyAgentConfigRejected(t *testing.T) {
	store := NewMemorySettingsStore(TODO_AgentSettings())

	// 先把叙述设成 detailed
	ApplyAgentConfig(map[string]any{ConfigKeyNarration: "detailed"}, store)

	// 再传一个非法值
	result := ApplyAgentConfig(map[string]any{
		ConfigKeyNarration:           "invalid",
		ConfigKeyNoProgressThreshold: float64(500), // 超上限
	}, store)

	if len(result.Rejected) != 2 {
		t.Fatalf("应拒绝 2 个：%v", result.Rejected)
	}
	if result.Changed {
		t.Fatal("全拒绝时不该有改动")
	}

	// **当前值保持不变**
	current := store.Get()
	if current.Narration != NarrationDetailed {
		t.Fatalf("非法值不该覆盖当前值：%q", current.Narration)
	}
}

// TODO_AgentSettings 返回一个非默认值的初始配置（便于观察覆盖）。
func TODO_AgentSettings() AgentSettings {
	settings := DefaultAgentSettings()
	settings.Narration = NarrationOff
	settings.NoProgressThreshold = 5
	return settings
}

// 部分成功：合法应用，非法拒绝。
func TestApplyAgentConfigPartial(t *testing.T) {
	store := makeStore()

	result := ApplyAgentConfig(map[string]any{
		ConfigKeyNarration:           "detailed",  // 合法
		ConfigKeyNoProgressThreshold: float64(-5), // 越界
		ConfigKeyTokenWindowRatio:    2.5,         // 合法
	}, store)

	if len(result.Applied) != 2 {
		t.Fatalf("应应用 2 个：%v", result.Applied)
	}
	if len(result.Rejected) != 1 {
		t.Fatalf("应拒绝 1 个：%v", result.Rejected)
	}
	if !result.Changed {
		t.Fatal("应有改动")
	}

	current := store.Get()
	if current.Narration != NarrationDetailed {
		t.Fatalf("叙述应改动：%q", current.Narration)
	}
	if current.TokenWindowRatio != 2.5 {
		t.Fatalf("比例应改动：%v", current.TokenWindowRatio)
	}
	// 被拒绝的保持默认
	if current.NoProgressThreshold != 3 {
		t.Fatalf("被拒绝的应保持默认：%d", current.NoProgressThreshold)
	}
}

// 边界值。
func TestApplyAgentConfigBoundaries(t *testing.T) {
	store := makeStore()

	// 阈值恰好 0 与 100
	result := ApplyAgentConfig(map[string]any{
		ConfigKeyNoProgressThreshold: float64(0),
	}, store)
	if !result.Changed {
		t.Fatal("0 应被接受")
	}

	result = ApplyAgentConfig(map[string]any{
		ConfigKeyNoProgressThreshold: float64(100),
	}, store)
	if !result.Changed {
		t.Fatal("100 应被接受")
	}

	// 比例恰好 0.5 与 100.0
	result = ApplyAgentConfig(map[string]any{
		ConfigKeyTokenWindowRatio: 0.5,
	}, store)
	if !result.Changed {
		t.Fatal("0.5 应被接受")
	}

	result = ApplyAgentConfig(map[string]any{
		ConfigKeyTokenWindowRatio: 100.0,
	}, store)
	if !result.Changed {
		t.Fatal("100.0 应被接受")
	}

	// 等待恰好 1.0 与 86400.0
	result = ApplyAgentConfig(map[string]any{
		ConfigKeyInteractionWait: 1.0,
	}, store)
	if !result.Changed {
		t.Fatal("1.0 应被接受")
	}

	result = ApplyAgentConfig(map[string]any{
		ConfigKeyInteractionWait: 86400.0,
	}, store)
	if !result.Changed {
		t.Fatal("86400.0 应被接受")
	}
}

// 布尔字段的多种输入形态。
func TestApplyAgentConfigBoolField(t *testing.T) {
	store := makeStore()

	// 字符串形态
	result := ApplyAgentConfig(map[string]any{
		ConfigKeyNoProgressNotice: "false",
	}, store)
	if !result.Changed {
		t.Fatal("字符串 false 应被接受")
	}
	if store.Get().NoProgressNotice {
		t.Fatal("应改成 false")
	}

	// 数字形态
	result = ApplyAgentConfig(map[string]any{
		ConfigKeyNoProgressNotice: float64(1),
	}, store)
	if !result.Changed {
		t.Fatal("数字 1 应被接受")
	}
	if !store.Get().NoProgressNotice {
		t.Fatal("应改成 true")
	}
}

// ---------- 状态读取 ----------

func TestCurrentAgentState(t *testing.T) {
	store := makeStore()
	current := CurrentAgentState(store)

	// 六个字段
	if len(current) != 6 {
		t.Fatalf("应有 6 个字段：%d", len(current))
	}
	if current[ConfigKeyPlanApproval] != PlanApprovalNever {
		t.Fatalf("审批不对：%v", current[ConfigKeyPlanApproval])
	}
	if current[ConfigKeyInteractionWait] != 240.0 {
		t.Fatalf("等待不对：%v", current[ConfigKeyInteractionWait])
	}

	// nil store 用默认值
	fallback := CurrentAgentState(nil)
	if len(fallback) != 6 {
		t.Fatalf("nil store 也应有 6 个字段：%d", len(fallback))
	}
}

func TestPlanApprovalRequired(t *testing.T) {
	store := makeStore()

	if PlanApprovalRequired(store) {
		t.Fatal("默认不需要审批")
	}

	ApplyAgentConfig(map[string]any{ConfigKeyPlanApproval: PlanApprovalAlways}, store)
	if !PlanApprovalRequired(store) {
		t.Fatal("应需要审批")
	}
}

func TestNoProgressNoticeEnabled(t *testing.T) {
	store := makeStore()

	if !NoProgressNoticeEnabled(store) {
		t.Fatal("默认应启用")
	}

	ApplyAgentConfig(map[string]any{ConfigKeyNoProgressNotice: false}, store)
	if NoProgressNoticeEnabled(store) {
		t.Fatal("应禁用")
	}
}

// **负值夹到 0**。
func TestNoProgressThresholdValue(t *testing.T) {
	settings := DefaultAgentSettings()
	settings.NoProgressThreshold = -5
	store := NewMemorySettingsStore(settings)

	if got := NoProgressThresholdValue(store); got != 0 {
		t.Fatalf("负值应夹到 0：%d", got)
	}
}

// **非正值回落 8.0**：0 或负数会让窗口计算除零。
func TestTokenWindowRatioValue(t *testing.T) {
	for _, ratio := range []float64{0, -1, -100} {
		settings := DefaultAgentSettings()
		settings.TokenWindowRatio = ratio
		store := NewMemorySettingsStore(settings)

		if got := TokenWindowRatioValue(store); got != 8.0 {
			t.Errorf("比例 %v 应回落 8.0，实际 %v", ratio, got)
		}
	}

	// 正常值保留
	settings := DefaultAgentSettings()
	settings.TokenWindowRatio = 2.5
	store := NewMemorySettingsStore(settings)
	if got := TokenWindowRatioValue(store); got != 2.5 {
		t.Fatalf("正常值应保留：%v", got)
	}
}

// ---------- 叙述渲染 ----------

// **off 时返回空串**（不是空标题）。
func TestRenderNarrationSuffix(t *testing.T) {
	store := makeStore()

	// off
	if got := RenderNarrationSuffix(store); got != "" {
		t.Fatalf("off 应返回空：%q", got)
	}

	// brief
	store.Set(AgentSettings{Narration: NarrationBrief})
	got := RenderNarrationSuffix(store)
	if !strings.HasPrefix(got, NarrationSuffixHeading) {
		t.Fatalf("应有标题：%q", got)
	}
	if !strings.Contains(got, "one short sentence") {
		t.Fatalf("应含简短指令：%q", got)
	}

	// detailed
	store.Set(AgentSettings{Narration: NarrationDetailed})
	got = RenderNarrationSuffix(store)
	if !strings.Contains(got, "why it is the right next step") {
		t.Fatalf("应含详细指令：%q", got)
	}
	if !strings.Contains(got, "verified versus still assumed") {
		t.Fatalf("应含验证状态：%q", got)
	}

	// 未知风格
	store.Set(AgentSettings{Narration: "bogus"})
	if got := RenderNarrationSuffix(store); got != "" {
		t.Fatalf("未知风格应返回空：%q", got)
	}
}

func TestNarrationInstructionsCoverage(t *testing.T) {
	// off 没有指令正文
	if _, exists := narrationInstructions[NarrationOff]; exists {
		t.Fatal("off 不该有指令正文")
	}
	// brief 与 detailed 都有
	if _, exists := narrationInstructions[NarrationBrief]; !exists {
		t.Fatal("brief 应有指令")
	}
	if _, exists := narrationInstructions[NarrationDetailed]; !exists {
		t.Fatal("detailed 应有指令")
	}
}

// ---------- 广播解析 ----------

func TestParseConfigBroadcast(t *testing.T) {
	// 正常
	raw := []byte(`{"category":"agent","config":{"narration":"brief"}}`)
	payload, ok := ParseConfigBroadcast(raw)

	if !ok {
		t.Fatal("应能解析")
	}
	if payload.Category != AgentCategory {
		t.Fatalf("分类不对：%q", payload.Category)
	}
	if payload.Config[ConfigKeyNarration] != "brief" {
		t.Fatalf("配置不对：%v", payload.Config)
	}
}

// **其他分类要被忽略**。
func TestParseConfigBroadcastOtherCategory(t *testing.T) {
	for _, category := range []string{"other", "", "AGENT"} {
		raw := []byte(`{"category":"` + category + `","config":{}}`)
		if _, ok := ParseConfigBroadcast(raw); ok {
			t.Errorf("分类 %q 不该被接受", category)
		}
	}
}

func TestParseConfigBroadcastInvalid(t *testing.T) {
	invalid := [][]byte{
		[]byte(`not json`),
		[]byte(`{}`),      // 缺 category
		[]byte(`[1,2,3]`), // 不是对象
		nil,
	}

	for _, raw := range invalid {
		if _, ok := ParseConfigBroadcast(raw); ok {
			t.Errorf("%q 不该被解析", raw)
		}
	}
}

// 缺 config 时返回 nil config 但分类正确。
func TestParseConfigBroadcastNoConfig(t *testing.T) {
	raw := []byte(`{"category":"agent"}`)
	payload, ok := ParseConfigBroadcast(raw)

	if !ok {
		t.Fatal("应能解析")
	}
	if payload.Config != nil {
		t.Fatalf("config 应是 nil：%v", payload.Config)
	}
}

// ---------- data 包裹 ----------

// **两种形态都要认**。
func TestUnwrapConfigData(t *testing.T) {
	// 有 data
	payload := map[string]any{"data": map[string]any{"a": 1}}
	unwrapped := UnwrapConfigData(payload)
	if unwrapped["a"] != 1 {
		t.Fatalf("应剥 data：%v", unwrapped)
	}

	// 无 data
	payload = map[string]any{"b": 2}
	unwrapped = UnwrapConfigData(payload)
	if unwrapped["b"] != 2 {
		t.Fatalf("应直接用：%v", unwrapped)
	}

	// nil
	if got := UnwrapConfigData(nil); got != nil {
		t.Fatalf("nil 应返回 nil：%v", got)
	}
}

// ---------- 退避 ----------

func TestCatchUpDelay(t *testing.T) {
	// 初始
	if got := CatchUpDelay(0); got != ConfigCatchUpInitialDelay {
		t.Fatalf("初始延迟应为 %v，实际 %v", ConfigCatchUpInitialDelay, got)
	}

	// 乘 1.5
	if got := CatchUpDelay(1.0); got != 1.5 {
		t.Fatalf("应乘 1.5：%v", got)
	}
	if got := CatchUpDelay(1.5); got != 2.25 {
		t.Fatalf("应是 2.25：%v", got)
	}

	// **上限 15.0**
	if got := CatchUpDelay(20.0); got != ConfigCatchUpMaxDelay {
		t.Fatalf("应夹到上限：%v", got)
	}
	if got := CatchUpDelay(10.0); got != 15.0 {
		t.Fatalf("10 * 1.5 = 15 应恰好：%v", got)
	}
}

func TestConfigEndpoint(t *testing.T) {
	if got := ConfigEndpoint("http://host:8080/"); got != "http://host:8080/v1/internal/agent-config" {
		t.Fatalf("路径不对：%q", got)
	}
}

func TestDescribeConfigResult(t *testing.T) {
	// 有改动
	result := ApplyConfigResult{Applied: []string{"narration"}, Changed: true}
	desc := DescribeConfigResult(result)
	if !strings.Contains(desc, "applied") {
		t.Fatalf("应含 applied：%q", desc)
	}

	// 无改动无拒绝
	result = ApplyConfigResult{}
	desc = DescribeConfigResult(result)
	if !strings.Contains(desc, "no change") {
		t.Fatalf("应说明无改动：%q", desc)
	}

	// 无改动有拒绝
	result = ApplyConfigResult{Rejected: []string{"narration"}}
	desc = DescribeConfigResult(result)
	if !strings.Contains(desc, "rejected") {
		t.Fatalf("应含 rejected：%q", desc)
	}
}

func TestApplyConfigResultDict(t *testing.T) {
	result := ApplyConfigResult{
		Applied:  []string{"a"},
		Rejected: []string{"b"},
		Changed:  true,
	}

	dict := result.Dict()
	if dict["changed"] != true {
		t.Fatalf("changed 不对：%v", dict)
	}

	// nil 切片应变空数组
	empty := ApplyConfigResult{}
	emptyDict := empty.Dict()
	if emptyDict["applied"] == nil {
		t.Fatal("applied 不该是 nil")
	}
	if emptyDict["rejected"] == nil {
		t.Fatal("rejected 不该是 nil")
	}
}

// ---------- 端到端 ----------

// 完整链路：广播 → 解析 → 应用 → 读取。
func TestRuntimeConfigEndToEnd(t *testing.T) {
	store := makeStore()

	// 1. 模拟广播
	raw := []byte(`{"category":"agent","config":{"narration":"detailed","plan_approval":"always"}}`)

	payload, ok := ParseConfigBroadcast(raw)
	if !ok {
		t.Fatal("应能解析广播")
	}

	// 2. 应用
	result := ApplyAgentConfig(payload.Config, store)
	if !result.Changed {
		t.Fatal("应有改动")
	}

	// 3. 读取生效的值
	if !PlanApprovalRequired(store) {
		t.Fatal("应需要审批")
	}

	suffix := RenderNarrationSuffix(store)
	if !strings.Contains(suffix, "verified versus still assumed") {
		t.Fatalf("叙述后缀应是 detailed：%q", suffix)
	}

	// 4. 状态反映新值
	state := CurrentAgentState(store)
	if state[ConfigKeyPlanApproval] != PlanApprovalAlways {
		t.Fatalf("状态不对：%v", state)
	}
}

// 非法配置不破坏已生效的设置。
func TestRuntimeConfigRejectionKeepsState(t *testing.T) {
	store := makeStore()

	// 先设一个有效值
	ApplyAgentConfig(map[string]any{ConfigKeyTokenWindowRatio: 2.0}, store)

	// 再来一批全非法的
	result := ApplyAgentConfig(map[string]any{
		ConfigKeyTokenWindowRatio:    1000.0,  // 超上限
		ConfigKeyNoProgressThreshold: "abc",   // 非数字
		ConfigKeyPlanApproval:        "maybe", // 非法选项
	}, store)

	if len(result.Rejected) != 3 {
		t.Fatalf("应拒绝 3 个：%v", result.Rejected)
	}

	// 之前的值仍然有效
	if TokenWindowRatioValue(store) != 2.0 {
		t.Fatalf("有效值不该被抹掉：%v", TokenWindowRatioValue(store))
	}
	if PlanApprovalRequired(store) {
		t.Fatal("审批不该被改成 always")
	}
}
