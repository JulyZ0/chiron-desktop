package runtime

import (
	"errors"
	"os"
	"strings"
	"testing"
)

func TestPolicyBlockedPrefersDisabled(t *testing.T) {
	// required_min 的 Version 字段要与 disabled 分开写，这里手工构造避免歧义
	policy := Policy{Rules: []PolicyRule{
		{Kind: KindNode, Version: "22.11.0", State: PolicyDisabled, Note: "有漏洞"},
		{Kind: KindNode, Version: "20.0.0", State: PolicyRequiredMin},
	}}
	blocked, reason := policy.Blocked(KindNode, "22.11.0")
	if !blocked || !strings.Contains(reason, "有漏洞") {
		t.Fatalf("应当被禁用并带原因：%v %q", blocked, reason)
	}
	// 高于基线的不受影响
	if blocked, _ := policy.Blocked(KindNode, "24.0.0"); blocked {
		t.Fatal("高于基线不该受阻")
	}
	// 低于基线受阻
	blocked, reason = policy.Blocked(KindNode, "18.0.0")
	if !blocked || !strings.Contains(reason, "基线") {
		t.Fatalf("低于基线应当受阻：%v %q", blocked, reason)
	}
}

func TestPolicyAllowedVersionsFiltersAndIntersects(t *testing.T) {
	policy := Policy{Rules: []PolicyRule{
		{Kind: KindPython, Version: "3.13.0", State: PolicyDisabled},
		{Kind: KindPython, Version: "3.11.0", State: PolicyRequiredMin},
	}}
	// 白名单为空 → 只按禁用与基线过滤
	got := policy.AllowedVersions(KindPython, []string{"3.10.0", "3.11.0", "3.12.9", "3.13.0"})
	if strings.Join(got, ",") != "3.11.0,3.12.9" {
		t.Fatalf("过滤结果不对：%v", got)
	}

	// 白名单非空 → 再取交集
	withWhitelist := Policy{Rules: []PolicyRule{
		{Kind: KindPython, Version: "3.12.9", State: PolicyAllowed},
		{Kind: KindPython, Version: "3.13.0", State: PolicyDisabled},
	}}
	got = withWhitelist.AllowedVersions(KindPython, []string{"3.11.0", "3.12.9", "3.13.0"})
	if strings.Join(got, ",") != "3.12.9" {
		t.Fatalf("白名单交集不对：%v", got)
	}
}

func TestPolicyBlockedMapFeedsVerifyLock(t *testing.T) {
	policy := Policy{Rules: []PolicyRule{
		{Kind: KindNode, Version: "22.11.0", State: PolicyDisabled},
	}}
	available := map[Kind][]string{KindNode: {"22.11.0", "20.11.0"}}
	blocked := policy.BlockedMap(available)
	if !blocked[KindNode]["22.11.0"] {
		t.Fatal("应当标记为 blocked")
	}
	if blocked[KindNode]["20.11.0"] {
		t.Fatal("不该标记未禁用的版本")
	}

	// 与 VerifyLock 串起来：锁要求被禁版本 → 必须报 blocked
	lock := NewLockfile(LockProfile{ScopeKind: "workspace", ScopeID: "ws"},
		[]RuntimeRef{{Kind: KindNode, Version: "22.11.0"}}, LockProject{})
	mismatches, err := VerifyLock(lock, available, blocked)
	if err == nil {
		t.Fatal("锁要求被禁版本必须报错")
	}
	if len(mismatches) != 1 || mismatches[0].Reason != "blocked" {
		t.Fatalf("应当标记 blocked：%+v", mismatches)
	}
}

func TestPolicyResolveConstrainedSkipsDisabled(t *testing.T) {
	policy := Policy{Rules: []PolicyRule{
		{Kind: KindNode, Version: "24.0.0", State: PolicyDisabled},
	}}
	constraint, err := ParseConstraint(">=20")
	if err != nil {
		t.Fatal(err)
	}
	// 最高版本被禁 → 应当退到次高，而不是失败
	resolved, err := policy.ResolveConstrained(KindNode, constraint,
		[]string{"20.11.0", "22.11.0", "24.0.0"}, nil)
	if err != nil {
		t.Fatalf("应当解出 22.11.0：%v", err)
	}
	if resolved != "22.11.0" {
		t.Fatalf("解析结果不对：%q", resolved)
	}
}

