package api

import (
	"net/http"

	"github.com/JulyZ0/chiron-desktop/internal/core"
)

// CapabilityMeta 返回能力/角色/提示库的目录常量。
//
// 这些值是 internal/core 的契约常量（工位、能力类型、提示分类、
// 目标工位、角色、任务优先级），前端与运维用它校验配置，避免
// 各端各写一份枚举。只读，不触碰任何存储。
func (h *SystemHandler) CapabilityMeta(w http.ResponseWriter, r *http.Request) {
	OK(w, map[string]any{
		"workstations":        core.Workstations,
		"capability_types":    core.CapabilityTypes,
		"prompt_categories":   core.PromptCategories,
		"target_workstations": core.TargetWorkstations,
		"agent_roles":         core.AgentRoles,
		"task_priorities":     core.TaskPriorities,
	})
}
