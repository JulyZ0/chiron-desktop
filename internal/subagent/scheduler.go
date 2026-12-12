package subagent

import (
	"fmt"
	"github.com/JulyZ0/chiron-desktop/internal/pathresolve"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// 写调度的常量。对应 subagent/scheduler.py:15-20。
const (
	// SchedulerDefaultMaxConcurrency 是总并发默认上限。
	SchedulerDefaultMaxConcurrency = 6
	// SchedulerDefaultMaxWriters 是写手默认上限。
	SchedulerDefaultMaxWriters = 3
	// SchedulerMaxConcurrencyLimit 是并发上限的绝对上限。
	SchedulerMaxConcurrencyLimit = 32
	// WriteKindFile 表示一条 claim 指向单个文件。
	WriteKindFile = "file"
	// WriteKindDir 表示一条 claim 指向一个目录。
	WriteKindDir = "dir"
)

// 写冲突的消息。
const (
	// WriteConflictRunning 表示与他人正在运行的写 claim 冲突。
	WriteConflictRunning = "write path is claimed by a running subagent; " +
		"wait for it to finish or declare non-overlapping write_paths"
	// WriteConflictParent 表示与父级正在进行的写冲突。
	WriteConflictParent = "write path is claimed by a parent write in progress"
)

// WriteSchedulerWholeWorkspace 是整工作区 claim 的描述前缀。
const WriteSchedulerWholeWorkspace = "whole-workspace"

// ---------- 路径 claim ----------

// WritePathSet 是一组写路径 claim。
type WritePathSet struct {
	Paths []string
	Kinds []string
	// WholeWorkspace 表示「整个工作区」。
	//
	// **它让空集不再等于「没有 claim」**：见 Empty。
	WholeWorkspace bool
	WorkspaceRoot  string
}

// Empty 判断是否没有 claim。
//
// 对应 `empty`。**整工作区 claim 不算空**：
// 它的 Paths 是空的但有意义——一条「我要写全部」的声明。
func (s WritePathSet) Empty() bool {
	return !s.WholeWorkspace && len(s.Paths) == 0
}

// KindAt 返回第 index 条 claim 的类型。
//
// **越界返回文件类型**：Kinds 与 Paths 长度不一致时不该 panic，
// 也不该默认成目录（目录会放宽冲突判断）。
func (s WritePathSet) KindAt(index int) string {
	if index >= 0 && index < len(s.Kinds) {
		return s.Kinds[index]
	}
	return WriteKindFile
}

// KindAtPath 按路径查类型。
func (s WritePathSet) KindAtPath(target string) string {
	for index, path := range s.Paths {
		if path == target {
			return s.KindAt(index)
		}
	}
	return WriteKindFile
}

// Describe 返回 claim 的一行描述。
func (s WritePathSet) Describe() string {
	if s.WholeWorkspace {
		root := s.WorkspaceRoot
		if root == "" {
			root = "-"
		}
		return WriteSchedulerWholeWorkspace + "(" + root + ")"
	}
	if len(s.Paths) == 0 {
		return "(none)"
	}
	return strings.Join(s.Paths, ", ")
}

// EmptyWritePathSet 返回空 claim。
func EmptyWritePathSet() WritePathSet {
	return WritePathSet{}
}

// WholeWorkspaceClaim 构造整工作区 claim。
func WholeWorkspaceClaim(workspaceRoot string) WritePathSet {
	return WritePathSet{
		WholeWorkspace: true,
		WorkspaceRoot:  NormalizeWriteRoot(workspaceRoot),
	}
}

// ---------- 归一 ----------

// NormalizeConcurrencyLimits 归一并发上限。
//
// 对应 normalize_concurrency_limits。**三步**：
//
//	非正值用默认（6 / 3）
//	两者都不超过 32
//	**写手不超过总并发**（writers = min(writers, total)）
//
// 第三步保证「总槽位」是真正的上界：写手上限比总上限大时，
// 写手会被总上限先卡住，那个更大的数字只是误导。
func NormalizeConcurrencyLimits(total, writers int) (int, int) {
	if total <= 0 {
		total = SchedulerDefaultMaxConcurrency
	}
	if writers <= 0 {
		writers = SchedulerDefaultMaxWriters
	}
	if total > SchedulerMaxConcurrencyLimit {
		total = SchedulerMaxConcurrencyLimit
	}
	if writers > SchedulerMaxConcurrencyLimit {
		writers = SchedulerMaxConcurrencyLimit
	}
	if writers > total {
		writers = total
	}
	return total, writers
}

// NormalizeWriteRoot 归一工作区根。
func NormalizeWriteRoot(root string) string {
	text := strings.TrimSpace(root)
	if text == "" {
		return ""
	}
	return resolveForClaim(text)
}

// resolveForClaim 尽量解析成绝对真实路径。
//
// 对应 `_resolve_for_claim`。**解析失败退回 absolutize**：
// 路径可能还不存在（新建文件），那不该让 claim 失败。
func resolveForClaim(target string) string {
	absolute, err := filepath.Abs(target)
	if err != nil {
		absolute = target
	}
	if resolved, evalErr := filepath.EvalSymlinks(absolute); evalErr == nil {
		return resolved
	}
	// **尽量解析已存在的前缀**
	return pathresolve.ResolveAbsolute(absolute)
}

// NormalizeWritePaths 归一写路径声明。
//
// 对应 normalize_write_paths。**六道校验**：
//
//  1. 有路径声明就必须有工作区根
//  2. 每条路径不能为空
//  3. **不允许 glob**（`*` `?` `[`）
//  4. 相对路径按根解析成绝对路径
//  5. **必须在工作区内**
//  6. 重复路径（按折叠后的键）去掉
//
// 第 3 条要有：`write_paths: ["src/*.go"]` 看起来像「我要写 src 下
// 所有 .go」，但冲突检测无法处理模式——它会当成一个字面文件名，
// 于是永远不冲突。静默接受比报错危险得多。
//
// kind 由**尾分隔符或实际是否目录**决定。
func NormalizeWritePaths(workspaceRoot string, raw []string) (WritePathSet, error) {
	root := NormalizeWriteRoot(workspaceRoot)
	if len(raw) == 0 {
		return WritePathSet{}, nil
	}
	if root == "" {
		return WritePathSet{}, fmt.Errorf("write_paths requires a workspace root")
	}

	paths := make([]string, 0, len(raw))
	kinds := make([]string, 0, len(raw))
	seen := make(map[string]struct{}, len(raw))

	for index, entry := range raw {
		text := strings.TrimSpace(entry)
		if text == "" {
			return WritePathSet{}, fmt.Errorf("write_paths[%d]: path is required", index)
		}
		if strings.ContainsAny(text, "*?[") {
			return WritePathSet{}, fmt.Errorf(
				"write_paths[%d]: globs are not allowed (%q)", index, text)
		}

		trailingSep := strings.HasSuffix(text, "/") || strings.HasSuffix(text, "\\")
		body := strings.TrimRight(text, "/\\")
		if body == "" {
			// **全分隔符路径保留原文**（如根自身 `/`）
			body = text
		}

		candidate := body
		if !filepath.IsAbs(candidate) {
			candidate = filepath.Join(root, body)
		}
		resolved := resolveForClaim(candidate)

		if !WithinPath(root, resolved) {
			return WritePathSet{}, fmt.Errorf(
				"write_paths[%d]: %q is outside the workspace", index, text)
		}

		key := FoldPath(resolved)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}

		paths = append(paths, resolved)
		kind := WriteKindFile
		if trailingSep || IsDirectoryPath(resolved) {
			kind = WriteKindDir
		}
		kinds = append(kinds, kind)
	}

	return WritePathSet{Paths: paths, Kinds: kinds, WorkspaceRoot: root}, nil
}

