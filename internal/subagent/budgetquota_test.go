package subagent

import (
	"strings"
	"testing"
)

// fakeEnv 构造一个可由测试控制的环境查询函数。
func fakeEnv(values map[string]string) func(string) string {
	return func(name string) string {
		return values[name]
	}
}

// ---------- 预算 ----------

func TestSubagentBudgetConstants(t *testing.T) {
	if SubagentDefaultMaxTokens != 200000 {
		t.Fatalf("默认 token 应为 200000，实际 %d", SubagentDefaultMaxTokens)
	}
	// **0 表示不限**
	if SubagentDefaultMaxSeconds != 0 {
		t.Fatalf("默认秒数应为 0，实际 %d", SubagentDefaultMaxSeconds)
	}
	if SubagentDefaultMaxCost != 0.0 {
		t.Fatalf("默认花费应为 0，实际 %v", SubagentDefaultMaxCost)
	}
	if SubagentBudgetEnvPrefix != "SUBAGENT" {
		t.Fatalf("前缀不对：%q", SubagentBudgetEnvPrefix)
	}
}

// 显式值优先。
func TestResolveTaskBudgetExplicit(t *testing.T) {
	budget := ResolveTaskBudget(500, 60, 1.5, fakeEnv(map[string]string{
		"SUBAGENT_MAX_TOKENS": "999999",
	}))

	if budget.MaxTokens != 500 {
		t.Fatalf("显式 token 应优先：%d", budget.MaxTokens)
	}
	if budget.MaxSeconds != 60 {
		t.Fatalf("显式秒数应优先：%d", budget.MaxSeconds)
	}
	if budget.MaxCost != 1.5 {
		t.Fatalf("显式花费应优先：%v", budget.MaxCost)
	}
}

// 未给时读环境变量。
func TestResolveTaskBudgetEnv(t *testing.T) {
	budget := ResolveTaskBudget(0, 0, 0, fakeEnv(map[string]string{
		"SUBAGENT_MAX_TOKENS":  "12345",
		"SUBAGENT_MAX_SECONDS": "90",
		"SUBAGENT_MAX_COST":    "2.5",
	}))

	if budget.MaxTokens != 12345 {
		t.Fatalf("应读环境 token：%d", budget.MaxTokens)
	}
	if budget.MaxSeconds != 90 {
		t.Fatalf("应读环境秒数：%d", budget.MaxSeconds)
	}
	if budget.MaxCost != 2.5 {
		t.Fatalf("应读环境花费：%v", budget.MaxCost)
	}
}

// 都没有时用默认值。
func TestResolveTaskBudgetDefault(t *testing.T) {
	budget := ResolveTaskBudget(0, 0, 0, fakeEnv(nil))

	if budget.MaxTokens != SubagentDefaultMaxTokens {
		t.Fatalf("应用默认 token：%d", budget.MaxTokens)
	}
	if budget.MaxSeconds != SubagentDefaultMaxSeconds {
		t.Fatalf("应用默认秒数：%d", budget.MaxSeconds)
	}
	// **步数默认 0（不限）**
	if budget.MaxSteps != 0 {
		t.Fatalf("步数应默认 0：%d", budget.MaxSteps)
	}
}

// 环境变量非法时回落默认。
func TestResolveTaskBudgetInvalidEnv(t *testing.T) {
	budget := ResolveTaskBudget(0, 0, 0, fakeEnv(map[string]string{
		"SUBAGENT_MAX_TOKENS":  "abc",
		"SUBAGENT_MAX_SECONDS": "",
		"SUBAGENT_MAX_COST":    "not-a-float",
	}))

	if budget.MaxTokens != SubagentDefaultMaxTokens {
		t.Fatalf("非法 token 应回落：%d", budget.MaxTokens)
	}
	if budget.MaxSeconds != SubagentDefaultMaxSeconds {
		t.Fatalf("空秒数应回落：%d", budget.MaxSeconds)
	}
	if budget.MaxCost != SubagentDefaultMaxCost {
		t.Fatalf("非法花费应回落：%v", budget.MaxCost)
	}
}

