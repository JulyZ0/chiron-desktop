package subagent

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// 宿主观测收据的常量。对应 subagent/receipts.py:7-14。
const (
	// ReceiptsMaxSnapshotEntries 是工作区快照的条目上限。
	//
	// 2000：快照只用于差分，不需要覆盖整个工作区。
	// 超过上限就标记「未看全」，而不是继续走完再截断。
	ReceiptsMaxSnapshotEntries = 2000
	// ReceiptsMaxListedPaths 是收据里单段最多列出的路径数。
	ReceiptsMaxListedPaths = 12
	// ReceiptsMarker 是收据块的标记。
	ReceiptsMarker = "[宿主观测收据]"
)

// ReceiptsSkipDirs 是快照时跳过的目录。
//
// 这些目录要么是版本库元数据，要么是工具缓存与依赖，
// 它们的变动不代表委派做了什么有用的事。
var ReceiptsSkipDirs = map[string]struct{}{
	".git":          {},
	"__pycache__":   {},
	".pytest_cache": {},
	".mypy_cache":   {},
	".ruff_cache":   {},
	"node_modules":  {},
	".venv":         {},
	"venv":          {},
}

// WorkspaceEntry 是一个文件在快照里的指纹。
type WorkspaceEntry struct {
	Size    int64
	MTimeNS int64
}

// WorkspaceSnapshot 是工作区某时刻的快照。
type WorkspaceSnapshot struct {
	// Entries 是 相对路径 → 指纹。
	Entries map[string]WorkspaceEntry
	// Truncated 表示条目数达到上限，快照没看全。
	Truncated bool
}

// Present 判断快照是否「有内容」。
//
// 对应 `__bool__`。**truncated 也算有内容**：
// 一个因为达到上限而空的快照仍然是「看过」，不是「没看」。
func (s WorkspaceSnapshot) Present() bool {
	return len(s.Entries) > 0 || s.Truncated
}

// WorkspaceDiff 是一次委派造成的工作区变化。
type WorkspaceDiff struct {
	Created  []string
	Modified []string
	Removed  []string
}

// IsEmpty 判断是否无变化。
func (d WorkspaceDiff) IsEmpty() bool {
	return len(d.Created) == 0 && len(d.Modified) == 0 && len(d.Removed) == 0
}

// Total 返回变化总数。
func (d WorkspaceDiff) Total() int {
	return len(d.Created) + len(d.Modified) + len(d.Removed)
}

// ExecObservation 是执行事件的观测。
type ExecObservation struct {
	Executions int
	Failures   int
	Blocked    int
}

// IsEmpty 判断是否没有任何执行事件。
func (e ExecObservation) IsEmpty() bool {
	return e.Executions == 0 && e.Failures == 0 && e.Blocked == 0
}

// HostReceipts 是一次委派的宿主观测收据。
type HostReceipts struct {
	Diff       WorkspaceDiff
	Execs      ExecObservation
	ReadOnly   bool
	Incomplete bool
}

// Violations 返回只读委派的违规清单。
//
// 对应 `violations`。**只在只读委派时非空**：
// 非只读委派改文件是正常行为，不是违规。
func (r HostReceipts) Violations() []string {
	if !r.ReadOnly {
		return nil
	}
	out := make([]string, 0, r.Diff.Total())
	for _, path := range r.Diff.Created {
		out = append(out, "created: "+path)
	}
	for _, path := range r.Diff.Modified {
		out = append(out, "modified: "+path)
	}
	for _, path := range r.Diff.Removed {
		out = append(out, "removed: "+path)
	}
	return out
}

// ShouldReport 判断是否应输出收据。
//
// 对应 `should_report`。**三条件任一成立**：
// 有违规、有变化或执行事件、快照未看全。
func (r HostReceipts) ShouldReport() bool {
	if len(r.Violations()) > 0 {
		return true
	}
	if !r.Diff.IsEmpty() || !r.Execs.IsEmpty() {
		return true
	}
	return r.Incomplete
}

