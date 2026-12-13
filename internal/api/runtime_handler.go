package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/id"
	"github.com/JulyZ0/chiron-desktop/internal/runtime"
)

// RuntimeHandler 提供受管运行时的管理 API。
//
// 所有写操作都要求 admin:write；安装是异步的，返回 job_id，
// 进度通过 runtime_installs.status 反映到列表里。
type RuntimeHandler struct {
	service *runtime.Service
	jobs    sync.Map
}

func NewRuntimeHandler() *RuntimeHandler {
	return &RuntimeHandler{}
}

func (h *RuntimeHandler) svc() *runtime.Service {
	if h.service != nil {
		return h.service
	}
	return sharedRuntimeService()
}

func (h *RuntimeHandler) RegisterRoutes(mux *http.ServeMux, authMW, rlMW routeMiddleware) {
	read := func(handler http.HandlerFunc) http.Handler {
		return authMW(rlMW(RequirePermission(auth.PermAdminRead)(handler)))
	}
	write := func(handler http.HandlerFunc) http.Handler {
		return authMW(rlMW(RequirePermission(auth.PermAdminWrite)(handler)))
	}
	mux.Handle("GET /v1/system/runtimes", read(http.HandlerFunc(h.List)))
	mux.Handle("POST /v1/system/runtimes/install", write(http.HandlerFunc(h.Install)))
	mux.Handle("DELETE /v1/system/runtimes/{id}", write(http.HandlerFunc(h.Uninstall)))
	mux.Handle("POST /v1/system/runtimes/{id}/verify", write(http.HandlerFunc(h.Verify)))
	mux.Handle("POST /v1/system/runtimes/{id}/recheck", write(http.HandlerFunc(h.Recheck)))
	mux.Handle("POST /v1/system/runtimes/recheck", write(http.HandlerFunc(h.RecheckAll)))
	// 安装任务查询必须挂在独立前缀：`/v1/system/runtimes/jobs/{id}` 会和
	// `/v1/system/runtimes/{id}/components` 形成歧义（ServeMux 直接 panic）。
	mux.Handle("GET /v1/system/runtime-jobs/{id}", read(http.HandlerFunc(h.Job)))
	mux.Handle("GET /v1/system/runtimes/{id}/components", read(http.HandlerFunc(h.Components)))
	mux.Handle("PUT /v1/system/runtimes/bindings", write(http.HandlerFunc(h.Bind)))
	mux.Handle("GET /v1/system/environments", read(http.HandlerFunc(h.Environments)))
	mux.Handle("POST /v1/system/environments", write(http.HandlerFunc(h.Snapshot)))
	mux.Handle("POST /v1/system/runtimes/prune", write(http.HandlerFunc(h.Prune)))
	mux.Handle("GET /v1/system/venvs", read(http.HandlerFunc(h.Venvs)))
	mux.Handle("POST /v1/system/venvs/{scope_id}/rebuild", write(http.HandlerFunc(h.RebuildVenv)))
}

