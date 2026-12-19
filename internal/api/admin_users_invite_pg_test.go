package api

// 后台「用户」页两个按钮的真库回归：生成邀请链接 + 重置密码。
//
// 为什么必须上真库：这两个 handler 的失败点不在纯逻辑里，
//   - ensureCanManage 的自管理/最后一名 owner 判定要读 users 表；
//   - 邀请链接与 user_invite_tokens(user_id, tenant_id) 的读写绑定；
//   - 重置密码要真的把 bcrypt 写回 users.password_hash 才算数。
//
// 数据只用本文件自建的 tenant（tenant_id 孤岛），结束时按 tenant 清干净，
// 绝不碰真实账号（tenant 1 的 owner）。未设 CHIRON_TEST_PG_DSN 时整体 skip，
// 与 internal/db 的真库测试同一套范式。

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/JulyZ0/chiron-desktop/config"
	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"
)

const adminTestPassword = "OldPass!2345"

func adminPGPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("CHIRON_TEST_PG_DSN"))
	if dsn == "" {
		t.Skip("未设置 CHIRON_TEST_PG_DSN，跳过真库测试")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("连接失败：%v", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		t.Fatalf("ping 失败：%v", err)
	}
	db.PoolMu.Lock()
	prev := db.Pool
	db.Pool = pool
	db.PoolMu.Unlock()
	t.Cleanup(func() {
		db.PoolMu.Lock()
		db.Pool = prev
		db.PoolMu.Unlock()
		pool.Close()
	})
	return pool
}

// adminTestTenant 建一个只属于这条用例的 tenant，并保证起点是干净的。
func adminTestTenant(t *testing.T, pool *pgxpool.Pool, tenantID int16) {
	t.Helper()
	ctx := context.Background()
	for _, q := range []string{
		`DELETE FROM user_invite_tokens WHERE tenant_id = $1`,
		`DELETE FROM users WHERE tenant_id = $1`,
		`DELETE FROM tenants WHERE id = $1`,
	} {
		if _, err := pool.Exec(ctx, q, tenantID); err != nil {
			t.Fatalf("清理测试 tenant 失败：%v", err)
		}
	}
	if _, err := pool.Exec(ctx, `INSERT INTO tenants (id, name) VALUES ($1, $2)`,
		tenantID, "admin-users-test"); err != nil {
		t.Fatalf("建测试 tenant 失败：%v", err)
	}
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = pool.Exec(bg, `DELETE FROM user_invite_tokens WHERE tenant_id = $1`, tenantID)
		_, _ = pool.Exec(bg, `DELETE FROM users WHERE tenant_id = $1`, tenantID)
		_, _ = pool.Exec(bg, `DELETE FROM tenants WHERE id = $1`, tenantID)
	})
}

type adminTestUser struct {
	ID       string
	Email    string
	Username string
	Role     string
	Password string
}

func adminSeedUser(t *testing.T, pool *pgxpool.Pool, tenantID int16, role, email, username, password string) adminTestUser {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte(password), auth.BcryptCost)
	if err != nil {
		t.Fatalf("bcrypt 失败：%v", err)
	}
	var id string
	if err := pool.QueryRow(context.Background(),
		`INSERT INTO users (id, tenant_id, email, username, nickname, name,
		                    password_hash, password_set, role, status,
		                    must_change_password, created_at, updated_at)
		 VALUES (gen_random_uuid(), $1, $2, $3, $3, $3, $4, true, $5, 'active', false, NOW(), NOW())
		 RETURNING id`,
		tenantID, email, username, string(hash), role,
	).Scan(&id); err != nil {
		t.Fatalf("建测试用户失败：%v", err)
	}
	return adminTestUser{ID: id, Email: email, Username: username, Role: role, Password: password}
}

func adminTestHandler(cfg *config.Config) *AdminHandler {
	if cfg == nil {
		cfg = &config.Config{}
	}
	return NewAdminHandler(cfg, nil, nil, nil, nil)
}

