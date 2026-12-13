package api

import (
	"context"
	"errors"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/mcp"
	"github.com/JulyZ0/chiron-desktop/internal/tools"
)

// capabilityFromSkills 把 use_capability 桥接到技能存储与 MCP 注册表。
//
// 先查 MCP（工具名带 `{server}_` 前缀，不会与技能重名），再落到技能。
// MCP 与技能都属于「隐藏来源」：模型只能经 use_capability 调用，
// 内置工具仍然直接调用。
func capabilityFromSkills(skills tools.SkillStore, registry *mcp.Registry) func(ctx context.Context, name string, args map[string]any) (map[string]any, error) {
	return func(ctx context.Context, name string, args map[string]any) (map[string]any, error) {
		name = strings.TrimSpace(name)
		if name == "" {
			return capabilityList(ctx, skills, registry)
		}

		if registry != nil {
			if result, ok, err := registry.Execute(ctx, name, args); ok {
				if err != nil {
					return nil, err
				}
				return map[string]any{
					"capability": name,
					"source":     tools.SourceMCP,
					"result":     result,
				}, nil
			}
		}

		if skills == nil {
			return nil, errors.New("no capability registry is configured")
		}
		result, err := skills.Run(ctx, name, args)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"capability": name,
			"source":     tools.SourcePlugin,
			"result":     result,
		}, nil
	}
}

func capabilityList(ctx context.Context, skills tools.SkillStore, registry *mcp.Registry) (map[string]any, error) {
	items := make([]map[string]any, 0)
	if registry != nil {
		for _, capability := range registry.Capabilities() {
			items = append(items, map[string]any{
				"name":        capability.Name,
				"source":      tools.SourceMCP,
				"description": capability.Description,
			})
		}
	}
	if skills != nil {
		payload, err := skills.List(ctx)
		if err != nil {
			return nil, err
		}
		appendSkillCapabilities(&items, payload["skills"])
	}
	return map[string]any{
		"capabilities": items,
		"count":        len(items),
		"note":         "传 capability 名称调用；MCP 工具名为 {server}_{tool}，技能用技能名。其它工具请用 tool_search 查找。",
	}, nil
}

func appendSkillCapabilities(items *[]map[string]any, raw any) {
	appendOne := func(item map[string]any) {
		entry := make(map[string]any, len(item)+1)
		for key, value := range item {
			entry[key] = value
		}
		entry["source"] = tools.SourcePlugin
		*items = append(*items, entry)
	}
	switch list := raw.(type) {
	case []map[string]any:
		for _, item := range list {
			appendOne(item)
		}
	case []any:
		for _, value := range list {
			if item, ok := value.(map[string]any); ok {
				appendOne(item)
			}
		}
	}
}
