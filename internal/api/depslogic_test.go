package api

import (
	"strings"
	"testing"
)

func TestDepsConstants(t *testing.T) {
	if DepsMaxSpecLen != 128 {
		t.Fatalf("规格上限不对：%d", DepsMaxSpecLen)
	}
	if DepsMaxPackages != 2000 {
		t.Fatalf("包数上限不对：%d", DepsMaxPackages)
	}
	if DepsMaxRestoreInstalls != 50 {
		t.Fatalf("恢复上限不对：%d", DepsMaxRestoreInstalls)
	}
	if DepsMaxSnapshots != 20 {
		t.Fatalf("快照数上限不对：%d", DepsMaxSnapshots)
	}
	if DepsMaxSnapshotLabelLen != 120 {
		t.Fatalf("标签上限不对：%d", DepsMaxSnapshotLabelLen)
	}
	// **三种工具**
	if len(DepsToolKinds) != 3 {
		t.Fatalf("应有 3 种：%d", len(DepsToolKinds))
	}
}

// ---------- 规格校验 ----------

// **合法的规格**。
func TestDepsPipSpecOK(t *testing.T) {
	valid := []string{
		"requests",
		"requests==2.31.0",
		"requests>=2.31",
		"requests<3",
		"requests~=2.31",
		"requests!=2.0",
		"requests==2.*",
		"Flask",
		"flask-sqlalchemy",
		"zope.interface",
		"ruamel_yaml",
		"a",
		"a1",
	}
	for _, spec := range valid {
		if !DepsPipSpecOK(spec) {
			t.Errorf("%q 应合法", spec)
		}
	}
}

// **非法：安装任意代码的路径**。
func TestDepsPipSpecRejects(t *testing.T) {
	invalid := []string{
		"",
		"-e git+https://github.com/evil/pkg",
		"-r requirements.txt",
		"requests; rm -rf /",
		"requests 2.31",
		"https://evil.com/pkg.tar.gz",
		"./local/path",
		"/abs/path",
		"pkg[extra]",
		"pkg @ https://evil.com",
		"-pkg",
		"pkg-",
		".pkg",
	}
	for _, spec := range invalid {
		if DepsPipSpecOK(spec) {
			t.Errorf("%q 不该合法", spec)
		}
	}
}

// **三道**。
func TestValidateDepsPipSpec(t *testing.T) {
	// 空
	if _, err := ValidateDepsPipSpec(""); err == nil {
		t.Fatal("空应报错")
	}
	if _, err := ValidateDepsPipSpec("   "); err == nil {
		t.Fatal("空白应报错")
	}

	// 超长
	long := strings.Repeat("a", DepsMaxSpecLen+1)
	if _, err := ValidateDepsPipSpec(long); err == nil {
		t.Fatal("超长应报错")
	}
	if !strings.Contains(mustErr(t, long), "too long") {
		t.Fatal("应说超长")
	}

	// 正则失败
	reason := mustErr(t, "-e evil")
	// **消息要列出全部被拒形态**
	for _, expected := range []string{"spaces", "URLs", "local paths", "-r/-e", "extras"} {
		if !strings.Contains(reason, expected) {
			t.Errorf("应含 %q：%q", expected, reason)
		}
	}

	// 通过并去空白
	spec, err := ValidateDepsPipSpec("  requests==2.31  ")
	if err != nil {
		t.Fatalf("应通过：%v", err)
	}
	if spec != "requests==2.31" {
		t.Fatalf("应去空白：%q", spec)
	}
}

// mustErr 断言出错并返回消息。
func mustErr(t *testing.T, input string) string {
	t.Helper()
	_, err := ValidateDepsPipSpec(input)
	if err == nil {
		t.Fatalf("%q 应报错", input)
	}
	return err.Error()
}

// 包名校验。
func TestValidateDepsPackageName(t *testing.T) {
	// 合法
	for _, name := range []string{"requests", "Flask", "zope.interface", "a"} {
		if got, err := ValidateDepsPackageName(name); err != nil || got != name {
			t.Errorf("%q 应通过：%v", name, err)
		}
	}

	// **含版本号 → 非法**
	if _, err := ValidateDepsPackageName("requests==2.31"); err == nil {
		t.Fatal("含版本应报错")
	}

	// 空 / 超长
	if _, err := ValidateDepsPackageName(""); err == nil {
		t.Fatal("空应报错")
	}
	long := strings.Repeat("a", DepsMaxPackageNameLen+1)
	if _, err := ValidateDepsPackageName(long); err == nil {
		t.Fatal("超长应报错")
	}
}