// **三个维度独立**：只限 token 时其他维度仍是默认。
func TestResolveTaskBudgetIndependent(t *testing.T) {
	budget := ResolveTaskBudget(1000, 0, 0, fakeEnv(nil))

	if budget.MaxTokens != 1000 {
		t.Fatalf("token 不对：%d", budget.MaxTokens)
	}
	// 其他走默认
	if budget.MaxSeconds != SubagentDefaultMaxSeconds {
		t.Fatalf("秒数应是默认：%d", budget.MaxSeconds)
	}
}

func TestTaskBudgetSpec(t *testing.T) {
	// 不限
	unlimited := TaskBudgetSpec{}
	if !unlimited.Unlimited() {
		t.Fatal("应是「不限」")
	}
	desc := DescribeTaskBudget(unlimited)
	if !strings.Contains(desc, "unlimited") {
		t.Fatalf("应说明不限：%q", desc)
	}

	// 有限
	budget := TaskBudgetSpec{MaxTokens: 1000, MaxSeconds: 60}
	if budget.Unlimited() {
		t.Fatal("不该是「不限」")
	}
	desc = DescribeTaskBudget(budget)
	if !strings.Contains(desc, "1000 tokens") {
		t.Fatalf("应含 token：%q", desc)
	}
	if !strings.Contains(desc, "60s") {
		t.Fatalf("应含秒数：%q", desc)
	}
}

func TestTaskBudgetSpecDict(t *testing.T) {
	budget := TaskBudgetSpec{MaxTokens: 100, MaxSeconds: 5, MaxCost: 1.0, MaxSteps: 3}
	dict := budget.Dict()

	if dict["max_tokens"] != 100 {
		t.Fatalf("token 不对：%v", dict)
	}
	if dict["max_steps"] != 3 {
		t.Fatalf("steps 不对：%v", dict)
	}
}

// ---------- 配额常量 ----------

func TestQuotaConstants(t *testing.T) {
	if QuotaDefaultSessionLimit != 8 {
		t.Fatalf("会话上限应为 8，实际 %d", QuotaDefaultSessionLimit)
	}
	if QuotaDefaultTenantLimit != 24 {
		t.Fatalf("租户上限应为 24，实际 %d", QuotaDefaultTenantLimit)
	}
	if QuotaDefaultGlobalLimit != 96 {
		t.Fatalf("全局上限应为 96，实际 %d", QuotaDefaultGlobalLimit)
	}
	if QuotaDefaultLeaseSeconds != 3600 {
		t.Fatalf("租约应为 3600，实际 %d", QuotaDefaultLeaseSeconds)
	}

	// **层级递增**
	if !(QuotaDefaultSessionLimit < QuotaDefaultTenantLimit &&
		QuotaDefaultTenantLimit < QuotaDefaultGlobalLimit) {
		t.Fatal("三层上限应递增")
	}
}

// **Lua 先清过期再判上限**。
func TestQuotaAcquireLua(t *testing.T) {
	script := QuotaAcquireLua

	// 清理必须在检查之前
	cleanIndex := strings.Index(script, "ZREMRANGEBYSCORE")
	checkIndex := strings.Index(script, "ZCARD")
	if cleanIndex < 0 || checkIndex < 0 {
		t.Fatal("应含清理与检查")
	}
	if cleanIndex > checkIndex {
		t.Fatalf("清理必须在检查之前：clean=%d check=%d", cleanIndex, checkIndex)
	}

	// **`lim[i] > 0`：0 表示不限**
	if !strings.Contains(script, "lim[i] > 0") {
		t.Fatal("0 应表示不限")
	}

	// 三层键
	if !strings.Contains(script, "'tenant', 'session', 'global'") {
		t.Fatalf("层名顺序不对：%q", script)
	}

	// 成功返回 ok
	if !strings.Contains(script, "return 'ok'") {
		t.Fatal("应返回 ok")
	}
}

func TestQuotaReleaseLua(t *testing.T) {
	script := QuotaReleaseLua

	// 三层都删
	if !strings.Contains(script, "1, 3") {
		t.Fatalf("应遍历三层：%q", script)
	}
	if !strings.Contains(script, "ZREM") {
		t.Fatalf("应删除成员：%q", script)
	}
}

// ---------- 配额上限 ----------

