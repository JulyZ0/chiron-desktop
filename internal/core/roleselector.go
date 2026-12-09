// Package core 实现智能体角色的画像、技能匹配与任务路由。
//
// 这是从 python-engine/app/core/ 迁移过来的纯逻辑层。
// 能力注册表的执行器（工具/LLM）需要真实运行时，尚未迁移。
package core

import (
	"fmt"
	"sort"
	"strings"
)

// 智能体角色。对应 agent_skill_selector.py:14-23。
const (
	// AgentRoleResearcher 负责信息收集与研究。
	AgentRoleResearcher = "researcher"
	// AgentRoleCoder 负责代码生成与功能实现。
	AgentRoleCoder = "coder"
	// AgentRoleReviewer 负责代码审查与质量保证。
	AgentRoleReviewer = "reviewer"
	// AgentRolePlanner 负责任务规划与拆解。
	AgentRolePlanner = "planner"
	// AgentRoleOrchestrator 负责整体协调与决策。
	AgentRoleOrchestrator = "orchestrator"
	// AgentRoleAnalyst 负责数据分析与报告。
	AgentRoleAnalyst = "analyst"
	// AgentRoleTechnician 负责文件与命令操作。
	AgentRoleTechnician = "technician"
	// AgentRoleDocumenter 负责文档编写。
	AgentRoleDocumenter = "documenter"
)

// 工位类型。对应 capabilities.py 的 WorkstationType。
const (
	// WorkstationKnowledge 是知识库工位。
	WorkstationKnowledge = "knowledge"
	// WorkstationSkill 是技能工位。
	WorkstationSkill = "skill"
	// WorkstationAgent 是智能体工位。
	WorkstationAgent = "agent"
	// WorkstationDialogue 是对话工位。
	WorkstationDialogue = "dialogue"
	// WorkstationPlugin 是插件工位。
	//
	// **第五个工位**：我第一版只写了四个，因为
	// `agent_skill_selector.py` 只用到四个。而
	// `capabilities.py` 的 `WorkstationType` 有五个——两个文件
	// 共用同一个枚举，只看一个会漏。
	WorkstationPlugin = "plugin"
)

// AgentRoles 是全部角色的有序列表。
//
// **按 `preload_default_roles` 的注册顺序**：研究 → 编码 → 审查 →
// 规划 → 编排 → 分析 → 技术 → 文档。
var AgentRoles = []string{
	AgentRoleResearcher, AgentRoleCoder, AgentRoleReviewer, AgentRolePlanner,
	AgentRoleOrchestrator, AgentRoleAnalyst, AgentRoleTechnician, AgentRoleDocumenter,
}

// IsKnownAgentRole 判断角色名是否合法。
func IsKnownAgentRole(role string) bool {
	for _, known := range AgentRoles {
		if role == known {
			return true
		}
	}
	return false
}

// RoleProfile 是一条角色画像。
type RoleProfile struct {
	RoleID      string
	Name        string
	Description string

	AllowedWorkstations   []string
	PreferredCapabilities []string
	ForbiddenCapabilities []string

	CanCollaborateWith []string
	LeaderRoles        []string
	FollowerRoles      []string

	Version string
	Tags    []string
}

// AgentContext 是一个智能体的运行上下文。
type AgentContext struct {
	AgentID         string
	Role            string
	TenantID        int64
	TaskDescription string

	Memory     map[string]any
	SharedData map[string]any

	ExecutionLog []map[string]any

	CurrentTask string
	Status      string

	CreatedAt float64
	// **UpdatedAt 为零表示从未更新**。
	UpdatedAt float64
}

// NewAgentContext 构造一个智能体上下文。
//
// 对应 `AgentContext` 的字段缺省值。**三处值得注意**：
//
//	status      → "pending"
//	created_at  → 调用方传（源实现是 `time.time()`）
//	updated_at  → **0**
//	memory / shared_data / execution_log → 空集合不是 nil
//
// `updated_at = 0` 表示「从未更新」，与创建时间区分开。
func NewAgentContext(agentID, role string, tenantID int64,
	taskDescription string, createdAt float64) AgentContext {
	return AgentContext{
		AgentID:         agentID,
		Role:            role,
		TenantID:        tenantID,
		TaskDescription: taskDescription,
		Memory:          map[string]any{},
		SharedData:      map[string]any{},
		ExecutionLog:    []map[string]any{},
		Status:          "pending",
		CreatedAt:       createdAt,
		UpdatedAt:       0,
	}
}