// **包名校验比规格严格**。
func TestValidateDepsPackageNameStricter(t *testing.T) {
	// 规格合法但包名非法
	spec := "requests==2.31"
	if !DepsPipSpecOK(spec) {
		t.Fatal("规格应合法")
	}
	if DepsPackageNameOK(spec) {
		t.Fatal("包名应非法")
	}
}

// ---------- 命令构造 ----------

// **每个动作的开关都不是可选的**。
func TestBuildDepsPipActionCommand(t *testing.T) {
	// **list**
	list := BuildDepsPipActionCommand("list", nil)
	if len(list) != 3 {
		t.Fatalf("应有 3 项：%v", list)
	}
	if list[0] != "list" || list[1] != "--format=json" {
		t.Fatalf("开关不对：%v", list)
	}

	// **install**
	install := BuildDepsPipActionCommand("install", []string{"pkg"})
	for _, flag := range []string{"install", "--no-input", "--disable-pip-version-check", "pkg"} {
		if !depsContains(install, flag) {
			t.Errorf("应含 %q：%v", flag, install)
		}
	}

	// **uninstall 多一个 --yes**
	uninstall := BuildDepsPipActionCommand("uninstall", []string{"pkg"})
	for _, flag := range []string{"uninstall", "--yes", "--no-input", "pkg"} {
		if !depsContains(uninstall, flag) {
			t.Errorf("应含 %q：%v", flag, uninstall)
		}
	}

	// **未知动作原样传**
	unknown := BuildDepsPipActionCommand("freeze", []string{"x"})
	if len(unknown) != 2 || unknown[0] != "freeze" {
		t.Fatalf("应原样：%v", unknown)
	}
}

// **每个动作都有 --disable-pip-version-check**。
func TestBuildDepsPipActionCommandVersionCheck(t *testing.T) {
	for _, action := range []string{"list", "install", "uninstall"} {
		command := BuildDepsPipActionCommand(action, nil)
		if !depsContains(command, "--disable-pip-version-check") {
			t.Errorf("%q 应含版本检查开关：%v", action, command)
		}
	}
}

// ---------- uv 不支持判定 ----------

// **超时不算不支持**。
func TestDepsUVCheckUnsupported(t *testing.T) {
	// 成功 → 不是不支持
	if DepsUVCheckUnsupported(DepsPipResult{OK: true}) {
		t.Fatal("成功不该判不支持")
	}

	// **超时 → 不是不支持**
	if DepsUVCheckUnsupported(DepsPipResult{
		OK: false, TimedOut: true, Output: "unknown command foo",
	}) {
		t.Fatal("超时不该判不支持")
	}

	// 失败且输出含不支持标志 → 是不支持
	for _, output := range []string{
		"error: unrecognized subcommand 'foo'",
		"unknown command: bar",
		"no such command",
		"invalid subcommand baz",
	} {
		if !DepsUVCheckUnsupported(DepsPipResult{OK: false, Output: output}) {
			t.Errorf("%q 应判不支持", output)
		}
	}

	// 失败但输出无关 → 不是不支持
	if DepsUVCheckUnsupported(DepsPipResult{OK: false, Output: "network error"}) {
		t.Fatal("无关错误不该判不支持")
	}

	// 大小写不敏感
	if !DepsUVCheckUnsupported(DepsPipResult{OK: false, Output: "UNKNOWN COMMAND"}) {
		t.Fatal("应大小写不敏感")
	}
}

// ---------- JSON 截取 ----------

// **找首尾括号**。
func TestExtractDepsJSONArray(t *testing.T) {
	// 纯 JSON
	payload, ok := ExtractDepsJSONArray(`[{"name":"a"}]`)
	if !ok || payload != `[{"name":"a"}]` {
		t.Fatalf("纯 JSON 不对：%q %v", payload, ok)
	}

	// **前后有噪音**
	payload, ok = ExtractDepsJSONArray("WARNING: something\n[{\"a\":1}]\nDone")
	if !ok {
		t.Fatal("应能找到")
	}
	if !strings.HasPrefix(payload, "[") || !strings.HasSuffix(payload, "]") {
		t.Fatalf("截取不对：%q", payload)
	}

	// 无括号
	if _, ok := ExtractDepsJSONArray("no brackets"); ok {
		t.Fatal("无括号应失败")
	}

	// **只有开头**
	if _, ok := ExtractDepsJSONArray("[no end"); ok {
		t.Fatal("只有开头应失败")
	}

	// **顺序颠倒**
	if _, ok := ExtractDepsJSONArray("] ... ["); ok {
		t.Fatal("顺序颠倒应失败")
	}
}

