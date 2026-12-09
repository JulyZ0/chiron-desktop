package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"fmt"
	"strings"
)

// 技能接口的常量。对应 api/skills.py。
const (
	// SkillScopePrivate 是私有范围的规范表示。
	//
	// **空串而不是 "private"**：私有是默认范围，所以它用空串
	// 表示。这让「没指定 scope」与「指定了 private」走同一条
	// 路径，不必在每处判两种写法。
	SkillScopePrivate = ""
	// SkillScopeTenant 是租户共享范围。
	SkillScopeTenant = "tenant"
	// SkillScopeShared 是全局共享范围（只读，仅管理员可改）。
	SkillScopeShared = "shared"
	// SkillSHA256HexChars 是 sha256 摘要的十六进制长度。
	SkillSHA256HexChars = 64
	// SkillDigestPreviewChars 是错误消息里显示的摘要前缀长度。
	//
	// **12**：够用户肉眼对比两个摘要是否一致，又不足以让日志
	// 变成一份可用的哈希清单。
	SkillDigestPreviewChars = 12
)

// ---------- 范围归一 ----------

// SkillValidScope 归一一个技能范围。
//
// 对应 `_valid_scope`。**三支，一处归一**：
//
//	"" 或 "private" → **""**（私有是默认，用空串表示）
//	"tenant"        → "tenant"
//	其他            → 拒绝
//
// `"private"` 归一成空串而不是原样保留：如果两处都认，下游的
// 每处比较都要写 `scope in ("", "private")`——一处漏写就多一个
// 越权路径。**归一在一处，下游只需判一种。**
func SkillValidScope(scope string) (string, error) {
	switch scope {
	case "", "private":
		return SkillScopePrivate, nil
	case SkillScopeTenant:
		return SkillScopeTenant, nil
	default:
		return "", fmt.Errorf("invalid scope: must be 'tenant' or 'private'")
	}
}

// ---------- 完整性校验 ----------

// IsValidSkillSHA256 判断一个摘要是否为合法的 64 位小写十六进制。
//
// 对应 `len(declared) != 64 or any(c not in "0123456789abcdef" for c in declared)`。
//
// **只认小写**：调用方应先 `lower()`。混用大小写会让同一个
// 摘要有两种写法，而比较是逐字符的。
func IsValidSkillSHA256(declared string) bool {
	if len(declared) != SkillSHA256HexChars {
		return false
	}
	for _, char := range declared {
		if char >= '0' && char <= '9' {
			continue
		}
		if char >= 'a' && char <= 'f' {
			continue
		}
		return false
	}
	return true
}

// SkillIntegrityError 是一次完整性校验的失败原因。
type SkillIntegrityError struct {
	// Message 是给用户看的说明。
	Message string
}

// Error 实现 error。
func (e SkillIntegrityError) Error() string { return e.Message }

// VerifySkillInlineIntegrity 校验内联内容的 sha256。
//
// 对应 `_verify_inline_integrity`。**五步**：
//
//  1. 声明去空白并小写
//  2. 声明为空：`required` 时拒绝，否则通过
//  3. 声明必须是 64 位小写十六进制
//  4. 算实际摘要
//  5. **常数时间比较**
//
// 第 5 步用 `hmac.Equal` 而不是 `==`：普通字符串比较会在第一个
// 不同的字节处短路，于是攻击者能通过测量响应时间逐字节猜出
// 正确的摘要——**而猜出摘要等于绕过完整性校验**。
//
// 错误消息只显示前 12 字符：够用户对比，又不让日志变成一份可用
// 的哈希清单。
func VerifySkillInlineIntegrity(raw []byte, declared string,
	required bool) error {

	normalized := strings.ToLower(strings.TrimSpace(declared))

	// **声明为空**
	if normalized == "" {
		if required {
			return SkillIntegrityError{
				Message: "skill install requires a sha256 integrity digest",
			}
		}
		return nil
	}

	// **格式检查**
	if !IsValidSkillSHA256(normalized) {
		return SkillIntegrityError{
			Message: fmt.Sprintf("sha256 must be %d hex characters", SkillSHA256HexChars),
		}
	}

	digest := sha256.Sum256(raw)
	actual := fmt.Sprintf("%x", digest)

	// **常数时间比较**
	if !hmac.Equal([]byte(actual), []byte(normalized)) {
		return SkillIntegrityError{
			Message: fmt.Sprintf(
				"skill install integrity check failed: sha256 mismatch (declared %s…, got %s…)",
				normalized[:SkillDigestPreviewChars], actual[:SkillDigestPreviewChars]),
		}
	}
	return nil
}

// ---------- 载荷 ----------

