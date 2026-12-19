package dingtalk

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"sync"
	"time"

	bot "github.com/JulyZ0/chiron-desktop/internal/im"
	"github.com/JulyZ0/chiron-desktop/internal/im/config"

	imconfig "github.com/JulyZ0/chiron-desktop/internal/config/im"
	"github.com/gorilla/websocket"
)

// 基址来自 internal/config/im（可用 CHIRON_IM_DINGTALK_* 覆盖），路径留在这里。
var (
	getTokenURL = imconfig.Current.DingTalkOAPI + "/gettoken"
	gatewayURL  = imconfig.Current.DingTalkAPI + "/v1.0/gateway/connections/open"
)

const (
	robotMessagesTopic = "/v1.0/im/bot/messages/get"

	tokenTTL              = 7200 * time.Second
	connTimeout           = 15 * time.Second
	sendTimeout           = 15 * time.Second
	maxMessageBytes       = 1 << 20
	thinkingEmotion       = "🤔思考中"
	maxDingtalkMediaBytes = 20 * 1024 * 1024
	mediaDownloadTimeout  = 30 * time.Second
)

var emotionURL = imconfig.Current.DingTalkAPI + "/v1.0/robot/emotion"

var robotFileDownloadURL = imconfig.Current.DingTalkAPI + "/v1.0/robot/messageFiles/download"

type adapter struct {
	cfg    config.DingtalkBotConfig
	logger *slog.Logger
	msgCh  chan bot.InboundMessage
	cancel context.CancelFunc

	httpClient       *http.Client
	webhookHosts     []string
	allowHTTPWebhook bool
	tokenMu          sync.Mutex
	token            string
	tokenAt          time.Time

	seenMu sync.Mutex
	seen   map[string]bool

	connMu sync.Mutex
	conn   *websocket.Conn

	webhookMu  sync.Mutex
	webhooks   map[string]string
	lastChatID string

	msgChatsMu sync.Mutex
	msgChats   map[string]string

	fetchMedia func(ctx context.Context, downloadCode, fileName string) ([]byte, string, error)
}

type robotMessage struct {
	SenderStaffID    string            `json:"senderStaffId"`
	SenderNick       string            `json:"senderNick"`
	ConversationID   string            `json:"conversationId"`
	ConversationType string            `json:"conversationType"`
	MsgID            string            `json:"msgId"`
	MsgType          string            `json:"msgtype"`
	Text             *robotTextContent `json:"text"`
	Content          json.RawMessage   `json:"content"`
	SessionWebhook   string            `json:"sessionWebhook"`
	IsInAtList       bool              `json:"isInAtList"`
}

type robotMediaContent struct {
	DownloadCode string `json:"downloadCode"`
	FileName     string `json:"fileName"`
}

type robotTextContent struct {
	Content string `json:"content"`
}

func New(cfg config.DingtalkBotConfig, logger *slog.Logger) bot.Adapter {
	return &adapter{
		cfg:          cfg,
		logger:       logger.With("platform", "dingtalk"),
		seen:         make(map[string]bool),
		webhooks:     make(map[string]string),
		msgChats:     make(map[string]string),
		httpClient:   &http.Client{Timeout: connTimeout},
		webhookHosts: append([]string(nil), dingtalkWebhookHosts...),
	}
}

func (a *adapter) Platform() bot.Platform { return bot.PlatformDingtalk }
func (a *adapter) Name() string           { return "dingtalk" }

func (a *adapter) Start(ctx context.Context) error {
	a.msgCh = make(chan bot.InboundMessage, 64)
	ctx, cancel := context.WithCancel(ctx)
	checkCtx, checkCancel := context.WithTimeout(ctx, connTimeout)
	defer checkCancel()
	if id := a.clientID(); strings.TrimSpace(id) == "" {
		cancel()
		return fmt.Errorf("dingtalk client_id is not configured")
	}
	if secret := a.clientSecret(); strings.TrimSpace(secret) == "" {
		cancel()
		return fmt.Errorf("dingtalk client_secret is not configured")
	}
	if _, err := a.accessToken(checkCtx); err != nil {
		cancel()
		return fmt.Errorf("dingtalk credentials rejected: %w", err)
	}
	conn, err := a.dialConnection(checkCtx)
	if err != nil {
		cancel()
		return fmt.Errorf("dingtalk connection failed: %w", err)
	}
	a.cancel = cancel
	a.setConn(conn)
	go a.runWithRetry(ctx, conn)
	return nil
}

