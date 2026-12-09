package subagent

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestSchedulerConstants(t *testing.T) {
	if SchedulerDefaultMaxConcurrency != 6 {
		t.Fatalf("总并发默认不对：%d", SchedulerDefaultMaxConcurrency)
	}
	if SchedulerDefaultMaxWriters != 3 {
		t.Fatalf("写手默认不对：%d", SchedulerDefaultMaxWriters)
	}
	if SchedulerMaxConcurrencyLimit != 32 {
		t.Fatalf("绝对上限不对：%d", SchedulerMaxConcurrencyLimit)
	}
	if WriteKindFile != "file" || WriteKindDir != "dir" {
		t.Fatalf("类型常量不对：%q/%q", WriteKindFile, WriteKindDir)
	}
	if !strings.Contains(WriteConflictRunning, "wait for it to finish") {
		t.Fatalf("运行冲突消息不对：%q", WriteConflictRunning)
	}
	if !strings.Contains(WriteConflictParent, "parent write") {
		t.Fatalf("父级冲突消息不对：%q", WriteConflictParent)
	}
}

// ---------- claim 集合 ----------

// **整工作区 claim 不算空**。
func TestWritePathSetEmpty(t *testing.T) {
	if !(WritePathSet{}).Empty() {
		t.Fatal("空集应是空")
	}
	// **有路径不算空**
	if (WritePathSet{Paths: []string{"/a"}}).Empty() {
		t.Fatal("有路径不该是空")
	}
	// **整工作区不算空**
	if (WritePathSet{WholeWorkspace: true}).Empty() {
		t.Fatal("整工作区不该是空")
	}
}

// **越界返回文件类型**（目录会放宽冲突判断）。
func TestWritePathSetKindAt(t *testing.T) {
	paths := WritePathSet{
		Paths: []string{"/a", "/b"},
		Kinds: []string{WriteKindDir},
	}

	if paths.KindAt(0) != WriteKindDir {
		t.Fatal("第 0 条应是目录")
	}
	// **越界 → 文件**
	if paths.KindAt(1) != WriteKindFile {
		t.Fatalf("越界应是文件：%q", paths.KindAt(1))
	}
	if paths.KindAt(99) != WriteKindFile {
		t.Fatal("远大越界应是文件")
	}
	if paths.KindAt(-1) != WriteKindFile {
		t.Fatal("负索引应是文件")
	}
}

func TestWritePathSetKindsAlign(t *testing.T) {
	paths := WritePathSet{
		Paths: []string{"/a", "/b"},
		Kinds: []string{WriteKindDir, WriteKindFile},
	}

	if paths.KindAtPath("/a") != WriteKindDir {
		t.Fatal("/a 应是目录")
	}
	if paths.KindAtPath("/b") != WriteKindFile {
		t.Fatal("/b 应是文件")
	}
	// 未登记 → 文件
	if paths.KindAtPath("/c") != WriteKindFile {
		t.Fatal("未登记应是文件")
	}
}

func TestWritePathSetDescribe(t *testing.T) {
	// 整工作区
	got := (WritePathSet{WholeWorkspace: true, WorkspaceRoot: "/ws"}).Describe()
	if got != "whole-workspace(/ws)" {
		t.Fatalf("描述不对：%q", got)
	}
	// 整工作区无根
	got = (WritePathSet{WholeWorkspace: true}).Describe()
	if !strings.Contains(got, "( -)") && !strings.Contains(got, "(-)") {
		t.Fatalf("应给占位：%q", got)
	}
	// 空
	if got := (WritePathSet{}).Describe(); got != "(none)" {
		t.Fatalf("应是 none：%q", got)
	}
	// 多路径
	got = (WritePathSet{Paths: []string{"/a", "/b"}}).Describe()
	if got != "/a, /b" {
		t.Fatalf("描述不对：%q", got)
	}
}

// ---------- 并发上限归一 ----------