func TestQuotaLimits(t *testing.T) {
	// 默认
	tenant, session, global := QuotaLimits(fakeEnv(nil))

	if tenant != QuotaDefaultTenantLimit {
		t.Fatalf("租户应是默认：%d", tenant)
	}
	if session != QuotaDefaultSessionLimit {
		t.Fatalf("会话应是默认：%d", session)
	}
	if global != QuotaDefaultGlobalLimit {
		t.Fatalf("全局应是默认：%d", global)
	}
}

// 环境变量覆盖。
func TestQuotaLimitsEnv(t *testing.T) {
	tenant, session, global := QuotaLimits(fakeEnv(map[string]string{
		"SUBAGENT_QUOTA_PER_TENANT":  "5",
		"SUBAGENT_QUOTA_PER_SESSION": "2",
		"SUBAGENT_QUOTA_GLOBAL":      "10",
	}))

	if tenant != 5 || session != 2 || global != 10 {
		t.Fatalf("覆盖不对：%d/%d/%d", tenant, session, global)
	}
}

// **负值夹到 0，而 0 表示「这一层不限」**。
func TestQuotaLimitsNegative(t *testing.T) {
	tenant, session, global := QuotaLimits(fakeEnv(map[string]string{
		"SUBAGENT_QUOTA_PER_TENANT":  "-5",
		"SUBAGENT_QUOTA_PER_SESSION": "-1",
		"SUBAGENT_QUOTA_GLOBAL":      "-100",
	}))

	// **夹到 0 而不是报错或默认**
	if tenant != 0 {
		t.Fatalf("负值应夹到 0：%d", tenant)
	}
	if session != 0 {
		t.Fatalf("应夹到 0：%d", session)
	}
	if global != 0 {
		t.Fatalf("应夹到 0：%d", global)
	}
}

// 非法值回落默认。
func TestQuotaLimitsInvalid(t *testing.T) {
	tenant, session, global := QuotaLimits(fakeEnv(map[string]string{
		"SUBAGENT_QUOTA_PER_TENANT":  "abc",
		"SUBAGENT_QUOTA_PER_SESSION": "",
		"SUBAGENT_QUOTA_GLOBAL":      "1.5",
	}))

	if tenant != QuotaDefaultTenantLimit {
		t.Fatalf("非法应回落：%d", tenant)
	}
	if session != QuotaDefaultSessionLimit {
		t.Fatalf("空应回落：%d", session)
	}
	if global != QuotaDefaultGlobalLimit {
		t.Fatalf("小数应回落：%d", global)
	}
}

// **租约下限是 1 不是 0**。
func TestQuotaLeaseSeconds(t *testing.T) {
	// 默认
	if got := QuotaLeaseSeconds(fakeEnv(nil)); got != QuotaDefaultLeaseSeconds {
		t.Fatalf("应是默认：%d", got)
	}

	// **0 夹到 1**
	if got := QuotaLeaseSeconds(fakeEnv(map[string]string{
		"SUBAGENT_QUOTA_LEASE_SECONDS": "0",
	})); got != 1 {
		t.Fatalf("0 应夹到 1：%d", got)
	}

	// 负数夹到 1
	if got := QuotaLeaseSeconds(fakeEnv(map[string]string{
		"SUBAGENT_QUOTA_LEASE_SECONDS": "-100",
	})); got != 1 {
		t.Fatalf("负数应夹到 1：%d", got)
	}

	// 正常值
	if got := QuotaLeaseSeconds(fakeEnv(map[string]string{
		"SUBAGENT_QUOTA_LEASE_SECONDS": "120",
	})); got != 120 {
		t.Fatalf("应保留：%d", got)
	}
}

// ---------- 键与标识 ----------

func TestQuotaKeys(t *testing.T) {
	keys := QuotaKeys(5, "sess-1")

	if len(keys) != 3 {
		t.Fatalf("应有 3 个键：%v", keys)
	}
	if keys[0] != "subq:t:5" {
		t.Fatalf("租户键不对：%q", keys[0])
	}
	if keys[1] != "subq:s:sess-1" {
		t.Fatalf("会话键不对：%q", keys[1])
	}
	if keys[2] != "subq:g" {
		t.Fatalf("全局键不对：%q", keys[2])
	}
}

