package api

import "testing"

func TestIsolationPolicyDefaultsAndValidation(t *testing.T) {
	cfg := defaultIsolation()
	if cfg.WorkspaceMode != WorkspaceModeNone {
		t.Fatalf("默认工作区模式应为 none，实际 %q", cfg.WorkspaceMode)
	}
	if cfg.NetworkPolicy != NetworkPolicyDefault {
		t.Fatalf("默认网络策略应为 default，实际 %q", cfg.NetworkPolicy)
	}
	if cfg.CredentialPolicy != CredentialPolicyStandard {
		t.Fatalf("默认凭证策略应为 standard，实际 %q", cfg.CredentialPolicy)
	}

	for _, value := range []string{WorkspaceModeNone, WorkspaceModeShadow} {
		if !validWorkspaceMode(value) {
			t.Fatalf("%q 应为合法工作区模式", value)
		}
	}
	if validWorkspaceMode("job") || validWorkspaceMode("low_il") {
		t.Fatal("旧的四挡值不应再被接受")
	}
	if !validNetworkPolicy(NetworkPolicyOffline) || validNetworkPolicy("allowlist") {
		t.Fatal("网络策略只接受 default/offline（allowlist 属 P2）")
	}
	if !validCredentialPolicy(CredentialPolicyIsolated) || validCredentialPolicy("strict") {
		t.Fatal("凭证策略只接受 standard/isolated（strict 属 P2）")
	}
}

func TestIsolationContextShape(t *testing.T) {
	ctx := isolationContext(isolationConfig{
		NetworkPolicy:     NetworkPolicyOffline,
		CredentialPolicy:  CredentialPolicyIsolated,
		SourceNetwork:     "project",
		SourceCredentials: "session",
	})
	if ctx["network"] != NetworkPolicyOffline {
		t.Fatalf("network 未透传: %#v", ctx["network"])
	}
	if ctx["credentials"] != CredentialPolicyIsolated {
		t.Fatalf("credentials 未透传: %#v", ctx["credentials"])
	}
	if ctx["source_network"] != "project" || ctx["source_credentials"] != "session" {
		t.Fatalf("来源字段未透传: %#v", ctx)
	}
}
