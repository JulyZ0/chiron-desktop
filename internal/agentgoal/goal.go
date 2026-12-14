package agentgoal

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
)

type GoalStatus string

const (
	GoalActive    GoalStatus = "active"
	GoalCompleted GoalStatus = "completed"
	GoalBlocked   GoalStatus = "blocked"
	GoalAbandoned GoalStatus = "abandoned"
)

type Goal struct {
	ID                  string        `json:"id"`
	SessionID           string        `json:"session_id"`
	Description         string        `json:"description"`
	Status              GoalStatus    `json:"status"`
	RoundsUsed          int           `json:"rounds_used"`
	MaxRounds           int           `json:"max_rounds"`
	TotalRounds         int           `json:"total_rounds"`
	MaxTotalRounds      int           `json:"max_total_rounds"`
	SubGoal             string        `json:"sub_goal,omitempty"`
	UpdatedAt           int64         `json:"updated_at"`
	Items               []SubGoalItem `json:"items,omitempty"`
	LastReason          string        `json:"last_reason,omitempty"`
	BudgetAxis          string        `json:"budget_axis,omitempty"`
	BudgetWalls         int           `json:"budget_walls,omitempty"`
	VerifyFrozen        int           `json:"verify_frozen,omitempty"`
	VerifyFrozenTargets []string      `json:"verify_frozen_targets,omitempty"`
	// RepeatReason 是上一轮"欠什么"的指纹，RepeatRounds 是它连续出现的轮数。
	// 两者一起构成进展判断：同样的欠项一直不变，续跑就不可能改变结果。
	RepeatReason string `json:"repeat_reason,omitempty"`
	RepeatRounds int    `json:"repeat_rounds,omitempty"`
}

const MaxVerifyFreezes = 2

const MaxBudgetWalls = 2

// MaxRepeatRounds 是"欠项完全没变"时允许的连续续跑轮数。
//
// 没有这个上限时，只要模型的答复一直为空，续跑就会一路烧到轮数预算：
// 实测一句普通提问会打出 20 轮、19 条 goal_continuation 与 20 条
// completion，用户看到的就是无限刷屏的「本轮未完成」。3 轮足够吸收偶发
// 抖动（限流、一次空补全），再多就是纯浪费。
const MaxRepeatRounds = 3

const DefaultGoalRounds = 20

const DefaultMaxTotalRounds = 200

func (g Goal) EffectiveMaxRounds() int {
	if g.MaxRounds > 0 {
		return g.MaxRounds
	}
	return DefaultGoalRounds
}

func (g Goal) EffectiveMaxTotalRounds() int {
	if g.MaxTotalRounds > 0 {
		return g.MaxTotalRounds
	}
	return DefaultMaxTotalRounds
}

type SubGoalItem struct {
	Content string
	Status  string
}

func SubGoalOf(items []SubGoalItem) string {
	pick := ""
	for _, it := range items {
		if strings.EqualFold(strings.TrimSpace(it.Status), "in_progress") {
			pick = it.Content
			break
		}
	}
	if pick == "" {
		for _, it := range items {
			if !strings.EqualFold(strings.TrimSpace(it.Status), "completed") {
				pick = it.Content
				break
			}
		}
	}
	pick = strings.TrimSpace(pick)
	if pick == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(pick))
	return hex.EncodeToString(sum[:6])
}

func PendingOf(items []SubGoalItem) []string {
	var out []string
	for _, it := range items {
		if strings.EqualFold(strings.TrimSpace(it.Status), "completed") {
			continue
		}
		content := strings.TrimSpace(it.Content)
		if content == "" {
			continue
		}
		out = append(out, content)
	}
	return out
}

func (g Goal) PendingItems() []string {
	return PendingOf(g.Items)
}

func (g Goal) SetItems(items []SubGoalItem) Goal {
	if len(items) == 0 {
		return g
	}
	g.Items = append([]SubGoalItem(nil), items...)
	return BeginRound(g, SubGoalOf(items))
}

func BeginRound(g Goal, subGoal string) Goal {
	if subGoal == "" || subGoal == g.SubGoal {
		return g
	}
	g.SubGoal = subGoal
	g.RoundsUsed = 0
	// 推进到新的子目标就是进展，欠项指纹跟着重置。
	g.RepeatReason = ""
	g.RepeatRounds = 0
	g.LastReason = "sub-goal advanced: per-sub-goal continuation rounds reset"
	return g
}

// StartTurn 清空"连续无进展"计数。
//
// goal 会跨轮持久化（24h TTL），但用户发新消息是一次新的开始：上一轮
// 残留的欠项指纹不能算在这一轮的账上，否则新提问可能在第 1 轮就被判成
// "已经连续 3 轮没进展"而直接停下。
func (g Goal) StartTurn() Goal {
	g.RepeatReason = ""
	g.RepeatRounds = 0
	return g
}

func NewGoal(id, sessionID, description string, now int64) Goal {
	return Goal{
		ID:          id,
		SessionID:   sessionID,
		Description: description,
		Status:      GoalActive,
		UpdatedAt:   now,
	}
}