// IsDirectoryPath 判断路径是否是目录。
func IsDirectoryPath(target string) bool {
	info, err := os.Stat(target)
	if err != nil {
		return false
	}
	return info.IsDir()
}

// FoldPath 折叠路径以便比较。
//
// 对应 `os.path.normcase(os.path.normpath(...))`。
// normcase 在 Windows 上转小写——路径比较要大小写不敏感。
func FoldPath(target string) string {
	return strings.ToLower(filepath.Clean(target))
}

// WithinPath 判断 path 是否在 root 之内（含相等）。
//
// 对应 `_within`。**空根或空路径一律 false**：
//
//	没有根就没有「之内」这个概念，返回 true 会让任意路径
//	都变成「在工作区内」。
//
// 比较用**折叠后的前缀 + 分隔符**，避免 `/a/b` 匹配 `/a/bc`。
func WithinPath(root, target string) bool {
	if root == "" || target == "" {
		return false
	}
	foldedRoot := FoldPath(root)
	foldedTarget := FoldPath(target)
	if foldedRoot == foldedTarget {
		return true
	}
	trimmed := strings.TrimRight(foldedRoot, string(filepath.Separator))
	return strings.HasPrefix(foldedTarget, trimmed+string(filepath.Separator))
}

// ---------- 重叠判定 ----------

