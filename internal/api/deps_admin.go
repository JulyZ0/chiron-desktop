package api

import (
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
)

// 依赖管理的九个端点。
//
// **这里是 P6-B 的最后一刀**：这一组 handler 原先全部转发给
// `python-engine`（`/internal/deps/*`），现在改成进程内调用。
// 行为上的收益是具体的：
//
//	`GET /list` 不再需要引擎活着——`pip list` 只依赖 Python 环境本身
//	`GET /jobs` 读的是本进程的作业表，改环境后立刻能看到进度
//	出错路径不再有「网关 → 引擎 → 网关」的三次翻译，日志里的错误
//	就是真实的那一个
//
// 与 Python 的差异只有两处，都写在各处的注释里：
// 解释器要靠解析（没有 `sys.executable`），以及快照目录的取值次序。

var depsJobIDRe = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)

// DepsHandler 是依赖管理 handler。
//
// `jobs` 是进程内作业表；`dataRoot`/`now` 只在测试里覆盖。
// `jobsOnce` 让零值 handler 也能被并发安全地使用（路由在
// 注册时就建好了表，零值只是测试与兜底路径）。
type DepsHandler struct {
	dataRoot string
	now      func() time.Time
	jobs     *DepsJobs
	jobsOnce sync.Once
}

// depsJobsRegistry 返回作业表（懒建一次）。
func (h *DepsHandler) depsJobsRegistry() *DepsJobs {
	h.jobsOnce.Do(func() {
		if h.jobs == nil {
			h.jobs = NewDepsJobs()
		}
	})
	return h.jobs
}

// depsDataRoot 返回快照根目录。
func (h *DepsHandler) depsDataRoot() string {
	if strings.TrimSpace(h.dataRoot) != "" {
		return h.dataRoot
	}
	return DepsDataRoot()
}

// depsClock 返回当前时间。
func (h *DepsHandler) depsClock() time.Time {
	if h.now != nil {
		return h.now()
	}
	return time.Now()
}

// depsRuntime 组装一次操作的上下文。
func (h *DepsHandler) depsRuntime(r *http.Request) DepsRuntime {
	rt := DepsRuntime{
		DataRoot: h.depsDataRoot(),
		TenantID: defaultDepsTenantID,
	}
	if claims := auth.GetClaims(r.Context()); claims != nil {
		rt.UserID = claims.UserID
		if claims.TenantID > 0 {
			rt.TenantID = int(claims.TenantID)
		}
	}
	return rt
}

// defaultDepsTenantID 与 python 侧的 DEFAULT_TENANT_ID 一致。
const defaultDepsTenantID = 1

func auditDeps(r *http.Request, action, resource, detail string, ok bool) {
	claims := auth.GetClaims(r.Context())
	userID := ""
	var tenantID int16
	if claims != nil {
		userID = claims.UserID
		tenantID = claims.TenantID
	}
	db.AuditLog(r.Context(), userID, tenantID, action, resource, detail, r.RemoteAddr,
		map[string]interface{}{"success": ok})
}

// depsRespondError 把内部错误翻成响应。
//
// 五档与 Python 的 status_code 一一对应：400 / 404 / 409 / 502 / 503。
// **不再有「上游错误翻译」那一层**——错误是本地产生的，状态码就是它的
// 真实含义。
func depsRespondError(w http.ResponseWriter, err error) {
	var (
		busy        *DepsBusyError
		unavailable *DepsToolUnavailableError
		toolFailure *DepsToolFailure
		pipList     *DepsPipListError
		lookup      *DepsPyPILookupError
	)
	switch {
	case errors.As(err, &busy):
		JSON(w, http.StatusConflict, APIResponse{
			Success: false,
			Error:   busy.Error(),
			Params:  map[string]interface{}{"job_id": busy.JobID},
		})
	case errors.As(err, &unavailable):
		JSON(w, http.StatusServiceUnavailable, APIResponse{
			Success: false,
			Error:   DepsNoMutationToolMessage,
			Params: map[string]interface{}{
				"error":  DepsNoMutationToolMessage,
				"tool":   unavailable.Tool.Kind,
				"action": unavailable.Action,
				"reason": unavailable.Tool.Reason,
				"hint":   depsUninstallHint(),
			},
		})
	case errors.As(err, &toolFailure):
		JSON(w, http.StatusBadGateway, APIResponse{
			Success: false,
			Error:   toolFailure.Message,
			Params: map[string]interface{}{
				"output":      toolFailure.Output,
				"stderr_tail": toolFailure.Output,
				"tool":        toolFailure.Tool,
			},
		})
	case errors.As(err, &pipList):
		JSON(w, http.StatusBadGateway, APIResponse{
			Success: false,
			Error:   pipList.Message,
		})
	case errors.As(err, &lookup):
		JSON(w, http.StatusBadGateway, APIResponse{
			Success: false,
			Error:   "PyPI is unreachable: " + lookup.Error(),
		})
	default:
		logAndRespond(w, err, http.StatusInternalServerError,
			"dependency operation failed")
	}
}

