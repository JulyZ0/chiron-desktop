package agent

import (
	"strings"
	"testing"
)

func TestLoopConstants(t *testing.T) {
	// 与 loop_guard.py:9-14 一致
	if LoopWindow != 12 {
		t.Fatalf("窗口应为 12，实际 %d", LoopWindow)
	}
	if DefaultRepeatThreshold != 3 {
		t.Fatalf("重复阈值应为 3，实际 %d", DefaultRepeatThreshold)
	}
	if DefaultNoProgressThreshold != 3 {
		t.Fatalf("无进展阈值应为 3，实际 %d", DefaultNoProgressThreshold)
	}
	if DefaultOscillationThreshold != 4 {
		t.Fatalf("振荡阈值应为 4，实际 %d", DefaultOscillationThreshold)
	}

	// 三种类型
	if LoopRepeat == "" || LoopNoProgress == "" || LoopOscillation == "" {
		t.Fatal("三种类型都应有值")
	}
}

// ---------- 重复检测 ----------

// **连续 N 次完全相同的调用**才算重复。
func TestDetectRepeat(t *testing.T) {
	guard := NewDefaultLoopGuard()
	args := map[string]any{"path": "a.txt"}

	// 第 1 次
	if verdict := guard.ObserveCall("write_file", args); verdict.Hit() {
		t.Fatal("第 1 次不该命中")
	}
	// 第 2 次
	if verdict := guard.ObserveCall("write_file", args); verdict.Hit() {
		t.Fatal("第 2 次不该命中")
	}
	// 第 3 次应命中
	verdict := guard.ObserveCall("write_file", args)
	if !verdict.Hit() {
		t.Fatal("第 3 次应命中")
	}
	if verdict.Kind != LoopRepeat {
		t.Fatalf("应是 repeat，实际 %q", verdict.Kind)
	}
	if verdict.Count != 3 {
		t.Fatalf("count 应为 3，实际 %d", verdict.Count)
	}
	if !strings.Contains(verdict.Detail, "write_file") {
		t.Fatalf("详情应含工具名：%q", verdict.Detail)
	}
}

// 参数不同就不算重复。
func TestDetectRepeatDifferentArgs(t *testing.T) {
	guard := NewDefaultLoopGuard()

	for i := 0; i < 5; i++ {
		args := map[string]any{"path": "file" + string(rune('a'+i)) + ".txt"}
		verdict := guard.ObserveCall("write_file", args)
		if verdict.Kind == LoopRepeat {
			t.Fatalf("参数不同不该判重复：%+v", verdict)
		}
	}
}

// 工具不同就不算重复。
func TestDetectRepeatDifferentTools(t *testing.T) {
	guard := NewDefaultLoopGuard()
	args := map[string]any{"path": "a.txt"}

	guard.ObserveCall("write_file", args)
	guard.ObserveCall("edit_file", args)
	verdict := guard.ObserveCall("read_file", args)

	if verdict.Kind == LoopRepeat {
		t.Fatalf("工具不同不该判重复：%+v", verdict)
	}
}

// ---------- 无进展检测 ----------

// **连续 M 次完全相同的结结果**。
func TestDetectNoProgress(t *testing.T) {
	guard := NewDefaultLoopGuard()
	result := map[string]any{"output": "同样的结果"}

	if verdict := guard.ObserveResult(result); verdict.Hit() {
		t.Fatal("第 1 次不该命中")
	}
	if verdict := guard.ObserveResult(result); verdict.Hit() {
		t.Fatal("第 2 次不该命中")
	}
	verdict := guard.ObserveResult(result)
	if !verdict.Hit() {
		t.Fatal("第 3 次应命中")
	}
	if verdict.Kind != LoopNoProgress {
		t.Fatalf("应是 no_progress，实际 %q", verdict.Kind)
	}
}

// 结果不同就不算无进展。
func TestDetectNoProgressDifferent(t *testing.T) {
	guard := NewDefaultLoopGuard()

	for i := 0; i < 5; i++ {
		verdict := guard.ObserveResult(map[string]any{"n": i})
		if verdict.Kind == LoopNoProgress {
			t.Fatalf("结果不同不该判无进展：%+v", verdict)
		}
	}
}