func (a *adapter) Stop() error {
	if a.cancel != nil {
		a.cancel()
	}
	a.closeConn()
	return nil
}

func (a *adapter) Send(ctx context.Context, msg bot.OutboundMessage) (bot.SendResult, error) {
	return a.sendMessage(ctx, msg)
}

func (a *adapter) SendTyping(ctx context.Context, chatID string) error {
	return nil
}

func (a *adapter) Messages() <-chan bot.InboundMessage {
	return a.msgCh
}

func (a *adapter) closeConn() {
	a.connMu.Lock()
	defer a.connMu.Unlock()
	if a.conn != nil {
		_ = a.conn.Close()
		a.conn = nil
	}
}

func (a *adapter) setConn(conn *websocket.Conn) {
	a.connMu.Lock()
	a.conn = conn
	a.connMu.Unlock()
}

func (a *adapter) releaseConn(conn *websocket.Conn) {
	a.connMu.Lock()
	if a.conn == conn {
		a.conn = nil
	}
	a.connMu.Unlock()
	_ = conn.Close()
}

func (a *adapter) clientID() string {
	if v := strings.TrimSpace(a.cfg.ClientID); v != "" {
		return v
	}
	return os.Getenv(a.cfg.ClientIDEnv)
}

func (a *adapter) clientSecret() string {
	if v := strings.TrimSpace(a.cfg.ClientSecret); v != "" {
		return v
	}
	return os.Getenv(a.cfg.SecretEnv)
}

