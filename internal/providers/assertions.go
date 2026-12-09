package providers

import (
	"github.com/JulyZ0/chiron-desktop/internal/gateway"
)

// 编译期确认 OpenAIProvider 满足 gateway.LLMProvider。
var _ gateway.LLMProvider = (*OpenAIProvider)(nil)
