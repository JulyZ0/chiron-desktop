package agent

import (
	"strings"
	"testing"
)

// ---------- 写入声明 ----------

func TestClaimConstants(t *testing.T) {
	if ClaimDefaultTTLSeconds != 300.0 {
		t.Fatalf("TTL 应为 300，实际 %v", ClaimDefaultTTLSeconds)
	}

	// 三个写工具
	if len(FileWriteTools) != 3 {
		t.Fatalf("应有 3 个写工具，实际 %d", len(FileWriteTools))
	}
	for _, name := range []string{"write_file", "edit_file", "delete_file"} {
		if _, ok := FileWriteTools[name]; !ok {
			t.Errorf("%q 应是写工具", name)
		}
	}
}

func TestWriteClaimerClaim(t *testing.T) {
	claimer := NewWriteClaimer()

	// 首次成功
	ok, holder := claimer.Claim("a.txt", "task-1", 0)
	if !ok {
		t.Fatal("应成功")
	}
	if holder != "" {
		t.Fatalf("成功时持有者应是空：%q", holder)
	}

	// 同所有者重复声明（幂等）
	ok, _ = claimer.Claim("a.txt", "task-1", 0)
	if !ok {
		t.Fatal("同所有者应允许")
	}

	// 不同所有者被拒
	ok, holder = claimer.Claim("a.txt", "task-2", 0)
	if ok {
		t.Fatal("不同所有者应被拒")
	}
	if holder != "task-1" {
		t.Fatalf("应返回持有者：%q", holder)
	}
}

// **空路径或空所有者直接放行**。
func TestWriteClaimerEmptyArgs(t *testing.T) {
	claimer := NewWriteClaimer()

	// 空路径
	ok, holder := claimer.Claim("", "task-1", 0)
	if !ok || holder != "" {
		t.Fatalf("空路径应放行：%v %q", ok, holder)
	}

	// 空所有者
	ok, _ = claimer.Claim("a.txt", "", 0)
	if !ok {
		t.Fatal("空所有者应放行")
	}

	// 都不该占位
	if claimer.Size() != 0 {
		t.Fatalf("不该占位：%d", claimer.Size())
	}
}

// **过期会自动清理**。
func TestWriteClaimerExpiry(t *testing.T) {
	claimer := NewWriteClaimer()
	current := 1000.0
	claimer.SetClock(func() float64 { return current })

	// 占住，TTL 100 秒
	claimer.Claim("a.txt", "task-1", 100)
	if claimer.Size() != 1 {
		t.Fatalf("应有 1 条：%d", claimer.Size())
	}

	// 别的任务被拒
	if ok, _ := claimer.Claim("a.txt", "task-2", 0); ok {
		t.Fatal("未过期应被拒")
	}

	// 过期后
	current = 1101
	ok, _ := claimer.Claim("a.txt", "task-2", 0)
	if !ok {
		t.Fatal("过期后应允许")
	}
}

func TestWriteClaimerRelease(t *testing.T) {
	claimer := NewWriteClaimer()
	claimer.Claim("a.txt", "task-1", 0)

	// **只能释放自己的**
	claimer.Release("a.txt", "task-2")
	if claimer.Size() != 1 {
		t.Fatalf("别人的声明不该被释放：%d", claimer.Size())
	}

	// 释放自己的
	claimer.Release("a.txt", "task-1")
	if claimer.Size() != 0 {
		t.Fatalf("应释放：%d", claimer.Size())
	}
}

func TestWriteClaimerReleaseAll(t *testing.T) {
	claimer := NewWriteClaimer()
	claimer.Claim("a.txt", "task-1", 0)
	claimer.Claim("b.txt", "task-1", 0)
	claimer.Claim("c.txt", "task-2", 0)

	released := claimer.ReleaseAll("task-1")

	if released != 2 {
		t.Fatalf("应释放 2 条：%d", released)
	}
	if claimer.Size() != 1 {
		t.Fatalf("应剩 1 条：%d", claimer.Size())
	}

	// 空所有者释放 0 条
	if got := claimer.ReleaseAll(""); got != 0 {
		t.Fatalf("空所有者应返回 0：%d", got)
	}

	// 不存在的所有者
	if got := claimer.ReleaseAll("ghost"); got != 0 {
		t.Fatalf("不存在应返回 0：%d", got)
	}
}