// ScheduleOverlaps 判断两个 claim 在调度上是否冲突。
//
// 对应 schedule_overlaps。**这是宽松版**，与 ClaimsOverlap 有意不同：
//
//   - 有整工作区 → 交给严格的 ClaimsOverlap
//   - 两路径互不嵌套 → 不冲突
//   - **两条都是目录 → 不冲突**
//
// 那条目录豁免是有意的：目录 claim 表示「我会往里写」，
// 是**范围声明**而不是排他锁。两个子代理各自声明一个目录
// （即使嵌套）可以共存——真正会冲突的是「一个声明目录、
// 另一个声明该目录下的某个文件」。
func ScheduleOverlaps(a, b WritePathSet) bool {
	if a.Empty() || b.Empty() {
		return false
	}
	if a.WholeWorkspace || b.WholeWorkspace {
		return ClaimsOverlap(a, b)
	}

	for i, pathA := range a.Paths {
		for j, pathB := range b.Paths {
			if !(WithinPath(pathA, pathB) || WithinPath(pathB, pathA)) {
				continue
			}
			// **两个目录 claim 共存**
			if a.KindAt(i) == WriteKindDir && b.KindAt(j) == WriteKindDir {
				continue
			}
			return true
		}
	}
	return false
}

// ClaimsOverlap 判断两个 claim 是否有任何重叠。
//
// 对应 claims_overlap。**严格版**：没有任何类型豁免。
//
// 整工作区情形：**任一根为空就判重叠**（fail-closed）。
// 不知道根就无法证明不重叠，那种不确定必须当成冲突。
func ClaimsOverlap(a, b WritePathSet) bool {
	if a.Empty() || b.Empty() {
		return false
	}

	if a.WholeWorkspace || b.WholeWorkspace {
		if a.WorkspaceRoot == "" || b.WorkspaceRoot == "" {
			return true
		}
		return WithinPath(a.WorkspaceRoot, b.WorkspaceRoot) ||
			WithinPath(b.WorkspaceRoot, a.WorkspaceRoot)
	}

	for _, pathA := range a.Paths {
		for _, pathB := range b.Paths {
			if WithinPath(pathA, pathB) || WithinPath(pathB, pathA) {
				return true
			}
		}
	}
	return false
}

// ---------- 请求 ----------

// AcquireRequest 是一次槽位申请。
type AcquireRequest struct {
	Writer bool
	Paths  WritePathSet
	// Nested 表示这是嵌套子代理（父已持有槽位）。
	Nested bool
	// ParentClaimID 是父级的 claim id。
	ParentClaimID int
}

// LiveClaim 是一个正在运行的 claim。
type LiveClaim struct {
	ClaimID       int
	Writer        bool
	Paths         WritePathSet
	ParentClaimID int
}