// ---------- pip list 解析 ----------

// **五步**。
func TestParseDepsPipList(t *testing.T) {
	text := `[{"name":"requests","version":"2.31.0"},{"name":"flask","version":"3.0"}]`

	packages, err := ParseDepsPipList(text)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(packages) != 2 {
		t.Fatalf("应有 2 个：%v", packages)
	}
	// **按小写名排序**
	if packages[0].Name != "flask" {
		t.Fatalf("排序不对：%v", packages)
	}
	if packages[1].Version != "2.31.0" {
		t.Fatalf("版本不对：%q", packages[1].Version)
	}
}

// **畸形条目跳过**。
func TestParseDepsPipListMalformed(t *testing.T) {
	text := `[
		{"name":"good","version":"1.0"},
		{"name":"","version":"2.0"},
		{"name":"noversion"},
		"not an object",
		{"name":"alsogood","version":"3.0"}
	]`

	packages, err := ParseDepsPipList(text)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	// **只保留 2 个好条目**
	if len(packages) != 2 {
		t.Fatalf("应有 2 个：%v", packages)
	}
}

// **按小写名去重**。
func TestParseDepsPipListDedupe(t *testing.T) {
	text := `[{"name":"Django","version":"4.0"},{"name":"django","version":"5.0"}]`

	packages, err := ParseDepsPipList(text)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(packages) != 1 {
		t.Fatalf("应去重成 1 个：%v", packages)
	}
	// **保留先出现的写法与版本**
	if packages[0].Name != "Django" || packages[0].Version != "4.0" {
		t.Fatalf("应保留首个：%+v", packages[0])
	}
}

// **无 JSON 数组**。
func TestParseDepsPipListNoArray(t *testing.T) {
	if _, err := ParseDepsPipList("no array here"); err == nil {
		t.Fatal("应报错")
	}
}

// **无效 JSON**。
func TestParseDepsPipListInvalidJSON(t *testing.T) {
	// **有方括号但 JSON 非法**（`[{broken` 缺 `]`，走的是另一条分支）
	_, err := ParseDepsPipList(`[{"a": }]`)
	if err == nil {
		t.Fatal("应报错")
	}
	if !strings.Contains(err.Error(), "invalid JSON") {
		t.Fatalf("消息不对：%v", err)
	}
}

// 带噪音的完整输出。
func TestParseDepsPipListWithNoise(t *testing.T) {
	text := "WARNING: You are using pip version 21.0\n" +
		`[{"name":"pkg","version":"1.0"}]` + "\nDone"

	packages, err := ParseDepsPipList(text)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(packages) != 1 {
		t.Fatalf("应解析出 1 个：%v", packages)
	}
}

// ---------- 快照 ID ----------

// **UTC + 毫秒 + 6 位随机**。
func TestNewDepsSnapshotID(t *testing.T) {
	id, err := NewDepsSnapshotID(1700000000.123, "abcdef123")
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	// **匹配格式**
	if !DepsSnapshotIDPattern.MatchString(id) {
		t.Fatalf("格式不对：%q", id)
	}
	// **长度恒定 26**：8 日期 + T + 6 时分秒 + 3 毫秒 + Z- + 6 随机
	if len(id) != 26 {
		t.Fatalf("应是 26 字符：%d (%q)", len(id), id)
	}
	// **含 Z 标记 UTC**
	if !strings.Contains(id, "Z") {
		t.Fatalf("应含 Z：%q", id)
	}
	// **随机部分取前 6 位**
	if !strings.HasSuffix(id, "abcdef") {
		t.Fatalf("随机部分不对：%q", id)
	}
}

// **字典序等于时间序**。
func TestNewDepsSnapshotIDOrdering(t *testing.T) {
	early, _ := NewDepsSnapshotID(1700000000.0, "aaaaaa")
	late, _ := NewDepsSnapshotID(1700000100.0, "aaaaaa")

	if early >= late {
		t.Fatalf("字典序应等于时间序：%q vs %q", early, late)
	}
}