func TestWriteClaimerReset(t *testing.T) {
	claimer := NewWriteClaimer()
	claimer.Claim("a.txt", "task-1", 0)

	claimer.Reset()

	if claimer.Size() != 0 {
		t.Fatalf("应清空：%d", claimer.Size())
	}
}

// nil 声明器全部放行。
func TestWriteClaimerNil(t *testing.T) {
	var claimer *WriteClaimer

	ok, _ := claimer.Claim("a.txt", "task-1", 0)
	if !ok {
		t.Fatal("nil 应放行")
	}
	claimer.Release("a.txt", "task-1")
	if claimer.ReleaseAll("task-1") != 0 {
		t.Fatal("nil 应返回 0")
	}
	claimer.Reset()
	if claimer.Size() != 0 {
		t.Fatal("nil 应返回 0")
	}
}

// ---------- 路径提取 ----------

func TestClaimPathOf(t *testing.T) {
	// 六个键都认
	for _, key := range claimPathKeys {
		got := ClaimPathOf("write_file", map[string]any{key: "a.txt"})
		if got != "a.txt" {
			t.Errorf("%q 应被识别：%q", key, got)
		}
	}

	// **读工具不占声明**
	if got := ClaimPathOf("read_file", map[string]any{"path": "a.txt"}); got != "" {
		t.Fatalf("读工具应返回空：%q", got)
	}

	// nil 参数
	if got := ClaimPathOf("write_file", nil); got != "" {
		t.Fatalf("nil 应返回空：%q", got)
	}

	// 空白路径
	if got := ClaimPathOf("write_file", map[string]any{"path": "   "}); got != "" {
		t.Fatalf("空白应返回空：%q", got)
	}
}

// 并发声明只能成功一个。
func TestWriteClaimerConcurrency(t *testing.T) {
	claimer := NewWriteClaimer()

	const workers = 20
	results := make(chan bool, workers)

	for i := 0; i < workers; i++ {
		go func(n int) {
			ok, _ := claimer.Claim("shared.txt", string(rune('a'+n)), 0)
			results <- ok
		}(i)
	}

	winners := 0
	for i := 0; i < workers; i++ {
		if <-results {
			winners++
		}
	}

	// **只能有一个赢家**
	if winners != 1 {
		t.Fatalf("应只有 1 个成功，实际 %d", winners)
	}
}

// ---------- 恢复常量 ----------

func TestRecoveryConstants(t *testing.T) {
	if SafeRetryBudget != 1 {
		t.Fatalf("重试预算应为 1，实际 %d", SafeRetryBudget)
	}
	if FailureFingerprintChars != 16 {
		t.Fatalf("指纹长度应为 16，实际 %d", FailureFingerprintChars)
	}

	// 只读等级
	if len(ReadOnlyLevels) != 1 {
		t.Fatalf("应有 1 个只读等级：%v", ReadOnlyLevels)
	}
	if _, ok := ReadOnlyLevels[LevelRead]; !ok {
		t.Fatal("read 应是只读")
	}

	// 四种失败类型
	kinds := []string{FailureNone, FailureSameOperation, FailureDifferentOperation, FailureExpandedScope}
	if len(kinds) != 4 {
		t.Fatal("应有 4 种类型")
	}

	// IsRepeatFailure
	if !IsRepeatFailure(FailureSameOperation) {
		t.Fatal("same-operation 应是重试")
	}
	if IsRepeatFailure(FailureDifferentOperation) {
		t.Fatal("different-operation 不该是重试")
	}
}

// ---------- 指纹 ----------

// **键序无关**：同样的参数不同序列化顺序必须得到同一指纹。
func TestRecoveryFingerprintDeterministic(t *testing.T) {
	first := RecoveryFingerprint("write_file", map[string]any{"a": 1, "b": 2})
	second := RecoveryFingerprint("write_file", map[string]any{"b": 2, "a": 1})

	if first != second {
		t.Fatalf("键序不该影响指纹：%q vs %q", first, second)
	}
}

