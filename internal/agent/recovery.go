package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
)

// 恢复的常量。对应 recovery.py:9-11。
const (
	// SafeRetryBudget 是同一操作允许的安全重试次数。
	//
	// **1**：失败一次后可以原地再试一次（可能是瞬时故障），
	// 第二次还失败就必须换做法——同样的输入再跑一遍
	// 得到同样结果的概率极高。
	SafeRetryBudget = 1
	// FailureFingerprintChars 是指纹的截断长度。
	//
	// 16 个十六进制字符 = 64 位，碰撞概率可以忽略。
	FailureFingerprintChars = 16
)

// ReadOnlyLevels 是只读等级。
//
// 只读操作重试永远安全——它不改变任何状态。
var ReadOnlyLevels = map[string]struct{}{
	LevelRead: {},
}

// RecoveryAction 是恢复决策的三种动作。
const (
	// RecoveryAllow 表示允许执行。
	RecoveryAllow = "allow"
	// RecoveryReview 表示需要人工复核。
	RecoveryReview = "review"
	// RecoveryDeny 表示拒绝。
	RecoveryDeny = "deny"
)

// FailureKind 是失败与当前操作的关系。
const (
	// FailureNone 表示没有相关失败。
	FailureNone = "none"
	// FailureSameOperation 表示是同一次操作。
	FailureSameOperation = "same-operation"
	// FailureDifferentOperation 表示是不同操作。
	FailureDifferentOperation = "different-operation"
	// FailureExpandedScope 表示扩大了范围。
	FailureExpandedScope = "expanded-scope"
)

// IsRepeat 判断是否是同一次操作的重试。
func IsRepeatFailure(kind string) bool {
	return kind == FailureSameOperation
}

// Failure 是一次失败的记录。对应 Failure。
type Failure struct {
	Fingerprint string
	ToolName    string
	Level       string
	Reason      string
}

// RecoveryDecision 是一次恢复决策。对应 Decision。
type RecoveryDecision struct {
	Action string
	Kind   string
	Reason string
}

// Dict 转成对外字典。
func (d RecoveryDecision) Dict() map[string]any {
	return map[string]any{
		"action": d.Action,
		"kind":   d.Kind,
		"reason": d.Reason,
	}
}

// RecoveryState 是恢复状态。对应 RecoveryState。
type RecoveryState struct {
	LastFailure *Failure
	RetriesUsed int
	// Reviewed 是已经复核过的指纹。
	//
	// **这个集合的意义**：同一个失败重复出现时不要反复追问用户，
	// 问过一次之后就当「已知晓」，直接走同一决策。
	Reviewed map[string]struct{}
}

// NewRecoveryState 返回一个空状态。
func NewRecoveryState() *RecoveryState {
	return &RecoveryState{Reviewed: map[string]struct{}{}}
}

// RecordFailure 记录一次失败。
//
// 对应 record_failure。**同指纹才累加**：换了一个操作
// （指纹不同）说明调用方在改做法，重试预算应该重置。
func (s *RecoveryState) RecordFailure(failure Failure) {
	if s == nil {
		return
	}
	if s.LastFailure != nil && s.LastFailure.Fingerprint == failure.Fingerprint {
		s.RetriesUsed++
	} else {
		s.RetriesUsed = 0
	}
	s.LastFailure = &failure
}

// RecordSuccess 记录一次成功，清空状态。
func (s *RecoveryState) RecordSuccess() {
	if s == nil {
		return
	}
	s.LastFailure = nil
	s.RetriesUsed = 0
}

// RecoveryFingerprint 计算操作的指纹。
//
// 对应 fingerprint。**键排序保证确定性**：同样的参数
// 不同序列化顺序必须得到同一指纹，否则「同一次操作」
// 永远判不出来，重试预算也就永远不生效。
func RecoveryFingerprint(toolName string, args map[string]any) string {
	var normalized string
	if args == nil {
		normalized = "{}"
	} else {
		encoded, err := marshalCanonical(args)
		if err != nil {
			normalized = fmt.Sprint(args)
		} else {
			normalized = encoded
		}
	}

	raw := toolName + "\x00" + normalized
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])[:FailureFingerprintChars]
}

// DecideRecovery 决定失败之后该怎么做。
//
// 对应 decide。**四道分支，顺序不可换**：
//
//  1. 只读等级 → ALLOW（重试永远安全）
//  2. 没有失败记录 → ALLOW
//  3. **指纹不同 → ALLOW**（换了做法，之前的失败不适用）
//  4. 预算内且未复核 → ALLOW（安全重试 #1）
//  5. 其他 → REVIEW
//
// 第 3 条是这套机制的关键：它鼓励「换个做法」而不是
// 「同一个命令再跑一遍」。改了一个参数就是新操作，
// 值得再试。
func DecideRecovery(toolName, level string, args map[string]any, state *RecoveryState) RecoveryDecision {
	if _, isReadOnly := ReadOnlyLevels[level]; isReadOnly {
		return RecoveryDecision{
			Action: RecoveryAllow,
			Kind:   FailureNone,
			Reason: "read-only action: retry is safe",
		}
	}

	if state == nil {
		return RecoveryDecision{
			Action: RecoveryAllow,
			Kind:   FailureNone,
			Reason: "no active failure to recover from",
		}
	}

	last := state.LastFailure
	if last == nil {
		return RecoveryDecision{
			Action: RecoveryAllow,
			Kind:   FailureNone,
			Reason: "no active failure to recover from",
		}
	}

	fingerprintValue := RecoveryFingerprint(toolName, args)
	if fingerprintValue != last.Fingerprint {
		return RecoveryDecision{
			Action: RecoveryAllow,
			Kind:   FailureDifferentOperation,
			Reason: "a different operation was proposed (previous failure does not apply)",
		}
	}

	_, alreadyReviewed := state.Reviewed[fingerprintValue]
	if state.RetriesUsed < SafeRetryBudget && !alreadyReviewed {
		return RecoveryDecision{
			Action: RecoveryAllow,
			Kind:   FailureSameOperation,
			Reason: fmt.Sprintf("safe retry #%d of the same failed operation",
				state.RetriesUsed+1),
		}
	}

	if state.Reviewed == nil {
		state.Reviewed = map[string]struct{}{}
	}
	state.Reviewed[fingerprintValue] = struct{}{}

	return RecoveryDecision{
		Action: RecoveryReview,
		Kind:   FailureSameOperation,
		Reason: "the same operation already failed and its retry budget is spent — " +
			"change the approach (previous failure: " +
			truncateRunes(last.Reason, 160) + ")",
	}
}

// DescribeRecoveryDecision 返回决策的一行描述。
func DescribeRecoveryDecision(decision RecoveryDecision) string {
	return fmt.Sprintf("recovery %s (%s): %s",
		decision.Action, decision.Kind, decision.Reason)
}
