package tools

import (
	"context"
)

// 工具的上下文依赖（P8 接线）。
//
// 为什么用函数/接口注入而不是让 tools 直接 import api/db：
// 执行器是最底层，api 依赖它；反向依赖会形成循环。这里只声明
// **行为契约**，由 api 层用全局 DB、运行句柄、网关与技能扫描器实现。
//
// 所有字段都允许为 nil：未装配时对应工具返回结构化错误，而不是 panic
// （本地 CLI 或测试里只装了文件工具是正常场景）。

// toolCallIDKey 把当前工具调用 id 放进 ctx。
//
// `ask_user` 需要它来和 `/v1/agent/answer` 的回答对齐；执行器本身
// 不产生 id，由 agent.RunLoop 在调用 runner 前写入。
type toolCallIDKey struct{}

// WithToolCallID 返回携带 tool_call_id 的 ctx。
func WithToolCallID(ctx context.Context, id string) context.Context {
	if id == "" {
		return ctx
	}
	return context.WithValue(ctx, toolCallIDKey{}, id)
}

// ToolCallIDFromContext 读取当前工具调用 id。
func ToolCallIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	value, _ := ctx.Value(toolCallIDKey{}).(string)
	return value
}

// SubagentStore 是子代理运行记录的查询与重跑入口。
type SubagentStore interface {
	List(ctx context.Context, limit int) (map[string]any, error)
	Read(ctx context.Context, runID string, includeSteps bool, maxSteps int) (map[string]any, error)
	Rerun(ctx context.Context, runID, taskOverride string) (map[string]any, error)
	Resume(ctx context.Context, runID, instruction string, atStep int) (map[string]any, error)
}

// MemoryStore 是长期记忆的读写入口（user_memory_entries / profile）。
type MemoryStore interface {
	Remember(ctx context.Context, key, value, slot string) (map[string]any, error)
	Recall(ctx context.Context, query, slot string) (map[string]any, error)
	Forget(ctx context.Context, key, slot string) (map[string]any, error)
	Search(ctx context.Context, query string, limit int) (map[string]any, error)
}

// KnowledgeStore 是知识库列表与检索入口。
type KnowledgeStore interface {
	List(ctx context.Context, query string, limit int) (map[string]any, error)
	Search(ctx context.Context, kbID, query string, topK int) (map[string]any, error)
}

// SkillStore 是技能扫描、安装与运行入口。
type SkillStore interface {
	List(ctx context.Context) (map[string]any, error)
	Discover(ctx context.Context, url string) (map[string]any, error)
	Install(ctx context.Context, url, inline, file string) (map[string]any, error)
	Run(ctx context.Context, name string, params map[string]any) (map[string]any, error)
	Generate(ctx context.Context, description, name string, install bool) (map[string]any, error)
}

// MediaStore 把生成/上传的媒体写入工作区媒体根。
type MediaStore interface {
	Create(ctx context.Context, name string, data []byte, mime string) (map[string]any, error)
}

// Deps 是执行器的可选能力装配。
type Deps struct {
	// SessionID 用于结果落盘按会话隔离，以及工具事件归属。
	SessionID string

	// ---- 会话 / 上下文 ----

	// AskUser 向用户提一个问题并等待回答（阻塞到回答或 ctx 结束）。
	AskUser func(ctx context.Context, question string, options []string) (string, error)
	// ReadResult 读取 spill 落盘的工具结果原文。
	ReadResult func(ref string, offset, limit int) (map[string]any, error)
	// ReadArchive 读取按 ref 归档的原始消息。
	ReadArchive func(ref string, offset, limit int) (map[string]any, error)
	// BestOfN 生成并评判多个候选答案。
	BestOfN func(ctx context.Context, task string, candidates []string, criteria string) (map[string]any, error)

	// ---- 子代理 ----

	Subagents SubagentStore

	// ---- 记忆 / 知识库 ----

	Memory    MemoryStore
	Knowledge KnowledgeStore

	// ---- 技能 ----

	Skills SkillStore

	// ---- 模型 ----

	// PM 是产品/工程文档工具的网关提供者。
	PM PMGatewayProvider
	// Chat 是通用单次对话（技能生成、工作流降级）。
	Chat func(ctx context.Context, system, user, model string, maxTokens int) (string, error)

	// ---- 媒体 / 多模态 ----

	Vision       func(ctx context.Context, imageURL, prompt, detail string) (string, error)
	Transcribe   func(ctx context.Context, audioURL, language, prompt string) (string, error)
	Speech       func(ctx context.Context, text, voice, format string, speed float64) (map[string]any, error)
	ImageGen     func(ctx context.Context, prompt, category string, width, height int) (map[string]any, error)
	VideoAnalyze func(ctx context.Context, path, prompt string) (map[string]any, error)
	Media        MediaStore

	// ---- 工具发现 / 能力 ----

	// UseCapability 调用一个已注册能力（MCP 工具、技能、zcode 命令）。
	UseCapability func(ctx context.Context, name string, args map[string]any) (map[string]any, error)
}

// sessionID 返回会话标识（空则用 "default"）。
func (d *Deps) sessionID() string {
	if d == nil {
		return "default"
	}
	if d.SessionID == "" {
		return "default"
	}
	return d.SessionID
}
