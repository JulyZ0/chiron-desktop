package api

import "github.com/JulyZ0/chiron-desktop/internal/agent"

type ToolLevel string

const (
	ToolLevelRead     ToolLevel = "read"
	ToolLevelWrite    ToolLevel = "write"
	ToolLevelDelete   ToolLevel = "delete"
	ToolLevelExternal ToolLevel = "external"
)

// ToolLevelOf 把等级判定委托给 agent.ToolLevel，只保留桌面工具的特例。
// 两份表曾经分叉（新增工具只进一边），这里保持单一事实来源。
func ToolLevelOf(name string, args map[string]any) ToolLevel {
	switch name {
	case "computer_read":
		return ToolLevelExternal
	case "computer_act":
		return ToolLevelWrite
	}
	return ToolLevel(agent.ToolLevel(name, args))
}

// RequiresConfirmation 判断某等级在给定模式下是否需要确认。
func RequiresConfirmation(level ToolLevel, mode string) bool {
	switch mode {
	case "yolo":
		return false
	case "ask":
		return level == ToolLevelWrite || level == ToolLevelDelete || level == ToolLevelExternal
	default:
		return level == ToolLevelDelete || level == ToolLevelExternal
	}
}

// RequiresSecondCheck 判断某等级是否需要二次确认。
func RequiresSecondCheck(level ToolLevel) bool {
	return level == ToolLevelDelete || level == ToolLevelExternal
}

// RequiresSecondCheckFor 在等级之外考虑工具名。
//
// computer_act 定为 write（它不改仓库文件，也不该按 delete 处理），
// 但它会移动真实鼠标/键盘，因此仍然要求二次确认。
func RequiresSecondCheckFor(name string, level ToolLevel) bool {
	if name == "computer_act" {
		return true
	}
	return RequiresSecondCheck(level)
}

func ToolRollbackCapability(tool string) string {
	switch tool {
	case "write_file", "edit_file":
		return "auto"
	default:
		return "none"
	}
}
