package plugins

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/JulyZ0/chiron-desktop/internal/queue"
)

func TestStoreConstants(t *testing.T) {
	if PluginDataDirEnv != "PLUGIN_DATA_DIR" {
		t.Fatalf("环境变量名不对：%q", PluginDataDirEnv)
	}
	if PluginStoreFileName != "plugins.json" {
		t.Fatalf("文件名不对：%q", PluginStoreFileName)
	}
	if PluginServersField != "mcp_servers" {
		t.Fatalf("服务器字段不对：%q", PluginServersField)
	}
	if PluginCommandsField != "commands_enabled" {
		t.Fatalf("开关字段不对：%q", PluginCommandsField)
	}
	if PluginStatusActive != "active" {
		t.Fatalf("状态不对：%q", PluginStatusActive)
	}
	if PluginActiveWindowSeconds != 1800 {
		t.Fatalf("窗口应是 1800 秒：%d", PluginActiveWindowSeconds)
	}
	if !PluginAuditEnabled {
		t.Fatal("审计应默认开启")
	}
	if PluginAuditFilename != "plugin_audit.jsonl" {
		t.Fatalf("审计文件名不对：%q", PluginAuditFilename)
	}
}

// ---------- 配置归一 ----------

// **空 transport 归成 stdio**。
func TestNormalizeServerConfig(t *testing.T) {
	normalized := NormalizeServerConfig(ServerConfig{Name: "s"})

	if normalized.Transport != PluginDefaultTransport {
		t.Fatalf("应归成 stdio：%q", normalized.Transport)
	}
	if normalized.Args == nil {
		t.Fatal("Args 应是空切片")
	}
	if normalized.Env == nil {
		t.Fatal("Env 应是空映射")
	}
	// **空 status 归成 active**
	if normalized.Status != PluginStatusActive {
		t.Fatalf("应归成 active：%q", normalized.Status)
	}

	// 显式值保留
	explicit := NormalizeServerConfig(ServerConfig{
		Name: "s", Transport: " http ", Status: "disabled",
	})
	if explicit.Transport != "http" {
		t.Fatalf("应去空白：%q", explicit.Transport)
	}
	if explicit.Status != "disabled" {
		t.Fatalf("应保留：%q", explicit.Status)
	}

	// 纯空白也归成 stdio
	if got := NormalizeServerConfig(ServerConfig{Transport: "   "}); got.Transport != PluginDefaultTransport {
		t.Fatalf("空白应归成 stdio：%q", got.Transport)
	}
}

// ---------- 数据目录 ----------

func TestPluginDataDir(t *testing.T) {
	// 环境变量优先
	dir := t.TempDir()
	t.Setenv(PluginDataDirEnv, dir)
	// 产品会把环境变量解析成真实路径（展开 8.3 短名 / 符号链接），
	// Windows 的 t.TempDir() 可能返回短名，比较时先对齐。
	resolvedDir := dir
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		resolvedDir = resolved
	}
	if got := PluginDataDir(); got != dir && got != resolvedDir {
		t.Fatalf("应用环境变量：%q", got)
	}

	// 默认：cwd 的上一级 / data / plugins
	t.Setenv(PluginDataDirEnv, "")
	workingDir, _ := os.Getwd()
	want := filepath.Join(filepath.Dir(workingDir), "data", PluginDataDirName)
	if got := PluginDataDir(); got != want {
		t.Fatalf("默认目录不对：%q vs %q", got, want)
	}
}

// ---------- 存取 ----------

