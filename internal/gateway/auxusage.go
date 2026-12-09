package gateway

import (
	"context"
	"fmt"
	"github.com/JulyZ0/chiron-desktop/internal/textlimit"
	"log/slog"
)

// BudgetDeductor 从租户预算里扣 token。
//
// Python 侧从 gateway 对象上取 _budget 属性；Go 用接口注入。
type BudgetDeductor interface {
	Deduct(ctx context.Context, tenantID int64, tokens int) error
}

// TokenQuotaAdder 往租户/用户的用量账上累加 token。
type TokenQuotaAdder interface {
	Add(ctx context.Context, tenantID int64, userID string, tokens int) error
}

// AuxiliaryUsage 描述一次旁路调用的用量。
//
// 「旁路」指不是主对话的调用：标题生成、摘要、意图分类、embedding 等。
// 这些也要计费，否则账单会漏掉一大块。
type AuxiliaryUsage struct {
	Purpose      string
	Model        string
	InputTokens  int
	OutputTokens int
	CachedTokens int
	// TenantID 为 0 表示没有租户归属。
	TenantID int64
	UserID   string
}

// safeInt 把任意值转成非负整数。对应 auxiliary_usage.py:9 的 _int。
//
// 负数与非法值都归零：用量为负在账务上没有意义，留着会让余额反向增长。
func safeInt(value any) int {
	var parsed int
	switch typed := value.(type) {
	case int:
		parsed = typed
	case int64:
		parsed = int(typed)
	case float64:
		parsed = int(typed)
	case string:
		parsed = 0
	default:
		return 0
	}
	if parsed > 0 {
		return parsed
	}
	return 0
}

// ObserveAuxiliaryUsage 记录一次旁路调用的用量，返回实际入账的 token 数。
//
// 对应 auxiliary_usage.py:51 的 observe_auxiliary_usage。四条规则：
//  1. input+output 为 0 时直接返回 0，什么都不做
//  2. **只有 tenantID != 0 时 token 才计入 recorded**——没有租户归属的用量
//     记在日志里可查，但不能进账（否则谁的账都不对）
//  3. budget / quota 任一失败都只记警告，不返回错误：旁路计量的可用性
//     不该拖累旁路调用本身
//  4. 两个组件都可以为 nil——单实例部署没有配额系统时也能调用
//
// 返回值是入账的 token 数（未入账则为 0）。
func ObserveAuxiliaryUsage(
	ctx context.Context,
	usage AuxiliaryUsage,
	budget BudgetDeductor,
	quota TokenQuotaAdder,
) int {
	tokens := safeInt(usage.InputTokens) + safeInt(usage.OutputTokens)
	if tokens <= 0 {
		return 0
	}

	recorded := 0

	if budget != nil {
		if err := budget.Deduct(ctx, usage.TenantID, tokens); err != nil {
			slog.Warn("auxiliary usage: budget deduct failed",
				"purpose", usage.Purpose,
				"tenant", usage.TenantID,
				"err", truncateReason(err.Error(), 160))
		} else if usage.TenantID != 0 {
			recorded = tokens
		}
	}

	if quota != nil {
		if err := quota.Add(ctx, usage.TenantID, usage.UserID, tokens); err != nil {
			slog.Warn("auxiliary usage: token quota add failed",
				"purpose", usage.Purpose,
				"tenant", usage.TenantID,
				"err", truncateReason(err.Error(), 160))
		}
	}

	if recorded > 0 {
		slog.Info("auxiliary usage recorded",
			"purpose", usage.Purpose,
			"model", valueOrDash(usage.Model),
			"tokens", tokens,
			"in", safeInt(usage.InputTokens),
			"out", safeInt(usage.OutputTokens),
			"cached", safeInt(usage.CachedTokens),
			"tenant", usage.TenantID)
	}
	return recorded
}

func truncateReason(text string, limit int) string {
	if limit <= 0 || len(text) <= limit {
		return text
	}
	return textlimit.Bytes(text, limit)
}

func valueOrDash(value string) string {
	if value == "" {
		return "-"
	}
	return value
}

// AuxiliaryPurpose 是常见的旁路用途名。集中定义避免各处拼写不一致导致统计分裂。
const (
	PurposeTitleGeneration = "title_generation"
	PurposeSummarize       = "summarize"
	PurposeIntentClassify  = "intent_classify"
	PurposeEmbedding       = "embedding"
)

// ValidatePurpose 检查用途名是否规范（非空且不含空白）。
func ValidatePurpose(purpose string) error {
	if purpose == "" {
		return fmt.Errorf("gateway: 旁路用途名不能为空")
	}
	for _, r := range purpose {
		if r == ' ' || r == '\t' || r == '\n' {
			return fmt.Errorf("gateway: 旁路用途名不能含空白：%q", purpose)
		}
	}
	return nil
}
