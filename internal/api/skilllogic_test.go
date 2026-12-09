package api

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"
)

func TestSkillLogicConstants(t *testing.T) {
	// **私有是空串**
	if SkillScopePrivate != "" {
		t.Fatalf("私有范围应是空串：%q", SkillScopePrivate)
	}
	if SkillScopeTenant != "tenant" {
		t.Fatalf("租户范围不对：%q", SkillScopeTenant)
	}
	if SkillScopeShared != "shared" {
		t.Fatalf("共享范围不对：%q", SkillScopeShared)
	}
	if SkillSHA256HexChars != 64 {
		t.Fatalf("摘要长度不对：%d", SkillSHA256HexChars)
	}
	if SkillDigestPreviewChars != 12 {
		t.Fatalf("预览长度不对：%d", SkillDigestPreviewChars)
	}
}

// ---------- 范围归一 ----------

// **三支，private 归一成空串**。
func TestSkillValidScope(t *testing.T) {
	// **空串 → 空串**
	if got, err := SkillValidScope(""); err != nil || got != "" {
		t.Fatalf("空串应得空串：%q %v", got, err)
	}

	// **"private" 归一成空串**
	if got, err := SkillValidScope("private"); err != nil || got != "" {
		t.Fatalf("private 应归一成空串：%q %v", got, err)
	}

	// tenant 原样
	if got, err := SkillValidScope("tenant"); err != nil || got != SkillScopeTenant {
		t.Fatalf("tenant 不对：%q %v", got, err)
	}

	// **其他被拒**
	for _, scope := range []string{"shared", "public", "TENANT", "Private", " "} {
		if _, err := SkillValidScope(scope); err == nil {
			t.Errorf("%q 应被拒", scope)
		}
	}
}

// **错误消息提到两个合法值**。
func TestSkillValidScopeMessage(t *testing.T) {
	_, err := SkillValidScope("bogus")

	if !strings.Contains(err.Error(), "tenant") {
		t.Fatalf("应提 tenant：%v", err)
	}
	if !strings.Contains(err.Error(), "private") {
		t.Fatalf("应提 private：%v", err)
	}
}

// ---------- 摘要格式 ----------

// **64 位小写十六进制**。
func TestIsValidSkillSHA256(t *testing.T) {
	valid := strings.Repeat("a", 64)
	if !IsValidSkillSHA256(valid) {
		t.Fatal("应合法")
	}

	// **数字与 a-f 混合**
	if !IsValidSkillSHA256(strings.Repeat("0", 32) + strings.Repeat("f", 32)) {
		t.Fatal("应合法")
	}

	// **长度不对**
	for _, length := range []int{0, 1, 63, 65, 128} {
		if IsValidSkillSHA256(strings.Repeat("a", length)) {
			t.Errorf("长度 %d 不该合法", length)
		}
	}

	// **非十六进制字符**
	if IsValidSkillSHA256(strings.Repeat("g", 64)) {
		t.Fatal("g 不该合法")
	}
	// **大写被拒**
	if IsValidSkillSHA256(strings.Repeat("A", 64)) {
		t.Fatal("大写应被拒")
	}
	// 空格
	if IsValidSkillSHA256(strings.Repeat("a", 63) + " ") {
		t.Fatal("空格不该合法")
	}
}

// ---------- 完整性校验 ----------

// **四步**。
func TestVerifySkillInlineIntegrity(t *testing.T) {
	data := []byte("skill content")
	digest := fmt.Sprintf("%x", sha256.Sum256(data))

	// 1. **声明为空 + 不要求 → 通过**
	if err := VerifySkillInlineIntegrity(data, "", false); err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	// 2. **声明为空 + 要求 → 拒绝**
	err := VerifySkillInlineIntegrity(data, "", true)
	if err == nil {
		t.Fatal("应报错")
	}
	if !strings.Contains(err.Error(), "requires a sha256") {
		t.Fatalf("消息不对：%v", err)
	}

	// 3. **格式错误 → 拒绝**
	err = VerifySkillInlineIntegrity(data, "abc", false)
	if err == nil {
		t.Fatal("应报错")
	}
	if !strings.Contains(err.Error(), "64 hex characters") {
		t.Fatalf("消息不对：%v", err)
	}

	// 4. **摘要匹配 → 通过**
	if err := VerifySkillInlineIntegrity(data, digest, false); err != nil {
		t.Fatalf("应通过：%v", err)
	}

	// 5. **摘要不匹配 → 拒绝**
	other := fmt.Sprintf("%x", sha256.Sum256([]byte("different")))
	err = VerifySkillInlineIntegrity(data, other, false)
	if err == nil {
		t.Fatal("应报错")
	}
	if !strings.Contains(err.Error(), "mismatch") {
		t.Fatalf("消息不对：%v", err)
	}
}

