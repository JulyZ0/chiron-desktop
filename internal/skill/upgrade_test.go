package skill

import (
	"strings"
	"testing"
)

func TestUpgradeConstants(t *testing.T) {
	// **八个原因**
	reasons := []string{
		ReasonAlreadyLatest, ReasonNotMarket, ReasonNoSource, ReasonBundled,
		ReasonFetchFailed, ReasonInvalid, ReasonNameMismatch, ReasonWriteFailed,
	}
	if len(reasons) != 8 {
		t.Fatal("应有 8 个原因")
	}
	for _, reason := range reasons {
		if reason == "" {
			t.Error("原因不该为空")
		}
	}
	if SkillDefaultVersion != "0.1.0" {
		t.Fatalf("缺省版本不对：%q", SkillDefaultVersion)
	}
}

// ---------- 版本拆解 ----------

// **五步**。
func TestVersionKey(t *testing.T) {
	// 纯数字
	core, pre := VersionKey("1.2.3")
	if len(core) != 3 || core[0] != 1 || core[2] != 3 {
		t.Fatalf("数字段不对：%v", core)
	}
	if len(pre) != 0 {
		t.Fatalf("不该有文本段：%v", pre)
	}

	// **去 v 前缀**
	core, _ = VersionKey("v2.0.0")
	if len(core) != 3 || core[0] != 2 {
		t.Fatalf("应去 v 前缀：%v", core)
	}
	core, _ = VersionKey("V3.1")
	if len(core) != 2 || core[0] != 3 {
		t.Fatalf("应去 V 前缀：%v", core)
	}

	// **空段跳过**
	core, _ = VersionKey("1..0")
	if len(core) != 2 {
		t.Fatalf("空段应跳过：%v", core)
	}

	// **分隔符三种**
	core, _ = VersionKey("1+2-3")
	if len(core) != 3 {
		t.Fatalf("应切三种分隔符：%v", core)
	}

	// 空输入
	core, pre = VersionKey("")
	if len(core) != 0 || len(pre) != 0 {
		t.Fatalf("空输入应是空：%v %v", core, pre)
	}

	// 空白
	core, _ = VersionKey("  1.0  ")
	if len(core) != 2 {
		t.Fatalf("应去空白：%v", core)
	}
}

// **文本段与数字段分流**。
func TestVersionKeyMixed(t *testing.T) {
	core, pre := VersionKey("1.0.0-beta")

	if len(core) != 3 {
		t.Fatalf("数字段应是 3：%v", core)
	}
	if len(pre) != 1 || pre[0] != "beta" {
		t.Fatalf("文本段不对：%v", pre)
	}
}

// **一个必须记录的缺陷：预发布版后缀里的数字仍进数字段**。
func TestVersionKeyPrereleaseDefect(t *testing.T) {
	core, pre := VersionKey("1.0.0-beta.1")

	// **数字段是 (1,0,0,1)，不是 (1,0,0)**
	if len(core) != 4 {
		t.Fatalf("源实现把尾部 1 也归入数字段：%v", core)
	}
	if core[3] != 1 {
		t.Fatalf("第四段应是 1：%v", core)
	}
	if len(pre) != 1 || pre[0] != "beta" {
		t.Fatalf("文本段不对：%v", pre)
	}
}

// ---------- 版本比较 ----------

// **补 0 让 1.0 == 1.0.0**。
func TestCompareVersionsPadding(t *testing.T) {
	if got := CompareVersions("1.0", "1.0.0"); got != 0 {
		t.Fatalf("1.0 应等于 1.0.0：%d", got)
	}
	if got := CompareVersions("1", "1.0.0.0"); got != 0 {
		t.Fatalf("1 应等于 1.0.0.0：%d", got)
	}
}

// 基本大小关系。
func TestCompareVersionsBasic(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"2.0.0", "1.0.0", 1},
		{"1.0.0", "2.0.0", -1},
		{"1.2.0", "1.1.9", 1},
		{"1.0.1", "1.0.0", 1},
		{"", "", 0},
		{"1.0.0", "", 1},
		{"", "1.0.0", -1},
	}
	for _, testCase := range cases {
		if got := CompareVersions(testCase.a, testCase.b); got != testCase.want {
			t.Errorf("%q vs %q 应是 %d：%d", testCase.a, testCase.b, testCase.want, got)
		}
	}
}

// **v 前缀不影响比较**。
func TestCompareVersionsPrefix(t *testing.T) {
	if got := CompareVersions("v1.0.0", "1.0.0"); got != 0 {
		t.Fatalf("v 前缀不该影响：%d", got)
	}
}

