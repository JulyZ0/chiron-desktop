package plugins

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// MCP 连接池的常量。对应 plugins/pool.py。
const (
	// MCPPoolPollIntervalSeconds 是巡检周期。
	MCPPoolPollIntervalSeconds = 25
	// MCPPoolFingerprintDigestChars 是日志标签里摘要的长度。
	MCPPoolFingerprintDigestChars = 8
	// MCPPoolUnlimited 表示「不限」。
	//
	// **0 表示不限**，不是「一个都不给」。把 0 当上限会让
	// 默认配置直接把所有连接拒掉。
	MCPPoolUnlimited = 0
	// MCPPoolDefaultTransport 是默认传输方式。
	MCPPoolDefaultTransport = "stdio"
	// MCPPoolToolTimeoutSeconds 是工具调用的超时。
	MCPPoolToolTimeoutSeconds = 30.0
	// MCPPoolInstancePrefix 是自造实例名的前缀。
	MCPPoolInstancePrefix = "mcp-"
	// MCPPoolInstanceSuffixChars 是自造实例名的随机后缀长度。
	MCPPoolInstanceSuffixChars = 8
)

// MCPPoolProxySigPrefix 是代理签名的前缀。
const MCPPoolProxySigPrefix = "proxy:"

// ServerFingerprintInput 是参与连接指纹的服务器字段。
//
// **五个字段全部参与**：传输方式、命令、参数、环境、URL。
// 少算任何一个，两台配置不同的服务器就会共用连接——
// 那意味着用 A 的凭据跑 B 的命令。
type ServerFingerprintInput struct {
	Transport string
	Command   string
	Args      []string
	Env       map[string]string
	URL       string
}

// NormalizeServerFingerprint 归一指纹输入。
//
// 对应 `_fingerprint` 里的 `getattr(..., default) or default`：
// 空串与缺失都归成默认值。**空的 transport 归成 stdio**——
// 否则「省略 transport」与「显式 stdio」会产生两个不同的指纹，
// 同一个服务器被连两次。
func NormalizeServerFingerprint(input ServerFingerprintInput) ServerFingerprintInput {
	if strings.TrimSpace(input.Transport) == "" {
		input.Transport = MCPPoolDefaultTransport
	}
	if input.Args == nil {
		input.Args = []string{}
	}
	if input.Env == nil {
		input.Env = map[string]string{}
	}
	return input
}

// MCPPoolFingerprint 计算服务器的连接指纹。
//
// 对应 `_fingerprint`。**JSON + 键排序**保证输出与字段
// 声明顺序无关；同一份配置在任何平台上都得到同一个指纹。
//
// 指纹是连接共享的键：它相等就意味着「可以共用一条连接」。
func MCPPoolFingerprint(input ServerFingerprintInput) string {
	normalized := NormalizeServerFingerprint(input)

	// 用有序编码而不是 map：encoding/json 对 map 的键会排序，
	// 但显式构造结构体更清楚哪些字段参与。
	payload := struct {
		Transport string            `json:"transport"`
		Command   string            `json:"command"`
		Args      []string          `json:"args"`
		Env       map[string]string `json:"env"`
		URL       string            `json:"url"`
	}{
		Transport: normalized.Transport,
		Command:   normalized.Command,
		Args:      normalized.Args,
		Env:       normalized.Env,
		URL:       normalized.URL,
	}

	encoded, err := json.Marshal(payload)
	if err != nil {
		// **序列化失败不该让连接共享失效**：退化成
		// 「每个服务器一个独立指纹」，那是最安全的失败方向。
		return fmt.Sprintf("unfingerprintable:%s:%s",
			normalized.Command, strings.Join(normalized.Args, "\x00"))
	}
	return string(encoded)
}

