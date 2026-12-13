package api

import (
	"context"
	"strings"
	"testing"
)

type capabilityFakeSkills struct {
	list    map[string]any
	run     map[string]any
	gotName string
	gotArgs map[string]any
}

func (f *capabilityFakeSkills) List(ctx context.Context) (map[string]any, error) {
	return f.list, nil
}

func (f *capabilityFakeSkills) Discover(ctx context.Context, url string) (map[string]any, error) {
	return nil, nil
}

func (f *capabilityFakeSkills) Install(ctx context.Context, url, inline, file string) (map[string]any, error) {
	return nil, nil
}

func (f *capabilityFakeSkills) Run(ctx context.Context, name string, params map[string]any) (map[string]any, error) {
	f.gotName = name
	f.gotArgs = params
	return f.run, nil
}

func (f *capabilityFakeSkills) Generate(ctx context.Context, description, name string, install bool) (map[string]any, error) {
	return nil, nil
}

func TestCapabilityFromSkillsLists(t *testing.T) {
	skills := &capabilityFakeSkills{list: map[string]any{"skills": []any{"demo"}}}
	bridge := capabilityFromSkills(skills, nil)
	result, err := bridge(context.Background(), "  ", nil)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if result["capabilities"] == nil {
		t.Fatalf("缺少 capabilities：%+v", result)
	}
	if !strings.Contains(result["note"].(string), "tool_search") {
		t.Fatalf("note 应指路 tool_search：%v", result["note"])
	}
}

func TestCapabilityFromSkillsRuns(t *testing.T) {
	skills := &capabilityFakeSkills{run: map[string]any{"ok": true, "output": "结果"}}
	bridge := capabilityFromSkills(skills, nil)
	result, err := bridge(context.Background(), "demo", map[string]any{"x": 1})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if skills.gotName != "demo" || skills.gotArgs["x"] != 1 {
		t.Fatalf("转发参数不对：name=%q args=%+v", skills.gotName, skills.gotArgs)
	}
	inner, _ := result["result"].(map[string]any)
	if inner["output"] != "结果" {
		t.Fatalf("result = %+v", result)
	}
	if result["capability"] != "demo" {
		t.Fatalf("capability = %v", result["capability"])
	}
}

func TestCapabilityFromSkillsRequiresStore(t *testing.T) {
	bridge := capabilityFromSkills(nil, nil)
	_, err := bridge(context.Background(), "x", nil)
	if err == nil || !strings.Contains(err.Error(), "no capability registry") {
		t.Fatalf("err = %v", err)
	}
}
