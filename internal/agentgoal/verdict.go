package agentgoal

import (
	"fmt"
	"sort"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/evidence"
)

type Verdict string

const (
	Satisfied    Verdict = "satisfied"
	Unsatisfied  Verdict = "unsatisfied"
	Owed         Verdict = "owed"
	Unverifiable Verdict = "unverifiable"
	Stale        Verdict = "stale"
)

type Outcome string

const (
	Completed  Outcome = "completed"
	Incomplete Outcome = "incomplete"
	Failed     Outcome = "failed"
	Blocked    Outcome = "blocked"
	None       Outcome = "none"
)

type class string

const (
	classNoError    class = "no-error"
	classAnswered   class = "answered"
	classVerified   class = "verified-changes"
	classProgress   class = "goal-progress"
	classBudget     class = "budget"
	classModelClaim class = "model-claim"
)

type Obligation struct {
	ID          string `json:"id"`
	Description string `json:"description"`
	Required    bool   `json:"required"`
	Class       class  `json:"-"`
}

type Finding struct {
	Obligation Obligation `json:"obligation"`
	Verdict    Verdict    `json:"verdict"`
	Reason     string     `json:"reason"`
	Evidence   []string   `json:"evidence,omitempty"`
}

type Signals struct {
	HasError     bool
	ErrorMessage string
	HasAnswer    bool
	Cancelled    bool
	Truncated    bool
	BudgetAxis   string
	Pending      []string
}

type Report struct {
	Outcome    Outcome   `json:"outcome"`
	Findings   []Finding `json:"findings"`
	Reasons    []string  `json:"reasons,omitempty"`
	BudgetAxis string    `json:"budget_axis,omitempty"`
	Pending    []string  `json:"pending,omitempty"`
	Unverified []string  `json:"unverified,omitempty"`
	// Mutations 是截至本轮的工作区改动数（证据累计值）。
	//
	// 续跑判断用它识别"还有真活儿在做"：改动数在涨就说明这一轮不是空转，
	// 不能因为欠项文字没变就判定没有进展。
	Mutations int `json:"mutations,omitempty"`
}

func (r Report) Complete() bool {
	return r.Outcome == Completed || r.Outcome == None
}

func Evaluate(e *evidence.Collector, sig Signals) Report {
	if sig.Cancelled {
		return BlockedReport("turn ended with an explicit cancellation")
	}
	if sig.Truncated {
		return Report{
			Outcome: Incomplete,
			Reasons: []string{
				"truncated: the turn hit the per-turn deadline; the workspace may hold unverified changes",
			},
			Pending:    append([]string(nil), sig.Pending...),
			Unverified: unverifiedTargets(e),
		}
	}
	obligations := derive(e, sig)
	if len(obligations) == 0 {
		return Report{Outcome: None}
	}

	findings := make([]Finding, 0, len(obligations))
	for _, ob := range obligations {
		findings = append(findings, judge(ob, e, sig))
	}
	sort.SliceStable(findings, func(i, j int) bool {
		if findings[i].Obligation.Required != findings[j].Obligation.Required {
			return findings[i].Obligation.Required
		}
		return findings[i].Obligation.ID < findings[j].Obligation.ID
	})

	outcome := summarize(findings)
	var reasons []string
	if outcome != Completed && outcome != None {
		for _, f := range findings {
			if f.Obligation.Required && f.Verdict != Satisfied {
				reasons = append(reasons, fmt.Sprintf("%s: %s", f.Obligation.ID, f.Reason))
			}
		}
	}
	return Report{
		Outcome:    outcome,
		Findings:   findings,
		Reasons:    reasons,
		BudgetAxis: sig.BudgetAxis,
		Pending:    append([]string(nil), sig.Pending...),
		Unverified: unverifiedTargets(e),
		Mutations:  mutationCount(e),
	}
}

// mutationCount 返回证据里累计的改动数（e 为 nil 时 0）。
func mutationCount(e *evidence.Collector) int {
	if e == nil {
		return 0
	}
	return len(e.Mutations())
}

func unverifiedTargets(e *evidence.Collector) []string {
	if e == nil {
		return nil
	}
	seen := make(map[string]struct{})
	var out []string
	for _, r := range e.UnverifiedMutations() {
		target := strings.TrimSpace(r.Target)
		if target == "" {
			continue
		}
		if _, ok := seen[target]; ok {
			continue
		}
		seen[target] = struct{}{}
		out = append(out, target)
	}
	sort.Strings(out)
	return out
}

