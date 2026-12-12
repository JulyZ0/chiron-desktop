package subagent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReceiptsConstants(t *testing.T) {
	if ReceiptsMaxSnapshotEntries != 2000 {
		t.Fatalf("快照上限不对：%d", ReceiptsMaxSnapshotEntries)
	}
	if ReceiptsMaxListedPaths != 12 {
		t.Fatalf("列出上限不对：%d", ReceiptsMaxListedPaths)
	}
	if ReceiptsMarker != "[宿主观测收据]" {
		t.Fatalf("标记不对：%q", ReceiptsMarker)
	}
	// 八个跳过目录
	if len(ReceiptsSkipDirs) != 8 {
		t.Fatalf("跳过目录应有 8 个：%d", len(ReceiptsSkipDirs))
	}
	if _, ok := ReceiptsSkipDirs[".git"]; !ok {
		t.Fatal(".git 应跳过")
	}
}

// ---------- 快照 ----------

func TestWorkspaceSnapshotPresent(t *testing.T) {
	// 空且未截断
	if (WorkspaceSnapshot{}).Present() {
		t.Fatal("应是 false")
	}
	// 有条目
	withEntries := WorkspaceSnapshot{Entries: map[string]WorkspaceEntry{"a": {}}}
	if !withEntries.Present() {
		t.Fatal("应是 true")
	}
	// **截断也算有内容**
	truncated := WorkspaceSnapshot{Truncated: true}
	if !truncated.Present() {
		t.Fatal("截断应算有内容")
	}
}

func TestCaptureWorkspace(t *testing.T) {
	root := t.TempDir()
	_ = os.WriteFile(filepath.Join(root, "a.txt"), []byte("hello"), 0o644)
	_ = os.MkdirAll(filepath.Join(root, "sub"), 0o755)
	_ = os.WriteFile(filepath.Join(root, "sub", "b.txt"), []byte("world!"), 0o644)

	snapshot := CaptureWorkspace(root, 0)

	if snapshot.Truncated {
		t.Fatal("不该截断")
	}
	if len(snapshot.Entries) != 2 {
		t.Fatalf("应有 2 条：%v", snapshot.Entries)
	}
	// **相对路径用正斜杠**
	if _, ok := snapshot.Entries["sub/b.txt"]; !ok {
		t.Fatalf("路径应归一：%v", snapshot.Entries)
	}
	// 大小正确
	if snapshot.Entries["a.txt"].Size != 5 {
		t.Fatalf("大小不对：%d", snapshot.Entries["a.txt"].Size)
	}
}

// **跳过清单里的目录**。
func TestCaptureWorkspaceSkipsDirs(t *testing.T) {
	root := t.TempDir()
	_ = os.WriteFile(filepath.Join(root, "keep.txt"), []byte("x"), 0o644)

	for _, skipped := range []string{".git", "node_modules", "__pycache__", ".venv"} {
		dir := filepath.Join(root, skipped)
		_ = os.MkdirAll(dir, 0o755)
		_ = os.WriteFile(filepath.Join(dir, "inner.txt"), []byte("y"), 0o644)
	}

	snapshot := CaptureWorkspace(root, 0)

	if len(snapshot.Entries) != 1 {
		t.Fatalf("应只 1 条：%v", snapshot.Entries)
	}
	if _, ok := snapshot.Entries["keep.txt"]; !ok {
		t.Fatal("应保留 keep.txt")
	}
}

// **达到上限立即截断**。
func TestCaptureWorkspaceTruncates(t *testing.T) {
	root := t.TempDir()
	for i := 0; i < 20; i++ {
		_ = os.WriteFile(filepath.Join(root, "f"+string(rune('a'+i))+".txt"), []byte("x"), 0o644)
	}

	snapshot := CaptureWorkspace(root, 5)

	if !snapshot.Truncated {
		t.Fatal("应截断")
	}
	// **不该继续走完**
	if len(snapshot.Entries) != 5 {
		t.Fatalf("应停在 5 条：%d", len(snapshot.Entries))
	}
}

// 非目录返回空快照。
func TestCaptureWorkspaceNotDir(t *testing.T) {
	snapshot := CaptureWorkspace(filepath.Join(t.TempDir(), "missing"), 0)

	if snapshot.Present() {
		t.Fatal("应是空")
	}
	if snapshot.Truncated {
		t.Fatal("不该截断")
	}
}

