package api

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/JulyZ0/chiron-desktop/internal/broadcast"
	"github.com/JulyZ0/chiron-desktop/internal/gateway"
)

const (
	autoTitleCompareRunes = 120
	autoTitleInputRunes   = 2000
	autoTitleTimeout      = 20 * time.Second
)

func (h *SubmitHandler) maybeGenerateTitle(parent context.Context, sessionID, userID, firstUserMessage, model string) {
	if h == nil || h.sessionMgr == nil || sessionID == "" {
		return
	}
	// 两条路：优先 Go 本地的标题生成（P7-3），没接线时回退引擎。
	// 回退不是"兜底凑合"——在 gateway 的编排器还没在 Go 侧构造出来之前，
	// 这是让功能保持可用的唯一办法。
	if h.titleChat == nil && h.python == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), autoTitleTimeout)
	defer cancel()

	current, err := h.sessionMgr.GetSession(ctx, sessionID)
	if err != nil || current == nil {
		return
	}
	if !autoTitleEligible(current.Title, firstUserMessage) {
		return
	}

	assistant := ""
	if msgs, err := h.sessionMgr.GetMessages(ctx, sessionID, 20); err == nil {
		for _, m := range msgs {
			if m.Role == "assistant" && strings.TrimSpace(m.Content) != "" {
				assistant = m.Content
				break
			}
		}
	}

	title := ""
	if h.titleChat != nil {
		defaultModel := ""
		if h.titleModel != nil {
			defaultModel = h.titleModel()
		}
		result, genErr := gateway.GenerateSessionTitle(ctx, h.titleChat, defaultModel,
			gateway.TitleRequest{
				UserMessage:      firstUserMessage,
				AssistantMessage: assistant,
				Model:            model,
			})
		if genErr != nil {
			return
		}
		title = result.Title
	} else {
		body := map[string]string{
			"user_message":      truncateTitleRunes(firstUserMessage, autoTitleInputRunes),
			"assistant_message": truncateTitleRunes(assistant, autoTitleInputRunes),
			"model":             strings.TrimSpace(model),
		}
		var resp struct {
			Title string `json:"title"`
		}
		if err := h.python.PostJSON(ctx, "/v1/internal/session/title", body, &resp); err != nil {
			return
		}
		title = strings.TrimSpace(resp.Title)
	}
	if title == "" || title == current.Title {
		return
	}
	updated, err := h.sessionMgr.CompareAndSetTitle(ctx, sessionID, userID, current.Title, title)
	if err != nil || !updated {
		return
	}
	if h.eventHub != nil {
		h.eventHub.Publish(broadcast.Event{
			Type:      "session_renamed",
			SessionID: sessionID,
			Data:      map[string]string{"session_id": sessionID, "title": title},
		})
	}
}

func autoTitleEligible(title, firstUserMessage string) bool {
	switch strings.TrimSpace(title) {
	case "", "新对话", "New Chat", "New conversation", "New chat":
		return true
	}
	return strings.TrimSpace(title) == truncateTitleRunes(firstUserMessage, autoTitleCompareRunes)
}

func truncateTitleRunes(s string, limit int) string {
	s = strings.TrimSpace(s)
	if idx := strings.Index(s, "\n"); idx >= 0 {
		s = s[:idx]
	}
	if limit <= 0 || utf8.RuneCountInString(s) <= limit {
		return s
	}
	return string([]rune(s)[:limit])
}