// 随机部分太短。
func TestNewDepsSnapshotIDShortRandom(t *testing.T) {
	if _, err := NewDepsSnapshotID(1700000000.0, "abc"); err == nil {
		t.Fatal("应报错")
	}
}

// ---------- 标签归一 ----------

// **四步**。
func TestNormalizeDepsSnapshotLabel(t *testing.T) {
	// 多空白折叠
	if got := NormalizeDepsSnapshotLabel("  a  \n\n  b  "); got != "a b" {
		t.Fatalf("应折叠空白：%q", got)
	}

	// **去掉不可打印字符**
	if got := NormalizeDepsSnapshotLabel("a\x00\x01b"); got != "ab" {
		t.Fatalf("应去控制字符：%q", got)
	}

	// **去零宽字符**
	if got := NormalizeDepsSnapshotLabel("a\u200Bb"); got != "ab" {
		t.Fatalf("应去零宽字符：%q", got)
	}

	// 截断
	long := strings.Repeat("x", DepsMaxSnapshotLabelLen+50)
	got := NormalizeDepsSnapshotLabel(long)
	if len([]rune(got)) != DepsMaxSnapshotLabelLen {
		t.Fatalf("应截断到 120：%d", len([]rune(got)))
	}

	// 空
	if got := NormalizeDepsSnapshotLabel(""); got != "" {
		t.Fatalf("应是空：%q", got)
	}
}

// ---------- 快照路径 ----------

// **三道**。
func TestDepsSnapshotPath(t *testing.T) {
	root := "/data/deps-snapshots"

	// 合法
	path, err := DepsSnapshotPath(root, "20260101T120000123Z-abcdef")
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if !strings.HasSuffix(path, ".json") {
		t.Fatalf("应以 .json 结尾：%q", path)
	}

	// **非法 ID**
	for _, id := range []string{"", "../escape", "abc", "20260101", "20260101T120000123Z-ABCDEF"} {
		if _, err := DepsSnapshotPath(root, id); err == nil {
			t.Errorf("%q 应报错", id)
		}
	}
}

// ---------- 快照元信息 ----------

// **八处归一**。
func TestBuildDepsSnapshotMeta(t *testing.T) {
	doc := map[string]any{
		"id":             "snap1",
		"created_at":     float64(1700000000),
		"created_at_iso": "2026-01-01T00:00:00Z",
		"trigger":        "manual",
		"label":          "before upgrade",
		"package_count":  float64(42),
		"python":         "3.12.1",
	}

	meta := BuildDepsSnapshotMeta(doc)

	if meta.ID != "snap1" {
		t.Fatalf("ID 不对：%q", meta.ID)
	}
	if meta.PackageCount != 42 {
		t.Fatalf("包数不对：%d", meta.PackageCount)
	}
	// **storage 缺省 file**
	if meta.Storage != DepsSnapshotStorageFile {
		t.Fatalf("storage 应缺省 file：%q", meta.Storage)
	}
}

// **package_count 先转浮点**。
func TestBuildDepsSnapshotMetaFloatCount(t *testing.T) {
	// JSON 里的数字可能被解成字符串
	meta := BuildDepsSnapshotMeta(map[string]any{"package_count": "42.0"})

	if meta.PackageCount != 42 {
		t.Fatalf("应解析成 42：%d", meta.PackageCount)
	}
}

// 坏字段不报错。
func TestBuildDepsSnapshotMetaBadFields(t *testing.T) {
	meta := BuildDepsSnapshotMeta(map[string]any{
		"created_at":    "not a number",
		"package_count": []int{1},
	})

	// **坏字段变 0**
	if meta.CreatedAt != 0 {
		t.Fatalf("应是 0：%v", meta.CreatedAt)
	}
	if meta.PackageCount != 0 {
		t.Fatalf("应是 0：%d", meta.PackageCount)
	}
}

// ---------- 恢复差异 ----------

