package knowledge

import (
	"strings"
	"testing"
)

func TestModelOverrideKeys(t *testing.T) {
	if len(ModelOverrideKeys) != 2 {
		t.Fatalf("应有 2 个覆盖项，实际 %d", len(ModelOverrideKeys))
	}
	for _, key := range []string{"index_model", "chat_model"} {
		found := false
		for _, known := range ModelOverrideKeys {
			if known == key {
				found = true
			}
		}
		if !found {
			t.Errorf("缺少 %q", key)
		}
	}
	if MaxModelNameLength != 120 {
		t.Fatalf("长度上限应为 120，实际 %d", MaxModelNameLength)
	}
}

// ---------- provider 判定 ----------

// 有内置服务时才是 selfhosted：没有却报 selfhosted，后续调用会全失败在「连不上」。
func TestDefaultProvider(t *testing.T) {
	if got := DefaultProvider("http://localhost:8080"); got != ProviderSelfhosted {
		t.Fatalf("有内置服务应为 selfhosted，实际 %q", got)
	}
	if got := DefaultProvider(""); got != "" {
		t.Fatalf("无内置服务应返回空，实际 %q", got)
	}
	if got := DefaultProvider("   "); got != "" {
		t.Fatalf("空白应视为无，实际 %q", got)
	}
}

func TestEffectiveProviderName(t *testing.T) {
	// 用户显式选的优先
	stored := &UserKnowledgeSettings{Provider: ProviderCloud}
	if got := EffectiveProviderName(stored, "http://x"); got != ProviderCloud {
		t.Fatalf("应优先用户的，实际 %q", got)
	}

	// 用户没选时退到默认
	stored = &UserKnowledgeSettings{Provider: ""}
	if got := EffectiveProviderName(stored, "http://x"); got != ProviderSelfhosted {
		t.Fatalf("应退到默认，实际 %q", got)
	}

	// 完全没有记录
	if got := EffectiveProviderName(nil, "http://x"); got != ProviderSelfhosted {
		t.Fatalf("无记录应退到默认，实际 %q", got)
	}
	if got := EffectiveProviderName(nil, ""); got != "" {
		t.Fatalf("无记录且无内置服务应为空，实际 %q", got)
	}
}

// ---------- 保存校验 ----------

func TestValidateSaveInputBasics(t *testing.T) {
	// 缺 user_id
	_, _, err := ValidateSaveInput(SaveInput{Provider: ProviderSelfhosted})
	if err == nil {
		t.Fatal("缺 user_id 应报错")
	}
	if !errorsIs(err, ErrKnowledge) {
		t.Fatalf("应是知识库错误：%v", err)
	}

	// 未知 provider
	_, _, err = ValidateSaveInput(SaveInput{UserID: "u1", Provider: "bogus"})
	if err == nil {
		t.Fatal("未知 provider 应报错")
	}

	// 非 Cloud 模式不需要 key
	key, fp, err := ValidateSaveInput(SaveInput{UserID: "u1", Provider: ProviderSelfhosted})
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if key != "" || fp != "" {
		t.Fatalf("非 Cloud 模式不该有 key：%q %q", key, fp)
	}
}

func TestValidateSaveInputCloud(t *testing.T) {
	// 显式提供 key
	apiKey := "cloud-key-123"
	key, fp, err := ValidateSaveInput(SaveInput{
		UserID:      "u1",
		Provider:    ProviderCloud,
		CloudAPIKey: &apiKey,
		AppSecret:   testSecret,
	})
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if key != "cloud-key-123" {
		t.Fatalf("key 不对：%q", key)
	}
	if fp != KeyFingerprint("cloud-key-123") {
		t.Fatalf("指纹不对：%q", fp)
	}

	// 缺 key
	if _, _, err := ValidateSaveInput(SaveInput{
		UserID: "u1", Provider: ProviderCloud, AppSecret: testSecret,
	}); err == nil {
		t.Fatal("Cloud 模式缺 key 应报错")
	}

	// 空字符串 key 也是缺
	empty := ""
	if _, _, err := ValidateSaveInput(SaveInput{
		UserID: "u1", Provider: ProviderCloud, CloudAPIKey: &empty, AppSecret: testSecret,
	}); err == nil {
		t.Fatal("空 key 应报错")
	}

	// 缺 APP_SECRET
	if _, _, err := ValidateSaveInput(SaveInput{
		UserID: "u1", Provider: ProviderCloud, CloudAPIKey: &apiKey,
	}); err == nil {
		t.Fatal("缺 APP_SECRET 应报错")
	}
}