// ---------- 差分 ----------

func TestDiffWorkspace(t *testing.T) {
	before := WorkspaceSnapshot{Entries: map[string]WorkspaceEntry{
		"same.txt":    {Size: 1, MTimeNS: 100},
		"changed.txt": {Size: 1, MTimeNS: 100},
		"removed.txt": {Size: 1, MTimeNS: 100},
	}}
	after := WorkspaceSnapshot{Entries: map[string]WorkspaceEntry{
		"same.txt":    {Size: 1, MTimeNS: 100},
		"changed.txt": {Size: 2, MTimeNS: 200},
		"created.txt": {Size: 1, MTimeNS: 100},
	}}

	diff := DiffWorkspace(before, after)

	if len(diff.Created) != 1 || diff.Created[0] != "created.txt" {
		t.Fatalf("新建不对：%v", diff.Created)
	}
	if len(diff.Removed) != 1 || diff.Removed[0] != "removed.txt" {
		t.Fatalf("删除不对：%v", diff.Removed)
	}
	if len(diff.Modified) != 1 || diff.Modified[0] != "changed.txt" {
		t.Fatalf("修改不对：%v", diff.Modified)
	}
	if diff.Total() != 3 {
		t.Fatalf("总数不对：%d", diff.Total())
	}
	if diff.IsEmpty() {
		t.Fatal("不该是空")
	}
}

// **只 mtime 变化也算修改**。
func TestDiffWorkspaceMtimeOnly(t *testing.T) {
	before := WorkspaceSnapshot{Entries: map[string]WorkspaceEntry{
		"a.txt": {Size: 5, MTimeNS: 100},
	}}
	after := WorkspaceSnapshot{Entries: map[string]WorkspaceEntry{
		"a.txt": {Size: 5, MTimeNS: 200},
	}}

	diff := DiffWorkspace(before, after)

	if len(diff.Modified) != 1 {
		t.Fatalf("mtime 变化应算修改：%+v", diff)
	}
}

// **三段都排序**。
func TestDiffWorkspaceSorted(t *testing.T) {
	before := WorkspaceSnapshot{Entries: map[string]WorkspaceEntry{}}
	after := WorkspaceSnapshot{Entries: map[string]WorkspaceEntry{
		"z.txt": {}, "a.txt": {}, "m.txt": {},
	}}

	diff := DiffWorkspace(before, after)

	if len(diff.Created) != 3 {
		t.Fatalf("应有 3 条：%v", diff.Created)
	}
	if diff.Created[0] != "a.txt" || diff.Created[1] != "m.txt" || diff.Created[2] != "z.txt" {
		t.Fatalf("应排序：%v", diff.Created)
	}
}

// 相同快照无差分。
func TestDiffWorkspaceIdentical(t *testing.T) {
	snapshot := WorkspaceSnapshot{Entries: map[string]WorkspaceEntry{
		"a.txt": {Size: 1, MTimeNS: 100},
	}}

	diff := DiffWorkspace(snapshot, snapshot)

	if !diff.IsEmpty() {
		t.Fatalf("应是空：%+v", diff)
	}
}

// ---------- 收据组装 ----------

// **缺快照 ≠ 无变化**。
func TestBuildReceiptsMissingSnapshot(t *testing.T) {
	// before 为 nil
	after := WorkspaceSnapshot{Entries: map[string]WorkspaceEntry{"a": {}}}
	receipts := BuildReceipts(nil, &after, ExecObservation{}, true)

	if !receipts.Incomplete {
		t.Fatal("应标记未看全")
	}
	if !receipts.Diff.IsEmpty() {
		t.Fatalf("应是空差分：%+v", receipts.Diff)
	}

	// after 为 nil
	receipts = BuildReceipts(&after, nil, ExecObservation{}, false)
	if !receipts.Incomplete {
		t.Fatal("应标记未看全")
	}
}

// 两快照都截断时 incomplete。
func TestBuildReceiptsTruncated(t *testing.T) {
	before := WorkspaceSnapshot{Entries: map[string]WorkspaceEntry{}, Truncated: true}
	after := WorkspaceSnapshot{Entries: map[string]WorkspaceEntry{}}

	receipts := BuildReceipts(&before, &after, ExecObservation{}, false)

	if !receipts.Incomplete {
		t.Fatal("应标记未看全")
	}
}

