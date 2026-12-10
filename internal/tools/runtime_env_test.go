package tools

import (
	"errors"
	"strings"
	"testing"
)

// P8-3 的三条硬指标，全部在**不需要真实运行时**的前提下钉住：
// 未绑定 → 环境不变；绑定 → 注入生效且摘要回灌；注入失败 → 命令不执行。

func TestExecuteCommandWithoutRuntimeEnvHasNoRuntimeField(t *testing.T) {
	dir := t.TempDir()
	executor, err := NewExecutor(dir)
	if err != nil {
		t.Fatal(err)
	}
	// 不设 RuntimeEnv：走原路径
	payload, err := executor.executeCommand("echo plain", 0)
	if err != nil {
		t.Fatalf("执行失败：%v", err)
	}
	if _, exists := payload["runtime"]; exists {
		t.Fatalf("未绑定时不该出现 runtime 摘要：%+v", payload)
	}
	if !strings.Contains(payload["stdout"].(string), "plain") {
		t.Fatalf("stdout 不对：%v", payload["stdout"])
	}
}

func TestExecuteCommandInjectionIsApplied(t *testing.T) {
	dir := t.TempDir()
	executor, err := NewExecutor(dir)
	if err != nil {
		t.Fatal(err)
	}
	executor.RuntimeEnv = func(base map[string]string, workspace string) (map[string]string, map[string]any, error) {
		// 断言上层拿到的是**沙箱过滤后**的 env，而不是宿主 env
		if _, leaked := base["PYTHONPATH"]; leaked {
			t.Errorf("base 里不该有 PYTHONPATH（沙箱已经剥离）")
		}
		out := make(map[string]string, len(base)+1)
		for key, value := range base {
			out[key] = value
		}
		out["CHIRON_RUNTIME_PROBE"] = "probe-value-42"
		return out, map[string]any{
			"runtime_profile": "abc",
			"interpreter":     `C:\fake\python.exe`,
		}, nil
	}

	payload, err := executor.executeCommand("echo %CHIRON_RUNTIME_PROBE%", 0)
	if err != nil {
		t.Fatalf("执行失败：%v", err)
	}
	if !strings.Contains(payload["stdout"].(string), "probe-value-42") {
		t.Fatalf("注入没生效：%v", payload["stdout"])
	}
	summary, ok := payload["runtime"].(map[string]any)
	if !ok {
		t.Fatalf("应当回灌 runtime 摘要：%+v", payload)
	}
	if summary["interpreter"] != `C:\fake\python.exe` {
		t.Fatalf("摘要内容不对：%+v", summary)
	}
}

func TestExecuteCommandInjectionErrorIsFailClosed(t *testing.T) {
	dir := t.TempDir()
	executor, err := NewExecutor(dir)
	if err != nil {
		t.Fatal(err)
	}
	executor.RuntimeEnv = func(map[string]string, string) (map[string]string, map[string]any, error) {
		return nil, nil, errors.New("python 3.12.9 未安装（来源 .python-version）")
	}

	payload, err := executor.executeCommand("echo should-not-run", 0)
	if err != nil {
		t.Fatalf("不该返回 error（这是工具结果）：%v", err)
	}
	if payload["runtime_required"] != true {
		t.Fatalf("应当标记 runtime_required：%+v", payload)
	}
	if _, hasStdout := payload["stdout"]; hasStdout {
		t.Fatalf("注入失败时命令不该执行（无 stdout）：%+v", payload)
	}
	// 错误里要带来源，否则用户不知道为什么要装这个版本
	if !strings.Contains(payload["error"].(string), ".python-version") {
		t.Fatalf("错误应当带来源：%v", payload["error"])
	}
}

func TestExecuteCommandInjectionNilEnvKeepsBase(t *testing.T) {
	// 回调返回 nil env 表示「只加摘要、不改环境」
	dir := t.TempDir()
	executor, err := NewExecutor(dir)
	if err != nil {
		t.Fatal(err)
	}
	executor.RuntimeEnv = func(map[string]string, string) (map[string]string, map[string]any, error) {
		return nil, map[string]any{"runtime_profile": "k"}, nil
	}
	payload, err := executor.executeCommand("echo still-works", 0)
	if err != nil {
		t.Fatalf("执行失败：%v", err)
	}
	if !strings.Contains(payload["stdout"].(string), "still-works") {
		t.Fatalf("应当继续用原 env 执行：%v", payload["stdout"])
	}
	if _, ok := payload["runtime"].(map[string]any); !ok {
		t.Fatalf("摘要仍应回灌：%+v", payload)
	}
}