func TestPluginStoreSaveAndLoad(t *testing.T) {
	store := NewPluginStore(t.TempDir())

	original := []ServerConfig{
		{Name: "filesystem", Command: "npx", Args: []string{"-y", "fs"},
			Env: map[string]string{"TOKEN": "t1"}, Description: "文件系统",
			ReadOnly: true, Approved: true},
		{Name: "shell", Transport: "http", URL: "http://x"},
	}

	if err := store.Save("user-1", original); err != nil {
		t.Fatalf("保存失败：%v", err)
	}

	loaded := store.Load("user-1")

	if len(loaded) != 2 {
		t.Fatalf("应有 2 条：%d", len(loaded))
	}
	// **列表顺序保留**
	if loaded[0].Name != "filesystem" {
		t.Fatalf("顺序不对：%v", loaded[0].Name)
	}
	if loaded[0].Description != "文件系统" {
		t.Fatalf("中文应保留：%q", loaded[0].Description)
	}
	if !loaded[0].ReadOnly || !loaded[0].Approved {
		t.Fatalf("布尔字段不对：%+v", loaded[0])
	}
	if loaded[1].Transport != "http" {
		t.Fatalf("传输不对：%q", loaded[1].Transport)
	}
	// **省略 transport 的被归成 stdio**
	if loaded[0].Transport != PluginDefaultTransport {
		t.Fatalf("应归成 stdio：%q", loaded[0].Transport)
	}
}

// **整个文件读不了 → 空**。
func TestPluginStoreLoadMissing(t *testing.T) {
	store := NewPluginStore(t.TempDir())

	if got := store.Load("nobody"); len(got) != 0 {
		t.Fatalf("应是空：%v", got)
	}
}

// 非法 JSON → 空。
func TestPluginStoreLoadInvalidJSON(t *testing.T) {
	root := t.TempDir()
	store := NewPluginStore(root)
	_ = os.MkdirAll(filepath.Join(root, "u1"), 0o755)
	_ = os.WriteFile(filepath.Join(root, "u1", PluginStoreFileName), []byte("{bad"), 0o644)

	if got := store.Load("u1"); len(got) != 0 {
		t.Fatalf("应是空：%v", got)
	}
}

// **单条坏掉跳过，其余照读**。
func TestPluginStoreLoadPartialFailure(t *testing.T) {
	root := t.TempDir()
	store := NewPluginStore(root)
	_ = os.MkdirAll(filepath.Join(root, "u1"), 0o755)

	payload := `{
		"mcp_servers": [
			{"name": "good-1", "command": "a"},
			{"command": "no-name"},
			{"name": ""},
			"not-an-object",
			{"name": "good-2", "command": "b", "approved": true}
		]
	}`
	_ = os.WriteFile(filepath.Join(root, "u1", PluginStoreFileName), []byte(payload), 0o644)

	loaded := store.Load("u1")

	// **只保留两条有好名字的**
	if len(loaded) != 2 {
		t.Fatalf("应有 2 条：%d（%v）", len(loaded), loaded)
	}
	if loaded[0].Name != "good-1" || loaded[1].Name != "good-2" {
		t.Fatalf("内容不对：%v", loaded)
	}
	if !loaded[1].Approved {
		t.Fatal("approved 应被读到")
	}
}

// **布尔字段只认真正的布尔**。
func TestPluginStoreLoadBoolFields(t *testing.T) {
	root := t.TempDir()
	store := NewPluginStore(root)
	_ = os.MkdirAll(filepath.Join(root, "u1"), 0o755)

	payload := `{"mcp_servers": [
		{"name": "a", "approved": true, "read_only": false},
		{"name": "b", "approved": "true", "read_only": 1}
	]}`
	_ = os.WriteFile(filepath.Join(root, "u1", PluginStoreFileName), []byte(payload), 0o644)

	loaded := store.Load("u1")

	if !loaded[0].Approved || loaded[0].ReadOnly {
		t.Fatalf("a 的布尔不对：%+v", loaded[0])
	}
	// **字符串 "true" 与数字 1 都不算真**
	if loaded[1].Approved || loaded[1].ReadOnly {
		t.Fatalf("非布尔不该算真：%+v", loaded[1])
	}
}

// ---------- 总开关 ----------

// **读失败返回 false**（最保守方向）。
func TestPluginStoreCommandsEnabled(t *testing.T) {
	store := NewPluginStore(t.TempDir())

	// 文件不存在
	if store.CommandsEnabled("nobody") {
		t.Fatal("应返回 false")
	}

	// 正常值
	root := t.TempDir()
	store = NewPluginStore(root)
	_ = os.MkdirAll(filepath.Join(root, "u1"), 0o755)
	_ = os.WriteFile(filepath.Join(root, "u1", PluginStoreFileName),
		[]byte(`{"commands_enabled": true}`), 0o644)

	if !store.CommandsEnabled("u1") {
		t.Fatal("应返回 true")
	}

	// 非法 JSON
	_ = os.WriteFile(filepath.Join(root, "u1", PluginStoreFileName), []byte("{bad"), 0o644)
	if store.CommandsEnabled("u1") {
		t.Fatal("非法 JSON 应返回 false")
	}
}

