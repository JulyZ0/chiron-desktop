package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/id"
	"github.com/JulyZ0/chiron-desktop/internal/scoop"
)

// ScoopHandler 提供私有 Scoop 的管理 API。
//
// 安装/更新/初始化都是异步任务：立即返回 job_id 与 manifest 预览，
// 客户端轮询 /v1/system/scoop/jobs/{id}。所有写操作要求 admin:write。
type ScoopHandler struct {
	service *scoop.Service
	jobs    sync.Map
}

func NewScoopHandler() *ScoopHandler {
	return &ScoopHandler{}
}

func (h *ScoopHandler) svc() *scoop.Service {
	if h.service != nil {
		return h.service
	}
	return sharedScoopService()
}

func (h *ScoopHandler) RegisterRoutes(mux *http.ServeMux, authMW, rlMW routeMiddleware) {
	read := func(handler http.HandlerFunc) http.Handler {
		return authMW(rlMW(RequirePermission(auth.PermAdminRead)(handler)))
	}
	write := func(handler http.HandlerFunc) http.Handler {
		return authMW(rlMW(RequirePermission(auth.PermAdminWrite)(handler)))
	}
	mux.Handle("GET /v1/system/scoop/status", read(http.HandlerFunc(h.Status)))
	mux.Handle("POST /v1/system/scoop/bootstrap", write(http.HandlerFunc(h.Bootstrap)))
	mux.Handle("GET /v1/system/scoop/search", read(http.HandlerFunc(h.Search)))
	mux.Handle("GET /v1/system/scoop/search/remote", read(http.HandlerFunc(h.RemoteSearch)))
	mux.Handle("GET /v1/system/scoop/preview", read(http.HandlerFunc(h.Preview)))
	mux.Handle("GET /v1/system/scoop/apps", read(http.HandlerFunc(h.Apps)))
	mux.Handle("POST /v1/system/scoop/install", write(http.HandlerFunc(h.Install)))
	mux.Handle("DELETE /v1/system/scoop/apps/{app}", write(http.HandlerFunc(h.Uninstall)))
	mux.Handle("POST /v1/system/scoop/apps/{app}/update", write(http.HandlerFunc(h.Update)))
	mux.Handle("POST /v1/system/scoop/apps/{app}/hold", write(http.HandlerFunc(h.SetHold)))
	mux.Handle("GET /v1/system/scoop/buckets", read(http.HandlerFunc(h.Buckets)))
	mux.Handle("PUT /v1/system/scoop/buckets", write(http.HandlerFunc(h.UpdateBuckets)))
	mux.Handle("POST /v1/system/scoop/prune", write(http.HandlerFunc(h.Prune)))
	mux.Handle("POST /v1/system/scoop/cleanup", write(http.HandlerFunc(h.Cleanup)))
	mux.Handle("POST /v1/system/scoop/rescan", write(http.HandlerFunc(h.Rescan)))
	mux.Handle("GET /v1/system/scoop/jobs/{id}", read(http.HandlerFunc(h.Job)))
	mux.Handle("GET /v1/system/scoop/jobs/{id}/log", read(http.HandlerFunc(h.JobLog)))
}

type scoopJob struct {
	mu         sync.Mutex
	ID         string
	Action     string
	App        string
	Version    string
	Status     string
	Error      string
	Partial    bool
	Notes      []string
	Preview    *scoop.Preview
	StartedAt  time.Time
	FinishedAt *time.Time
	// Log 收集子进程输出，供 /jobs/{id}/log 流式读取。
	Log *scoop.LogBuffer
}

func (j *scoopJob) snapshot() map[string]any {
	j.mu.Lock()
	defer j.mu.Unlock()
	out := map[string]any{
		"id":         j.ID,
		"action":     j.Action,
		"app":        j.App,
		"version":    j.Version,
		"status":     j.Status,
		"error":      j.Error,
		"started_at": j.StartedAt,
		"log_lines":  j.Log.Len(),
	}
	if j.Preview != nil {
		out["preview"] = j.Preview
	}
	if j.FinishedAt != nil {
		out["finished_at"] = j.FinishedAt
	}
	if j.Partial {
		out["partial"] = true
	}
	if len(j.Notes) > 0 {
		out["notes"] = j.Notes
	}
	return out
}