func (a *adapter) accessToken(ctx context.Context) (string, error) {
	a.tokenMu.Lock()
	defer a.tokenMu.Unlock()
	if a.token != "" && time.Since(a.tokenAt) < tokenTTL-60*time.Second {
		return a.token, nil
	}
	id := a.clientID()
	secret := a.clientSecret()
	if id == "" || secret == "" {
		return "", fmt.Errorf("dingtalk client_id or client_secret is not configured")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		fmt.Sprintf("%s?appkey=%s&appsecret=%s", getTokenURL, url.QueryEscape(id), url.QueryEscape(secret)), nil)
	if err != nil {
		return "", err
	}
	resp, err := a.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	var body struct {
		AccessToken string `json:"access_token"`
		ErrCode     int    `json:"errcode"`
		ErrMsg      string `json:"errmsg"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body); err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK || body.AccessToken == "" {
		return "", fmt.Errorf("dingtalk gettoken failed: code=%d msg=%s", body.ErrCode, body.ErrMsg)
	}
	a.token = body.AccessToken
	a.tokenAt = time.Now()
	return a.token, nil
}

type gatewayEndpoint struct {
	Endpoint string `json:"endpoint"`
	Ticket   string `json:"ticket"`
}

func (a *adapter) openConnection(ctx context.Context) (string, error) {
	payload := map[string]any{
		"clientId":     a.clientID(),
		"clientSecret": a.clientSecret(),
		"ua":           "reasonix",
		"subscriptions": []map[string]string{
			{"type": "CALLBACK", "topic": robotMessagesTopic},
		},
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, gatewayURL, bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := a.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxMessageBytes))
	if err != nil {
		return "", err
	}
	var ep gatewayEndpoint
	if err := json.Unmarshal(body, &ep); err != nil {
		return "", fmt.Errorf("dingtalk open connection: bad response: %s", truncate(string(body), 200))
	}
	if ep.Endpoint == "" || ep.Ticket == "" {
		return "", fmt.Errorf("dingtalk open connection: endpoint/ticket empty: %s", truncate(string(body), 200))
	}
	return ep.Endpoint + "?ticket=" + url.QueryEscape(ep.Ticket), nil
}

func (a *adapter) dialConnection(ctx context.Context) (*websocket.Conn, error) {
	wsURL, err := a.openConnection(ctx)
	if err != nil {
		return nil, err
	}
	dialer := websocket.Dialer{HandshakeTimeout: connTimeout}
	conn, resp, err := dialer.DialContext(ctx, wsURL, nil)
	if err != nil {
		// 握手失败时 gorilla 会带回响应体，调用方负责读净并关闭。
		// 不关的话每次重连失败都留一条连接，退避重试会把它累积成句柄泄漏。
		if resp != nil && resp.Body != nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
			_ = resp.Body.Close()
		}
		return nil, err
	}
	return conn, nil
}

func (a *adapter) runWithRetry(ctx context.Context, conn *websocket.Conn) {
	backoff := time.Second
	for {
		if conn == nil {
			var err error
			conn, err = a.dialConnection(ctx)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				a.logger.Warn("dingtalk connection failed; reconnecting", "err", err, "backoff", backoff)
				if !waitForRetry(ctx, backoff) {
					return
				}
				if backoff < 30*time.Second {
					backoff *= 2
				}
				continue
			}
			if ctx.Err() != nil {
				_ = conn.Close()
				return
			}
			a.setConn(conn)
			backoff = time.Second
		}
		if err := a.serveConnection(ctx, conn); err != nil && ctx.Err() == nil {
			a.logger.Warn("dingtalk connection closed; reconnecting", "err", err, "backoff", backoff)
		}
		conn = nil
		if ctx.Err() != nil || !waitForRetry(ctx, backoff) {
			return
		}
		if backoff < 30*time.Second {
			backoff *= 2
		}
	}
}

func waitForRetry(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (a *adapter) serveConnection(ctx context.Context, conn *websocket.Conn) error {
	defer a.releaseConn(conn)
	a.logger.Info("dingtalk stream connected")

	readErr := make(chan error, 1)
	go func() {
		for {
			if _, data, err := conn.ReadMessage(); err != nil {
				readErr <- err
				return
			} else {
				a.handleDownstream(ctx, conn, data)
			}
		}
	}()
	select {
	case <-ctx.Done():
		return nil
	case err := <-readErr:
		return err
	}
}

type downstreamFrame struct {
	Type    string `json:"type"`
	Headers struct {
		Topic     string `json:"topic"`
		MessageID string `json:"messageId"`
	} `json:"headers"`
	Data json.RawMessage `json:"data"`
}

func (a *adapter) handleDownstream(ctx context.Context, conn *websocket.Conn, data []byte) {
	var frame downstreamFrame
	if err := json.Unmarshal(data, &frame); err != nil {
		a.logger.Warn("dingtalk bad frame", "err", err)
		return
	}
	switch frame.Type {
	case "SYSTEM":
		a.handleSystem(conn, frame)
	case "CALLBACK":
		a.handleCallback(ctx, conn, frame)
	}
}

func (a *adapter) handleSystem(conn *websocket.Conn, frame downstreamFrame) {
	switch frame.Headers.Topic {
	case "ping":
		reply, _ := json.Marshal(map[string]any{
			"code":    200,
			"headers": frame.Headers,
			"message": "OK",
			"data":    frame.Data,
		})
		_ = conn.WriteMessage(websocket.TextMessage, reply)
	case "disconnect":
		a.logger.Warn("dingtalk server requested disconnect")
		_ = conn.Close()
	}
}

func (a *adapter) handleCallback(ctx context.Context, conn *websocket.Conn, frame downstreamFrame) {
	ack, _ := json.Marshal(map[string]any{
		"code": 200,
		"headers": map[string]string{
			"contentType": "application/json",
			"messageId":   frame.Headers.MessageID,
		},
		"message": "OK",
		"data":    `{"response":{"status":"SUCCESS"}}`,
	})
	_ = conn.WriteMessage(websocket.TextMessage, ack)

	if frame.Headers.Topic != robotMessagesTopic {
		return
	}
	raw, ok := decodeRobotMessage(frame.Data)
	if !ok {
		a.logger.Warn("dingtalk bad robot message", "err", "cannot decode payload")
		return
	}
	msg := a.normalizeMessage(raw)
	if msg == nil {
		return
	}
	select {
	case a.msgCh <- *msg:
	case <-ctx.Done():
	}
}

func decodeRobotMessage(data json.RawMessage) (robotMessage, bool) {
	var raw robotMessage
	var rawStr string
	if err := json.Unmarshal(data, &rawStr); err == nil {
		if err := json.Unmarshal([]byte(rawStr), &raw); err != nil {
			return robotMessage{}, false
		}
		return raw, true
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return robotMessage{}, false
	}
	return raw, true
}

func (a *adapter) normalizeMessage(raw robotMessage) *bot.InboundMessage {
	messageID := strings.TrimSpace(raw.MsgID)
	chatID := strings.TrimSpace(raw.ConversationID)
	userID := strings.TrimSpace(raw.SenderStaffID)
	userName := strings.TrimSpace(raw.SenderNick)
	if userName == "" {
		userName = userID
	}
	if messageID == "" || chatID == "" {
		return nil
	}
	if a.markSeen(messageID) {
		return nil
	}
	isGroup := strings.TrimSpace(raw.ConversationType) == "2"
	text := ""
	if raw.Text != nil {
		text = strings.TrimSpace(raw.Text.Content)
	}
	media := a.parseRobotMedia(raw)
	if isGroup {
		if a.cfg.RequireMention {
			mentioned := raw.IsInAtList
			if !mentioned {
				mentioned, text = a.splitMention(text)
			} else {
				text = a.stripGroupMention(text)
			}
			if !mentioned {
				a.logger.Info("dingtalk message ignored", "reason", "missing_mention", "chat", logHash(chatID), "message", logHash(messageID))
				return nil
			}
		} else {
			text = a.stripGroupMention(text)
		}
	}
	chatType := bot.ChatDM
	if isGroup {
		chatType = bot.ChatGroup
	}
	webhook := strings.TrimSpace(raw.SessionWebhook)
	if webhook != "" && a.validDingtalkWebhook(webhook) {
		a.webhookMu.Lock()
		a.webhooks[chatID] = webhook
		a.lastChatID = chatID
		a.webhookMu.Unlock()
	} else if webhook != "" {
		a.logger.Warn("dingtalk ignored non-dingtalk session webhook", "chat", logHash(chatID))
		webhook = ""
	}
	a.msgChatsMu.Lock()
	a.msgChats[messageID] = chatID
	if len(a.msgChats) > 10000 {
		a.msgChats = make(map[string]string)
		a.msgChats[messageID] = chatID
	}
	a.msgChatsMu.Unlock()
	return &bot.InboundMessage{
		Platform:       bot.PlatformDingtalk,
		ChatType:       chatType,
		ChatID:         chatID,
		UserID:         userID,
		UserName:       userName,
		Text:           text,
		MessageID:      messageID,
		SessionWebhook: webhook,
		Media:          media,
	}
}

func (a *adapter) parseRobotMedia(raw robotMessage) []bot.InboundMedia {
	msgType := strings.ToLower(strings.TrimSpace(raw.MsgType))
	if msgType != "picture" && msgType != "image" && msgType != "file" {
		return nil
	}
	var content robotMediaContent
	if len(raw.Content) == 0 || json.Unmarshal(raw.Content, &content) != nil {
		return nil
	}
	code := strings.TrimSpace(content.DownloadCode)
	if code == "" {
		return nil
	}
	name := strings.TrimSpace(content.FileName)
	failureText := "[图片下载失败]"
	if msgType == "file" {
		if name != "" {
			failureText = fmt.Sprintf("[文件下载失败: %s]", name)
		} else {
			failureText = "[文件下载失败]"
		}
	}
	return []bot.InboundMedia{a.deferredMedia(code, name, failureText)}
}

func (a *adapter) deferredMedia(downloadCode, name, failureText string) bot.InboundMedia {
	return bot.InboundMedia{
		Name:        name,
		FailureText: failureText,
		Load: func(ctx context.Context) ([]byte, string, error) {
			fetch := a.fetchMedia
			if fetch == nil {
				fetch = a.downloadRobotMedia
			}
			data, fetchedName, err := fetch(ctx, downloadCode, name)
			if err != nil {
				a.logger.Warn("dingtalk media download failed", "type", "robot", "err", err)
				return nil, "", err
			}
			if strings.TrimSpace(name) != "" {
				fetchedName = name
			}
			return data, fetchedName, nil
		},
	}
}

func (a *adapter) downloadRobotMedia(ctx context.Context, downloadCode, fileName string) ([]byte, string, error) {
	token, err := a.accessToken(ctx)
	if err != nil {
		return nil, "", err
	}
	payload, err := json.Marshal(map[string]string{
		"downloadCode": downloadCode,
		"robotCode":    a.clientID(),
	})
	if err != nil {
		return nil, "", err
	}
	ctx, cancel := context.WithTimeout(ctx, mediaDownloadTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, robotFileDownloadURL, bytes.NewReader(payload))
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-acs-dingtalk-access-token", token)
	resp, err := a.httpClient.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, "", err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("dingtalk media download code rejected (%d): %s", resp.StatusCode, truncate(string(body), 200))
	}
	var out struct {
		DownloadURL string `json:"downloadUrl"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, "", fmt.Errorf("dingtalk media download: bad response: %s", truncate(string(body), 200))
	}
	downloadURL := strings.TrimSpace(out.DownloadURL)
	parsed, err := url.Parse(downloadURL)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil {
		return nil, "", fmt.Errorf("dingtalk media download: refusing non-https download url")
	}
	fileReq, err := http.NewRequestWithContext(ctx, http.MethodGet, downloadURL, nil)
	if err != nil {
		return nil, "", err
	}
	fileResp, err := a.httpClient.Do(fileReq)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = fileResp.Body.Close() }()
	if fileResp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("dingtalk media fetch failed (%d)", fileResp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(fileResp.Body, maxDingtalkMediaBytes+1))
	if err != nil {
		return nil, "", err
	}
	if len(data) == 0 || len(data) > maxDingtalkMediaBytes {
		return nil, "", fmt.Errorf("dingtalk media must be between 1 byte and %d bytes", maxDingtalkMediaBytes)
	}
	if strings.TrimSpace(fileName) == "" {
		fileName = path.Base(parsed.Path)
		if fileName == "." || fileName == "/" {
			fileName = ""
		}
	}
	return data, fileName, nil
}