// **键序不影响摘要**：同一份内容的不同序列化顺序应视为相同。
func TestResultDigestKeyOrder(t *testing.T) {
	first := resultDigestSorted(map[string]any{"a": 1, "b": 2})
	second := resultDigestSorted(map[string]any{"b": 2, "a": 1})

	if first != second {
		t.Fatalf("键序不该影响摘要：%q vs %q", first, second)
	}
}

// 不可序列化的值也要能算摘要。
func TestResultDigestUnserializable(t *testing.T) {
	// 函数无法序列化
	digest := resultDigestSorted(func() {})
	if digest == "" {
		t.Fatal("不该返回空")
	}
	// 应退化到 dump 路径
	digest2 := resultDigest(func() {})
	if digest2 == "" {
		t.Fatal("不该返回空")
	}
}

// ---------- 振荡检测 ----------

// **恰好两个值且相邻不相等**才算振荡。
func TestDetectOscillation(t *testing.T) {
	guard := NewDefaultLoopGuard()
	argsA := map[string]any{"path": "a.txt"}
	argsB := map[string]any{"path": "b.txt"}

	// A B A B —— 应在第 4 次命中
	guard.ObserveCall("write_file", argsA)
	guard.ObserveCall("read_file", argsB)
	guard.ObserveCall("write_file", argsA)
	verdict := guard.ObserveCall("read_file", argsB)

	if verdict.Kind != LoopOscillation {
		t.Fatalf("应是振荡，实际 %q", verdict.Kind)
	}
	if verdict.Count != 4 {
		t.Fatalf("count 应为 4，实际 %d", verdict.Count)
	}
}

// **`A A B B` 不是振荡**：在两个选择上各停留了一会儿。
func TestDetectOscillationNotAlternating(t *testing.T) {
	guard := NewDefaultLoopGuard()
	argsA := map[string]any{"path": "a.txt"}
	argsB := map[string]any{"path": "b.txt"}

	guard.ObserveCall("write_file", argsA)
	guard.ObserveCall("write_file", argsA)
	guard.ObserveCall("read_file", argsB)
	verdict := guard.ObserveCall("read_file", argsB)

	if verdict.Kind == LoopOscillation {
		t.Fatalf("AABB 不该判振荡：%+v", verdict)
	}
}

// 三个不同值不是振荡。
func TestDetectOscillationThreeValues(t *testing.T) {
	guard := NewLoopDefaultGuardWithThresholds(10, 10, 3)

	guard.ObserveCall("tool_a", map[string]any{})
	guard.ObserveCall("tool_b", map[string]any{})
	verdict := guard.ObserveCall("tool_c", map[string]any{})

	if verdict.Kind == LoopOscillation {
		t.Fatalf("三个值不该判振荡：%+v", verdict)
	}
}

// NewLoopDefaultGuardWithThresholds 是测试用的构造函数。
func NewLoopDefaultGuardWithThresholds(repeat, noProgress, oscillation int) *LoopGuard {
	return NewLoopGuard(repeat, noProgress, oscillation)
}

// ---------- 阈值边界 ----------

// 阈值 0 表示禁用检测。
func TestLoopGuardZeroThreshold(t *testing.T) {
	guard := NewLoopGuard(0, 0, 0)
	args := map[string]any{"path": "a.txt"}

	for i := 0; i < 10; i++ {
		if verdict := guard.ObserveCall("write_file", args); verdict.Hit() {
			t.Fatalf("阈值 0 不该命中：%+v", verdict)
		}
		if verdict := guard.ObserveResult("same"); verdict.Hit() {
			t.Fatalf("阈值 0 不该命中：%+v", verdict)
		}
	}
}

// 负阈值归 0。
func TestLoopGuardNegativeThreshold(t *testing.T) {
	guard := NewLoopGuard(-1, -1, -1)
	args := map[string]any{"path": "a.txt"}

	for i := 0; i < 5; i++ {
		if verdict := guard.ObserveCall("write_file", args); verdict.Hit() {
			t.Fatalf("负阈值不该命中：%+v", verdict)
		}
	}
}