// **三类变更**。
func TestComputeDepsRestoreDiff(t *testing.T) {
	snapshot := []DepsPackage{
		{Name: "requests", Version: "2.31.0"}, // 版本变化
		{Name: "flask", Version: "3.0"},       // 缺失
		{Name: "click", Version: "8.0"},       // 不变
	}
	current := []DepsPackage{
		{Name: "requests", Version: "2.28.0"},
		{Name: "click", Version: "8.0"},
		{Name: "django", Version: "4.0"}, // extra
	}

	diff := ComputeDepsRestoreDiff(snapshot, current)

	// **missing**
	if len(diff.Missing) != 1 || diff.Missing[0].Name != "flask" {
		t.Fatalf("missing 不对：%v", diff.Missing)
	}
	// **extra**
	if len(diff.Extra) != 1 || diff.Extra[0].Name != "django" {
		t.Fatalf("extra 不对：%v", diff.Extra)
	}
	// **changed**
	if len(diff.Changed) != 1 {
		t.Fatalf("changed 不对：%v", diff.Changed)
	}
	if diff.Changed[0].From != "2.28.0" || diff.Changed[0].To != "2.31.0" {
		t.Fatalf("版本方向不对：%+v", diff.Changed[0])
	}
	// **unchanged 用快照包数做基数**
	if diff.Unchanged != 1 {
		t.Fatalf("unchanged 不对：%d", diff.Unchanged)
	}
	// **计数**
	if diff.InstallCount != 2 { // missing + changed
		t.Fatalf("安装数不对：%d", diff.InstallCount)
	}
	if diff.UninstallCount != 1 {
		t.Fatalf("卸载数不对：%d", diff.UninstallCount)
	}
	if diff.TotalChanges != 3 {
		t.Fatalf("总数不对：%d", diff.TotalChanges)
	}
}

// **按小写名对齐**。
func TestComputeDepsRestoreDiffCaseInsensitive(t *testing.T) {
	snapshot := []DepsPackage{{Name: "Django", Version: "4.0"}}
	current := []DepsPackage{{Name: "django", Version: "4.0"}}

	diff := ComputeDepsRestoreDiff(snapshot, current)

	// **同名不同大小写视为同一个 → 无变化**
	if len(diff.Missing) != 0 || len(diff.Extra) != 0 || len(diff.Changed) != 0 {
		t.Fatalf("不该有变化：%+v", diff)
	}
	if diff.Unchanged != 1 {
		t.Fatalf("应是 1 个不变：%d", diff.Unchanged)
	}
}

// **只比 install_count**。
func TestComputeDepsRestoreDiffLimit(t *testing.T) {
	// 构造 60 个缺失包
	snapshot := make([]DepsPackage, 0, 60)
	for index := 0; index < 60; index++ {
		snapshot = append(snapshot, DepsPackage{
			Name:    "pkg" + strings.Repeat("x", index%5) + string(rune('a'+index%26)),
			Version: "1.0",
		})
	}

	diff := ComputeDepsRestoreDiff(snapshot, nil)

	// **超限**
	if !diff.ExceedsLimit {
		t.Fatalf("应超限：%d", diff.InstallCount)
	}
	if diff.Limit != DepsMaxRestoreInstalls {
		t.Fatalf("limit 不对：%d", diff.Limit)
	}
}

// **卸载不设上限**。
func TestComputeDepsRestoreDiffUninstallNoLimit(t *testing.T) {
	// 空快照 + 60 个当前包 → 60 个要卸
	current := make([]DepsPackage, 0, 60)
	for index := 0; index < 60; index++ {
		current = append(current, DepsPackage{
			Name:    "pkg" + string(rune('a'+index%26)) + strings.Repeat("y", index%3),
			Version: "1.0",
		})
	}

	diff := ComputeDepsRestoreDiff(nil, current)

	// **不超限**（因为 install_count 是 0）
	if diff.ExceedsLimit {
		t.Fatalf("卸载不该超限：%d", diff.InstallCount)
	}
	if diff.UninstallCount != len(diff.Extra) {
		t.Fatalf("卸载数不对：%d", diff.UninstallCount)
	}
}

// 无变化。
func TestComputeDepsRestoreDiffNoChanges(t *testing.T) {
	packages := []DepsPackage{{Name: "a", Version: "1.0"}, {Name: "b", Version: "2.0"}}

	diff := ComputeDepsRestoreDiff(packages, packages)

	if diff.TotalChanges != 0 {
		t.Fatalf("应有 0 个变化：%d", diff.TotalChanges)
	}
	if diff.Unchanged != 2 {
		t.Fatalf("应 2 个不变：%d", diff.Unchanged)
	}
}

// ---------- 描述 ----------

