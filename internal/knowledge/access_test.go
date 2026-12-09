package knowledge

import (
	"strings"
	"testing"
)

func TestKBAccessConstants(t *testing.T) {
	if DefaultTenantID != 1 {
		t.Fatalf("默认租户应为 1，实际 %d", DefaultTenantID)
	}

	// 三种可见性
	if VisibilityPrivate != "private" || VisibilityPublic != "public" || VisibilityTenant != "tenant" {
		t.Fatal("可见性常量不对")
	}

	// 三个本地 provider
	if len(LocalProviders) != 3 {
		t.Fatalf("应有 3 个本地 provider：%v", LocalProviders)
	}
}

// ---------- 访问判断 ----------

// **三条放行路径**。
func TestKBAccessAllowed(t *testing.T) {
	// 1. 创建者
	ownRow := map[string]any{"user_id": "u1", "visibility": "private"}
	if !KBAccessAllowed(ownRow, "u1", 0) {
		t.Fatal("创建者应可访问")
	}

	// 2. 公开
	publicRow := map[string]any{"user_id": "other", "visibility": "public"}
	if !KBAccessAllowed(publicRow, "u1", 0) {
		t.Fatal("公开应可访问")
	}

	// 3. 同租户
	tenantRow := map[string]any{"user_id": "other", "visibility": "tenant", "tenant_id": int64(5)}
	if !KBAccessAllowed(tenantRow, "u1", 5) {
		t.Fatal("同租户应可访问")
	}

	// 不同租户
	if KBAccessAllowed(tenantRow, "u1", 6) {
		t.Fatal("不同租户不该访问")
	}
}

// 私有且非本人要拒绝。
func TestKBAccessDenied(t *testing.T) {
	row := map[string]any{"user_id": "other", "visibility": "private"}

	if KBAccessAllowed(row, "u1", 0) {
		t.Fatal("私有非本人不该访问")
	}

	// nil 行
	if KBAccessAllowed(nil, "u1", 0) {
		t.Fatal("nil 行不该访问")
	}

	// 未知可见性
	unknown := map[string]any{"user_id": "other", "visibility": "bogus"}
	if KBAccessAllowed(unknown, "u1", 0) {
		t.Fatal("未知可见性不该访问")
	}
}

// **租户 0 时按默认租户比较**，而不是永远不匹配。
func TestKBAccessDefaultTenant(t *testing.T) {
	row := map[string]any{
		"user_id": "other", "visibility": "tenant",
		"tenant_id": int64(DefaultTenantID),
	}

	if !KBAccessAllowed(row, "u1", 0) {
		t.Fatal("租户 0 应按默认租户比较")
	}
}

func TestKBTenantOf(t *testing.T) {
	// 正常
	row := map[string]any{"tenant_id": float64(42)}
	if got := KBTenantOf(row); got != 42 {
		t.Fatalf("租户不对：%d", got)
	}

	// **字段缺失返回 0**
	row = map[string]any{}
	if got := KBTenantOf(row); got != 0 {
		t.Fatalf("缺失应返回 0：%d", got)
	}

	// nil 行
	if got := KBTenantOf(nil); got != 0 {
		t.Fatalf("nil 应返回 0：%d", got)
	}

	// 超范围
	row = map[string]any{"tenant_id": float64(999999)}
	if got := KBTenantOf(row); got != 0 {
		t.Fatalf("超范围应返回 0：%d", got)
	}
}

// **存储租户缺失时兜底成默认值**。
func TestKBStorageTenantOf(t *testing.T) {
	// 有租户
	row := map[string]any{"tenant_id": int64(5)}
	if got := KBStorageTenantOf(row); got != 5 {
		t.Fatalf("应是 5：%d", got)
	}

	// 缺失 → 默认
	row = map[string]any{}
	if got := KBStorageTenantOf(row); got != DefaultTenantID {
		t.Fatalf("应兜底成默认：%d", got)
	}
}

// ---------- 列表条件 ----------

// 三条并列，且与单条判断语义一致。
func TestKBListWhere(t *testing.T) {
	checks := []string{
		"user_id = $1",
		"visibility = 'public'",
		"visibility = 'tenant' AND tenant_id = $2",
	}
	for _, check := range checks {
		if !strings.Contains(KBListWhere, check) {
			t.Errorf("应含 %q", check)
		}
	}
}

// **越界是重置成 20，不是夹到 100**。
func TestNormalizeKBListLimit(t *testing.T) {
	// 正常
	if got := NormalizeKBListLimit(50); got != 50 {
		t.Fatalf("50 应保留：%d", got)
	}

	// 0 或负数 → 20
	if got := NormalizeKBListLimit(0); got != NormalizedKBListDefaultLimit {
		t.Fatalf("0 应是 20：%d", got)
	}
	if got := NormalizeKBListLimit(-5); got != NormalizedKBListDefaultLimit {
		t.Fatalf("负数应是 20：%d", got)
	}

	// **超过 100 也是 20，不是 100**
	if got := NormalizeKBListLimit(500); got != NormalizedKBListDefaultLimit {
		t.Fatalf("超上限应是 20 而不是 100：%d", got)
	}

	// 恰好 100 保留
	if got := NormalizeKBListLimit(100); got != 100 {
		t.Fatalf("100 应保留：%d", got)
	}
}

// ---------- provider 策略 ----------

