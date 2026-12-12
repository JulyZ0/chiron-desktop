package auth

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/mail"
	"net/smtp"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	MailProviderSMTP     = "smtp"
	MailProviderQingchen = "qingchen"
)

const (
	MailSecurityNone     = "none"
	MailSecurityStartTLS = "starttls"
	MailSecuritySSL      = "ssl"
)

const MaxMailAttachmentBytes = 10 << 20

const (
	mailHTTPMaxRetries  = 3
	mailHTTPBaseBackoff = 1 * time.Second
	mailHTTPMaxBackoff  = 60 * time.Second
	mailHTTPDefaultTTL  = 30 * time.Second
)

var mailHTTPBackoffBase = mailHTTPBaseBackoff

func MailKnownProviders() []string {
	return []string{MailProviderSMTP, MailProviderQingchen}
}

func IsKnownMailProvider(p string) bool {
	switch p {
	case MailProviderSMTP, MailProviderQingchen:
		return true
	}
	return false
}

func IsKnownMailSecurity(m string) bool {
	switch m {
	case MailSecurityNone, MailSecurityStartTLS, MailSecuritySSL:
		return true
	}
	return false
}

type MailAttachment struct {
	Filename    string
	ContentType string
	Content     []byte
	FilePath    string
}

type MailMessage struct {
	To      []string
	Subject string
	HTML    string
	Text    string
	From    string
	ReplyTo string

	TemplateID int
	Variables  map[string]string
	ChannelID  int

	Attachments []MailAttachment
}

type MailConfig struct {
	Provider string

	Host               string
	Port               int
	Username           string
	Password           string
	Security           string
	InsecureSkipVerify bool

	BaseURL string
	APIKey  string

	From           string
	FromName       string
	ReplyTo        string
	TimeoutSeconds int
}

var (
	ErrMailConfigInvalid = errors.New("mail: invalid configuration")
	ErrMailSendFailed    = errors.New("mail provider rejected the request")
	ErrMailUnreachable   = errors.New("mail provider unreachable")
)

type MailSender interface {
	Send(ctx context.Context, cfg *MailConfig, msg *MailMessage) error
}

type HTTPMailSender struct {
	client *http.Client
}

func NewHTTPMailSender() *HTTPMailSender {
	return &HTTPMailSender{
		client: &http.Client{Timeout: mailHTTPDefaultTTL},
	}
}

