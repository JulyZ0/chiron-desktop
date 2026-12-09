package gateway

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestDefaultReserveTTL(t *testing.T) {
	// 对应 budget_reserve.py 的 ttl_seconds=86400。
	// 24h：进程崩在 reserve 与 commit 之间时，reserved 会被永久占住，
	// 该租户当月剩余时间都显得「预算不够」。TTL 让这个泄漏自动回收。
	if DefaultReserveTTL != 24*time.Hour {
		t.Fatalf("默认 TTL 应为 24h，实际 %v", DefaultReserveTTL)
	}
}

func TestReserveUnlimited(t *testing.T) {
	// tenant 0：不预扣但仍返回凭据，让调用方统一处理
	reservation, err := ReserveBudget(context.Background(), NewTokenBudget(nil, nil), 0, 1000, 0)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if reservation == nil || !reservation.Unlimited {
		t.Fatalf("应返回 unlimited 凭据，实际 %+v", reservation)
	}

	// 预估为 0：同上
	reservation, err = ReserveBudget(context.Background(), NewTokenBudget(nil, nil), 7, 0, 0)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if reservation == nil || !reservation.Unlimited {
		t.Fatalf("预估值 0 应返回 unlimited，实际 %+v", reservation)
	}
}

// 没有 limit 时 Redis 侧返回 unlimited。
func TestReserveNoLimit(t *testing.T) {
	rdb := newFakeRedis()
	budget := NewTokenBudget(rdb, nil)

	reservation, err := ReserveBudget(context.Background(), budget, 7, 1000, 0)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if reservation == nil || !reservation.Unlimited {
		t.Fatalf("无 limit 应为 unlimited，实际 %+v", reservation)
	}
}

func TestReserveAndCommit(t *testing.T) {
	rdb := newFakeRedis()
	budget := NewTokenBudget(rdb, nil)
	ctx := context.Background()
	_ = budget.SetLimit(ctx, 7, 1000)

	reservation, err := ReserveBudget(ctx, budget, 7, 300, 0)
	if err != nil {
		t.Fatalf("预扣失败：%v", err)
	}
	if reservation == nil || reservation.Unlimited {
		t.Fatalf("应有预扣凭据，实际 %+v", reservation)
	}
	if reservation.Estimated != 300 {
		t.Fatalf("预估量不对：%d", reservation.Estimated)
	}
	if len(reservation.Token) != 32 {
		t.Fatalf("凭据应为 32 位 hex，实际 %d", len(reservation.Token))
	}

	// 预扣后 reserved 应被记上
	if got := ReservedTotal(ctx, budget, 7); got != 300 {
		t.Fatalf("已预扣应为 300，实际 %d", got)
	}

	// 实际用了 250：释放 300 的预扣，计入 250
	if err := CommitBudget(ctx, budget, reservation, 250); err != nil {
		t.Fatalf("结算失败：%v", err)
	}
	if got := ReservedTotal(ctx, budget, 7); got != 0 {
		t.Fatalf("结算后预扣应清零，实际 %d", got)
	}
	used, _ := budget.GetUsage(ctx, 7)
	if used != 250 {
		t.Fatalf("已用应为 250，实际 %d", used)
	}
}

// 预扣超过剩余额度时必须拒绝（返回 nil, nil 而不是 error）。
func TestReserveDenied(t *testing.T) {
	rdb := newFakeRedis()
	budget := NewTokenBudget(rdb, nil)
	ctx := context.Background()
	_ = budget.SetLimit(ctx, 7, 1000)

	reservation, err := ReserveBudget(ctx, budget, 7, 1500, 0)
	if err != nil {
		t.Fatalf("拒绝不该返回错误：%v", err)
	}
	if reservation != nil {
		t.Fatalf("应返回 nil 表示拒绝，实际 %+v", reservation)
	}
}

// 已有预扣应计入判断：不能只看 used。
func TestReserveCountsExistingReserved(t *testing.T) {
	rdb := newFakeRedis()
	budget := NewTokenBudget(rdb, nil)
	ctx := context.Background()
	_ = budget.SetLimit(ctx, 7, 1000)

	first, _ := ReserveBudget(ctx, budget, 7, 600, 0)
	if first == nil || first.Unlimited {
		t.Fatalf("第一次预扣应成功：%+v", first)
	}

	// 再预扣 600：600+600 > 1000 应拒绝
	second, err := ReserveBudget(ctx, budget, 7, 600, 0)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if second != nil {
		t.Fatalf("超出总额度应拒绝，实际 %+v", second)
	}

	// 释放第一笔后应能再预扣
	if err := ReleaseBudget(ctx, budget, first); err != nil {
		t.Fatalf("释放失败：%v", err)
	}
	third, _ := ReserveBudget(ctx, budget, 7, 600, 0)
	if third == nil || third.Unlimited {
		t.Fatalf("释放后应能预扣：%+v", third)
	}
}