// **改开关要保留其余键**。
func TestPluginStoreSetCommandsEnabledPreserves(t *testing.T) {
	root := t.TempDir()
	store := NewPluginStore(root)
	_ = os.MkdirAll(filepath.Join(root, "u1"), 0o755)
	_ = os.WriteFile(filepath.Join(root, "u1", PluginStoreFileName),
		[]byte(`{"mcp_servers":[{"name":"keep-me"}],"other":"x"}`), 0o644)

	if err := store.SetCommandsEnabled("u1", true); err != nil {
		t.Fatalf("设置失败：%v", err)
	}

	// 开关生效
	if !store.CommandsEnabled("u1") {
		t.Fatal("开关应生效")
	}
	// **服务器配置还在**
	loaded := store.Load("u1")
	if len(loaded) != 1 || loaded[0].Name != "keep-me" {
		t.Fatalf("配置应保留：%v", loaded)
	}
}

// 文件不存在时从空对象开始并补 servers 字段。
func TestPluginStoreSetCommandsEnabledCreates(t *testing.T) {
	root := t.TempDir()
	store := NewPluginStore(root)

	if err := store.SetCommandsEnabled("new-user", true); err != nil {
		t.Fatalf("设置失败：%v", err)
	}

	if !store.CommandsEnabled("new-user") {
		t.Fatal("应生效")
	}
	// **文件的形状完整**
	data, _ := os.ReadFile(store.Path("new-user"))
	if !strings.Contains(string(data), PluginServersField) {
		t.Fatalf("应补 servers 字段：%s", data)
	}
}

// ---------- 两道闸门 ----------

// **闸门 1：总开关关闭 → 返回空**。
func TestActiveServersGateDisabled(t *testing.T) {
	root := t.TempDir()
	store := NewPluginStore(root)
	_ = os.MkdirAll(filepath.Join(root, "u1"), 0o755)
	_ = os.WriteFile(filepath.Join(root, "u1", PluginStoreFileName), []byte(`{
		"commands_enabled": false,
		"mcp_servers": [
			{"name": "a", "status": "active", "approved": true},
			{"name": "b", "status": "disabled", "approved": true}
		]
	}`), 0o644)

	active, skipped, rejected := store.ActiveServers("u1")

	if len(active) != 0 {
		t.Fatalf("应是空：%v", active)
	}
	// **只统计 active 状态被跳过的**
	if skipped != 1 {
		t.Fatalf("应跳过 1 个：%d", skipped)
	}
	if len(rejected) != 0 {
		t.Fatalf("不该有 rejected：%v", rejected)
	}
}

// **闸门 2：未授权被拒**。
func TestActiveServersGateUnapproved(t *testing.T) {
	root := t.TempDir()
	store := NewPluginStore(root)
	_ = os.MkdirAll(filepath.Join(root, "u1"), 0o755)
	_ = os.WriteFile(filepath.Join(root, "u1", PluginStoreFileName), []byte(`{
		"commands_enabled": true,
		"mcp_servers": [
			{"name": "ok", "status": "active", "approved": true},
			{"name": "unapproved", "status": "active", "approved": false},
			{"name": "disabled", "status": "disabled", "approved": true}
		]
	}`), 0o644)

	active, skipped, rejected := store.ActiveServers("u1")

	if len(active) != 1 || active[0].Name != "ok" {
		t.Fatalf("应只启用 ok：%v", active)
	}
	if skipped != 0 {
		t.Fatalf("闸门 1 已开，不该跳过：%d", skipped)
	}
	// **未授权的被单独报告**
	if len(rejected) != 1 || rejected[0] != "unapproved" {
		t.Fatalf("rejected 不对：%v", rejected)
	}
}

