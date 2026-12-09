package agentgoal

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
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
}

const MaxVerifyFreezes = 2

const MaxBudgetWalls = 2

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
	g.LastReason = "sub-goal advanced: per-sub-goal continuation rounds reset"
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
