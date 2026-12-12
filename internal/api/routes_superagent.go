package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/engine"
	"github.com/JulyZ0/chiron-desktop/internal/id"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	superagentMaxSessions    = 5
	superagentMinInterval    = 15 * 60
	superagentMaxOnceHorizon = 24 * time.Hour
	superagentKindOnce       = "once"
	superagentKindInterval   = "interval"
	superagentUnsafeMode     = "yolo"
	superagentSafeMode       = "auto"
)

type SuperagentTakeover struct {
	ID                  string     `json:"id"`
	SessionID           string     `json:"session_id"`
	Enabled             bool       `json:"enabled"`
	ScheduleKind        string     `json:"schedule_kind"`
	OnceAt              *time.Time `json:"once_at,omitempty"`
	IntervalSeconds     int        `json:"interval_seconds"`
	ToolsMode           string     `json:"tools_mode"`
	DailyTokenBudget    int        `json:"daily_token_budget"`
	TokensUsedToday     int        `json:"tokens_used_today"`
	BudgetDay           string     `json:"budget_day,omitempty"`
	LastRunAt           *time.Time `json:"last_run_at,omitempty"`
	LastVerdict         string     `json:"last_verdict,omitempty"`
	LastReason          string     `json:"last_reason,omitempty"`
	MeltState           string     `json:"melt_state"`
	MeltReason          string     `json:"melt_reason,omitempty"`
	CooldownUntil       *time.Time `json:"cooldown_until,omitempty"`
	ConsecutiveFailures int        `json:"consecutive_failures"`
	CreatedAt           *time.Time `json:"created_at,omitempty"`
	UpdatedAt           *time.Time `json:"updated_at,omitempty"`
}

type SuperagentSettings struct {
	Enabled        bool       `json:"enabled"`
	MaxSessions    int        `json:"max_sessions"`
	DayTokenBudget int        `json:"day_token_budget"`
	IdleMinutes    int        `json:"idle_minutes"`
	UpdatedAt      *time.Time `json:"updated_at,omitempty"`
}

type SuperagentHandler struct {
	upstreamClient *engine.UpstreamClient
}

func NewSuperagentHandler(pc *engine.UpstreamClient) *SuperagentHandler {
	return &SuperagentHandler{upstreamClient: pc}
}

const superagentTakeoverColumns = `
       id::text, session_id, enabled, schedule_kind, once_at, interval_seconds,
       tools_mode, daily_token_budget, tokens_used_today,
       COALESCE(to_char(budget_day, 'YYYY-MM-DD'), ''),
       last_run_at, COALESCE(last_verdict, ''), COALESCE(last_reason, ''),
       melt_state, COALESCE(melt_reason, ''), cooldown_until,
       consecutive_failures, created_at, updated_at`

const superagentListQuery = `SELECT ` + superagentTakeoverColumns + `
  FROM superagent_takeovers
 WHERE tenant_id = $1 AND user_id = $2
 ORDER BY created_at DESC`

const superagentOneQuery = `SELECT ` + superagentTakeoverColumns + `
  FROM superagent_takeovers
 WHERE tenant_id = $1 AND user_id = $2 AND id::text = $3`

func scanTakeover(sc interface{ Scan(...any) error }) (SuperagentTakeover, error) {
	var t SuperagentTakeover
	err := sc.Scan(
		&t.ID, &t.SessionID, &t.Enabled, &t.ScheduleKind, &t.OnceAt, &t.IntervalSeconds,
		&t.ToolsMode, &t.DailyTokenBudget, &t.TokensUsedToday, &t.BudgetDay,
		&t.LastRunAt, &t.LastVerdict, &t.LastReason,
		&t.MeltState, &t.MeltReason, &t.CooldownUntil,
		&t.ConsecutiveFailures, &t.CreatedAt, &t.UpdatedAt,
	)
	return t, err
}