// **租户 0 也要给键**。
func TestQuotaKeysZeroTenant(t *testing.T) {
	keys := QuotaKeys(0, "sess")

	if keys[0] != "subq:t:0" {
		t.Fatalf("租户 0 应有键：%q", keys[0])
	}
}

func TestNewQuotaOwnerID(t *testing.T) {
	owner := NewQuotaOwnerID(func(n int) string {
		if n != 12 {
			t.Errorf("应请求 12 位：%d", n)
		}
		return "abcdef123456"
	})

	if owner != "sq_abcdef123456" {
		t.Fatalf("标识不对：%q", owner)
	}

	// nil 生成器不 panic
	if got := NewQuotaOwnerID(nil); !strings.HasPrefix(got, "sq_") {
		t.Fatalf("应有前缀：%q", got)
	}
}

// ---------- 拒绝载荷 ----------

// **三个要点**：retryable false、可操作建议、指明层与上限。
func TestBuildQuotaRejection(t *testing.T) {
	rejection := BuildQuotaRejection(QuotaLayerSession, 24, 8, 96)

	if rejection.Layer != QuotaLayerSession {
		t.Fatalf("层不对：%q", rejection.Layer)
	}
	// **应用该层的上限**
	if rejection.Limit != 8 {
		t.Fatalf("上限不对：%d", rejection.Limit)
	}
	// **不可重试**
	if rejection.Retryable {
		t.Fatal("retryable 应是 false")
	}
	// **应说明立即重试会被拒**
	if !strings.Contains(rejection.Error, "Retrying immediately") {
		t.Fatalf("应说明重试无效：%q", rejection.Error)
	}
	// **应给出替代方案**
	if !strings.Contains(rejection.Error, "Do the work yourself") {
		t.Fatalf("应给出替代：%q", rejection.Error)
	}
	// 应含范围与上限
	if !strings.Contains(rejection.Error, "this conversation") {
		t.Fatalf("应含范围：%q", rejection.Error)
	}
	if !strings.Contains(rejection.Error, "limit=8") {
		t.Fatalf("应含上限：%q", rejection.Error)
	}
}

// 三层各自的载荷。
func TestBuildQuotaRejectionLayers(t *testing.T) {
	cases := []struct {
		layer string
		limit int
		scope string
	}{
		{QuotaLayerTenant, 24, "this tenant"},
		{QuotaLayerSession, 8, "this conversation"},
		{QuotaLayerGlobal, 96, "this deployment"},
	}

	for _, c := range cases {
		rejection := BuildQuotaRejection(c.layer, 24, 8, 96)
		if rejection.Limit != c.limit {
			t.Errorf("%s 上限应是 %d：%d", c.layer, c.limit, rejection.Limit)
		}
		if rejection.Scope != c.scope {
			t.Errorf("%s 范围应是 %q：%q", c.layer, c.scope, rejection.Scope)
		}
	}
}

// 未知层用兜底。
func TestBuildQuotaRejectionUnknownLayer(t *testing.T) {
	rejection := BuildQuotaRejection("bogus", 24, 8, 96)

	if rejection.Limit != 0 {
		t.Fatalf("未知层上限应是 0：%d", rejection.Limit)
	}
	if rejection.Scope != "the system" {
		t.Fatalf("应用兜底范围：%q", rejection.Scope)
	}
}

func TestQuotaRejectionDict(t *testing.T) {
	rejection := BuildQuotaRejection(QuotaLayerGlobal, 24, 8, 96)
	dict := rejection.Dict()

	if dict["status"] != "rejected" {
		t.Fatalf("status 不对：%v", dict)
	}
	if dict["reason"] != "subagent_quota_exceeded" {
		t.Fatalf("reason 不对：%v", dict)
	}
	if dict["layer"] != QuotaLayerGlobal {
		t.Fatalf("layer 不对：%v", dict)
	}
	if dict["retryable"] != false {
		t.Fatalf("retryable 不对：%v", dict)
	}
}