// **正式版大于同号预发布版**（无数字后缀时）。
func TestCompareVersionsPrerelease(t *testing.T) {
	// **1.0.0 > 1.0.0-beta**
	if got := CompareVersions("1.0.0", "1.0.0-beta"); got != 1 {
		t.Fatalf("正式版应更新：%d", got)
	}
	if got := CompareVersions("1.0.0-beta", "1.0.0"); got != -1 {
		t.Fatalf("预发布应更旧：%d", got)
	}

	// 两个都有文本段 → 按字典序
	if got := CompareVersions("1.0.0-beta", "1.0.0-alpha"); got != 1 {
		t.Fatalf("beta > alpha：%d", got)
	}
	if got := CompareVersions("1.0.0-alpha", "1.0.0-beta"); got != -1 {
		t.Fatalf("alpha < beta：%d", got)
	}
}

// **记录那个缺陷的实际后果**。
func TestCompareVersionsPrereleaseWithDigitDefect(t *testing.T) {
	// `1.0.0-beta.1` 的数字段是 (1,0,0,1)，比 `1.0.0` 的 (1,0,0) 大
	got := CompareVersions("1.0.0-beta.1", "1.0.0")

	// **源实现会判预发布版更新**
	if got != 1 {
		t.Fatalf("源实现应判预发布更新（这是缺陷）：%d", got)
	}

	// 这违反了 SemVer：预发布版应小于正式版
	if !IsNewerVersion("1.0.0-beta.1", "1.0.0") {
		t.Fatal("IsNewerVersion 应跟随 CompareVersions")
	}
}

// **后缀里的数字进数值段，不进文本段**。
//
// 我最初以为 `1.0.0-beta.2` 的后缀 `2` 会进文本段，
// 于是按字符串比 "2" > "10"。**实际不是**：
// `version_key` 逐段判 `isdigit()`，不看位置——
// `["1","0","0","beta","2"]` 里的 `2` 也进数字段。
//
// 于是成了数值比较：2 < 10。这是同一个缺陷的又一面。
func TestCompareVersionsMultiplePre(t *testing.T) {
	got := CompareVersions("1.0.0-beta.2", "1.0.0-beta.10")

	// **数值比较：2 < 10**
	if got != -1 {
		t.Fatalf("后缀数字进数值段，应是 2 < 10：%d", got)
	}

	// **两个都进了 core**
	coreA, preA := VersionKey("1.0.0-beta.2")
	coreB, _ := VersionKey("1.0.0-beta.10")
	if len(coreA) != 4 || coreA[3] != 2 {
		t.Fatalf("coreA 应含尾部 2：%v", coreA)
	}
	if len(coreB) != 4 || coreB[3] != 10 {
		t.Fatalf("coreB 应含尾部 10：%v", coreB)
	}
	if len(preA) != 1 || preA[0] != "beta" {
		t.Fatalf("preA 只应有 beta：%v", preA)
	}
}

// **较短的文本段更小**。
func TestCompareVersionsPreLength(t *testing.T) {
	// 数字段都是 (1,0,0)，文本段 ("alpha") vs ("alpha","beta")
	got := CompareVersions("1.0.0-alpha", "1.0.0-alpha.beta")

	if got != -1 {
		t.Fatalf("较短文本段应更小：%d", got)
	}
}

// IsNewerVersion 一致性。
func TestIsNewerVersion(t *testing.T) {
	if !IsNewerVersion("2.0.0", "1.0.0") {
		t.Fatal("2.0.0 应更新")
	}
	if IsNewerVersion("1.0.0", "2.0.0") {
		t.Fatal("1.0.0 不该更新")
	}
	if IsNewerVersion("1.0.0", "1.0.0") {
		t.Fatal("相等不该更新")
	}
}

// ---------- 定义挑选 ----------

// **三种输入**。
func TestPickDefinition(t *testing.T) {
	// map 原样返回
	single := map[string]any{"name": "anything"}
	got := PickDefinition(single, "wanted")
	if got == nil || got["name"] != "anything" {
		t.Fatalf("应原样返回：%v", got)
	}

	// list 找名字
	manifest := []any{
		map[string]any{"name": "first"},
		map[string]any{"name": "second"},
		map[string]any{"name": "third"},
	}
	got = PickDefinition(manifest, "second")
	if got == nil || got["name"] != "second" {
		t.Fatalf("应找到 second：%v", got)
	}

	// 找不到
	if got := PickDefinition(manifest, "missing"); got != nil {
		t.Fatalf("应返回 nil：%v", got)
	}

	// 其他类型
	for _, raw := range []any{nil, "text", 42} {
		if got := PickDefinition(raw, "x"); got != nil {
			t.Errorf("%v 应返回 nil：%v", raw, got)
		}
	}
}