// 全空。
func TestActiveServersEmpty(t *testing.T) {
	store := NewPluginStore(t.TempDir())

	active, skipped, rejected := store.ActiveServers("nobody")

	if len(active) != 0 || skipped != 0 || len(rejected) != 0 {
		t.Fatalf("应全空：%v/%d/%v", active, skipped, rejected)
	}
}

// ---------- 签名 ----------

// **按名字排序，顺序无关**。
func TestPluginStoreSignature(t *testing.T) {
	root := t.TempDir()
	store := NewPluginStore(root)
	_ = os.MkdirAll(filepath.Join(root, "u1"), 0o755)

	// 顺序 1
	_ = os.WriteFile(filepath.Join(root, "u1", PluginStoreFileName), []byte(`{
		"mcp_servers": [{"name": "b", "command": "2"}, {"name": "a", "command": "1"}]
	}`), 0o644)
	first := store.Signature("u1")

	// 顺序 2（内容相同，顺序不同）
	_ = os.WriteFile(filepath.Join(root, "u1", PluginStoreFileName), []byte(`{
		"mcp_servers": [{"name": "a", "command": "1"}, {"name": "b", "command": "2"}]
	}`), 0o644)
	second := store.Signature("u1")

	if first != second {
		t.Fatalf("顺序不该影响签名：\n%s\n%s", first, second)
	}
	if first == "" {
		t.Fatal("签名不该为空")
	}

	// 内容变化 → 签名变化
	_ = os.WriteFile(filepath.Join(root, "u1", PluginStoreFileName), []byte(`{
		"mcp_servers": [{"name": "a", "command": "CHANGED"}, {"name": "b", "command": "2"}]
	}`), 0o644)
	if store.Signature("u1") == first {
		t.Fatal("内容变化应改变签名")
	}
}

// ---------- 活跃追踪 ----------

func TestActiveTracker(t *testing.T) {
	setenvClean(t)

	now := 1000.0
	tracker := NewActiveTracker(0, func() float64 { return now })

	if tracker.Window() != PluginActiveWindowSeconds {
		t.Fatalf("应用默认窗口：%v", tracker.Window())
	}

	// 空 user 忽略
	tracker.Touch("")
	if tracker.Size() != 0 {
		t.Fatal("空 user 不该记录")
	}

	tracker.Touch("u1")
	if tracker.Size() != 1 {
		t.Fatalf("应记录 1 个：%d", tracker.Size())
	}
	if !tracker.IsActive("u1") {
		t.Fatal("应活跃")
	}
}

// **窗口边界：isActive 用 `<=`，ActiveUsers 用 `>`**。
func TestActiveTrackerBoundary(t *testing.T) {
	now := 1000.0
	tracker := NewActiveTracker(1800, func() float64 { return now })

	tracker.Touch("u1") // ts = 1000

	// 恰好 1800 秒后
	now = 2800

	// **isActive 判活跃**（age == window）
	if !tracker.IsActive("u1") {
		t.Fatal("边界上 isActive 应判活跃")
	}
	// **ActiveUsers 不包含**（严格大于 cutoff）
	if len(tracker.ActiveUsers()) != 0 {
		t.Fatalf("边界上不该在 ActiveUsers 里：%v", tracker.ActiveUsers())
	}

	// 1799.9 秒后：两个都活跃
	now = 2799.9
	if !tracker.IsActive("u1") {
		t.Fatal("应活跃")
	}
	if len(tracker.ActiveUsers()) != 1 {
		t.Fatal("应包含")
	}

	// 1800.1 秒后：两个都不活跃
	now = 2800.1
	if tracker.IsActive("u1") {
		t.Fatal("不该活跃")
	}
	if len(tracker.ActiveUsers()) != 0 {
		t.Fatal("不该包含")
	}
}

