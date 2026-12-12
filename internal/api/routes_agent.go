package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/broadcast"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/engine"
	"github.com/JulyZ0/chiron-desktop/internal/session"
)

func rejectSessionBusy(w http.ResponseWriter, msg string) {
	JSONWithRetryable(w, http.StatusBadRequest, CodeSessionBusy, nil, msg, true)
}

func registerAgentRoutes(
	mux *http.ServeMux,
	authMW, rlMW, publicMW, sanitizeMW routeMiddleware,
	submitHandler *SubmitHandler,
	agentSem *SharedSemaphore,
	userSem *UserSemaphorePool,
	eventHub *broadcast.Hub,
	sessionMgr *session.Manager,
	authenticator *auth.Authenticator,
	submitTimeout time.Duration,
	upstreamClient *engine.UpstreamClient,
	redis db.RedisClient,
) {
	mux.Handle("POST /v1/agent/approval", authMW(rlMW(http.HandlerFunc(submitHandler.SubmitApproval))))
	mux.Handle("POST /v1/agent/answer", authMW(rlMW(http.HandlerFunc(submitHandler.SubmitAnswer))))
	mux.Handle("POST /v1/agent/interrupt", authMW(rlMW(http.HandlerFunc(submitHandler.SubmitInterrupt))))
	mux.Handle("POST /v1/agent/steer", authMW(rlMW(http.HandlerFunc(submitHandler.SubmitSteer))))

	mux.Handle("POST /v1/agent/sessions/{session_id}/recover",
		authMW(rlMW(http.HandlerFunc(submitHandler.RecoverSession))))

	// 灰度自检：回答"现在打开 CHIRON_GO_AGENT_LOOP 会怎样"。只读，不写库。
	mux.Handle("GET /v1/agent/loop/selftest",
		authMW(rlMW(http.HandlerFunc(submitHandler.AgentLoopSelfCheckHandler()))))

	if upstreamClient != nil {
		mux.Handle("GET /v1/agent/output-controls",
			authMW(rlMW(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				upstreamClient.ForwardRequest(w, r, "/v1/agent/output-controls")
			}))))
		mux.Handle("POST /v1/agent/refine",
			authMW(rlMW(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				upstreamClient.ForwardRequest(w, r, "/v1/agent/refine")
			}))))

		interactionH := NewInteractionHandler(upstreamClient, sessionMgr)
		mux.Handle("GET /v1/agent/sessions/{session_id}/interactions",
			authMW(rlMW(http.HandlerFunc(interactionH.List))))
		mux.Handle("POST /v1/agent/interactions/{interaction_id}/resolve",
			authMW(rlMW(http.HandlerFunc(interactionH.Resolve))))
		mux.Handle("GET /v1/agent/interactions",
			authMW(rlMW(http.HandlerFunc(interactionH.ListForUser))))
		mux.Handle("GET /v1/agent/interactions/stream",
			authMW(rlMW(UserSSEHandler(eventHub))))

		jobsH := NewJobsHandler(sessionMgr, redis)
		mux.Handle("GET /v1/jobs", authMW(rlMW(http.HandlerFunc(jobsH.List))))
		mux.Handle("GET /v1/jobs/{job_id}", authMW(rlMW(http.HandlerFunc(jobsH.Get))))
		mux.Handle("POST /v1/jobs/{job_id}/kill", authMW(rlMW(http.HandlerFunc(jobsH.Kill))))
	}

	submitHandlerFunc := func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Content     string                   `json:"content"`
			SessionID   string                   `json:"session_id"`
			LLMConfig   map[string]interface{}   `json:"llm_config"`
			Context     map[string]interface{}   `json:"context"`
			Attachments []map[string]interface{} `json:"attachments"`
		}
		if err := DecodeJSON(w, r, &body); err != nil {
			BadRequest(w, "invalid request")
			return
		}
		if strings.TrimSpace(body.Content) == "" && len(body.Attachments) == 0 {
			BadRequest(w, "content is required")
			return
		}
		claims := auth.GetClaims(r.Context())
		if claims == nil {
			Unauthorized(w, ErrAuthRequired)
			return
		}
		userID := claims.UserID
		if rejectIfOverDailyBudget(w, r, claims.TenantID, userID) {
			return
		}

		if sessionMgr != nil && body.SessionID != "" {
			sess, sessErr := sessionMgr.GetSession(r.Context(), body.SessionID)
			if sessErr != nil {
				if !errors.Is(sessErr, session.ErrSessionNotFound) {
					InternalError(w, "session check failed")
					return
				}
			} else if sess == nil || sess.UserID != userID {
				Forbidden(w, "session does not belong to the current user")
				return
			}
		}

		turnLimit := submitTimeout
		goalLimit := time.Duration(0)
		if submitHandler != nil {
			goalLimit = submitHandler.goalTimeout()
		}
		limit := submitChainTimeout(turnLimit, goalLimit)
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), limit)
		var rnd [12]byte
		_, _ = rand.Read(rnd[:])
		runToken := userID + "-" + hex.EncodeToString(rnd[:])
		const sessionBusyMsg = "this session already has a turn in progress (it may be waiting on a sub-agent) — stop it or wait for it to finish"
		releaseRun, runLocked, lockErr := AcquireSessionRunLock(r.Context(), body.SessionID, runToken)
		if lockErr != nil {
			slog.Warn("session run lock degraded to in-process (redis unavailable)",
				"session_id", body.SessionID)
			if _, loaded := sessionCancels.LoadOrStore(body.SessionID, &sessionCancel{userID: userID, cancel: cancel}); loaded {
				cancel()
				rejectSessionBusy(w, sessionBusyMsg)
				return
			}
		} else if !runLocked {
			cancel()
			rejectSessionBusy(w, sessionBusyMsg)
			return
		} else {
			sessionCancels.Store(body.SessionID, &sessionCancel{userID: userID, cancel: cancel})
		}

		releaseSem, ok := agentSem.TryAcquire(r.Context())
		if !ok {
			if releaseRun != nil {
				releaseRun()
			}
			sessionCancels.Delete(body.SessionID)
			cancel()
			TooManyRequests(w)
			return
		}
		releaseUser, userOK := userSem.TryAcquire(r.Context(), smTenant(claims), userID)
		if !userOK {
			releaseSem()
			if releaseRun != nil {
				releaseRun()
			}
			sessionCancels.Delete(body.SessionID)
			cancel()
			TooManyRequests(w)
			return
		}

		var stopHeartbeat func()
		if releaseRun != nil {
			stopHeartbeat = StartSessionRunLockHeartbeat(ctx, body.SessionID, runToken)
		}

		resolveAgentContext(r.Context(), body.Context, claims.TenantID, userID)

		Accepted(w, map[string]string{"status": "accepted", "session_id": body.SessionID})
		runDone := InFlight().Track()
		go func() {
			defer runDone()
			defer releaseUser()
			if releaseRun != nil {
				defer releaseRun()
			}
			if stopHeartbeat != nil {
				defer stopHeartbeat()
			}
			defer releaseSem()
			defer func() {
				if r := recover(); r != nil {
					slog.Error("submit handler panic", "panic", r)
				}
			}()
			defer cancel()
			defer sessionCancels.Delete(body.SessionID)
			submitHandler.HandleSubmit(ctx, userID, body.SessionID, body.Content, body.LLMConfig, body.Context, body.Attachments)
		}()
	}
	submitMW := authMW(rlMW(sanitizeMW(http.HandlerFunc(submitHandlerFunc))))
	mux.Handle("POST /submit", submitMW)
	mux.Handle("POST /v1/agent/submit", submitMW)

	cancelHandlerFunc := func(w http.ResponseWriter, r *http.Request) {
		handleCancel(w, r, sessionMgr)
	}
	cancelMW := authMW(rlMW(http.HandlerFunc(cancelHandlerFunc)))
	mux.Handle("POST /cancel", cancelMW)
	mux.Handle("POST /v1/agent/cancel", cancelMW)

	sseHandler := SSEHandler(eventHub, sessionMgr)
	mux.Handle("GET /events", authMW(rlMW(sseHandler)))
	mux.Handle("GET /v1/events", authMW(rlMW(sseHandler)))
	mux.HandleFunc("GET /ws/device-fs", DeviceFSHandler(deviceHubSingleton, deviceTicketSingleton))
	mux.Handle("POST /v1/device-fs/ticket", authMW(rlMW(http.HandlerFunc(
		DeviceFSTicketHandler(deviceTicketSingleton, authenticator)))))
}
