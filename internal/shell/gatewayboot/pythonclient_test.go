package gatewayboot

import (
	"context"
	"testing"

	"github.com/JulyZ0/chiron-desktop/config"
	"github.com/JulyZ0/chiron-desktop/internal/engine"
)

func TestAllowNoEngine(t *testing.T) {
	cases := map[string]bool{
		"1": true, "true": true, "YES": true, "on": true, " On ": true,
		"": false, "0": false, "false": false, "nope": false,
	}
	for value, want := range cases {
		t.Setenv(AllowNoEngineEnv, value)
		if got := allowNoEngine(); got != want {
			t.Fatalf("%q 应当 %v，实际 %v", value, want, got)
		}
	}
}

func TestBuildPythonClientRequiresAddressByDefault(t *testing.T) {
	t.Setenv(AllowNoEngineEnv, "")
	client, err := buildPythonClientForTest(t, config.Config{})
	if err == nil {
		t.Fatalf("默认应当拒绝无引擎启动：%v", client)
	}
	// 错误文案要给出可执行的出路（而不是只说"不能"）。
	if !containsText(err.Error(), "CHIRON_ALLOW_NO_ENGINE") {
		t.Fatalf("错误应当提示开关名：%v", err)
	}
}

func TestBuildPythonClientAllowsNilWhenGated(t *testing.T) {
	t.Setenv(AllowNoEngineEnv, "1")
	client, err := buildPythonClientForTest(t, config.Config{})
	if err != nil {
		t.Fatalf("开关打开时不该报错：%v", err)
	}
	if client != nil {
		t.Fatalf("无地址时应当返回 nil client：%v", client)
	}
}

func TestBuildPythonClientRejectsUnparsableAddress(t *testing.T) {
	t.Setenv(AllowNoEngineEnv, "1")
	// 有地址但全是空白 → 解析不出地址 → 仍然报错（拼错了不该静默降级）。
	_, err := buildPythonClientForTest(t, config.Config{PythonEngineAddress: " , , "})
	if err == nil {
		t.Fatal("地址无法解析时应当报错")
	}
}

func TestBuildPythonClientRequiresTokenWhenAddressSet(t *testing.T) {
	t.Setenv(AllowNoEngineEnv, "1")
	_, err := buildPythonClientForTest(t, config.Config{PythonEngineAddress: "http://127.0.0.1:1234"})
	if err == nil {
		t.Fatal("配了地址却没 token 应当报错")
	}
	if !containsText(err.Error(), "INTERNAL_TOKEN") {
		t.Fatalf("错误应当点名 token：%v", err)
	}
}

// containsText 判断子串。
func containsText(haystack, needle string) bool {
	if len(needle) == 0 {
		return true
	}
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if haystack[i:i+len(needle)] == needle {
			return true
		}
	}
	return false
}

// buildPythonClientForTest 用空生命周期上下文调用被测函数。
func buildPythonClientForTest(t *testing.T, cfg config.Config) (*engine.PythonClient, error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	return buildPythonClient(ctx, &cfg)
}