// **窗口有界**：不能无限增长。
func TestLoopGuardWindowBounded(t *testing.T) {
	guard := NewNewLoopGuardWithBigThreshold()

	for i := 0; i < 100; i++ {
		guard.ObserveCall("tool", map[string]any{"n": i})
		guard.ObserveResult(map[string]any{"n": i})
	}

	calls, results := guard.WindowSize()
	if calls > LoopWindow {
		t.Fatalf("调用窗口应 ≤ %d，实际 %d", LoopWindow, calls)
	}
	if results > LoopWindow {
		t.Fatalf("结果窗口应 ≤ %d，实际 %d", LoopWindow, results)
	}
}

// NewNewLoopGuardWithBigThreshold 是测试用的构造函数。
func NewNewLoopGuardWithBigThreshold() *LoopGuard {
	return NewLoopGuard(100, 100, 100)
}

// ---------- 重置与配置 ----------

func TestLoopGuardReset(t *testing.T) {
	guard := NewDefaultLoopGuard()
	guard.ObserveCall("tool", map[string]any{})
	guard.ObserveResult("result")

	guard.Reset()

	calls, results := guard.WindowSize()
	if calls != 0 || results != 0 {
		t.Fatalf("重置后应为空：%d %d", calls, results)
	}
}

func TestLoopGuardConfigureNoProgress(t *testing.T) {
	guard := NewDefaultLoopGuard()

	threshold := 2
	guard.ConfigureNoProgress(&threshold)

	// 现在 2 次就该命中
	guard.ObserveResult("same")
	verdict := guard.ObserveResult("same")
	if !verdict.Hit() {
		t.Fatalf("阈值改成 2 后应命中：%+v", verdict)
	}

	// nil 不改
	guard.ConfigureNoProgress(nil)
	// 不该 panic
}

// ---------- 提示 ----------

// **每种都给出具体动作**：只说「你卡住了」不会让模型脱困。
func TestLoopHint(t *testing.T) {
	cases := []struct {
		kind   string
		count  int
		expect string
	}{
		{LoopRepeat, 3, "改变做法"},
		{LoopNoProgress, 3, "换一种方式"},
		{LoopOscillation, 4, "停下来判断"},
	}

	for _, c := range cases {
		hint := LoopHint(LoopVerdict{Kind: c.kind, Count: c.count})
		if hint == "" {
			t.Errorf("%q 应有提示", c.kind)
			continue
		}
		if !strings.Contains(hint, c.expect) {
			t.Errorf("%q 的提示应含 %q：%q", c.kind, c.expect, hint)
		}
		// 应含次数
		if !strings.Contains(hint, string(rune('0'+c.count))) {
			t.Errorf("%q 的提示应含次数：%q", c.kind, hint)
		}
	}
}

// 未命中时返回空串。
func TestLoopHintEmpty(t *testing.T) {
	if hint := LoopHint(LoopVerdict{}); hint != "" {
		t.Fatalf("未命中应返回空：%q", hint)
	}
}

// ---------- 判决字典 ----------

func TestLoopVerdictDict(t *testing.T) {
	// 未命中
	dict := LoopVerdict{}.Dict()
	if dict["hit"] != false {
		t.Fatalf("未命中 hit 应是 false：%v", dict)
	}

	// 命中
	dict = LoopVerdict{Kind: LoopRepeat, Count: 3, Detail: "详情"}.Dict()
	if dict["hit"] != true {
		t.Fatalf("命中 hit 应是 true：%v", dict)
	}
	if dict["kind"] != LoopRepeat {
		t.Fatalf("kind 不对：%v", dict)
	}
}

// ---------- 副作用账本 ----------

func TestSideEffectConstants(t *testing.T) {
	// 与 side_effect_ledger.py:10-19 一致
	if MaxSideEffects != 200 {
		t.Fatalf("上限应为 200，实际 %d", MaxSideEffects)
	}
	if SideEffectTTLSeconds != 86400 {
		t.Fatalf("TTL 应为 1 天，实际 %d", SideEffectTTLSeconds)
	}

	// 三个工具可回滚
	if len(SnapshotTools) != 3 {
		t.Fatalf("应有 3 个工具，实际 %d", len(SnapshotTools))
	}
	// 七个目标键
	if len(SideEffectTargetKeys) != 7 {
		t.Fatalf("应有 7 个键，实际 %d", len(SideEffectTargetKeys))
	}
}

// ---------- 类型映射 ----------