// **大写摘要被小写化**。
func TestVerifySkillInlineIntegrityUppercase(t *testing.T) {
	data := []byte("content")
	digest := fmt.Sprintf("%x", sha256.Sum256(data))

	// **大写也应通过**（内部会 lower）
	if err := VerifySkillInlineIntegrity(data, strings.ToUpper(digest), false); err != nil {
		t.Fatalf("大写应通过：%v", err)
	}

	// **带空白也应通过**
	if err := VerifySkillInlineIntegrity(data, "  "+digest+"  ", false); err != nil {
		t.Fatalf("空白应通过：%v", err)
	}
}

// **消息只显示前 12 字符**。
func TestVerifySkillInlineIntegrityPreviewOnly(t *testing.T) {
	data := []byte("content")
	declared := strings.Repeat("a", 64)

	err := VerifySkillInlineIntegrity(data, declared, false)
	if err == nil {
		t.Fatal("应报错")
	}

	message := err.Error()
	// **含 12 字符前缀**
	if !strings.Contains(message, strings.Repeat("a", SkillDigestPreviewChars)+"…") {
		t.Fatalf("应含前缀：%q", message)
	}
	// **不含完整摘要**
	if strings.Contains(message, declared) {
		t.Fatalf("不该含完整摘要：%q", message)
	}
}

// **常数时间比较**（用 hmac.Equal，不是 `==`）。
func TestVerifySkillInlineIntegrityConstantTime(t *testing.T) {
	data := []byte("x")
	digest := fmt.Sprintf("%x", sha256.Sum256(data))

	// **只在最后一字符不同**
	tampered := digest[:len(digest)-1] + differentLastChar(digest[len(digest)-1])

	err := VerifySkillInlineIntegrity(data, tampered, false)
	if err == nil {
		t.Fatal("应报错")
	}
	// 行为与「第一字符不同」一致（都是 mismatch）
	tamperedFirst := differentLastChar(digest[0]) + digest[1:]
	err2 := VerifySkillInlineIntegrity(data, tamperedFirst, false)
	if err2 == nil {
		t.Fatal("应报错")
	}
	// **两者消息结构相同**（不因位置不同而有差异）
	if strings.Count(err.Error(), "mismatch") != strings.Count(err2.Error(), "mismatch") {
		t.Fatal("消息结构应一致")
	}
}

// differentLastChar 返回一个与给定字符不同的十六进制字符。
func differentLastChar(char byte) string {
	if char == 'a' {
		return "b"
	}
	return "a"
}

// ---------- 载荷 ----------

// **source 是 scope 的别名**。
func TestSkillPayload(t *testing.T) {
	definition := map[string]any{"name": "my-skill", "version": "1.0"}
	payload := SkillPayload(definition, SkillScopeTenant)

	if payload["source"] != SkillScopeTenant {
		t.Fatalf("source 不对：%v", payload["source"])
	}
	if payload["name"] != "my-skill" {
		t.Fatalf("name 不对：%v", payload["name"])
	}
	// **多一个字段**
	if len(payload) != 3 {
		t.Fatalf("应有 3 个字段：%d", len(payload))
	}
	// **不改原 map**
	if _, exists := definition["source"]; exists {
		t.Fatal("不该改原 map")
	}
}

// **列表响应有两个字段**。
func TestBuildSkillListResponse(t *testing.T) {
	payloads := []map[string]any{
		{"name": "a"},
		{"name": "b"},
	}

	response := BuildSkillListResponse(payloads)

	if response["count"] != 2 {
		t.Fatalf("count 不对：%v", response["count"])
	}
	skills, ok := response["skills"].([]any)
	if !ok || len(skills) != 2 {
		t.Fatalf("skills 不对：%v", response["skills"])
	}

	// 空
	response = BuildSkillListResponse(nil)
	if response["count"] != 0 {
		t.Fatalf("count 应是 0：%v", response["count"])
	}
}

