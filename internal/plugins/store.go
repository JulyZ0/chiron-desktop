package plugins

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/queue"
)

// 插件存储的常量。对应 plugins/store.py。
const (
	// PluginDataDirEnv 是插件数据目录的环境变量。
	PluginDataDirEnv = "PLUGIN_DATA_DIR"
	// PluginDataDirName 是默认数据目录名。
	PluginDataDirName = "plugins"
	// PluginStoreFileName 是每个用户的配置文件。
	PluginStoreFileName = "plugins.json"
	// PluginServersField 是配置文件里服务器列表的字段名。
	PluginServersField = "mcp_servers"
	// PluginCommandsField 是执行总开关的字段名。
	PluginCommandsField = "commands_enabled"
	// PluginStatusActive 是「启用」状态。
	PluginStatusActive = "active"
	// PluginDefaultTransport 是默认传输方式。
	PluginDefaultTransport = "stdio"
	// PluginActiveWindowSeconds 是活跃窗口的默认值。
	PluginActiveWindowSeconds = 30 * 60
)

// ServerConfig 是一个 MCP 服务器配置。
type ServerConfig struct {
	Name        string
	Transport   string
	Command     string
	Args        []string
	Env         map[string]string
	URL         string
	Description string
	Version     string
	Status      string
	Approved    bool
	ReadOnly    bool
}

// stringOrEmpty 取字符串字段（非字符串返回空串）。
func stringOrEmpty(value any) string {
	if text, isString := value.(string); isString {
		return text
	}
	return ""
}

// stringOrDefault 取字符串字段，缺失时用默认值。
func stringOrDefault(value any, fallback string) string {
	if text, isString := value.(string); isString && text != "" {
		return text
	}
	return fallback
}

// boolOf 取布尔字段。
//
// **只有真正的布尔才算真**：字符串 "false" 不是 false，
// 但也不是 true——所以不当成真值处理。
func boolOf(value any) bool {
	if flag, isBool := value.(bool); isBool {
		return flag
	}
	return false
}

// stringSliceOf 取字符串数组字段。
func stringSliceOf(value any) []string {
	list, isList := value.([]any)
	if !isList {
		if strings, isStrings := value.([]string); isStrings {
			out := make([]string, len(strings))
			copy(out, strings)
			return out
		}
		return nil
	}
	out := make([]string, 0, len(list))
	for _, item := range list {
		if text, isString := item.(string); isString {
			out = append(out, text)
		}
	}
	return out
}

// stringMapOf 取字符串映射字段。
func stringMapOf(value any) map[string]string {
	if typed, isTyped := value.(map[string]string); isTyped {
		out := make(map[string]string, len(typed))
		for key, item := range typed {
			out[key] = item
		}
		return out
	}
	object, isObject := value.(map[string]any)
	if !isObject {
		return nil
	}
	out := make(map[string]string, len(object))
	for key, item := range object {
		if text, isString := item.(string); isString {
			out[key] = text
		}
	}
	return out
}

// NormalizeServerConfig 归一服务器配置。
//
// 对应 `__post_init__`。**空或空白的 transport 归成 stdio**：
// 否则下游的连接指纹会把「省略」与「显式 stdio」当成两台服务器。
//
// 其余字段的零值兜底也在这里做，让结构体的使用方不用每次判断。
func NormalizeServerConfig(server ServerConfig) ServerConfig {
	transport := strings.TrimSpace(server.Transport)
	if transport == "" {
		transport = PluginDefaultTransport
	}
	server.Transport = transport

	if server.Args == nil {
		server.Args = []string{}
	}
	if server.Env == nil {
		server.Env = map[string]string{}
	}
	if strings.TrimSpace(server.Status) == "" {
		server.Status = PluginStatusActive
	}
	return server
}

// PluginDataDir 返回插件数据目录。
//
// 对应 `plugin_data_dir`。**默认是「当前目录的上一级 / data / plugins」**：
// 这是进程从 `app/` 或 `app/bin/` 启动时的布局假设。
func PluginDataDir() string {
	if env := strings.TrimSpace(os.Getenv(PluginDataDirEnv)); env != "" {
		if resolved, err := filepath.Abs(env); err == nil {
			return resolveLoose(env, resolved)
		}
		return env
	}
	workingDir, err := os.Getwd()
	if err != nil {
		return filepath.Join("data", PluginDataDirName)
	}
	return filepath.Join(filepath.Dir(workingDir), "data", PluginDataDirName)
}

