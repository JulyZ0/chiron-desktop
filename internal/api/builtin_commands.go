package api

import "github.com/JulyZ0/chiron-desktop/internal/commands"

// builtinCommandNames 与前端 ChatInput.SLASH_COMMANDS 的运行时命令一致。
//
// 这些命令由前端本地执行；在 Go 注册表里登记它们，是为了让
// `GET /v1/commands` 也能发现内置命令，而不只是 zcode 插件命令。
// 前端按名字去重且硬编码优先，所以响应里新增这些条目不会改变菜单显示。
var builtinCommandNames = []string{
	"clear", "export", "new", "theme", "stop", "undo", "compact", "context",
	"cost", "help", "model", "temperature", "skill", "memory", "think", "act", "retry",
}

func init() {
	for _, name := range builtinCommandNames {
		commands.DefaultRegistry.Register(name, "", func(string, *commands.CommandContext) (string, error) {
			return "", nil
		})
	}
}

// builtinCommandDescriptors 把注册表转成 `/v1/commands` 的描述符形状，
// 字段与 ZcodePluginCommand 的 8 个字段一一对应。
func builtinCommandDescriptors() []map[string]any {
	list := commands.DefaultRegistry.List()
	out := make([]map[string]any, 0, len(list))
	for _, cmd := range list {
		out = append(out, map[string]any{
			"name":          cmd.Name,
			"plugin":        "builtin",
			"version":       "",
			"description":   cmd.Description,
			"argument_hint": "",
			"skills":        []string{},
			"template":      "",
			"source":        "builtin",
		})
	}
	return out
}
