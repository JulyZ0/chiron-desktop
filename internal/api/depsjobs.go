package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// 这一层对应 `python-engine/app/api/deps.py` 的作业表与作业执行
// （`_jobs` / `_running_job_id` / `_run_install_job` / `_run_restore_job`）。
//
// **作业表是进程内状态**。Python 侧也一样——它没有把作业写进 Redis，
// 所以引擎重启后「正在装的包」就失联了。切到 Go 之后这一点没有变好，
// 但也没有变坏：`restart_required` 一直在提示用户重启。
//
// 并发口径（与 Python 一致）：
//
//	同一时刻只有一个「变更类」任务
//	install 撞上同一个 target 的未完成作业时**复用**那个作业，不报错
//	uninstall / restore 撞上就 409
const (
	// DepsJobRetention 是作业记录的保留时长。
	DepsJobRetention = 3600 * time.Second
	// DepsMaxJobEntries 是作业表上限。
	DepsMaxJobEntries = 50
)

// DepsJob 是一个依赖作业。
//
// 字段名与 Python 的 `DepJob.to_dict()` 逐个对齐；
// `returncode` 与 `finished_at` 是**可为空**的，所以用指针。
type DepsJob struct {
	ID              string
	Kind            string
	Target          string
	Status          string
	Message         string
	Progress        int
	Output          string
	ReturnCode      *int
	RestartRequired bool
	CreatedAt       float64
	FinishedAt      *float64
}

// ToMap 把作业转成响应里的那张 map。
func (j DepsJob) ToMap() map[string]any {
	var returnCode any
	if j.ReturnCode != nil {
		returnCode = *j.ReturnCode
	}
	var finishedAt any
	if j.FinishedAt != nil {
		finishedAt = *j.FinishedAt
	}
	return map[string]any{
		"id":               j.ID,
		"kind":             j.Kind,
		"target":           j.Target,
		"status":           j.Status,
		"message":          j.Message,
		"progress":         j.Progress,
		"output":           j.Output,
		"returncode":       returnCode,
		"restart_required": j.RestartRequired,
		"created_at":       j.CreatedAt,
		"finished_at":      finishedAt,
	}
}

// depsCopy 返回作业的副本（读出临界区之后再用）。
func (j DepsJob) depsCopy() DepsJob {
	out := j
	if j.ReturnCode != nil {
		value := *j.ReturnCode
		out.ReturnCode = &value
	}
	if j.FinishedAt != nil {
		value := *j.FinishedAt
		out.FinishedAt = &value
	}
	return out
}

// DepsJobs 是作业表。
//
// **值语义的对象都要在锁内读**：作业在 goroutine 里跑，handler 在读，
// 把 *DepsJob 递出去就等于把数据竞争递出去。
type DepsJobs struct {
	mu      sync.Mutex
	jobs    map[string]*DepsJob
	running string
	now     func() time.Time
}

// NewDepsJobs 建一个空的作业表。
func NewDepsJobs() *DepsJobs {
	return &DepsJobs{jobs: map[string]*DepsJob{}, now: time.Now}
}

func (r *DepsJobs) clock() time.Time {
	if r != nil && r.now != nil {
		return r.now()
	}
	return time.Now()
}

// pruneLocked 清理过期与超额作业。
//
// 对应 `_prune_jobs`。两条规则：超过 1 小时的已完成作业删掉；
// 总数超过上限时**按完成时间从旧到新删**——没完成的作业不删，
// 删了会让用户正在等的那个任务凭空消失。
func (r *DepsJobs) pruneLocked() {
	now := r.clock()
	nowEpoch := float64(now.UnixNano()) / 1e9
	for id, job := range r.jobs {
		if job.FinishedAt == nil {
			continue
		}
		if nowEpoch-*job.FinishedAt > DepsJobRetention.Seconds() {
			delete(r.jobs, id)
		}
	}
	if len(r.jobs) <= DepsMaxJobEntries {
		return
	}
	finished := make([]*DepsJob, 0, len(r.jobs))
	for _, job := range r.jobs {
		if job.FinishedAt != nil {
			finished = append(finished, job)
		}
	}
	sort.Slice(finished, func(i, j int) bool {
		return *finished[i].FinishedAt < *finished[j].FinishedAt
	})
	for i := 0; i < len(finished) && len(r.jobs) > DepsMaxJobEntries; i++ {
		delete(r.jobs, finished[i].ID)
	}
}

// appendOutputLocked 往作业日志尾部追加文本。
//
// 对应 `_append_job_output`：只保留最后 8000 字符。日志是实时刷的，
// `pip install` 在编译包时能刷出几十 MB，没有上限就是内存泄漏。
func (r *DepsJobs) appendOutputLocked(job *DepsJob, text string) {
	if job == nil || text == "" {
		return
	}
	combined := job.Output + text
	if len([]rune(combined)) > DepsMaxJobLogChars {
		combined = string([]rune(combined)[len([]rune(combined))-DepsMaxJobLogChars:])
	}
	job.Output = combined
}