// resolveLoose 尽量解析路径（不要求存在）。
func resolveLoose(target, absolute string) string {
	resolved, err := filepath.EvalSymlinks(absolute)
	if err == nil {
		return resolved
	}
	return absolute
}

// ---------- 存储 ----------

// PluginStore 读写每个用户的插件配置。
type PluginStore struct {
	root string
}

// NewPluginStore 返回一个存储。
func NewPluginStore(dataDir string) *PluginStore {
	root := strings.TrimSpace(dataDir)
	if root == "" {
		root = PluginDataDir()
	}
	return &PluginStore{root: root}
}

// Root 返回数据根目录。
func (s *PluginStore) Root() string { return s.root }

// Path 返回某个用户的配置文件路径。
func (s *PluginStore) Path(userID string) string {
	return filepath.Join(s.root, userID, PluginStoreFileName)
}

// Save 保存服务器配置。
func (s *PluginStore) Save(userID string, servers []ServerConfig) error {
	target := s.Path(userID)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}

	encoded := make([]map[string]any, 0, len(servers))
	for _, server := range servers {
		normalized := NormalizeServerConfig(server)
		encoded = append(encoded, map[string]any{
			"name":        normalized.Name,
			"transport":   normalized.Transport,
			"command":     normalized.Command,
			"args":        normalized.Args,
			"env":         normalized.Env,
			"url":         normalized.URL,
			"description": normalized.Description,
			"version":     normalized.Version,
			"status":      normalized.Status,
			"approved":    normalized.Approved,
			"read_only":   normalized.ReadOnly,
		})
	}

	payload, err := json.MarshalIndent(map[string]any{
		PluginServersField: encoded,
	}, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(target, payload, 0o644)
}

// Load 读取服务器配置。
//
// 对应 `load`。**两级容错**：
//
//  1. 整个文件读不了或不是合法 JSON → 空列表
//  2. **单条坏掉跳过这条，继续读其余**
//
// 第 2 条很重要：一份配置里有一条写坏，不该让这个用户的
// 所有插件都消失。
//
// `name` 是唯一必需字段——没有名字的配置无法注册工具。
func (s *PluginStore) Load(userID string) []ServerConfig {
	data, err := os.ReadFile(s.Path(userID))
	if err != nil {
		return nil
	}

	var parsed map[string]any
	if jsonErr := json.Unmarshal(data, &parsed); jsonErr != nil {
		return nil
	}

	rawServers, _ := parsed[PluginServersField].([]any)
	if len(rawServers) == 0 {
		return nil
	}

	servers := make([]ServerConfig, 0, len(rawServers))
	for _, item := range rawServers {
		object, isObject := item.(map[string]any)
		if !isObject {
			continue
		}
		name, hasName := object["name"].(string)
		if !hasName || name == "" {
			// **没有名字的条目不认**
			continue
		}
		servers = append(servers, NormalizeServerConfig(ServerConfig{
			Name:        name,
			Transport:   stringOrEmpty(object["transport"]),
			Command:     stringOrEmpty(object["command"]),
			Args:        stringSliceOf(object["args"]),
			Env:         stringMapOf(object["env"]),
			URL:         stringOrEmpty(object["url"]),
			Description: stringOrEmpty(object["description"]),
			Version:     stringOrEmpty(object["version"]),
			Status:      stringOrDefault(object["status"], PluginStatusActive),
			Approved:    boolOf(object["approved"]),
			ReadOnly:    boolOf(object["read_only"]),
		}))
	}
	return servers
}