// Dict 转成对外字典。
func (c AgentContext) Dict() map[string]any {
	log := make([]any, 0, len(c.ExecutionLog))
	for _, entry := range c.ExecutionLog {
		log = append(log, entry)
	}
	out := map[string]any{
		"agent_id":         c.AgentID,
		"role":             c.Role,
		"tenant_id":        c.TenantID,
		"task_description": c.TaskDescription,
		"memory":           c.Memory,
		"shared_data":      c.SharedData,
		"execution_log":    log,
		"status":           c.Status,
		"created_at":       c.CreatedAt,
		"updated_at":       c.UpdatedAt,
	}
	// **current_task 只在有值时出现**
	if c.CurrentTask != "" {
		out["current_task"] = c.CurrentTask
	}
	return out
}

// ---------- 角色推断 ----------

// roleKeywordRule 是一条关键词规则。
type roleKeywordRule struct {
	roles    []string
	keywords []string
}

// roleKeywordRules 是角色推断的关键词表。
//
// **顺序即输出顺序**：不是按关键词在文本里出现的先后，而是按这张
// 表的顺序。所以「写一个分析报告的代码」会得到
// `[analyst, coder, reviewer]`——分析在前，因为它的规则在表里靠前。
//
// **「代码」一次触发两个角色**：`coder` 与 `reviewer`。这是源实现的
// 隐含假设——写代码就该有人审查。
var roleKeywordRules = []roleKeywordRule{
	{
		roles:    []string{AgentRoleAnalyst},
		keywords: []string{"分析", "analyze", "报告", "report"},
	},
	{
		// **一次两个角色**
		roles:    []string{AgentRoleCoder, AgentRoleReviewer},
		keywords: []string{"代码", "code", "写", "implement"},
	},
	{
		roles:    []string{AgentRoleResearcher},
		keywords: []string{"研究", "research", "搜索", "search"},
	},
	{
		roles:    []string{AgentRolePlanner},
		keywords: []string{"计划", "plan", "规划", "拆解"},
	},
	{
		roles:    []string{AgentRoleDocumenter},
		keywords: []string{"生成", "generate", "创建", "create"},
	},
}

// InferAgentRoles 从任务描述推断需要哪些角色。
//
// 对应 `_infer_roles`。**两个细节**：
//
//  1. 描述**先小写**再匹配——英文关键词大小写不敏感
//  2. **一个关键词都没命中时返回 `[orchestrator]`**
//
// 第 2 步的兜底是一个「总得有人干」的选择：一个描述不清的任务
// 交给编排者去判断，比返回空列表让调用方无从下手要好。
//
// **不做去重**：如果文本里同时出现「分析」与「报告」，analyst 会被
// 加**一次**（因为在同一条规则里）；但两条不同规则不会产生重复的
// 角色，因为每条规则的角色集互不相同。
func InferAgentRoles(taskDescription string) []string {
	text := strings.ToLower(taskDescription)

	roles := make([]string, 0, 4)
	for _, rule := range roleKeywordRules {
		matched := false
		for _, keyword := range rule.keywords {
			if strings.Contains(text, keyword) {
				matched = true
				break
			}
		}
		if matched {
			roles = append(roles, rule.roles...)
		}
	}

	if len(roles) == 0 {
		return []string{AgentRoleOrchestrator}
	}
	return roles
}

// ---------- 协调计划 ----------

// CoordinationPlan 是一份多角色协调计划。
type CoordinationPlan struct {
	// ExecutionOrder 是角色的执行顺序。
	ExecutionOrder []string
	// Dependencies 是每个角色依赖哪些角色。
	Dependencies map[string][]string
}

// Dict 转成对外字典。
func (p CoordinationPlan) Dict() map[string]any {
	dependencies := make(map[string]any, len(p.Dependencies))
	for role, deps := range p.Dependencies {
		list := make([]any, 0, len(deps))
		for _, dep := range deps {
			list = append(list, dep)
		}
		dependencies[role] = list
	}
	order := make([]any, 0, len(p.ExecutionOrder))
	for _, role := range p.ExecutionOrder {
		order = append(order, role)
	}
	return map[string]any{
		"execution_order": order,
		"dependencies":    dependencies,
	}
}

