package tools

import (
	"path/filepath"
	"testing"
)

func TestComputerReadUsesDriver(t *testing.T) {
	exec, err := NewExecutor(t.TempDir())
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	exec.cua = newTestCuaDriver(t, CuaDriverOptions{})

	out, err := exec.Execute("computer_read", map[string]any{"action": "list_apps"})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if out["status"] != "ok" {
		t.Fatalf("status = %v (%v)", out["status"], out)
	}
	if out["provider"] != "cua-driver" {
		t.Fatalf("provider = %v", out["provider"])
	}
	content, ok := out["content"].([]CuaContent)
	if !ok || len(content) != 1 || content[0].Text != "ok" {
		t.Fatalf("content = %#v", out["content"])
	}
}

func TestComputerActRefusesUnknownAction(t *testing.T) {
	exec, err := NewExecutor(t.TempDir())
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	out, err := exec.Execute("computer_act", map[string]any{"action": "rm_rf"})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if out["status"] != "refused" || out["refusal"] != "computer.action_unsupported" {
		t.Fatalf("out = %v", out)
	}
}

func TestComputerReadRequiresAction(t *testing.T) {
	exec, err := NewExecutor(t.TempDir())
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	out, err := exec.Execute("computer_read", nil)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if out["status"] != "refused" || out["refusal"] != "computer.action_required" {
		t.Fatalf("out = %v", out)
	}
}

func TestComputerDriverFailureIsStructured(t *testing.T) {
	exec, err := NewExecutor(t.TempDir())
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	exec.cua = NewCuaDriver(CuaDriverOptions{
		Path: filepath.Join(t.TempDir(), "missing-cua-driver.exe"),
	})
	out, err := exec.Execute("computer_read", map[string]any{"action": "list_apps"})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if out["status"] != "failed" || out["refusal"] != "computer.driver_failed" {
		t.Fatalf("out = %v", out)
	}
	if out["hint"] == "" || out["message"] == "" {
		t.Fatalf("结构化失败缺少 hint/message：%v", out)
	}
}