// nil 表示「不改」，应该沿用已有值。
func TestValidateSaveInputReusesExisting(t *testing.T) {
	existing := &UserKnowledgeSettings{
		UserID:      "u1",
		Provider:    ProviderCloud,
		CloudAPIKey: "existing-key",
	}

	key, _, err := ValidateSaveInput(SaveInput{
		UserID:    "u1",
		Provider:  ProviderCloud,
		AppSecret: testSecret,
		Existing:  existing,
	})
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if key != "existing-key" {
		t.Fatalf("应沿用已有 key，实际 %q", key)
	}
}

func TestSaveStatus(t *testing.T) {
	// Cloud 带 key → active
	if got := SaveStatus(ProviderCloud, "key"); got != "active" {
		t.Fatalf("应为 active，实际 %q", got)
	}
	// Cloud 无 key → disabled
	if got := SaveStatus(ProviderCloud, ""); got != StatusDisabled {
		t.Fatalf("应为 disabled，实际 %q", got)
	}
	// 其他模式 → disabled
	if got := SaveStatus(ProviderSelfhosted, "key"); got != StatusDisabled {
		t.Fatalf("应为 disabled，实际 %q", got)
	}
}

// 解密失败不是「没有 key」：它说明 APP_SECRET 变了或数据损坏。
func TestDecryptFailureStatus(t *testing.T) {
	status, message := DecryptFailureStatus()

	if status != StatusError {
		t.Fatalf("应为 error，实际 %q", status)
	}
	if !strings.Contains(message, "APP_SECRET") {
		t.Fatalf("应指出可能的原因：%q", message)
	}
	if !strings.Contains(message, "重新填写") {
		t.Fatalf("应给出行动建议：%q", message)
	}
}

// ---------- 模型名 ----------

func TestNormalizeModelName(t *testing.T) {
	cases := map[string]string{
		"gpt-4o":            "gpt-4o",
		"  claude-3-opus  ": "claude-3-opus",
		"":                  "",
		"   ":               "",
		"claude-3.5-sonnet": "claude-3.5-sonnet",
		"qwen2.5:7b":        "qwen2.5:7b",
	}
	for input, want := range cases {
		got, err := NormalizeModelName(input)
		if err != nil {
			t.Errorf("%q 不该报错：%v", input, err)
			continue
		}
		if got != want {
			t.Errorf("NormalizeModelName(%q) = %q，期望 %q", input, got, want)
		}
	}
}

func TestNormalizeModelNameRejects(t *testing.T) {
	// 超长（按 rune）
	long := strings.Repeat("a", 121)
	if _, err := NormalizeModelName(long); err == nil {
		t.Fatal("超长应报错")
	}

	// 含空格
	if _, err := NormalizeModelName("gpt 4"); err == nil {
		t.Fatal("含空格应报错")
	}
	// 含 tab
	if _, err := NormalizeModelName("gpt\t4"); err == nil {
		t.Fatal("含 tab 应报错")
	}
	// 含控制字符
	if _, err := NormalizeModelName("gpt\x00"); err == nil {
		t.Fatal("含控制字符应报错")
	}
}

// **按 rune 计数**：按字节算中文模型名会提前被拒。
func TestNormalizeModelNameCountsRunes(t *testing.T) {
	// 120 个中文字 = 120 rune，但 360 字节
	chinese := strings.Repeat("模", 120)
	if _, err := NormalizeModelName(chinese); err != nil {
		t.Fatalf("120 个字符（%d 字节）应合法：%v", len(chinese), err)
	}

	// 121 个字符应被拒
	if _, err := NormalizeModelName(strings.Repeat("模", 121)); err == nil {
		t.Fatal("121 个字符应被拒")
	}
}

// ---------- 覆盖提取 ----------