// 释放不产生实际用量。
func TestReleaseDoesNotConsume(t *testing.T) {
	rdb := newFakeRedis()
	budget := NewTokenBudget(rdb, nil)
	ctx := context.Background()
	_ = budget.SetLimit(ctx, 7, 1000)

	reservation, _ := ReserveBudget(ctx, budget, 7, 400, 0)
	if err := ReleaseBudget(ctx, budget, reservation); err != nil {
		t.Fatalf("释放失败：%v", err)
	}

	if got := ReservedTotal(ctx, budget, 7); got != 0 {
		t.Fatalf("释放后预扣应清零，实际 %d", got)
	}
	used, _ := budget.GetUsage(ctx, 7)
	if used != 0 {
		t.Fatalf("释放不该产生用量，实际 %d", used)
	}
}

// 重复结算不该把 reserved 减成负数——那等于凭空放宽额度。
func TestSettleTwiceDoesNotGoNegative(t *testing.T) {
	rdb := newFakeRedis()
	budget := NewTokenBudget(rdb, nil)
	ctx := context.Background()
	_ = budget.SetLimit(ctx, 7, 1000)

	reservation, _ := ReserveBudget(ctx, budget, 7, 300, 0)
	_ = CommitBudget(ctx, budget, reservation, 100)
	// 第二次结算同一凭据
	_ = CommitBudget(ctx, budget, reservation, 100)

	if got := ReservedTotal(ctx, budget, 7); got < 0 {
		t.Fatalf("reserved 不该为负，实际 %d", got)
	}
}

// unlimited 凭据的结算走普通 deduct。
func TestCommitUnlimitedDeducts(t *testing.T) {
	rdb := newFakeRedis()
	budget := NewTokenBudget(rdb, nil)
	ctx := context.Background()
	_ = budget.SetLimit(ctx, 7, 1000)

	reservation := &Reservation{TenantID: 7, Unlimited: true}
	if err := CommitBudget(ctx, budget, reservation, 200); err != nil {
		t.Fatalf("结算失败：%v", err)
	}
	used, _ := budget.GetUsage(ctx, 7)
	if used != 200 {
		t.Fatalf("应直接扣减 200，实际 %d", used)
	}
	// 不产生预扣
	if got := ReservedTotal(ctx, budget, 7); got != 0 {
		t.Fatalf("不该有预扣，实际 %d", got)
	}
}

func TestCommitNilReservation(t *testing.T) {
	rdb := newFakeRedis()
	budget := NewTokenBudget(rdb, nil)
	if err := CommitBudget(context.Background(), budget, nil, 100); err != nil {
		t.Fatalf("nil 凭据不该报错：%v", err)
	}
	if err := ReleaseBudget(context.Background(), budget, nil); err != nil {
		t.Fatalf("nil 凭据不该报错：%v", err)
	}
}

// 负数实际用量按 0 处理。
func TestCommitNegativeActual(t *testing.T) {
	rdb := newFakeRedis()
	budget := NewTokenBudget(rdb, nil)
	ctx := context.Background()
	_ = budget.SetLimit(ctx, 7, 1000)

	reservation, _ := ReserveBudget(ctx, budget, 7, 300, 0)
	if err := CommitBudget(ctx, budget, reservation, -50); err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	used, _ := budget.GetUsage(ctx, 7)
	if used != 0 {
		t.Fatalf("负数应归零，实际 used=%d", used)
	}
	if got := ReservedTotal(ctx, budget, 7); got != 0 {
		t.Fatalf("预扣应已释放，实际 %d", got)
	}
}

func TestRandomTokenUnique(t *testing.T) {
	seen := map[string]struct{}{}
	for i := 0; i < 50; i++ {
		token, err := randomToken()
		if err != nil {
			t.Fatalf("生成失败：%v", err)
		}
		if len(token) != 32 {
			t.Fatalf("应为 32 位 hex，实际 %d", len(token))
		}
		if _, dup := seen[token]; dup {
			t.Fatal("凭据重复了")
		}
		seen[token] = struct{}{}
	}
}

func TestReservationString(t *testing.T) {
	got := Reservation{TenantID: 7, Estimated: 300, Unlimited: false}.String()
	for _, want := range []string{"tenant=7", "est=300", "unlimited=false"} {
		if !strings.Contains(got, want) {
			t.Errorf("应含 %q：%s", want, got)
		}
	}
}
