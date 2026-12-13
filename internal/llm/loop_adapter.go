package llm

import (
	"context"
	"errors"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/agent"
	"github.com/JulyZ0/chiron-desktop/internal/gateway"
	"github.com/JulyZ0/chiron-desktop/internal/tools"
)

// 把「编排器」与「工具执行器」适配成代理循环需要的两个接口。
//
// 分层的原因：`internal/agent.RunLoop` 只认 `ChatTurnFunc` 与 `ToolRunner`
// （见 agent/loop.go 的注释）。本文件是**唯一**做跨包翻译的地方：
//
//	gateway.ChatResponse.ToolCalls → agent.ToolCallRequest
//	tools.Executor.Execute         → agent.ToolRunner
//
// 这样 `internal/agent` 不依赖 gateway/tools，`internal/api` 也不用手写翻译。

// ChatCaller 是"能发一次对话请求"的最小能力（`*gateway.Orchestrator` 满足它）。
//
// 用接口而不是直接写 `*gateway.Orchestrator`：编排器是个大对象（provider、熔断、
// 限流、缓存都在里面），测试里想要一个可控的假实现不该被迫构造它。
type ChatCaller interface {
	Chat(ctx context.Context, req gateway.ChatRequest) gateway.ChatResponse
}

// ChatTurnOptions 是适配层的固定参数。
type ChatTurnOptions struct {
	// Model 是模型名（空表示让编排器按路由决定）。
	Model string
	// TenantID 用于路由与限流。
	TenantID int64
	// Tools 是暴露给模型的工具声明（`catalog.ToOpenAITools()` 的产物）。
	Tools []map[string]any
	// MaxTokens / Temperature 透传；0 表示用 provider 默认。
	MaxTokens   int
	Temperature float64
}

// ChatTurnAdapter 把编排器包装成 `agent.ChatTurnFunc`。
//
// 失败处理：编排器返回的 `ChatResponse` 用 `ErrorCode` 表达错误（它是
// "永远返回结构体"的形态），这里必须把它**转成 Go error**——否则循环会把
// 一次失败的调用当成"模型说了空话"，然后带着空 assistant 轮继续跑，
// 用户看到的是"模型突然不吭声了"。
func ChatTurnAdapter(caller ChatCaller, opts ChatTurnOptions) agent.ChatTurnFunc {
	return func(ctx context.Context, messages []map[string]any) (agent.ChatTurn, error) {
		if caller == nil {
			return agent.ChatTurn{}, errors.New("chat caller is nil")
		}
		request := gateway.ChatRequest{
			Messages:    toAnyMessages(messages),
			Model:       opts.Model,
			TenantID:    opts.TenantID,
			MaxTokens:   opts.MaxTokens,
			Temperature: opts.Temperature,
			Tools:       opts.Tools,
		}
		response := caller.Chat(ctx, request)
		if code := strings.TrimSpace(response.ErrorCode); code != "" {
			detail := strings.TrimSpace(response.Message)
			if detail == "" {
				detail = code
			}
			return agent.ChatTurn{}, errors.New(code + ": " + detail)
		}
		return agent.ChatTurn{
			Content:   response.Content,
			ToolCalls: toToolCallRequests(response.ToolCalls),
		}, nil
	}
}

// ExecutorToolRunner 把 `tools.Executor` 包装成 `agent.ToolRunner`。
func ExecutorToolRunner(executor *tools.Executor) agent.ToolRunner {
	return &executorToolRunner{executor: executor}
}

type executorToolRunner struct{ executor *tools.Executor }

func (r *executorToolRunner) Run(ctx context.Context, name string,
	args map[string]any) (map[string]any, error) {

	if r.executor == nil {
		return nil, errors.New("tool executor is nil")
	}
	// 循环可能被取消；已经取消就别再开一个新进程/写文件。
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// 把 loop 的工具调用 id 转成 tools 包认识的 ctx 值：
	// ask_user 靠它把等待的回答与这次调用对上。
	if id := agent.ToolCallIDFromContext(ctx); id != "" {
		ctx = tools.WithToolCallID(ctx, id)
	}
	return r.executor.ExecuteContext(ctx, name, args)
}

// toAnyMessages 把 `[]map[string]any` 转成编排器要的 `[]any`。
//
// 逐条浅拷贝：编排器可能会给消息补字段（缓存标记等），直接传原 map
// 会把副作用带进调用方的历史里。
func toAnyMessages(messages []map[string]any) []any {
	out := make([]any, 0, len(messages))
	for _, message := range messages {
		copied := make(map[string]any, len(message))
		for key, value := range message {
			copied[key] = value
		}
		out = append(out, copied)
	}
	return out
}

// toToolCallRequests 转换工具调用。
func toToolCallRequests(calls []gateway.ToolCall) []agent.ToolCallRequest {
	if len(calls) == 0 {
		return nil
	}
	out := make([]agent.ToolCallRequest, 0, len(calls))
	for _, call := range calls {
		out = append(out, agent.ToolCallRequest{
			ID:        call.ID,
			Name:      call.Name,
			Arguments: call.Arguments,
		})
	}
	return out
}