// MCPPoolFingerprintDigest 计算指纹的短摘要。
func MCPPoolFingerprintDigest(fingerprint string) string {
	sum := sha256.Sum256([]byte(fingerprint))
	encoded := hex.EncodeToString(sum[:])
	if len(encoded) <= MCPPoolFingerprintDigestChars {
		return encoded
	}
	return encoded[:MCPPoolFingerprintDigestChars]
}

// MCPPoolLogLabel 构造日志标签。
//
// 对应 `_log_label`。**`名称#摘要`**：同名但配置不同的服务器
// 在日志里能区分开。没有摘要的话，两条「mcp connect X failed」
// 无法判断是哪一份配置。
func MCPPoolLogLabel(name string, input ServerFingerprintInput) string {
	digest := MCPPoolFingerprintDigest(MCPPoolFingerprint(input))
	if strings.TrimSpace(name) == "" {
		name = "mcp"
	}
	return name + "#" + digest
}

// ResolveInstanceID 解析本实例名。
//
// 对应 `_self_instance_id`。**三级回退**：
//
//	显式 instance_id → pod_name → 自造的 `mcp-<8 hex>`
//
// 自造名带随机后缀：多副本部署里如果两个副本都拿到同一个
// 默认名，归属租约就会互相覆盖。
func ResolveInstanceID(instanceID, podName, randomSuffix string) string {
	if trimmed := strings.TrimSpace(instanceID); trimmed != "" {
		return trimmed
	}
	if trimmed := strings.TrimSpace(podName); trimmed != "" {
		return trimmed
	}
	suffix := randomSuffix
	if len(suffix) > MCPPoolInstanceSuffixChars {
		suffix = suffix[:MCPPoolInstanceSuffixChars]
	}
	if suffix == "" {
		suffix = "unknown0"
	}
	return MCPPoolInstancePrefix + suffix
}

// ---------- 预算判定 ----------

// PoolConnectionBudgetReached 判断连接预算是否已满。
//
// **`max <= 0` 表示不限**。把 0 当上限会让默认配置
// 直接把所有连接拒掉。
func PoolConnectionBudgetReached(current, max int) bool {
	if max <= MCPPoolUnlimited {
		return false
	}
	return current >= max
}

// PoolSkippedUsers 返回被预算挤掉的人数。
//
// 对应 `len(active_users()) - len(active_list)`。**用总数减
// 实际服务数**，而不是另算一遍——两个数来自同一处才不会不一致。
func PoolSkippedUsers(totalActive, served int) int {
	skipped := totalActive - served
	if skipped < 0 {
		return 0
	}
	return skipped
}

// PoolShouldUseBroker 判断某个服务器是否应走 broker 代理。
//
// 对应 `if not server_def.read_only: 走 broker`。
//
// **非只读的服务器不建本地连接**：危险操作的凭据不该落到
// 引擎进程里，交给 broker 侧执行。只有只读检索才直连。
func PoolShouldUseBroker(readOnly bool) bool {
	return !readOnly
}

// ---------- 内置遮蔽 ----------

// PoolServerRef 是一个待连接的服务器（只取名字用于遮蔽判定）。
type PoolServerRef struct {
	Name     string
	ReadOnly bool
}

// FilterShadowedServers 剔除与内置插件同名的服务器。
//
// 对应 `_shadowed` 那段。**以内置为准**：
//
// 用户配置里与内置插件同名的条目被静默丢弃。
// 这是刻意的——内置插件是引擎自带的受信任实现，
// 让用户配置覆盖它等于开放了一个绕过点。
//
// 返回 (保留的, 被遮蔽的数量)。
func FilterShadowedServers(servers []PoolServerRef, builtinNames []string) ([]PoolServerRef, int) {
	if len(builtinNames) == 0 {
		return servers, 0
	}

	shadowed := make(map[string]struct{}, len(builtinNames))
	for _, name := range builtinNames {
		shadowed[name] = struct{}{}
	}

	kept := make([]PoolServerRef, 0, len(servers))
	removed := 0
	for _, server := range servers {
		if _, isShadowed := shadowed[server.Name]; isShadowed {
			removed++
			continue
		}
		kept = append(kept, server)
	}
	return kept, removed
}