func (a *adapter) webhookFor(chatID string) string {
	a.webhookMu.Lock()
	defer a.webhookMu.Unlock()
	return a.webhooks[strings.TrimSpace(chatID)]
}

func (a *adapter) chatForMessageID(messageID string) string {
	a.msgChatsMu.Lock()
	defer a.msgChatsMu.Unlock()
	return a.msgChats[strings.TrimSpace(messageID)]
}

func (a *adapter) AddPendingReaction(ctx context.Context, messageID string) (func(), error) {
	messageID = strings.TrimSpace(messageID)
	chatID := a.chatForMessageID(messageID)
	if chatID == "" {
		return nil, fmt.Errorf("dingtalk emotion: unknown chat for message %s", logHash(messageID))
	}
	if err := a.setEmotion(ctx, chatID, messageID, "reply"); err != nil {
		return nil, err
	}
	return func() {
		recallCtx, cancel := context.WithTimeout(context.Background(), sendTimeout)
		defer cancel()
		if err := a.setEmotion(recallCtx, chatID, messageID, "recall"); err != nil {
			a.logger.Warn("dingtalk recall emotion failed", "chat", logHash(chatID), "message", logHash(messageID), "err", err)
		}
	}, nil
}

func emotionBody(robotCode, chatID, messageID, action string) map[string]any {
	body := map[string]any{
		"robotCode":          robotCode,
		"openMsgId":          messageID,
		"openConversationId": chatID,
		"emotionType":        2,
		"emotionName":        thinkingEmotion,
	}
	if action == "reply" {
		body["textEmotion"] = map[string]any{
			"emotionId":    "2659900",
			"emotionName":  thinkingEmotion,
			"text":         thinkingEmotion,
			"backgroundId": "im_bg_1",
		}
	}
	return body
}