func TestIsLocalProvider(t *testing.T) {
	for _, provider := range []string{"local", "embedded", "builtin"} {
		if !IsLocalProvider(provider) {
			t.Errorf("%q 应是本地", provider)
		}
	}

	// 大小写与空白
	if !IsLocalProvider("  LOCAL  ") {
		t.Fatal("应大小写不敏感")
	}

	// 非本地
	for _, provider := range []string{"openai", "milvus", "", "unknown"} {
		if IsLocalProvider(provider) {
			t.Errorf("%q 不该是本地", provider)
		}
	}
}

// **离线策略下非本地 provider 要拒绝**。
func TestCheckKBProviderPolicy(t *testing.T) {
	// 在线：都允许
	if got := CheckKBProviderPolicy(map[string]any{"provider": "openai"}, false, "full", "env"); got != "" {
		t.Fatalf("在线应允许：%q", got)
	}

	// 离线 + 本地：允许
	if got := CheckKBProviderPolicy(map[string]any{"provider": "local"}, true, "offline", "env"); got != "" {
		t.Fatalf("离线下本地应允许：%q", got)
	}

	// 离线 + 非本地：拒绝
	denial := CheckKBProviderPolicy(map[string]any{"provider": "openai"}, true, "offline", "policy")
	if denial == "" {
		t.Fatal("离线下非本地应拒绝")
	}
	if !strings.Contains(denial, "isolation_network_denied") {
		t.Fatalf("应含错误码：%q", denial)
	}
	if !strings.Contains(denial, "openai") {
		t.Fatalf("应含 provider：%q", denial)
	}
	if !strings.Contains(denial, "offline") {
		t.Fatalf("应含策略：%q", denial)
	}

	// provider 缺失 → unknown
	denial = CheckKBProviderPolicy(map[string]any{}, true, "offline", "env")
	if !strings.Contains(denial, "unknown") {
		t.Fatalf("应显示 unknown：%q", denial)
	}
}

// ---------- 列表映射 ----------

func TestMapKBListRow(t *testing.T) {
	row := map[string]any{
		"id":             "kb-1",
		"name":           "技术文档",
		"description":    "所有技术文档",
		"provider":       "local",
		"visibility":     "tenant",
		"status":         "ready",
		"document_count": int64(42),
	}

	item := MapKBListRow(row)

	if item.ID != "kb-1" || item.Name != "技术文档" {
		t.Fatalf("基础字段不对：%+v", item)
	}
	if item.DocumentCount != 42 {
		t.Fatalf("文档数不对：%d", item.DocumentCount)
	}
}

// **description 用空串兜底**。
func TestMapKBListRowNilDescription(t *testing.T) {
	row := map[string]any{"id": "kb-1", "description": nil}

	item := MapKBListRow(row)

	if item.Description != "" {
		t.Fatalf("应兜底为空：%q", item.Description)
	}
}

func TestBuildKBList(t *testing.T) {
	rows := []map[string]any{
		{"id": "kb-1", "name": "A", "document_count": int64(5)},
		{"id": "kb-2", "name": "B", "document_count": int64(3)},
	}

	result := BuildKBList(rows)

	if result["count"] != 2 {
		t.Fatalf("count 不对：%v", result)
	}
	items := result["knowledge_bases"].([]map[string]any)
	if len(items) != 2 {
		t.Fatalf("应有 2 项：%v", items)
	}
	if items[0]["id"] != "kb-1" {
		t.Fatalf("ID 不对：%v", items[0])
	}

	// 空输入
	empty := BuildKBList(nil)
	if empty["count"] != 0 {
		t.Fatalf("空应是 0：%v", empty)
	}
	// 应是空数组而不是 nil
	if empty["knowledge_bases"].([]map[string]any) == nil {
		t.Fatal("应是空数组")
	}
}

func TestFormatKBNotFound(t *testing.T) {
	msg := FormatKBNotFound("kb-9")

	if !strings.HasPrefix(msg, ErrKBNotFoundPrefix) {
		t.Fatalf("应含前缀：%q", msg)
	}
	if !strings.Contains(msg, "kb-9") {
		t.Fatalf("应含 ID：%q", msg)
	}
}

// ---------- 端到端 ----------

// 从列表查看到单条检索的完整链路。
func TestKBAccessEndToEnd(t *testing.T) {
	// 1. 列表条件能选出三类库
	rows := []map[string]any{
		{"id": "own", "user_id": "u1", "visibility": "private"},
		{"id": "public", "user_id": "other", "visibility": "public"},
		{"id": "tenant", "user_id": "other", "visibility": "tenant", "tenant_id": int64(5)},
	}

	for _, row := range rows {
		if !KBAccessAllowed(row, "u1", 5) {
			t.Errorf("%v 应该可访问", row["id"])
		}
	}

	// 2. 列表条数归一
	if got := NormalizeKBListLimit(0); got != 20 {
		t.Fatalf("默认应是 20：%d", got)
	}

	// 3. 离线策略检查
	tenantRow := map[string]any{"id": "tenant", "provider": "milvus", "visibility": "tenant"}
	denial := CheckKBProviderPolicy(tenantRow, true, "offline", "session")
	if denial == "" {
		t.Fatal("离线应拒绝远程 provider")
	}

	// 4. 换成本地 provider 就允许
	tenantRow["provider"] = "local"
	if denial := CheckKBProviderPolicy(tenantRow, true, "offline", "session"); denial != "" {
		t.Fatalf("本地应允许：%q", denial)
	}

	// 5. 列表映射
	result := BuildKBList(rows)
	if result["count"] != 3 {
		t.Fatalf("应有 3 项：%v", result)
	}
}