// startJobRun 是任务主体的签名：拿到 job 的日志缓冲，把 scoop 的输出接进去。
type startJobRun func(ctx context.Context, log *scoop.LogBuffer) ([]string, error)

func (h *ScoopHandler) startJob(
	ctx context.Context,
	action, app, version string,
	preview *scoop.Preview,
	run startJobRun,
) (string, error) {
	jobID, err := id.UUID()
	if err != nil {
		return "", err
	}
	job := &scoopJob{
		ID: jobID, Action: action, App: app, Version: version,
		Status: "running", Preview: preview, StartedAt: time.Now(),
		Log: scoop.NewLogBuffer(0),
	}
	h.jobs.Store(jobID, job)
	runCtx := context.WithoutCancel(ctx)
	go func() {
		notes, runErr := run(runCtx, job.Log)
		job.mu.Lock()
		now := time.Now()
		job.FinishedAt = &now
		if runErr != nil {
			job.Status = "failed"
			job.Error = runErr.Error()
			var partial *scoop.PartialInstallError
			if errors.As(runErr, &partial) {
				job.Partial = true
			}
		} else {
			job.Status = "succeeded"
			job.Notes = notes
		}
		job.mu.Unlock()
		// 先落终态再关日志：反过来的话，SSE 的 done 帧可能带着 status=running。
		job.Log.Close()
	}()
	return jobID, nil
}

func (h *ScoopHandler) Status(w http.ResponseWriter, r *http.Request) {
	service := h.svc()
	if service == nil {
		scoopUnavailable(w)
		return
	}
	status, err := service.Status(r.Context())
	if err != nil {
		writeScoopError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": status})
}

func (h *ScoopHandler) Bootstrap(w http.ResponseWriter, r *http.Request) {
	service := h.svc()
	if service == nil {
		scoopUnavailable(w)
		return
	}
	jobID, err := h.startJob(r.Context(), "bootstrap", "", "", nil, func(ctx context.Context, _ *scoop.LogBuffer) ([]string, error) {
		_, err := service.EnsureBootstrap(ctx)
		return nil, err
	})
	if err != nil {
		writeScoopError(w, err)
		return
	}
	writeAuditEvent(r.Context(), "scoop", "scoop.bootstrap", jobID, nil)
	writeJSON(w, http.StatusAccepted, map[string]any{"job_id": jobID, "status": "running"})
}

func (h *ScoopHandler) Search(w http.ResponseWriter, r *http.Request) {
	service := h.svc()
	if service == nil {
		scoopUnavailable(w)
		return
	}
	items, notes, err := service.SearchWithNotes(r.Context(), r.URL.Query().Get("q"))
	if err != nil {
		writeScoopError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "notes": notes})
}

// Preview 返回安装前的 manifest 摘要，供 UI 弹窗确认。
func (h *ScoopHandler) Preview(w http.ResponseWriter, r *http.Request) {
	service := h.svc()
	if service == nil {
		scoopUnavailable(w)
		return
	}
	query := r.URL.Query()
	preview, err := service.Preview(r.Context(), query.Get("app"), query.Get("version"), query.Get("bucket"))
	if err != nil {
		writeScoopError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"preview": preview})
}

func (h *ScoopHandler) Apps(w http.ResponseWriter, r *http.Request) {
	service := h.svc()
	if service == nil {
		scoopUnavailable(w)
		return
	}
	items, notes, err := service.SummariesWithNotes(r.Context())
	if err != nil {
		writeScoopError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "notes": notes})
}