// List 列出已安装的包。
//
// 对应 `list_packages`。三档输出：
//
//	工具可用且成功 → 完整列表 + tool
//	工具不可用     → 元数据列出的列表 + degraded=true + note
//	工具跑了但失败 → 502，附输出尾部
//
// **第二档是切换带来的实际差别**：以前这一档由引擎算，引擎不在就没有；
// 现在 Go 自己读 `*.dist-info/METADATA`。
func (h *DepsHandler) List(w http.ResponseWriter, r *http.Request) {
	pythonExe := ResolveDepsPython()
	version := DepsPythonVersion(pythonExe)

	run := depsRunTool(r.Context(), "list", nil, DepsListTimeout, nil)
	if !run.Ran() {
		packages := ListDepsMetadataPackages(pythonExe)
		OK(w, map[string]interface{}{
			"python":      version,
			"executable":  pythonExe,
			"packages":    packages,
			"count":       len(packages),
			"tool":        run.Tool.Kind,
			"tool_path":   "",
			"degraded":    true,
			"tool_reason": run.Tool.Reason,
			"note":        DepsReadOnlyToolHint,
		})
		return
	}

	result := *run.Result
	tail := RedactDepsOutput(depsTailBytes(result.Output, DepsOutputTailChars))
	if !result.OK {
		reason := run.Tool.Kind + " list exited with code " + strconv.Itoa(result.ReturnCode)
		if result.TimedOut {
			reason = run.Tool.Kind + " list timed out after " +
				strconv.Itoa(int(DepsListTimeout.Seconds())) + "s"
		}
		JSON(w, http.StatusBadGateway, APIResponse{
			Success: false,
			Error:   reason,
			Params: map[string]interface{}{
				"output":      tail,
				"stderr_tail": tail,
				"tool":        run.Tool.Kind,
				"tool_path":   run.Tool.Path,
				"reason":      run.Tool.Reason,
			},
		})
		return
	}

	packages, err := ParseDepsPipList(result.Output)
	if err != nil {
		JSON(w, http.StatusBadGateway, APIResponse{
			Success: false,
			Error:   err.Error(),
			Params: map[string]interface{}{
				"output":      tail,
				"stderr_tail": tail,
				"tool":        run.Tool.Kind,
			},
		})
		return
	}

	OK(w, map[string]interface{}{
		"python":      version,
		"executable":  pythonExe,
		"packages":    packages,
		"count":       len(packages),
		"tool":        run.Tool.Kind,
		"tool_path":   run.Tool.Path,
		"degraded":    false,
		"tool_reason": run.Tool.Reason,
	})
}

// Search 在 PyPI 上查一个包。
//
// 对应 `search_packages`。**只接受精确包名**：PyPI 的 JSON API
// 本来就是按名字取，模糊搜索要走另一套 XML-RPC（已废弃）。
func (h *DepsHandler) Search(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		BadRequest(w, "q is required")
		return
	}
	name, err := ValidateDepsPackageName(q)
	if err != nil {
		BadRequest(w, "q must be an exact package name (letters, digits, dot, underscore or hyphen)")
		return
	}

	cacheKey := strings.ToLower(name)
	if cached, ok := depsPyPICacheGet(cacheKey); ok {
		payload := make(map[string]any, len(cached)+1)
		for key, value := range cached {
			payload[key] = value
		}
		payload["cached"] = true
		OK(w, payload)
		return
	}

	result, lookupErr := LookupDepsPyPI(r.Context(), name)
	if lookupErr != nil {
		depsRespondError(w, lookupErr)
		return
	}
	depsPyPICachePut(cacheKey, result)

	payload := make(map[string]any, len(result)+1)
	for key, value := range result {
		payload[key] = value
	}
	payload["cached"] = false
	OK(w, payload)
}