// **写手不超过总并发**。
func TestNormalizeConcurrencyLimits(t *testing.T) {
	// 正常
	total, writers := NormalizeConcurrencyLimits(4, 2)
	if total != 4 || writers != 2 {
		t.Fatalf("应保留：%d/%d", total, writers)
	}

	// **非正值用默认**
	total, writers = NormalizeConcurrencyLimits(0, 0)
	if total != SchedulerDefaultMaxConcurrency || writers != SchedulerDefaultMaxWriters {
		t.Fatalf("应用默认：%d/%d", total, writers)
	}
	total, writers = NormalizeConcurrencyLimits(-1, -5)
	if total != SchedulerDefaultMaxConcurrency {
		t.Fatalf("负数应用默认：%d", total)
	}

	// **绝对上限**
	total, _ = NormalizeConcurrencyLimits(100, 2)
	if total != SchedulerMaxConcurrencyLimit {
		t.Fatalf("应夹到 32：%d", total)
	}

	// **写手不超过总并发**
	total, writers = NormalizeConcurrencyLimits(2, 10)
	if writers != 2 {
		t.Fatalf("写手应夹到总并发：%d/%d", total, writers)
	}
}

// ---------- 路径归一 ----------

// **六道校验**。
func TestNormalizeWritePaths(t *testing.T) {
	root := t.TempDir()

	// 正常
	set, err := NormalizeWritePaths(root, []string{"a.txt", "sub/b.txt"})
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(set.Paths) != 2 {
		t.Fatalf("应有 2 条：%v", set.Paths)
	}

	// **空声明 → 空集**
	set, err = NormalizeWritePaths(root, nil)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if !set.Empty() {
		t.Fatal("应是空集")
	}

	// **有路径无根 → 报错**
	if _, err := NormalizeWritePaths("", []string{"a.txt"}); err == nil {
		t.Fatal("应报错")
	}

	// **空路径 → 报错**
	if _, err := NormalizeWritePaths(root, []string{"  "}); err == nil {
		t.Fatal("应报错")
	}

	// **glob → 报错**
	for _, glob := range []string{"src/*.go", "a?.txt", "[abc].txt"} {
		_, globErr := NormalizeWritePaths(root, []string{glob})
		if globErr == nil {
			t.Errorf("%q 应报错", glob)
		}
		if globErr != nil && !strings.Contains(globErr.Error(), "globs are not allowed") {
			t.Errorf("%q 错误消息不对：%v", glob, globErr)
		}
	}

	// **工作区外 → 报错**
	if _, err := NormalizeWritePaths(root, []string{"../outside.txt"}); err == nil {
		t.Fatal("应报错")
	}
}

// **重复路径去掉**。
func TestNormalizeWritePathsDedupe(t *testing.T) {
	root := t.TempDir()

	// 同一路径的两种写法
	set, err := NormalizeWritePaths(root, []string{"a.txt", "./a.txt", "sub/../a.txt"})
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(set.Paths) != 1 {
		t.Fatalf("应去重到 1 条：%v", set.Paths)
	}
}

// **kind 由尾分隔符或实际类型决定**。
func TestNormalizeWritePathsKind(t *testing.T) {
	root := t.TempDir()

	// 真实目录
	dir := filepath.Join(root, "realdir")
	os.MkdirAll(dir, 0o755)

	set, err := NormalizeWritePaths(root, []string{"realdir"})
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if set.KindAt(0) != WriteKindDir {
		t.Fatalf("真实目录应是 dir：%q", set.KindAt(0))
	}

	// **尾斜杠声明的非存在路径也是 dir**
	set, err = NormalizeWritePaths(root, []string{"notyet/"})
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if set.KindAt(0) != WriteKindDir {
		t.Fatalf("尾斜杠应是 dir：%q", set.KindAt(0))
	}

	// 普通文件路径
	set, err = NormalizeWritePaths(root, []string{"file.txt"})
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if set.KindAt(0) != WriteKindFile {
		t.Fatalf("应是 file：%q", set.KindAt(0))
	}
}

func TestNormalizeWritePathsAbsolute(t *testing.T) {
	root := t.TempDir()
	absolute := filepath.Join(root, "abs.txt")

	set, err := NormalizeWritePaths(root, []string{absolute})
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(set.Paths) != 1 {
		t.Fatalf("应有 1 条：%v", set.Paths)
	}
}

// ---------- within ----------

// **空根或空路径一律 false**。
func TestWithinPath(t *testing.T) {
	root := filepath.Join("work", "proj")

	// 相等
	if !WithinPath(root, root) {
		t.Fatal("相等应算之内")
	}
	// 子路径
	if !WithinPath(root, filepath.Join(root, "a", "b")) {
		t.Fatal("子路径应算之内")
	}
	// **前缀相似但不是子路径**
	if WithinPath(root, root+"c") {
		t.Fatal("前缀相似不该算之内")
	}
	// 外部
	if WithinPath(root, filepath.Join("other", "x")) {
		t.Fatal("外部不该算之内")
	}

	// **空值**
	if WithinPath("", root) {
		t.Fatal("空根应是 false")
	}
	if WithinPath(root, "") {
		t.Fatal("空路径应是 false")
	}
	if WithinPath("", "") {
		t.Fatal("都空应是 false")
	}
}