func (h *ScoopHandler) Install(w http.ResponseWriter, r *http.Request) {
	service := h.svc()
	if service == nil {
		scoopUnavailable(w)
		return
	}
	var body struct {
		App           string `json:"app"`
		Version       string `json:"version"`
		Bucket        string `json:"bucket"`
		ConfirmScript bool   `json:"confirm_script"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}
	preview, err := service.Preview(r.Context(), body.App, body.Version, body.Bucket)
	if err != nil {
		writeScoopError(w, err)
		return
	}
	if preview.HasScript && !body.ConfirmScript {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":   scoop.ErrScriptRequiresConfirm.Error(),
			"message": "manifest 含 installer.script，确认后重试",
			"preview": preview,
		})
		return
	}
	request := scoop.InstallRequest{
		App:           body.App,
		Version:       body.Version,
		Bucket:        body.Bucket,
		ConfirmScript: true,
	}
	jobID, err := h.startJob(r.Context(), "install", body.App, body.Version, &preview, func(ctx context.Context, log *scoop.LogBuffer) ([]string, error) {
		install, err := service.InstallLogged(ctx, request, log.Append)
		return install.Notes, err
	})
	if err != nil {
		writeScoopError(w, err)
		return
	}
	writeAuditEvent(r.Context(), "scoop", "scoop.install", body.App+"@"+body.Version, map[string]any{
		"job_id":       jobID,
		"bucket":       preview.Bucket,
		"manifest_ref": preview.ManifestRef,
		"manifest_sha": preview.ManifestHash,
		"has_script":   preview.HasScript,
	})
	writeJSON(w, http.StatusAccepted, map[string]any{
		"job_id":  jobID,
		"status":  "running",
		"preview": preview,
	})
}

func (h *ScoopHandler) Uninstall(w http.ResponseWriter, r *http.Request) {
	service := h.svc()
	if service == nil {
		scoopUnavailable(w)
		return
	}
	app := r.PathValue("app")
	version := r.URL.Query().Get("version")
	if err := service.Uninstall(r.Context(), app, version); err != nil {
		writeScoopError(w, err)
		return
	}
	writeAuditEvent(r.Context(), "scoop", "scoop.uninstall", app+"@"+version, nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *ScoopHandler) Update(w http.ResponseWriter, r *http.Request) {
	service := h.svc()
	if service == nil {
		scoopUnavailable(w)
		return
	}
	app := r.PathValue("app")
	jobID, err := h.startJob(r.Context(), "update", app, "", nil, func(ctx context.Context, log *scoop.LogBuffer) ([]string, error) {
		install, err := service.UpdateLogged(ctx, app, log.Append)
		return install.Notes, err
	})
	if err != nil {
		writeScoopError(w, err)
		return
	}
	writeAuditEvent(r.Context(), "scoop", "scoop.update", app, map[string]any{"job_id": jobID})
	writeJSON(w, http.StatusAccepted, map[string]any{"job_id": jobID, "status": "running"})
}

func (h *ScoopHandler) Buckets(w http.ResponseWriter, r *http.Request) {
	service := h.svc()
	if service == nil {
		scoopUnavailable(w)
		return
	}
	items, err := service.Buckets(r.Context())
	if err != nil {
		writeScoopError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *ScoopHandler) UpdateBuckets(w http.ResponseWriter, r *http.Request) {
	service := h.svc()
	if service == nil {
		scoopUnavailable(w)
		return
	}
	var body struct {
		Action string `json:"action"`
		Name   string `json:"name"`
		URL    string `json:"url"`
		Pinned *bool  `json:"pinned"`
		Force  bool   `json:"force"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}
	var err error
	switch body.Action {
	case "add":
		err = service.AddBucket(r.Context(), body.Name, body.URL)
	case "remove":
		err = service.RemoveBucket(r.Context(), body.Name)
	case "pin", "unpin":
		pinned := body.Action == "pin"
		if body.Pinned != nil {
			pinned = *body.Pinned
		}
		err = service.SetBucketPinned(r.Context(), body.Name, pinned)
	case "update":
		_, err = service.UpdateBucket(r.Context(), body.Name, body.Force)
	default:
		BadRequest(w, ErrInvalidReq)
		return
	}
	if err != nil {
		writeScoopError(w, err)
		return
	}
	writeAuditEvent(r.Context(), "scoop", "scoop.bucket."+body.Action, body.Name, map[string]any{
		"url":   body.URL,
		"force": body.Force,
	})
	items, err := service.Buckets(r.Context())
	if err != nil {
		writeScoopError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *ScoopHandler) Prune(w http.ResponseWriter, r *http.Request) {
	service := h.svc()
	if service == nil {
		scoopUnavailable(w)
		return
	}
	var body struct {
		Apply bool `json:"apply"`
	}
	if r.ContentLength > 0 {
		if err := DecodeJSON(w, r, &body); err != nil {
			BadRequest(w, ErrInvalidReq)
			return
		}
	}
	candidates, total, err := service.PruneCache(r.Context(), body.Apply)
	if err != nil {
		writeScoopError(w, err)
		return
	}
	if body.Apply {
		writeAuditEvent(r.Context(), "scoop", "scoop.prune", "cache", map[string]any{"count": len(candidates)})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"dry_run":     !body.Apply,
		"count":       len(candidates),
		"cache_bytes": total,
		"candidates":  candidates,
	})
}

