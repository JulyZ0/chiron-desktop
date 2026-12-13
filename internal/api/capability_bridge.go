package api

import (
	"context"
	"errors"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/tools"
)

// capabilityFromSkills 把 use_capability 桥接到技能存储。
//
// 当前真正可调用的「外部能力」是项目/用户安装的技能；MCP 客户端还没有
// 注册表接线。未知名称原样透传 skillToolStore 的结构化错误，模型能看到
// 可用技能列表并改走 tool_search。
func capabilityFromSkills(skills tools.SkillStore) func(ctx context.Context, name string, args map[string]any) (map[string]any, error) {
	return func(ctx context.Context, name string, args map[string]any) (map[string]any, error) {
		if skills == nil {
			return nil, errors.New("no capability registry is configured")
		}
		name = strings.TrimSpace(name)
		if name == "" {
			list, err := skills.List(ctx)
			if err != nil {
				return nil, err
			}
			return map[string]any{
				"capabilities": list,
				"note":         "传 capability 名称调用对应技能；其他工具请用 tool_search 查找。",
			}, nil
		}
		result, err := skills.Run(ctx, name, args)
		if err != nil {
			return nil, err
		}
		return map[string]any{"capability": name, "result": result}, nil
	}
}