func derive(e *evidence.Collector, sig Signals) []Obligation {
	var obs []Obligation

	if sig.BudgetAxis == "" {
		obs = append(obs, Obligation{
			ID:          "no-error",
			Description: "The turn must not end on an engine error.",
			Required:    true,
			Class:       classNoError,
		})
	} else {
		obs = append(obs, Obligation{
			ID:          "budget-continuation",
			Description: "A budget-exhausted segment must be continued by a fresh segment.",
			Required:    true,
			Class:       classBudget,
		})
	}

	if e != nil && len(e.Mutations()) > 0 {
		obs = append(obs, Obligation{
			ID:          "verified-changes",
			Description: "Every change to the workspace must be followed by a successful verification.",
			Required:    true,
			Class:       classVerified,
		})
	}

	if len(sig.Pending) > 0 {
		obs = append(obs, Obligation{
			ID:          "goal-progress",
			Description: "Every item still open on the task list must be finished or dropped explicitly.",
			Required:    true,
			Class:       classProgress,
		})
	}

	obs = append(obs, Obligation{
		ID:          "answered",
		Description: "The turn must produce a non-empty answer.",
		Required:    true,
		Class:       classAnswered,
	})
	return obs
}

func judge(ob Obligation, e *evidence.Collector, sig Signals) Finding {
	f := Finding{Obligation: ob}
	switch ob.Class {
	case classNoError:
		if sig.HasError {
			f.Verdict = Unsatisfied
			f.Reason = nonEmpty(sig.ErrorMessage, "engine reported an error")
		} else {
			f.Verdict = Satisfied
			f.Reason = "no engine error observed"
		}
	case classAnswered:
		if sig.HasAnswer {
			f.Verdict = Satisfied
			f.Reason = "a non-empty answer was produced"
		} else {
			f.Verdict = Owed
			f.Reason = "no answer was produced"
		}
	case classVerified:
		if e == nil {
			f.Verdict = Unverifiable
			f.Reason = "no evidence collector attached"
			break
		}
		unverified := e.UnverifiedMutations()
		if len(unverified) == 0 {
			f.Verdict = Satisfied
			f.Reason = "every change was followed by a successful verification"
			for _, v := range e.Verifications() {
				f.Evidence = append(f.Evidence, v.ToolCallID)
			}
			break
		}
		f.Verdict = Owed
		f.Reason = fmt.Sprintf("%d change(s) were not followed by a successful verification", len(unverified))
		for _, m := range unverified {
			if m.ToolCallID != "" {
				f.Evidence = append(f.Evidence, m.ToolCallID)
			}
		}
	case classProgress:
		f.Verdict = Owed
		f.Reason = fmt.Sprintf("%d item(s) on the task list are still open: %s",
			len(sig.Pending), strings.Join(sig.Pending, "; "))
	case classBudget:
		f.Verdict = Owed
		f.Reason = fmt.Sprintf("the segment stopped on the %s budget; a fresh segment must carry on",
			nonEmpty(sig.BudgetAxis, "unknown"))
	case classModelClaim:
		f.Verdict = Owed
		f.Reason = "model-declared criterion has no host evidence yet"
	default:
		f.Verdict = Unverifiable
		f.Reason = "unknown obligation class"
	}
	return f
}

func summarize(findings []Finding) Outcome {
	var anyUnsatisfied, anyOwed, anyUnverifiable bool
	for _, f := range findings {
		if !f.Obligation.Required {
			continue
		}
		switch f.Verdict {
		case Unsatisfied:
			anyUnsatisfied = true
		case Owed:
			anyOwed = true
		case Unverifiable, Stale:
			anyUnverifiable = true
		}
	}
	switch {
	case anyUnsatisfied:
		return Failed
	case anyOwed:
		return Incomplete
	case anyUnverifiable:
		return Incomplete
	default:
		return Completed
	}
}

func BlockedReport(reason string) Report {
	return Report{
		Outcome: Blocked,
		Reasons: []string{nonEmpty(reason, "turn did not end naturally")},
	}
}

func nonEmpty(s, fallback string) string {
	if strings.TrimSpace(s) == "" {
		return fallback
	}
	return strings.TrimSpace(s)
}
