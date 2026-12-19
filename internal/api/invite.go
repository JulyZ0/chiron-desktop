package api

import (
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/config"
	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"golang.org/x/crypto/bcrypt"
)

const inviteTokenTTL = 24 * time.Hour

const inviteTokenTTLSeconds = int(inviteTokenTTL / time.Second)

// inviteExpiryNotExpired 是「token 未过期」的判定基准。
//
// expires_at 是 timestamp WITHOUT time zone：pgx 写进去的是 time.Time 的本地墙上时间，
// 读回来又按 UTC 解释，于是 Go 侧算出来的有效期会漂一个时区差（实测 +08 环境读回
// 24h 的 token 变成 32h）；更要命的是进程 TZ 与 DB 会话 TZ 不一致时，token 真正
// 能活多久也跟着漂。所以有效期一律用数据库时钟算、统一按 UTC 存，比较也用同一基准。
const inviteExpiryNotExpired = `expires_at > (NOW() AT TIME ZONE 'UTC')`

// invitePathPrefix 是前端路由 /invite/:token 对应的路径前缀。
const invitePathPrefix = "/invite/"

// inviteBaseURL 解析邀请链接的对外前缀，顺序是「谁能被访问到就用谁」：
//
//  1. 配置里的 PUBLIC_BASE_URL（启动时已由系统设置同步进来）
//  2. 系统设置里保存的对外地址（改完还没重启时也能用）
//  3. 本次请求的 scheme+host，但只在这个 host 真的有人能访问时才算数
//
// 第 3 步必须过滤进程内桥的假 authority：桌面版本地模式的 API 调用不经 TCP，
// gatewaybridge 给 r.Host 填的是 "local"，拼出来的 http://local/invite/<token>
// 谁也打不开 —— 那比返回空值更坏，因为它看起来像个能用的链接。
func (h *AdminHandler) inviteBaseURL(r *http.Request) string {
	if h == nil {
		return ""
	}
	if h.cfg != nil {
		if base := normalizePublicBase(h.cfg.PublicBaseURL); base != "" {
			return base
		}
	}
	if saved := h.loadSavedServiceConfig(r); saved != nil {
		if v, ok := saved["public_base_url"].(string); ok {
			if base := normalizePublicBase(v); base != "" {
				return base
			}
		}
	}
	// 第 3 步只用请求本身的 scheme+host：把 PublicBaseURL 清掉再算，
	// 免得上一步那个「配了但格式不对」的值又被 publicBaseURL 原样带回来。
	hostOnly := &config.Config{}
	if h.cfg != nil {
		cfgCopy := *h.cfg
		cfgCopy.PublicBaseURL = ""
		hostOnly = &cfgCopy
	}
	if base := normalizePublicBase(publicBaseURL(hostOnly, r)); base != "" && requestAuthorityUsable(base) {
		return base
	}
	return ""
}

// normalizePublicBase 只留合法的 http(s) 前缀（含子路径），其余一律当没配。
func normalizePublicBase(raw string) string {
	v := strings.TrimSpace(raw)
	if v == "" {
		return ""
	}
	u, err := url.Parse(v)
	if err != nil || u.Host == "" {
		return ""
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return ""
	}
	return strings.TrimRight(v, "/")
}

// requestAuthorityUsable 判断请求里的 authority 是不是能被别人访问到的地址。
// 单段裸主机名（"local"）只可能来自进程内桥，直接丢；带端口 / IP / 域名才算数。
func requestAuthorityUsable(base string) bool {
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return false
	}
	authority := u.Host
	if _, _, splitErr := net.SplitHostPort(authority); splitErr == nil {
		return true
	}
	host := strings.Trim(authority, "[]")
	if net.ParseIP(host) != nil || host == "localhost" {
		return true
	}
	return strings.Contains(host, ".")
}