func Advance(g Goal, report Report, now int64) (Goal, bool) {
	g.UpdatedAt = now
	switch report.Outcome {
	case Completed, None:
		g.Status = GoalCompleted
		g.LastReason = "host evidence satisfied every obligation"
		return g, false

	case Failed:
		g.Status = GoalBlocked
		g.LastReason = "turn failed: " + firstReason(report)
		return g, false

	case Blocked:
		g.Status = GoalAbandoned
		g.LastReason = "turn ended without a conclusion (cancelled or truncated)"
		return g, false

	case Incomplete:
		g.RoundsUsed++
		g.TotalRounds++
		if advanceVerifyFreeze(&g, report) {
			g.Status = GoalBlocked
			g.LastReason = fmt.Sprintf(
				"%d change(s) were still unverified after %d consecutive round(s): %s; run a verification before continuing",
				len(report.Unverified), g.VerifyFrozen, strings.Join(report.Unverified, ", "))
			return g, false
		}
		if axis := report.BudgetAxis; axis != "" {
			if axis == g.BudgetAxis {
				g.BudgetWalls++
			} else {
				g.BudgetAxis = axis
				g.BudgetWalls = 1
			}
			if g.BudgetWalls >= MaxBudgetWalls {
				g.Status = GoalBlocked
				g.LastReason = fmt.Sprintf(
					"the %s budget was exhausted %d rounds in a row; continuing needs a higher limit",
					axis, g.BudgetWalls)
				return g, false
			}
		} else {
			g.BudgetAxis = ""
			g.BudgetWalls = 0
		}
		// 进展判断：欠项一模一样就没有续跑的理由。
		// 放在 verify-freeze 与 budget 墙之后——那两个有更具体的诊断，
		// 并且各自的阈值更低（2 轮），会先命中。
		if fingerprint := owedFingerprint(report); fingerprint == g.RepeatReason {
			g.RepeatRounds++
		} else {
			g.RepeatReason = fingerprint
			g.RepeatRounds = 1
		}
		if g.RepeatRounds >= MaxRepeatRounds {
			g.Status = GoalBlocked
			g.LastReason = fmt.Sprintf(
				"no progress in %d consecutive rounds — the same obligations are still open: %s; stopped instead of retrying the same turn",
				g.RepeatRounds, firstReason(report))
			return g, false
		}
		if g.RoundsUsed >= g.EffectiveMaxRounds() {
			g.Status = GoalBlocked
			g.LastReason = "sub-goal continuation budget exhausted: " + firstReason(report)
			return g, false
		}
		if g.TotalRounds >= g.EffectiveMaxTotalRounds() {
			g.Status = GoalBlocked
			g.LastReason = "task continuation budget exhausted: " + firstReason(report)
			return g, false
		}
		g.Status = GoalActive
		g.LastReason = "continuing: " + firstReason(report)
		return g, true
	}

	g.LastReason = "unknown turn outcome: " + string(report.Outcome)
	return g, false
}

func advanceVerifyFreeze(g *Goal, report Report) bool {
	if len(report.Unverified) == 0 {
		g.VerifyFrozen = 0
		g.VerifyFrozenTargets = nil
		return false
	}
	g.VerifyFrozen = FrozenRoundsAfter(*g, report)
	g.VerifyFrozenTargets = append([]string(nil), report.Unverified...)
	return g.VerifyFrozen >= MaxVerifyFreezes
}

func FrozenRoundsAfter(g Goal, r Report) int {
	if len(r.Unverified) == 0 {
		return 0
	}
	return g.VerifyFrozen + 1
}

func (g Goal) Terminal() bool {
	return g.Status == GoalCompleted || g.Status == GoalBlocked || g.Status == GoalAbandoned
}

func firstReason(report Report) string {
	if len(report.Reasons) > 0 {
		return report.Reasons[0]
	}
	return string(report.Outcome)
}

// owedFingerprint 把"这一轮还欠什么、做了多少活"压成一个稳定指纹。
//
// 只看欠项与改动量，不看措辞顺序：同样的欠项重复出现、而改动数也没涨，
// 说明续跑没有改变任何事实，再跑一轮也不会。排序是为了让 reasons /
// unverified 的顺序漂移（例如 findings 排序变化）不被误判成"有进展"。
//
// 改动数（Mutations）必须计入：模型可能连续几轮都在真实改代码但没写总结，
// 那种情况欠项文字不变、却绝对不该被判成空转。
func owedFingerprint(report Report) string {
	parts := make([]string, 0, len(report.Reasons)+len(report.Unverified)+len(report.Pending)+2)
	parts = append(parts, "outcome="+string(report.Outcome))
	parts = append(parts, fmt.Sprintf("mutations=%d", report.Mutations))
	reasons := append([]string(nil), report.Reasons...)
	sort.Strings(reasons)
	for _, reason := range reasons {
		parts = append(parts, "reason="+reason)
	}
	unverified := append([]string(nil), report.Unverified...)
	sort.Strings(unverified)
	for _, target := range unverified {
		parts = append(parts, "unverified="+target)
	}
	pending := append([]string(nil), report.Pending...)
	sort.Strings(pending)
	for _, item := range pending {
		parts = append(parts, "pending="+item)
	}
	return strings.Join(parts, "\n")
}
