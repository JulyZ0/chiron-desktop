package api

import (
	"testing"
	"time"
)

// 创建智能体时的默认配置。
//
// **这三个值锁住是有理由的**：`DefaultMaxOutputTokens` 在 `agent` 包里
// 有一个同名常量（值为 0，表示「不限制」）。两个值语义不同且有序——
// 这里 8192 是创建时写入的配置，`agent` 那个 0 是配置缺失时的哨兵。
//
// 把这里改成 0 会让所有新建的 agent 都得到「不限制」，而 provider
// 的默认值通常远大于 8192——那是**成本失控**，不是配置简化。
func TestAgentDefaults(t *testing.T) {
	if DefaultMaxOutputTokens != 8192 {
		t.Fatalf("输出上限默认值应保持 8192：%d"+
			"（改成 0 会让 provider 自己决定，成本不可控）", DefaultMaxOutputTokens)
	}
	if DefaultMaxTurns != 40 {
		t.Fatalf("最大轮次默认值应保持 40：%d", DefaultMaxTurns)
	}
	if DefaultAgentTimeout != 300*time.Second {
		t.Fatalf("超时默认值应保持 300s：%v", DefaultAgentTimeout)
	}
}

// **两个同名常量的值必须不同**。
//
// 这个测试不在 `agent` 包里（那会引入循环依赖），但它锁住的是同一件
// 事：`api` 侧的 8192 不能被「统一」成 `agent` 侧的 0。
func TestMaxOutputTokensNotSentinel(t *testing.T) {
	// **0 是 agent 包的哨兵值，不是这里的配置值**
	if DefaultMaxOutputTokens == 0 {
		t.Fatal("这里必须是实际配置值，不能是 0（哨兵）")
	}
	// **必须是一个可用的输出上限**
	if DefaultMaxOutputTokens < 256 {
		t.Fatalf("应大于 agent 包的最小可接受值 256：%d", DefaultMaxOutputTokens)
	}
}
