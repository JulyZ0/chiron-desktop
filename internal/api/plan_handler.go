package api

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/id"
	"github.com/JulyZ0/chiron-desktop/internal/session"
)

type PlanHandler struct {
	rdb        db.RedisClient
	sessionMgr *session.Manager
}

func NewPlanHandler(rdb db.RedisClient, sm *session.Manager) *PlanHandler {
	return &PlanHandler{rdb: rdb, sessionMgr: sm}
}

func (h *PlanHandler) authorize(w http.ResponseWriter, r *http.Request) (*auth.Claims, string, bool) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return nil, "", false
	}
	sessionID := strings.TrimSpace(r.PathValue("id"))
	if sessionID == "" {
		BadRequest(w, "id is required")
		return nil, "", false
	}
	if h.sessionMgr != nil {
		s, err := h.sessionMgr.GetSession(r.Context(), sessionID)
		if status, msg := sessionOwnershipVerdict(s, err, claims.UserID); status != 0 {
			if status == http.StatusServiceUnavailable {
				slog.Error("session ownership check failed; refusing to serve plan state",
					"session_id", sessionID, "user_id", claims.UserID, "error", err)
			}
			JSON(w, status, APIResponse{Success: false, Error: msg})
			return nil, "", false
		}
	}
	return claims, sessionID, true
}

type planResponse struct {
	Plan *Plan     `json:"plan"`
	Diff *PlanDiff `json:"diff,omitempty"`
}

func (h *PlanHandler) GetPlan(w http.ResponseWriter, r *http.Request) {
	_, sessionID, ok := h.authorize(w, r)
	if !ok {
		return
	}
	plan, err := loadPlan(r.Context(), h.rdb, sessionID)
	if err != nil {
		h.failStore(w, "load plan", sessionID, err)
		return
	}
	OK(w, planResponse{Plan: plan})
}

type revisePlanRequest struct {
	PlanID  string `json:"plan_id"`
	Content string `json:"content"`
	TurnID  string `json:"turn_id"`
}

func (h *PlanHandler) RevisePlan(w http.ResponseWriter, r *http.Request) {
	_, sessionID, ok := h.authorize(w, r)
	if !ok {
		return
	}
	var req revisePlanRequest
	if err := DecodeJSON(w, r, &req); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}
	if strings.TrimSpace(req.Content) == "" {
		BadRequest(w, "content is required")
		return
	}
	planID := strings.TrimSpace(req.PlanID)
	if planID == "" {
		if generated, err := id.UUID(); err == nil {
			planID = generated
		}
	}
	if planID == "" {
		InternalError(w, "failed to allocate plan id")
		return
	}

	previous, err := loadPlan(r.Context(), h.rdb, sessionID)
	if err != nil {
		h.failStore(w, "load plan before revise", sessionID, err)
		return
	}
	next, err := revisePlan(r.Context(), h.rdb, sessionID, planID, req.Content)
	if err != nil {
		h.failStore(w, "revise plan", sessionID, err)
		return
	}
	if req.TurnID != "" {
		next.TurnID = req.TurnID
		if err := savePlan(r.Context(), h.rdb, *next); err != nil {
			h.failStore(w, "save plan turn id", sessionID, err)
			return
		}
	}

	var diff *PlanDiff
	if previous != nil {
		d := diffPlans(previous.Content, next.Content)
		diff = &d
	} else {
		d := diffPlans("", next.Content)
		diff = &d
	}
	OK(w, planResponse{Plan: next, Diff: diff})
}

type decidePlanRequest struct {
	Revision int    `json:"revision"`
	Action   string `json:"action"`
}

func (h *PlanHandler) DecidePlan(w http.ResponseWriter, r *http.Request) {
	_, sessionID, ok := h.authorize(w, r)
	if !ok {
		return
	}
	planID := strings.TrimSpace(r.PathValue("plan_id"))
	if planID == "" {
		BadRequest(w, "plan_id is required")
		return
	}
	var req decidePlanRequest
	if err := DecodeJSON(w, r, &req); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}
	action := strings.TrimSpace(req.Action)
	if action != "approve" && action != "reject" {
		BadRequest(w, "action must be approve or reject")
		return
	}
	if req.Revision <= 0 {
		BadRequest(w, "revision must be positive")
		return
	}

	result, err := decidePlan(r.Context(), h.rdb, sessionID, planID, action, req.Revision)
	if err != nil {
		h.failStore(w, "decide plan", sessionID, err)
		return
	}
	switch result {
	case planDecideOK:
		plan, loadErr := loadPlan(r.Context(), h.rdb, sessionID)
		if loadErr != nil {
			h.failStore(w, "load plan after decide", sessionID, loadErr)
			return
		}
		OK(w, planResponse{Plan: plan})
	case planDecideNotFound:
		NotFound(w, "plan not found")
	case planDecideRevisionMismatch:
		current, _ := loadPlan(r.Context(), h.rdb, sessionID)
		JSON(w, http.StatusConflict, APIResponse{
			Success: false,
			Error:   "plan revision changed, please review the latest draft",
			Code:    "plan_revision_conflict",
			Data:    planResponse{Plan: current},
		})
	}
}

func (h *PlanHandler) failStore(w http.ResponseWriter, op, sessionID string, err error) {
	if errors.Is(err, errPlanStoreUnavailable) {
		slog.Warn("plan store unavailable", "op", op, "session", sessionID)
	} else {
		slog.Error("plan store operation failed", "op", op, "session", sessionID, "error", err)
	}
	JSON(w, http.StatusServiceUnavailable, APIResponse{
		Success: false,
		Error:   "plan store unavailable, please retry",
		Code:    "plan_store_unavailable",
	})
}

func (h *PlanHandler) PlanApprovalEpoch(w http.ResponseWriter, r *http.Request) {
	_, sessionID, ok := h.authorize(w, r)
	if !ok {
		return
	}
	epoch, err := approveEpoch(r.Context(), h.rdb, sessionID)
	if err != nil {
		h.failStore(w, "approve epoch", sessionID, err)
		return
	}
	OK(w, map[string]any{"epoch": epoch})
}