// ---------- 权限 ----------

// **admin 与 owner**。
func TestIsTenantAdmin(t *testing.T) {
	// 两个管理员角色
	for _, role := range []string{"admin", "owner"} {
		if !IsTenantAdmin(role) {
			t.Errorf("%q 应是管理员", role)
		}
	}

	// **大小写与空白**
	for _, role := range []string{" Admin ", "OWNER", "\tadmin\n"} {
		if !IsTenantAdmin(role) {
			t.Errorf("%q 应是管理员", role)
		}
	}

	// 非管理员
	for _, role := range []string{"", "user", "member", "viewer", "administrator"} {
		if IsTenantAdmin(role) {
			t.Errorf("%q 不该是管理员", role)
		}
	}
}

// ---------- 元信息动作 ----------

// **三种结果**。
func TestDecideSkillMetaAction(t *testing.T) {
	// 1. **全局共享层 + 非管理员 → 禁止**
	action := DecideSkillMetaAction(true, false, SkillScopeShared)
	if !action.Forbidden {
		t.Fatal("应禁止")
	}
	if action.Reason == "" {
		t.Fatal("应有原因")
	}
	if !strings.Contains(action.Reason, "platform admin") {
		t.Fatalf("应提平台管理员：%q", action.Reason)
	}

	// 2. **共享范围 + 非管理员 → 覆盖**
	action = DecideSkillMetaAction(true, false, SkillScopeTenant)
	if action.Forbidden {
		t.Fatal("不该禁止")
	}
	if !action.UseOverride {
		t.Fatal("应用覆盖")
	}

	// 3. **管理员 → 直接改**
	action = DecideSkillMetaAction(true, true, SkillScopeShared)
	if action.Forbidden || action.UseOverride {
		t.Fatalf("管理员应直接改：%+v", action)
	}

	// 4. **非共享 → 直接改**
	action = DecideSkillMetaAction(false, false, SkillScopeTenant)
	if action.Forbidden || action.UseOverride {
		t.Fatalf("非共享应直接改：%+v", action)
	}
}

// **第 1 道比第 2 道严**。
func TestDecideSkillMetaActionOrder(t *testing.T) {
	// shared 为真，scope 是 shared → 禁止（不是覆盖）
	action := DecideSkillMetaAction(true, false, SkillScopeShared)
	if action.UseOverride {
		t.Fatal("全局共享层不该走覆盖")
	}

	// shared 为真，scope 不是 shared → 覆盖
	action = DecideSkillMetaAction(true, false, SkillScopeTenant)
	if action.Forbidden {
		t.Fatal("不该禁止")
	}
}

// ---------- 消息 ----------

// **括号里的效果说明不同**。
func TestBuildSkillOverrideMessage(t *testing.T) {
	injected := BuildSkillOverrideMessage("my-skill", true)
	if !strings.Contains(injected, "auto-injected every turn") {
		t.Fatalf("应说每轮注入：%q", injected)
	}
	if !strings.Contains(injected, "my-skill") {
		t.Fatalf("应含名字：%q", injected)
	}
	if !strings.Contains(injected, "private override") {
		t.Fatalf("应说覆盖：%q", injected)
	}

	notInjected := BuildSkillOverrideMessage("my-skill", false)
	if !strings.Contains(notInjected, "not auto-injected") {
		t.Fatalf("应说不注入：%q", notInjected)
	}
	// **两条消息不同**
	if injected == notInjected {
		t.Fatal("消息应不同")
	}
}

func TestBuildSkillUpdateMessage(t *testing.T) {
	injected := BuildSkillUpdateMessage("s", true)
	if !strings.Contains(injected, "be auto-injected") {
		t.Fatalf("应说注入：%q", injected)
	}

	notInjected := BuildSkillUpdateMessage("s", false)
	if !strings.Contains(notInjected, "not be auto-injected") {
		t.Fatalf("应说不注入：%q", notInjected)
	}
}

// ---------- 描述 ----------

func TestDescribeSkillList(t *testing.T) {
	desc := DescribeSkillList(map[string]any{"count": 5})

	if !strings.Contains(desc, "5 total") {
		t.Fatalf("描述不对：%q", desc)
	}
}