func validateTakeover(t SuperagentTakeover, now time.Time) []string {
	var errs []string

	if trimSpace(t.SessionID) == "" {
		errs = append(errs, "session_id is required")
	}

	switch t.ScheduleKind {
	case superagentKindOnce:
		if t.OnceAt == nil {
			errs = append(errs, "once_at is required when schedule_kind is 'once'")
		} else {
			at := *t.OnceAt
			if !at.After(now) {
				errs = append(errs, "once_at must be in the future")
			} else if at.Sub(now) > superagentMaxOnceHorizon {
				errs = append(errs, "once_at must be within 24 hours from now")
			}
		}
	case superagentKindInterval:
		if t.IntervalSeconds < superagentMinInterval {
			errs = append(errs, "interval_seconds must be at least 900 (15 minutes)")
		}
	default:
		errs = append(errs, "schedule_kind must be 'once' or 'interval'")
	}

	if t.DailyTokenBudget <= 0 {
		errs = append(errs, "daily_token_budget must be greater than 0")
	}

	return errs
}

func takeoverWarnings(t SuperagentTakeover, siblings []SuperagentTakeover) []string {
	var warns []string

	if trimSpace(t.ToolsMode) == superagentUnsafeMode {
		warns = append(warns, "'yolo' is downgraded to 'auto' during unattended takeover: "+"tools requiring confirmation will suspend for your input instead of running")
	}

	if t.ScheduleKind == superagentKindOnce && t.OnceAt != nil {
		for _, s := range siblings {
			if s.ID == t.ID || !s.Enabled || s.ScheduleKind != superagentKindOnce || s.OnceAt == nil {
				continue
			}
			diff := s.OnceAt.Sub(*t.OnceAt)
			if diff < 0 {
				diff = -diff
			}
			if diff <= 5*time.Minute {
				warns = append(warns, "another takeover ('"+s.SessionID+"') is scheduled within 5 minutes of this one; they may contend for engine capacity")
				break
			}
		}
		if until := t.OnceAt.Sub(time.Now()); until > 0 && until < 2*time.Minute {
			warns = append(warns, "once_at is less than 2 minutes away; the takeover will start almost immediately")
		}
	}

	if t.Enabled && t.DailyTokenBudget > 200_000 {
		warns = append(warns, "per-session daily budget is high; verify the account-level daily budget can cover it")
	}

	return warns
}

func (h *SuperagentHandler) List(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	rows, err := db.GlobalDBManager.Query(r.Context(), superagentListQuery, claims.TenantID, claims.UserID)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "list takeovers failed")
		return
	}
	defer rows.Close()

	items := make([]SuperagentTakeover, 0, 5)
	for rows.Next() {
		t, err := scanTakeover(rows)
		if err != nil {
			slog.Warn("scan takeover", "error", err)
			continue
		}
		items = append(items, t)
	}
	OK(w, items)
}

func (h *SuperagentHandler) Create(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())

	var body SuperagentTakeover
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}
	body.SessionID = trimSpace(body.SessionID)
	body = withTakeoverDefaults(body)

	if errs := validateTakeover(body, time.Now()); len(errs) > 0 {
		validationFailed(w, errs)
		return
	}

	siblings, err := h.listAll(r.Context(), claims.TenantID, claims.UserID)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "load takeovers failed")
		return
	}

	if body.Enabled {
		if n := countEnabled(siblings, ""); n >= superagentMaxSessions {
			validationFailed(w, []string{
				"at most " + itoa(superagentMaxSessions) + " enabled takeovers are allowed; disable or delete one first",
			})
			return
		}
	}

	newID, err := id.UUID()
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "generate id failed")
		return
	}

	_, err = db.GlobalDBManager.Exec(r.Context(),
		`INSERT INTO superagent_takeovers
		   (id, tenant_id, user_id, session_id, enabled, schedule_kind, once_at,
		    interval_seconds, tools_mode, daily_token_budget)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`,
		newID, claims.TenantID, claims.UserID, body.SessionID, body.Enabled,
		body.ScheduleKind, body.OnceAt, body.IntervalSeconds, body.ToolsMode,
		body.DailyTokenBudget)
	if err != nil {
		if isTakeoverUniqueViolation(err) {
			JSON(w, http.StatusConflict, APIResponse{
				Success: false,
				Error:   "a takeover for this session already exists",
			})
			return
		}
		logAndRespond(w, err, http.StatusInternalServerError, "create takeover failed")
		return
	}

	body.ID = newID
	warns := takeoverWarnings(body, siblings)

	saved, err := h.get(r.Context(), claims.TenantID, claims.UserID, newID)
	if err != nil {
		slog.Warn("created takeover but read-back failed", "id", newID, "error", err)
		JSON(w, http.StatusCreated, APIResponse{
			Success: true,
			Data:    map[string]any{"takeover": body, "warnings": warns},
		})
		return
	}
	JSON(w, http.StatusCreated, APIResponse{
		Success: true,
		Data:    map[string]any{"takeover": saved, "warnings": warns},
	})
}