// 大小写不敏感（normcase 语义）。
func TestWithinPathCaseFolded(t *testing.T) {
	root := filepath.Join("Work", "Proj")
	target := filepath.Join("work", "proj", "a.txt")

	if !WithinPath(root, target) {
		t.Fatal("应大小写不敏感")
	}
}

// ---------- 重叠判定 ----------

// **两个目录 claim 共存**（宽松版）。
func TestScheduleOverlapsDirExemption(t *testing.T) {
	parent := WritePathSet{
		Paths: []string{"/ws/src"},
		Kinds: []string{WriteKindDir},
	}
	child := WritePathSet{
		Paths: []string{"/ws/src/deep"},
		Kinds: []string{WriteKindDir},
	}

	// **两个目录不冲突**
	if ScheduleOverlaps(parent, child) {
		t.Fatal("两个目录应共存")
	}

	// **同一路径的两个目录也不冲突**
	same := WritePathSet{
		Paths: []string{"/ws/src"},
		Kinds: []string{WriteKindDir},
	}
	if ScheduleOverlaps(parent, same) {
		t.Fatal("同一目录不冲突")
	}
}

// **目录与文件冲突**。
func TestScheduleOverlapsDirFile(t *testing.T) {
	dir := WritePathSet{
		Paths: []string{"/ws/src"},
		Kinds: []string{WriteKindDir},
	}
	file := WritePathSet{
		Paths: []string{"/ws/src/a.txt"},
		Kinds: []string{WriteKindFile},
	}

	if !ScheduleOverlaps(dir, file) {
		t.Fatal("目录与其中文件应冲突")
	}
	if !ScheduleOverlaps(file, dir) {
		t.Fatal("顺序无关")
	}
}

// **两个文件**。
func TestScheduleOverlapsFiles(t *testing.T) {
	a := WritePathSet{Paths: []string{"/ws/a.txt"}, Kinds: []string{WriteKindFile}}
	b := WritePathSet{Paths: []string{"/ws/a.txt"}, Kinds: []string{WriteKindFile}}
	c := WritePathSet{Paths: []string{"/ws/b.txt"}, Kinds: []string{WriteKindFile}}

	if !ScheduleOverlaps(a, b) {
		t.Fatal("同一文件应冲突")
	}
	if ScheduleOverlaps(a, c) {
		t.Fatal("不同文件不冲突")
	}
}

// **空 claim 不冲突**。
func TestScheduleOverlapsEmpty(t *testing.T) {
	full := WritePathSet{Paths: []string{"/ws/a"}, Kinds: []string{WriteKindFile}}

	if ScheduleOverlaps(WritePathSet{}, full) {
		t.Fatal("空不该冲突")
	}
	if ScheduleOverlaps(full, WritePathSet{}) {
		t.Fatal("空不该冲突")
	}
}

// **整工作区交给严格版**（无目录豁免）。
func TestScheduleOverlapsWholeWorkspace(t *testing.T) {
	whole := WritePathSet{WholeWorkspace: true, WorkspaceRoot: "/ws"}
	dir := WritePathSet{Paths: []string{"/ws/src"}, Kinds: []string{WriteKindDir}}

	// **整工作区与目录也冲突**（严格版无豁免）
	if !ScheduleOverlaps(whole, dir) {
		t.Fatal("整工作区应冲突")
	}
}

// **严格版无类型豁免**。
func TestClaimsOverlapNoExemption(t *testing.T) {
	parent := WritePathSet{Paths: []string{"/ws/src"}, Kinds: []string{WriteKindDir}}
	child := WritePathSet{Paths: []string{"/ws/src/deep"}, Kinds: []string{WriteKindDir}}

	// 宽松版说不冲突
	if ScheduleOverlaps(parent, child) {
		t.Fatal("宽松版应共存")
	}
	// **严格版说有重叠**
	if !ClaimsOverlap(parent, child) {
		t.Fatal("严格版应判重叠")
	}
}

