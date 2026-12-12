package api

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	ctxcondense "github.com/JulyZ0/chiron-desktop/internal/context"
	"github.com/JulyZ0/chiron-desktop/internal/engine"
	"github.com/JulyZ0/chiron-desktop/internal/session"
)

const branchCondenseTimeout = 120 * time.Second

// maxCondenseSourceMessages 与 Python 的 MAX_SOURCE_MESSAGES 一致。
const maxCondenseSourceMessages = 400

// localCondense 是本地上下文压缩的摘要器；为 nil 时压缩走引擎。
//
// 用包级原子值而不是改函数签名：`condenseBranchAsync` 是异步 goroutine，
// 调用点分散在分支创建流程里，改签名会牵动一连串调用方；而这里本来就
// 只有一个全局能力开关。
var localCondense atomic.Value // 存 ctxcondense.CondenseSummaryFunc

// SetLocalCondense 注入本地摘要器（router 装配时调用）。
func SetLocalCondense(fn ctxcondense.CondenseSummaryFunc) {
	if fn == nil {
		localCondense = atomic.Value{}
		return
	}
	localCondense.Store(fn)
}

func localCondenseFunc() ctxcondense.CondenseSummaryFunc {
	loaded := localCondense.Load()
	if loaded == nil {
		return nil
	}
	fn, _ := loaded.(ctxcondense.CondenseSummaryFunc)
	return fn
}

func BranchConversationHandler(sessionMgr *session.Manager, upstreamClient *engine.UpstreamClient) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		claims := auth.GetClaims(r.Context())
		if claims == nil {
			Unauthorized(w, ErrAuthRequired)
			return
		}
		sessionID := strings.TrimSpace(r.PathValue("id"))
		if sessionID == "" {
			BadRequest(w, "session id is required")
			return
		}

		var body struct {
			FromIndex     int    `json:"from_index"`
			KeepTail      *int   `json:"keep_tail"`
			Mode          string `json:"mode"`
			Title         string `json:"title"`
			IncludeFuture bool   `json:"include_future"`
		}
		if err := DecodeJSON(w, r, &body); err != nil {
			BadRequest(w, "invalid request")
			return
		}
		if body.FromIndex <= 0 {
			BadRequest(w, "from_index must be greater than 0")
			return
		}
		if body.Mode != "" && body.Mode != "condense" && body.Mode != "truncate" {
			BadRequest(w, "mode must be condense or truncate")
			return
		}
		if body.KeepTail != nil && *body.KeepTail < 0 {
			BadRequest(w, "keep_tail must not be negative")
			return
		}

		res, err := sessionMgr.BranchSession(r.Context(), sessionID, claims.UserID, session.BranchOptions{
			Title:     body.Title,
			FromIndex: body.FromIndex,
			KeepTail:  body.KeepTail,
			Mode:      body.Mode,
		})
		if err != nil {
			slog.Warn("branch conversation failed", "session", sessionID, "error", err)
			JSON(w, http.StatusBadRequest, APIResponse{
				Success: false,
				Error:   "cannot branch this conversation: " + err.Error(),
			})
			return
		}
		slog.Info("conversation branched",
			"source", sessionID, "new", res.SessionID,
			"mode", res.BranchMode, "state", res.BranchState, "copied", res.Copied)

		if res.Condensed {
			condenseBranchAsync(upstreamClient, sessionMgr, res.SessionID, res.ParentSessionID, res.BranchFromSeq, res.KeepTail)
		}

		JSON(w, http.StatusCreated, APIResponse{
			Success: true,
			Data: map[string]interface{}{
				"session_id":        res.SessionID,
				"parent_session_id": res.ParentSessionID,
				"branch_from_seq":   res.BranchFromSeq,
				"branch_mode":       res.BranchMode,
				"branch_state":      res.BranchState,
				"copied":            res.Copied,
				"condensed":         res.Condensed,
			},
		})
	}
}

func BranchRetryHandler(sessionMgr *session.Manager, upstreamClient *engine.UpstreamClient) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		claims := auth.GetClaims(r.Context())
		if claims == nil {
			Unauthorized(w, ErrAuthRequired)
			return
		}
		sessionID := strings.TrimSpace(r.PathValue("id"))
		if sessionID == "" {
			BadRequest(w, "session id is required")
			return
		}

		info, err := sessionMgr.GetBranchInfo(r.Context(), sessionID)
		if err != nil {
			NotFound(w, "branch not found")
			return
		}
		if info.UserID != "" && claims.UserID != "" && info.UserID != claims.UserID {
			NotFound(w, "branch not found")
			return
		}
		if info.BranchMode != "condense" {
			BadRequest(w, "only condensed branches can be retried")
			return
		}
		if info.ParentSessionID == "" {
			BadRequest(w, "branch has no parent session to re-condense")
			return
		}
		if info.BranchState == "pending" {
			JSON(w, http.StatusConflict, APIResponse{
				Success: false,
				Error:   "condense already in progress",
			})
			return
		}

		reset, err := sessionMgr.ResetBranchStateForRetry(r.Context(), sessionID)
		if err != nil {
			slog.Warn("branch retry reset failed", "session", sessionID, "error", err)
			JSON(w, http.StatusInternalServerError, APIResponse{
				Success: false,
				Error:   "cannot reset branch state: " + err.Error(),
			})
			return
		}
		if !reset {
			JSON(w, http.StatusConflict, APIResponse{
				Success: false,
				Error:   "condense already in progress",
			})
			return
		}

		condenseBranchAsync(upstreamClient, sessionMgr, sessionID, info.ParentSessionID, info.BranchFromSeq, info.KeepTail)
		slog.Info("branch condense retried", "session", sessionID, "source", info.ParentSessionID)
		JSON(w, http.StatusAccepted, APIResponse{
			Success: true,
			Data: map[string]interface{}{
				"session_id":   sessionID,
				"branch_mode":  info.BranchMode,
				"branch_state": "pending",
			},
		})
	}
}