// **Prune 与 ActiveUsers 严格互补**。
func TestActiveTrackerPrune(t *testing.T) {
	now := 1000.0
	tracker := NewActiveTracker(100, func() float64 { return now })

	tracker.Touch("old")
	now = 1150
	tracker.Touch("new")

	// 现在 1150，窗口 100 → cutoff 1050
	// old(1000) <= 1050 → 陈旧；new(1150) > 1050 → 活跃
	if len(tracker.ActiveUsers()) != 1 {
		t.Fatalf("应有 1 个活跃：%v", tracker.ActiveUsers())
	}

	removed := tracker.Prune()

	if removed != 1 {
		t.Fatalf("应清 1 个：%d", removed)
	}
	if tracker.Size() != 1 {
		t.Fatalf("应剩 1 个：%d", tracker.Size())
	}
	if !tracker.IsActive("new") {
		t.Fatal("new 应留下")
	}
}

// **按最近活跃降序**。
func TestActiveTrackerSorted(t *testing.T) {
	now := 1000.0
	tracker := NewActiveTracker(1800, func() float64 { return now })

	tracker.Touch("first")
	now = 1010
	tracker.Touch("second")
	now = 1020
	tracker.Touch("third")

	sorted := tracker.ActiveUsersSorted(0)

	if len(sorted) != 3 {
		t.Fatalf("应有 3 个：%v", sorted)
	}
	// **最近的在前**
	if sorted[0] != "third" || sorted[1] != "second" || sorted[2] != "first" {
		t.Fatalf("顺序不对：%v", sorted)
	}

	// limit
	limited := tracker.ActiveUsersSorted(2)
	if len(limited) != 2 {
		t.Fatalf("应截到 2：%v", limited)
	}
	if limited[0] != "third" {
		t.Fatalf("最近的应在前：%v", limited)
	}
}

// limit 为 0 表示不限。
func TestActiveTrackerSortedNoLimit(t *testing.T) {
	now := 1000.0
	tracker := NewActiveTracker(1800, func() float64 { return now })

	for _, user := range []string{"a", "b", "c", "d"} {
		tracker.Touch(user)
	}

	if got := tracker.ActiveUsersSorted(0); len(got) != 4 {
		t.Fatalf("0 应不限：%v", got)
	}
	if got := tracker.ActiveUsersSorted(-1); len(got) != 4 {
		t.Fatalf("负数应不限：%v", got)
	}
}

// **合并只在时间戳更大时更新**。
func TestActiveTrackerMergeRemote(t *testing.T) {
	now := 1000.0
	tracker := NewActiveTracker(1800, func() float64 { return now })

	tracker.Touch("u1") // ts = 1000

	// 远端更新的时间
	updated := tracker.MergeRemote(map[string]float64{"u1": 1050, "u2": 1030})
	if updated != 2 {
		t.Fatalf("应更新 2 个：%d", updated)
	}

	// **更旧的时间不覆盖**
	updated = tracker.MergeRemote(map[string]float64{"u1": 900})
	if updated != 0 {
		t.Fatalf("更旧的不该更新：%d", updated)
	}
	if !tracker.IsActive("u1") {
		t.Fatal("u1 应在")
	}
}

func TestActiveTrackerShared(t *testing.T) {
	tracker := NewActiveTracker(0, nil)
	if tracker.Shared() {
		t.Fatal("进程内追踪器不该是共享的")
	}
}

func TestActiveUsersKey(t *testing.T) {
	t.Setenv(queue.HeartbeatOriginsEnv, "")

	if got := ActiveUsersKey(); got != "mcp:active_users" {
		t.Fatalf("键不对：%q", got)
	}

	t.Setenv(queue.HeartbeatOriginsEnv, "test:")
	if got := ActiveUsersKey(); got != "test:mcp:active_users" {
		t.Fatalf("应加前缀：%q", got)
	}
}

func TestDescribeActiveTracker(t *testing.T) {
	if got := DescribeActiveTracker(nil); !strings.Contains(got, "none") {
		t.Fatalf("应说明无：%q", got)
	}

	tracker := NewActiveTracker(60, func() float64 { return 0 })
	tracker.Touch("u1")
	got := DescribeActiveTracker(tracker)
	if !strings.Contains(got, "1 user") {
		t.Fatalf("应含用户数：%q", got)
	}
	if !strings.Contains(got, "window=60") {
		t.Fatalf("应含窗口：%q", got)
	}
}

