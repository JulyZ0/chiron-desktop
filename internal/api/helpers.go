package api

import (
	"time"

	"github.com/google/uuid"
)

// 创建智能体时的默认配置。
//
// **与 `agent` 包的同名常量值不同，且这是对的**：
//
//	api:DefaultMaxOutputTokens   = 8192  ← 创建时写入的默认值
//	agent:DefaultMaxOutputTokens = 0     ← 窗口元数据查不到时的哨兵
//
// 8192 是一个**实际可用的输出上限**，会被写进 agent 的配置。
// 而 agent 包那个 0 表示「不限制，让 provider 自己决定」——那是一个
// 哨兵值，不是配置。
//
// 两个值在数据流上是有序的：api 先用 8192 建配置，agent 层只有在
// 配置缺失时才用 0。把任一处改成另一处的值都会破坏这个语义。
const (
	DefaultAgentTimeout    = 300 * time.Second
	DefaultMaxTurns        = 40
	DefaultMaxOutputTokens = 8192
)

// nullableStr 把空串转成 nil 指针。
//
// 用途：JSON 里的 `omitempty` 对 `*string` 需要 nil 才能真正省略，
// 而数据库列读出来的空串需要显式转 nil。
func nullableStr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// newUUID 生成一个 UUID v4。
func newUUID() string {
	return uuid.New().String()
}