// BuildCoordinationPlan 构造一份协调计划。
//
// 对应 `_generate_coordination_plan`。**纯链式**：
//
//	execution_order = [r0, r1, r2, ...]
//	dependencies[r0] = []
//	dependencies[rN] = [r(N-1)]
//
// 每个角色只依赖**紧邻的前一个**。这让并行执行不可能，但换来一个
// 完全可预测的顺序——对「让几个角色依次处理同一件事」这个场景，
// 可预测比并行更重要。
//
// 一个空角色列表得到空计划（不报错）。
func BuildCoordinationPlan(roles []string) CoordinationPlan {
	plan := CoordinationPlan{
		ExecutionOrder: make([]string, 0, len(roles)),
		Dependencies:   make(map[string][]string, len(roles)),
	}

	for index, role := range roles {
		plan.ExecutionOrder = append(plan.ExecutionOrder, role)
		if index > 0 {
			plan.Dependencies[role] = []string{roles[index-1]}
		} else {
			plan.Dependencies[role] = []string{}
		}
	}
	return plan
}

// ---------- 技能匹配 ----------

// MatchableCapability 是一条可被匹配的能力。
type MatchableCapability struct {
	CapabilityID string
	Name         string
	// CallCount 是历史调用次数，用于排序。
	CallCount int
}

// MergeMatchedCapabilities 合并偏好能力与搜索到的能力。
//
// 对应 `match_skills` 里的合并段。**四步**：
//
//  1. **偏好能力全部保留**（按给定顺序）
//  2. 搜索到的：**已在偏好里则跳过**
//  3. 搜索到的：**在禁止列表里则跳过**
//  4. **全部按 `CallCount` 降序排序**，取前 `topK`
//
// 第 4 步是这里最容易被误读的地方：排序作用于**全部**结果，
// 包括偏好能力。所以 `preferred_capabilities` 只保证「被包含」，
// **不保证顺序**。
//
// 一个偏好能力如果从未被调用过（`CallCount` 为 0），会被搜索结果
// 里常用的那些挤到后面。源实现如此。
//
// `topK <= 0` 时按 0 处理（返回空）。
func MergeMatchedCapabilities(preferred, searched []MatchableCapability,
	forbidden []string, topK int) []MatchableCapability {

	matched := make([]MatchableCapability, 0, len(preferred)+len(searched))
	seen := make(map[string]struct{}, len(preferred)+len(searched))

	// **1. 偏好优先**
	for _, capability := range preferred {
		if _, exists := seen[capability.CapabilityID]; exists {
			continue
		}
		seen[capability.CapabilityID] = struct{}{}
		matched = append(matched, capability)
	}

	// **2/3. 搜索的：去重 + 排除禁止**
	forbiddenSet := make(map[string]struct{}, len(forbidden))
	for _, id := range forbidden {
		forbiddenSet[id] = struct{}{}
	}

	for _, capability := range searched {
		if _, exists := seen[capability.CapabilityID]; exists {
			continue
		}
		if _, banned := forbiddenSet[capability.CapabilityID]; banned {
			continue
		}
		seen[capability.CapabilityID] = struct{}{}
		matched = append(matched, capability)
	}

	// **4. 按调用次数降序**
	//
	// 用稳定排序 + 次序键，让同调用次数的条目保持插入顺序——
	// 那让偏好能力在同分时排在前面。
	order := make(map[string]int, len(matched))
	for index, capability := range matched {
		order[capability.CapabilityID] = index
	}
	sort.SliceStable(matched, func(i, j int) bool {
		if matched[i].CallCount != matched[j].CallCount {
			return matched[i].CallCount > matched[j].CallCount
		}
		return order[matched[i].CapabilityID] < order[matched[j].CapabilityID]
	})

	if topK <= 0 {
		return []MatchableCapability{}
	}
	if len(matched) > topK {
		return matched[:topK]
	}
	return matched
}

