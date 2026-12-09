package api

import (
	"math"
	"strings"
	"testing"
)

// ---------- 作用域解析 ----------

// **回退顺序：state → query**。
func TestResolveMemoryScope(t *testing.T) {
	// state 优先
	scope := ResolveMemoryScope("7", "9", "state-user", "query-user")
	if scope.TenantID != 7 {
		t.Fatalf("应用 state 租户：%d", scope.TenantID)
	}
	if scope.UserID != "state-user" {
		t.Fatalf("应用 state 用户：%q", scope.UserID)
	}

	// **state 为空 → 退到 query**
	scope = ResolveMemoryScope("", "9", "", "query-user")
	if scope.TenantID != 9 {
		t.Fatalf("应退到 query：%d", scope.TenantID)
	}
	if scope.UserID != "query-user" {
		t.Fatalf("应退到 query：%q", scope.UserID)
	}

	// **都空 → 0 与空串**
	scope = ResolveMemoryScope("", "", "", "")
	if scope.TenantID != 0 {
		t.Fatalf("应是 0：%d", scope.TenantID)
	}
	if scope.UserID != "" {
		t.Fatalf("应是空：%q", scope.UserID)
	}
}

// **空串与缺失等价，0 不等价**。
func TestResolveMemoryScopeZeroTenant(t *testing.T) {
	// **显式的 "0" 不回退到 query**
	scope := ResolveMemoryScope("0", "9", "", "")
	if scope.TenantID != 0 {
		t.Fatalf("显式 0 不该回退：%d", scope.TenantID)
	}

	// 对照：空串会回退
	scope = ResolveMemoryScope("", "9", "", "")
	if scope.TenantID != 9 {
		t.Fatalf("空串应回退：%d", scope.TenantID)
	}
}

// **非法值 → 0**。
func TestResolveMemoryScopeInvalid(t *testing.T) {
	for _, raw := range []string{"abc", "1.5", "  ", "1e3"} {
		scope := ResolveMemoryScope(raw, "", "", "")
		if scope.TenantID != 0 {
			t.Errorf("%q 应是 0：%d", raw, scope.TenantID)
		}
	}
}

// **user_id 去空白**。
func TestResolveMemoryScopeUserTrim(t *testing.T) {
	scope := ResolveMemoryScope("1", "", "  user-1  ", "")

	if scope.UserID != "user-1" {
		t.Fatalf("应去空白：%q", scope.UserID)
	}
}

// **两道硬性要求**。
func TestResolveMemoryConflictScope(t *testing.T) {
	// 合法
	scope, err := ResolveMemoryConflictScope("7", "", "user-1", "")
	if err != nil {
		t.Fatalf("应通过：%v", err)
	}
	if scope.TenantID != 7 || scope.UserID != "user-1" {
		t.Fatalf("内容不对：%+v", scope)
	}

	// **缺 user_id**
	_, err = ResolveMemoryConflictScope("7", "", "", "")
	if err == nil {
		t.Fatal("应报错")
	}
	if !strings.Contains(err.Error(), "user_id is required") {
		t.Fatalf("消息不对：%v", err)
	}

	// **租户 <= 0**
	for _, tenant := range []string{"", "0", "-1", "abc"} {
		_, err := ResolveMemoryConflictScope(tenant, "", "user-1", "")
		if err == nil {
			t.Errorf("tenant=%q 应报错", tenant)
		}
		if !strings.Contains(err.Error(), "tenant_id is required") {
			t.Errorf("tenant=%q 消息不对：%v", tenant, err)
		}
	}
}

// **比普通作用域更严**。
func TestResolveMemoryConflictScopeStricter(t *testing.T) {
	// 普通作用域接受 tenant=0
	if scope := ResolveMemoryScope("0", "", "user", ""); scope.TenantID != 0 {
		t.Fatal("普通作用域应接受 0")
	}

	// 冲突作用域拒绝
	if _, err := ResolveMemoryConflictScope("0", "", "user", ""); err == nil {
		t.Fatal("冲突作用域应拒绝 0")
	}
}