func TestRecoveryFingerprintDistinct(t *testing.T) {
	// 不同工具
	if RecoveryFingerprint("write_file", map[string]any{"a": 1}) ==
		RecoveryFingerprint("edit_file", map[string]any{"a": 1}) {
		t.Fatal("不同工具指纹该不同")
	}

	// 不同参数
	if RecoveryFingerprint("write_file", map[string]any{"a": 1}) ==
		RecoveryFingerprint("write_file", map[string]any{"a": 2}) {
		t.Fatal("不同参数指纹该不同")
	}
}

func TestRecoveryFingerprintLength(t *testing.T) {
	fp := RecoveryFingerprint("tool", nil)

	if len(fp) != FailureFingerprintChars {
		t.Fatalf("长度应为 %d，实际 %d", FailureFingerprintChars, len(fp))
	}
}

// nil 参数也要能算。
func TestRecoveryFingerprintNil(t *testing.T) {
	fp := RecoveryFingerprint("tool", nil)

	if fp == "" {
		t.Fatal("不该为空")
	}
}

// ---------- 状态 ----------

// **同指纹才累加**：换操作说明在改做法，预算重置。
func TestRecoveryStateRecordFailure(t *testing.T) {
	state := NewRecoveryState()

	// 首次失败
	state.RecordFailure(Failure{Fingerprint: "fp-1", Reason: "第一次"})
	if state.RetriesUsed != 0 {
		t.Fatalf("首次应是 0：%d", state.RetriesUsed)
	}

	// 同指纹再次失败
	state.RecordFailure(Failure{Fingerprint: "fp-1", Reason: "第二次"})
	if state.RetriesUsed != 1 {
		t.Fatalf("应累加到 1：%d", state.RetriesUsed)
	}

	state.RecordFailure(Failure{Fingerprint: "fp-1", Reason: "第三次"})
	if state.RetriesUsed != 2 {
		t.Fatalf("应累加到 2：%d", state.RetriesUsed)
	}

	// **换指纹要重置**
	state.RecordFailure(Failure{Fingerprint: "fp-2", Reason: "换了操作"})
	if state.RetriesUsed != 0 {
		t.Fatalf("换指纹应重置：%d", state.RetriesUsed)
	}
}

func TestRecoveryStateRecordSuccess(t *testing.T) {
	state := NewRecoveryState()
	state.RecordFailure(Failure{Fingerprint: "fp-1"})
	state.RecordFailure(Failure{Fingerprint: "fp-1"})

	state.RecordSuccess()

	if state.LastFailure != nil {
		t.Fatal("成功应清空失败")
	}
	if state.RetriesUsed != 0 {
		t.Fatalf("成功应重置重试：%d", state.RetriesUsed)
	}
}

// nil 状态不 panic。
func TestRecoveryStateNil(t *testing.T) {
	var state *RecoveryState
	state.RecordFailure(Failure{})
	state.RecordSuccess()
	// 不 panic 即通过
}

// ---------- 决策 ----------

// **只读操作重试永远安全**。
func TestDecideRecoveryReadOnly(t *testing.T) {
	state := NewRecoveryState()
	// 即使有失败记录
	state.RecordFailure(Failure{Fingerprint: "fp-1"})

	decision := DecideRecovery("read_file", LevelRead, map[string]any{}, state)

	if decision.Action != RecoveryAllow {
		t.Fatalf("应允许：%q", decision.Action)
	}
	if decision.Kind != FailureNone {
		t.Fatalf("kind 不对：%q", decision.Kind)
	}
}

// 没有失败记录时允许。
func TestDecideRecoveryNoFailure(t *testing.T) {
	decision := DecideRecovery("write_file", LevelWrite, nil, NewRecoveryState())

	if decision.Action != RecoveryAllow {
		t.Fatalf("应允许：%q", decision.Action)
	}
	if !strings.Contains(decision.Reason, "no active failure") {
		t.Fatalf("应说明：%q", decision.Reason)
	}

	// nil 状态
	decision = DecideRecovery("write_file", LevelWrite, nil, nil)
	if decision.Action != RecoveryAllow {
		t.Fatalf("nil 状态应允许：%q", decision.Action)
	}
}