// **整工作区的未知根 fail-closed**。
func TestClaimsOverlapWholeUnknownRoot(t *testing.T) {
	// 任一根为空 → 判重叠
	noRoot := WritePathSet{WholeWorkspace: true}
	withRoot := WritePathSet{WholeWorkspace: true, WorkspaceRoot: "/ws"}

	if !ClaimsOverlap(noRoot, withRoot) {
		t.Fatal("未知根应判重叠")
	}
	if !ClaimsOverlap(noRoot, noRoot) {
		t.Fatal("都未知应判重叠")
	}

	// 两个不同根 → 不重叠
	other := WritePathSet{WholeWorkspace: true, WorkspaceRoot: "/other"}
	if ClaimsOverlap(withRoot, other) {
		t.Fatal("不同根不重叠")
	}

	// **嵌套根重叠**
	nested := WritePathSet{WholeWorkspace: true, WorkspaceRoot: "/ws/sub"}
	if !ClaimsOverlap(withRoot, nested) {
		t.Fatal("嵌套根应重叠")
	}
}

// ---------- 调度状态 ----------

func newTestState(maxTotal, maxWriters int) *SchedulerState {
	return NewSchedulerState(maxTotal, maxWriters)
}

func fileClaim(root string, paths ...string) WritePathSet {
	kinds := make([]string, len(paths))
	for i := range kinds {
		kinds[i] = WriteKindFile
	}
	return WritePathSet{Paths: paths, Kinds: kinds, WorkspaceRoot: root}
}

func dirClaim(root string, paths ...string) WritePathSet {
	kinds := make([]string, len(paths))
	for i := range kinds {
		kinds[i] = WriteKindDir
	}
	return WritePathSet{Paths: paths, Kinds: kinds, WorkspaceRoot: root}
}

// **写东西却没声明路径 → 整工作区 claim**。
func TestSchedulerEffective(t *testing.T) {
	state := newTestState(0, 0)

	request := state.Effective(AcquireRequest{Writer: true})
	if !request.Paths.WholeWorkspace {
		t.Fatal("写手无路径应升级为整工作区")
	}

	// **非写手不升级**
	reader := state.Effective(AcquireRequest{Writer: false})
	if reader.Paths.WholeWorkspace {
		t.Fatal("非写手不该升级")
	}

	// 有路径不升级
	concrete := state.Effective(AcquireRequest{
		Writer: true, Paths: fileClaim("/ws", "/ws/a.txt"),
	})
	if concrete.Paths.WholeWorkspace {
		t.Fatal("有路径不该升级")
	}
}

// **总并发上限**。
func TestSchedulerCanStartTotalLimit(t *testing.T) {
	state := newTestState(2, 2)

	state.ActivateLocked(AcquireRequest{})
	state.ActivateLocked(AcquireRequest{})

	ok, reason := state.CanStartLocked(AcquireRequest{})
	if ok {
		t.Fatal("应拒绝")
	}
	if !strings.Contains(reason, "2/2") {
		t.Fatalf("应含计数：%q", reason)
	}
}

// **非写手直接通过**。
func TestSchedulerCanStartReader(t *testing.T) {
	state := newTestState(10, 1)
	state.ActivateLocked(AcquireRequest{Writer: true, Paths: fileClaim("/ws", "/ws/a.txt")})

	// 读的可以进（写手已满但不影响）
	ok, _ := state.CanStartLocked(AcquireRequest{})
	if !ok {
		t.Fatal("读应可进")
	}
}

// **写手上限**。
func TestSchedulerCanStartWriterLimit(t *testing.T) {
	state := newTestState(10, 1)
	state.ActivateLocked(AcquireRequest{Writer: true, Paths: fileClaim("/ws", "/ws/a.txt")})

	ok, reason := state.CanStartLocked(AcquireRequest{
		Writer: true, Paths: fileClaim("/ws", "/ws/b.txt"),
	})
	if ok {
		t.Fatal("应拒绝")
	}
	if !strings.Contains(reason, "1/1") {
		t.Fatalf("应含计数：%q", reason)
	}
}

// **整工作区与任何运行中写手冲突**。
func TestSchedulerCanStartWholeWorkspace(t *testing.T) {
	state := newTestState(10, 5)
	state.ActivateLocked(AcquireRequest{
		Writer: true, Paths: dirClaim("/ws", "/ws/src"),
	})

	ok, reason := state.CanStartLocked(AcquireRequest{
		Writer: true, Paths: WritePathSet{WholeWorkspace: true, WorkspaceRoot: "/ws"},
	})
	if ok {
		t.Fatal("应拒绝")
	}
	if !strings.Contains(reason, "whole-workspace") {
		t.Fatalf("应说明原因：%q", reason)
	}
}