func TestKBModelOverrides(t *testing.T) {
	config := map[string]any{
		"index_model": "embed-model",
		"chat_model":  "chat-model",
		"other":       "ignored",
	}
	overrides := KBModelOverrides(config)

	if overrides["index_model"] != "embed-model" {
		t.Fatalf("index_model 不对：%v", overrides)
	}
	if overrides["chat_model"] != "chat-model" {
		t.Fatalf("chat_model 不对：%v", overrides)
	}
	if _, ok := overrides["other"]; ok {
		t.Fatalf("不该包含其他键：%v", overrides)
	}
}

// 坏值跳过而不是报错：配置里塞了坏值不该让整个知识库不可用。
func TestKBModelOverridesSkipsInvalid(t *testing.T) {
	config := map[string]any{
		"index_model": "has space", // 非法
		"chat_model":  "",          // 空
	}
	overrides := KBModelOverrides(config)

	if _, ok := overrides["index_model"]; ok {
		t.Fatalf("非法值应被跳过：%v", overrides)
	}
	if _, ok := overrides["chat_model"]; ok {
		t.Fatalf("空值不该出现：%v", overrides)
	}
}

func TestKBModelOverridesEmptyConfig(t *testing.T) {
	overrides := KBModelOverrides(nil)
	if len(overrides) != 0 {
		t.Fatalf("空配置应返回空 map：%v", overrides)
	}

	overrides = KBModelOverrides(map[string]any{})
	if len(overrides) != 0 {
		t.Fatalf("空 map 应返回空：%v", overrides)
	}
	// 值类型非字符串时也要能处理
	overrides = KBModelOverrides(map[string]any{"index_model": 42})
	if overrides["index_model"] != "42" {
		t.Fatalf("数字应转成字符串：%v", overrides)
	}
}

// ---------- 变更计算 ----------

// nil 表示「不改」，空串表示「清空」——这个区别让前端能只改其中一项。
func TestDiffModelOverrides(t *testing.T) {
	// 两个都给
	indexModel := "idx"
	chatModel := "chat"
	diff, err := DiffModelOverrides(&indexModel, &chatModel)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if diff.Updates["index_model"] != "idx" || diff.Updates["chat_model"] != "chat" {
		t.Fatalf("updates 不对：%v", diff.Updates)
	}
	if len(diff.Removals) != 0 {
		t.Fatalf("不该有 removals：%v", diff.Removals)
	}

	// 只给 index
	diff, _ = DiffModelOverrides(&indexModel, nil)
	if len(diff.Updates) != 1 || len(diff.Removals) != 0 {
		t.Fatalf("只该更新一项：%+v", diff)
	}

	// 空串 = 清空
	empty := ""
	diff, _ = DiffModelOverrides(&empty, nil)
	if len(diff.Updates) != 0 {
		t.Fatalf("空串不该更新：%v", diff.Updates)
	}
	if len(diff.Removals) != 1 || diff.Removals[0] != "index_model" {
		t.Fatalf("空串应删除：%v", diff.Removals)
	}

	// 两个都不给 = 什么都不做
	diff, _ = DiffModelOverrides(nil, nil)
	if !diff.IsEmpty() {
		t.Fatalf("应什么都不做：%+v", diff)
	}
}

func TestDiffModelOverridesRejectsInvalid(t *testing.T) {
	bad := "has space"
	if _, err := DiffModelOverrides(&bad, nil); err == nil {
		t.Fatal("非法模型名应报错")
	}
}

func TestModelOverrideDiffIsEmpty(t *testing.T) {
	if !(ModelOverrideDiff{Updates: map[string]string{}}).IsEmpty() {
		t.Fatal("空 updates 应算空")
	}
	if (ModelOverrideDiff{Updates: map[string]string{"a": "b"}}).IsEmpty() {
		t.Fatal("有 updates 不该算空")
	}
	if (ModelOverrideDiff{Removals: []string{"a"}}).IsEmpty() {
		t.Fatal("有 removals 不该算空")
	}
}

// folder 属于「那个账号」的空间：换了 provider 必须重建。
func TestResetFolderOnProviderChange(t *testing.T) {
	if !ResetFolderOnProviderChange(ProviderSelfhosted, ProviderCloud) {
		t.Fatal("换 provider 应重置")
	}
	if ResetFolderOnProviderChange(ProviderCloud, ProviderCloud) {
		t.Fatal("同 provider 不该重置")
	}
	if !ResetFolderOnProviderChange("", ProviderCloud) {
		t.Fatal("从空到有也应重置")
	}
}