// AppendOutput 往指定作业追加日志。
func (r *DepsJobs) AppendOutput(jobID, text string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.appendOutputLocked(r.jobs[jobID], text)
}

// update 在锁内改一个作业。
func (r *DepsJobs) update(jobID string, mutate func(*DepsJob)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if job, ok := r.jobs[jobID]; ok {
		mutate(job)
	}
}

// Running 返回当前正在跑的任务标记。
func (r *DepsJobs) Running() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.running
}

// Claim 占用「单任务」名额。
//
// 返回 false 表示已经有一个任务在跑。**这个占用是整段时间的**：
// install 作业在 goroutine 里跑完才释放，不是请求返回就释放。
func (r *DepsJobs) Claim(marker string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.running != "" {
		return false
	}
	r.running = marker
	return true
}

// Release 释放名额（只有自己占的那个才会被释放）。
func (r *DepsJobs) Release(marker string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.running == marker {
		r.running = ""
	}
}

// Create 建一个作业并占用名额。
//
// 对应 install / restore 里的 `_jobs[job.id] = job; _running_job_id = job.id`。
// 返回 (作业, false) 表示已有任务在跑。
func (r *DepsJobs) Create(kind, target string) (*DepsJob, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.running != "" {
		return nil, false
	}
	r.pruneLocked()
	nowEpoch := float64(r.clock().UnixNano()) / 1e9
	job := &DepsJob{
		ID:        depsRandomHex(12),
		Kind:      kind,
		Target:    target,
		Status:    "queued",
		Message:   "queued",
		CreatedAt: nowEpoch,
	}
	r.jobs[job.ID] = job
	r.running = job.ID
	copied := job.depsCopy()
	return &copied, true
}

// FindReusable 找出同一个 target 的未完成作业。
//
// 对应 install 里的复用分支：同一个 spec 已经在装，直接返回那个作业，
// 比报 409 更有用——用户的意图已经满足了。
func (r *DepsJobs) FindReusable(target string) (*DepsJob, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.running == "" {
		return nil, false
	}
	job, ok := r.jobs[r.running]
	if !ok || job.FinishedAt != nil || job.Target != target {
		return nil, false
	}
	copied := job.depsCopy()
	return &copied, true
}

// Finish 结束一个作业并释放名额。
func (r *DepsJobs) Finish(jobID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	job, ok := r.jobs[jobID]
	if !ok {
		if r.running == jobID {
			r.running = ""
		}
		return
	}
	nowEpoch := float64(r.clock().UnixNano()) / 1e9
	job.FinishedAt = &nowEpoch
	if r.running == jobID {
		r.running = ""
	}
}

// List 列出作业（按创建时间逆序）。
//
// 对应 `list_jobs`。
func (r *DepsJobs) List(activeOnly bool) map[string]any {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pruneLocked()

	items := make([]*DepsJob, 0, len(r.jobs))
	for _, job := range r.jobs {
		if activeOnly && job.FinishedAt != nil {
			continue
		}
		items = append(items, job)
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].CreatedAt > items[j].CreatedAt
	})
	if len(items) > DepsMaxJobEntries {
		items = items[:DepsMaxJobEntries]
	}

	out := make([]map[string]any, 0, len(items))
	for _, job := range items {
		out = append(out, job.ToMap())
	}
	return map[string]any{"jobs": out, "active": r.running}
}

// Get 取一个作业。
func (r *DepsJobs) Get(jobID string) (map[string]any, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pruneLocked()
	job, ok := r.jobs[jobID]
	if !ok {
		return nil, false
	}
	return job.ToMap(), true
}

// depsRandomHex 生成 n 位小写十六进制随机串。
//
// 对应 `uuid.uuid4().hex[:n]`。作业 ID 与快照 ID 的随机段都用它。
func depsRandomHex(n int) string {
	if n <= 0 {
		return ""
	}
	buf := make([]byte, (n+1)/2)
	if _, err := rand.Read(buf); err != nil {
		// 读不到熵时退到纳秒：作业 ID 只需要「同一秒内不重复」。
		return fmt.Sprintf("%0*x", n, time.Now().UnixNano())[:n]
	}
	return hex.EncodeToString(buf)[:n]
}

// ---------- 当前包列表与冲突预检 ----------

// DepsPipListError 是「读不出当前包列表」。
//
// 对应 `PipListError`：与一般错误区分开，因为它的含义是
// 「环境现在不可读」，而不是「这次操作失败」。
type DepsPipListError struct {
	Message string
}

func (e *DepsPipListError) Error() string { return e.Message }