func TestDescribeQuota(t *testing.T) {
	// 有限
	desc := DescribeQuota(24, 8, 96, 3600)
	if !strings.Contains(desc, "tenant=24") {
		t.Fatalf("应含租户：%q", desc)
	}
	if !strings.Contains(desc, "lease=3600s") {
		t.Fatalf("应含租约：%q", desc)
	}

	// **0 显示为 unlimited**
	desc = DescribeQuota(0, 0, 96, 3600)
	if !strings.Contains(desc, "tenant=unlimited") {
		t.Fatalf("0 应显示 unlimited：%q", desc)
	}
	if !strings.Contains(desc, "session=unlimited") {
		t.Fatalf("0 应显示 unlimited：%q", desc)
	}
}

// ---------- 端到端 ----------

// 预算解析的完整链路。
func TestBudgetEndToEnd(t *testing.T) {
	// 1. 调用方只给了 token
	budget := ResolveTaskBudget(50000, 0, 0, fakeEnv(map[string]string{
		"SUBAGENT_MAX_SECONDS": "300",
	}))

	// 2. token 用显式值
	if budget.MaxTokens != 50000 {
		t.Fatalf("token 不对：%d", budget.MaxTokens)
	}
	// 3. 秒数读环境
	if budget.MaxSeconds != 300 {
		t.Fatalf("秒数不对：%d", budget.MaxSeconds)
	}
	// 4. 花费用默认（不限）
	if budget.MaxCost != 0.0 {
		t.Fatalf("花费应是 0：%v", budget.MaxCost)
	}

	// 5. 描述
	desc := DescribeTaskBudget(budget)
	if !strings.Contains(desc, "50000 tokens") {
		t.Fatalf("描述不对：%q", desc)
	}
	// **0 的维度不出现在描述里**
	if strings.Contains(desc, "cost") {
		t.Fatalf("不该含 0 花费：%q", desc)
	}
}

// 配额获取的三层判定链路。
func TestQuotaEndToEnd(t *testing.T) {
	// 1. 解析配置
	tenant, session, global := QuotaLimits(fakeEnv(nil))
	lease := QuotaLeaseSeconds(fakeEnv(nil))

	if lease != QuotaDefaultLeaseSeconds {
		t.Fatalf("租约不对：%d", lease)
	}

	// 2. 键
	keys := QuotaKeys(7, "sess-x")
	if len(keys) != 3 {
		t.Fatalf("键数不对：%d", len(keys))
	}

	// 3. 模拟各层拒绝
	for _, layer := range []string{QuotaLayerTenant, QuotaLayerSession, QuotaLayerGlobal} {
		rejection := BuildQuotaRejection(layer, tenant, session, global)

		// 不可重试
		if rejection.Retryable {
			t.Errorf("%s 应不可重试", layer)
		}
		// 上限对应该层
		expected := QuotaLimitOf(layer, tenant, session, global)
		if rejection.Limit != expected {
			t.Errorf("%s 上限不对：%d vs %d", layer, rejection.Limit, expected)
		}
		// 有可操作建议
		if !strings.Contains(rejection.Error, "Do the work yourself") {
			t.Errorf("%s 缺替代方案", layer)
		}
	}

	// 4. 持有者标识
	owner := NewQuotaOwnerID(func(n int) string { return strings.Repeat("a", n) })
	if !strings.HasPrefix(owner, "sq_") || len(owner) != 15 {
		t.Fatalf("标识格式不对：%q", owner)
	}
}

// **配额 0 = 不限，与白名单空的语义相反**。
func TestQuotaZeroMeansUnlimited(t *testing.T) {
	// 配额：0 = 不限
	_, session, _ := QuotaLimits(fakeEnv(map[string]string{
		"SUBAGENT_QUOTA_PER_SESSION": "0",
	}))
	if session != 0 {
		t.Fatalf("应是 0：%d", session)
	}
	// Lua 里 `lim[i] > 0` 才检查
	if !strings.Contains(QuotaAcquireLua, "lim[i] > 0 and") {
		t.Fatal("0 应跳过检查")
	}

	// 对比：命令白名单空 = 全禁（tools 包）
	// 两者方向相反，因为配额防过载、白名单防任意执行
	desc := DescribeQuota(0, 0, 0, 3600)
	if !strings.Contains(desc, "unlimited") {
		t.Fatalf("0 应显示为 unlimited：%q", desc)
	}
}