func (a *adapter) setEmotion(ctx context.Context, chatID, messageID, action string) error {
	robotCode := a.clientID()
	if robotCode == "" {
		return fmt.Errorf("dingtalk emotion: client_id is not configured")
	}
	token, err := a.accessToken(ctx)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(emotionBody(robotCode, chatID, messageID, action))
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		emotionURL+"/"+action, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-acs-dingtalk-access-token", token)
	resp, err := a.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("dingtalk emotion %s failed (%d): %s", action, resp.StatusCode, truncate(string(body), 300))
	}
	return nil
}

func (a *adapter) stripGroupMention(text string) string {
	mentionsBot, rest := a.splitMention(text)
	if mentionsBot {
		return rest
	}
	return text
}

func (a *adapter) splitMention(text string) (bool, string) {
	text = strings.TrimSpace(text)
	if !strings.HasPrefix(text, "@") {
		return false, text
	}
	rest := text[1:]
	end := strings.IndexAny(rest, " \t\n")
	name := rest
	if end >= 0 {
		name = rest[:end]
	}
	botName := strings.TrimSpace(a.cfg.BotName)
	if botName == "" {
		if end < 0 {
			return true, ""
		}
		return true, strings.TrimSpace(rest[end:])
	}
	if name != botName {
		return false, text
	}
	if end < 0 {
		return true, ""
	}
	return true, strings.TrimSpace(rest[end:])
}