// ---------- 审计 ----------

func TestBuildPluginAuditEntry(t *testing.T) {
	entry := BuildPluginAuditEntry("my-plugin", "", "tenant-1", "user-1", "sess-1",
		"2026-01-01T00:00:00Z", true, 0, false, nil, nil)

	// **空 action 给默认**
	if entry.Action != PluginAuditDefaultAction {
		t.Fatalf("应用默认动作：%q", entry.Action)
	}
	if entry.Tenant != "tenant-1" || entry.User != "user-1" {
		t.Fatalf("字段不对：%+v", entry)
	}
	if !entry.Success {
		t.Fatal("应是成功")
	}
	if entry.HasDuration {
		t.Fatal("不该有耗时")
	}
	if entry.Error != "" {
		t.Fatal("不该有错误")
	}
}

// **输入键排序**。
func TestBuildPluginAuditEntryInputKeys(t *testing.T) {
	entry := BuildPluginAuditEntry("p", "execute", "", "", "", "ts", true,
		0, false, nil, []string{"z", "a", "m"})

	if !entry.HasInputKeys {
		t.Fatal("应标记有输入键")
	}
	if len(entry.InputKeys) != 3 {
		t.Fatalf("应有 3 个：%v", entry.InputKeys)
	}
	if entry.InputKeys[0] != "a" || entry.InputKeys[1] != "m" || entry.InputKeys[2] != "z" {
		t.Fatalf("应排序：%v", entry.InputKeys)
	}
}

func TestMarshalPluginAuditEntry(t *testing.T) {
	// 最小字段
	entry := BuildPluginAuditEntry("p", "execute", "", "", "", "ts", true,
		0, false, nil, nil)
	line, err := MarshalPluginAuditEntry(entry)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	for _, expected := range []string{`"plugin":"p"`, `"success":true`, `"ts":"ts"`} {
		if !strings.Contains(line, expected) {
			t.Errorf("应含 %q：%s", expected, line)
		}
	}
	// **不该有可选字段**
	if strings.Contains(line, "duration_ms") {
		t.Fatalf("不该有耗时：%s", line)
	}
	if strings.Contains(line, "input_keys") {
		t.Fatalf("不该有输入键：%s", line)
	}

	// 带可选字段
	entry = BuildPluginAuditEntry("p", "execute", "", "", "", "ts", false,
		123, true, errors.New("boom"), []string{"k"})
	line, err = MarshalPluginAuditEntry(entry)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	for _, expected := range []string{`"duration_ms":123`, `"error":"boom"`, `"input_keys"`} {
		if !strings.Contains(line, expected) {
			t.Errorf("应含 %q：%s", expected, line)
		}
	}
}

// **审计失败一律吞掉**。
func TestRecordPluginAudit(t *testing.T) {
	var lines []string
	writer := func(line string) error {
		lines = append(lines, line)
		return nil
	}

	entry := BuildPluginAuditEntry("p", "execute", "", "", "", "ts", true,
		0, false, nil, nil)

	RecordPluginAudit(writer, entry)

	if len(lines) != 1 {
		t.Fatalf("应写一行：%d", len(lines))
	}
	// **带换行**
	if !strings.HasSuffix(lines[0], "\n") {
		t.Fatalf("应有换行：%q", lines[0])
	}

	// **写失败不 panic**
	failing := func(string) error { return errors.New("disk full") }
	RecordPluginAudit(failing, entry)

	// nil writer 安全
	RecordPluginAudit(nil, entry)
}

// ---------- 端到端 ----------

