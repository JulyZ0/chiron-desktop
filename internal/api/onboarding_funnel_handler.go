package api

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/db"
)

type onboardingFunnelStep struct {
	Step           string  `json:"step"`
	Completed      int     `json:"completed"`
	Skipped        int     `json:"skipped"`
	Pending        int     `json:"pending"`
	CompletionRate float64 `json:"completion_rate"`
	SkipRate       float64 `json:"skip_rate"`
}

func buildOnboardingFunnel(entered, finished int, counts map[string][3]int) ([]onboardingFunnelStep, float64) {
	steps := make([]onboardingFunnelStep, 0, len(onboardingSteps))
	for _, name := range onboardingSteps {
		c := counts[name]
		step := onboardingFunnelStep{
			Step:      name,
			Completed: c[0],
			Skipped:   c[1],
			Pending:   c[2],
		}
		if entered > 0 {
			step.CompletionRate = float64(step.Completed) / float64(entered)
			step.SkipRate = float64(step.Skipped) / float64(entered)
		}
		steps = append(steps, step)
	}
	finishedRate := 0.0
	if entered > 0 {
		finishedRate = float64(finished) / float64(entered)
	}
	return steps, finishedRate
}

func (h *AdminHandler) GetOnboardingFunnel(w http.ResponseWriter, r *http.Request) {
	if db.GlobalDBManager == nil {
		InternalError(w, "database unavailable")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	var entered int
	if err := db.GlobalDBManager.QueryRow(ctx,
		`SELECT COUNT(DISTINCT user_id) FROM user_onboarding`).Scan(&entered); err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "load onboarding funnel failed")
		return
	}

	rows, err := db.GlobalDBManager.Query(ctx,
		`SELECT step,
		        COUNT(*) FILTER (WHERE completed_at IS NOT NULL)::int,
		        COUNT(*) FILTER (WHERE completed_at IS NULL AND skipped_at IS NOT NULL)::int,
		        COUNT(*) FILTER (WHERE completed_at IS NULL AND skipped_at IS NULL)::int
		   FROM user_onboarding
		  GROUP BY step`)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "load onboarding funnel failed")
		return
	}
	defer rows.Close()

	counts := make(map[string][3]int, len(onboardingSteps))
	for rows.Next() {
		var step string
		var completed, skipped, pending int
		if err := rows.Scan(&step, &completed, &skipped, &pending); err != nil {
			logAndRespond(w, err, http.StatusInternalServerError, "scan onboarding funnel failed")
			return
		}
		counts[step] = [3]int{completed, skipped, pending}
	}
	if err := rows.Err(); err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "iterate onboarding funnel failed")
		return
	}

	steps, finishedRate := buildOnboardingFunnel(entered, 0, counts)

	var finished int
	if err := db.GlobalDBManager.QueryRow(ctx,
		`SELECT COUNT(*)::int FROM (
		     SELECT user_id
		       FROM user_onboarding
		      GROUP BY user_id
		     HAVING COUNT(*) FILTER (WHERE completed_at IS NULL AND skipped_at IS NULL) = 0
		        AND COUNT(*) >= 1
		 ) t`).Scan(&finished); err != nil {
		slog.Warn("onboarding funnel: finished count failed", "error", err)
		finished = 0
	}
	if entered > 0 {
		finishedRate = float64(finished) / float64(entered)
	}

	OK(w, map[string]interface{}{
		"entered":             entered,
		"finished":            finished,
		"finished_rate":       finishedRate,
		"steps":               steps,
		"steps_order":         onboardingSteps,
		"finished_definition": "all steps completed or skipped",
		"entered_definition":  "users having any row in user_onboarding",
	})
}
