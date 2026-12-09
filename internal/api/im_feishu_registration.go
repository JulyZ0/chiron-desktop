package api


import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/id"
	"github.com/JulyZ0/chiron-desktop/internal/im"

	"github.com/larksuite/oapi-sdk-go/v3/scene/registration"
)

const (
	feishuRegistrationTTL = 10 * time.Minute
	feishuQRWaitTimeout   = 20 * time.Second
)

type feishuRegistrationState struct {
	mu sync.Mutex

	status    string
	err       string
	qrURL     string
	expiresAt time.Time
	conn      *im.Connection

	label   string
	domain  string
	config  im.ConnectionConfig
	userID  string
	tenant  int16
	started time.Time

	cancel context.CancelFunc
}

func (s *feishuRegistrationState) setStatus(status, errText string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status = status
	s.err = errText
}

func (s *feishuRegistrationState) snapshot() (status, errText, qrURL string, expiresAt time.Time, conn *im.Connection) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status, s.err, s.qrURL, s.expiresAt, s.conn
}

func (h *IMHandler) FeishuRegisterStart(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	if claims.APIKey {
		Forbidden(w, "IM bot configuration requires interactive login")
		return
	}
	var body struct {
		Label  string              `json:"label"`
		Domain string              `json:"domain"`
		Config im.ConnectionConfig `json:"config"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}
	body.Label = strings.TrimSpace(body.Label)
	if body.Label == "" {
		body.Label = "飞书机器人"
	}
	body.Domain = strings.ToLower(strings.TrimSpace(body.Domain))
	if body.Domain == "" {
		body.Domain = "feishu"
	}
	if body.Domain != "feishu" && body.Domain != "lark" {
		BadRequest(w, "domain must be feishu or lark")
		return
	}
	if body.Config.ToolsMode == "" {
		body.Config.ToolsMode = "ask"
	}

	key, err := id.UUID()
	if err != nil {
		InternalError(w, "generate id failed")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), feishuRegistrationTTL)
	st := &feishuRegistrationState{
		status:    "pending",
		expiresAt: time.Now().Add(feishuRegistrationTTL),
		label:     body.Label,
		domain:    body.Domain,
		config:    body.Config,
		userID:    claims.UserID,
		tenant:    claims.TenantID,
		started:   time.Now(),
		cancel:    cancel,
	}

	h.mu.Lock()
	for k, old := range h.feishuReg {
		if time.Now().After(old.expiresAt) {
			delete(h.feishuReg, k)
		}
	}
	h.feishuReg[key] = st
	h.mu.Unlock()

	qrCh := make(chan *registration.QRCodeInfo, 1)
	errCh := make(chan error, 1)
	go h.runFeishuRegistration(ctx, st, qrCh, errCh)

	var qr *registration.QRCodeInfo
	select {
	case qr = <-qrCh:
	case runErr := <-errCh:
		cancel()
		h.dropFeishuReg(key)
		BadRequest(w, "飞书扫码流程启动失败："+runErr.Error())
		return
	case <-time.After(feishuQRWaitTimeout):
		cancel()
		h.dropFeishuReg(key)
		BadRequest(w, "飞书扫码流程启动超时，请检查网络后重试")
		return
	case <-r.Context().Done():
		return
	}
	if qr == nil || strings.TrimSpace(qr.URL) == "" {
		cancel()
		h.dropFeishuReg(key)
		BadRequest(w, "飞书未返回有效的二维码链接")
		return
	}
	st.mu.Lock()
	st.qrURL = qr.URL
	st.mu.Unlock()

	db.AuditLog(r.Context(), claims.UserID, claims.TenantID, "im.feishu.registration.start",
		"feishu_registration:"+key, "domain="+body.Domain, remoteIP(r),
		map[string]any{"session": key, "domain": body.Domain})

	OK(w, map[string]any{
		"session_key": key,
		"qr_url":      qr.URL,
		"expires_at":  st.expiresAt.UTC().Format(time.RFC3339),
	})
}

func (h *IMHandler) dropFeishuReg(key string) {
	h.mu.Lock()
	delete(h.feishuReg, key)
	h.mu.Unlock()
}

func (h *IMHandler) FeishuRegisterPoll(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	var body struct {
		SessionKey string `json:"session_key"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}
	h.mu.Lock()
	pending := h.feishuReg[body.SessionKey]
	h.mu.Unlock()
	if pending == nil || pending.userID != claims.UserID || pending.tenant != claims.TenantID {
		BadRequest(w, "扫码会话已过期，请重新生成二维码")
		return
	}
	status, errText, _, expiresAt, conn := pending.snapshot()
	if time.Now().After(expiresAt) && status == "pending" {
		pending.setStatus("expired", "二维码已过期，请重新生成")
		status = "expired"
	}
	out := map[string]any{"status": status, "expires_at": expiresAt.UTC().Format(time.RFC3339)}
	if errText != "" {
		out["error"] = errText
	}
	if conn != nil {
		out["connection"] = imView(*conn)
	}
	OK(w, out)
}