func (h *AdminHandler) CreateUserInvite(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	tenantID := h.adminTenant(r)
	target, err := loadManagedUser(r.Context(), tenantID, r.PathValue("id"))
	if err != nil {
		NotFound(w, "user not found")
		return
	}
	if userStatus(target.Status) != userStatusActive {
		BadRequest(w, "user is not active")
		return
	}
	// 邀请给自己是合法动作（桌面版唯一账号就是 owner 自己，这是它设置口令的入口），
	// 所以这里用独立的 action 名，不要再借用 reset_password。
	if err := ensureCanManage(r.Context(), claims, target, "invite"); err != nil {
		Forbidden(w, err.Error())
		return
	}

	raw, err := auth.GenerateMailToken()
	if err != nil {
		InternalError(w, "generate invite token failed")
		return
	}
	hash := sha256.Sum256([]byte(raw))
	tokenHash := hex.EncodeToString(hash[:])

	if _, err := db.GlobalDBManager.Exec(r.Context(),
		`DELETE FROM user_invite_tokens WHERE user_id = $1 AND used_at IS NULL`, target.ID,
	); err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "clear old invites failed")
		return
	}
	expiresAt := time.Now().Add(inviteTokenTTL)
	var storedExpiry time.Time
	if err := db.GlobalDBManager.QueryRow(r.Context(),
		`INSERT INTO user_invite_tokens (token_hash, user_id, tenant_id, expires_at, created_at)
		 VALUES ($1, $2, $3, (NOW() AT TIME ZONE 'UTC') + make_interval(secs => $4),
		         (NOW() AT TIME ZONE 'UTC'))
		 RETURNING expires_at`,
		tokenHash, target.ID, tenantID, inviteTokenTTLSeconds,
	).Scan(&storedExpiry); err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "create invite failed")
		return
	}
	if !storedExpiry.IsZero() {
		expiresAt = storedExpiry.UTC()
	}

	base := h.inviteBaseURL(r)
	invitePath := invitePathPrefix + raw
	inviteURL := ""
	if base != "" {
		inviteURL = base + invitePath
	}
	emailSent := false
	emailNote := ""
	if inviteURL == "" {
		emailNote = "public_base_url_missing"
	} else if !auth.ValidateMailAddress(target.Email) {
		emailNote = "invalid_recipient"
	} else if cfg := readMailRuntimeConfig(r.Context(), h.ensureSettingsStore()); cfg.validate() != nil {
		emailNote = "mail_not_configured"
	} else if err := sendInviteEmail(r.Context(), mailSenderFactory(), cfg, target.Email, inviteURL, expiresAt); err != nil {
		slog.Warn("invite email send failed", "user_id", target.ID, "error", err)
		emailNote = "mail_send_failed"
	} else {
		emailSent = true
	}
	db.AuditLog(r.Context(), claims.UserID, tenantID, "invite_created",
		"/v1/admin/users/"+target.ID+"/invite", "email="+maskEmail(target.Email)+" base="+base, r.RemoteAddr, nil)
	OK(w, map[string]interface{}{
		"invite_url": inviteURL,
		// 没有可用的对外地址时 invite_path 仍然能让前端给出一个能用的入口，
		// 也能把 token 拼成 link 手动发出去。
		"invite_path": invitePath,
		"base_url":    base,
		"token":       raw,
		"expires_at":  expiresAt.UTC().Format(time.RFC3339),
		"email_sent":  emailSent,
		"email_note":  emailNote,
	})
}

func AcceptInvite(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Token    string `json:"token"`
		Password string `json:"password"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}
	token := strings.TrimSpace(body.Token)
	if token == "" || body.Password == "" {
		BadRequest(w, "token and password are required")
		return
	}
	if ok, msg := auth.ValidatePasswordComplexity(body.Password); !ok {
		BadRequest(w, msg)
		return
	}
	if db.GlobalDBManager == nil {
		ServiceUnavailable(w, "user store unavailable")
		return
	}

	hash := sha256.Sum256([]byte(token))
	tokenHash := hex.EncodeToString(hash[:])
	var userID string
	var tenantID int16
	if err := db.GlobalDBManager.QueryRow(r.Context(),
		`SELECT user_id, tenant_id FROM user_invite_tokens
		  WHERE token_hash = $1 AND used_at IS NULL AND `+inviteExpiryNotExpired,
		tokenHash,
	).Scan(&userID, &tenantID); err != nil {
		BadRequest(w, "invite is invalid or expired")
		return
	}

	passwordHash, err := bcrypt.GenerateFromPassword([]byte(body.Password), auth.BcryptCost)
	if err != nil {
		InternalError(w, "set password failed")
		return
	}

	tag, err := db.GlobalDBManager.Exec(r.Context(),
		`UPDATE user_invite_tokens SET used_at = (NOW() AT TIME ZONE 'UTC')
		  WHERE token_hash = $1 AND used_at IS NULL AND `+inviteExpiryNotExpired, tokenHash)
	if err != nil || tag.RowsAffected() != 1 {
		BadRequest(w, "invite is invalid or expired")
		return
	}

	tag, err = db.GlobalDBManager.Exec(r.Context(),
		`UPDATE users
		    SET password_hash = $1, password_set = true, must_change_password = false,
		        password_changed_at = NOW(), updated_at = NOW()
		  WHERE id = $2 AND tenant_id = $3 AND COALESCE(status, 'active') = 'active'`,
		string(passwordHash), userID, tenantID)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "set password failed")
		return
	}
	if tag.RowsAffected() != 1 {
		BadRequest(w, "user is not active")
		return
	}

	if err := revokeUserSessions(r.Context(), userID); err != nil {
		slog.Warn("invite accepted but session revoke failed", "user_id", userID, "error", err)
	}
	db.AuditLog(r.Context(), userID, tenantID, "invite_accepted",
		"/v1/auth/invite/accept", "", r.RemoteAddr, nil)
	OK(w, map[string]interface{}{"user_id": userID})
}