// CommandsEnabled 返回执行总开关。
//
// **读失败返回 false**：总开关是安全闸门，读不出来时
// 必须是「关闭」——那是最保守的方向。
func (s *PluginStore) CommandsEnabled(userID string) bool {
	data, err := os.ReadFile(s.Path(userID))
	if err != nil {
		return false
	}
	var parsed map[string]any
	if jsonErr := json.Unmarshal(data, &parsed); jsonErr != nil {
		return false
	}
	return boolOf(parsed[PluginCommandsField])
}

// SetCommandsEnabled 设置执行总开关。
//
// 对应 `set_commands_enabled`。**保留其余键**：改一个开关
// 不该把服务器配置一起清掉。
//
// 读失败或不是对象时从空对象开始，并**补上 servers 字段**——
// 让配置文件有稳定的形状。
func (s *PluginStore) SetCommandsEnabled(userID string, enabled bool) error {
	target := s.Path(userID)

	var parsed map[string]any
	if data, err := os.ReadFile(target); err == nil {
		var decoded any
		if jsonErr := json.Unmarshal(data, &decoded); jsonErr == nil {
			if object, isObject := decoded.(map[string]any); isObject {
				parsed = object
			}
		}
	}
	if parsed == nil {
		parsed = map[string]any{}
	}

	parsed[PluginCommandsField] = enabled
	if _, exists := parsed[PluginServersField]; !exists {
		parsed[PluginServersField] = []any{}
	}

	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	payload, err := json.MarshalIndent(parsed, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(target, payload, 0o644)
}

// ActiveServers 返回实际启用的服务器。
//
// 对应 `active_servers`。**两道闸门**：
//
//  1. **执行总开关必须打开**（`commands_enabled`）
//  2. **每条必须 `approved`**，只看 `status == active` 不够
//
// 闸门 1 关闭时直接返回空，并报告有多少条 active 被跳过——
// 那个数字是运维排查「为什么插件没生效」的第一条线索。
//
// 闸门 2 的意义：`status=active` 只表示配置存在，
// `approved` 才是用户对「这条配置可以跑」的确认。
func (s *PluginStore) ActiveServers(userID string) (active []ServerConfig,
	skippedByGate int, rejectedUnapproved []string) {

	loaded := s.Load(userID)

	if !s.CommandsEnabled(userID) {
		skipped := make([]string, 0, len(loaded))
		for _, server := range loaded {
			if server.Status == PluginStatusActive {
				skipped = append(skipped, server.Name)
			}
		}
		return nil, len(skipped), nil
	}

	active = make([]ServerConfig, 0, len(loaded))
	rejected := make([]string, 0, 4)
	for _, server := range loaded {
		if server.Status != PluginStatusActive {
			continue
		}
		if !server.Approved {
			rejected = append(rejected, server.Name)
			continue
		}
		active = append(active, server)
	}
	return active, 0, rejected
}

// Signature 返回配置的签名。
//
// 对应 `signature`。**按名字排序 + 键排序的 JSON**：
// 签名用于判断「配置有没有变」，顺序变化不该算变化。
func (s *PluginStore) Signature(userID string) string {
	servers := s.Load(userID)
	sort.SliceStable(servers, func(i, j int) bool {
		return servers[i].Name < servers[j].Name
	})

	encoded := make([]map[string]any, 0, len(servers))
	for _, server := range servers {
		encoded = append(encoded, map[string]any{
			"name":        server.Name,
			"transport":   server.Transport,
			"command":     server.Command,
			"args":        server.Args,
			"env":         server.Env,
			"url":         server.URL,
			"description": server.Description,
			"version":     server.Version,
			"status":      server.Status,
			"approved":    server.Approved,
			"read_only":   server.ReadOnly,
		})
	}

	payload, err := json.Marshal(encoded)
	if err != nil {
		return ""
	}
	return string(payload)
}

// ---------- 活跃追踪 ----------

// ActiveTracker 追踪最近活跃的用户。
//
// 对应 ActiveTracker。**窗口边界在三个方法里不一致，
// 那是源实现的既有形状，迁移保留**：
//
//	isActive      用 `age <= window`（含边界）
//	ActiveUsers   用 `age <  window`（不含边界）
//	Prune         用 `age >= window`（不含边界）
//
// `ActiveUsers` 与 `Prune` 互补无缝隙；`isActive` 比它们
// 多包含一个边界点。
type ActiveTracker struct {
	mu   sync.Mutex
	last map[string]float64
	// window 是窗口覆盖（0 表示用默认值）。
	window float64
	clock  func() float64
}

// NewActiveTracker 返回一个活跃追踪器。
func NewActiveTracker(windowSeconds float64, clock func() float64) *ActiveTracker {
	if clock == nil {
		clock = func() float64 { return float64(time.Now().UnixNano()) / 1e9 }
	}
	return &ActiveTracker{
		last:   map[string]float64{},
		window: windowSeconds,
		clock:  clock,
	}
}

// Window 返回生效的窗口长度。
func (t *ActiveTracker) Window() float64 {
	if t.window > 0 {
		return t.window
	}
	return PluginActiveWindowSeconds
}

// Touch 记录一次活跃。
func (t *ActiveTracker) Touch(userID string) {
	if userID == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.last[userID] = t.clock()
}

// IsActive 判断用户是否在窗口内。
//
// **用「小于等于」**：恰好等于窗口也算活跃。
func (t *ActiveTracker) IsActive(userID string) bool {
	if userID == "" {
		return false
	}
	t.mu.Lock()
	stamp := t.last[userID]
	t.mu.Unlock()
	return (t.clock() - stamp) <= t.Window()
}

// ActiveUsers 返回窗口内的活跃用户。
//
// **用严格大于**（`ts > cutoff`）。与 IsActive 差一个边界点。
func (t *ActiveTracker) ActiveUsers() []string {
	cutoff := t.clock() - t.Window()
	t.mu.Lock()
	defer t.mu.Unlock()

	out := make([]string, 0, len(t.last))
	for userID, stamp := range t.last {
		if stamp > cutoff {
			out = append(out, userID)
		}
	}
	return out
}

// ActiveUsersSorted 返回按最近活跃降序排列的用户。
//
// `limit > 0` 才截断。**降序**：最近活跃的优先被服务，
// 长时间没动的先被预算挤掉。
func (t *ActiveTracker) ActiveUsersSorted(limit int) []string {
	cutoff := t.clock() - t.Window()

	type entry struct {
		userID string
		stamp  float64
	}
	t.mu.Lock()
	entries := make([]entry, 0, len(t.last))
	for userID, stamp := range t.last {
		if stamp > cutoff {
			entries = append(entries, entry{userID: userID, stamp: stamp})
		}
	}
	t.mu.Unlock()

	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].stamp != entries[j].stamp {
			return entries[i].stamp > entries[j].stamp
		}
		// 时间相同时按名字，保证确定性
		return entries[i].userID < entries[j].userID
	})

	out := make([]string, 0, len(entries))
	for _, item := range entries {
		out = append(out, item.userID)
	}
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