// **与运行中 claim 重叠**。
func TestSchedulerCanStartOverlap(t *testing.T) {
	state := newTestState(10, 5)
	state.ActivateLocked(AcquireRequest{
		Writer: true, Paths: fileClaim("/ws", "/ws/a.txt"),
	})

	ok, reason := state.CanStartLocked(AcquireRequest{
		Writer: true, Paths: fileClaim("/ws", "/ws/a.txt"),
	})
	if ok {
		t.Fatal("应拒绝")
	}
	if reason != WriteConflictRunning {
		t.Fatalf("原因不对：%q", reason)
	}
}

// **与父级 claim 冲突**（除自己那一个）。
func TestSchedulerCanStartParentConflict(t *testing.T) {
	state := newTestState(10, 5)

	parentID, err := state.ReserveParentWrite(fileClaim("/ws", "/ws/parent-dir"))
	if err != nil {
		t.Fatalf("登记失败：%v", err)
	}

	// 与其他父级冲突
	ok, reason := state.CanStartLocked(AcquireRequest{
		Writer: true,
		Paths:  fileClaim("/ws", "/ws/parent-dir/a.txt"),
		// 但 Paths 是文件，父级是文件 → 不嵌套，换目录
	})
	_ = ok
	_ = reason

	// 换成嵌套路径
	ok, reason = state.CanStartLocked(AcquireRequest{
		Writer: true,
		Paths:  fileClaim("/ws", "/ws/parent-dir/file.txt"),
	})
	if ok {
		t.Fatal("应拒绝")
	}
	if reason != WriteConflictParent {
		t.Fatalf("原因不对：%q", reason)
	}

	// **自己的父级 claim 不冲突**
	ok, _ = state.CanStartLocked(AcquireRequest{
		Writer:        true,
		Paths:         fileClaim("/ws", "/ws/parent-dir/file.txt"),
		ParentClaimID: parentID,
	})
	if !ok {
		t.Fatal("自己的父级不该冲突")
	}
}

// **排队中的整工作区写手有优先权**。
func TestSchedulerQueuedWholeWriterPriority(t *testing.T) {
	state := newTestState(10, 5)

	// 一个整工作区写手在排队
	state.Waiters = append(state.Waiters, SchedulerWaiter{
		Request: AcquireRequest{
			Writer: true, Paths: WritePathSet{WholeWorkspace: true, WorkspaceRoot: "/ws"},
		},
	})

	// **后来的写手不能插队**
	ok, reason := state.CanStartIncomingLocked(AcquireRequest{
		Writer: true, Paths: fileClaim("/ws", "/ws/a.txt"),
	})
	if ok {
		t.Fatal("不该插队")
	}
	if !strings.Contains(reason, "priority") {
		t.Fatalf("应说明优先权：%q", reason)
	}

	// **读的可以进**
	ok, _ = state.CanStartIncomingLocked(AcquireRequest{})
	if !ok {
		t.Fatal("读应可进")
	}

	// **父级 claim 持有者不受限**
	parentID, _ := state.ReserveParentWrite(fileClaim("/ws", "/ws/z"))
	ok, _ = state.CanStartIncomingLocked(AcquireRequest{
		Writer:        true,
		Paths:         fileClaim("/ws", "/ws/other"),
		ParentClaimID: parentID,
	})
	if !ok {
		t.Fatal("父级持有者不该被卡")
	}
}

// **冲突检查跳过自己与自己的父级**。
func TestSchedulerConflictWithOthers(t *testing.T) {
	state := newTestState(10, 5)

	parentID, _ := state.ReserveParentWrite(fileClaim("/ws", "/ws/pdir"))
	myID := state.ActivateLocked(AcquireRequest{
		Writer:        true,
		Paths:         fileClaim("/ws", "/ws/pdir/mine.txt"),
		ParentClaimID: parentID,
	})

	// 检查自己已占的路径 → 无冲突（跳过自己与自己的父级）
	conflict := state.ConflictWithOthersLocked(myID, fileClaim("/ws", "/ws/pdir/mine.txt"))
	if conflict != "" {
		t.Fatalf("不该有冲突：%q", conflict)
	}

	// 别人的另一条 claim
	state.ActivateLocked(AcquireRequest{
		Writer: true, Paths: fileClaim("/ws", "/ws/other.txt"),
	})
	conflict = state.ConflictWithOthersLocked(myID, fileClaim("/ws", "/ws/other.txt"))
	if conflict != WriteConflictRunning {
		t.Fatalf("应报运行冲突：%q", conflict)
	}
}