// 项目名归一。
func TestResolveMemoryProject(t *testing.T) {
	if got := ResolveMemoryProject("  my-project  "); got != "my-project" {
		t.Fatalf("应去空白：%q", got)
	}
	if got := ResolveMemoryProject(""); got != "" {
		t.Fatalf("应是空：%q", got)
	}
	if got := ResolveMemoryProject("   "); got != "" {
		t.Fatalf("空白应是空：%q", got)
	}
}

// ---------- 记忆响应 ----------

// **统一形状**。
func TestMemoryErrorResponse(t *testing.T) {
	// 503
	response := MemoryUnavailableResponse()
	if response["success"] != false {
		t.Fatal("success 应是 false")
	}
	if response["error"] != MemoryUnavailableMessage {
		t.Fatalf("消息不对：%v", response["error"])
	}
	if response["_status"] != 503 {
		t.Fatalf("状态码不对：%v", response["_status"])
	}

	// 400
	response = MemoryBadRequestResponse("bad thing")
	if response["error"] != "bad thing" {
		t.Fatalf("消息不对：%v", response["error"])
	}
	if response["_status"] != 400 {
		t.Fatalf("状态码不对：%v", response["_status"])
	}
}

// **成功响应与错误响应形状对称**。
func TestMemoryStatusResponse(t *testing.T) {
	response := MemoryStatusResponse(map[string]any{
		"entry_count": 10, "backend": "postgres",
	})

	if response["success"] != true {
		t.Fatal("success 应是 true")
	}
	// **字段在顶层**
	if response["entry_count"] != 10 {
		t.Fatalf("字段应在顶层：%v", response)
	}
	// **不该有 _status**
	if _, exists := response["_status"]; exists {
		t.Fatal("成功响应不该有 _status")
	}
}

// ---------- 超级智能体头 ----------

// **请求头优先于 body**。
func TestSuperagentUserID(t *testing.T) {
	// **头优先**
	if got := SuperagentUserID("header-user", "body-user"); got != "header-user" {
		t.Fatalf("应头优先：%q", got)
	}

	// 头为空 → 用 body
	if got := SuperagentUserID("", "body-user"); got != "body-user" {
		t.Fatalf("应退到 body：%q", got)
	}

	// 都空
	if got := SuperagentUserID("", ""); got != "" {
		t.Fatalf("应是空：%q", got)
	}
}

// 租户 ID。
func TestSuperagentTenantID(t *testing.T) {
	// 正常
	if got := SuperagentTenantID("7"); got != 7 {
		t.Fatalf("不对：%d", got)
	}

	// **去空白**
	if got := SuperagentTenantID("  7  "); got != 7 {
		t.Fatalf("应去空白：%d", got)
	}

	// **失败 → 0**
	for _, raw := range []string{"", "abc", "1.5", "  "} {
		if got := SuperagentTenantID(raw); got != 0 {
			t.Errorf("%q 应是 0：%d", raw, got)
		}
	}

	// 负数保留
	if got := SuperagentTenantID("-1"); got != -1 {
		t.Fatalf("负数应保留：%d", got)
	}
}

// ---------- 在线状态 ----------

// **ok 时 ttl 是值，否则 0**。
func TestSuperagentPresenceResponse(t *testing.T) {
	// 成功
	response := SuperagentPresenceResponse(true, "user-1", 900)
	if response["ok"] != true {
		t.Fatal("ok 应是 true")
	}
	if response["ttl_seconds"] != 900 {
		t.Fatalf("ttl 不对：%v", response["ttl_seconds"])
	}

	// **失败 → ttl 是 0**
	response = SuperagentPresenceResponse(false, "user-1", 900)
	if response["ok"] != false {
		t.Fatal("ok 应是 false")
	}
	if response["ttl_seconds"] != 0 {
		t.Fatalf("失败时 ttl 应是 0：%v", response["ttl_seconds"])
	}

	// **三个字段都在**
	if len(response) != 3 {
		t.Fatalf("应有 3 个字段：%d", len(response))
	}
}

// ---------- 状态响应 ----------