// **换了做法就允许**。这是这套机制的核心鼓励方向。
func TestDecideRecoveryDifferentOperation(t *testing.T) {
	state := NewRecoveryState()
	argsA := map[string]any{"path": "a.txt"}
	state.RecordFailure(Failure{
		Fingerprint: RecoveryFingerprint("write_file", argsA),
	})

	// 换参数
	argsB := map[string]any{"path": "b.txt"}
	decision := DecideRecovery("write_file", LevelWrite, argsB, state)

	if decision.Action != RecoveryAllow {
		t.Fatalf("换做法应允许：%q", decision.Action)
	}
	if decision.Kind != FailureDifferentOperation {
		t.Fatalf("kind 不对：%q", decision.Kind)
	}
	if !strings.Contains(decision.Reason, "different operation") {
		t.Fatalf("应说明：%q", decision.Reason)
	}
}

// 同一次操作可以安全重试一次。
func TestDecideRecoverySafeRetry(t *testing.T) {
	state := NewRecoveryState()
	args := map[string]any{"path": "a.txt"}
	fp := RecoveryFingerprint("write_file", args)
	state.RecordFailure(Failure{Fingerprint: fp})

	decision := DecideRecovery("write_file", LevelWrite, args, state)

	if decision.Action != RecoveryAllow {
		t.Fatalf("首次重试应允许：%q", decision.Action)
	}
	if decision.Kind != FailureSameOperation {
		t.Fatalf("kind 不对：%q", decision.Kind)
	}
	if !strings.Contains(decision.Reason, "safe retry #1") {
		t.Fatalf("应说明第几次：%q", decision.Reason)
	}
}

// **预算用完后要复核**。
func TestDecideRecoveryBudgetExhausted(t *testing.T) {
	state := NewRecoveryState()
	args := map[string]any{"path": "a.txt"}
	fp := RecoveryFingerprint("write_file", args)

	// 失败两次 → retries_used = 1
	state.RecordFailure(Failure{Fingerprint: fp, Reason: "文件被占用"})
	state.RecordFailure(Failure{Fingerprint: fp, Reason: "文件被占用"})

	decision := DecideRecovery("write_file", LevelWrite, args, state)

	if decision.Action != RecoveryReview {
		t.Fatalf("应要求复核：%q", decision.Action)
	}
	if !strings.Contains(decision.Reason, "retry budget is spent") {
		t.Fatalf("应说明预算用完：%q", decision.Reason)
	}
	// **应带上原失败原因**
	if !strings.Contains(decision.Reason, "文件被占用") {
		t.Fatalf("应含原原因：%q", decision.Reason)
	}
	// 应鼓励换做法
	if !strings.Contains(decision.Reason, "change the approach") {
		t.Fatalf("应鼓励换做法：%q", decision.Reason)
	}
}

// **复核过的指纹不再走安全重试**。
func TestDecideRecoveryReviewedBlocksRetry(t *testing.T) {
	state := NewRecoveryState()
	args := map[string]any{"path": "a.txt"}
	fp := RecoveryFingerprint("write_file", args)
	state.RecordFailure(Failure{Fingerprint: fp})

	// 手动标记为已复核
	state.Reviewed[fp] = struct{}{}

	decision := DecideRecovery("write_file", LevelWrite, args, state)

	if decision.Action != RecoveryReview {
		t.Fatalf("已复核应直接复核：%q", decision.Action)
	}
}

// 决策后指纹进入 reviewed。
func TestDecideRecoveryAddsToReviewed(t *testing.T) {
	state := NewRecoveryState()
	args := map[string]any{"path": "a.txt"}
	fp := RecoveryFingerprint("write_file", args)
	state.RecordFailure(Failure{Fingerprint: fp})
	state.RecordFailure(Failure{Fingerprint: fp})

	DecideRecovery("write_file", LevelWrite, args, state)

	if _, ok := state.Reviewed[fp]; !ok {
		t.Fatal("应加入 reviewed")
	}

	// 再次决策仍是 review
	decision := DecideRecovery("write_file", LevelWrite, args, state)
	if decision.Action != RecoveryReview {
		t.Fatalf("应仍是 review：%q", decision.Action)
	}
}