func (h *RuntimeHandler) List(w http.ResponseWriter, r *http.Request) {
	service := h.svc()
	if service == nil {
		runtimeUnavailable(w)
		return
	}
	items, err := service.Catalog(r.Context())
	if err != nil {
		writeRuntimeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

type runtimeInstallRequest struct {
	Kind    string `json:"kind"`
	Version string `json:"version"`
}

type runtimeInstallJob struct {
	mu         sync.Mutex
	Kind       string
	Version    string
	Status     string
	Error      string
	StartedAt  time.Time
	FinishedAt *time.Time
}

func (j *runtimeInstallJob) snapshot(jobID string) map[string]any {
	j.mu.Lock()
	defer j.mu.Unlock()
	out := map[string]any{
		"job_id":     jobID,
		"kind":       j.Kind,
		"version":    j.Version,
		"status":     j.Status,
		"error":      j.Error,
		"started_at": j.StartedAt,
	}
	if j.FinishedAt != nil {
		out["finished_at"] = j.FinishedAt
	}
	return out
}

func (h *RuntimeHandler) Install(w http.ResponseWriter, r *http.Request) {
	service := h.svc()
	if service == nil {
		runtimeUnavailable(w)
		return
	}
	var body runtimeInstallRequest
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}
	if _, ok := service.Index.Find(body.Kind, body.Version); !ok {
		writeRuntimeError(w, fmt.Errorf("%w: %s@%s", runtime.ErrNotInManifest, body.Kind, body.Version))
		return
	}
	jobID, err := id.UUID()
	if err != nil {
		writeRuntimeError(w, err)
		return
	}
	job := &runtimeInstallJob{
		Kind: body.Kind, Version: body.Version,
		Status: "installing", StartedAt: time.Now(),
	}
	h.jobs.Store(jobID, job)

	installCtx := context.WithoutCancel(r.Context())
	go func() {
		_, installErr := service.Install(installCtx, body.Kind, body.Version)
		job.mu.Lock()
		defer job.mu.Unlock()
		now := time.Now()
		job.FinishedAt = &now
		if installErr != nil {
			job.Status = "failed"
			job.Error = installErr.Error()
			return
		}
		job.Status = "installed"
	}()

	writeRuntimeAudit(r.Context(), "runtime.install", body.Kind+"@"+body.Version, map[string]any{
		"job_id": jobID,
		"status": "installing",
	})
	writeJSON(w, http.StatusAccepted, map[string]any{
		"job_id":  jobID,
		"status":  "installing",
		"kind":    body.Kind,
		"version": body.Version,
	})
}

// Job 返回安装任务的最终状态；失败时会带上完整原因，UI 不用再猜为什么
// 装完还是 broken。
func (h *RuntimeHandler) Job(w http.ResponseWriter, r *http.Request) {
	jobID := r.PathValue("id")
	value, ok := h.jobs.Load(jobID)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]any{
			"error":   "runtime.job_not_found",
			"message": "任务不存在或已过期",
		})
		return
	}
	job, ok := value.(*runtimeInstallJob)
	if !ok {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "runtime.internal"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"job": job.snapshot(jobID)})
}

