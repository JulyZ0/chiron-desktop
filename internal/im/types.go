package im

import (
	"context"
	"slices"
	"strings"
)

type Platform string

const (
	PlatformQQ       Platform = "qq"
	PlatformFeishu   Platform = "feishu"
	PlatformWeixin   Platform = "weixin"
	PlatformDingtalk Platform = "dingtalk"
)

type ChatType string

const (
	ChatDM     ChatType = "dm"
	ChatGroup  ChatType = "group"
	ChatGuild  ChatType = "guild"
	ChatDirect ChatType = "direct"
	ChatThread ChatType = "thread"
)

type SessionSource struct {
	Platform     Platform `json:"platform"`
	ConnectionID string   `json:"connection_id,omitempty"`
	Domain       string   `json:"domain,omitempty"`
	ChatType     ChatType `json:"chat_type"`
	ChatID       string   `json:"chat_id"`
	UserID       string   `json:"user_id"`
	ThreadID     string   `json:"thread_id,omitempty"`
}

type InboundMedia struct {
	Name        string                                        `json:"name,omitempty"`
	MIME        string                                        `json:"mime,omitempty"`
	Data        []byte                                        `json:"-"`
	Load        func(context.Context) ([]byte, string, error) `json:"-"`
	FailureText string                                        `json:"-"`
}

type InboundMessage struct {
	Platform        Platform                     `json:"platform"`
	ConnectionID    string                       `json:"connection_id,omitempty"`
	Domain          string                       `json:"domain,omitempty"`
	ChatType        ChatType                     `json:"chat_type"`
	ChatID          string                       `json:"chat_id"`
	UserID          string                       `json:"user_id"`
	UserName        string                       `json:"user_name"`
	OperatorID      string                       `json:"operator_id,omitempty"`
	Text            string                       `json:"text"`
	MessageID       string                       `json:"message_id"`
	ThreadID        string                       `json:"thread_id,omitempty"`
	SessionWebhook  string                       `json:"session_webhook,omitempty"`
	MediaURLs       []string                     `json:"media_urls,omitempty"`
	Media           []InboundMedia               `json:"-"`
	ResolveUserName func(context.Context) string `json:"-"`
	Raw             any                          `json:"-"`
}

func (m InboundMessage) Session() SessionSource {
	return SessionSource{
		Platform:     m.Platform,
		ConnectionID: m.ConnectionID,
		Domain:       m.Domain,
		ChatType:     m.ChatType,
		ChatID:       m.ChatID,
		UserID:       m.UserID,
		ThreadID:     m.ThreadID,
	}
}

type OutboundMessage struct {
	ConnectionID   string           `json:"connection_id,omitempty"`
	Domain         string           `json:"domain,omitempty"`
	ChatID         string           `json:"chat_id"`
	ChatType       ChatType         `json:"chat_type,omitempty"`
	Text           string           `json:"text,omitempty"`
	MediaURLs      []string         `json:"media_urls,omitempty"`
	ReplyToMsgID   string           `json:"reply_to_msg_id,omitempty"`
	SessionWebhook string           `json:"session_webhook,omitempty"`
	Keyboard       *InlineKeyboard  `json:"keyboard,omitempty"`
	Card           *InteractiveCard `json:"card,omitempty"`
}

type InlineKeyboard struct {
	Rows []InlineKeyboardRow `json:"rows"`
}

type InlineKeyboardRow struct {
	Buttons []InlineKeyboardButton `json:"buttons"`
}

type InlineKeyboardButton struct {
	ID         string `json:"id"`
	Label      string `json:"label"`
	Style      int    `json:"style,omitempty"`
	CallbackID string `json:"callback_id,omitempty"`
}

type InteractiveCard struct {
	Header   string                   `json:"header"`
	Elements []InteractiveCardElement `json:"elements"`
}

type InteractiveCardElement struct {
	Tag     string         `json:"tag"`
	Content string         `json:"content,omitempty"`
	Extra   map[string]any `json:"extra,omitempty"`
}

type SendResult struct {
	MessageID  string   `json:"message_id,omitempty"`
	MessageIDs []string `json:"message_ids,omitempty"`
	Err        error    `json:"err,omitempty"`
}

func (r SendResult) DeliveredMessageIDs() []string {
	ids := make([]string, 0, len(r.MessageIDs)+1)
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" {
			return
		}
		if slices.Contains(ids, id) {
			return
		}
		ids = append(ids, id)
	}
	for _, id := range r.MessageIDs {
		add(id)
	}
	add(r.MessageID)
	return ids
}

func (r *SendResult) Merge(delivered SendResult) {
	for _, id := range delivered.DeliveredMessageIDs() {
		duplicate := slices.Contains(r.MessageIDs, id)
		if !duplicate {
			r.MessageIDs = append(r.MessageIDs, id)
		}
		r.MessageID = id
	}
}

type Adapter interface {
	Platform() Platform

	Start(ctx context.Context) error

	Stop() error

	Send(ctx context.Context, msg OutboundMessage) (SendResult, error)

	SendTyping(ctx context.Context, chatID string) error

	Messages() <-chan InboundMessage

	Name() string
}

type TestSender interface {
	TestSend(ctx context.Context, text string) (SendResult, error)
}

type MessageHandler func(ctx context.Context, msg InboundMessage)
