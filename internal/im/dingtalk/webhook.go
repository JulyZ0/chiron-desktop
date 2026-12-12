package dingtalk

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	bot "github.com/JulyZ0/chiron-desktop/internal/im"
	"github.com/JulyZ0/chiron-desktop/internal/im/config"
)

const (
	webhookSendPath         = "/robot/send"
	webhookSendTimeout      = 15 * time.Second
	webhookMaxResponseBytes = 64 << 10
)

type webhookAdapter struct {
	cfg    config.DingtalkBotConfig
	logger *slog.Logger
	msgCh  chan bot.InboundMessage

	httpClient   *http.Client
	allowedHosts []string
	allowHTTP    bool

	cancel context.CancelFunc
	once   sync.Once
}

func NewWebhook(cfg config.DingtalkBotConfig, logger *slog.Logger) bot.Adapter {
	return &webhookAdapter{
		cfg:          cfg,
		logger:       logger.With("platform", "dingtalk", "mode", "webhook"),
		allowedHosts: []string{"oapi.dingtalk.com"},
		httpClient:   &http.Client{Timeout: webhookSendTimeout},
	}
}

func (a *webhookAdapter) Platform() bot.Platform { return bot.PlatformDingtalk }
func (a *webhookAdapter) Name() string           { return "dingtalk_webhook" }

func (a *webhookAdapter) Start(ctx context.Context) error {
	if err := a.validateConfig(); err != nil {
		return err
	}
	_, a.cancel = context.WithCancel(ctx)
	a.msgCh = make(chan bot.InboundMessage)
	return nil
}

func (a *webhookAdapter) Stop() error {
	a.once.Do(func() {
		if a.cancel != nil {
			a.cancel()
		}
	})
	return nil
}

func (a *webhookAdapter) Send(ctx context.Context, msg bot.OutboundMessage) (bot.SendResult, error) {
	if strings.TrimSpace(msg.Text) == "" {
		return bot.SendResult{}, nil
	}
	if err := a.postText(ctx, msg.Text); err != nil {
		return bot.SendResult{}, err
	}
	return bot.SendResult{}, nil
}

func (a *webhookAdapter) SendTyping(context.Context, string) error { return nil }

func (a *webhookAdapter) Messages() <-chan bot.InboundMessage { return a.msgCh }

func (a *webhookAdapter) TestSend(ctx context.Context, text string) (bot.SendResult, error) {
	return a.Send(ctx, bot.OutboundMessage{Text: text})
}

func (a *webhookAdapter) validateConfig() error {
	u, err := parseWebhookURL(a.cfg.WebhookURL)
	if err != nil {
		return err
	}
	if !a.hostAllowed(u) {
		return fmt.Errorf("dingtalk webhook host %q is not allowed", u.Hostname())
	}
	if u.Scheme != "https" && !a.allowHTTP {
		return fmt.Errorf("dingtalk webhook must use https")
	}
	if strings.TrimSpace(u.Query().Get("access_token")) == "" {
		return fmt.Errorf("dingtalk webhook url is missing access_token")
	}
	return nil
}

func ValidateWebhookURL(raw string) error {
	u, err := parseWebhookURL(raw)
	if err != nil {
		return err
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return fmt.Errorf("dingtalk webhook must use https")
	}
	if !strings.EqualFold(u.Hostname(), "oapi.dingtalk.com") {
		return fmt.Errorf("dingtalk webhook host must be oapi.dingtalk.com")
	}
	if strings.TrimSpace(u.Query().Get("access_token")) == "" {
		return fmt.Errorf("dingtalk webhook url is missing access_token")
	}
	return nil
}

func parseWebhookURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("invalid dingtalk webhook url")
	}
	if u.User != nil {
		return nil, fmt.Errorf("dingtalk webhook url must not contain credentials")
	}
	if u.Path != webhookSendPath {
		return nil, fmt.Errorf("dingtalk webhook path must be %s", webhookSendPath)
	}
	if u.Fragment != "" {
		return nil, fmt.Errorf("dingtalk webhook url must not contain a fragment")
	}
	return u, nil
}

func (a *webhookAdapter) hostAllowed(u *url.URL) bool {
	for _, host := range a.allowedHosts {
		if strings.EqualFold(u.Hostname(), host) {
			return true
		}
	}
	return false
}

func (a *webhookAdapter) postText(ctx context.Context, text string) error {
	u, err := parseWebhookURL(a.cfg.WebhookURL)
	if err != nil {
		return err
	}
	if !a.hostAllowed(u) {
		return fmt.Errorf("dingtalk webhook host %q is not allowed", u.Hostname())
	}
	q := u.Query()
	if secret := strings.TrimSpace(a.cfg.SignSecret); secret != "" {
		ts := strconv.FormatInt(time.Now().UnixMilli(), 10)
		mac := hmac.New(sha256.New, []byte(secret))
		_, _ = mac.Write([]byte(ts + "\n" + secret))
		q.Set("timestamp", ts)
		q.Set("sign", base64.StdEncoding.EncodeToString(mac.Sum(nil)))
		u.RawQuery = q.Encode()
	}
	body, err := json.Marshal(map[string]any{
		"msgtype": "text",
		"text":    map[string]string{"content": text},
		"at":      map[string]bool{"isAtAll": false},
	})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, webhookSendTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	resp, err := a.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("dingtalk webhook send failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, webhookMaxResponseBytes))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("dingtalk webhook returned HTTP %d", resp.StatusCode)
	}
	var out struct {
		ErrCode int    `json:"errcode"`
		ErrMsg  string `json:"errmsg"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return fmt.Errorf("dingtalk webhook returned an invalid response")
	}
	if out.ErrCode != 0 {
		return fmt.Errorf("dingtalk webhook rejected message: %s (%d)", out.ErrMsg, out.ErrCode)
	}
	return nil
}
