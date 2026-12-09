package agentgoal

import "github.com/JulyZ0/chiron-desktop/internal/evidence"

type AcceptanceObligation struct {
	ID      string `json:"id"`
	Verdict string `json:"verdict"`
	Reason  string `json:"reason"`
}

type AcceptanceChange struct {
	Target   string `json:"target"`
	Tool     string `json:"tool,omitempty"`
	Verified bool   `json:"verified"`
	By       string `json:"by,omitempty"`
}

type AcceptanceReport struct {
	Outcome      Outcome                `json:"outcome"`
	Obligations  []AcceptanceObligation `json:"obligations,omitempty"`
	Changes      []AcceptanceChange     `json:"changes,omitempty"`
	Unverified   []string               `json:"unverified,omitempty"`
	FrozenRounds int                    `json:"frozen_rounds,omitempty"`
}

func Acceptance(g Goal, r Report, e *evidence.Collector) AcceptanceReport {
	out := AcceptanceReport{
		Outcome:      r.Outcome,
		Unverified:   append([]string(nil), r.Unverified...),
		FrozenRounds: FrozenRoundsAfter(g, r),
	}
	for _, f := range r.Findings {
		if !f.Obligation.Required {
			continue
		}
		out.Obligations = append(out.Obligations, AcceptanceObligation{
			ID:      f.Obligation.ID,
			Verdict: string(f.Verdict),
			Reason:  f.Reason,
		})
	}
	if e == nil {
		return out
	}
	out.Changes = acceptanceChanges(e)
	return out
}

func acceptanceChanges(e *evidence.Collector) []AcceptanceChange {
	records := e.Records()
	var out []AcceptanceChange
	for i, r := range records {
		if r.Kind != evidence.KindMutation || !r.OK {
			continue
		}
		by := ""
		for _, later := range records[i+1:] {
			if later.Kind == evidence.KindVerification && later.OK {
				by = later.Target
				break
			}
		}
		out = append(out, AcceptanceChange{
			Target:   r.Target,
			Tool:     r.ToolName,
			Verified: by != "",
			By:       by,
		})
	}
	return out
}