func TestPolicyResolveConstrainedReportsAllBlocked(t *testing.T) {
	policy := Policy{Rules: []PolicyRule{
		{Kind: KindNode, Version: "22.11.0", State: PolicyDisabled, Note: "有漏洞"},
		{Kind: KindNode, Version: "20.11.0", State: PolicyDisabled},
	}}
	constraint, _ := ParseConstraint("*")
	_, err := policy.ResolveConstrained(KindNode, constraint, []string{"20.11.0", "22.11.0"}, nil)
	if err == nil {
		t.Fatal("全被禁必须报错")
	}
	if !errors.Is(err, ErrRuntimeBlocked) {
		t.Fatalf("应当是 ErrRuntimeBlocked：%v", err)
	}
	// 错误里要带原因，否则用户只能去问管理员
	if !strings.Contains(err.Error(), "有漏洞") {
		t.Fatalf("应当带禁用原因：%v", err)
	}
}

func TestBlockedErrorMentionsAlternatives(t *testing.T) {
	err := BlockedError{Kind: KindJDK, Version: "17.0.1", Reason: "已被管理员禁用",
		Available: []string{"21.0.5+11"}}
	message := err.Error()
	for _, want := range []string{"jdk", "17.0.1", "禁用", "21.0.5+11"} {
		if !strings.Contains(message, want) {
			t.Fatalf("错误信息应当包含 %q：%s", want, message)
		}
	}
	if !errors.Is(err, ErrRuntimeBlocked) {
		t.Fatal("Unwrap 应当指向 ErrRuntimeBlocked")
	}
}

func TestPolicyCacheRoundTripAndMissingSemantics(t *testing.T) {
	layout := NewLayout(t.TempDir())

	// 从未下发：found=false（首次运行只能放行，否则新机器装不上任何东西）
	policy, found, err := ReadPolicy(layout)
	if err != nil {
		t.Fatalf("不存在不该报错：%v", err)
	}
	if found || len(policy.Rules) != 0 {
		t.Fatalf("应当是「从未下发」：%v %v", found, policy.Rules)
	}

	// 下发过并缓存
	original := Policy{TenantID: "t1", Rules: []PolicyRule{
		{Kind: KindPython, Version: "3.10.0", State: PolicyDisabled},
	}}
	if err := WritePolicy(layout, original); err != nil {
		t.Fatalf("写策略失败：%v", err)
	}
	read, found, err := ReadPolicy(layout)
	if err != nil || !found {
		t.Fatalf("应当读回缓存：%v %v", err, found)
	}
	if len(read.Rules) != 1 || read.TenantID != "t1" {
		t.Fatalf("内容不对：%+v", read)
	}
	if read.FetchedAt == "" {
		t.Fatal("应当记 fetched_at")
	}
}

func TestPolicyRejectsUnknownState(t *testing.T) {
	raw := []byte(`{"schema":1,"policy":{"rules":[{"kind":"python","version":"3.12.9","state":"whatever"}]}}`)
	if _, err := ParsePolicy(raw); err == nil {
		t.Fatal("未知状态必须拒绝（猜语义可能放行）")
	}
	raw2 := []byte(`{"schema":9,"policy":{"rules":[]}}`)
	if _, err := ParsePolicy(raw2); err == nil {
		t.Fatal("schema 不符必须拒绝")
	}
	raw3 := []byte(`{"schema":1,"policy":{"rules":[{"kind":"ruby","version":"3","state":"disabled"}]}}`)
	if _, err := ParsePolicy(raw3); err == nil {
		t.Fatal("未知 kind 必须拒绝")
	}
}

func TestCorruptPolicyCacheDoesNotBlockForever(t *testing.T) {
	layout := NewLayout(t.TempDir())
	if err := os.MkdirAll(layout.Root(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(layout.PolicyPath(), []byte("broken json"), 0o644); err != nil {
		t.Fatal(err)
	}
	policy, found, err := ReadPolicy(layout)
	if err == nil {
		t.Fatal("坏缓存应当报告解析错误")
	}
	if found || len(policy.Rules) != 0 {
		t.Fatal("坏缓存不能当成有效策略")
	}
}