func (a *adapter) markSeen(messageID string) bool {
	a.seenMu.Lock()
	defer a.seenMu.Unlock()
	if a.seen[messageID] {
		return true
	}
	if len(a.seen) > 10000 {
		a.seen = make(map[string]bool)
	}
	a.seen[messageID] = true
	return false
}

func (a *adapter) sendMessage(ctx context.Context, msg bot.OutboundMessage) (bot.SendResult, error) {
	webhook := strings.TrimSpace(msg.SessionWebhook)
	if webhook != "" && !a.validDingtalkWebhook(webhook) {
		return bot.SendResult{}, fmt.Errorf("dingtalk send rejected: session webhook %q is not a dingtalk endpoint", truncate(webhook, 64))
	}
	if webhook == "" {
		webhook = a.webhookFor(msg.ChatID)
	}
	if webhook == "" {
		return bot.SendResult{}, fmt.Errorf("dingtalk send requires a session webhook: no webhook known for chat %s (bot must receive a message in this chat first)", logHash(msg.ChatID))
	}
	if !a.validDingtalkWebhook(webhook) {
		return bot.SendResult{}, fmt.Errorf("dingtalk send rejected: webhook %q is not a dingtalk endpoint", truncate(webhook, 64))
	}
	title := "Reasonix"
	if msg.Card != nil && strings.TrimSpace(msg.Card.Header) != "" {
		title = msg.Card.Header
	}
	payload := map[string]any{"msgtype": "markdown", "markdown": map[string]string{
		"title": title,
		"text":  msg.Text,
	}}
	raw, err := json.Marshal(payload)
	if err != nil {
		return bot.SendResult{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, webhook, bytes.NewReader(raw))
	if err != nil {
		return bot.SendResult{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.webhookClient().Do(req)
	if err != nil {
		return bot.SendResult{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return bot.SendResult{}, fmt.Errorf("dingtalk send failed (%d): %s", resp.StatusCode, truncate(string(body), 300))
	}
	return bot.SendResult{MessageID: ""}, nil
}

func (a *adapter) TestSend(ctx context.Context, text string) (bot.SendResult, error) {
	a.webhookMu.Lock()
	chatID := a.lastChatID
	a.webhookMu.Unlock()
	if chatID == "" {
		return bot.SendResult{}, fmt.Errorf("dingtalk test send requires a known chat: the bot must have received a message first")
	}
	return a.sendMessage(ctx, bot.OutboundMessage{ChatID: chatID, ChatType: bot.ChatDM, Text: text})
}

func truncate(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n]) + "…"
}

func logHash(id string) string {
	if id == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(id))
	return hex.EncodeToString(sum[:])[:12]
}