// Install 排队一个安装作业。
//
// 对应 `install_package`。**同一个 spec 正在装时返回那个作业**
// （`reused: true`）——用户的意图已经满足了，报 409 只会让他困惑。
func (h *DepsHandler) Install(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Spec string `json:"spec"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}
	spec, err := ValidateDepsPipSpec(body.Spec)
	if err != nil {
		BadRequest(w, err.Error())
		return
	}

	tool := depsResolveTool()
	if !tool.CanMutate() {
		depsRespondError(w, &DepsToolUnavailableError{Tool: tool, Action: "install"})
		return
	}

	registry := h.depsJobsRegistry()
	if registry.Running() != "" {
		if job, ok := registry.FindReusable(spec); ok {
			OK(w, map[string]interface{}{
				"job":              job.ToMap(),
				"restart_required": false,
				"reused":           true,
			})
			return
		}
		auditDeps(r, "deps.install", "pip:"+spec, "install rejected: another task running", false)
		depsRespondError(w, depsBusyError(registry.Running()))
		return
	}

	job, ok := registry.Create("install", spec)
	if !ok {
		depsRespondError(w, depsBusyError(registry.Running()))
		return
	}
	runtimeSpec := h.depsRuntime(r)
	go registry.RunDepsInstallJob(job.ID, spec, runtimeSpec)

	auditDeps(r, "deps.install", "pip:"+spec, "install job queued", true)
	OK(w, map[string]interface{}{
		"job":              job.ToMap(),
		"restart_required": false,
	})
}

// Uninstall 同步卸载一个包。
//
// 对应 `uninstall_package`。
func (h *DepsHandler) Uninstall(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name string `json:"name"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}
	name, err := ValidateDepsPackageName(body.Name)
	if err != nil {
		BadRequest(w, "invalid package name: version specifiers, spaces, paths and URLs are not allowed")
		return
	}

	result, uninstallErr := UninstallDepsPackage(
		r.Context(), h.depsJobsRegistry(), name, h.depsRuntime(r))
	if uninstallErr != nil {
		auditDeps(r, "deps.uninstall", "pip:"+name, "uninstall failed: "+uninstallErr.Error(), false)
		depsRespondError(w, uninstallErr)
		return
	}

	auditDeps(r, "deps.uninstall", "pip:"+name, "uninstalled", true)
	OK(w, map[string]interface{}{
		"ok":               true,
		"name":             result.Name,
		"output":           result.Output,
		"tool":             result.Tool,
		"restart_required": result.RestartRequired,
	})
}

// Jobs 列出作业。
//
// 对应 `list_jobs`。`active` 非零时只列未完成的。
func (h *DepsHandler) Jobs(w http.ResponseWriter, r *http.Request) {
	activeOnly := false
	if raw := strings.TrimSpace(r.URL.Query().Get("active")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed != 0 {
			activeOnly = true
		}
	}
	OK(w, h.depsJobsRegistry().List(activeOnly))
}

// Job 取一个作业。
//
// 对应 `get_job`。
func (h *DepsHandler) Job(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !depsJobIDRe.MatchString(id) {
		BadRequest(w, "invalid job id")
		return
	}
	job, ok := h.depsJobsRegistry().Get(id)
	if !ok {
		NotFound(w, "job "+id+" not found")
		return
	}
	OK(w, job)
}

// ListSnapshots 列出快照。
//
// 对应 `list_snapshots`。
func (h *DepsHandler) ListSnapshots(w http.ResponseWriter, r *http.Request) {
	rt := h.depsRuntime(r)
	store := ListDepsSnapshots(r.Context(), rt.DataRoot, DepsMaxSnapshots, rt.TenantID)
	OK(w, map[string]interface{}{
		"snapshots": store.Snapshots,
		"count":     len(store.Snapshots),
		"retention": DepsMaxSnapshots,
		"storage":   store.Storage,
		"directory": store.Directory,
	})
}

