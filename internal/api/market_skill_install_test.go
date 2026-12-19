package api

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/JulyZ0/chiron-desktop/internal/market"
	"github.com/JulyZ0/chiron-desktop/internal/skill"
)

// 市场里装技能在桌面版（无 python 引擎）必须真的落盘，而不是回 501。
//
// 历史 bug：skillMarketInstaller 在 s.py == nil 时直接返回 errInstallNotImplemented，
// 前端只看到「市场安装未支持」，而技能页又扫不到任何东西。
func TestInstallMarketSkillLocallyWritesSkillRoot(t *testing.T) {
	root := t.TempDir()
	t.Setenv(skill.SkillDataDirEnv, root)

	const payload = `---
name: demo-market-skill
description: 市场安装链路的回归用例
version: 0.1.0
---
# demo
`
	item := market.Item{
		ID:      "demo-market-skill",
		Name:    "demo-market-skill",
		Source:  "builtin",
		Payload: []byte(payload),
	}

	ref, err := installMarketSkillLocally(context.Background(), item, "market:builtin/demo-market-skill")
	if err != nil {
		t.Fatalf("installMarketSkillLocally: %v", err)
	}
	if ref["name"] != "demo-market-skill" {
		t.Fatalf("ref name = %v, want demo-market-skill", ref["name"])
	}
	target := filepath.Join(root, "demo-market-skill", skill.SkillMdFileName)
	if _, statErr := os.Stat(target); statErr != nil {
		t.Fatalf("skill file not written: %v", statErr)
	}

	// sidecar 里的 origin / enabled 必须写到位：页面据此分组，装完即启用。
	sidecar := skill.ReadSkillSidecar(filepath.Join(root, "demo-market-skill"))
	if !sidecar.HasEnabled || !sidecar.Enabled {
		t.Fatalf("sidecar = %+v, want enabled=true", sidecar)
	}
	if !strings.Contains(sidecar.Origin, "market:builtin/demo-market-skill") {
		t.Fatalf("sidecar origin = %q, want market:builtin/demo-market-skill", sidecar.Origin)
	}

	// 幂等：同内容再装一次应报 already_installed，而不是报错。
	again, err := installMarketSkillLocally(context.Background(), item, "market:builtin/demo-market-skill")
	if err != nil {
		t.Fatalf("second install: %v", err)
	}
	if again["already_installed"] != true {
		t.Fatalf("second install = %+v, want already_installed", again)
	}

	// 空 payload 直接拒绝（不写空技能目录）。
	if _, err := installMarketSkillLocally(context.Background(), market.Item{ID: "x"}, "market:builtin/x"); err == nil {
		t.Fatal("empty payload must fail")
	}
}