func (h *RuntimeHandler) Uninstall(w http.ResponseWriter, r *http.Request) {
	service := h.svc()
	if service == nil {
		runtimeUnavailable(w)
		return
	}
	installID := r.PathValue("id")
	if err := service.Uninstall(r.Context(), installID); err != nil {
		writeRuntimeError(w, err)
		return
	}
	writeRuntimeAudit(r.Context(), "runtime.delete", installID, nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *RuntimeHandler) Verify(w http.ResponseWriter, r *http.Request) {
	service := h.svc()
	if service == nil {
		runtimeUnavailable(w)
		return
	}
	install, err := service.Verify(r.Context(), r.PathValue("id"))
	if err != nil {
		writeRuntimeError(w, err)
		return
	}
	writeRuntimeAudit(r.Context(), "runtime.verify", install.ID, map[string]any{"status": install.Status})
	writeJSON(w, http.StatusOK, map[string]any{"install": install})
}

// Recheck 是幂等的"重新校验/修复"：对齐路径后重新判定产物，能把 broken
// 修回 verified。缺文件属于结论而不是错误，因此固定返回 200 + verdict，
// 让 UI 直接展示缺的是哪个文件。
func (h *RuntimeHandler) Recheck(w http.ResponseWriter, r *http.Request) {
	service := h.svc()
	if service == nil {
		runtimeUnavailable(w)
		return
	}
	verdict, err := service.Recheck(r.Context(), r.PathValue("id"))
	if err != nil {
		writeRuntimeError(w, err)
		return
	}
	writeRuntimeAudit(r.Context(), "runtime.recheck", verdict.ID, map[string]any{
		"status":   verdict.Status,
		"reason":   verdict.Reason,
		"repaired": verdict.Repaired,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"verdict": verdict,
		"install": verdict.Install,
	})
}

// RecheckAll 逐个重新校验现有安装，用于"一次性把所有 broken 拉回真实状态"。
func (h *RuntimeHandler) RecheckAll(w http.ResponseWriter, r *http.Request) {
	service := h.svc()
	if service == nil {
		runtimeUnavailable(w)
		return
	}
	verdicts, err := service.RecheckAll(r.Context())
	if err != nil {
		writeRuntimeError(w, err)
		return
	}
	ready, broken := 0, 0
	for _, verdict := range verdicts {
		if verdict.Status == runtime.VerdictReady {
			ready++
			continue
		}
		broken++
	}
	writeRuntimeAudit(r.Context(), "runtime.recheck_all", "", map[string]any{
		"ready": ready, "broken": broken,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"items":  verdicts,
		"ready":  ready,
		"broken": broken,
	})
}

func (h *RuntimeHandler) Components(w http.ResponseWriter, r *http.Request) {
	service := h.svc()
	if service == nil {
		runtimeUnavailable(w)
		return
	}
	items, err := service.Components(r.Context(), r.PathValue("id"))
	if err != nil {
		writeRuntimeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

type runtimeBindRequest struct {
	ScopeKind string `json:"scope_kind"`
	ScopeID   string `json:"scope_id"`
	Bindings  []struct {
		Kind       string         `json:"kind"`
		Version    string         `json:"version"`
		Components map[string]any `json:"components,omitempty"`
	} `json:"bindings"`
}

func (h *RuntimeHandler) Bind(w http.ResponseWriter, r *http.Request) {
	service := h.svc()
	if service == nil {
		runtimeUnavailable(w)
		return
	}
	var body runtimeBindRequest
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}
	bindings := make([]runtime.Binding, 0, len(body.Bindings))
	for _, item := range body.Bindings {
		bindings = append(bindings, runtime.Binding{
			Kind:       item.Kind,
			Version:    item.Version,
			Components: item.Components,
		})
	}
	if err := service.Bind(r.Context(), runtime.Scope{Kind: body.ScopeKind, ID: body.ScopeID}, bindings); err != nil {
		writeRuntimeError(w, err)
		return
	}
	writeRuntimeAudit(r.Context(), "runtime.bind", body.ScopeKind+":"+body.ScopeID, map[string]any{
		"count": len(bindings),
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *RuntimeHandler) Environments(w http.ResponseWriter, r *http.Request) {
	service := h.svc()
	if service == nil {
		runtimeUnavailable(w)
		return
	}
	items, err := service.Snapshots(r.Context())
	if err != nil {
		writeRuntimeError(w, err)
		return
	}
	enriched := make([]map[string]any, 0, len(items))
	for _, item := range items {
		current, hashErr := service.SnapshotCurrentHash(r.Context(), runtime.Scope{
			Kind: item.ScopeKind,
			ID:   item.ScopeID,
		})
		entry := map[string]any{"snapshot": item, "current_hash": current}
		if hashErr != nil {
			entry["compare_error"] = hashErr.Error()
		} else {
			entry["changed"] = current != item.Hash
		}
		enriched = append(enriched, entry)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": enriched})
}

// Snapshot 生成并保存一个作用域的环境快照。
func (h *RuntimeHandler) Snapshot(w http.ResponseWriter, r *http.Request) {
	service := h.svc()
	if service == nil {
		runtimeUnavailable(w)
		return
	}
	var body struct {
		ScopeKind string `json:"scope_kind"`
		ScopeID   string `json:"scope_id"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}
	snapshot, err := service.Snapshot(r.Context(), runtime.Scope{Kind: body.ScopeKind, ID: body.ScopeID})
	if err != nil {
		writeRuntimeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"snapshot": snapshot})
}

// Prune 按 TTL 与每 kind 保留数量回收未绑定的安装；默认 dry-run。
func (h *RuntimeHandler) Prune(w http.ResponseWriter, r *http.Request) {
	service := h.svc()
	if service == nil {
		runtimeUnavailable(w)
		return
	}
	var body struct {
		Apply    bool `json:"apply"`
		Keep     int  `json:"keep"`
		TTLHours int  `json:"ttl_hours"`
	}
	if r.ContentLength > 0 {
		if err := DecodeJSON(w, r, &body); err != nil {
			BadRequest(w, ErrInvalidReq)
			return
		}
	}
	candidates, err := service.Prune(r.Context(), runtime.PruneOptions{
		Apply: body.Apply,
		Keep:  body.Keep,
		TTL:   time.Duration(body.TTLHours) * time.Hour,
	})
	if err != nil {
		writeRuntimeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"dry_run":    !body.Apply,
		"count":      len(candidates),
		"candidates": candidates,
	})
}

// Venvs 列出引用某个 base（kind/version）的 venv 及健康状态。
func (h *RuntimeHandler) Venvs(w http.ResponseWriter, r *http.Request) {
	service := h.svc()
	if service == nil {
		runtimeUnavailable(w)
		return
	}
	kind := r.URL.Query().Get("kind")
	if kind == "" {
		kind = "python"
	}
	version := r.URL.Query().Get("version")
	if version == "" {
		BadRequest(w, ErrInvalidReq)
		return
	}
	items, err := service.VenvStatuses(r.Context(), kind, version)
	if err != nil {
		writeRuntimeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// RebuildVenv 重建一个作用域的 venv；scope_kind 默认 workspace。
func (h *RuntimeHandler) RebuildVenv(w http.ResponseWriter, r *http.Request) {
	service := h.svc()
	if service == nil {
		runtimeUnavailable(w)
		return
	}
	var body struct {
		ScopeKind string `json:"scope_kind"`
	}
	if r.ContentLength > 0 {
		if err := DecodeJSON(w, r, &body); err != nil {
			BadRequest(w, ErrInvalidReq)
			return
		}
	}
	if body.ScopeKind == "" {
		body.ScopeKind = runtime.ScopeWorkspace
	}
	scope := runtime.Scope{Kind: body.ScopeKind, ID: r.PathValue("scope_id")}
	venv, err := service.RebuildVenv(r.Context(), scope)
	if err != nil {
		writeRuntimeError(w, err)
		return
	}
	writeRuntimeAudit(r.Context(), "runtime.venv.rebuild", scope.Kind+":"+scope.ID, map[string]any{
		"base_kind":    venv.BaseKind,
		"base_version": venv.BaseVersion,
	})
	writeJSON(w, http.StatusOK, map[string]any{"venv": venv})
}

// writeRuntimeAudit 把管理操作写到 audit_logs；Redis 不可用时 db.AuditLog 自行丢弃。
func writeRuntimeAudit(ctx context.Context, action, resourceID string, details map[string]any) {
	writeAuditEvent(ctx, "runtime", action, resourceID, details)
}

// writeAuditEvent 是所有管理域共用的审计入口，resource 区分 runtime/scoop。
func writeAuditEvent(ctx context.Context, resource, action, resourceID string, details map[string]any) {
	claims := auth.GetClaims(ctx)
	tenantID := int16(0)
	userID := ""
	if claims != nil {
		tenantID = claims.TenantID
		userID = claims.UserID
	}
	var meta map[string]interface{}
	if len(details) > 0 {
		meta = make(map[string]interface{}, len(details))
		for key, value := range details {
			meta[key] = value
		}
	}
	db.AuditLog(ctx, userID, tenantID, action, resource, resourceID, "", meta)
}

func runtimeUnavailable(w http.ResponseWriter) {
	writeJSON(w, http.StatusServiceUnavailable, map[string]any{
		"error":   "runtime.index_unavailable",
		"message": runtimeServiceUnavailableReason(),
		"fix":     "把 runtimes/index.json 放到 resources/runtimes/，或设置 CHIRON_RUNTIME_INDEX 指向它",
	})
}

func writeRuntimeError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	code := "runtime.internal"
	switch {
	case errors.Is(err, runtime.ErrNotInManifest):
		status, code = http.StatusBadRequest, "runtime.not_in_manifest"
	case errors.Is(err, runtime.ErrPolicyDenied):
		status, code = http.StatusForbidden, "runtime.policy_denied"
	case errors.Is(err, runtime.ErrChecksumMismatch):
		status, code = http.StatusUnprocessableEntity, "runtime.checksum_mismatch"
	case errors.Is(err, runtime.ErrEntryMissing):
		status, code = http.StatusUnprocessableEntity, "runtime.entry_missing"
	case errors.Is(err, runtime.ErrInUse):
		status, code = http.StatusConflict, "runtime.in_use"
	case errors.Is(err, runtime.ErrDiskQuotaExceeded):
		status, code = http.StatusInsufficientStorage, "runtime.disk_quota_exceeded"
	case errors.Is(err, runtime.ErrInstallNotFound):
		status, code = http.StatusNotFound, "runtime.not_found"
	case errors.Is(err, runtime.ErrNoStore):
		status, code = http.StatusServiceUnavailable, "runtime.store_unavailable"
	case errors.Is(err, runtime.ErrVenvUnsupported):
		status, code = http.StatusBadRequest, "venv.unsupported_base"
	case errors.Is(err, runtime.ErrVenvBroken):
		status, code = http.StatusConflict, "venv.broken"
	case errors.Is(err, runtime.ErrVenvBaseInUse):
		status, code = http.StatusConflict, "venv.base_in_use"
	}
	writeJSON(w, status, map[string]any{"error": code, "message": err.Error()})
}