// **release 幂等**。
func TestSchedulerReleaseIdempotent(t *testing.T) {
	state := newTestState(10, 5)

	claimID := state.ActivateLocked(AcquireRequest{
		Writer: true, Paths: fileClaim("/ws", "/ws/a.txt"),
	})
	if state.ActiveWriters != 1 {
		t.Fatal("应有一个写手")
	}

	state.DeactivateLocked(claimID)
	if state.ActiveWriters != 0 {
		t.Fatal("应归零")
	}

	// **重复释放不该把计数变负**
	state.DeactivateLocked(claimID)
	if state.ActiveWriters != 0 || state.ActiveTotal != 0 {
		t.Fatalf("不该变负：%d/%d", state.ActiveTotal, state.ActiveWriters)
	}
}

// **pump 唤醒能启动的排队者**。
func TestSchedulerPumpWaiters(t *testing.T) {
	state := newTestState(10, 5)

	// 两个排队者，路径不冲突
	state.Waiters = []SchedulerWaiter{
		{Request: AcquireRequest{Writer: true, Paths: fileClaim("/ws", "/ws/a.txt")}},
		{Request: AcquireRequest{Writer: true, Paths: fileClaim("/ws", "/ws/b.txt")}},
	}

	granted := state.PumpWaitersLocked()

	if len(granted) != 2 {
		t.Fatalf("应全部获准：%v", granted)
	}
	if len(state.Waiters) != 0 {
		t.Fatalf("队列应清空：%d", len(state.Waiters))
	}
	if state.ActiveWriters != 2 {
		t.Fatalf("应有两个写手：%d", state.ActiveWriters)
	}
}

// **pump 保留不能启动的**。
func TestSchedulerPumpKeepsBlocked(t *testing.T) {
	state := newTestState(10, 1)

	// 占满写手
	state.ActivateLocked(AcquireRequest{
		Writer: true, Paths: fileClaim("/ws", "/ws/a.txt"),
	})

	state.Waiters = []SchedulerWaiter{
		{Request: AcquireRequest{Writer: true, Paths: fileClaim("/ws", "/ws/b.txt")}},
	}

	granted := state.PumpWaitersLocked()

	if len(granted) != 0 {
		t.Fatalf("不该获准：%v", granted)
	}
	if len(state.Waiters) != 1 {
		t.Fatalf("应保留：%d", len(state.Waiters))
	}
}

// **pump 里整工作区写手出现后，后续写手让路**。
func TestSchedulerPumpWholeWriterBlocksLaterWriters(t *testing.T) {
	state := newTestState(10, 5)

	// 先放的写手占位，让整工作区那个暂时起不来
	state.ActivateLocked(AcquireRequest{
		Writer: true, Paths: fileClaim("/ws", "/ws/occupied.txt"),
	})

	state.Waiters = []SchedulerWaiter{
		{Request: AcquireRequest{
			Writer: true, Paths: WritePathSet{WholeWorkspace: true, WorkspaceRoot: "/ws"},
		}},
		{Request: AcquireRequest{Writer: true, Paths: fileClaim("/ws", "/ws/later.txt")}},
	}

	granted := state.PumpWaitersLocked()

	// **整工作区起不来，后面的写手也让路**
	if len(granted) != 0 {
		t.Fatalf("都不该获准：%v", granted)
	}
	if len(state.Waiters) != 2 {
		t.Fatalf("都该保留：%d", len(state.Waiters))
	}
}

// ---------- 线程安全外壳 ----------

// **nested 冲突快速失败**。
func TestWriteSchedulerNestedFailFast(t *testing.T) {
	root := t.TempDir()
	scheduler := NewWriteScheduler(root, 10, 1)

	first, _, err := scheduler.TryAcquire(AcquireRequest{
		Writer: true, Paths: fileClaim(root, filepath.Join(root, "a.txt")),
	})
	if err != nil {
		t.Fatalf("第一次应成功：%v", err)
	}
	defer first()

	// **嵌套请求冲突 → 快速失败，不排队**
	_, _, err = scheduler.TryAcquire(AcquireRequest{
		Writer: true,
		Paths:  fileClaim(root, filepath.Join(root, "a.txt")),
		Nested: true,
	})
	if err == nil {
		t.Fatal("应报冲突")
	}
	if !strings.Contains(err.Error(), "fail fast") {
		t.Fatalf("应说明快速失败：%v", err)
	}
	if !strings.Contains(err.Error(), "parent holds the slot") {
		t.Fatalf("应说明原因：%v", err)
	}
}