func condenseBranchAsync(
	upstreamClient *engine.UpstreamClient,
	sessionMgr *session.Manager,
	sessionID, srcSessionID string,
	fromIndex, keepTail int,
) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), branchCondenseTimeout)
		defer cancel()

		summary := ""
		degraded := false
		localUsed := false
		if summarizer := localCondenseFunc(); summarizer != nil {
			// 本地压缩：直接读会话消息，失败也只是降级（提取式摘要）。
			summary = condenseLocally(ctx, sessionMgr, srcSessionID, fromIndex, keepTail, summarizer)
			localUsed = summary != ""
		}
		if summary == "" {
			if upstreamClient == nil {
				slog.Warn("branch condense skipped: engine client unavailable", "session", sessionID)
				_, _ = sessionMgr.MarkBranchState(ctx, sessionID, "failed")
				return
			}

			var resp struct {
				Summary        string `json:"summary"`
				Condensed      bool   `json:"condensed"`
				Degraded       bool   `json:"degraded"`
				Reason         string `json:"reason"`
				SourceMessages int    `json:"source_messages"`
			}
			body := map[string]any{
				"session_id":        srcSessionID,
				"from_index":        fromIndex,
				"keep_tail":         keepTail,
				"include_future":    false,
				"target_session_id": sessionID,
			}
			if err := upstreamClient.PostJSON(ctx, "/v1/context/condense", body, &resp); err != nil {
				slog.Warn("branch condense request failed", "session", sessionID, "error", err)
				_, _ = sessionMgr.MarkBranchState(ctx, sessionID, "failed")
				return
			}
			summary = strings.TrimSpace(resp.Summary)
			degraded = resp.Degraded
		}
		if summary == "" {
			if _, err := sessionMgr.MarkBranchState(ctx, sessionID, "ready"); err != nil {
				slog.Warn("branch condense mark ready failed", "session", sessionID, "error", err)
			}
			return
		}

		wrote, err := sessionMgr.AppendBranchSummary(ctx, sessionID, summary)
		if err != nil {
			slog.Warn("branch summary persist failed", "session", sessionID, "error", err)
			_, _ = sessionMgr.MarkBranchState(ctx, sessionID, "failed")
			return
		}
		slog.Info("branch condensed",
			"session", sessionID, "source", srcSessionID,
			"chars", len(summary), "degraded", degraded, "local", localUsed, "wrote", wrote)
	}()
}

// condenseLocally 用本地摘要器压缩。返回空串表示"没压出东西"，调用方回退引擎。
//
// 消息来源是会话存储（`sessionMgr.GetMessages`），而不是 Python 侧的
// `from_index` SQL 窗口：`from_index` 表达的是"保留到源会话第几条"，
// 这里按它截断消息列表，语义等价。
func condenseLocally(ctx context.Context, sessionMgr *session.Manager,
	srcSessionID string, fromIndex, keepTail int,
	summarizer ctxcondense.CondenseSummaryFunc) string {

	if sessionMgr == nil || srcSessionID == "" {
		return ""
	}
	limit := fromIndex
	if limit <= 0 {
		limit = maxCondenseSourceMessages
	}
	rows, err := sessionMgr.GetMessages(ctx, srcSessionID, limit)
	if err != nil {
		slog.Warn("branch condense: 读取源会话失败，回退引擎", "session", srcSessionID, "error", err)
		return ""
	}
	// 存储层通常按时间正序返回；压缩要求同样顺序。
	messages := make([]ctxcondense.CondenseMessage, 0, len(rows))
	for _, row := range rows {
		messages = append(messages, ctxcondense.CondenseMessage{
			Role:    row.Role,
			Content: row.Content,
		})
	}
	if len(messages) > limit {
		messages = messages[:limit]
	}

	result := ctxcondense.CondenseMessages(ctxcondense.CondenseRequest{
		Messages: messages,
		KeepTail: keepTail,
	}, summarizer)
	if !result.Condensed || strings.TrimSpace(result.Summary) == "" {
		return ""
	}
	slog.Info("branch condense: 本地压缩完成", "session", srcSessionID,
		"detail", ctxcondense.DescribeCondenseResult(result))
	return strings.TrimSpace(result.Summary)
}