// CaptureWorkspace 采集工作区快照。
//
// 对应 capture_workspace。**三处跳过**：
//
//  1. 根不是目录 → 空快照
//  2. 跳过清单里的目录（版本库元数据、缓存、依赖）
//  3. stat 失败的条目
//
// **达到上限立即返回**，不是走完再截断：上限是**采集成本**的
// 保护，不是结果的修剪。继续走完会把「保护」变成「只保护结果」。
//
// 相对路径统一用正斜杠（对应 `as_posix()`），
// 让差分在跨平台时可比。
func CaptureWorkspace(root string, maxEntries int) WorkspaceSnapshot {
	if maxEntries <= 0 {
		maxEntries = ReceiptsMaxSnapshotEntries
	}

	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return WorkspaceSnapshot{Entries: map[string]WorkspaceEntry{}}
	}

	entries := make(map[string]WorkspaceEntry, 256)

	walkErr := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkFailure error) error {
		if walkFailure != nil {
			return nil
		}

		if entry.IsDir() {
			if path == root {
				return nil
			}
			if _, skip := ReceiptsSkipDirs[entry.Name()]; skip {
				return filepath.SkipDir
			}
			return nil
		}

		fileInfo, statErr := entry.Info()
		if statErr != nil {
			return nil
		}

		relative, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return nil
		}

		entries[filepath.ToSlash(relative)] = WorkspaceEntry{
			Size:    fileInfo.Size(),
			MTimeNS: fileInfo.ModTime().UnixNano(),
		}

		if len(entries) >= maxEntries {
			return errStopWalk
		}
		return nil
	})

	truncated := walkErr == errStopWalk
	return WorkspaceSnapshot{Entries: entries, Truncated: truncated}
}

// errStopWalk 是内部用的「立刻停止」信号。
var errStopWalk = fmt.Errorf("stop walk")

// DiffWorkspace 比较两个快照。
//
// 对应 diff_workspace。**三段都排序**：
//
//	created  = after - before
//	removed  = before - after
//	modified = 交集里指纹不同的
//
// 排序让输出确定——map 遍历无序，不排序会让同一份数据
// 每次生成不同顺序的摘要。
func DiffWorkspace(before, after WorkspaceSnapshot) WorkspaceDiff {
	created := make([]string, 0)
	for path := range after.Entries {
		if _, exists := before.Entries[path]; !exists {
			created = append(created, path)
		}
	}

	removed := make([]string, 0)
	for path := range before.Entries {
		if _, exists := after.Entries[path]; !exists {
			removed = append(removed, path)
		}
	}

	modified := make([]string, 0)
	for path, afterEntry := range after.Entries {
		beforeEntry, exists := before.Entries[path]
		if !exists {
			continue
		}
		if beforeEntry != afterEntry {
			modified = append(modified, path)
		}
	}

	sort.Strings(created)
	sort.Strings(removed)
	sort.Strings(modified)

	return WorkspaceDiff{Created: created, Modified: modified, Removed: removed}
}

// BuildReceipts 组装收据。
//
// 对应 build_receipts。**缺快照 ≠ 无变化**：
// `before` 或 `after` 为 nil 时标记 `Incomplete=true` 并给空差分。
//
// 这个语义很重要：把「没采集到」当成「没改动」会让只读委派
// 的违规检查静默失效——那正是最该报告的场景。
func BuildReceipts(before, after *WorkspaceSnapshot,
	execs ExecObservation, readOnly bool) HostReceipts {

	if before == nil || after == nil {
		return HostReceipts{
			Diff:       WorkspaceDiff{},
			Execs:      execs,
			ReadOnly:   readOnly,
			Incomplete: true,
		}
	}

	return HostReceipts{
		Diff:       DiffWorkspace(*before, *after),
		Execs:      execs,
		ReadOnly:   readOnly,
		Incomplete: before.Truncated || after.Truncated,
	}
}

// BoundPaths 把路径列表压到上限。
//
// 对应 `_bounded`。**超出时给出剩余数量**：
// 只说「还有更多」而不给数量，调用方无法判断规模。
func BoundPaths(paths []string, limit int) string {
	if limit <= 0 {
		limit = ReceiptsMaxListedPaths
	}

	shown := paths
	if len(shown) > limit {
		shown = shown[:limit]
	}
	joined := strings.Join(shown, ", ")

	if len(paths) > limit {
		joined += fmt.Sprintf(" …（另有 %d 个）", len(paths)-limit)
	}
	return joined
}