func TestDescribeDepsRestoreDiff(t *testing.T) {
	// 无变化
	desc := DescribeDepsRestoreDiff(DepsRestoreDiff{Unchanged: 5})
	if !strings.Contains(desc, "nothing to do") {
		t.Fatalf("应说无事：%q", desc)
	}

	// 有变化
	desc = DescribeDepsRestoreDiff(DepsRestoreDiff{
		InstallCount: 2, UninstallCount: 1, Unchanged: 3, TotalChanges: 3,
	})
	for _, expected := range []string{"2 install", "1 uninstall", "3 unchanged"} {
		if !strings.Contains(desc, expected) {
			t.Errorf("应含 %q：%q", expected, desc)
		}
	}
}

func TestDescribeDepsSnapshotMeta(t *testing.T) {
	desc := DescribeDepsSnapshotMeta(DepsSnapshotMeta{
		ID: "snap1", PackageCount: 42, Trigger: "manual",
		Storage: DepsSnapshotStorageFile,
	})

	for _, expected := range []string{"snap1", "42 packages", "manual", "file"} {
		if !strings.Contains(desc, expected) {
			t.Errorf("应含 %q：%q", expected, desc)
		}
	}
}

// ---------- 端到端 ----------

// 一次安装的完整校验链。
func TestDepsInstallEndToEnd(t *testing.T) {
	// 1. **规格校验**
	spec, err := ValidateDepsPipSpec("requests==2.31.0")
	if err != nil {
		t.Fatalf("应通过：%v", err)
	}

	// 2. **构造命令**
	command := BuildDepsPipActionCommand("install", []string{spec})
	if !depsContains(command, "requests==2.31.0") {
		t.Fatalf("命令应含规格：%v", command)
	}

	// 3. **恶意规格被拒**
	for _, evil := range []string{
		"-e git+https://evil.com/x",
		"pkg; rm -rf /",
		"https://evil.com/pkg",
	} {
		if _, err := ValidateDepsPipSpec(evil); err == nil {
			t.Errorf("%q 应被拒", evil)
		}
	}
}

// 一次快照恢复的完整链。
func TestDepsRestoreEndToEnd(t *testing.T) {
	// 1. **解析当前环境**
	currentText := `[{"name":"requests","version":"2.28.0"},{"name":"django","version":"4.0"}]`
	current, err := ParseDepsPipList(currentText)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	// 2. **快照内容**
	snapshot := []DepsPackage{
		{Name: "requests", Version: "2.31.0"},
		{Name: "flask", Version: "3.0"},
	}

	// 3. **算差异**
	diff := ComputeDepsRestoreDiff(snapshot, current)

	if diff.InstallCount != 2 {
		t.Fatalf("应装 2 个：%d", diff.InstallCount)
	}
	if diff.UninstallCount != 1 {
		t.Fatalf("应卸 1 个：%d", diff.UninstallCount)
	}

	// 4. **检查上限**
	if diff.ExceedsLimit {
		t.Fatal("不该超限")
	}

	// 5. 描述
	desc := DescribeDepsRestoreDiff(diff)
	if !strings.Contains(desc, "2 install") {
		t.Fatalf("描述不对：%q", desc)
	}
}

// 快照 ID 与路径的完整链。
func TestDepsSnapshotIDEndToEnd(t *testing.T) {
	// 1. **生成 ID**
	id, err := NewDepsSnapshotID(1700000000.5, "a1b2c3d4")
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	// 2. **构造路径**
	path, err := DepsSnapshotPath("/data/snapshots", id)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if !strings.Contains(path, id) {
		t.Fatalf("路径应含 ID：%q", path)
	}

	// 3. **归一标签**
	// **用空格而不是\t**：`\t` 不是 printable，会在第一步被删掉
	label := NormalizeDepsSnapshotLabel("  before   upgrade\x00  ")
	if label != "before upgrade" {
		t.Fatalf("标签不对：%q", label)
	}

	// 4. **元信息**
	meta := BuildDepsSnapshotMeta(map[string]any{
		"id": id, "label": label, "trigger": "pre-install",
		"package_count": float64(10),
	})
	if meta.ID != id {
		t.Fatal("ID 不一致")
	}
	if meta.Storage != DepsSnapshotStorageFile {
		t.Fatal("storage 应缺省 file")
	}

	// 5. 描述
	desc := DescribeDepsSnapshotMeta(meta)
	if !strings.Contains(desc, "10 packages") {
		t.Fatalf("描述不对：%q", desc)
	}
}

// depsContains 判断切片是否含某值。
func depsContains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