// ParentClaim 是父级持有的写声明。
type ParentClaim struct {
	ClaimID int
	Paths   WritePathSet
}

// SchedulerWaiter 是一个排队中的申请。
type SchedulerWaiter struct {
	Request AcquireRequest
	// ClaimID 在获准时写入（0 表示还在等）。
	ClaimID int
}

// ---------- 调度状态 ----------

// SchedulerState 是写调度的全部可变状态。
//
// 抽出来是为了让**排队优先级逻辑可以脱离异步机制被测试**。
// 真实调度器在外面套一把锁与一个通知通道。
type SchedulerState struct {
	MaxTotal   int
	MaxWriters int

	ActiveTotal   int
	ActiveWriters int

	Active  []LiveClaim
	Parents []ParentClaim
	Waiters []SchedulerWaiter

	NextID int
}

// NewSchedulerState 构造空的调度状态。
func NewSchedulerState(maxTotal, maxWriters int) *SchedulerState {
	total, writers := NormalizeConcurrencyLimits(maxTotal, maxWriters)
	return &SchedulerState{MaxTotal: total, MaxWriters: writers}
}

// Effective 归一请求。
//
// 对应 `_effective`。**写了东西却没声明路径 → 整工作区 claim**：
//
// 一个声明自己会写的子代理，如果没说写哪里，唯一安全的假设
// 就是「它可能写任何地方」。
func (s *SchedulerState) Effective(request AcquireRequest) AcquireRequest {
	if request.Writer && request.Paths.Empty() {
		request.Paths = WholeWorkspaceClaim(WorkspaceRootOf(request.Paths))
	}
	return request
}

// WorkspaceRootOf 取 claim 里记录的工作区根。
func WorkspaceRootOf(paths WritePathSet) string {
	return paths.WorkspaceRoot
}

// CanStartLocked 判断请求能否立即启动。
//
// 对应 `_can_start_locked`。**五道检查**：
//
//  1. 总并发满 → 拒绝（给出 n/m）
//  2. 非写手 → **直接通过**（读的可以进）
//  3. 写手满 → 拒绝（给出 n/m）
//  4. **整工作区 claim 与任何运行中的写手冲突**
//  5. 与运行中 claim / 父级 claim 重叠 → 拒绝
//
// 第 4 条先于第 5 条：整工作区不需要逐对比较，
// 它和任何写手都不能共存。给出更具体的原因。
func (s *SchedulerState) CanStartLocked(request AcquireRequest) (bool, string) {
	if s.ActiveTotal >= s.MaxTotal {
		return false, fmt.Sprintf(
			"subagent concurrency limit reached (%d/%d)", s.ActiveTotal, s.MaxTotal)
	}
	if !request.Writer {
		return true, ""
	}
	if s.ActiveWriters >= s.MaxWriters {
		return false, fmt.Sprintf(
			"writer concurrency limit reached (%d/%d)", s.ActiveWriters, s.MaxWriters)
	}

	if request.Paths.WholeWorkspace {
		for _, live := range s.Active {
			if live.Writer {
				return false, "whole-workspace claim conflicts with a running writer"
			}
		}
	}

	for _, live := range s.Active {
		if ScheduleOverlaps(request.Paths, live.Paths) {
			return false, WriteConflictRunning
		}
	}
	for _, parent := range s.Parents {
		if parent.ClaimID == request.ParentClaimID {
			continue
		}
		if ScheduleOverlaps(request.Paths, parent.Paths) {
			return false, WriteConflictParent
		}
	}
	return true, ""
}

// HoldsParentClaimLocked 判断 claim id 是否是已登记的父级声明。
func (s *SchedulerState) HoldsParentClaimLocked(claimID int) bool {
	if claimID == 0 {
		return false
	}
	for _, parent := range s.Parents {
		if parent.ClaimID == claimID {
			return true
		}
	}
	return false
}