func adminClaims(u adminTestUser, tenantID int16) *auth.Claims {
	return &auth.Claims{
		UserID:   u.ID,
		Email:    u.Email,
		Role:     u.Role,
		TenantID: tenantID,
		Perms:    auth.RolePermissions[u.Role],
	}
}

func adminServe(t *testing.T, h http.HandlerFunc, claims *auth.Claims, method, target, id string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, nil)
	if id != "" {
		req.SetPathValue("id", id)
	}
	if claims != nil {
		req = req.WithContext(auth.WithClaims(req.Context(), claims))
	}
	w := httptest.NewRecorder()
	h(w, req)
	return w
}

func adminDecode(t *testing.T, w *httptest.ResponseRecorder) (APIResponse, map[string]interface{}) {
	t.Helper()
	var resp struct {
		Success bool                   `json:"success"`
		Data    map[string]interface{} `json:"data"`
		Error   string                 `json:"error"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("响应不是 JSON：%q", w.Body.String())
	}
	return APIResponse{Success: resp.Success, Error: resp.Error}, resp.Data
}

func adminPasswordWorks(t *testing.T, pool *pgxpool.Pool, userID, password string) bool {
	t.Helper()
	var hash string
	if err := pool.QueryRow(context.Background(),
		`SELECT COALESCE(password_hash, '') FROM users WHERE id = $1`, userID).Scan(&hash); err != nil {
		t.Fatalf("读 password_hash 失败：%v", err)
	}
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}

// 1) owner 重置自己的密码：单账号实例（桌面版本地 owner）唯一的恢复路径。
func TestAdminResetUserPasswordForOwnerSelf(t *testing.T) {
	pool := adminPGPool(t)
	const tenantID = int16(32501)
	adminTestTenant(t, pool, tenantID)
	owner := adminSeedUser(t, pool, tenantID, "owner", "owner@admin-test.invalid", "owner-test", adminTestPassword)
	h := adminTestHandler(&config.Config{})

	w := adminServe(t, h.ResetUserPassword, adminClaims(owner, tenantID),
		http.MethodPost, "/v1/admin/users/"+owner.ID+"/password/reset", owner.ID)
	if w.Code != http.StatusOK {
		t.Fatalf("owner 重置自己的密码应当成功，实际 %d：%s", w.Code, w.Body.String())
	}
	resp, data := adminDecode(t, w)
	if !resp.Success {
		t.Fatalf("响应 success=false：%s", w.Body.String())
	}
	temp, _ := data["temporary_password"].(string)
	if temp == "" {
		t.Fatalf("必须返回 temporary_password，实际 %v", data)
	}
	if adminPasswordWorks(t, pool, owner.ID, adminTestPassword) {
		t.Fatal("旧口令重置后仍然可用")
	}
	if !adminPasswordWorks(t, pool, owner.ID, temp) {
		t.Fatal("新临时口令不可用")
	}
	var passwordSet, mustChange bool
	if err := pool.QueryRow(context.Background(),
		`SELECT COALESCE(password_set, false), COALESCE(must_change_password, false)
		   FROM users WHERE id = $1`, owner.ID).Scan(&passwordSet, &mustChange); err != nil {
		t.Fatalf("读重置后的状态失败：%v", err)
	}
	if !passwordSet || !mustChange {
		t.Fatalf("重置后 password_set/must_change_password 应当是 true/true，实际 %v/%v", passwordSet, mustChange)
	}
}

// 2) 重置别人的密码（原有语义，不能被修 bug 打断）。
func TestAdminResetUserPasswordForOtherUser(t *testing.T) {
	pool := adminPGPool(t)
	const tenantID = int16(32502)
	adminTestTenant(t, pool, tenantID)
	owner := adminSeedUser(t, pool, tenantID, "owner", "owner2@admin-test.invalid", "owner-test2", adminTestPassword)
	member := adminSeedUser(t, pool, tenantID, "user", "member2@admin-test.invalid", "member-test2", adminTestPassword)
	h := adminTestHandler(&config.Config{})

	w := adminServe(t, h.ResetUserPassword, adminClaims(owner, tenantID),
		http.MethodPost, "/v1/admin/users/"+member.ID+"/password/reset", member.ID)
	if w.Code != http.StatusOK {
		t.Fatalf("owner 重置成员密码应当成功，实际 %d：%s", w.Code, w.Body.String())
	}
	_, data := adminDecode(t, w)
	temp, _ := data["temporary_password"].(string)
	if temp == "" || !adminPasswordWorks(t, pool, member.ID, temp) {
		t.Fatalf("成员的新临时口令不可用：%v", data)
	}
	if adminPasswordWorks(t, pool, member.ID, adminTestPassword) {
		t.Fatal("成员的旧口令重置后仍然可用")
	}
}

// 3) 普通成员不能重置别人的密码（权限判定不能因为放行 owner 而失效）。
func TestAdminResetUserPasswordRejectsNonManager(t *testing.T) {
	pool := adminPGPool(t)
	const tenantID = int16(32503)
	adminTestTenant(t, pool, tenantID)
	alice := adminSeedUser(t, pool, tenantID, "user", "alice3@admin-test.invalid", "alice-test3", adminTestPassword)
	bob := adminSeedUser(t, pool, tenantID, "user", "bob3@admin-test.invalid", "bob-test3", adminTestPassword)
	h := adminTestHandler(&config.Config{})

	w := adminServe(t, h.ResetUserPassword, adminClaims(alice, tenantID),
		http.MethodPost, "/v1/admin/users/"+bob.ID+"/password/reset", bob.ID)
	if w.Code != http.StatusForbidden {
		t.Fatalf("普通成员重置他人密码应当 403，实际 %d：%s", w.Code, w.Body.String())
	}
	if !adminPasswordWorks(t, pool, bob.ID, adminTestPassword) {
		t.Fatal("被拒的重置请求不应该改到任何口令")
	}
}

// 4) owner 给自己生成邀请链接：链接必须是可直接用的绝对地址，token 与链接一致。
func TestCreateUserInviteForOwnerSelf(t *testing.T) {
	pool := adminPGPool(t)
	const tenantID = int16(32504)
	adminTestTenant(t, pool, tenantID)
	owner := adminSeedUser(t, pool, tenantID, "owner", "owner4@admin-test.invalid", "owner-test4", adminTestPassword)
	h := adminTestHandler(&config.Config{PublicBaseURL: "https://chat.example.test/"})

	w := adminServe(t, h.CreateUserInvite, adminClaims(owner, tenantID),
		http.MethodPost, "/v1/admin/users/"+owner.ID+"/invite", owner.ID)
	if w.Code != http.StatusOK {
		t.Fatalf("owner 给自己生成邀请链接应当成功，实际 %d：%s", w.Code, w.Body.String())
	}
	_, data := adminDecode(t, w)
	token, _ := data["token"].(string)
	link, _ := data["invite_url"].(string)
	if token == "" {
		t.Fatalf("响应缺 token：%v", data)
	}
	want := "https://chat.example.test/invite/" + token
	if link != want {
		t.Fatalf("邀请链接应当是 %q，实际 %q", want, link)
	}
	if !strings.HasPrefix(link, "http://") && !strings.HasPrefix(link, "https://") {
		t.Fatalf("邀请链接必须以 http(s):// 开头，实际 %q", link)
	}
	if got, _ := data["invite_path"].(string); got != "/invite/"+token {
		t.Fatalf("invite_path 应当是 /invite/<token>，实际 %q", got)
	}

	sum := sha256.Sum256([]byte(token))
	var storedTenant int16
	var expires time.Time
	if err := pool.QueryRow(context.Background(),
		`SELECT tenant_id, expires_at FROM user_invite_tokens WHERE token_hash = $1`,
		hex.EncodeToString(sum[:])).Scan(&storedTenant, &expires); err != nil {
		t.Fatalf("邀请 token 没有落库：%v", err)
	}
	if storedTenant != tenantID {
		t.Fatalf("token 落库 tenant=%d，期望 %d", storedTenant, tenantID)
	}
	if d := time.Until(expires); d < 23*time.Hour || d > 25*time.Hour {
		t.Fatalf("token 有效期异常：%v", d)
	}
}

// 5) 没配对外地址时回落到请求的 scheme+host（remote/服务模式的常规情形）。
func TestCreateUserInviteFallsBackToRequestHost(t *testing.T) {
	pool := adminPGPool(t)
	const tenantID = int16(32505)
	adminTestTenant(t, pool, tenantID)
	owner := adminSeedUser(t, pool, tenantID, "owner", "owner5@admin-test.invalid", "owner-test5", adminTestPassword)
	member := adminSeedUser(t, pool, tenantID, "user", "member5@admin-test.invalid", "member-test5", adminTestPassword)
	h := adminTestHandler(&config.Config{})

	req := httptest.NewRequest(http.MethodPost, "/v1/admin/users/"+member.ID+"/invite", nil)
	req.Host = "127.0.0.1:8123"
	req.RemoteAddr = "192.0.2.1:1234"
	req.SetPathValue("id", member.ID)
	req = req.WithContext(auth.WithClaims(req.Context(), adminClaims(owner, tenantID)))
	w := httptest.NewRecorder()
	h.CreateUserInvite(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("生成邀请链接应当成功，实际 %d：%s", w.Code, w.Body.String())
	}
	_, data := adminDecode(t, w)
	token, _ := data["token"].(string)
	link, _ := data["invite_url"].(string)
	if want := "http://127.0.0.1:8123/invite/" + token; link != want {
		t.Fatalf("没有对外地址时应当回落到请求 host，期望 %q，实际 %q", want, link)
	}
}

// 6) 桌面版本地模式：请求走进程内桥，r.Host 是假 authority "local"。
// 绝不能把这个假 authority 拼进邀请链接（旧实现给出的是 http://local/invite/<token>）。
func TestCreateUserInviteIgnoresInProcessBridgeAuthority(t *testing.T) {
	pool := adminPGPool(t)
	const tenantID = int16(32506)
	adminTestTenant(t, pool, tenantID)
	owner := adminSeedUser(t, pool, tenantID, "owner", "owner6@admin-test.invalid", "owner-test6", adminTestPassword)
	member := adminSeedUser(t, pool, tenantID, "user", "member6@admin-test.invalid", "member-test6", adminTestPassword)
	h := adminTestHandler(&config.Config{})

	req := httptest.NewRequest(http.MethodPost, "/v1/admin/users/"+member.ID+"/invite", nil)
	req.Host = "local"
	req.RemoteAddr = "127.0.0.1:0"
	req.SetPathValue("id", member.ID)
	req = req.WithContext(auth.WithClaims(req.Context(), adminClaims(owner, tenantID)))
	w := httptest.NewRecorder()
	h.CreateUserInvite(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("生成邀请链接应当成功，实际 %d：%s", w.Code, w.Body.String())
	}
	_, data := adminDecode(t, w)
	token, _ := data["token"].(string)
	link, _ := data["invite_url"].(string)
	if strings.Contains(link, "local") {
		t.Fatalf("邀请链接不能带进程内桥的假 authority，实际 %q", link)
	}
	if link != "" {
		t.Fatalf("没有可用对外地址时 invite_url 应为空，实际 %q", link)
	}
	if got, _ := data["invite_path"].(string); got != "/invite/"+token {
		t.Fatalf("invite_path 应当始终可用，实际 %q", got)
	}
	if note, _ := data["email_note"].(string); note != "public_base_url_missing" {
		t.Fatalf("email_note 应当指出缺对外地址，实际 %q", note)
	}
}

// 7) 邀请前缀的纯函数：过滤进程内桥的假 authority，配置值只认 http(s)。
// 这条不依赖数据库，CI 里也会跑。
func TestInviteBaseURLHelpers(t *testing.T) {
	usable := []string{
		"http://127.0.0.1:8080",
		"https://chat.example.com",
		"http://10.1.2.3",
		"http://localhost",
		"http://[::1]:8080",
	}
	for _, base := range usable {
		if !requestAuthorityUsable(base) {
			t.Fatalf("%q 应当被当成可用地址", base)
		}
	}
	for _, base := range []string{"http://local", "http://", "local"} {
		if requestAuthorityUsable(base) {
			t.Fatalf("%q 不该被当成可用地址（进程内桥的假 authority 就在这里）", base)
		}
	}

	if got := normalizePublicBase(" https://chat.example.com/chiron/ "); got != "https://chat.example.com/chiron" {
		t.Fatalf("合法前缀应当保留子路径并去掉尾斜杠，实际 %q", got)
	}
	for _, raw := range []string{"", "local", "http://", "ftp://chat.example.com", "chat.example.com"} {
		if got := normalizePublicBase(raw); got != "" {
			t.Fatalf("%q 不是合法的对外前缀，实际 %q", raw, got)
		}
	}

	r := httptest.NewRequest(http.MethodPost, "/v1/admin/users/x/invite", nil)
	r.Host = "local"
	h := adminTestHandler(&config.Config{PublicBaseURL: "https://chat.example.com/"})
	if got := h.inviteBaseURL(r); got != "https://chat.example.com" {
		t.Fatalf("配了对外地址就应当优先用它，实际 %q", got)
	}
}

// 8) 邀请链接本身要真的能用：AcceptInvite 之后旧口令失效、新口令生效、token 单次。
func TestAcceptInviteFromAdminLink(t *testing.T) {
	pool := adminPGPool(t)
	const tenantID = int16(32507)
	adminTestTenant(t, pool, tenantID)
	owner := adminSeedUser(t, pool, tenantID, "owner", "owner7@admin-test.invalid", "owner-test7", adminTestPassword)
	member := adminSeedUser(t, pool, tenantID, "user", "member7@admin-test.invalid", "member-test7", adminTestPassword)
	h := adminTestHandler(&config.Config{PublicBaseURL: "https://chat.example.test"})

	w := adminServe(t, h.CreateUserInvite, adminClaims(owner, tenantID),
		http.MethodPost, "/v1/admin/users/"+member.ID+"/invite", member.ID)
	if w.Code != http.StatusOK {
		t.Fatalf("生成邀请链接失败 %d：%s", w.Code, w.Body.String())
	}
	_, data := adminDecode(t, w)
	token, _ := data["token"].(string)

	const newPassword = "BrandNew!2345"
	accept := func() *httptest.ResponseRecorder {
		body := strings.NewReader(`{"token":"` + token + `","password":"` + newPassword + `"}`)
		req := httptest.NewRequest(http.MethodPost, "/v1/auth/invite/accept", body)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		AcceptInvite(rec, req)
		return rec
	}

	if got := accept(); got.Code != http.StatusOK {
		t.Fatalf("接受邀请失败 %d：%s", got.Code, got.Body.String())
	}
	if adminPasswordWorks(t, pool, member.ID, adminTestPassword) {
		t.Fatal("接受邀请后旧口令仍然可用")
	}
	if !adminPasswordWorks(t, pool, member.ID, newPassword) {
		t.Fatal("接受邀请后新口令不可用")
	}
	if got := accept(); got.Code == http.StatusOK {
		t.Fatalf("邀请 token 应当只能用一次，第二次却成功了：%s", got.Body.String())
	}
}