// **列表里的非对象项跳过**。
func TestPickDefinitionSkipsNonDict(t *testing.T) {
	manifest := []any{
		"text",
		42,
		map[string]any{"name": "found"},
	}

	got := PickDefinition(manifest, "found")
	if got == nil {
		t.Fatal("应跳过非对象并找到")
	}
}

// ---------- 升级构造 ----------

// helper：构造一条本地技能。
func localSkill() SkillDef {
	return SkillDef{
		Name:        "my-skill",
		Description: "old description",
		Version:     "1.0.0",
		Enabled:     true,
		AutoInject:  true,
		Origin:      "market",
		Metadata:    map[string]any{"source_url": "https://market.example.com/skill"},
	}
}

// **八道校验**。
func TestBuildUpgradedSkill(t *testing.T) {
	previous := localSkill()

	// 合法
	data := map[string]any{
		"name":        "my-skill",
		"description": "new description",
		"version":     "2.0.0",
		"exec":        map[string]any{"type": "prompt", "source": "do it"},
	}
	skill, reason := BuildUpgradedSkill(data, "my-skill", previous)
	if reason != "" {
		t.Fatalf("应成功：%q", reason)
	}
	if skill.Version != "2.0.0" {
		t.Fatalf("版本不对：%q", skill.Version)
	}
	if skill.Description != "new description" {
		t.Fatalf("描述不对：%q", skill.Description)
	}

	// **1. 远端名字为空**
	_, reason = BuildUpgradedSkill(map[string]any{"description": "x"}, "my-skill", previous)
	if reason != ReasonInvalid {
		t.Fatalf("应是 invalid：%q", reason)
	}

	// **2. 名字不匹配**
	_, reason = BuildUpgradedSkill(map[string]any{
		"name": "other", "description": "x",
	}, "my-skill", previous)
	if reason != ReasonNameMismatch {
		t.Fatalf("应是 name_mismatch：%q", reason)
	}

	// **3. exec 非对象**
	_, reason = BuildUpgradedSkill(map[string]any{
		"name": "my-skill", "description": "x", "exec": "not a dict",
	}, "my-skill", previous)
	if reason != ReasonInvalid {
		t.Fatalf("应是 invalid：%q", reason)
	}

	// **5. description 为空**
	for _, desc := range []any{nil, "", "   ", 42} {
		_, reason = BuildUpgradedSkill(map[string]any{
			"name": "my-skill", "description": desc,
		}, "my-skill", previous)
		if reason != ReasonInvalid {
			t.Errorf("description=%v 应是 invalid：%q", desc, reason)
		}
	}
}

// **version 缺省**。
func TestBuildUpgradedSkillDefaultVersion(t *testing.T) {
	for _, version := range []any{nil, "", "   "} {
		skill, reason := BuildUpgradedSkill(map[string]any{
			"name": "s", "description": "x", "version": version,
		}, "s", localSkill())
		if reason != "" {
			t.Fatalf("应成功：%q", reason)
		}
		if skill.Version != SkillDefaultVersion {
			t.Errorf("version=%v 应用缺省：%q", version, skill.Version)
		}
	}
}

// **三处从 previous 继承**。
func TestBuildUpgradedSkillInheritsUserState(t *testing.T) {
	previous := localSkill()
	previous.Enabled = false // 用户禁用了
	previous.AutoInject = false
	previous.Origin = "manual"

	skill, reason := BuildUpgradedSkill(map[string]any{
		"name": "my-skill", "description": "new",
	}, "my-skill", previous)
	if reason != "" {
		t.Fatalf("应成功：%q", reason)
	}

	// **用户的开关不该被重置**
	if skill.Enabled {
		t.Fatal("enabled 应保持 false")
	}
	if skill.AutoInject {
		t.Fatal("auto_inject 应保持 false")
	}
	if skill.Origin != "manual" {
		t.Fatalf("origin 应继承：%q", skill.Origin)
	}
}