func TestKindForLevel(t *testing.T) {
	cases := map[string]string{
		LevelExternal: EffectExternal,
		LevelDelete:   EffectDelete,
		LevelWrite:    EffectFileWrite,
		LevelRead:     "", // 只读不产生副作用
	}

	for level, want := range cases {
		if got := KindForLevel(level, "tool"); got != want {
			t.Errorf("%q 应映射成 %q，实际 %q", level, want, got)
		}
	}
}

// **只看工具名不看等级**：delete_file 是写操作但不可撤销。
func TestRollbackCapability(t *testing.T) {
	for _, tool := range []string{"write_file", "edit_file", "replace_in_files"} {
		if got := RollbackCapability(tool); got != RollbackAuto {
			t.Errorf("%q 应可回滚，实际 %q", tool, got)
		}
	}

	for _, tool := range []string{"delete_file", "shell_exec", "web_fetch"} {
		if got := RollbackCapability(tool); got != RollbackNone {
			t.Errorf("%q 不该可回滚，实际 %q", tool, got)
		}
	}
}

// ---------- 目标提取 ----------

// **七个键依次查找**。
func TestTargetOf(t *testing.T) {
	for _, key := range SideEffectTargetKeys {
		got := TargetOf(map[string]any{key: "target-value"}, "tool")
		if got != "target-value" {
			t.Errorf("%q 键应被识别，实际 %q", key, got)
		}
	}
}

// **找不到就用工具名**。
func TestTargetOfFallback(t *testing.T) {
	if got := TargetOf(map[string]any{}, "write_file"); got != "write_file" {
		t.Fatalf("应用工具名兜底：%q", got)
	}
	if got := TargetOf(nil, "shell_exec"); got != "shell_exec" {
		t.Fatalf("nil 参数应用工具名兜底：%q", got)
	}
	// 空值跳过
	if got := TargetOf(map[string]any{"path": "   "}, "tool"); got != "tool" {
		t.Fatalf("空白值应跳过：%q", got)
	}
}

// **空白折叠**：命令里的换行会让日志难读。
func TestTargetOfWhitespace(t *testing.T) {
	got := TargetOf(map[string]any{"command": "line1\n  line2\t\tline3"}, "tool")
	if got != "line1 line2 line3" {
		t.Fatalf("应折叠空白：%q", got)
	}
}

// 截到 200 字符。
func TestTargetOfTruncates(t *testing.T) {
	long := strings.Repeat("x", 500)
	got := TargetOf(map[string]any{"command": long}, "tool")

	if len([]rune(got)) != 200 {
		t.Fatalf("应截到 200，实际 %d", len([]rune(got)))
	}
}

// ---------- 记录构造 ----------

func TestNewSideEffect(t *testing.T) {
	effect := NewSideEffect(LevelWrite, "write_file", map[string]any{"path": "a.txt"}, 100.5)

	if effect.Kind != EffectFileWrite {
		t.Fatalf("kind 不对：%q", effect.Kind)
	}
	if effect.Target != "a.txt" {
		t.Fatalf("target 不对：%q", effect.Target)
	}
	if effect.Rollback != RollbackAuto {
		t.Fatalf("rollback 不对：%q", effect.Rollback)
	}
	if effect.At != 100.5 {
		t.Fatalf("at 不对：%v", effect.At)
	}
}

// ---------- 描述 ----------

// **「可撤销」与「不可撤销」必须显式标出**。
func TestSideEffectDescribe(t *testing.T) {
	undoable := SideEffect{Tool: "write_file", Target: "a.txt", Rollback: RollbackAuto}
	desc := undoable.Describe()

	if !strings.Contains(desc, "可撤销") {
		t.Fatalf("应标出可撤销：%q", desc)
	}
	if strings.Contains(desc, "不可撤销") {
		t.Fatalf("不该标出不可撤销：%q", desc)
	}

	irreversible := SideEffect{Tool: "delete_file", Target: "a.txt", Rollback: RollbackNone}
	desc = irreversible.Describe()
	if !strings.Contains(desc, "不可撤销") {
		t.Fatalf("应标出不可撤销：%q", desc)
	}
}

// ---------- 指纹 ----------

