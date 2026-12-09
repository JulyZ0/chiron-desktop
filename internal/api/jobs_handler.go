package api

import (
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/engine"
	"github.com/JulyZ0/chiron-desktop/internal/session"
	"github.com/JulyZ0/chiron-desktop/internal/tools"
)

var jobIDRe = regexp.MustCompile(`^job_[a-f0-9]{6,32}$`)

type JobsHandler struct {
	pythonClient *engine.PythonClient
	sessionMgr   *session.Manager
	// redis 用于读作业列表（索引、元信息、结果都在 Redis 里）。
	//
	// 不走 pythonClient 的那两个方法（Get / Kill）仍然要引擎，
	// 因为它们是写路径（输出流、信号）。
	redis db.RedisClient
}

func NewJobsHandler(pythonClient *engine.PythonClient, sessionMgr *session.Manager, redis db.RedisClient) *JobsHandler {
	return &JobsHandler{pythonClient: pythonClient, sessionMgr: sessionMgr, redis: redis}
}

func (h *JobsHandler) require(w http.ResponseWriter, r *http.Request) (string, string, bool) {
	claims := auth.GetClaims(r.Context())
	if claims == nil || claims.UserID == "" {
		Unauthorized(w, "authentication required")
		return "", "", false
	}
	sessionID := r.URL.Query().Get("session_id")
	if sessionID == "" {
		BadRequest(w, "session_id is required")
		return "", "", false
	}
	if !ensureSessionOwner(r.Context(), w, h.sessionMgr, sessionID, claims.UserID) {
		return "", "", false
	}
	return sessionID, claims.UserID, true
}

// List 返回一个会话的作业列表。
//
// **Go 原生**——不再走 `pythonClient.GetJSON("/internal/jobs?session_id=...")`。
//
// 数据源是 Redis（`job:index:{sid}` 的 sorted set + `job:meta:*` /
// `job:result:*`），与 Python 的 `_list_jobs` 同一份存储。
// 解码与装配用 `internal/tools` 里已有的纯函数，所以本次新增的
// 只有「读 Redis」那一段。
//
// **没有进程内回退**：Python 在 Redis 不可用时会退到它自己的
// `_jobs` 字典，Go 侧没有那张表——作业由引擎进程执行，Go 只读它们的
// 持久记录。
func (h *JobsHandler) List(w http.ResponseWriter, r *http.Request) {
	sessionID, _, ok := h.require(w, r)
	if !ok {
		return
	}

	limit := tools.JobListDefaultLimit
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if parsed, parseErr := strconv.Atoi(raw); parseErr == nil {
			limit = parsed
		}
	}

	entries, err := loadJobListFromRedis(r.Context(), h.redis, sessionID, limit)
	if err != nil {
		// **Redis 不可用与 DB 不可用同级**，都是 503
		if errors.Is(err, errRedisUnavailable) {
			ServiceUnavailable(w, "redis unavailable")
			return
		}
		InternalError(w, "jobs list failed")
		return
	}

	OK(w, tools.BuildJobList(entries, sessionID))
}

// Get 返回一条作业的输出。
//
// **Go 原生**——不再走 `pythonClient.GetJSON("/internal/jobs/{id}")`。
//
// 两道校验与 Python 的路由层一致：
//
//  1. 作业归属不是当前会话 → 404（不暴露存在性）
//  2. 查不到输出（未知作业）→ 404
func (h *JobsHandler) Get(w http.ResponseWriter, r *http.Request) {
	sessionID, _, ok := h.require(w, r)
	if !ok {
		return
	}
	jobID := r.PathValue("job_id")
	if !jobIDRe.MatchString(jobID) {
		BadRequest(w, "invalid job id")
		return
	}

	ctx := r.Context()

	// **归属校验**：空归属表示不知道，不报 404（与 Python 一致：
	// 只有归属非空且不匹配才拒）
	if owner := loadJobSessionID(ctx, h.redis, jobID); owner != "" && owner != sessionID {
		NotFound(w, "job not found")
		return
	}

	view := loadJobOutput(ctx, h.redis, jobID)
	if view.Error != "" {
		NotFound(w, view.Error)
		return
	}
	OK(w, view.AsDict())
}

// Kill 请求取消一条作业。
//
// **Go 原生**——不再走 `pythonClient.PostJSON("/internal/jobs/{id}/kill")`。
//
// 错误到 HTTP 状态码的映射与 Python 的路由层一致：
//
//	"unknown job"       → 404
//	"already finished"  → 409
//	其他（kill failed）   → 500
func (h *JobsHandler) Kill(w http.ResponseWriter, r *http.Request) {
	sessionID, _, ok := h.require(w, r)
	if !ok {
		return
	}
	jobID := r.PathValue("job_id")
	if !jobIDRe.MatchString(jobID) {
		BadRequest(w, "invalid job id")
		return
	}

	ctx := r.Context()

	if owner := loadJobSessionID(ctx, h.redis, jobID); owner != "" && owner != sessionID {
		NotFound(w, "job not found")
		return
	}

	outcome := requestJobKill(ctx, h.redis, jobID)
	if outcome.Error != "" {
		switch {
		case strings.Contains(outcome.Error, "unknown job"):
			NotFound(w, outcome.Error)
		case strings.Contains(outcome.Error, "already finished"):
			// **409 没有专用辅助函数**，用 JSONWithCode
			JSONWithCode(w, http.StatusConflict, CodeInvalidRequest, nil, outcome.Error)
		default:
			InternalError(w, outcome.Error)
		}
		return
	}
	OK(w, map[string]any{"job_id": outcome.JobID, "status": outcome.Status})
}
