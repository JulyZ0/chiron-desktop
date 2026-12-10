package api

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/id"
	"github.com/JulyZ0/chiron-desktop/internal/knowledge"
)

// 知识库创建（`POST /v1/kb`）的 Go 实现。
//
// 对应 Python `knowledge.create_knowledge_base`。三条校验按 Python 的顺序：
//
//	1. name 非空                      → 400 "name must not be empty"
//	2. visibility ∈ {public,private,tenant} → 400
//	3. provider 必须在已知集合里，且**与用户当前生效的 provider 一致** → 400 / 409
//
// 第 3 条容易忽略：知识库的 provider 不是随便填的，必须与 `user_knowledge_settings`
// 里生效的 provider 对齐，否则检索时会拿错服务。所以这里先读用户设置。
//
// 插入时 `status` 固定 `disabled`、`config` 固定 `{}`——与 Python 一致：
// 新库还没索引过，状态就该是 disabled，等索引流程把它推到 indexing/ready。

// kbInsertSQL 与 Python 的插入语句一致。
const kbInsertSQL = `INSERT INTO knowledge_bases
        (id, tenant_id, user_id, name, description, provider, visibility, status,
         config, created_at, updated_at)
  VALUES ($1, $2, $3, $4, $5, $6, $7, $8, '{}'::jsonb, $9, $9)`

// kbUserSettingsSQL 读用户知识库设置（判断当前生效 provider）。
const kbUserSettingsSQL = `SELECT provider FROM user_knowledge_settings WHERE user_id = $1`

// KBCreateRequest 是创建请求体。
type KBCreateRequest struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Provider    string `json:"provider"`
	Visibility  string `json:"visibility"`
}

// KBCreateResult 是创建结果。
type KBCreateResult struct {
	Item   map[string]any
	Status int
	Code   string
	Error  string
}

// CreateKnowledgeBaseLocal 创建知识库并返回序列化后的详情。
func CreateKnowledgeBaseLocal(ctx context.Context, req KBCreateRequest, userID, tenantID string) KBCreateResult {
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return KBCreateResult{Status: http.StatusBadRequest, Code: "invalid_name",
			Error: "name must not be empty"}
	}

	visibility := strings.TrimSpace(req.Visibility)
	if visibility == "" {
		visibility = knowledge.VisibilityPrivate
	}
	if !isAllowedKBVisibility(visibility) {
		return KBCreateResult{Status: http.StatusBadRequest, Code: "invalid_visibility",
			Error: "visibility must be 'public', 'private', or 'tenant'"}
	}

	if db.GlobalDBManager == nil {
		return KBCreateResult{Status: http.StatusServiceUnavailable, Code: "db_unavailable",
			Error: "database unavailable"}
	}

	// 用户当前生效的 provider（对应 Python `_load_user_provider`）。
	storedProvider := ""
	if row, err := db.GlobalDBManager.FetchOne(ctx, kbUserSettingsSQL, userID); err == nil && row != nil {
		storedProvider = kbText(row["provider"])
	}
	currentProvider := knowledge.EffectiveProviderName(
		&knowledge.UserKnowledgeSettings{Provider: storedProvider},
		knowledge.BuiltinServiceURL(strings.TrimSpace(os.Getenv("KNOWLEDGE_SERVICE_URL"))),
	)

	requested := strings.TrimSpace(req.Provider)
	if requested != "" {
		if !knowledge.IsKnownProvider(requested) {
			return KBCreateResult{Status: http.StatusBadRequest, Code: "invalid_provider",
				Error: "provider must be one of " + strings.Join(knowledge.KnownProviders, ", ")}
		}
		if requested != currentProvider {
			return KBCreateResult{Status: http.StatusConflict, Code: "provider_mismatch",
				Error: "知识库 provider 必须与当前设置一致（当前为 " + currentProvider + "）"}
		}
	}

	kbID, idErr := id.UUID()
	if idErr != nil {
		return KBCreateResult{Status: http.StatusInternalServerError, Code: "kb_create_failed",
			Error: "cannot allocate knowledge base id"}
	}
	effectiveTenant := tenantID
	if strings.TrimSpace(effectiveTenant) == "" {
		effectiveTenant = itoaKB(knowledge.DefaultTenantID)
	}

	configJSON := json.RawMessage(`{}`)
	if _, execErr := db.GlobalDBManager.Exec(ctx, kbInsertSQL,
		kbID, effectiveTenant, userID, name, strings.TrimSpace(req.Description),
		currentProvider, visibility, knowledge.StatusDisabled,
		kbNowNaive(), configJSON); execErr != nil {
		return KBCreateResult{Status: http.StatusInternalServerError, Code: "kb_create_failed",
			Error: "insert knowledge base failed"}
	}

	detail := GetKnowledgeBaseLocal(ctx, kbID, userID, effectiveTenant)
	if !detail.Found {
		// 插进去了却读不出来：不要回 200，那会让前端拿着空卡片。
		return KBCreateResult{Status: http.StatusInternalServerError, Code: "kb_create_failed",
			Error: "created knowledge base is not readable"}
	}
	return KBCreateResult{Item: detail.Item, Status: http.StatusOK}
}

// KnowledgeBaseCreateHandler 是 `POST /v1/kb` 的本地实现。
func KnowledgeBaseCreateHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		claims := auth.GetClaims(r.Context())
		if claims == nil {
			Unauthorized(w, ErrAuthRequired)
			return
		}
		var body KBCreateRequest
		if err := DecodeJSON(w, r, &body); err != nil {
			BadRequest(w, ErrInvalidReq)
			return
		}
		result := CreateKnowledgeBaseLocal(r.Context(), body, claims.UserID, kbTenantString(claims))
		if result.Status != http.StatusOK {
			JSONWithCode(w, result.Status, result.Code, nil, result.Error)
			return
		}
		OK(w, result.Item)
	}
}

// isAllowedKBVisibility 判断可见性取值。
func isAllowedKBVisibility(value string) bool {
	switch value {
	case knowledge.VisibilityPrivate, knowledge.VisibilityPublic, knowledge.VisibilityTenant:
		return true
	}
	return false
}

// itoaKB 是极简整数转字符串（避免为了一个转换引入依赖）。
func itoaKB(value int) string {
	if value == 0 {
		return "0"
	}
	negative := value < 0
	if negative {
		value = -value
	}
	digits := make([]byte, 0, 8)
	for value > 0 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
		value /= 10
	}
	if negative {
		return "-" + string(digits)
	}
	return string(digits)
}

// kbNowNaive 返回 UTC 的"无时区"时间（对应 Python `_now_naive`）。
//
// 库里的列是 `timestamp without time zone`，写带时区的值会被驱动截断，
// 这里统一按 UTC 去掉时区，保证与 Python 写入的值语义一致。
func kbNowNaive() time.Time {
	return time.Now().UTC()
}