// 用 `\x1f` 作分隔符。
func TestSideEffectFingerprint(t *testing.T) {
	first := SideEffect{Kind: "a", Tool: "b", Target: "c", At: 1.0, Detail: ""}
	second := SideEffect{Kind: "a", Tool: "b", Target: "c", At: 1.0, Detail: ""}

	if first.Fingerprint() != second.Fingerprint() {
		t.Fatal("相同记录应得同一指纹")
	}

	// 字段变化应改变指纹
	changed := first
	changed.Target = "d"
	if first.Fingerprint() == changed.Fingerprint() {
		t.Fatal("目标变化应改变指纹")
	}

	// 不该因为拼接方式撞车
	weird := SideEffect{Kind: "a\x1fb", Tool: "", Target: "c", At: 1.0}
	if first.Fingerprint() == weird.Fingerprint() {
		t.Fatal("不该撞车")
	}
}

// ---------- 键与血缘 ----------

func TestSideEffectKey(t *testing.T) {
	if got := SideEffectKey("s1"); got != "side_effects:s1" {
		t.Fatalf("键不对：%q", got)
	}
	// 空会话用占位名
	if got := SideEffectKey(""); got != "side_effects:nosession" {
		t.Fatalf("应用占位名：%q", got)
	}
}

// **祖先也要写**：撤销时不论从哪一层发起都要能看到。
func TestSideEffectLineage(t *testing.T) {
	lineage := SideEffectLineage("sub:parent:run1")

	if len(lineage) != 2 {
		t.Fatalf("应是自己+祖先：%v", lineage)
	}
	if lineage[0] != "sub:parent:run1" {
		t.Fatalf("第一条应是自己：%q", lineage[0])
	}
	if lineage[1] != "parent" {
		t.Fatalf("第二条应是祖先：%q", lineage[1])
	}

	// 普通会话没有祖先
	lineage = SideEffectLineage("normal")
	if len(lineage) != 1 || lineage[0] != "normal" {
		t.Fatalf("普通会话只有自己：%v", lineage)
	}
}

// ---------- 编解码 ----------

func TestSideEffectRoundTrip(t *testing.T) {
	original := SideEffect{
		Kind:     EffectFileWrite,
		Tool:     "write_file",
		Target:   "a.txt",
		Rollback: RollbackAuto,
		At:       100.5,
		Detail:   "详情",
	}

	encoded, err := EncodeSideEffect(original)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	restored, ok := DecodeSideEffect(encoded)
	if !ok {
		t.Fatal("应能解析")
	}
	if restored != original {
		t.Fatalf("往返不一致：%+v vs %+v", restored, original)
	}
}

// **没有 tool 的记录无效**：无法判断是什么操作。
func TestDecodeSideEffectRequiresTool(t *testing.T) {
	invalid := []string{
		"",
		"not json",
		"{}",
		`{"kind":"x"}`, // 缺 tool
		`{"tool":""}`,  // 空 tool
	}

	for _, raw := range invalid {
		if _, ok := DecodeSideEffect(raw); ok {
			t.Errorf("%q 不该被接受", raw)
		}
	}
}

// rollback 缺失时默认 none（更保守）。
func TestDecodeSideEffectDefaultRollback(t *testing.T) {
	effect, ok := DecodeSideEffect(`{"tool":"write_file"}`)
	if !ok {
		t.Fatal("应能解析")
	}
	if effect.Rollback != RollbackNone {
		t.Fatalf("应默认 none，实际 %q", effect.Rollback)
	}
}

// ---------- 确认警告 ----------

// **只在「有副作用且不可撤销」时返回**。
func TestConfirmationWarning(t *testing.T) {
	// 删除操作：有副作用且不可撤销
	warning := ConfirmationWarning(LevelDelete, "delete_file")
	if warning == "" {
		t.Fatal("应给出警告")
	}
	if !strings.Contains(warning, "不可撤销") {
		t.Fatalf("应说明不可撤销：%q", warning)
	}

	// 写操作：有副作用但可撤销
	if warning := ConfirmationWarning(LevelWrite, "write_file"); warning != "" {
		t.Fatalf("可撤销不该警告：%q", warning)
	}

	// 只读：没副作用
	if warning := ConfirmationWarning(LevelRead, "read_file"); warning != "" {
		t.Fatalf("只读不该警告：%q", warning)
	}

	// 外部调用：不可撤销
	if warning := ConfirmationWarning(LevelExternal, "web_fetch"); warning == "" {
		t.Fatal("外部调用应警告")
	}
}

// ---------- 汇总 ----------