// ---------- 归属租约的巡检决策 ----------

// PoolLeaseAcquire 是「尝试接管」的注入点。
type PoolLeaseAcquire func(userID string) bool

// PoolLeaseRenew 是「尝试续期」的注入点。
//
// **返回指针**：nil 表示出错（当作仍持有）。
type PoolLeaseRenew func(userID string) *bool

// PoolLeaseRelease 是「释放」的注入点。
type PoolLeaseRelease func(userID string)

// PoolLeaseOutcome 是一次巡检的归属结果。
type PoolLeaseOutcome struct {
	// Owned 是本次仍然拥有的用户。
	Owned []string
	// Dropped 是本次失去的用户。
	Dropped []string
}

// ReconcileOwnerLeases 计算一次巡检后的归属集合。
//
// 对应 `reconcile` 里那段租约循环。**三步，顺序有意义**：
//
//  1. 对每个活跃用户 `acquire`，成功就纳入 owned
//  2. 对**上一轮拥有但这一轮没拿到**的用户 `renew`
//  3. **只有 `renew` 明确返回 false 才视为失去**；
//     返回 nil（Redis 出错）时**保留**
//
// 第 3 步是整个逻辑的核心：续期出错时保留所有权，否则
// 一次网络抖动就会让所有实例同时放弃，然后同时抢回。
//
// 保住所有权的用户在 `Owned` 里，失去的在 `Dropped` 里
// （按名字排序，让日志稳定）。
func ReconcileOwnerLeases(activeUsers []string, previousOwned []string,
	acquire PoolLeaseAcquire, renew PoolLeaseRenew, release PoolLeaseRelease) PoolLeaseOutcome {

	owned := make(map[string]struct{}, len(activeUsers))

	// 1. 尝试接管
	for _, userID := range activeUsers {
		if acquire != nil && acquire(userID) {
			owned[userID] = struct{}{}
		}
	}

	// 2. 对上一轮拥有的用户续期
	for _, userID := range previousOwned {
		if _, alreadyOwned := owned[userID]; alreadyOwned {
			continue
		}
		var state *bool
		if renew != nil {
			state = renew(userID)
		}
		// 3. **只有明确的 false 才算失去**
		if state != nil && !*state {
			if release != nil {
				release(userID)
			}
			continue
		}
		// nil（出错）或 true → 保留
		owned[userID] = struct{}{}
	}

	out := PoolLeaseOutcome{
		Owned:   make([]string, 0, len(owned)),
		Dropped: make([]string, 0, 4),
	}
	for userID := range owned {
		out.Owned = append(out.Owned, userID)
	}
	sort.Strings(out.Owned)

	previous := make(map[string]struct{}, len(previousOwned))
	for _, userID := range previousOwned {
		previous[userID] = struct{}{}
	}
	for userID := range previous {
		if _, stillOwned := owned[userID]; !stillOwned {
			out.Dropped = append(out.Dropped, userID)
		}
	}
	sort.Strings(out.Dropped)

	return out
}

// ---------- 签名 ----------

// PoolProxySignature 构造代理签名。
//
// 对应 `sig = f"proxy:{owner}"`。**签名只含 owner**：
// 归属变了就重载代理工具，归属没变就复用。
func PoolProxySignature(owner string) string {
	return MCPPoolProxySigPrefix + owner
}

// PoolSignatureUnchanged 判断签名是否未变。
func PoolSignatureUnchanged(previousSigs map[string]string, userID, signature string) bool {
	previous, exists := previousSigs[userID]
	return exists && previous == signature
}

// ---------- 工具引用计数 ----------

// ToolReleaseOutcome 是一个工具在某个用户释放后的状态。
type ToolReleaseOutcome struct {
	// RemainingOwners 是仍然持有该工具的用户数。
	RemainingOwners int
	// Unregister 表示应注销这个工具。
	Unregister bool
}