// CanStartIncomingLocked 判断新来的请求能否立即启动（考虑排队优先级）。
//
// 对应 `_can_start_incoming_locked`。**已排队的整工作区写手有优先权**：
//
// 一个「要写全部」的写手一旦在排队，后来的小写手不能插队。
// 否则源源不断的小 claim 会让那个大的永远等不到——那是饥饿。
//
// 但**父级 claim 的持有者不受此限**：它在为自己已经占着的槽
// 做事，不该被别人的排队顺序卡住。
func (s *SchedulerState) CanStartIncomingLocked(request AcquireRequest) (bool, string) {
	if request.Writer && !s.HoldsParentClaimLocked(request.ParentClaimID) {
		for _, waiter := range s.Waiters {
			if waiter.Request.Writer && waiter.Request.Paths.WholeWorkspace {
				return false, "a queued whole-workspace writer has priority"
			}
		}
	}
	return s.CanStartLocked(request)
}

// ConflictWithOthersLocked 检查一组路径与其他人是否冲突。
//
// 对应 `_conflict_with_others_locked`。**skipID 的意义**：
//
//	它指向「发起这次检查的那个 claim」。跳过自己，并且
//	**把自己记录的父级 claim 也一起跳过**——父级的那份声明
//	本来就是为这个 claim 铺的路，不算别人的冲突。
func (s *SchedulerState) ConflictWithOthersLocked(skipID int, paths WritePathSet) string {
	if paths.Empty() {
		return ""
	}

	callerParent := 0
	if skipID != 0 {
		for _, live := range s.Active {
			if live.ClaimID == skipID {
				callerParent = live.ParentClaimID
				break
			}
		}
	}

	for _, live := range s.Active {
		if live.ClaimID == skipID {
			continue
		}
		if ScheduleOverlaps(live.Paths, paths) {
			return WriteConflictRunning
		}
	}
	for _, parent := range s.Parents {
		if parent.ClaimID == callerParent {
			continue
		}
		if ScheduleOverlaps(parent.Paths, paths) {
			return WriteConflictParent
		}
	}
	return ""
}

// ActivateLocked 激活一个请求，返回 claim id。
func (s *SchedulerState) ActivateLocked(request AcquireRequest) int {
	s.ActiveTotal++
	s.NextID++
	claimID := s.NextID
	if request.Writer {
		s.ActiveWriters++
	}
	s.Active = append(s.Active, LiveClaim{
		ClaimID:       claimID,
		Writer:        request.Writer,
		Paths:         request.Paths,
		ParentClaimID: request.ParentClaimID,
	})
	return claimID
}

// DeactivateLocked 释放一个 claim。
func (s *SchedulerState) DeactivateLocked(claimID int) {
	for index, live := range s.Active {
		if live.ClaimID != claimID {
			continue
		}
		s.Active = append(s.Active[:index], s.Active[index+1:]...)
		if s.ActiveTotal > 0 {
			s.ActiveTotal--
		}
		if live.Writer && s.ActiveWriters > 0 {
			s.ActiveWriters--
		}
		return
	}
}

// PumpWaitersLocked 唤醒能启动的排队者。
//
// 对应 `_pump_waiters_locked`。**整工作区写手一旦出现，
// 后续的写手全部让路**：
//
//	whole_writer_pending = true 之后，writer 请求只入 remaining 不尝试启动
//	非 writer 请求照常尝试
//
// 这让大的那次声明不会被后来的小声明无限插队。
func (s *SchedulerState) PumpWaitersLocked() []int {
	if len(s.Waiters) == 0 {
		return nil
	}

	remaining := make([]SchedulerWaiter, 0, len(s.Waiters))
	granted := make([]int, 0, len(s.Waiters))
	wholeWriterPending := false

	for _, waiter := range s.Waiters {
		request := waiter.Request

		if wholeWriterPending && request.Writer &&
			!s.HoldsParentClaimLocked(request.ParentClaimID) {
			remaining = append(remaining, waiter)
			continue
		}

		ok, _ := s.CanStartLocked(request)
		if ok {
			waiter.ClaimID = s.ActivateLocked(request)
			granted = append(granted, waiter.ClaimID)
			continue
		}

		remaining = append(remaining, waiter)
		if request.Writer && request.Paths.WholeWorkspace {
			wholeWriterPending = true
		}
	}

	s.Waiters = remaining
	return granted
}