// Prune 清理窗口外的用户，返回清理数量。
//
// **用「小于等于 cutoff」删除**，与 ActiveUsers 的「大于」
// 严格互补：既不漏也不重。
func (t *ActiveTracker) Prune() int {
	cutoff := t.clock() - t.Window()
	t.mu.Lock()
	defer t.mu.Unlock()

	stale := make([]string, 0, len(t.last))
	for userID, stamp := range t.last {
		if stamp <= cutoff {
			stale = append(stale, userID)
		}
	}
	for _, userID := range stale {
		delete(t.last, userID)
	}
	return len(stale)
}

// Shared 报告是否跨实例共享。
func (t *ActiveTracker) Shared() bool { return false }

// Size 返回追踪的用户数。
func (t *ActiveTracker) Size() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.last)
}

// MergeRemote 合并外部来源的活跃标记。
//
// 对应 `pull` 里的合并。**只在时间戳更大时更新**：
// 多实例时钟不同步时，用旧值覆盖新值会让一个刚活跃的用户
// 被判成已过期。
func (t *ActiveTracker) MergeRemote(remote map[string]float64) int {
	t.mu.Lock()
	defer t.mu.Unlock()

	updated := 0
	for userID, stamp := range remote {
		if stamp > t.last[userID] {
			t.last[userID] = stamp
			updated++
		}
	}
	return updated
}

