package api

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/JulyZ0/chiron-desktop/internal/core"
	"github.com/JulyZ0/chiron-desktop/internal/plugins"
)

func TestLocalCommandCapabilities(t *testing.T) {
	commands := []plugins.ZcodeCommand{
		{Name: "review", Plugin: "builtin", Description: "review code", Source: "builtin"},
		{Name: "deploy", Plugin: "ops", Description: "", ArgumentHint: "<target>", Source: "market"},
	}

	got := localCommandCapabilities(commands)
	if len(got) != 2 {
		t.Fatalf("应转换出 2 条，实际 %d", len(got))
	}
	if got[0].CapabilityID != "zcode:builtin:review" {
		t.Fatalf("ID 不对：%s", got[0].CapabilityID)
	}
	if got[0].WorkstationType != core.WorkstationPlugin {
		t.Fatalf("工位应为 plugin：%s", got[0].WorkstationType)
	}
	if got[0].CapabilityType != core.CapabilityTypeTool {
		t.Fatalf("类型应为 tool：%s", got[0].CapabilityType)
	}
	if got[1].Description != "<target>" {
		t.Fatalf("空描述应回退到 argument_hint：%q", got[1].Description)
	}
	if len(got[1].Tags) != 2 || got[1].Tags[0] != "ops" || got[1].Tags[1] != "market" {
		t.Fatalf("标签不对：%v", got[1].Tags)
	}
}

func TestLocalSkillCapabilities(t *testing.T) {
	root := t.TempDir()
	skillDir := filepath.Join(root, "skills", "ponytail")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	content := "---\nname: ponytail\ndescription: lazy senior dev mode\n---\n"
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	got := localSkillCapabilities([]string{filepath.Join(root, "skills")})
	if len(got) != 1 {
		t.Fatalf("应转换出 1 条技能，实际 %d", len(got))
	}
	if got[0].CapabilityID != "skill:ponytail" {
		t.Fatalf("ID 不对：%s", got[0].CapabilityID)
	}
	if got[0].WorkstationType != core.WorkstationSkill {
		t.Fatalf("工位应为 skill：%s", got[0].WorkstationType)
	}
	if got[0].CapabilityType != core.CapabilityTypeTemplate {
		t.Fatalf("类型应为 template：%s", got[0].CapabilityType)
	}
	if got[0].Description != "lazy senior dev mode" {
		t.Fatalf("描述不对：%q", got[0].Description)
	}
}
