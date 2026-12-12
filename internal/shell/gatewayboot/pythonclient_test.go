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

func TestBuildPythonClientIsGoOnly(t *testing.T) {
	// Python 引擎已移除：不再校验地址、token 或可解析性，统一返回空客户端。
	for _, cfg := range []config.Config{
		{},
		{PythonEngineAddress: " , , "},
		{PythonEngineAddress: "http://127.0.0.1:1234"},
	} {
		client, err := buildPythonClientForTest(t, cfg)
		if err != nil {
			t.Fatalf("引擎已移除，不应再报错：%v", err)
		}
		if client == nil {
			t.Fatal("应返回空客户端以兼容既有 nil-check")
		}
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