func (h *IMHandler) runFeishuRegistration(ctx context.Context, st *feishuRegistrationState, qrCh chan<- *registration.QRCodeInfo, errCh chan<- error) {
	defer st.cancel()

	result, err := registration.RegisterApp(ctx, &registration.Options{
		Source:     "chiron",
		CreateOnly: true,
		AppPreset: &registration.AppPreset{
			Name: st.label,
			Desc: "Chiron AI Agent",
		},
		Addons: &registration.AppAddons{
			Scopes: registration.AppAddonsScopes{
				Tenant: []string{"im:message", "im:message:send_as_bot"},
			},
			Events: registration.AppAddonsEvents{
				Items: registration.AppAddonsEventItems{
					Tenant: []string{"im.message.receive_v1"},
				},
			},
			Callbacks: registration.AppAddonsCallbacks{
				Items: []string{"card.action.trigger"},
			},
		},
		OnQRCode: func(info *registration.QRCodeInfo) {
			select {
			case qrCh <- info:
			default:
			}
		},
	})
	if err != nil {
		select {
		case errCh <- err:
		default:
		}
		var denied *registration.AccessDeniedError
		var expired *registration.ExpiredError
		switch {
		case errors.As(err, &denied):
			st.setStatus("denied", "已拒绝授权")
		case errors.As(err, &expired):
			st.setStatus("expired", "二维码已过期，请重新生成")
		case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
			st.setStatus("expired", "扫码流程已超时，请重新生成")
		default:
			st.setStatus("error", "飞书应用创建失败："+err.Error())
		}
		return
	}
	if strings.TrimSpace(result.ClientID) == "" || strings.TrimSpace(result.ClientSecret) == "" {
		select {
		case errCh <- errors.New("飞书未返回应用凭据"):
		default:
		}
		st.setStatus("error", "飞书未返回应用凭据")
		return
	}

	domain := st.domain
	if result.UserInfo != nil && strings.EqualFold(result.UserInfo.TenantBrand, "lark") {
		domain = "lark"
	}
	secret := im.Secret{AppSecret: result.ClientSecret}
	cipher, err := h.store.EncryptSecret(secret)
	if err != nil {
		st.setStatus("error", "凭据加密失败")
		return
	}
	connID, err := id.UUID()
	if err != nil {
		st.setStatus("error", "生成连接 id 失败")
		return
	}
	config := st.config
	config.AppID = result.ClientID
	config.Mode = "websocket"
	conn := im.Connection{
		ID: connID, TenantID: st.tenant, UserID: st.userID,
		Provider: "feishu", Domain: domain, Label: st.label,
		Enabled: true, Status: "disabled", SecretCipher: cipher, Config: config,
	}
	if err := h.store.InsertConnection(context.Background(), conn); err != nil {
		st.setStatus("error", "保存连接失败："+err.Error())
		return
	}
	profile, err := h.store.EnsureProfile(context.Background(), conn)
	if err != nil {
		_ = h.store.DeleteConnection(context.Background(), st.tenant, st.userID, conn.ID)
		st.setStatus("error", "创建机器人 Profile 失败")
		return
	}
	conn.AgentID = profile.AgentID

	st.mu.Lock()
	st.status = "confirmed"
	st.conn = &conn
	st.mu.Unlock()

	h.rt.StartConnection(context.Background(), conn)
	db.AuditLog(context.Background(), st.userID, st.tenant, "im.feishu.registration.confirm",
		"im_bot_connections:"+conn.ID, "domain="+domain, "",
		map[string]any{"connection_id": conn.ID, "provider": "feishu", "domain": domain})
}