// **不可撤销的条数是调用方最关心的数字**。
func TestSummarizeSideEffects(t *testing.T) {
	effects := []SideEffect{
		{Kind: EffectFileWrite, Rollback: RollbackAuto},
		{Kind: EffectFileWrite, Rollback: RollbackAuto},
		{Kind: EffectDelete, Rollback: RollbackNone},
		{Kind: EffectExternal, Rollback: RollbackNone},
	}

	summary := SummarizeSideEffects(effects)

	if summary.Total != 4 {
		t.Fatalf("总数不对：%d", summary.Total)
	}
	if summary.ByKind[EffectFileWrite] != 2 {
		t.Fatalf("文件写入数不对：%d", summary.ByKind[EffectFileWrite])
	}
	if summary.Irreversible != 2 {
		t.Fatalf("不可撤销数不对：%d", summary.Irreversible)
	}
}

func TestSummarizeSideEffectsEmpty(t *testing.T) {
	summary := SummarizeSideEffects(nil)
	if summary.Total != 0 || summary.Irreversible != 0 {
		t.Fatalf("空输入应是 0：%+v", summary)
	}
	// ByKind 应是空 map 而不是 nil
	if summary.ByKind == nil {
		t.Fatal("ByKind 不该是 nil")
	}
}

func TestSideEffectSummaryDict(t *testing.T) {
	summary := SideEffectSummary{
		Total:        3,
		ByKind:       map[string]int{"file_write": 2},
		Irreversible: 1,
	}

	dict := summary.Dict()
	if dict["total"] != 3 {
		t.Fatalf("total 不对：%v", dict)
	}
	if dict["irreversible"] != 1 {
		t.Fatalf("irreversible 不对：%v", dict)
	}

	// nil ByKind 应变空 map
	empty := SideEffectSummary{}
	if empty.Dict()["by_kind"] == nil {
		t.Fatal("by_kind 不该是 nil")
	}
}

// ---------- 端到端 ----------

// 完整链路：工具调用 → 副作用记录 → 汇总。
func TestLedgerEndToEnd(t *testing.T) {
	// 1. 构造副作用
	effects := []SideEffect{
		NewSideEffect(LevelWrite, "write_file", map[string]any{"path": "src/a.py"}, 100),
		NewSideEffect(LevelDelete, "delete_file", map[string]any{"path": "src/old.py"}, 101),
		NewSideEffect(LevelExternal, "web_fetch", map[string]any{"url": "https://x.com"}, 102),
	}

	// 2. 检查回滚能力
	if effects[0].Rollback != RollbackAuto {
		t.Fatal("write_file 应可回滚")
	}
	if effects[1].Rollback != RollbackNone {
		t.Fatal("delete_file 不该可回滚")
	}

	// 3. 汇总
	summary := SummarizeSideEffects(effects)
	if summary.Irreversible != 2 {
		t.Fatalf("应有 2 个不可撤销：%d", summary.Irreversible)
	}

	// 4. 编码往返
	for _, effect := range effects {
		encoded, err := EncodeSideEffect(effect)
		if err != nil {
			t.Fatalf("编码失败：%v", err)
		}
		restored, ok := DecodeSideEffect(encoded)
		if !ok {
			t.Fatalf("解码失败：%q", encoded)
		}
		if restored.Tool != effect.Tool {
			t.Fatalf("工具名丢失：%q", restored.Tool)
		}
	}
}

// 循环守卫与副作用账本的配合：卡住时看有什么不可撤销的操作。
func TestLoopAndLedgerTogether(t *testing.T) {
	guard := NewDefaultLoopGuard()

	// 模拟重复删除同一文件
	args := map[string]any{"path": "important.txt"}
	var verdict LoopVerdict
	for i := 0; i < 3; i++ {
		verdict = guard.ObserveCall("delete_file", args)
	}

	if !verdict.Hit() {
		t.Fatal("应检测到重复")
	}

	// 记录副作用
	effect := NewSideEffect(LevelDelete, "delete_file", args, 100)
	summary := SummarizeSideEffects([]SideEffect{effect})

	// 卡住 + 不可撤销 = 最需要人工介入的情况
	if summary.Irreversible == 0 {
		t.Fatal("删除应标记为不可撤销")
	}
	if LoopHint(verdict) == "" {
		t.Fatal("应有提示")
	}
}