// **不含摘要内容**。
func TestDescribeSkillIntegrity(t *testing.T) {
	// 无声明且不要求
	if got := DescribeSkillIntegrity(false, ""); !strings.Contains(got, "not required") {
		t.Fatalf("应说不要求：%q", got)
	}

	// 无声明但要求
	if got := DescribeSkillIntegrity(true, ""); !strings.Contains(got, "required but no digest") {
		t.Fatalf("应说缺声明：%q", got)
	}

	// 有声明
	digest := strings.Repeat("a", 64)
	desc := DescribeSkillIntegrity(true, digest)
	if strings.Contains(desc, digest) {
		t.Fatalf("不该含摘要：%q", desc)
	}
	if !strings.Contains(desc, "declared") {
		t.Fatalf("应说已声明：%q", desc)
	}
}

// ---------- 端到端 ----------

// 一次技能安装的完整性校验链。
func TestSkillInstallIntegrityEndToEnd(t *testing.T) {
	content := []byte("---\nname: my-skill\n---\n# Skill body")
	digest := fmt.Sprintf("%x", sha256.Sum256(content))

	// 1. **必填且提供正确摘要 → 通过**
	if err := VerifySkillInlineIntegrity(content, digest, true); err != nil {
		t.Fatalf("应通过：%v", err)
	}

	// 2. **必填但没给 → 拒绝**
	if err := VerifySkillInlineIntegrity(content, "", true); err == nil {
		t.Fatal("应拒绝")
	}

	// 3. **给了错误摘要 → 拒绝**
	wrong := fmt.Sprintf("%x", sha256.Sum256([]byte("tampered")))
	if err := VerifySkillInlineIntegrity(content, wrong, true); err == nil {
		t.Fatal("应拒绝篡改")
	}

	// 4. **内容被改 → 摘要不匹配**
	modified := append([]byte{}, content...)
	modified[0] = 'X'
	if err := VerifySkillInlineIntegrity(modified, digest, true); err == nil {
		t.Fatal("应拒绝被改的内容")
	}

	// 5. 描述
	if !strings.Contains(DescribeSkillIntegrity(true, digest), "declared") {
		t.Fatal("描述不对")
	}
}

// 一次技能元信息修改的完整链。
func TestSkillMetaPatchEndToEnd(t *testing.T) {
	// 1. **非管理员改全局共享层 → 403**
	action := DecideSkillMetaAction(true, false, SkillScopeShared)
	if !action.Forbidden {
		t.Fatal("应禁止")
	}

	// 2. **非管理员改租户技能 → 写覆盖**
	action = DecideSkillMetaAction(true, false, SkillScopeTenant)
	if !action.UseOverride {
		t.Fatal("应写覆盖")
	}
	message := BuildSkillOverrideMessage("shared-skill", true)
	if !strings.Contains(message, "auto-injected every turn") {
		t.Fatalf("消息不对：%q", message)
	}

	// 3. **管理员 → 直接改**
	action = DecideSkillMetaAction(true, true, SkillScopeShared)
	if action.Forbidden || action.UseOverride {
		t.Fatal("应直接改")
	}
	message = BuildSkillUpdateMessage("platform-skill", false)
	if !strings.Contains(message, "not be auto-injected") {
		t.Fatalf("消息不对：%q", message)
	}

	// 4. **角色头识别**
	if !IsTenantAdmin("owner") {
		t.Fatal("owner 应是管理员")
	}
	if IsTenantAdmin("user") {
		t.Fatal("user 不该是管理员")
	}
}

// 范围归一的一致性链。
func TestSkillScopeConsistencyEndToEnd(t *testing.T) {
	// 1. **两种私有写法归一到同一个值**
	fromEmpty, _ := SkillValidScope("")
	fromPrivate, _ := SkillValidScope("private")

	if fromEmpty != fromPrivate {
		t.Fatalf("两种私有写法应归一：%q vs %q", fromEmpty, fromPrivate)
	}

	// 2. **归一后的值可以当作 scope 传下去**
	payload := SkillPayload(map[string]any{"name": "s"}, fromPrivate)
	if payload["source"] != SkillScopePrivate {
		t.Fatalf("source 不对：%v", payload["source"])
	}

	// 3. **tenant 保持独立**
	fromTenant, _ := SkillValidScope("tenant")
	if fromTenant == fromPrivate {
		t.Fatal("tenant 应不同于私有")
	}
}
