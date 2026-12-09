package knowledge

import (
	"fmt"
	"strings"
)

// DefaultTenantID 是租户 ID 缺失时的兜底。
//
// 对应 config.DEFAULT_TENANT_ID。**共享知识库需要一个归属租户**：
// 没有租户的公开知识库如果按 0 查询，租户级可见性判断会全部失败。
const DefaultTenantID = 1

// KBTenantMax 是租户 ID 的上限（SMALLINT）。
const KBTenantMax = 32767

// KBVisibility 是知识库的三种可见性。
const (
	// VisibilityPrivate 表示仅创建者可见。
	VisibilityPrivate = "private"
	// VisibilityPublic 表示所有人可见。
	VisibilityPublic = "public"
	// VisibilityTenant 表示同租户可见。
	VisibilityTenant = "tenant"
)

// KBTenantOf 返回知识库的租户 ID。
//
// 对应 kb_visibility_tenant。**字段缺失时返回 0**：
// 有些查询不取 tenant_id 列，那时「没有租户」比「猜一个」安全。
func KBTenantOf(row map[string]any) int {
	if row == nil {
		return 0
	}
	value, exists := row["tenant_id"]
	if !exists {
		return 0
	}
	// 注意：本包已有的 toTenantInt 不做范围校验。
	// kb_access.py 调的是 tools.context.to_tenant_int，那个会把
	// 负数与超过 SMALLINT 上限的值归零。这里补齐。
	tenant := int(toTenantInt(value))
	if tenant < 0 || tenant > KBTenantMax {
		return 0
	}
	return tenant
}

// KBStorageTenantOf 返回知识库的存储租户。
//
// 对应 kb_storage_tenant。**缺失时兜底成 DefaultTenantID**：
// 存储与检索需要非零租户，0 会让查询条件失效。
func KBStorageTenantOf(row map[string]any) int {
	if tenant := KBTenantOf(row); tenant != 0 {
		return tenant
	}
	return DefaultTenantID
}

// KBAccessAllowed 判断用户能否访问知识库。
//
// 对应 kb_access_allowed。**三条放行路径**：
//
//  1. 是创建者
//  2. 可见性是 public
//  3. 可见性是 tenant 且同租户
//
// 第 3 条里的 `tenant_id or DEFAULT_TENANT_ID` 与 KBStorageTenantOf
// 一致：调用方传 0 时按默认租户比较，而不是永远不匹配。
func KBAccessAllowed(row map[string]any, userID string, tenantID int) bool {
	if row == nil {
		return false
	}

	if rowUserID, ok := row["user_id"].(string); ok && rowUserID == userID {
		return true
	}
	// user_id 可能是非字符串（数字等），用字符串化比较
	if userID != "" && asText(row["user_id"]) == userID {
		return true
	}

	visibility := asText(row["visibility"])
	if visibility == VisibilityPublic {
		return true
	}

	if visibility == VisibilityTenant {
		effective := tenantID
		if effective == 0 {
			effective = DefaultTenantID
		}
		return KBTenantOf(row) == effective
	}

	return false
}

// KBListWhere 构造列表查询的可见性条件。
//
// 对应 kb_list 里的 where 子句。**三条并列**：
// 本人 OR 公开 OR 同租户。
//
// 与 KBAccessAllowed 的差别：这里是批量查询的条件，
// 那里是单条的判断。两者必须语义一致，否则「列表里看得到
// 但打不开」或反之。
const KBListWhere = "(user_id = $1 OR visibility = 'public'" +
	" OR (visibility = 'tenant' AND tenant_id = $2))"

// NormalizeKBListLimit 归一列表返回条数。
//
// 对应 `if limit <= 0 or limit > 100: limit = 20`。
//
// **注意：越界是重置成默认值 20，不是夹到上限 100**。
// 这与大多数「夹取」的习惯不同，但源实现如此：
// 传 500 的调用方大概是想「多要点」，给 20 比给 100 更保守。
func NormalizeKBListLimit(limit int) int {
	if limit <= 0 || limit > 100 {
		return 20
	}
	return limit
}

// NormalizedKBListDefaultLimit 是列表的默认条数。
const NormalizedKBListDefaultLimit = 20