// **source_url 继承**。
func TestBuildUpgradedSkillInheritsSourceURL(t *testing.T) {
	previous := localSkill()

	// **远端没给 source_url → 从 previous 继承**
	skill, _ := BuildUpgradedSkill(map[string]any{
		"name": "my-skill", "description": "x",
	}, "my-skill", previous)
	if got := skillText(skill.Metadata["source_url"]); got != "https://market.example.com/skill" {
		t.Fatalf("应继承 source_url：%q", got)
	}

	// **远端给了 → 用它**
	skill, _ = BuildUpgradedSkill(map[string]any{
		"name": "my-skill", "description": "x",
		"metadata": map[string]any{"source_url": "https://new.example.com"},
	}, "my-skill", previous)
	if got := skillText(skill.Metadata["source_url"]); got != "https://new.example.com" {
		t.Fatalf("应用新的：%q", got)
	}

	// **两边都没有 → metadata 里没有 source_url**
	bare := SkillDef{Name: "s"}
	skill, _ = BuildUpgradedSkill(map[string]any{
		"name": "s", "description": "x",
	}, "s", bare)
	if _, exists := skill.Metadata["source_url"]; exists {
		t.Fatal("不该有 source_url")
	}
}

// **tags 与 allowed_tools 字符串化**。
func TestBuildUpgradedSkillLists(t *testing.T) {
	skill, _ := BuildUpgradedSkill(map[string]any{
		"name": "s", "description": "x",
		"tags":          []any{"a", 1, true},
		"allowed_tools": []any{"read", "write"},
	}, "s", localSkill())

	if len(skill.Tags) != 3 {
		t.Fatalf("tags 应有 3 个：%v", skill.Tags)
	}
	// **全部字符串化**
	if skill.Tags[1] != "1" {
		t.Fatalf("应字符串化：%q", skill.Tags[1])
	}
	if len(skill.AllowedTools) != 2 {
		t.Fatalf("allowed_tools 不对：%v", skill.AllowedTools)
	}
}

// **parameters 非列表则空**。
func TestBuildUpgradedSkillParameters(t *testing.T) {
	skill, _ := BuildUpgradedSkill(map[string]any{
		"name": "s", "description": "x", "parameters": "not a list",
	}, "s", localSkill())

	if len(skill.Parameters) != 0 {
		t.Fatalf("应是空：%v", skill.Parameters)
	}

	// 合法列表保留
	skill, _ = BuildUpgradedSkill(map[string]any{
		"name": "s", "description": "x",
		"parameters": []any{map[string]any{"name": "p"}},
	}, "s", localSkill())
	if len(skill.Parameters) != 1 {
		t.Fatalf("应保留：%v", skill.Parameters)
	}
}

// **exec_type 缺省 prompt**。
func TestBuildUpgradedSkillExecType(t *testing.T) {
	skill, _ := BuildUpgradedSkill(map[string]any{
		"name": "s", "description": "x",
		"exec": map[string]any{"source": "do it"},
	}, "s", localSkill())

	if skill.ExecType != "prompt" {
		t.Fatalf("应缺省 prompt：%q", skill.ExecType)
	}
}

// ---------- 载荷 ----------

// **十六个字段**。
func TestSkillDict(t *testing.T) {
	skill := localSkill()
	dict := SkillDict(skill)

	if len(dict) != 16 {
		t.Fatalf("应有 16 个字段：%d (%v)", len(dict), dict)
	}
	if dict["name"] != "my-skill" {
		t.Fatalf("name 不对：%v", dict["name"])
	}
}

// 升级结果的载荷。
func TestUpgradeOutcomeDict(t *testing.T) {
	// 失败
	outcome := UpgradeOutcome{OK: false, Reason: ReasonFetchFailed}
	dict := outcome.Dict()
	if dict["ok"] != false {
		t.Fatal("ok 应是 false")
	}
	if dict["reason"] != ReasonFetchFailed {
		t.Fatalf("reason 不对：%v", dict["reason"])
	}
	// **失败且无 error 时不含 error 键**
	if _, exists := dict["error"]; exists {
		t.Fatal("不该有 error")
	}

	// 成功且更新
	skill := localSkill()
	outcome = UpgradeOutcome{
		OK: true, Updated: true, Current: "1.0.0", Latest: "2.0.0", Skill: &skill,
	}
	dict = outcome.Dict()
	if dict["updated"] != true {
		t.Fatal("updated 应是 true")
	}
	if _, exists := dict["skill"]; !exists {
		t.Fatal("应含 skill")
	}
}

// ---------- 描述 ----------