// ReserveParentWrite 登记一个父级写声明。
func (s *SchedulerState) ReserveParentWrite(paths WritePathSet) (int, error) {
	if paths.Empty() {
		return 0, nil
	}
	if conflict := s.ConflictWithOthersLocked(0, paths); conflict != "" {
		return 0, fmt.Errorf("%s", conflict)
	}
	s.NextID++
	claimID := s.NextID
	s.Parents = append(s.Parents, ParentClaim{ClaimID: claimID, Paths: paths})
	return claimID, nil
}

// ReleaseParentWrite 释放父级写声明。
func (s *SchedulerState) ReleaseParentWrite(claimID int) {
	remaining := make([]ParentClaim, 0, len(s.Parents))
	for _, parent := range s.Parents {
		if parent.ClaimID != claimID {
			remaining = append(remaining, parent)
		}
	}
	s.Parents = remaining
}

// ---------- 线程安全外壳 ----------

// WriteScheduler 是带锁的写调度器。
//
// 对应 WriteScheduler。**没有队列等待**：Go 侧把「等」留给调用方
// （用 TryAcquire 重试或自带阻塞原语），这个类型只负责
// 状态与决策——那是唯一需要精确的那部分。
type WriteScheduler struct {
	mu    sync.Mutex
	state *SchedulerState
	root  string
}

// NewWriteScheduler 返回一个写调度器。
func NewWriteScheduler(workspaceRoot string, maxTotal, maxWriters int) *WriteScheduler {
	return &WriteScheduler{
		state: NewSchedulerState(maxTotal, maxWriters),
		root:  NormalizeWriteRoot(workspaceRoot),
	}
}

// Limits 返回 (总并发上限, 写手上限)。
func (s *WriteScheduler) Limits() (int, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state.MaxTotal, s.state.MaxWriters
}

// WorkspaceRoot 返回工作区根。
func (s *WriteScheduler) WorkspaceRoot() string { return s.root }

// ActiveCounts 返回 (运行中总数, 运行中写手数)。
func (s *WriteScheduler) ActiveCounts() (int, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state.ActiveTotal, s.state.ActiveWriters
}

// ActiveWriterClaims 返回运行中写手的 claim。
func (s *WriteScheduler) ActiveWriterClaims() []WritePathSet {
	s.mu.Lock()
	defer s.mu.Unlock()

	out := make([]WritePathSet, 0, len(s.state.Active))
	for _, live := range s.state.Active {
		if live.Writer {
			out = append(out, live.Paths)
		}
	}
	return out
}

// PendingWaiterCount 返回排队者数量。
func (s *WriteScheduler) PendingWaiterCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.state.Waiters)
}

