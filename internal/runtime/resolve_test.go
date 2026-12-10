package runtime

import (
	"strings"
	"testing"
)

func TestResolveRequirementsSplitInstalledAndNeeded(t *testing.T) {
	detected := []Detected{
		{Kind: KindPython, Constraint: "3.12", Source: ".python-version"},
		{Kind: KindNode, Constraint: ">=20", Source: "package.json#engines.node"},
	}
	opt := ResolveOptions{
		Detected: detected,
		Available: map[Kind][]string{
			KindPython: {"3.11.9", "3.12.9"},
			KindNode:   {"20.11.0", "22.11.0"},
		},
		Installed: map[Kind][]string{
			KindPython: {"3.12.9"}, // 已装
			KindNode:   {},         // 未装
		},
		Scope: LockProfile{ScopeKind: "workspace", ScopeID: "ws"},
	}
	resolution := ResolveRequirements(opt)

	if len(resolution.Items) != 2 {
		t.Fatalf("应当两条：%+v", resolution.Items)
	}
	// Python 已装 → resolved，并进入 Profile
	if resolution.Items[0].Status != StatusResolved || resolution.Items[0].Version != "3.12.9" {
		t.Fatalf("python 应当 resolved：%+v", resolution.Items[0])
	}
	// Node 未装 → required，不进 Profile
	if resolution.Items[1].Status != StatusRequired || resolution.Items[1].Version != "22.11.0" {
		t.Fatalf("node 应当 required：%+v", resolution.Items[1])
	}
	if len(resolution.NeedsInstall) != 1 || resolution.NeedsInstall[0].Kind != KindNode {
		t.Fatalf("需要安装的应当是 node：%+v", resolution.NeedsInstall)
	}
	if ref, ok := resolution.Profile.RefFor(KindPython); !ok || ref.Version != "3.12.9" {
		t.Fatalf("Profile 应当只含已装的：%+v", resolution.Profile.Runtimes)
	}
	if _, ok := resolution.Profile.RefFor(KindNode); ok {
		t.Fatal("未装的不该进 Profile（装了才能注入）")
	}
	if resolution.HasBlockers() {
		t.Fatalf("不该有阻塞项：%v", resolution.Reasons())
	}
}

func TestResolveRequirementsRespectsPolicy(t *testing.T) {
	detected := []Detected{{Kind: KindNode, Constraint: ">=20", Source: ".nvmrc"}}
	opt := ResolveOptions{
		Detected:  detected,
		Available: map[Kind][]string{KindNode: {"20.11.0", "22.11.0", "24.0.0"}},
		Installed: map[Kind][]string{KindNode: {"22.11.0"}},
		Policy: Policy{Rules: []PolicyRule{
			// 最高版被禁 → 应当解到 22.11.0（而不是失败，也不是偷偷用 24）
			{Kind: KindNode, Version: "24.0.0", State: PolicyDisabled, Note: "有漏洞"},
			// 且 20.11.0 低于基线 → 也被过滤
			{Kind: KindNode, Version: "20.0.0", State: PolicyRequiredMin},
		}},
		HasPolicy: true,
		Scope:     LockProfile{ScopeKind: "workspace", ScopeID: "ws"},
	}
	resolution := ResolveRequirements(opt)
	if len(resolution.Items) != 1 {
		t.Fatalf("应当一条：%+v", resolution.Items)
	}
	item := resolution.Items[0]
	if item.Version != "22.11.0" || item.Status != StatusResolved {
		t.Fatalf("策略过滤后应当解到 22.11.0：%+v", item)
	}
}

func TestResolveRequirementsReportsPolicyBlocked(t *testing.T) {
	detected := []Detected{{Kind: KindPython, Constraint: "3.10", Source: ".python-version"}}
	opt := ResolveOptions{
		Detected:  detected,
		Available: map[Kind][]string{KindPython: {"3.10.0"}},
		Installed: map[Kind][]string{KindPython: {"3.10.0"}},
		Policy: Policy{Rules: []PolicyRule{
			{Kind: KindPython, Version: "3.10.0", State: PolicyDisabled, Note: "EOL"},
		}},
		HasPolicy: true,
	}
	resolution := ResolveRequirements(opt)
	if !resolution.HasBlockers() {
		t.Fatal("被禁必须算阻塞")
	}
	if len(resolution.Blocked) != 1 || !strings.Contains(resolution.Blocked[0].Detail, "EOL") {
		t.Fatalf("应当记录禁用原因：%+v", resolution.Blocked)
	}
	if len(resolution.NeedsInstall) != 0 {
		t.Fatal("被禁版本不该被安排安装（装了也不能用）")
	}
	if _, ok := resolution.Profile.RefFor(KindPython); ok {
		t.Fatal("被禁版本不该进 Profile")
	}
}

func TestResolveRequirementsReportsBadConstraint(t *testing.T) {
	opt := ResolveOptions{
		Detected:  []Detected{{Kind: KindJDK, Constraint: "not-a-version", Source: ".java-version"}},
		Available: map[Kind][]string{KindJDK: {"21.0.5+11"}},
	}
	resolution := ResolveRequirements(opt)
	if len(resolution.Failed) != 1 {
		t.Fatalf("坏约束应当失败：%+v", resolution.Failed)
	}
	// 错误里要带来源，否则用户不知道该改哪个文件
	if !strings.Contains(resolution.Reasons()[0], ".java-version") {
		t.Fatalf("原因应当带来源：%v", resolution.Reasons())
	}
}

func TestResolveRequirementsNoAvailableVersions(t *testing.T) {
	opt := ResolveOptions{
		Detected:  []Detected{{Kind: KindNode, Constraint: ">=20", Source: ".nvmrc"}},
		Available: map[Kind][]string{},
	}
	resolution := ResolveRequirements(opt)
	if len(resolution.Failed) != 1 {
		t.Fatalf("没有可用版本应当失败：%+v", resolution)
	}
}

func TestResolveRequirementsEmptyDetection(t *testing.T) {
	resolution := ResolveRequirements(ResolveOptions{})
	if len(resolution.Items) != 0 || resolution.HasBlockers() {
		t.Fatalf("空探测不该有结果也要无阻塞：%+v", resolution)
	}
	// Profile 仍是可用的零值（调用方不需要判 nil）
	if resolution.Profile.Scope != "workspace" {
		t.Fatalf("默认作用域应当是 workspace：%q", resolution.Profile.Scope)
	}
}