func TestBuildReceiptsNormal(t *testing.T) {
	before := WorkspaceSnapshot{Entries: map[string]WorkspaceEntry{}}
	after := WorkspaceSnapshot{Entries: map[string]WorkspaceEntry{"new.txt": {}}}

	receipts := BuildReceipts(&before, &after, ExecObservation{Executions: 3}, true)

	if receipts.Incomplete {
		t.Fatal("不该标记未看全")
	}
	if len(receipts.Diff.Created) != 1 {
		t.Fatalf("应有新建：%+v", receipts.Diff)
	}
	if receipts.Execs.Executions != 3 {
		t.Fatalf("执行数不对：%d", receipts.Execs.Executions)
	}
}

// ---------- 违规 ----------

// **只在只读委派时才有违规**。
func TestHostReceiptsViolations(t *testing.T) {
	diff := WorkspaceDiff{
		Created:  []string{"a.txt"},
		Modified: []string{"b.txt"},
		Removed:  []string{"c.txt"},
	}

	// 只读 → 三条违规
	readOnly := HostReceipts{Diff: diff, ReadOnly: true}
	violations := readOnly.Violations()
	if len(violations) != 3 {
		t.Fatalf("应有三条：%v", violations)
	}
	// **带前缀**
	joined := strings.Join(violations, "|")
	for _, prefix := range []string{"created: a.txt", "modified: b.txt", "removed: c.txt"} {
		if !strings.Contains(joined, prefix) {
			t.Errorf("缺少 %q：%v", prefix, violations)
		}
	}

	// **非只读 → 无违规**
	writing := HostReceipts{Diff: diff, ReadOnly: false}
	if len(writing.Violations()) != 0 {
		t.Fatalf("非只读不该有违规：%v", writing.Violations())
	}
}

// **三条件任一成立就报告**。
func TestHostReceiptsShouldReport(t *testing.T) {
	// 全空
	if (HostReceipts{}).ShouldReport() {
		t.Fatal("全空不该报告")
	}
	// 有违规
	if !(HostReceipts{Diff: WorkspaceDiff{Created: []string{"a"}}, ReadOnly: true}).ShouldReport() {
		t.Fatal("有违规应报告")
	}
	// 有执行事件
	if !(HostReceipts{Execs: ExecObservation{Executions: 1}}).ShouldReport() {
		t.Fatal("有执行应报告")
	}
	// **未看全**
	if !(HostReceipts{Incomplete: true}).ShouldReport() {
		t.Fatal("未看全应报告")
	}
}

// ---------- 路径压缩 ----------

func TestBoundPaths(t *testing.T) {
	paths := make([]string, 20)
	for i := range paths {
		paths[i] = "f" + string(rune('a'+i))
	}

	// 超限
	got := BoundPaths(paths, 3)
	if !strings.Contains(got, "f…") && !strings.Contains(got, "fa, fb, fc") {
		t.Fatalf("应列前三个：%q", got)
	}
	// **应给出剩余数量**
	if !strings.Contains(got, "另有 17 个") {
		t.Fatalf("应含剩余数：%q", got)
	}

	// 未超限
	got = BoundPaths(paths[:3], 5)
	if strings.Contains(got, "另有") {
		t.Fatalf("不该有剩余：%q", got)
	}
	if got != "fa, fb, fc" {
		t.Fatalf("内容不对：%q", got)
	}

	// 空
	if got := BoundPaths(nil, 5); got != "" {
		t.Fatalf("应是空：%q", got)
	}
}

// ---------- 渲染 ----------

// **不报告时返回空串**。
func TestFormatHostReceiptsEmpty(t *testing.T) {
	if got := FormatHostReceipts(HostReceipts{}, 0); got != "" {
		t.Fatalf("应是空：%q", got)
	}
}