// TryClaimWritePaths 探测路径是否有冲突（不占用槽位）。
func (s *WriteScheduler) TryClaimWritePaths(paths WritePathSet) string {
	if paths.Empty() {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// 与 TryAcquire/ReserveParentWrite 保持同一套规范化；否则调用方传
	// 8.3 短名时，前缀比较会把同一文件当成两个位置而漏判冲突。
	paths = s.fillRoot(paths)
	return s.state.ConflictWithOthersLocked(0, paths)
}

// TryAcquire 尝试获取一个槽位。
//
// **冲突时返回错误而不是阻塞**。`nested` 请求按源实现**快速失败**：
// 嵌套子代理不能排队——父级正占着它要等的那个槽，排队等于死锁。
//
// 返回 (释放函数, claim id, 错误)。释放函数幂等。
func (s *WriteScheduler) TryAcquire(request AcquireRequest) (func(), int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	request.Paths = s.fillRoot(request.Paths)
	effective := s.state.Effective(request)

	ok, reason := s.state.CanStartIncomingLocked(effective)
	if ok {
		claimID := s.state.ActivateLocked(effective)
		return s.makeRelease(claimID), claimID, nil
	}

	if effective.Nested {
		return nil, 0, fmt.Errorf(
			"%s; nested subagents fail fast instead of queueing "+
				"(the parent holds the slot they would wait for)", reason)
	}

	// **不排队，也不登记排队者**。
	//
	// 这是一个真实缺陷的修正：第一版在这里把请求追加到
	// `Waiters`，但那个排队者后来被 `PumpWaitersLocked`
	// 授予槽位时，**没有任何调用方拿得到它的释放函数**——
	// `TryAcquire` 已经返回了错误。那个槽位永远不会释放，
	// 累积到上限之后调度器就死了。
	//
	// 排队需要「等待者持有授予结果」这个前提，而 Go 侧把等待
	// 交给调用方。所以这个壳只报冲突，不代表调用方排队。
	// 排队优先级逻辑本身在 `SchedulerState` 里，已被直接测试覆盖。
	return nil, 0, fmt.Errorf("%s", reason)
}

// fillRoot 给空的 claim 补上调度器的工作区根，并把根与路径解析成真实路径。
//
// 冲突检测（WithinPath）是字符串前缀比较。调用方可能传 8.3 短名
// （`C:\Users\RUNNER~1\...`）或符号链接形式的路径；不先展开的话，
// 同一个文件的两种写法会被当成两个位置，冲突检测会漏判。
func (s *WriteScheduler) fillRoot(paths WritePathSet) WritePathSet {
	if paths.WorkspaceRoot == "" {
		paths.WorkspaceRoot = s.root
	} else {
		paths.WorkspaceRoot = resolveForClaim(paths.WorkspaceRoot)
	}
	if len(paths.Paths) > 0 {
		resolved := make([]string, len(paths.Paths))
		for index, path := range paths.Paths {
			if path == "" {
				continue
			}
			if !filepath.IsAbs(path) {
				path = filepath.Join(paths.WorkspaceRoot, path)
			}
			resolved[index] = resolveForClaim(path)
		}
		paths.Paths = resolved
	}
	return paths
}

// makeRelease 构造幂等的释放函数。
func (s *WriteScheduler) makeRelease(claimID int) func() {
	released := false
	var once sync.Mutex

	return func() {
		once.Lock()
		if released {
			once.Unlock()
			return
		}
		released = true
		once.Unlock()

		s.mu.Lock()
		defer s.mu.Unlock()
		s.state.DeactivateLocked(claimID)
		s.state.PumpWaitersLocked()
	}
}

// ReserveParentWrite 登记父级写声明。
func (s *WriteScheduler) ReserveParentWrite(paths WritePathSet) (func(), int, error) {
	paths = s.fillRoot(paths)
	if paths.Empty() {
		return func() {}, 0, nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	claimID, err := s.state.ReserveParentWrite(paths)
	if err != nil {
		return nil, 0, err
	}

	released := false
	var once sync.Mutex
	release := func() {
		once.Lock()
		if released {
			once.Unlock()
			return
		}
		released = true
		once.Unlock()

		s.mu.Lock()
		defer s.mu.Unlock()
		s.state.ReleaseParentWrite(claimID)
		s.state.PumpWaitersLocked()
	}
	return release, claimID, nil
}

// DescribeWriteScheduler 返回调度器的一行描述。
func DescribeWriteScheduler(s *WriteScheduler) string {
	if s == nil {
		return "write scheduler: none"
	}
	total, writers := s.Limits()
	activeTotal, activeWriters := s.ActiveCounts()
	return fmt.Sprintf(
		"write scheduler: %d/%d active, %d/%d writers, %d queued (root=%s)",
		activeTotal, total, activeWriters, writers, s.PendingWaiterCount(),
		describeRoot(s.WorkspaceRoot()))
}

// describeRoot 描述根（空时给占位）。
func describeRoot(root string) string {
	if root == "" {
		return "-"
	}
	return root
}