// **九个字段，tick 有下限**。
func TestBuildSuperagentStatusResponse(t *testing.T) {
	limits := SuperagentStatusLimits{
		EngineEnabled:         true,
		TickSeconds:           60,
		MaxSessions:           10,
		MinIntervalSeconds:    900,
		MaxOnceHorizonSeconds: 86400,
		PresenceTTLSeconds:    900,
		SegmentTTLSeconds:     1800,
		UnattendedToolsMode:   "auto",
		UnsafeToolsMode:       "ask",
	}

	response := BuildSuperagentStatusResponse(limits)

	if len(response) != 9 {
		t.Fatalf("应有 9 个字段：%d (%v)", len(response), response)
	}
	if response["tick_seconds"] != 60 {
		t.Fatalf("tick 不对：%v", response["tick_seconds"])
	}
	if response["engine_enabled"] != true {
		t.Fatal("enabled 不对")
	}
}

// **tick 低于 30 被钳制**。
func TestBuildSuperagentStatusResponseTickClamp(t *testing.T) {
	for _, tick := range []int{1, 5, 29, 0, -10} {
		response := BuildSuperagentStatusResponse(SuperagentStatusLimits{
			TickSeconds: tick,
		})
		if response["tick_seconds"] != SuperagentMinTickSeconds {
			t.Errorf("tick=%d 应钳制到 30：%v", tick, response["tick_seconds"])
		}
	}

	// **恰好 30 保留**
	response := BuildSuperagentStatusResponse(SuperagentStatusLimits{TickSeconds: 30})
	if response["tick_seconds"] != 30 {
		t.Fatalf("恰好应保留：%v", response["tick_seconds"])
	}
}

// ---------- 冷却分类 ----------

// **三支**。
func TestClassifySuperagentCooldown(t *testing.T) {
	// 1. **无记录 → 跳过**
	outcome := ClassifySuperagentCooldown(0, false)
	if !outcome.Skip {
		t.Fatal("应跳过")
	}

	// 2. **正无穷 → 永久禁用**
	outcome = ClassifySuperagentCooldown(math.Inf(1), true)
	if !outcome.Disabled {
		t.Fatal("应禁用")
	}
	if outcome.HasCooldown {
		t.Fatal("禁用时不该有冷却")
	}

	// 3. **有限值 → 冷却**
	outcome = ClassifySuperagentCooldown(1700000000, true)
	if outcome.Disabled {
		t.Fatal("不该禁用")
	}
	if !outcome.HasCooldown {
		t.Fatal("应有冷却")
	}
	if outcome.CooldownUntil != 1700000000 {
		t.Fatalf("时刻不对：%v", outcome.CooldownUntil)
	}
}

// **负无穷不判禁用**。
func TestClassifySuperagentCooldownNegativeInf(t *testing.T) {
	// 负无穷是异常值，但按「有限冷却」处理可能更危险。
	// 源实现只检查 `until == float("inf")`，所以负无穷走冷却分支。
	outcome := ClassifySuperagentCooldown(math.Inf(-1), true)

	if outcome.Disabled {
		t.Fatal("负无穷不该判禁用（源实现只认正无穷）")
	}
	if !outcome.HasCooldown {
		t.Fatal("应走冷却分支")
	}
}

// 零值。
func TestClassifySuperagentCooldownZero(t *testing.T) {
	outcome := ClassifySuperagentCooldown(0, true)

	if outcome.Disabled || outcome.Skip {
		t.Fatal("0 应是有效冷却时刻")
	}
	if !outcome.HasCooldown {
		t.Fatal("应有冷却")
	}
}

// ---------- 描述 ----------

// **不含 user_id 内容**。
func TestDescribeMemoryScope(t *testing.T) {
	scope := MemoryScope{TenantID: 7, UserID: "secret@example.com"}
	desc := DescribeMemoryScope(scope)

	if !strings.Contains(desc, "tenant=7") {
		t.Fatalf("应含租户：%q", desc)
	}
	// **只报长度**
	if strings.Contains(desc, "secret@example.com") {
		t.Fatalf("不该含用户在：%q", desc)
	}
	if !strings.Contains(desc, "chars") {
		t.Fatalf("应报长度：%q", desc)
	}

	// 空用户
	desc = DescribeMemoryScope(MemoryScope{TenantID: 1})
	if !strings.Contains(desc, "none") {
		t.Fatalf("应说无用户：%q", desc)
	}
}

