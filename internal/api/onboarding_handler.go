package api

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
)

const (
	OnboardingStepTrialCredit  = "trial_credit"
	OnboardingStepDefaultModel = "default_model"
	OnboardingStepFirstMessage = "first_message"
)

var onboardingSteps = []string{
	OnboardingStepTrialCredit,
	OnboardingStepDefaultModel,
	OnboardingStepFirstMessage,
}

func isOnboardingStep(s string) bool {
	for _, v := range onboardingSteps {
		if v == s {
			return true
		}
	}
	return false
}

type OnboardingStepState struct {
	Step        string     `json:"step"`
	Status      string     `json:"status"`
	CompletedAt *time.Time `json:"completed_at,omitempty"`
	SkippedAt   *time.Time `json:"skipped_at,omitempty"`
}

type OnboardingHandler struct{}

func NewOnboardingHandler() *OnboardingHandler { return &OnboardingHandler{} }

func (h *OnboardingHandler) RegisterRoutes(mux *http.ServeMux, authMW, rlMW routeMiddleware) {
	mux.Handle("GET /v1/onboarding", authMW(rlMW(http.HandlerFunc(h.GetStatus))))
	mux.Handle("POST /v1/onboarding/step", authMW(rlMW(http.HandlerFunc(h.CompleteStep))))
}

func (h *OnboardingHandler) GetStatus(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, "not authenticated")
		return
	}

	states, err := loadOnboardingStates(r.Context(), claims.UserID)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "load onboarding failed")
		return
	}

	OK(w, h.buildPayload(claims.UserID, states))
}

func (h *OnboardingHandler) CompleteStep(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, "not authenticated")
		return
	}

	var body struct {
		Step    string `json:"step"`
		Skipped bool   `json:"skipped"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}
	if !isOnboardingStep(body.Step) {
		BadRequest(w, "unknown onboarding step")
		return
	}

	var exists int
	if err := db.GlobalDBManager.QueryRow(r.Context(),
		`SELECT COUNT(*) FROM user_onboarding WHERE user_id = $1`, claims.UserID).Scan(&exists); err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "load onboarding failed")
		return
	}
	if exists == 0 {
		BadRequest(w, "onboarding not started for this user")
		return
	}

	completed := !body.Skipped
	_, err := db.GlobalDBManager.Exec(r.Context(),
		`INSERT INTO user_onboarding (user_id, step, completed_at, skipped_at, updated_at)
		 VALUES ($1, $2,
		         CASE WHEN $3 THEN now() ELSE NULL END,
		         CASE WHEN $3 THEN NULL ELSE now() END,
		         now())
		 ON CONFLICT (user_id, step) DO UPDATE
		    SET completed_at = COALESCE(user_onboarding.completed_at, EXCLUDED.completed_at),
		        skipped_at   = CASE
		                         WHEN user_onboarding.completed_at IS NOT NULL THEN user_onboarding.skipped_at
		                         WHEN EXCLUDED.completed_at IS NOT NULL THEN NULL
		                         ELSE COALESCE(user_onboarding.skipped_at, EXCLUDED.skipped_at)
		                       END,
		        updated_at   = now()`,
		claims.UserID, body.Step, completed)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "save onboarding step failed")
		return
	}

	states, err := loadOnboardingStates(r.Context(), claims.UserID)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "load onboarding failed")
		return
	}
	OK(w, h.buildPayload(claims.UserID, states))
}

func loadOnboardingStates(ctx context.Context, userID string) (map[string]OnboardingStepState, error) {
	rows, err := db.GlobalDBManager.Query(ctx,
		`SELECT step, completed_at, skipped_at FROM user_onboarding WHERE user_id = $1`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[string]OnboardingStepState, len(onboardingSteps))
	for rows.Next() {
		var step string
		var completedAt, skippedAt *time.Time
		if err := rows.Scan(&step, &completedAt, &skippedAt); err != nil {
			return nil, err
		}
		out[step] = OnboardingStepState{
			Step:        step,
			Status:      onboardingStatus(completedAt, skippedAt),
			CompletedAt: completedAt,
			SkippedAt:   skippedAt,
		}
	}
	return out, rows.Err()
}

func onboardingStatus(completedAt, skippedAt *time.Time) string {
	switch {
	case completedAt != nil:
		return "completed"
	case skippedAt != nil:
		return "skipped"
	default:
		return "pending"
	}
}

func (h *OnboardingHandler) buildPayload(userID string, states map[string]OnboardingStepState) map[string]interface{} {
	steps := make([]OnboardingStepState, 0, len(onboardingSteps))
	finished := true
	for _, name := range onboardingSteps {
		st, ok := states[name]
		if !ok {
			st = OnboardingStepState{Step: name, Status: "pending"}
		}
		if st.Status == "pending" {
			finished = false
		}
		steps = append(steps, st)
	}

	trial := map[string]interface{}{
		"already_granted": true,
	}

	return map[string]interface{}{
		"eligible": len(states) > 0,
		"finished": finished,
		"steps":    steps,
		"trial":    trial,
	}
}

func StartOnboarding(ctx context.Context, userID string) {
	if db.GlobalDBManager == nil || userID == "" {
		return
	}
	for _, step := range onboardingSteps {
		if _, err := db.GlobalDBManager.Exec(ctx,
			`INSERT INTO user_onboarding (user_id, step) VALUES ($1, $2)
			 ON CONFLICT (user_id, step) DO NOTHING`, userID, step); err != nil {
			slog.Warn("onboarding: init failed", "user", userID, "step", step, "error", err)
			return
		}
	}
}