// ActiveUsersKey 返回活跃标记的键。
func ActiveUsersKey() string {
	return queue.Rkey("mcp:active_users")
}

// DescribeActiveTracker 返回追踪器的一行描述。
func DescribeActiveTracker(t *ActiveTracker) string {
	if t == nil {
		return "active tracker: none"
	}
	return fmt.Sprintf("active tracker: %d user(s), window=%gs",
		t.Size(), t.Window())
}

// ---------- 审计 ----------

// 插件审计的常量。对应 plugins/audit.py:12-14。
const (
	// PluginAuditEnabled 是审计开关。
	PluginAuditEnabled = true
	// PluginAuditFilename 是审计文件名。
	PluginAuditFilename = "plugin_audit.jsonl"
	// PluginAuditDefaultAction 是默认动作名。
	PluginAuditDefaultAction = "execute"
)

// PluginAuditEntry 是一条审计记录。
type PluginAuditEntry struct {
	Timestamp string
	Plugin    string
	Action    string
	Tenant    string
	User      string
	Session   string
	Success   bool
	// DurationMS 是耗时（0 表示未测量）。
	//
	// **用 0 而不是指针**：耗时 0 毫秒是可能的但无信息量，
	// 与「没测量」在观测上等价。
	DurationMS int
	// HasDuration 表示耗时字段应写入。
	HasDuration bool
	Error       string
	// InputKeys 是输入参数的键名（不记录值）。
	HasInputKeys bool
	InputKeys    []string
}

// BuildPluginAuditEntry 构造一条审计记录。
//
// 对应 `record_plugin` 里的字段组装。**四处条件写入**：
// 耗时、错误、输入键都只在有值时才出现。
//
// 输入只记**键名**而不记值：审计要能回答「调了什么」，
// 但记录参数值等于把用户数据写进日志。
func BuildPluginAuditEntry(plugin, action, tenant, user, session, timestamp string,
	success bool, durationMS int, hasDuration bool, cause error,
	inputKeys []string) PluginAuditEntry {

	if strings.TrimSpace(action) == "" {
		action = PluginAuditDefaultAction
	}

	entry := PluginAuditEntry{
		Timestamp:   timestamp,
		Plugin:      plugin,
		Action:      action,
		Tenant:      tenant,
		User:        user,
		Session:     session,
		Success:     success,
		DurationMS:  durationMS,
		HasDuration: hasDuration,
	}
	if cause != nil {
		entry.Error = cause.Error()
	}
	if inputKeys != nil {
		entry.HasInputKeys = true
		sorted := make([]string, len(inputKeys))
		copy(sorted, inputKeys)
		// **排序**：让同一组键的两次记录可比
		sort.Strings(sorted)
		entry.InputKeys = sorted
	}
	return entry
}

// MarshalPluginAuditEntry 把审计记录序列化成一行 JSON。
func MarshalPluginAuditEntry(entry PluginAuditEntry) (string, error) {
	payload := map[string]any{
		"ts":      entry.Timestamp,
		"plugin":  entry.Plugin,
		"action":  entry.Action,
		"tenant":  entry.Tenant,
		"user":    entry.User,
		"session": entry.Session,
		"success": entry.Success,
	}
	if entry.HasDuration {
		payload["duration_ms"] = entry.DurationMS
	}
	if entry.Error != "" {
		payload["error"] = entry.Error
	}
	if entry.HasInputKeys {
		payload["input_keys"] = entry.InputKeys
	}

	encoded, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

// PluginAuditWriter 追加一行审计。
type PluginAuditWriter func(line string) error

// RecordPluginAudit 写入一条审计。
//
// 对应 `record_plugin`。**审计失败一律吞掉**：
//
//	except Exception:  # 审计失败不影响插件执行结果
//
// 审计是旁路，它失败不该让插件调用失败。所以没有错误返回值。
func RecordPluginAudit(writer PluginAuditWriter, entry PluginAuditEntry) {
	if !PluginAuditEnabled || writer == nil {
		return
	}
	line, err := MarshalPluginAuditEntry(entry)
	if err != nil {
		return
	}
	_ = writer(line + "\n")
}