func TestDescribeSuperagentCooldown(t *testing.T) {
	// 跳过
	desc := DescribeSuperagentCooldown(SuperagentCooldownOutcome{Skip: true})
	if !strings.Contains(desc, "skipped") {
		t.Fatalf("应说跳过：%q", desc)
	}

	// 禁用
	desc = DescribeSuperagentCooldown(SuperagentCooldownOutcome{Disabled: true})
	if !strings.Contains(desc, "disabled") {
		t.Fatalf("应说禁用：%q", desc)
	}

	// 冷却
	desc = DescribeSuperagentCooldown(SuperagentCooldownOutcome{
		HasCooldown: true, CooldownUntil: 1700000000,
	})
	if !strings.Contains(desc, "until") {
		t.Fatalf("应说截止：%q", desc)
	}
}

// ---------- 端到端 ----------

// 一次记忆冲突处理的完整链。
func TestMemoryConflictEndToEnd(t *testing.T) {
	// 1. **缺 user_id → 400**
	_, err := ResolveMemoryConflictScope("7", "", "", "")
	if err == nil {
		t.Fatal("应报错")
	}
	response := MemoryBadRequestResponse(err.Error())
	if response["_status"] != 400 {
		t.Fatalf("应是 400：%v", response["_status"])
	}

	// 2. **合法作用域**
	scope, err := ResolveMemoryConflictScope("7", "", "user-1", "")
	if err != nil {
		t.Fatalf("应通过：%v", err)
	}

	// 3. **项目过滤**
	project := ResolveMemoryProject("  my-project  ")
	if project != "my-project" {
		t.Fatalf("项目不对：%q", project)
	}

	// 4. **描述安全**
	if strings.Contains(DescribeMemoryScope(scope), "user-1") {
		t.Fatal("描述不该含用户 ID")
	}

	// 5. **服务不可用**
	unavailable := MemoryUnavailableResponse()
	if unavailable["_status"] != 503 {
		t.Fatal("应是 503")
	}
}

// 一次在线状态上报的完整链。
func TestSuperagentPresenceEndToEnd(t *testing.T) {
	// 1. **请求头优先**
	userID := SuperagentUserID("gateway-user", "client-claimed-user")
	if userID != "gateway-user" {
		t.Fatalf("应头优先：%q", userID)
	}

	// 2. **租户解析**
	tenantID := SuperagentTenantID("7")
	if tenantID != 7 {
		t.Fatalf("租户不对：%d", tenantID)
	}

	// 3. **缺 user_id → 拒绝**
	empty := SuperagentUserID("", "")
	if empty != "" {
		t.Fatal("应是空")
	}

	// 4. **成功响应**
	response := SuperagentPresenceResponse(true, userID, 900)
	if response["ttl_seconds"] != 900 {
		t.Fatalf("ttl 不对：%v", response["ttl_seconds"])
	}
}

// 一次中断冷却的完整链。
func TestSuperagentCooldownEndToEnd(t *testing.T) {
	// 1. **一次性接管被中断 → 永久禁用**
	outcome := ClassifySuperagentCooldown(math.Inf(1), true)
	if !outcome.Disabled {
		t.Fatal("应禁用")
	}
	if !strings.Contains(DescribeSuperagentCooldown(outcome), "disabled") {
		t.Fatal("描述不对")
	}

	// 2. **周期接管被中断 → 冷却一个间隔**
	now := 1700000000.0
	interval := 900.0
	until := now + interval

	outcome = ClassifySuperagentCooldown(until, true)
	if outcome.Disabled {
		t.Fatal("不该禁用")
	}
	if outcome.CooldownUntil != now+interval {
		t.Fatalf("冷却时刻不对：%v", outcome.CooldownUntil)
	}

	// 3. **查不到记录 → 跳过**
	outcome = ClassifySuperagentCooldown(0, false)
	if !outcome.Skip {
		t.Fatal("应跳过")
	}
}