// FormatHostReceipts 渲染收据块。
//
// 对应 format_host_receipts。**末尾那段固定注是不可省的**：
//
//	以上是**宿主观测**（工作区差分与事件流），不是子 Agent 的自述；
//	工作区为进程级共享，并发委派的改动在此无法区分来源。
//
// 这两句定义了整份收据的可信边界：它是客观观测但来源不明。
// 去掉任一句都会让读者高估它的证明力。
func FormatHostReceipts(receipts HostReceipts, maxListed int) string {
	if !receipts.ShouldReport() {
		return ""
	}
	if maxListed <= 0 {
		maxListed = ReceiptsMaxListedPaths
	}

	lines := []string{ReceiptsMarker}

	if violations := receipts.Violations(); len(violations) > 0 {
		lines = append(lines,
			fmt.Sprintf("⚠️ 违规：本次委派声明为**只读**，但工作区发生了变化（%d 处）",
				len(violations)))
		lines = append(lines, "  "+BoundPaths(violations, maxListed))
	}

	if len(receipts.Diff.Created) > 0 {
		lines = append(lines, fmt.Sprintf("新建（%d）：%s",
			len(receipts.Diff.Created), BoundPaths(receipts.Diff.Created, maxListed)))
	}
	if len(receipts.Diff.Modified) > 0 {
		lines = append(lines, fmt.Sprintf("修改（%d）：%s",
			len(receipts.Diff.Modified), BoundPaths(receipts.Diff.Modified, maxListed)))
	}
	if len(receipts.Diff.Removed) > 0 {
		lines = append(lines, fmt.Sprintf("删除（%d）：%s",
			len(receipts.Diff.Removed), BoundPaths(receipts.Diff.Removed, maxListed)))
	}

	if !receipts.Execs.IsEmpty() {
		detail := fmt.Sprintf("执行 %d 次", receipts.Execs.Executions)
		if receipts.Execs.Failures > 0 {
			detail += fmt.Sprintf("，失败 %d 次", receipts.Execs.Failures)
		}
		if receipts.Execs.Blocked > 0 {
			detail += fmt.Sprintf("，被拦 %d 次", receipts.Execs.Blocked)
		}
		lines = append(lines, detail)
	}

	if receipts.Incomplete {
		lines = append(lines, "注：工作区快照**未看全**（条目数达上限），上面的清单可能不全。")
	}

	lines = append(lines,
		"注：以上是**宿主观测**（工作区差分与事件流），不是子 Agent 的自述；"+
			"工作区为进程级共享，并发委派的改动在此无法区分来源。")

	return strings.Join(lines, "\n")
}

// SplitHostReceipts 把回答拆成 (正文, 收据块)。
//
// 对应 split_host_receipts。**三路分支**：
//
//  1. 找到 `\n<marker>` → 正文去尾空白 + 收据（去掉前导换行）
//  2. 没找到但**以 marker 开头** → ("", 整段)
//  3. 都没有 → (整段, "")
//
// 第 2 条是为了「收据单独成文」的情形：那时正文为空，
// 收据就是整段内容。
func SplitHostReceipts(answer string) (string, string) {
	marker := "\n" + ReceiptsMarker
	index := strings.Index(answer, marker)
	if index < 0 {
		if strings.HasPrefix(answer, ReceiptsMarker) {
			return "", answer
		}
		return answer, ""
	}
	return strings.TrimRight(answer[:index], " \t\n\r"), answer[index+1:]
}

// AppendHostReceipts 把收据块追加到回答。
//
// 对应 append_host_receipts。**正文为空时不加前导空行**：
// `"\n\n" + block` 会产生一个空开头，那是噪音。
func AppendHostReceipts(answer string, receipts HostReceipts) string {
	block := FormatHostReceipts(receipts, 0)
	if block == "" {
		return answer
	}
	if answer == "" {
		return block
	}
	return answer + "\n\n" + block
}

// DescribeHostReceipts 返回收据的一行描述。
func DescribeHostReceipts(receipts HostReceipts) string {
	if !receipts.ShouldReport() {
		return "host receipts: nothing to report"
	}
	parts := make([]string, 0, 4)
	if violations := receipts.Violations(); len(violations) > 0 {
		parts = append(parts, fmt.Sprintf("%d violation(s)", len(violations)))
	}
	if !receipts.Diff.IsEmpty() {
		parts = append(parts, fmt.Sprintf("%d workspace change(s)", receipts.Diff.Total()))
	}
	if !receipts.Execs.IsEmpty() {
		parts = append(parts, fmt.Sprintf("%d execution(s)", receipts.Execs.Executions))
	}
	if receipts.Incomplete {
		parts = append(parts, "incomplete snapshot")
	}
	return "host receipts: " + strings.Join(parts, ", ")
}