func (s *HTTPMailSender) Send(ctx context.Context, cfg *MailConfig, msg *MailMessage) error {
	if cfg == nil {
		return fmt.Errorf("%w: nil config", ErrMailConfigInvalid)
	}
	if msg == nil {
		return fmt.Errorf("%w: nil message", ErrMailConfigInvalid)
	}
	if !IsKnownMailProvider(cfg.Provider) {
		return fmt.Errorf("%w: unknown mail provider %q", ErrMailConfigInvalid, cfg.Provider)
	}
	if len(msg.To) == 0 {
		return fmt.Errorf("%w: recipient is required", ErrMailConfigInvalid)
	}
	for _, to := range msg.To {
		if !ValidateMailAddress(to) {
			return fmt.Errorf("%w: invalid recipient %q", ErrMailConfigInvalid, to)
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	switch cfg.Provider {
	case MailProviderSMTP:
		return s.sendSMTP(ctx, cfg, msg)
	default:
		return s.sendQingchen(ctx, cfg, msg)
	}
}

func (s *HTTPMailSender) smtpTimeout(cfg *MailConfig) time.Duration {
	if cfg.TimeoutSeconds > 0 {
		return time.Duration(cfg.TimeoutSeconds) * time.Second
	}
	return mailHTTPDefaultTTL
}

func (s *HTTPMailSender) sendSMTP(ctx context.Context, cfg *MailConfig, msg *MailMessage) error {
	if cfg.Host == "" {
		return fmt.Errorf("%w: smtp host is required", ErrMailConfigInvalid)
	}
	port := cfg.Port
	if port == 0 {
		switch cfg.Security {
		case MailSecuritySSL:
			port = 465
		default:
			port = 587
		}
	}
	if port < 1 || port > 65535 {
		return fmt.Errorf("%w: invalid smtp port %d", ErrMailConfigInvalid, port)
	}
	from := cfg.From
	if from == "" {
		from = cfg.Username
	}
	if !ValidateMailAddress(from) {
		return fmt.Errorf("%w: invalid sender address", ErrMailConfigInvalid)
	}
	raw, err := buildMIMEMessage(cfg, msg, from)
	if err != nil {
		return err
	}

	addr := net.JoinHostPort(cfg.Host, strconv.Itoa(port))
	tlsCfg := &tls.Config{
		ServerName:         cfg.Host,
		InsecureSkipVerify: cfg.InsecureSkipVerify, //nolint:gosec // 仅在内网自签证书场景由管理员显式开启
		MinVersion:         tls.VersionTLS12,
	}
	timeout := s.smtpTimeout(cfg)
	dialer := &net.Dialer{Timeout: timeout}
	var conn net.Conn
	if cfg.Security == MailSecuritySSL {
		conn, err = tls.DialWithDialer(dialer, "tcp", addr, tlsCfg)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("%w: smtp dial %s: %v", ErrMailUnreachable, addr, err)
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(timeout))

	c, err := smtp.NewClient(conn, cfg.Host)
	if err != nil {
		return fmt.Errorf("%w: smtp handshake: %v", ErrMailUnreachable, err)
	}
	defer func() { _ = c.Close() }()

	if cfg.Security == MailSecurityStartTLS {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return fmt.Errorf("%w: smtp server does not offer STARTTLS", ErrMailConfigInvalid)
		}
		if err := c.StartTLS(tlsCfg); err != nil {
			return fmt.Errorf("%w: smtp starttls: %v", ErrMailUnreachable, err)
		}
		_ = conn.SetDeadline(time.Now().Add(timeout))
	}

	if cfg.Username != "" {
		if cfg.Security == MailSecurityNone {
			slog.Warn("smtp: sending credentials over an unencrypted connection",
				"host", cfg.Host, "port", port)
		}
		if err := c.Auth(smtpAuth(c, cfg)); err != nil {
			return fmt.Errorf("%w: smtp auth: %v", ErrMailSendFailed, err)
		}
	}

	if err := c.Mail(from); err != nil {
		return fmt.Errorf("%w: smtp MAIL FROM: %v", ErrMailSendFailed, err)
	}
	for _, to := range msg.To {
		if err := c.Rcpt(to); err != nil {
			return fmt.Errorf("%w: smtp RCPT TO %s: %v", ErrMailSendFailed, to, err)
		}
	}
	w, err := c.Data()
	if err != nil {
		return fmt.Errorf("%w: smtp DATA: %v", ErrMailSendFailed, err)
	}
	if _, err := w.Write(raw); err != nil {
		_ = w.Close()
		return fmt.Errorf("%w: smtp write body: %v", ErrMailUnreachable, err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("%w: smtp body rejected: %v", ErrMailSendFailed, err)
	}
	if err := c.Quit(); err != nil {
		return fmt.Errorf("%w: smtp quit: %v", ErrMailUnreachable, err)
	}
	return nil
}

func smtpAuth(c *smtp.Client, cfg *MailConfig) smtp.Auth {
	if ok, params := c.Extension("AUTH"); ok {
		mechs := strings.ToUpper(params)
		if !strings.Contains(mechs, "PLAIN") && strings.Contains(mechs, "LOGIN") {
			return &loginAuth{username: cfg.Username, password: cfg.Password}
		}
	}
	return &plainAuth{username: cfg.Username, password: cfg.Password}
}

type plainAuth struct {
	username, password string
}

func (a *plainAuth) Start(server *smtp.ServerInfo) (string, []byte, error) {
	resp := []byte("\x00" + a.username + "\x00" + a.password)
	return "PLAIN", resp, nil
}

func (a *plainAuth) Next(_ []byte, more bool) ([]byte, error) {
	if more {
		return nil, errors.New("mail: unexpected server challenge for PLAIN auth")
	}
	return nil, nil
}

type loginAuth struct {
	username, password string
}

func (a *loginAuth) Start(*smtp.ServerInfo) (string, []byte, error) {
	return "LOGIN", []byte(a.username), nil
}

func (a *loginAuth) Next(fromServer []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	if strings.Contains(strings.ToLower(strings.TrimSpace(string(fromServer))), "username") {
		return []byte(a.username), nil
	}
	return []byte(a.password), nil
}

type qingchenSendRequest struct {
	To          string               `json:"to"`
	Subject     string               `json:"subject,omitempty"`
	Body        string               `json:"body,omitempty"`
	From        string               `json:"from,omitempty"`
	TemplateID  int                  `json:"template_id,omitempty"`
	Variables   map[string]string    `json:"variables,omitempty"`
	ChannelID   int                  `json:"channel_id,omitempty"`
	Attachments []qingchenAttachment `json:"attachments,omitempty"`
}

type qingchenAttachment struct {
	Filename    string `json:"filename"`
	Content     string `json:"content,omitempty"`
	URL         string `json:"url,omitempty"`
	ContentType string `json:"content_type,omitempty"`
}

func (s *HTTPMailSender) sendQingchen(ctx context.Context, cfg *MailConfig, msg *MailMessage) error {
	if cfg.BaseURL == "" {
		return fmt.Errorf("%w: HTTP 通道未配置服务地址（base_url）", ErrMailConfigInvalid)
	}
	if cfg.APIKey == "" {
		return fmt.Errorf("%w: HTTP 通道未配置 API Key", ErrMailConfigInvalid)
	}
	if msg.Subject == "" && msg.HTML == "" && msg.TemplateID == 0 {
		return fmt.Errorf("%w: 邮件主题与正文不能同时为空（或改用 template_id）", ErrMailConfigInvalid)
	}
	atts, err := buildQingchenAttachments(msg.Attachments)
	if err != nil {
		return err
	}
	from := msg.From
	if from == "" {
		from = cfg.From
	}
	body := qingchenSendRequest{
		To:          strings.Join(msg.To, ","),
		Subject:     msg.Subject,
		Body:        msg.HTML,
		From:        from,
		TemplateID:  msg.TemplateID,
		Variables:   msg.Variables,
		ChannelID:   msg.ChannelID,
		Attachments: atts,
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("mail: marshal request: %w", err)
	}

	endpoint := strings.TrimRight(cfg.BaseURL, "/") + "/send"
	timeout := time.Duration(cfg.TimeoutSeconds) * time.Second
	if cfg.TimeoutSeconds <= 0 {
		timeout = mailHTTPDefaultTTL
	}

	for attempt := 0; ; attempt++ {
		status, data, retryAfter, err := s.postQingchen(ctx, endpoint, cfg.APIKey, payload, timeout)
		if err != nil {
			return err
		}
		switch status {
		case http.StatusAccepted:
			return nil
		case http.StatusTooManyRequests:
			if attempt >= mailHTTPMaxRetries {
				return fmt.Errorf("%w: 请求频率超限且重试 %d 次后仍被拒绝",
					ErrMailSendFailed, mailHTTPMaxRetries)
			}
			delay := backoffDelay(attempt, retryAfter)
			slog.Warn("mail: rate limited, backing off",
				"attempt", attempt+1, "delay", delay.String())
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(delay):
			}
			continue
		default:
			return fmt.Errorf("%w: HTTP %d: %s", ErrMailSendFailed, status, mailErrorMessage(data))
		}
	}
}

func (s *HTTPMailSender) postQingchen(
	ctx context.Context, endpoint, apiKey string, payload []byte, timeout time.Duration,
) (int, []byte, time.Duration, error) {
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return 0, nil, 0, fmt.Errorf("%w: %v", ErrMailConfigInvalid, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Accept", "application/json")

	resp, err := s.client.Do(req)
	if err != nil {
		return 0, nil, 0, fmt.Errorf("%w: %v", ErrMailUnreachable, err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return resp.StatusCode, nil, 0, fmt.Errorf("%w: %v", ErrMailUnreachable, err)
	}
	return resp.StatusCode, data, parseRetryAfter(resp.Header.Get("Retry-After")), nil
}

func mailErrorMessage(data []byte) string {
	var body struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(data, &body); err == nil && body.Error != "" {
		return body.Error
	}
	msg := strings.TrimSpace(string(data))
	if len(msg) > 200 {
		msg = msg[:200]
	}
	if msg == "" {
		msg = "empty response"
	}
	return msg
}

func parseRetryAfter(raw string) time.Duration {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	if secs, err := strconv.Atoi(raw); err == nil && secs >= 0 {
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(raw); err == nil {
		if d := time.Until(t); d > 0 {
			return d
		}
	}
	return 0
}

func backoffDelay(attempt int, retryAfter time.Duration) time.Duration {
	d := retryAfter
	if d <= 0 {
		d = mailHTTPBackoffBase << uint(attempt)
	}
	if d > mailHTTPMaxBackoff {
		d = mailHTTPMaxBackoff
	}
	return d
}

func buildQingchenAttachments(atts []MailAttachment) ([]qingchenAttachment, error) {
	out := make([]qingchenAttachment, 0, len(atts))
	for _, att := range atts {
		content, err := att.resolve()
		if err != nil {
			return nil, err
		}
		name := att.Filename
		if name == "" {
			name = filepath.Base(att.FilePath)
		}
		if name == "" {
			return nil, fmt.Errorf("%w: attachment filename is required", ErrMailConfigInvalid)
		}
		out = append(out, qingchenAttachment{
			Filename:    name,
			Content:     base64.StdEncoding.EncodeToString(content),
			ContentType: att.ContentType,
		})
	}
	return out, nil
}

func ValidateMailAddress(addr string) bool {
	addr = strings.TrimSpace(addr)
	if addr == "" || len(addr) > 254 || strings.ContainsAny(addr, "\r\n") {
		return false
	}
	parsed, err := mail.ParseAddress(addr)
	if err != nil {
		return false
	}
	if parsed.Address != addr {
		return false
	}
	at := strings.LastIndex(addr, "@")
	if at <= 0 || at == len(addr)-1 {
		return false
	}
	domain := addr[at+1:]
	return strings.Contains(domain, ".") && !strings.HasPrefix(domain, ".") &&
		!strings.HasSuffix(domain, ".")
}

func NormalizeMailAddress(addr string) string {
	addr = strings.TrimSpace(addr)
	at := strings.LastIndex(addr, "@")
	if at <= 0 || at == len(addr)-1 {
		return addr
	}
	return addr[:at] + "@" + strings.ToLower(addr[at+1:])
}

func AttachmentFromFile(path string) (MailAttachment, error) {
	info, err := os.Stat(path)
	if err != nil {
		return MailAttachment{}, fmt.Errorf("%w: %v", ErrMailConfigInvalid, err)
	}
	if info.IsDir() {
		return MailAttachment{}, fmt.Errorf("%w: %s is a directory", ErrMailConfigInvalid, path)
	}
	if info.Size() > MaxMailAttachmentBytes {
		return MailAttachment{}, fmt.Errorf("%w: attachment %s exceeds limit (10MB)",
			ErrMailConfigInvalid, filepath.Base(path))
	}
	return MailAttachment{Filename: filepath.Base(path), FilePath: path}, nil
}

func GenerateMailToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}