func TestRecoveryDecisionDict(t *testing.T) {
	decision := RecoveryDecision{
		Action: RecoveryReview,
		Kind:   FailureSameOperation,
		Reason: "原因",
	}

	dict := decision.Dict()
	if dict["action"] != RecoveryReview {
		t.Fatalf("action 不对：%v", dict)
	}
	if dict["kind"] != FailureSameOperation {
		t.Fatalf("kind 不对：%v", dict)
	}
}

func TestDescribeRecoveryDecision(t *testing.T) {
	desc := DescribeRecoveryDecision(RecoveryDecision{
		Action: RecoveryAllow, Kind: FailureNone, Reason: "ok",
	})

	if !strings.Contains(desc, "allow") {
		t.Fatalf("应含 action：%q", desc)
	}
	if !strings.Contains(desc, "none") {
		t.Fatalf("应含 kind：%q", desc)
	}
}

// ---------- 端到端 ----------

// 完整的失败恢复链路。
func TestRecoveryEndToEnd(t *testing.T) {
	state := NewRecoveryState()
	args := map[string]any{"path": "target.txt", "content": "data"}

	// 1. 首次调用：没有失败记录，允许
	decision := DecideRecovery("write_file", LevelWrite, args, state)
	if decision.Action != RecoveryAllow {
		t.Fatalf("首次应允许：%q", decision.Action)
	}

	// 2. 执行失败
	state.RecordFailure(Failure{
		Fingerprint: RecoveryFingerprint("write_file", args),
		ToolName:    "write_file",
		Level:       LevelWrite,
		Reason:      "permission denied",
	})

	// 3. 同操作重试一次：允许
	decision = DecideRecovery("write_file", LevelWrite, args, state)
	if decision.Action != RecoveryAllow {
		t.Fatalf("安全重试应允许：%q", decision.Action)
	}

	// 4. 又失败
	state.RecordFailure(Failure{
		Fingerprint: RecoveryFingerprint("write_file", args),
		Reason:      "permission denied",
	})

	// 5. 再试：要求复核
	decision = DecideRecovery("write_file", LevelWrite, args, state)
	if decision.Action != RecoveryReview {
		t.Fatalf("预算用完应复核：%q", decision.Action)
	}

	// 6. 换做法：改参数后允许
	newArgs := map[string]any{"path": "other.txt", "content": "data"}
	decision = DecideRecovery("write_file", LevelWrite, newArgs, state)
	if decision.Action != RecoveryAllow {
		t.Fatalf("换做法应允许：%q", decision.Action)
	}

	// 7. 成功后清空
	state.RecordSuccess()
	decision = DecideRecovery("write_file", LevelWrite, args, state)
	if decision.Kind != FailureNone {
		t.Fatalf("成功后应是 none：%q", decision.Kind)
	}
}

// 写入声明与恢复的配合：声明冲突不该消耗恢复预算。
func TestClaimAndRecoveryTogether(t *testing.T) {
	claimer := NewWriteClaimer()
	state := NewRecoveryState()
	args := map[string]any{"path": "shared.txt"}

	// 1. 声明成功
	ok, _ := claimer.Claim("shared.txt", "task-1", 0)
	if !ok {
		t.Fatal("应声明成功")
	}

	// 2. 另一个任务声明失败
	ok, holder := claimer.Claim("shared.txt", "task-2", 0)
	if ok {
		t.Fatal("应失败")
	}
	if holder != "task-1" {
		t.Fatalf("持有者不对：%q", holder)
	}

	// 3. 但那个失败不该进入恢复状态——它是前置检查，
	//    不是工具执行失败
	if state.LastFailure != nil {
		t.Fatal("声明冲突不该进恢复状态")
	}

	// 4. 首次调用仍允许
	decision := DecideRecovery("write_file", LevelWrite, args, state)
	if decision.Action != RecoveryAllow {
		t.Fatalf("应允许：%q", decision.Action)
	}
}