// CreateSnapshot 拍一个快照。
//
// 对应 `create_snapshot`。**这里是唯一一处「读不出包列表就 502」**：
// 其它地方（装/卸前的快照）失败只记日志，因为那些操作本身是用户要的；
// 而手动拍快照时，拍不出来就是这次请求的失败。
func (h *DepsHandler) CreateSnapshot(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Label string `json:"label"`
	}
	if r.ContentLength > 0 {
		if err := DecodeJSON(w, r, &body); err != nil {
			BadRequest(w, ErrInvalidReq)
			return
		}
	}
	label := strings.TrimSpace(body.Label)
	if len([]rune(label)) > DepsMaxSnapshotLabelLen {
		BadRequest(w, "label is too long (max 120 characters)")
		return
	}

	rt := h.depsRuntime(r)
	doc, err := CaptureDepsSnapshot(rt, "manual", label, h.depsClock())
	if err != nil {
		var pipList *DepsPipListError
		if errors.As(err, &pipList) {
			auditDeps(r, "deps.snapshot", "pip:snapshot", "snapshot failed: "+err.Error(), false)
			JSON(w, http.StatusBadGateway, APIResponse{
				Success: false,
				Error:   "cannot snapshot: " + pipList.Message,
			})
			return
		}
		auditDeps(r, "deps.snapshot", "pip:snapshot", "snapshot failed: "+err.Error(), false)
		JSON(w, http.StatusInternalServerError, APIResponse{
			Success: false,
			Error:   "cannot write snapshot: " + err.Error(),
		})
		return
	}

	auditDeps(r, "deps.snapshot", "pip:snapshot", "snapshot created", true)
	storage := doc.Storage
	if storage == "" {
		storage = DepsSnapshotStorageFile
	}
	OK(w, map[string]interface{}{
		"snapshot": BuildDepsSnapshotMeta(depsDocToMap(doc)),
		"storage":  storage,
	})
}