// DecideToolRelease 决定释放一个用户后是否注销工具。
//
// 对应 `_release_user_locked` 里的引用计数。**最后一个持有者
// 释放才注销**：多个用户共享同名工具时，先释放的那个不该
// 把工具从注册表里抽走——那会让仍在使用的用户突然少一个工具。
func DecideToolRelease(owners []string, releasingUser string) ToolReleaseOutcome {
	remaining := make([]string, 0, len(owners))
	for _, owner := range owners {
		if owner == releasingUser {
			continue
		}
		remaining = append(remaining, owner)
	}
	return ToolReleaseOutcome{
		RemainingOwners: len(remaining),
		Unregister:      len(remaining) == 0,
	}
}

// ---------- 错误消息 ----------

// PoolToolTimeoutMessage 构造工具超时的错误。
func PoolToolTimeoutMessage(toolName string) string {
	return fmt.Sprintf("MCP tool %s timed out after %.0fs",
		toolName, MCPPoolToolTimeoutSeconds)
}

// PoolToolFailureMessage 构造工具失败的错误。
func PoolToolFailureMessage(toolName string, cause error) string {
	if cause == nil {
		return fmt.Sprintf("MCP tool %s failed", toolName)
	}
	return fmt.Sprintf("MCP tool %s failed: %v", toolName, cause)
}

// PoolOwnerUnavailableMessage 构造归属失效的错误。
//
// **要提示「稍后重试」**：归属过期是可自愈的，
// 让调用方知道这不是永久失败。
func PoolOwnerUnavailableMessage(userID string) string {
	return fmt.Sprintf(
		"MCP owner unavailable for user %s (lease expired); retry shortly", userID)
}

// PoolLeaseDisabledMessage 是租约未启用的错误。
const PoolLeaseDisabledMessage = "MCP owner lease is not enabled"

// PoolBridgeDisabledMessage 是桥接未启用的错误。
const PoolBridgeDisabledMessage = "MCP bridge is not enabled"

// ---------- 状态 ----------

// PoolStatus 是连接池的状态快照。
//
// 对应 `status()`。**八个字段**：运维据此判断是不是
// 撞到预算、租约是否生效、有多少用户被服务。
type PoolStatus struct {
	ActiveUsers               int
	ActiveMarksShared         bool
	SharedConnections         int
	UserLoaded                int
	MaxUsersPerInstance       int
	MaxConnectionsPerInstance int
	OwnerLeaseEnabled         bool
	OwnedUsers                int
}

// DescribePoolStatus 返回状态的一行描述。
func DescribePoolStatus(status PoolStatus) string {
	shared := "private"
	if status.ActiveMarksShared {
		shared = "shared"
	}
	lease := "off"
	if status.OwnerLeaseEnabled {
		lease = fmt.Sprintf("on(%d owned)", status.OwnedUsers)
	}
	return fmt.Sprintf(
		"mcp pool: %d active user(s) [%s], %d/%d connection(s), %d user loaded, "+
			"max %d user/instance, lease %s",
		status.ActiveUsers, shared, status.SharedConnections,
		status.MaxConnectionsPerInstance, status.UserLoaded,
		status.MaxUsersPerInstance, lease)
}

// PoolBudgetWarning 返回预算耗尽的告警句（空表示无需告警）。
func PoolBudgetWarning(maxUsers, served, skipped int) string {
	if skipped <= 0 {
		return ""
	}
	return fmt.Sprintf(
		"mcp pool user budget reached (%d): serving %d most-recent users, skipped %d",
		maxUsers, served, skipped)
}

// PoolConnectionWarning 返回连接预算耗尽的告警句。
func PoolConnectionWarning(maxConnections int, serverName, userID string) string {
	return fmt.Sprintf(
		"mcp connection budget reached (%d), skip server %s for user %s",
		maxConnections, serverName, userID)
}