// **冲突时不登记排队者**。
//
// 第一版在这里把请求追加到 Waiters，但那个排队者后来
// 被 PumpWaiters 授予槽位时，没有任何调用方拿得到它的
// 释放函数——TryAcquire 已经返回了错误。那个槽位永远不会释放。
//
// 排队需要「等待者持有授予结果」这个前提，而 Go 侧把等待
// 交给调用方。排队优先级逻辑在 SchedulerState 里被直接测试。
func TestWriteSchedulerDoesNotQueue(t *testing.T) {
	root := t.TempDir()
	scheduler := NewWriteScheduler(root, 10, 1)

	first, _, err := scheduler.TryAcquire(AcquireRequest{
		Writer: true, Paths: fileClaim(root, filepath.Join(root, "a.txt")),
	})
	if err != nil {
		t.Fatalf("第一次应成功：%v", err)
	}
	defer first()

	_, _, err = scheduler.TryAcquire(AcquireRequest{
		Writer: true, Paths: fileClaim(root, filepath.Join(root, "b.txt")),
	})
	if err == nil {
		t.Fatal("应报冲突")
	}
	// **不该有排队者**（否则会漏槽）
	if scheduler.PendingWaiterCount() != 0 {
		t.Fatalf("不该登记排队者：%d", scheduler.PendingWaiterCount())
	}
}

// 释放后计数归零。
func TestWriteSchedulerReleaseClears(t *testing.T) {
	root := t.TempDir()
	scheduler := NewWriteScheduler(root, 10, 1)

	first, _, _ := scheduler.TryAcquire(AcquireRequest{
		Writer: true, Paths: fileClaim(root, filepath.Join(root, "a.txt")),
	})

	// 第二个冲突被拒
	if _, _, err := scheduler.TryAcquire(AcquireRequest{
		Writer: true, Paths: fileClaim(root, filepath.Join(root, "b.txt")),
	}); err == nil {
		t.Fatal("应报冲突")
	}

	// 释放后归零
	first()

	total, writers := scheduler.ActiveCounts()
	if total != 0 || writers != 0 {
		t.Fatalf("应归零：%d/%d", total, writers)
	}
	if scheduler.PendingWaiterCount() != 0 {
		t.Fatalf("不该有排队：%d", scheduler.PendingWaiterCount())
	}
	// 释放后同一路径可再次申请
	release, _, err := scheduler.TryAcquire(AcquireRequest{
		Writer: true, Paths: fileClaim(root, filepath.Join(root, "b.txt")),
	})
	if err != nil {
		t.Fatalf("释放后应可申请：%v", err)
	}
	release()
}

// **释放幂等**。
func TestWriteSchedulerReleaseTwice(t *testing.T) {
	root := t.TempDir()
	scheduler := NewWriteScheduler(root, 10, 5)

	release, _, err := scheduler.TryAcquire(AcquireRequest{
		Writer: true, Paths: fileClaim(root, filepath.Join(root, "a.txt")),
	})
	if err != nil {
		t.Fatalf("应成功：%v", err)
	}

	release()
	release()
	release()

	total, writers := scheduler.ActiveCounts()
	if total != 0 || writers != 0 {
		t.Fatalf("不该变负：%d/%d", total, writers)
	}
}

// 并发申请不超上限。
func TestWriteSchedulerConcurrent(t *testing.T) {
	root := t.TempDir()
	scheduler := NewWriteScheduler(root, 4, 4)

	var group sync.WaitGroup
	granted := 0
	var mu sync.Mutex

	for i := 0; i < 40; i++ {
		group.Add(1)
		go func(index int) {
			defer group.Done()
			release, _, err := scheduler.TryAcquire(AcquireRequest{
				Writer: true,
				Paths:  fileClaim(root, filepath.Join(root, "f"+string(rune('a'+index%26))+".txt")),
			})
			if err != nil {
				return
			}
			mu.Lock()
			granted++
			mu.Unlock()
			release()
		}(i)
	}
	group.Wait()

	// **全部释放后应归零**（这是槽位没漏的证据）
	total, _ := scheduler.ActiveCounts()
	if total != 0 {
		t.Fatalf("应全部释放：%d", total)
	}
	if scheduler.PendingWaiterCount() != 0 {
		t.Fatalf("不该有排队：%d", scheduler.PendingWaiterCount())
	}
	// 至少有一些拿到过
	if granted == 0 {
		t.Fatal("应有获准的")
	}
}