// CurrentDepsPackages 读当前已安装的包。
//
// 对应 `_current_packages`。**工具不可用时用元数据顶上**：
// 这条降级是「切到 Go」的实际收益之一——列包不再需要引擎活着。
func CurrentDepsPackages(ctx context.Context) ([]DepsPackage, error) {
	run := depsRunTool(ctx, "list", nil, DepsListTimeout, nil)
	if !run.Ran() {
		return ListDepsMetadataPackages(ResolveDepsPython()), nil
	}
	result := *run.Result
	if !result.OK {
		reason := fmt.Sprintf("%s list exited with code %d", run.Tool.Kind, result.ReturnCode)
		if result.TimedOut {
			reason = fmt.Sprintf("%s list timed out after %ds", run.Tool.Kind, int(DepsListTimeout.Seconds()))
		}
		return nil, &DepsPipListError{
			Message: reason + ": " + depsTailBytes(result.Output, 500),
		}
	}
	packages, err := ParseDepsPipList(result.Output)
	if err != nil {
		return nil, &DepsPipListError{Message: err.Error()}
	}
	return packages, nil
}

// DepsConflictCheck 是 `pip check` 的结果。
//
// 对应 `ConflictCheck`。`OK` 的语义是「可以继续装」——
// 跳过与超时都算可以继续。
type DepsConflictCheck struct {
	OK       bool
	Output   string
	TimedOut bool
	Skipped  bool
	Note     string
	Tool     string
}

// CheckDepsConflicts 跑一次依赖冲突预检。
//
// 对应 `check_dependency_conflicts`。**四支「可以继续」**：
//
//	工具不可用（跳过）
//	超时（跳过，但作业日志里要留一句）
//	退出码 0
//	uv 不支持 `pip check`（旧版 uv）
//
// 只有「真的报冲突」才阻止安装：当前环境已经坏了，再装一层只会
// 让它更难修。
func CheckDepsConflicts(ctx context.Context) DepsConflictCheck {
	run := depsRunTool(ctx, "check", nil, DepsConflictCheckTimeout, nil)
	if !run.Ran() {
		return DepsConflictCheck{OK: true, Skipped: true, Note: run.SkippedReason, Tool: run.Tool.Kind}
	}
	result := *run.Result
	if result.TimedOut {
		return DepsConflictCheck{OK: true, TimedOut: true, Tool: run.Tool.Kind}
	}
	if result.OK {
		return DepsConflictCheck{OK: true, Tool: run.Tool.Kind}
	}
	if run.Tool.Kind == DepsToolUV && DepsUVCheckUnsupported(result) {
		return DepsConflictCheck{
			OK: true, Skipped: true, Tool: run.Tool.Kind,
			Note: "uv pip check is unavailable in this uv build; dependency pre-check skipped",
		}
	}
	text := strings.TrimSpace(RedactDepsOutput(result.Output))
	if runes := []rune(text); len(runes) > DepsMaxConflictOutputChars {
		text = string(runes[len(runes)-DepsMaxConflictOutputChars:])
	}
	return DepsConflictCheck{OK: false, Output: text, Tool: run.Tool.Kind}
}

// ---------- 快照捕获 ----------

// DepsRuntime 是一次作业的上下文（数据目录 + 身份）。
type DepsRuntime struct {
	DataRoot string
	TenantID int
	UserID   string
}

// CaptureDepsSnapshot 读当前包列表并存成快照。
//
// 对应 `capture_snapshot`：**改环境之前先留一份清单**。
func CaptureDepsSnapshot(rt DepsRuntime, trigger, label string, now time.Time) (DepsSnapshotDoc, error) {
	packages, err := CurrentDepsPackages(context.Background())
	if err != nil {
		return DepsSnapshotDoc{}, err
	}
	pythonExe := ResolveDepsPython()
	return SaveDepsSnapshot(
		context.Background(), rt.DataRoot, packages, trigger, NormalizeDepsSnapshotLabel(label),
		rt.TenantID, rt.UserID, DepsPythonVersion(pythonExe), pythonExe,
		depsRandomHex(6), now,
	)
}

// depsSnapshotBeforeMutation 在改环境前留快照，失败只写日志。
//
// 对应 `_snapshot_before_mutation`：**快照失败不阻止安装**。
// 装包是用户要的，快照是保险；保险买不到不该让交易失败。
func depsSnapshotBeforeMutation(rt DepsRuntime, jobs *DepsJobs, jobID, trigger, label string, now time.Time) {
	doc, err := CaptureDepsSnapshot(rt, trigger, label, now)
	if err != nil {
		jobs.AppendOutput(jobID, fmt.Sprintf("pre-change snapshot failed (continuing): %v\n", err))
		return
	}
	storage := doc.Storage
	if storage == "" {
		storage = DepsSnapshotStorageFile
	}
	jobs.AppendOutput(jobID, fmt.Sprintf("snapshot created before %s (storage=%s)\n", trigger, storage))
}