// Rescan 以磁盘为准重建 runtime_installs，用于安装后登记失败的自愈。
func (h *ScoopHandler) Rescan(w http.ResponseWriter, r *http.Request) {
	service := h.svc()
	if service == nil {
		scoopUnavailable(w)
		return
	}
	results, err := service.SyncAll(r.Context())
	if err != nil {
		writeScoopError(w, err)
		return
	}
	writeAuditEvent(r.Context(), "scoop", "scoop.rescan", "", map[string]any{"count": len(results)})
	writeJSON(w, http.StatusOK, map[string]any{"items": results})
}

// Cleanup 清理旧版本（scoop cleanup）。
//
// 默认 dry-run 只返回规划；apply=true 时走异步任务——删目录可能很久，
// 而且执行前需要持全局锁，同步 HTTP 会被拖死。
func (h *ScoopHandler) Cleanup(w http.ResponseWriter, r *http.Request) {
	service := h.svc()
	if service == nil {
		scoopUnavailable(w)
		return
	}
	var body struct {
		App   string `json:"app"`
		Apply bool   `json:"apply"`
	}
	if r.ContentLength > 0 {
		if err := DecodeJSON(w, r, &body); err != nil {
			BadRequest(w, ErrInvalidReq)
			return
		}
	}
	plan, err := service.CleanupPlan(r.Context())
	if err != nil {
		writeScoopError(w, err)
		return
	}
	if !body.Apply {
		writeJSON(w, http.StatusOK, map[string]any{
			"dry_run": true,
			"preview": cleanupView(plan),
		})
		return
	}
	jobID, err := h.startJob(r.Context(), "cleanup", body.App, "", nil, func(ctx context.Context, log *scoop.LogBuffer) ([]string, error) {
		removed, _, err := service.Cleanup(ctx, body.App)
		if err != nil {
			return nil, err
		}
		log.Append(scoop.LogEvent, fmt.Sprintf("已删除 %d 个旧版本", len(removed)))
		notes := make([]string, 0, len(removed))
		for _, candidate := range removed {
			notes = append(notes, fmt.Sprintf("已删除 %s@%s（%d 字节）",
				candidate.App, candidate.Version, candidate.Size))
		}
		return notes, nil
	})
	if err != nil {
		writeScoopError(w, err)
		return
	}
	writeAuditEvent(r.Context(), "scoop", "scoop.cleanup", body.App, map[string]any{
		"job_id":     jobID,
		"candidates": len(plan.Candidates),
	})
	writeJSON(w, http.StatusAccepted, map[string]any{
		"dry_run": false,
		"job_id":  jobID,
		"status":  "running",
		"preview": cleanupView(plan),
	})
}

// cleanupView 把规划结果摊平成响应体，空集合一律给 []，不要让前端处理 null。
func cleanupView(plan scoop.CleanupPlan) map[string]any {
	candidates := plan.Candidates
	if candidates == nil {
		candidates = []scoop.VersionCandidate{}
	}
	out := map[string]any{
		"count":       len(candidates),
		"freed_bytes": plan.FreedBytes,
		"candidates":  candidates,
	}
	if len(plan.Skipped) > 0 {
		out["skipped"] = plan.Skipped
	}
	if len(plan.Kept) > 0 {
		out["kept"] = plan.Kept
	}
	if len(plan.Notes) > 0 {
		out["notes"] = plan.Notes
	}
	return out
}

