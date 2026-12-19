package agentgoal

import (
	"strings"
	"testing"
)

// repeatReport 造一个"每轮都欠同样东西"的判据：只有 answered 未满足。
func repeatReport() Report {
	return Report{
		Outcome: Incomplete,
		Reasons: []string{"answered: no answer was produced"},
	}
}

// 欠项完全不变时，续跑必须在 MaxRepeatRounds 轮内停住。
//
// 这是 2026-12 那次"无限刷「本轮未完成」"的直接回归测试：修前会一路
// 烧到 DefaultGoalRounds（20）轮才停。
func TestAdvanceStopsWhenNothingChanges(t *testing.T) {
	goal := NewGoal("g", "s", "desc", 0)
	rounds := 0
	for {
		advanced, cont := Advance(goal, repeatReport(), int64(rounds))
		goal = advanced
		rounds++
		if !cont {
			break
		}
		if rounds > 50 {
			t.Fatalf("欠项不变却仍在续跑：已 %d 轮", rounds)
		}
	}
	if rounds != MaxRepeatRounds {
		t.Fatalf("应在第 %d 轮停下，实际 %d 轮", MaxRepeatRounds, rounds)
	}
	if goal.Status != GoalBlocked {
		t.Fatalf("status=%v，期望 blocked", goal.Status)
	}
	if !strings.Contains(goal.LastReason, "no progress") {
		t.Fatalf("终止原因要说清是「没有进展」：%q", goal.LastReason)
	}
	// 原因里要有具体欠项，用户才知道该补什么。
	if !strings.Contains(goal.LastReason, "no answer was produced") {
		t.Fatalf("终止原因要带上具体欠项：%q", goal.LastReason)
	}
}

// 每轮欠项都在减少（有进展）时不能误杀。
func TestAdvanceKeepsGoingWhileProgressIsMade(t *testing.T) {
	goal := NewGoal("g", "s", "desc", 0)
	pending := []string{"a", "b", "c", "d", "e", "f"}

	rounds := 0
	for {
		report := Report{
			Outcome: Incomplete,
			Reasons: []string{"goal-progress: " + strings.Join(pending, ",")},
			Pending: append([]string(nil), pending...),
		}
		advanced, cont := Advance(goal, report, int64(rounds))
		goal = advanced
		rounds++
		if !cont {
			break
		}
		// 每轮完成一项：欠项在变，说明续跑有效。
		if len(pending) > 0 {
			pending = pending[1:]
		}
		if rounds > 40 {
			t.Fatalf("有进展时不该被 repeat 上限误杀：已 %d 轮", rounds)
		}
	}
	// 欠项清空后 outcome 仍为 Incomplete（因为 reasons 还写着），
	// 但只要持续有进展就会跑到轮数预算——这里只要求它明显超过 MaxRepeatRounds。
	if rounds <= MaxRepeatRounds {
		t.Fatalf("有进展时过早终止：%d 轮", rounds)
	}
}

// 子目标推进等同于进展：应重置欠项指纹，续跑计数重新开始。
func TestBeginRoundResetsRepeatGuard(t *testing.T) {
	goal := NewGoal("g", "s", "desc", 0)
	goal, _ = Advance(goal, repeatReport(), 1)
	goal, _ = Advance(goal, repeatReport(), 2)
	if goal.RepeatRounds < 2 {
		t.Fatalf("应累计到 2 轮，实际 %d", goal.RepeatRounds)
	}

	goal = goal.SetItems([]SubGoalItem{{Content: "换一个新子目标", Status: "pending"}})
	if goal.RepeatReason != "" || goal.RepeatRounds != 0 {
		t.Fatalf("子目标推进后应重置指纹：reason=%q rounds=%d", goal.RepeatReason, goal.RepeatRounds)
	}
}

// 成功收尾不该留下"欠项"残留，否则下一次续跑会误判成没有进展。
func TestAdvanceCompletedClearsRepeat(t *testing.T) {
	goal := NewGoal("g", "s", "desc", 0)
	goal, _ = Advance(goal, repeatReport(), 1)
	advanced, cont := Advance(goal, Report{Outcome: Completed}, 2)
	if cont {
		t.Fatal("completed 不该续跑")
	}
	if advanced.Status != GoalCompleted {
		t.Fatalf("status=%v", advanced.Status)
	}
}

