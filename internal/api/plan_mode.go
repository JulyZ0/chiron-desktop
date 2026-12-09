package api

const (
	PlanPhasePlanning         = "planning"
	PlanPhaseAwaitingApproval = "awaiting_approval"
	PlanPhaseExecuting        = "executing"
	PlanPhaseDone             = "done"
)

var validPlanPhases = map[string]bool{
	PlanPhasePlanning:         true,
	PlanPhaseAwaitingApproval: true,
	PlanPhaseExecuting:        true,
	PlanPhaseDone:             true,
}

func normalizePlanPhase(raw string) (string, bool) {
	if raw == "" {
		return "", true
	}
	if validPlanPhases[raw] {
		return raw, true
	}
	return "", false
}