// SkillPayload 把一条技能定义转成响应载荷。
//
// 对应 `_skill_payload`：`payload = s.to_dict(); payload["source"] = s.scope`。
//
// **`source` 是 scope 的别名**：前端用它显示「这条技能来自哪个
// 层」（私有 / 租户 / 全局共享）。保留两个名字是因为历史原因，
// 但值必须一致。
func SkillPayload(definition map[string]any, scope string) map[string]any {
	out := make(map[string]any, len(definition)+1)
	for key, value := range definition {
		out[key] = value
	}
	out["source"] = scope
	return out
}

// BuildSkillListResponse 构造技能列表响应。
//
// 对应 `list_skills` 的返回：`{"skills": [...], "count": len(skills)}`。
//
// `count` 是**单独字段**而不是让前端数数组长度：两者在某些
// 分页场景下会不同，而保留字段让协议有演进空间。
func BuildSkillListResponse(payloads []map[string]any) map[string]any {
	skills := make([]any, 0, len(payloads))
	for _, payload := range payloads {
		skills = append(skills, payload)
	}
	return map[string]any{
		"skills": skills,
		"count":  len(payloads),
	}
}

// ---------- 权限 ----------

// IsTenantAdmin 判断一个角色头是否表示管理员。
//
// 对应 `_is_tenant_admin`。**两个角色名**：`admin` 与 `owner`。
//
// 角色头做 `strip().lower()`：`" Admin "` 也是管理员。
func IsTenantAdmin(roleHeader string) bool {
	role := strings.ToLower(strings.TrimSpace(roleHeader))
	return role == "admin" || role == "owner"
}

// SkillMetaAction 是对元信息修改的处理方式。
type SkillMetaAction struct {
	// Forbidden 表示不允许修改。
	Forbidden bool
	// UseOverride 表示写一份私有覆盖而不是改原技能。
	UseOverride bool
	// Reason 是禁止时的说明。
	Reason string
}

// DecideSkillMetaAction 判断一次元信息修改该怎么处理。
//
// 对应 `patch_skill_meta` 里的两段判定。**三种结果**：
//
//  1. **全局共享层 + 非管理员** → 禁止（403）
//  2. **共享范围 + 非管理员**   → 写私有覆盖
//  3. 其他                      → 直接改原技能
//
// 第 1 道比第 2 道更严：全局共享层是**平台级**的，非管理员连
// 覆盖都不该做——覆盖会让「这一层的默认值」在用户视角下变得
// 不可预测。
//
// 顺序不能反：先判 `shared` 还是先判 `scope == "shared"` 会得到
// 不同结论（`shared` 为真但 scope 不是 `"shared"` 时应走覆盖）。
func DecideSkillMetaAction(shared, admin bool, scope string) SkillMetaAction {
	if shared && !admin && scope == SkillScopeShared {
		return SkillMetaAction{
			Forbidden: true,
			Reason: "this skill belongs to the global shared layer; " +
				"only a platform admin can modify it",
		}
	}
	if shared && !admin {
		return SkillMetaAction{UseOverride: true}
	}
	return SkillMetaAction{}
}

// BuildSkillOverrideMessage 构造覆盖保存后的提示。
//
// 对应 `patch_skill_meta` 里覆盖分支的 message：
//
//	"Skill 'X' was shared; saved a private override (auto-injected every turn)"
//	"Skill 'X' was shared; saved a private override (not auto-injected)"
//
// **括号里的两句话不同**：它告诉用户这次改动的**实际效果**，
// 而不是「保存成功」这种没有信息量的确认。
func BuildSkillOverrideMessage(name string, autoInject bool) string {
	effect := "(not auto-injected)"
	if autoInject {
		effect = "(auto-injected every turn)"
	}
	return fmt.Sprintf("Skill '%s' was shared; saved a private override %s", name, effect)
}

// BuildSkillUpdateMessage 构造直接修改后的提示。
//
// 对应非覆盖分支的 message。同样说明实际效果。
func BuildSkillUpdateMessage(name string, autoInject bool) string {
	effect := "not be auto-injected"
	if autoInject {
		effect = "be auto-injected every turn"
	}
	return fmt.Sprintf("Skill '%s' will %s", name, effect)
}

// ---------- 描述 ----------

// DescribeSkillList 返回技能列表的一行描述。
func DescribeSkillList(response map[string]any) string {
	count, _ := response["count"].(int)
	return fmt.Sprintf("skills: %d total", count)
}

// DescribeSkillIntegrity 返回完整性校验的一行描述。
//
// **不含摘要内容**：只报结果。
func DescribeSkillIntegrity(required bool, declared string) string {
	if strings.TrimSpace(declared) == "" {
		if required {
			return "skill integrity: required but no digest declared"
		}
		return "skill integrity: not required"
	}
	return "skill integrity: digest declared"
}