// 改动数在涨 = 还有真活儿在做：欠项文字没变也不能判定"没有进展"。
//
// 没有这条，模型连续几轮真实改代码但没写总结时会被误杀在第 3 轮。
func TestMutationsCountAsProgress(t *testing.T) {
	goal := NewGoal("g", "s", "desc", 0)
	for round := 1; round <= 8; round++ {
		report := repeatReport()
		report.Mutations = round
		var cont bool
		goal, cont = Advance(goal, report, int64(round))
		if !cont {
			t.Fatalf("改动数在增长（第 %d 轮）时不该终止：%s", round, goal.LastReason)
		}
	}
	if goal.RepeatRounds > 1 {
		t.Fatalf("有进展时连续计数应被重置，实际 %d", goal.RepeatRounds)
	}
}

// 跨轮残留的连续计数必须在新提问开始时清掉。
//
// goal 在 Redis 里存 24h，上一轮停在第 2 轮"无进展"是常见情况；
// 不清的话，新提问的第 1 轮就会被算成第 3 轮而直接停。
func TestStartTurnClearsCarriedRepeatCount(t *testing.T) {
	goal := NewGoal("g", "s", "desc", 0)
	goal, _ = Advance(goal, repeatReport(), 1)
	goal, _ = Advance(goal, repeatReport(), 2)
	if goal.RepeatRounds != 2 {
		t.Fatalf("前置条件：应已累计 2 轮，实际 %d", goal.RepeatRounds)
	}

	fresh := goal.StartTurn()
	if fresh.RepeatRounds != 0 || fresh.RepeatReason != "" {
		t.Fatalf("新提问应清空连续计数：rounds=%d reason=%q", fresh.RepeatRounds, fresh.RepeatReason)
	}
	// 清空后第 1 轮不能立刻被判成"没有进展"。
	advanced, cont := Advance(fresh, repeatReport(), 3)
	if !cont {
		t.Fatalf("新提问第 1 轮不该直接终止：%s", advanced.LastReason)
	}
	if advanced.RepeatRounds != 1 {
		t.Fatalf("重新开始计数应为 1，实际 %d", advanced.RepeatRounds)
	}
}

// 指纹与欠项顺序无关：findings 排序漂移不能被当成"有进展"。
func TestOwedFingerprintIsOrderInsensitive(t *testing.T) {
	a := Report{Outcome: Incomplete, Reasons: []string{"x", "y"}, Unverified: []string{"f1", "f2"}}
	b := Report{Outcome: Incomplete, Reasons: []string{"y", "x"}, Unverified: []string{"f2", "f1"}}
	if owedFingerprint(a) != owedFingerprint(b) {
		t.Fatalf("顺序不同不应影响指纹：\n%s\n---\n%s", owedFingerprint(a), owedFingerprint(b))
	}
	c := Report{Outcome: Incomplete, Reasons: []string{"x"}}
	if owedFingerprint(a) == owedFingerprint(c) {
		t.Fatal("欠项不同必须产生不同指纹")
	}
}

// 带具体诊断的墙（verify-freeze / budget）应先于通用的 repeat 判断命中。
func TestSpecificWallsFireBeforeRepeatGuard(t *testing.T) {
	goal := NewGoal("g", "s", "desc", 0)
	report := Report{
		Outcome:    Incomplete,
		Reasons:    []string{"verified-changes: 1 change(s) were not followed by a successful verification"},
		Unverified: []string{"internal/foo.go"},
	}
	var lastReason string
	for i := 0; i < 10; i++ {
		advanced, cont := Advance(goal, report, int64(i))
		goal = advanced
		lastReason = goal.LastReason
		if !cont {
			break
		}
	}
	if !strings.Contains(lastReason, "unverified") && !strings.Contains(lastReason, "verification") {
		t.Fatalf("应给出 verify-freeze 的具体诊断，实际：%q", lastReason)
	}
	if strings.Contains(lastReason, "no progress") {
		t.Fatalf("具体诊断应优先于通用 repeat 判断：%q", lastReason)
	}
}