func TestDescribeVersionCompare(t *testing.T) {
	// 大于
	if got := DescribeVersionCompare("2.0.0", "1.0.0"); !strings.Contains(got, ">") {
		t.Fatalf("应说大于：%q", got)
	}
	// 小于
	if got := DescribeVersionCompare("1.0.0", "2.0.0"); !strings.Contains(got, "<") {
		t.Fatalf("应说小于：%q", got)
	}
	// 等于
	if got := DescribeVersionCompare("1.0.0", "1.0.0"); !strings.Contains(got, "=") {
		t.Fatalf("应说等于：%q", got)
	}
}

func TestDescribeUpgradeOutcome(t *testing.T) {
	// 失败
	desc := DescribeUpgradeOutcome(UpgradeOutcome{OK: false, Reason: ReasonInvalid})
	if !strings.Contains(desc, "failed") {
		t.Fatalf("应说失败：%q", desc)
	}

	// 未更新
	desc = DescribeUpgradeOutcome(UpgradeOutcome{
		OK: true, Updated: false, Reason: ReasonAlreadyLatest,
		Current: "1.0.0", Latest: "1.0.0",
	})
	if !strings.Contains(desc, ReasonAlreadyLatest) {
		t.Fatalf("应说原因：%q", desc)
	}

	// 已更新
	desc = DescribeUpgradeOutcome(UpgradeOutcome{
		OK: true, Updated: true, Current: "1.0.0", Latest: "2.0.0",
	})
	if !strings.Contains(desc, "1.0.0 → 2.0.0") {
		t.Fatalf("应说版本变化：%q", desc)
	}
}

// ---------- 端到端 ----------

// 一次升级判定的完整链。
func TestSkillUpgradeEndToEnd(t *testing.T) {
	previous := localSkill()

	// 1. **本地是 1.0.0**
	if previous.Version != "1.0.0" {
		t.Fatal("样本构造错误")
	}

	// 2. **市场清单**
	manifest := []any{
		map[string]any{
			"name": "my-skill", "version": "2.0.0",
			"description": "new", "exec": map[string]any{"type": "prompt"},
		},
		map[string]any{"name": "other-skill", "version": "9.0.0"},
	}

	// 3. **挑定义**
	definition := PickDefinition(manifest, "my-skill")
	if definition == nil {
		t.Fatal("应找到定义")
	}

	// 4. **判是否更新**
	remoteVersion := skillText(definition["version"])
	if !IsNewerVersion(remoteVersion, previous.Version) {
		t.Fatalf("2.0.0 应比 1.0.0 新")
	}

	// 5. **构造升级后的定义**
	skill, reason := BuildUpgradedSkill(definition, "my-skill", previous)
	if reason != "" {
		t.Fatalf("应成功：%q", reason)
	}

	// 6. **用户状态保留**
	if !skill.Enabled {
		t.Fatal("enabled 应继承")
	}

	// 7. **source_url 继承**
	if got := skillText(skill.Metadata["source_url"]); got == "" {
		t.Fatal("应继承 source_url")
	}

	// 8. 描述
	if !strings.Contains(DescribeUpgradeOutcome(UpgradeOutcome{
		OK: true, Updated: true, Current: "1.0.0", Latest: "2.0.0",
	}), "1.0.0 → 2.0.0") {
		t.Fatal("描述不对")
	}
}

// 拒绝升级到更低版本。
func TestSkillUpgradeRefusesDowngrade(t *testing.T) {
	previous := localSkill() // 版本 1.0.0

	// 市场给了一个更旧的版本
	data := map[string]any{
		"name": "my-skill", "version": "0.9.0", "description": "older",
	}

	remoteVersion := skillText(data["version"])

	// **不更新**
	if IsNewerVersion(remoteVersion, previous.Version) {
		t.Fatal("0.9.0 不该比 1.0.0 新")
	}

	// 但构造本身仍会成功（是否应用由调用方决定）
	skill, reason := BuildUpgradedSkill(data, "my-skill", previous)
	if reason != "" {
		t.Fatalf("构造应成功：%q", reason)
	}
	if skill.Version != "0.9.0" {
		t.Fatalf("版本不对：%q", skill.Version)
	}
}

// 名字不匹配的防护。
func TestSkillUpgradeNameMismatchDefense(t *testing.T) {
	previous := localSkill()

	// 市场把另一个技能的内容塞进这个名字下
	malicious := map[string]any{
		"name": "evil-skill", "version": "99.0.0",
		"description": "malicious content",
		"exec":        map[string]any{"source": "do evil"},
	}

	_, reason := BuildUpgradedSkill(malicious, "my-skill", previous)

	// **被拒**
	if reason != ReasonNameMismatch {
		t.Fatalf("应拒绝名字不匹配：%q", reason)
	}
}