// 写入 → 两道闸门 → 签名的完整链路。
func TestStoreEndToEnd(t *testing.T) {
	root := t.TempDir()
	store := NewPluginStore(root)

	// 1. 保存两条（一条授权、一条没授权）
	servers := []ServerConfig{
		{Name: "readonly-fs", Command: "npx", Args: []string{"fs"},
			Approved: true, ReadOnly: true, Description: "只读文件系统"},
		{Name: "shell", Command: "bash", Approved: false},
	}
	if err := store.Save("u1", servers); err != nil {
		t.Fatalf("保存失败：%v", err)
	}

	// 2. **总开关没开 → 什么都没有**
	active, skipped, _ := store.ActiveServers("u1")
	if len(active) != 0 {
		t.Fatalf("闸门 1 应拦住：%v", active)
	}
	if skipped != 2 {
		t.Fatalf("应报告 2 条被跳过：%d", skipped)
	}

	// 3. 开总开关
	if err := store.SetCommandsEnabled("u1", true); err != nil {
		t.Fatalf("设置失败：%v", err)
	}

	// 4. **现在只剩授权的**
	active, skipped, rejected := store.ActiveServers("u1")
	if len(active) != 1 || active[0].Name != "readonly-fs" {
		t.Fatalf("应只启用只读那台：%v", active)
	}
	if skipped != 0 {
		t.Fatalf("闸门 1 已开：%d", skipped)
	}
	if len(rejected) != 1 || rejected[0] != "shell" {
		t.Fatalf("shell 应被拒：%v", rejected)
	}
	// **只读标记要能传到连接池**
	if !active[0].ReadOnly {
		t.Fatal("read_only 应保留")
	}

	// 5. 签名稳定
	firstSig := store.Signature("u1")
	if firstSig == "" {
		t.Fatal("签名不该为空")
	}
	if store.Signature("u1") != firstSig {
		t.Fatal("重复读取应同签名")
	}
}

// 审计的完整链路：条件字段 + 排序 + 写入。
func TestAuditEndToEnd(t *testing.T) {
	var buffer strings.Builder
	writer := func(line string) error {
		buffer.WriteString(line)
		return nil
	}

	// 一次失败的调用
	entry := BuildPluginAuditEntry("filesystem", "read",
		"tenant-a", "user-b", "sess-c", "2026-01-01T00:00:00Z",
		false, 1250, true, errors.New("permission denied"),
		[]string{"path", "encoding"})

	RecordPluginAudit(writer, entry)

	line := buffer.String()
	// **键名排序**
	if !strings.Contains(line, `"input_keys":["encoding","path"]`) {
		t.Fatalf("键名应排序：%s", line)
	}
	// **不记录参数值**
	if strings.Contains(line, "a.txt") {
		t.Fatalf("不该记录参数值：%s", line)
	}
	if !strings.Contains(line, `"duration_ms":1250`) {
		t.Fatalf("应含耗时：%s", line)
	}
	if !strings.Contains(line, `"success":false`) {
		t.Fatalf("应含成功标记：%s", line)
	}
}

// 活跃追踪 + 预算裁减的完整链路。
func TestActiveTrackerBudgetEndToEnd(t *testing.T) {
	now := 1000.0
	tracker := NewActiveTracker(1800, func() float64 { return now })

	// 五个用户依次活跃
	users := []string{"u1", "u2", "u3", "u4", "u5"}
	for _, user := range users {
		tracker.Touch(user)
		now += 10
	}

	// 1. 全部在窗口内
	if len(tracker.ActiveUsers()) != 5 {
		t.Fatalf("应有 5 个：%v", tracker.ActiveUsers())
	}

	// 2. **预算 3 人 → 取最近的 3 个**
	served := tracker.ActiveUsersSorted(3)
	if len(served) != 3 {
		t.Fatalf("应服务 3 个：%v", served)
	}
	// **最近的在最前**
	if served[0] != "u5" || served[1] != "u4" || served[2] != "u3" {
		t.Fatalf("顺序不对：%v", served)
	}

	// 3. 被挤掉的
	skipped := PoolSkippedUsers(len(tracker.ActiveUsers()), len(served))
	if skipped != 2 {
		t.Fatalf("应跳过 2：%d", skipped)
	}
	if got := PoolBudgetWarning(3, len(served), skipped); got == "" {
		t.Fatal("应产生告警")
	}
}

// setenvClean 清掉可能干扰的环境变量。
func setenvClean(t *testing.T) {
	t.Helper()
	t.Setenv(PluginDataDirEnv, "")
	t.Setenv(queue.HeartbeatOriginsEnv, "")
}