// SetHold 冻结/解冻一个应用（scoop hold / unhold）。
//
// 同步执行：hold 只写标记文件，不涉及解包，秒级完成。返回的 hold.verified
// 表示"命令跑完后确实在磁盘上读到了/读不到标记"，不是"命令退出码为 0"。
func (h *ScoopHandler) SetHold(w http.ResponseWriter, r *http.Request) {
	service := h.svc()
	if service == nil {
		scoopUnavailable(w)
		return
	}
	app := r.PathValue("app")
	var body struct {
		Held *bool `json:"held"`
	}
	if r.ContentLength > 0 {
		if err := DecodeJSON(w, r, &body); err != nil {
			BadRequest(w, ErrInvalidReq)
			return
		}
	}
	// 不给 held 默认冻结，与 POST .../hold 的语义一致。
	held := true
	if body.Held != nil {
		held = *body.Held
	}
	state, err := service.SetHold(r.Context(), app, held)
	if err != nil {
		writeScoopError(w, err)
		return
	}
	writeAuditEvent(r.Context(), "scoop", "scoop.hold", app, map[string]any{"held": held})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "hold": state})
}

// RemoteSearch 在远端索引里搜应用（不要求 bucket 已克隆）。
func (h *ScoopHandler) RemoteSearch(w http.ResponseWriter, r *http.Request) {
	service := h.svc()
	if service == nil {
		scoopUnavailable(w)
		return
	}
	items, notes, err := service.RemoteSearch(r.Context(), r.URL.Query().Get("q"))
	if err != nil {
		writeScoopError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "notes": notes})
}

func (h *ScoopHandler) Job(w http.ResponseWriter, r *http.Request) {
	value, ok := h.jobs.Load(r.PathValue("id"))
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]any{
			"error":   "scoop.job_not_found",
			"message": "任务不存在或已过期",
		})
		return
	}
	job, ok := value.(*scoopJob)
	if !ok {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "scoop.internal"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"job": job.snapshot()})
}

func scoopUnavailable(w http.ResponseWriter) {
	writeJSON(w, http.StatusServiceUnavailable, map[string]any{
		"error":   scoop.ErrNoStore.Error(),
		"message": scoopServiceUnavailableReason(),
	})
}

func writeScoopError(w http.ResponseWriter, err error) {
	var scriptErr *scoop.ScriptRequiresError
	if errors.As(err, &scriptErr) {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":   scoop.ErrScriptRequiresConfirm.Error(),
			"message": err.Error(),
			"preview": scriptErr.Preview,
		})
		return
	}
	var inUseErr *scoop.InUseError
	if errors.As(err, &inUseErr) {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":    scoop.ErrInUse.Error(),
			"message":  err.Error(),
			"affected": inUseErr.Scopes,
		})
		return
	}
	status := http.StatusInternalServerError
	code := "scoop.internal"
	switch {
	case errors.Is(err, scoop.ErrNotBootstrapped):
		status, code = http.StatusPreconditionFailed, scoop.ErrNotBootstrapped.Error()
	case errors.Is(err, scoop.ErrVendorMissing):
		status, code = http.StatusServiceUnavailable, scoop.ErrVendorMissing.Error()
	case errors.Is(err, scoop.ErrManifestUntrusted):
		status, code = http.StatusForbidden, scoop.ErrManifestUntrusted.Error()
	case errors.Is(err, scoop.ErrScriptRequiresConfirm):
		status, code = http.StatusConflict, scoop.ErrScriptRequiresConfirm.Error()
	case errors.Is(err, scoop.ErrInUse):
		status, code = http.StatusConflict, scoop.ErrInUse.Error()
	case errors.Is(err, scoop.ErrLocked):
		status, code = http.StatusConflict, scoop.ErrLocked.Error()
	case errors.Is(err, scoop.ErrInstallFailed):
		status, code = http.StatusBadGateway, scoop.ErrInstallFailed.Error()
	case errors.Is(err, scoop.ErrAppNotFound):
		status, code = http.StatusNotFound, scoop.ErrAppNotFound.Error()
	case errors.Is(err, scoop.ErrBucketNotAllowed):
		status, code = http.StatusForbidden, scoop.ErrBucketNotAllowed.Error()
	case errors.Is(err, scoop.ErrNoStore):
		status, code = http.StatusServiceUnavailable, scoop.ErrNoStore.Error()
	}
	writeJSON(w, status, map[string]any{"error": code, "message": err.Error()})
}