// **末尾固定注不可省**。
func TestFormatHostReceipts(t *testing.T) {
	receipts := HostReceipts{
		Diff:  WorkspaceDiff{Created: []string{"a.txt"}, Modified: []string{"b.txt"}},
		Execs: ExecObservation{Executions: 3, Failures: 1, Blocked: 2},
	}

	block := FormatHostReceipts(receipts, 12)

	if !strings.HasPrefix(block, ReceiptsMarker) {
		t.Fatalf("应以标记开头：%q", block)
	}
	if !strings.Contains(block, "新建（1）") {
		t.Fatalf("应有新建段：%q", block)
	}
	if !strings.Contains(block, "修改（1）") {
		t.Fatalf("应有修改段：%q", block)
	}
	// 无删除时不该有该段
	if strings.Contains(block, "删除") {
		t.Fatalf("不该有删除段：%q", block)
	}
	// 执行摘要
	if !strings.Contains(block, "执行 3 次") {
		t.Fatalf("应含执行数：%q", block)
	}
	if !strings.Contains(block, "失败 1 次") {
		t.Fatalf("应含失败数：%q", block)
	}
	if !strings.Contains(block, "被拦 2 次") {
		t.Fatalf("应含被拦数：%q", block)
	}

	// **末尾两句定义了可信边界**
	if !strings.Contains(block, "宿主观测") {
		t.Fatalf("应声明是观测：%q", block)
	}
	if !strings.Contains(block, "不是子 Agent 的自述") {
		t.Fatalf("应区分自述：%q", block)
	}
	if !strings.Contains(block, "无法区分来源") {
		t.Fatalf("应说明来源不明：%q", block)
	}
}

// 违规段。
func TestFormatHostReceiptsViolation(t *testing.T) {
	receipts := HostReceipts{
		Diff:     WorkspaceDiff{Created: []string{"sneaky.txt"}},
		ReadOnly: true,
	}

	block := FormatHostReceipts(receipts, 12)

	if !strings.Contains(block, "⚠️ 违规") {
		t.Fatalf("应有违规段：%q", block)
	}
	if !strings.Contains(block, "只读") {
		t.Fatalf("应说明只读：%q", block)
	}
	if !strings.Contains(block, "sneaky.txt") {
		t.Fatalf("应列出路径：%q", block)
	}
}

// 未看全要注明。
func TestFormatHostReceiptsIncomplete(t *testing.T) {
	receipts := HostReceipts{Incomplete: true}

	block := FormatHostReceipts(receipts, 12)

	if !strings.Contains(block, "未看全") {
		t.Fatalf("应注明未看全：%q", block)
	}
	if !strings.Contains(block, "可能不全") {
		t.Fatalf("应说明可能不全：%q", block)
	}
}

// ---------- 拆分与追加 ----------

// **三路分支**。
func TestSplitHostReceipts(t *testing.T) {
	// 1. 中间带标记
	body, block := SplitHostReceipts("回答正文\n\n" + ReceiptsMarker + "\n内容")
	if body != "回答正文" {
		t.Fatalf("正文不对：%q", body)
	}
	if !strings.HasPrefix(block, ReceiptsMarker) {
		t.Fatalf("收据应以标记开头：%q", block)
	}

	// 2. **以标记开头**
	body, block = SplitHostReceipts(ReceiptsMarker + "\n内容")
	if body != "" {
		t.Fatalf("正文应是空：%q", body)
	}
	if !strings.HasPrefix(block, ReceiptsMarker) {
		t.Fatalf("收据应是整段：%q", block)
	}

	// 3. 无标记
	body, block = SplitHostReceipts("只有正文")
	if body != "只有正文" {
		t.Fatalf("正文不对：%q", body)
	}
	if block != "" {
		t.Fatalf("收据应是空：%q", block)
	}
}

// **正文为空时不加前导空行**。
func TestAppendHostReceipts(t *testing.T) {
	receipts := HostReceipts{Diff: WorkspaceDiff{Created: []string{"a"}}}

	// 有正文
	result := AppendHostReceipts("正文", receipts)
	if !strings.HasPrefix(result, "正文\n\n") {
		t.Fatalf("应用双换行分隔：%q", result)
	}

	// **空正文**
	result = AppendHostReceipts("", receipts)
	if strings.HasPrefix(result, "\n") {
		t.Fatalf("不该有前导空行：%q", result)
	}
	if !strings.HasPrefix(result, ReceiptsMarker) {
		t.Fatalf("应直接是收据：%q", result)
	}

	// 无内容可报
	if got := AppendHostReceipts("正文", HostReceipts{}); got != "正文" {
		t.Fatalf("应原样：%q", got)
	}
}

// 拆分与追加往返。
func TestReceiptsRoundTrip(t *testing.T) {
	receipts := HostReceipts{
		Diff: WorkspaceDiff{Created: []string{"a.txt"}},
	}

	combined := AppendHostReceipts("原始正文", receipts)
	body, block := SplitHostReceipts(combined)

	if body != "原始正文" {
		t.Fatalf("往返后正文不对：%q", body)
	}
	if block == "" {
		t.Fatal("往返后应有收据")
	}
	// **再次追加不该产生两份**
	again := AppendHostReceipts(body, receipts)
	if strings.Count(again, ReceiptsMarker) != 1 {
		t.Fatalf("只该有一份收据：%q", again)
	}
}