// MatchSkillsForRole 为一条角色画像挑选技能。
//
// 对应 `match_skills`。**三步**：
//
//  1. 取偏好能力（按 ID 从能力库里找，找不到的跳过）
//  2. 搜索（调用方传入搜索结果；源实现用第一个允许的工位过滤）
//  3. 合并
//
// 第二个参数 `lookup` 是能力查询的注入点：源实现是
// `registry.get_by_id`。
func MatchSkillsForRole(profile RoleProfile, searched []MatchableCapability,
	lookup func(capabilityID string) (MatchableCapability, bool),
	topK int) []MatchableCapability {

	preferred := make([]MatchableCapability, 0, len(profile.PreferredCapabilities))
	for _, id := range profile.PreferredCapabilities {
		if capability, found := lookup(id); found {
			preferred = append(preferred, capability)
		}
	}
	return MergeMatchedCapabilities(preferred, searched,
		profile.ForbiddenCapabilities, topK)
}

// PreferredWorkstation 返回画像允许的第一个工位。
//
// 对应 `profile.allowed_workstations[0] if profile.allowed_workstations else None`。
//
// 返回 `("", false)` 表示不限定工位。
//
// **只取第一个**：搜索只按一个工位过滤。源实现如此——一个角色允许
// 多个工位时，搜索只在最优先的那个里找。偏好能力不受这个限制。
func PreferredWorkstation(profile RoleProfile) (string, bool) {
	if len(profile.AllowedWorkstations) == 0 {
		return "", false
	}
	return profile.AllowedWorkstations[0], true
}

// ---------- 推荐结果 ----------

// RoleSkillEntry 是一个角色的技能条目。
type RoleSkillEntry struct {
	CapabilityID string
	Name         string
	UsageCount   int
}

// RoleRecommendation 是一次角色技能推荐的完整结果。
type RoleRecommendation struct {
	RecommendedRoles []string
	// RoleSkillMapping 是角色 → 技能列表。
	RoleSkillMapping map[string][]RoleSkillEntry
	CoordinationPlan CoordinationPlan
}

// Dict 转成对外字典。
func (r RoleRecommendation) Dict() map[string]any {
	roles := make([]any, 0, len(r.RecommendedRoles))
	for _, role := range r.RecommendedRoles {
		roles = append(roles, role)
	}

	mapping := make(map[string]any, len(r.RoleSkillMapping))
	for role, entries := range r.RoleSkillMapping {
		list := make([]any, 0, len(entries))
		for _, entry := range entries {
			list = append(list, map[string]any{
				"capability_id": entry.CapabilityID,
				"name":          entry.Name,
				"usage_count":   entry.UsageCount,
			})
		}
		mapping[role] = list
	}

	return map[string]any{
		"recommended_roles":  roles,
		"role_skill_mapping": mapping,
		"coordination_plan":  r.CoordinationPlan.Dict(),
	}
}

// ---------- 描述 ----------

// DescribeAgentRoles 返回角色列表的一行描述。
func DescribeAgentRoles(roles []string) string {
	if len(roles) == 0 {
		return "agent roles: none"
	}
	return fmt.Sprintf("agent roles: %d (%s)", len(roles), strings.Join(roles, ", "))
}

// DescribeCoordinationPlan 返回协调计划的一行描述。
func DescribeCoordinationPlan(plan CoordinationPlan) string {
	return fmt.Sprintf("coordination plan: %d step(s), chain dependencies",
		len(plan.ExecutionOrder))
}

// DescribeMatchedCapabilities 返回匹配结果的一行描述。
//
// **不含能力名称**：只报数量与前几个 ID。
func DescribeMatchedCapabilities(matched []MatchableCapability) string {
	if len(matched) == 0 {
		return "matched capabilities: none"
	}
	ids := make([]string, 0, 3)
	for index, capability := range matched {
		if index >= 3 {
			break
		}
		ids = append(ids, capability.CapabilityID)
	}
	return fmt.Sprintf("matched capabilities: %d (top: %s)",
		len(matched), strings.Join(ids, ", "))
}

// DescribeRoleProfile 返回画像的一行描述。
func DescribeRoleProfile(profile RoleProfile) string {
	return fmt.Sprintf("role profile: %s (%s) v%s, %d preferred, %d forbidden",
		profile.RoleID, profile.Name, profile.Version,
		len(profile.PreferredCapabilities), len(profile.ForbiddenCapabilities))
}