// 知识库工具的错误文案。对应 kb.py 里的各处 error。
const (
	// ErrKBAuthMissing 表示缺少认证上下文。
	ErrKBAuthMissing = "authentication context missing"
	// ErrKBRequired 表示缺必需参数。
	ErrKBRequired = "kb_id and query are required"
	// ErrKBNotFoundPrefix 是「找不到知识库」的前缀。
	ErrKBNotFoundPrefix = "knowledge base not found: "
	// ErrKBNotAuthorized 表示无权访问。
	ErrKBNotAuthorized = "not authorized to query this knowledge base"
	// ErrKBNetworkDenied 是隔离策略拒绝网络访问的错误码。
	ErrKBNetworkDenied = "isolation_network_denied"
)

// LocalProviders 是不需要网络的 provider。
//
// 对应 `{"local", "embedded", "builtin"}`。**只有这三个能在
// 离线策略下使用**：其余都依赖外部 API。
var LocalProviders = []string{"local", "embedded", "builtin"}

// IsLocalProvider 判断 provider 是否本地。
func IsLocalProvider(provider string) bool {
	normalized := toLowerTrim(provider)
	if normalized == "" {
		return false
	}
	for _, local := range LocalProviders {
		if normalized == local {
			return true
		}
	}
	return false
}

// KBProvider 返回知识库的 provider（小写）。
func KBProvider(row map[string]any) string {
	return toLowerTrim(asText(row["provider"]))
}

// CheckKBProviderPolicy 按隔离策略检查 provider 是否可用。
//
// 对应 kb_search 里的离线检查。返回空串表示允许。
//
// **离线策略下非本地 provider 要拒绝**：知识库 provider 可能是
// 外部嵌入服务，在离线会话里请求它会挂在超时上，
// 不如提前给出明确的拒绝理由。
func CheckKBProviderPolicy(row map[string]any, offline bool, networkMode, sourceNetwork string) string {
	if !offline {
		return ""
	}

	provider := KBProvider(row)
	if IsLocalProvider(provider) {
		return ""
	}

	display := provider
	if display == "" {
		display = "unknown"
	}
	return "isolation_network_denied: knowledge base provider '" + display +
		"' requires network access, but the session policy is " + networkMode +
		" (source=" + sourceNetwork + ")"
}

// FormatKBNotFound 构造「找不到知识库」的消息。
func FormatKBNotFound(kbID string) string {
	return ErrKBNotFoundPrefix + kbID
}

// KBListItem 是列表里的一项。对应 kb_list 的字典构造。
type KBListItem struct {
	ID            string
	Name          string
	Description   string
	Provider      string
	Visibility    string
	Status        string
	DocumentCount int
}

// Dict 转成对外字典。
func (k KBListItem) Dict() map[string]any {
	return map[string]any{
		"id":             k.ID,
		"name":           k.Name,
		"description":    k.Description,
		"provider":       k.Provider,
		"visibility":     k.Visibility,
		"status":         k.Status,
		"document_count": k.DocumentCount,
	}
}

// MapKBListRow 把一行映射成列表项。
//
// 对应列表推导式。**description 用空串兜底**：SQL 里已经
// `COALESCE(description, ”)`，但驱动仍可能给 nil。
func MapKBListRow(row map[string]any) KBListItem {
	return KBListItem{
		ID:            asText(row["id"]),
		Name:          asText(row["name"]),
		Description:   asText(row["description"]),
		Provider:      asText(row["provider"]),
		Visibility:    asText(row["visibility"]),
		Status:        asText(row["status"]),
		DocumentCount: asInt(row["document_count"]),
	}
}

// BuildKBList 构造列表结果。
func BuildKBList(rows []map[string]any) map[string]any {
	items := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		items = append(items, MapKBListRow(row).Dict())
	}
	return map[string]any{
		"count":           len(items),
		"knowledge_bases": items,
	}
}

// toLowerTrim 转小写并去空白。
func toLowerTrim(text string) string {
	return strings.ToLower(strings.TrimSpace(text))
}

// asText 取值并转成字符串。
func asText(value any) string {
	if value == nil {
		return ""
	}
	if text, ok := value.(string); ok {
		return text
	}
	return sprintValue(value)
}

// asInt 取值并转成整数。
func asInt(value any) int {
	switch typed := value.(type) {
	case bool:
		return 0
	case int:
		return typed
	case int32:
		return int(typed)
	case int64:
		return int(typed)
	case float32:
		return int(typed)
	case float64:
		return int(typed)
	}
	return 0
}

// sprintValue 把任意值转成字符串。
func sprintValue(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return fmt.Sprint(value)
}