func TestDescribeHostReceipts(t *testing.T) {
	// 无内容
	if got := DescribeHostReceipts(HostReceipts{}); !strings.Contains(got, "nothing") {
		t.Fatalf("应说明无：%q", got)
	}

	// 违规
	got := DescribeHostReceipts(HostReceipts{
		Diff:     WorkspaceDiff{Created: []string{"a"}},
		ReadOnly: true,
	})
	if !strings.Contains(got, "1 violation") {
		t.Fatalf("应含违规：%q", got)
	}

	// 未看全
	got = DescribeHostReceipts(HostReceipts{Incomplete: true})
	if !strings.Contains(got, "incomplete") {
		t.Fatalf("应含未看全：%q", got)
	}
}

// ---------- 端到端 ----------

// 采集 → 差分 → 收据的完整链路（只读委派被违规）。
func TestReceiptsReadOnlyViolationEndToEnd(t *testing.T) {
	root := t.TempDir()
	_ = os.WriteFile(filepath.Join(root, "existing.txt"), []byte("原始"), 0o644)

	before := CaptureWorkspace(root, 0)

	// 委派期间"违规"改了文件
	_ = os.WriteFile(filepath.Join(root, "existing.txt"), []byte("被改了"), 0o644)
	_ = os.WriteFile(filepath.Join(root, "new.txt"), []byte("新建"), 0o644)

	after := CaptureWorkspace(root, 0)

	receipts := BuildReceipts(&before, &after, ExecObservation{Executions: 1}, true)

	// 1. 有违规
	if len(receipts.Violations()) == 0 {
		t.Fatal("应有违规")
	}
	// 2. 差分正确
	if len(receipts.Diff.Modified) != 1 {
		t.Fatalf("应有 1 处修改：%v", receipts.Diff.Modified)
	}
	if len(receipts.Diff.Created) != 1 {
		t.Fatalf("应有 1 处新建：%v", receipts.Diff.Created)
	}
	// 3. 渲染
	block := FormatHostReceipts(receipts, 12)
	if !strings.Contains(block, "⚠️") {
		t.Fatalf("应有警告：%q", block)
	}
	// 4. 追加与拆分
	combined := AppendHostReceipts("子代理说它只读了", receipts)
	body, extracted := SplitHostReceipts(combined)
	if body != "子代理说它只读了" {
		t.Fatalf("正文不对：%q", body)
	}
	if extracted == "" {
		t.Fatal("应能拆出收据")
	}
}

// 缺快照时的完整链路。
func TestReceiptsMissingSnapshotEndToEnd(t *testing.T) {
	// 没采集到 before
	receipts := BuildReceipts(nil, nil, ExecObservation{}, true)

	// **仍应报告**（未看全）
	if !receipts.ShouldReport() {
		t.Fatal("应报告")
	}

	block := FormatHostReceipts(receipts, 12)
	if !strings.Contains(block, "未看全") {
		t.Fatalf("应注明未看全：%q", block)
	}
	// **但不应误报违规**（空差分）
	if strings.Contains(block, "⚠️") {
		t.Fatalf("不该误报违规：%q", block)
	}
}

// 非只读委派的正常改动不该报告为违规。
func TestReceiptsWritableEndToEnd(t *testing.T) {
	before := WorkspaceSnapshot{Entries: map[string]WorkspaceEntry{}}
	after := WorkspaceSnapshot{Entries: map[string]WorkspaceEntry{"new.txt": {}}}

	receipts := BuildReceipts(&before, &after, ExecObservation{}, false)

	// 有变化 → 报告
	if !receipts.ShouldReport() {
		t.Fatal("应报告")
	}
	// **但无违规**
	if len(receipts.Violations()) != 0 {
		t.Fatal("非只读不该有违规")
	}

	block := FormatHostReceipts(receipts, 12)
	if strings.Contains(block, "⚠️") {
		t.Fatalf("不该有警告：%q", block)
	}
	if !strings.Contains(block, "新建（1）") {
		t.Fatalf("应列出新建：%q", block)
	}
}