// 描述。
func TestDescribeWriteScheduler(t *testing.T) {
	if got := DescribeWriteScheduler(nil); !strings.Contains(got, "none") {
		t.Fatalf("应说明无：%q", got)
	}

	scheduler := NewWriteScheduler("/ws", 6, 3)
	got := DescribeWriteScheduler(scheduler)
	if !strings.Contains(got, "0/6") {
		t.Fatalf("应含并发：%q", got)
	}
	if !strings.Contains(got, "0/3") {
		t.Fatalf("应含写手：%q", got)
	}
	if !strings.Contains(got, "queued") {
		t.Fatalf("应含排队：%q", got)
	}
}

// ---------- 端到端 ----------

// 三个并发委派：两个目录共存，一个文件与目录冲突。
func TestSchedulerEndToEnd(t *testing.T) {
	root := t.TempDir()
	scheduler := NewWriteScheduler(root, 10, 5)

	// 1. 第一个委派声明 src 目录
	releaseA, _, err := scheduler.TryAcquire(AcquireRequest{
		Writer: true,
		Paths:  dirClaim(root, filepath.Join(root, "src")),
	})
	if err != nil {
		t.Fatalf("A 应成功：%v", err)
	}

	// 2. **第二个委派声明 src 下的子目录 → 目录共存**
	releaseB, _, err := scheduler.TryAcquire(AcquireRequest{
		Writer: true,
		Paths:  dirClaim(root, filepath.Join(root, "src", "deep")),
	})
	if err != nil {
		t.Fatalf("B 应成功（目录共存）：%v", err)
	}

	// 3. **第三个声明 src 下的具体文件 → 冲突**
	_, _, err = scheduler.TryAcquire(AcquireRequest{
		Writer: true,
		Paths:  fileClaim(root, filepath.Join(root, "src", "a.txt")),
	})
	if err == nil {
		t.Fatal("C 应冲突")
	}
	if !strings.Contains(err.Error(), "claimed by a running subagent") {
		t.Fatalf("原因不对：%v", err)
	}

	releaseA()
	releaseB()
}

// 整工作区声明会挡住后续所有写手。
func TestSchedulerWholeWorkspaceEndToEnd(t *testing.T) {
	root := t.TempDir()
	scheduler := NewWriteScheduler(root, 10, 5)

	// 写手无路径 → 升级为整工作区
	release, claimID, err := scheduler.TryAcquire(AcquireRequest{Writer: true})
	if err != nil {
		t.Fatalf("应成功：%v", err)
	}
	if claimID == 0 {
		t.Fatal("应有 claim id")
	}

	// **任何具体写路径都冲突**
	_, _, err = scheduler.TryAcquire(AcquireRequest{
		Writer: true, Paths: fileClaim(root, filepath.Join(root, "anywhere.txt")),
	})
	if err == nil {
		t.Fatal("应冲突")
	}

	// 读的仍可进
	readRelease, _, readErr := scheduler.TryAcquire(AcquireRequest{})
	if readErr != nil {
		t.Fatalf("读应可进：%v", readErr)
	}

	readRelease()
	release()
}

// 父级预留 + 子级申请。
func TestSchedulerParentReserveEndToEnd(t *testing.T) {
	root := t.TempDir()
	scheduler := NewWriteScheduler(root, 10, 5)

	// 父级预留一个文件
	parentRelease, parentID, err := scheduler.ReserveParentWrite(
		fileClaim(root, filepath.Join(root, "parent.txt")))
	if err != nil {
		t.Fatalf("预留失败：%v", err)
	}

	// 别人申请同一文件 → 冲突
	if got := scheduler.TryClaimWritePaths(
		fileClaim(root, filepath.Join(root, "parent.txt"))); got != WriteConflictParent {
		t.Fatalf("应报父级冲突：%q", got)
	}

	// **父级的子级可以申请**（带 parentClaimID）
	childRelease, _, err := scheduler.TryAcquire(AcquireRequest{
		Writer:        true,
		Paths:         fileClaim(root, filepath.Join(root, "parent.txt")),
		ParentClaimID: parentID,
	})
	if err != nil {
		t.Fatalf("子级应成功：%v", err)
	}

	childRelease()
	parentRelease()

	// 释放后不再冲突
	if got := scheduler.TryClaimWritePaths(
		fileClaim(root, filepath.Join(root, "parent.txt"))); got != "" {
		t.Fatalf("释放后不该冲突：%q", got)
	}
}