func (h *SuperagentHandler) Update(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	takeoverID := r.PathValue("id")
	if trimSpace(takeoverID) == "" {
		BadRequest(w, "id is required")
		return
	}

	var body struct {
		Enabled          *bool           `json:"enabled"`
		ScheduleKind     *string         `json:"schedule_kind"`
		OnceAt           json.RawMessage `json:"once_at"`
		IntervalSeconds  *int            `json:"interval_seconds"`
		ToolsMode        *string         `json:"tools_mode"`
		DailyTokenBudget *int            `json:"daily_token_budget"`
		ClearMelt        *bool           `json:"clear_melt"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}

	cur, err := h.get(r.Context(), claims.TenantID, claims.UserID, takeoverID)
	if err != nil {
		NotFound(w, "takeover not found")
		return
	}

	merged := cur
	if body.ScheduleKind != nil {
		merged.ScheduleKind = trimSpace(*body.ScheduleKind)
	}
	if len(body.OnceAt) > 0 {
		if string(body.OnceAt) == "null" {
			merged.OnceAt = nil
		} else {
			var at time.Time
			if err := json.Unmarshal(body.OnceAt, &at); err != nil {
				BadRequest(w, "once_at must be an RFC3339 timestamp or null")
				return
			}
			merged.OnceAt = &at
		}
	}
	if body.IntervalSeconds != nil {
		merged.IntervalSeconds = *body.IntervalSeconds
	}
	if body.ToolsMode != nil {
		merged.ToolsMode = trimSpace(*body.ToolsMode)
	}
	if body.DailyTokenBudget != nil {
		merged.DailyTokenBudget = *body.DailyTokenBudget
	}
	if body.Enabled != nil {
		merged.Enabled = *body.Enabled
	}
	merged = withTakeoverDefaults(merged)

	if errs := validateTakeover(merged, time.Now()); len(errs) > 0 {
		validationFailed(w, errs)
		return
	}

	siblings, err := h.listAll(r.Context(), claims.TenantID, claims.UserID)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "load takeovers failed")
		return
	}
	if merged.Enabled {
		if n := countEnabled(siblings, takeoverID); n >= superagentMaxSessions {
			validationFailed(w, []string{
				"at most " + itoa(superagentMaxSessions) + " enabled takeovers are allowed; disable or delete one first",
			})
			return
		}
	}

	sets := []string{
		"enabled = $1", "schedule_kind = $2", "once_at = $3",
		"interval_seconds = $4", "tools_mode = $5", "daily_token_budget = $6",
	}
	args := []any{
		merged.Enabled, merged.ScheduleKind, merged.OnceAt,
		merged.IntervalSeconds, merged.ToolsMode, merged.DailyTokenBudget,
	}
	if body.ClearMelt != nil && *body.ClearMelt {
		sets = append(sets, "melt_state = ''", "melt_reason = NULL", "consecutive_failures = 0")
	}
	args = append(args, claims.TenantID, claims.UserID, takeoverID)

	q := "UPDATE superagent_takeovers SET " + joinComma(sets) + ", updated_at = now()" +
		" WHERE tenant_id = $7 AND user_id = $8 AND id::text = $9"
	if _, err := db.GlobalDBManager.Exec(r.Context(), q, args...); err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "update takeover failed")
		return
	}

	saved, err := h.get(r.Context(), claims.TenantID, claims.UserID, takeoverID)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "read takeover failed")
		return
	}
	OK(w, map[string]any{"takeover": saved, "warnings": takeoverWarnings(merged, siblings)})
}

func (h *SuperagentHandler) Delete(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	takeoverID := r.PathValue("id")
	if trimSpace(takeoverID) == "" {
		BadRequest(w, "id is required")
		return
	}
	if _, err := db.GlobalDBManager.Exec(r.Context(),
		`DELETE FROM superagent_takeovers WHERE tenant_id = $1 AND user_id = $2 AND id::text = $3`,
		claims.TenantID, claims.UserID, takeoverID); err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "delete takeover failed")
		return
	}
	OK(w, map[string]string{"status": "deleted"})
}

func (h *SuperagentHandler) GetSettings(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	s, err := h.loadSettings(r.Context(), claims.TenantID, claims.UserID)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "load settings failed")
		return
	}
	OK(w, s)
}

func (h *SuperagentHandler) PutSettings(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())

	var body SuperagentSettings
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}
	var errs []string
	if body.MaxSessions <= 0 {
		body.MaxSessions = superagentMaxSessions
	}
	if body.MaxSessions > superagentMaxSessions {
		errs = append(errs, "max_sessions must not exceed "+itoa(superagentMaxSessions))
	}
	if body.DayTokenBudget <= 0 {
		errs = append(errs, "day_token_budget must be greater than 0")
	}
	if body.IdleMinutes <= 0 {
		body.IdleMinutes = 10
	}
	if body.IdleMinutes > 120 {
		errs = append(errs, "idle_minutes must not exceed 120")
	}
	if len(errs) > 0 {
		validationFailed(w, errs)
		return
	}

	_, err := db.GlobalDBManager.Exec(r.Context(),
		`INSERT INTO superagent_settings
		   (tenant_id, user_id, enabled, max_sessions, day_token_budget, idle_minutes, updated_at)
		 VALUES ($1,$2,$3,$4,$5,$6, now())
		 ON CONFLICT (tenant_id, user_id) DO UPDATE
		    SET enabled = EXCLUDED.enabled,
		        max_sessions = EXCLUDED.max_sessions,
		        day_token_budget = EXCLUDED.day_token_budget,
		        idle_minutes = EXCLUDED.idle_minutes,
		        updated_at = now()`,
		claims.TenantID, claims.UserID, body.Enabled, body.MaxSessions,
		body.DayTokenBudget, body.IdleMinutes)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "save settings failed")
		return
	}
	OK(w, body)
}

func (h *SuperagentHandler) proxy(w http.ResponseWriter, r *http.Request, path string) {
	if h.upstreamClient == nil {
		InternalError(w, "python engine not available")
		return
	}
	h.upstreamClient.ForwardRequest(w, r, path)
}

func (h *SuperagentHandler) RegisterRoutes(
	mux *http.ServeMux,
	authMW, rlMW func(http.Handler) http.Handler,
) {
	mux.Handle("GET /v1/superagent/takeovers", authMW(rlMW(http.HandlerFunc(h.List))))
	mux.Handle("POST /v1/superagent/takeovers", authMW(rlMW(http.HandlerFunc(h.Create))))
	mux.Handle("PUT /v1/superagent/takeovers/{id}", authMW(rlMW(http.HandlerFunc(h.Update))))
	mux.Handle("DELETE /v1/superagent/takeovers/{id}", authMW(rlMW(http.HandlerFunc(h.Delete))))
	mux.Handle("GET /v1/superagent/settings", authMW(rlMW(http.HandlerFunc(h.GetSettings))))
	mux.Handle("PUT /v1/superagent/settings", authMW(rlMW(http.HandlerFunc(h.PutSettings))))

	mux.Handle("GET /v1/superagent/status", authMW(rlMW(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.proxy(w, r, "/v1/superagent/status")
	}))))
	mux.Handle("POST /v1/superagent/presence", authMW(rlMW(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.proxy(w, r, "/v1/superagent/presence")
	}))))
	mux.Handle("GET /v1/superagent/segment/{session_id}", authMW(rlMW(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.proxy(w, r, "/v1/superagent/segment/"+escSeg(r.PathValue("session_id")))
	}))))
	mux.Handle("POST /v1/superagent/interrupt", authMW(rlMW(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.proxy(w, r, "/v1/superagent/interrupt")
	}))))
}

func (h *SuperagentHandler) listAll(ctx context.Context, tenantID int16, userID string) ([]SuperagentTakeover, error) {
	rows, err := db.GlobalDBManager.Query(ctx, superagentListQuery, tenantID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := make([]SuperagentTakeover, 0, 5)
	for rows.Next() {
		t, err := scanTakeover(rows)
		if err != nil {
			slog.Warn("scan takeover", "error", err)
			continue
		}
		items = append(items, t)
	}
	return items, rows.Err()
}

func (h *SuperagentHandler) get(ctx context.Context, tenantID int16, userID, takeoverID string) (SuperagentTakeover, error) {
	rows, err := db.GlobalDBManager.Query(ctx, superagentOneQuery, tenantID, userID, takeoverID)
	if err != nil {
		return SuperagentTakeover{}, err
	}
	defer rows.Close()
	if !rows.Next() {
		return SuperagentTakeover{}, errors.New("not found")
	}
	return scanTakeover(rows)
}

func (h *SuperagentHandler) loadSettings(ctx context.Context, tenantID int16, userID string) (SuperagentSettings, error) {
	s := SuperagentSettings{
		Enabled:        false,
		MaxSessions:    superagentMaxSessions,
		DayTokenBudget: 600_000,
		IdleMinutes:    10,
	}
	rows, err := db.GlobalDBManager.Query(ctx,
		`SELECT enabled, max_sessions, day_token_budget, idle_minutes, updated_at
		   FROM superagent_settings WHERE tenant_id = $1 AND user_id = $2`,
		tenantID, userID)
	if err != nil {
		return s, err
	}
	defer rows.Close()
	if rows.Next() {
		if err := rows.Scan(&s.Enabled, &s.MaxSessions, &s.DayTokenBudget, &s.IdleMinutes, &s.UpdatedAt); err != nil {
			return s, err
		}
	}
	return s, rows.Err()
}

func withTakeoverDefaults(t SuperagentTakeover) SuperagentTakeover {
	if trimSpace(t.ScheduleKind) == "" {
		t.ScheduleKind = superagentKindInterval
	}
	if t.IntervalSeconds <= 0 && t.ScheduleKind == superagentKindInterval {
		t.IntervalSeconds = 30 * 60
	}
	if trimSpace(t.ToolsMode) == "" {
		t.ToolsMode = superagentSafeMode
	}
	if t.DailyTokenBudget <= 0 {
		t.DailyTokenBudget = 120_000
	}
	return t
}

func countEnabled(items []SuperagentTakeover, excludeID string) int {
	n := 0
	for _, t := range items {
		if t.Enabled && t.ID != excludeID {
			n++
		}
	}
	return n
}

func isTakeoverUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

func validationFailed(w http.ResponseWriter, errs []string) {
	JSON(w, http.StatusUnprocessableEntity, APIResponse{
		Success: false,
		Error:   errs[0],
		Data:    map[string]any{"errors": errs},
	})
}