// RestoreSnapshot 恢复到一个快照。
//
// 对应 `restore_snapshot`。**dry_run 走的是同一条计算路径**：
// 差异算出来之后才分叉，所以「预览」与「执行」看到的是同一份 diff。
func (h *DepsHandler) RestoreSnapshot(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !DepsSnapshotIDPattern.MatchString(id) {
		BadRequest(w, "invalid snapshot id")
		return
	}

	var body struct {
		DryRun bool `json:"dry_run"`
	}
	if r.ContentLength > 0 {
		if err := DecodeJSON(w, r, &body); err != nil {
			BadRequest(w, ErrInvalidReq)
			return
		}
	}
	dryRun := body.DryRun

	rt := h.depsRuntime(r)
	snapshot, err := LoadDepsSnapshot(r.Context(), rt.DataRoot, id, rt.TenantID)
	if err != nil {
		auditDeps(r, "deps.restore", "pip:snapshot:"+id, "snapshot unreadable: "+err.Error(), false)
		JSON(w, http.StatusBadGateway, APIResponse{
			Success: false,
			Error:   "snapshot is unreadable: " + err.Error(),
		})
		return
	}
	if snapshot == nil {
		NotFound(w, "snapshot "+id+" not found")
		return
	}

	for _, pkg := range snapshot.Packages {
		if _, err := ValidateDepsPackageName(pkg.Name); err != nil {
			BadRequest(w, "snapshot contains an invalid package entry: "+err.Error())
			return
		}
		if _, err := ValidateDepsPipSpec(pkg.Name + "==" + pkg.Version); err != nil {
			BadRequest(w, "snapshot contains an invalid package entry: "+err.Error())
			return
		}
	}

	current, err := CurrentDepsPackages(r.Context())
	if err != nil {
		var pipList *DepsPipListError
		if errors.As(err, &pipList) {
			JSON(w, http.StatusBadGateway, APIResponse{
				Success: false,
				Error:   "cannot read installed packages: " + pipList.Message,
			})
			return
		}
		depsRespondError(w, err)
		return
	}

	diff := ComputeDepsRestoreDiff(snapshot.Packages, current)
	meta := BuildDepsSnapshotMeta(depsDocToMap(*snapshot))

	if dryRun {
		OK(w, map[string]interface{}{
			"dry_run":          true,
			"snapshot":         meta,
			"diff":             diff,
			"job":              nil,
			"restart_required": false,
		})
		return
	}

	if diff.InstallCount > DepsMaxRestoreInstalls {
		auditDeps(r, "deps.restore", "pip:snapshot:"+id, "restore rejected: too many installs", false)
		JSON(w, http.StatusBadRequest, APIResponse{
			Success: false,
			Error: "restore would install " + strconv.Itoa(diff.InstallCount) + " packages (max " +
				strconv.Itoa(DepsMaxRestoreInstalls) + " per run); split the snapshot or rebuild manually",
			Params: map[string]interface{}{"diff": diff},
		})
		return
	}

	if diff.TotalChanges == 0 {
		OK(w, map[string]interface{}{
			"dry_run":          false,
			"snapshot":         meta,
			"diff":             diff,
			"job":              nil,
			"noop":             true,
			"restart_required": false,
		})
		return
	}

	registry := h.depsJobsRegistry()
	if registry.Running() != "" {
		depsRespondError(w, depsBusyError(registry.Running()))
		return
	}

	conflicts := CheckDepsConflicts(r.Context())
	if !conflicts.OK {
		auditDeps(r, "deps.restore", "pip:snapshot:"+id, "restore rejected: dependency conflicts", false)
		message := conflicts.Output
		if message == "" {
			message = "pip check exited with a non-zero status"
		}
		JSON(w, http.StatusConflict, APIResponse{
			Success: false,
			Error: "dependency conflicts detected: the current environment is already broken, " +
				"so installing or restoring on top of it is unsafe",
			Params: map[string]interface{}{"conflicts": message},
		})
		return
	}

	job, ok := registry.Create("restore", id)
	if !ok {
		depsRespondError(w, depsBusyError(registry.Running()))
		return
	}
	go registry.RunDepsRestoreJob(job.ID, id, diff, rt)

	auditDeps(r, "deps.restore", "pip:snapshot:"+id, "restore job queued", true)
	OK(w, map[string]interface{}{
		"dry_run":          false,
		"snapshot":         meta,
		"diff":             diff,
		"job":              job.ToMap(),
		"restart_required": false,
	})
}

func registerDepsRoutes(mux *http.ServeMux, authMW, rlMW routeMiddleware) {
	h := &DepsHandler{}
	readMW := RequirePlatformOwner(auth.PermAdminRead)
	writeMW := RequirePlatformOwner(auth.PermAdminWrite)

	mux.Handle("GET /v1/admin/deps/list", authMW(rlMW(readMW(http.HandlerFunc(h.List)))))
	mux.Handle("GET /v1/admin/deps/search", authMW(rlMW(readMW(http.HandlerFunc(h.Search)))))
	mux.Handle("GET /v1/admin/deps/jobs", authMW(rlMW(readMW(http.HandlerFunc(h.Jobs)))))
	mux.Handle("GET /v1/admin/deps/jobs/{id}", authMW(rlMW(readMW(http.HandlerFunc(h.Job)))))
	mux.Handle("GET /v1/admin/deps/snapshots", authMW(rlMW(readMW(http.HandlerFunc(h.ListSnapshots)))))
	mux.Handle("POST /v1/admin/deps/install", authMW(rlMW(writeMW(http.HandlerFunc(h.Install)))))
	mux.Handle("POST /v1/admin/deps/uninstall", authMW(rlMW(writeMW(http.HandlerFunc(h.Uninstall)))))
	mux.Handle("POST /v1/admin/deps/snapshots", authMW(rlMW(writeMW(http.HandlerFunc(h.CreateSnapshot)))))
	mux.Handle(
		"POST /v1/admin/deps/snapshots/{id}/restore",
		authMW(rlMW(writeMW(http.HandlerFunc(h.RestoreSnapshot)))),
	)
}
