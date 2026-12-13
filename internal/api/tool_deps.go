package api

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/agent"
	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/gateway"
	"github.com/JulyZ0/chiron-desktop/internal/llm"
	"github.com/JulyZ0/chiron-desktop/internal/tools"
)

// buildToolDeps 装配执行器的可选依赖。
//
// 只填当前能确定实现的项；其余字段保持 nil，对应工具返回结构化错误，
// 而不是 panic 或伪装成功。后续（记忆/知识库/技能/媒体）在这里继续填。
func buildToolDeps(ctx context.Context, root, sessionID, userID, tenant string, handle *agent.RunHandle, chatTurn agent.ChatTurnFunc, chat llm.ChatCaller, runner agent.ToolRunner, model string) *tools.Deps {
	deps := &tools.Deps{SessionID: sessionID}

	deps.ReadResult = func(ref string, offset, limit int) (map[string]any, error) {
		return tools.ReadStoredResult(root, sessionID, ref, offset, limit)
	}
	deps.ReadArchive = func(ref string, offset, limit int) (map[string]any, error) {
		return tools.ReadArchivedMessage(root, ref, offset, limit)
	}

	// 单次模型调用：best_of_n 的候选生成/评判、工作流工具、file_analyzer 都靠它。
	if chat != nil {
		deps.Chat = func(ctx context.Context, system, user, model string, maxTokens int) (string, error) {
			response := chat.Chat(ctx, gateway.ChatRequest{
				Messages: []any{
					map[string]any{"role": "system", "content": system},
					map[string]any{"role": "user", "content": user},
				},
				Model:     model,
				MaxTokens: maxTokens,
				TenantID:  toolTenantID(ctx),
			})
			if response.ErrorCode != "" {
				return "", fmt.Errorf("%s: %s", response.ErrorCode, response.Message)
			}
			if strings.TrimSpace(response.Content) == "" && response.Message != "" {
				return "", errors.New(response.Message)
			}
			return response.Content, nil
		}
		deps.PM = pmGatewayProvider(chat, model, tenant)
	}

	// ask_user：问题本身通过 `tool_call` 事件送到前端（OnToolCall 已带上
	// name=ask_user 与 arguments），这里只负责等待 `/v1/agent/answer`。
	if handle != nil {
		deps.AskUser = func(ctx context.Context, question string, options []string) (string, error) {
			toolCallID := tools.ToolCallIDFromContext(ctx)
			if strings.TrimSpace(toolCallID) == "" {
				return "", errors.New("ask_user requires a tool call id")
			}
			_ = question
			_ = options
			return handle.AwaitAnswer(ctx, toolCallID)
		}
	}

	// 子代理生命周期：查询/重跑/恢复都落在同一张 subagent_runs 上。
	deps.Subagents = &subagentToolStore{
		sessionID: sessionID,
		tenant:    tenant,
		userID:    userID,
		chat:      chatTurn,
		runner:    runner,
	}

	// 长期记忆与知识库：都按租户 + 用户收敛。
	deps.Memory = &memoryToolStore{tenant: tenant, userID: userID}
	deps.Knowledge = &knowledgeToolStore{tenant: tenant, userID: userID}

	// 技能：安装写共享根（`<数据目录>/skills`，与技能页 `/v1/skills` 同源），
	// 读的时候再叠上工作区的 `<workspace>/.chiron/skills`。
	skills := &skillToolStore{root: root, shared: skillDataRoot(), tenant: tenant, userID: userID, runner: runner}
	if chatTurn != nil {
		skills.chat = func(ctx context.Context, system, user string) (string, error) {
			turn, err := chatTurn(ctx, []map[string]any{
				{"role": "system", "content": system},
				{"role": "user", "content": user},
			})
			if err != nil {
				return "", err
			}
			return turn.Content, nil
		}
	}
	deps.Skills = skills
	deps.UseCapability = capabilityFromSkills(skills, sharedMCPRegistry(ctx, root))

	// 媒体：图片/视频走现有对话网关（多模态消息），音频/图像生成走
	// OpenAI 兼容端点（CHIRON_MEDIA_* 或 OPENAI_*）；缺密钥时返回结构化错误。
	deps.Media = &mediaToolStore{root: root}
	if chat != nil {
		vision := visionBackend(chat, model)
		deps.Vision = vision
		deps.VideoAnalyze = videoAnalyzeBackend(vision)
	}
	mediaHTTP := newMediaHTTPConfig(root)
	deps.Transcribe = mediaHTTP.Transcribe
	deps.Speech = mediaHTTP.Speech
	deps.ImageGen = mediaHTTP.ImageGen

	// 把结果存储留给上层（spill）使用。
	return deps
}

// toolTenantID 从请求 ctx 取租户（没有 claims 时为 0，由编排器按默认处理）。
func toolTenantID(ctx context.Context) int64 {
	if claims := auth.GetClaims(ctx); claims != nil {
		return int64(claims.TenantID)
	}
	return 0
}

// archiveToolHistory 把压缩前的历史写入 workspace 存档。
func archiveToolHistory(root, sessionID, text string) (string, bool) {
	_ = sessionID
	ref := fmt.Sprintf("ar_%d", time.Now().UnixNano())
	if err := tools.WriteArchiveText(root, ref, text); err != nil {
		return "", false
	}
	return ref, true
}

// spillToolResult 把超长工具结果落盘，返回可被 read_tool_result 读取的引用。
func spillToolResult(root, sessionID, callID, text string) (string, bool) {
	token := sanitizeRefToken(callID)
	if token == "" {
		token = fmt.Sprintf("%d", time.Now().UnixNano())
	}
	ref := "sp_" + token
	if len(ref) > 64 {
		ref = ref[:64]
	}
	if tools.FileResultStore(root, sessionID)(sessionID, ref, text) {
		return ref, true
	}
	return "", false
}

// sanitizeRefToken 只保留引用允许的字符。
func sanitizeRefToken(raw string) string {
	var builder strings.Builder
	for _, char := range raw {
		switch {
		case char >= 'a' && char <= 'z',
			char >= 'A' && char <= 'Z',
			char >= '0' && char <= '9',
			char == '_' || char == '-':
			builder.WriteRune(char)
		}
		if builder.Len() >= 56 {
			break
		}
	}
	return builder.String()
}
