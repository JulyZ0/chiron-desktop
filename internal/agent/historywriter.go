package agent

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// 历史写入的常量。对应 agent/history_writer.py:13-20。
const (
	// MessageContentMaxChars 是单条消息内容的字符上限。
	//
	// **256 000**：超过这个长度的内容会被截断并附上说明。
	// 不截断的话一条粘贴进来的大日志就能把整段上下文挤爆。
	MessageContentMaxChars = 256_000
	// ArchiveThresholdBytes 是内容归档的字节阈值。
	//
	// **4 MiB**：超过就存成外部引用而不是塞进数据库行。
	ArchiveThresholdBytes = 4 * 1024 * 1024
	// ArchiveInlineChars 是归档后仍内联的字符数。
	ArchiveInlineChars = 64_000
	// DefaultHistoryLimit 是加载历史时的默认条数。
	DefaultHistoryLimit = 500
	// ArchiveRefPrefix 是归档引用的前缀。
	ArchiveRefPrefix = "arc_"
	// ArchiveRefDigestChars 是归档引用里随机部分的字符数。
	ArchiveRefDigestChars = 12
)

// SourceDigestPattern 匹配投影来源摘要的格式。
//
// **64 位小写十六进制**：它是 SHA-256 的十六进制形式。
// 允许大写会让「同一个摘要」有 2^64 种写法，比较就失去意义。
var SourceDigestPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// IsValidSourceDigest 判断一个字符串是否合法的来源摘要。
func IsValidSourceDigest(digest string) bool {
	return SourceDigestPattern.MatchString(digest)
}

// ---------- 内容截断 ----------

// TruncateMessageContent 按字符截断一条消息内容。
//
// 对应 `_truncate`。**按字符而不是字节**（Python 的 `len(str)`
// 是字符数）。中文一个字三字节，按字节截 256 000 只会留下
// 八万多个中文字。
//
// 截断后的尾巴带原始长度：**读者需要知道有多少被丢掉了**，
// 否则他会以为内容本来就这么短。
func TruncateMessageContent(text string, limit int) string {
	if limit <= 0 {
		limit = MessageContentMaxChars
	}

	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + fmt.Sprintf(
		"\n[... truncated at %d chars, original %d]", limit, len(runes))
}

// ---------- SQL 行数 ----------

// ParseHistoryRowCount 从 SQL 命令标签里解析影响行数。
//
// 对应 `_rowcount`。**与 `subagent/suspension.py` 里的 `_rowcount`
// 是同一份逻辑**——源里在两个模块中各写了一遍。跨包无法复用
// 内部函数，所以这里重新实现，行为保持一致：
//
//	`UPDATE 3`   → 3
//	`DELETE 3`   → 3
//	`INSERT 0 3` → **3**（中间那个 0 是 OID，不是行数）
func ParseHistoryRowCount(status string) int {
	parts := strings.Fields(strings.TrimSpace(status))
	if len(parts) == 0 {
		return 0
	}

	switch parts[0] {
	case "UPDATE", "DELETE":
		if len(parts) < 2 {
			return 0
		}
		parsed, err := strconv.Atoi(parts[1])
		if err != nil {
			return 0
		}
		return parsed

	case "INSERT":
		// **`INSERT oid count`：取第三段**
		if len(parts) < 3 {
			return 0
		}
		parsed, err := strconv.Atoi(parts[2])
		if err != nil {
			return 0
		}
		return parsed
	}
	return 0
}

// ---------- 租户归一 ----------

// CoerceTenantID 把一个值规整成合法的租户 ID。
//
// 对应 `_coerce_tenant`。**三步，第一步是陷阱**：
//
//  1. **布尔值优先排掉** —— Python 里 `isinstance(True, int)`
//     为真，不先排 bool 的话 `True` 会被当成租户 1。
//     Go 的 `bool` 与 `int` 没有子类型关系，但外部输入经常是
//     `any`，所以这里要显式区分。
//  2. 整数 → `> 0 ? v : 0`
//  3. 字符串解析 → 同样 `> 0 ? v : 0`
//
// **非法一律 0，不报错**：0 在下游表示「没有租户约束」，
// 而报错会让一次正常的历史加载失败。
func CoerceTenantID(value any) int64 {
	switch typed := value.(type) {
	case bool:
		// **布尔不是租户**
		return 0
	case int:
		if typed > 0 {
			return int64(typed)
		}
		return 0
	case int64:
		if typed > 0 {
			return typed
		}
		return 0
	case float64:
		if typed != typed || typed <= 0 { // NaN 或非正
			return 0
		}
		return int64(typed)
	case string:
		parsed, err := strconv.ParseInt(strings.TrimSpace(typed), 10, 64)
		if err != nil || parsed <= 0 {
			return 0
		}
		return parsed
	default:
		return 0
	}
}

// ---------- fold 行解码 ----------

// HistoryFold 是一条折叠记录。
type HistoryFold struct {
	CoveredFrom int64
	CoveredTo   int64
	Digest      string
	DigestModel string
	BodySuffix  int64
	// Lineage 是谱系（必须是对象或 nil）。
	Lineage map[string]any
}

// Dict 把折叠记录转成映射。
func (f HistoryFold) Dict() map[string]any {
	var lineage any
	if f.Lineage != nil {
		lineage = f.Lineage
	}
	return map[string]any{
		"covered_from": f.CoveredFrom,
		"covered_to":   f.CoveredTo,
		"digest":       f.Digest,
		"digest_model": f.DigestModel,
		"body_suffix":  f.BodySuffix,
		"lineage":      lineage,
	}
}

// HistoryFoldRow 是数据库里的一行折叠记录。
type HistoryFoldRow struct {
	CoveredFrom any
	CoveredTo   any
	Digest      string
	DigestModel string
	BodySuffix  any
	// Lineage 可能是字符串（JSON 文本）或已解析的对象。
	Lineage any
}

// DecodeHistoryFoldRows 把数据库行解码成折叠记录。
//
// 对应 `_decode_fold_rows`。**三处规整**：
//
//  1. `lineage` 是字符串 → 当 JSON 解析；**解析失败当 nil**
//  2. `lineage` 最后**必须是对象**，否则 nil（数组、数字都丢）
//  3. `covered_from` / `covered_to` 强制转整数，`body_suffix` 缺失当 0
//
// 第 2 条的意义：`lineage` 的消费方会按字段名取值。放一个
// 数组进去会让它静默地取到空，而 nil 至少能被判空。
func DecodeHistoryFoldRows(rows []HistoryFoldRow) []HistoryFold {
	if len(rows) == 0 {
		return nil
	}

	out := make([]HistoryFold, 0, len(rows))
	for _, row := range rows {
		out = append(out, HistoryFold{
			CoveredFrom: coerceHistoryInt(row.CoveredFrom),
			CoveredTo:   coerceHistoryInt(row.CoveredTo),
			Digest:      row.Digest,
			DigestModel: row.DigestModel,
			BodySuffix:  coerceHistoryInt(row.BodySuffix),
			Lineage:     decodeHistoryLineage(row.Lineage),
		})
	}
	return out
}

// decodeHistoryLineage 解析谱系字段。
func decodeHistoryLineage(raw any) map[string]any {
	switch typed := raw.(type) {
	case nil:
		return nil
	case map[string]any:
		return typed
	case string:
		if strings.TrimSpace(typed) == "" {
			return nil
		}
		var parsed any
		if err := json.Unmarshal([]byte(typed), &parsed); err != nil {
			return nil
		}
		if object, ok := parsed.(map[string]any); ok {
			return object
		}
		return nil
	default:
		return nil
	}
}

// coerceHistoryInt 把值转成 int64。
func coerceHistoryInt(value any) int64 {
	switch typed := value.(type) {
	case int:
		return int64(typed)
	case int64:
		return typed
	case float64:
		if typed != typed { // NaN
			return 0
		}
		return int64(typed)
	case string:
		parsed, err := strconv.ParseInt(strings.TrimSpace(typed), 10, 64)
		if err != nil {
			return 0
		}
		return parsed
	case nil:
		return 0
	default:
		return 0
	}
}

// ---------- tool_calls 归一 ----------

// HistoryToolCall 是一条归一后的工具调用。
type HistoryToolCall struct {
	ID        string
	Name      string
	Arguments string
}

// Dict 把工具调用转成映射。
func (c HistoryToolCall) Dict() map[string]any {
	return map[string]any{
		"id":        c.ID,
		"name":      c.Name,
		"arguments": c.Arguments,
	}
}

// NormalizeStoredToolCalls 归一数据库里存的工具调用。
//
// 对应 `_normalize_stored_tool_calls`。**三处分支**：
//
//  1. **字符串**（非空）→ 当成 id，名字与参数留空
//     （旧格式只存了 id，名字要后续从 `tool_calls` 表回填）
//  2. 对象**没有 id → 跳过**：没有 id 的调用无法与结果配对，
//     留着只会让下游在配对时困惑
//  3. 对象里有 `function` 子对象 → 取它的 name/arguments；
//     否则取顶层的 name/arguments（两种历史格式都支持）
func NormalizeStoredToolCalls(calls []any) []HistoryToolCall {
	if len(calls) == 0 {
		return nil
	}

	out := make([]HistoryToolCall, 0, len(calls))
	for _, item := range calls {
		switch typed := item.(type) {
		case string:
			if typed == "" {
				continue
			}
			out = append(out, HistoryToolCall{ID: typed})

		case map[string]any:
			id, _ := typed["id"].(string)
			if id == "" {
				// **无 id 的调用跳过**
				continue
			}
			if function, ok := typed["function"].(map[string]any); ok {
				name, _ := function["name"].(string)
				arguments, _ := function["arguments"].(string)
				out = append(out, HistoryToolCall{
					ID: id, Name: name, Arguments: arguments,
				})
				continue
			}
			name, _ := typed["name"].(string)
			arguments, _ := typed["arguments"].(string)
			out = append(out, HistoryToolCall{ID: id, Name: name, Arguments: arguments})
		}
	}
	return out
}

// ---------- 消息行解码 ----------

// HistoryMessageRow 是数据库里的一行消息。
type HistoryMessageRow struct {
	Role       string
	Content    string
	ToolCalls  string
	TurnID     string
	ToolCallID string
	ID         string
	// HasSeq 表示 seq 有效。
	//
	// **不能用「seq != 0」判断**：0 是合法序号。
	HasSeq bool
	Seq    int64
}

// HistoryMessage 是一条解码后的消息。
type HistoryMessage struct {
	Role       string
	Content    string
	ID         string
	HasSeq     bool
	Seq        int64
	ToolCalls  []HistoryToolCall
	TurnID     string
	ToolCallID string
}

// Dict 把消息转成映射。
//
// **只写存在的字段**：`id` / `seq` / `turn_id` / `tool_call_id` /
// `tool_calls` 都可能缺失。写空串会让下游把它当成「存在但为空」，
// 而这两种状态在消息重建时含义不同。
func (m HistoryMessage) Dict() map[string]any {
	out := map[string]any{
		"role":    m.Role,
		"content": m.Content,
	}
	if m.ID != "" {
		out["id"] = m.ID
	}
	if m.HasSeq {
		out["seq"] = m.Seq
	}
	if len(m.ToolCalls) > 0 {
		calls := make([]any, 0, len(m.ToolCalls))
		for _, call := range m.ToolCalls {
			calls = append(calls, call.Dict())
		}
		out["tool_calls"] = calls
	}
	if m.TurnID != "" {
		out["turn_id"] = m.TurnID
	}
	if m.ToolCallID != "" {
		out["tool_call_id"] = m.ToolCallID
	}
	return out
}

// DecodeHistoryMessageRows 把消息行解码成消息。
//
// 对应 `_decode_message_rows`。**关键的 `reversed`**：
//
//	SQL 用的是 `ORDER BY seq DESC LIMIT n` —— 取最近 n 条。
//	不反转的话消息是倒序的，模型看到的是「先结果后问题」。
//
// **`seq is not None` 而不是真值判断**：序号 0 是合法的，
// 用真值判断会把它丢掉，然后那条消息在排序里会跑到别处。
func DecodeHistoryMessageRows(rows []HistoryMessageRow) []HistoryMessage {
	if len(rows) == 0 {
		return nil
	}

	out := make([]HistoryMessage, 0, len(rows))
	// **倒序遍历**
	for index := len(rows) - 1; index >= 0; index-- {
		row := rows[index]

		message := HistoryMessage{
			Role:       row.Role,
			Content:    row.Content,
			ID:         row.ID,
			HasSeq:     row.HasSeq,
			Seq:        row.Seq,
			TurnID:     row.TurnID,
			ToolCallID: row.ToolCallID,
		}

		if strings.TrimSpace(row.ToolCalls) != "" {
			var parsed any
			if err := json.Unmarshal([]byte(row.ToolCalls), &parsed); err == nil {
				if list, ok := parsed.([]any); ok && len(list) > 0 {
					if normalized := NormalizeStoredToolCalls(list); len(normalized) > 0 {
						message.ToolCalls = normalized
					}
				}
			}
		}
		out = append(out, message)
	}
	return out
}

// BackfillToolCallNames 用元数据回填空的工具名与参数。
//
// 对应 `_backfill_tool_call_names`。**只填空值**：
//
//	消息里已有的名字是**写入时记录的真值**，而元数据表里的可能
//	是后来补录的或更新的。用元数据覆盖已有名字会让历史记录在
//	不同时刻读出来不一样。
func BackfillToolCallNames(messages []HistoryMessage,
	meta map[string]HistoryToolCall) int {

	if len(messages) == 0 || len(meta) == 0 {
		return 0
	}

	filled := 0
	for messageIndex := range messages {
		for callIndex := range messages[messageIndex].ToolCalls {
			call := &messages[messageIndex].ToolCalls[callIndex]
			known, exists := meta[call.ID]
			if !exists {
				continue
			}
			if call.Name == "" {
				call.Name = known.Name
				filled++
			}
			if call.Arguments == "" {
				call.Arguments = known.Arguments
				filled++
			}
		}
	}
	return filled
}

// CollectToolCallIDs 收集所有消息里的工具调用 id。
//
// 对应 `_backfill_tool_call_names` 开头那段 id 列表构造。
// **去重**：同一个 id 可能在多条消息里出现（尤其是重试场景），
// 而 SQL 的 `= ANY(...)` 不需要重复项。
func CollectToolCallIDs(messages []HistoryMessage) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0, 8)
	for _, message := range messages {
		for _, call := range message.ToolCalls {
			if call.ID == "" {
				continue
			}
			if _, exists := seen[call.ID]; exists {
				continue
			}
			seen[call.ID] = struct{}{}
			out = append(out, call.ID)
		}
	}
	return out
}

// ToolCallsJSON 把工具调用序列化成 JSON 文本。
//
// 对应 `_tool_calls_json`。**无调用 → 空串**（表示「不写这一列」）；
// 序列化失败也返回空串而不是让持久化整体失败。
func ToolCallsJSON(calls []HistoryToolCall) string {
	if len(calls) == 0 {
		return ""
	}
	list := make([]any, 0, len(calls))
	for _, call := range calls {
		list = append(list, call.Dict())
	}
	encoded, err := json.Marshal(list)
	if err != nil {
		return ""
	}
	return string(encoded)
}

// ---------- 归档引用 ----------

// BuildArchiveRef 构造一个归档引用。
//
// 对应 `_archive_result` 里的 `f"arc_{uuid.uuid4().hex[:12]}"`。
// **12 位十六进制**足够在这个会话的归档里避免碰撞，而短到能
// 塞进 JSON 而不显著增加体积。
func BuildArchiveRef(random func() [16]byte) string {
	if random == nil {
		return ArchiveRefPrefix + strings.Repeat("0", ArchiveRefDigestChars)
	}
	raw := random()

	const hexDigits = "0123456789abcdef"
	encoded := make([]byte, 0, 32)
	for _, value := range raw {
		encoded = append(encoded, hexDigits[value>>4], hexDigits[value&0x0f])
	}
	return ArchiveRefPrefix + string(encoded[:ArchiveRefDigestChars])
}

// ArchivePath 返回一个归档引用的存储路径。
func ArchivePath(ref string) string {
	return "archives/" + ref + ".txt"
}

// ShouldArchiveContent 判断内容是否该归档。
func ShouldArchiveContent(content string) bool {
	return len([]byte(content)) >= ArchiveThresholdBytes
}

// ---------- 门控 ----------

// ShouldPersistHistory 判断是否该持久化一次写入。
//
// 对应 `persist_messages` 的门控。**四道**：
//
//  1. session_id 非空
//  2. 租户 > 0
//  3. messages 非空
//  4. **不在 no-retention 模式**
//
// 第 4 道是隐私要求：用户选了「不留存」之后，写入路径必须
// 直接返回，而不是「写进去但标记为不查」。
func ShouldPersistHistory(sessionID string, tenantID int64, messageCount int,
	noRetention bool) bool {

	if strings.TrimSpace(sessionID) == "" {
		return false
	}
	if tenantID <= 0 {
		return false
	}
	if messageCount <= 0 {
		return false
	}
	if noRetention {
		return false
	}
	return true
}

// SelectPersistableMessages 挑出要持久化的消息。
//
// 对应 `persist_messages` 里的 `selected` 过滤。**跳过 system**：
// 系统提示是每轮重新构造的派生内容，把它存进历史会让下一次
// 加载时出现两份系统提示。
//
// roles 非空时只保留其中的角色。
func SelectPersistableMessages(messages []HistoryMessage, roles map[string]struct{}) []HistoryMessage {
	out := make([]HistoryMessage, 0, len(messages))
	for _, message := range messages {
		if message.Role == "system" {
			continue
		}
		if len(roles) > 0 {
			if _, allowed := roles[message.Role]; !allowed {
				continue
			}
		}
		out = append(out, message)
	}
	return out
}

// ---------- 投影声明 ----------

// ProjectionClaim 是一次折叠投影的占用声明。
type ProjectionClaim struct {
	ClaimID         string
	SessionID       string
	TenantID        int64
	SourceDigest    string
	MessageRevision int64
	Folds           []HistoryFold
}

// ShouldClaimProjection 判断能否占用一次投影。
//
// 对应 `claim_fold_projection` 的门控。**五道**：
//
//  1. session_id 非空
//  2. 租户 > 0
//  3. messages 非空
//  4. **期望摘要格式合法**（64 位小写十六进制）
//  5. **实际摘要 == 期望摘要**（乐观并发：源没变才能投影）
//
// 第 4 道先于第 5 道：摘要格式非法时比较没有意义，直接说
// 「格式不对」比说「不匹配」更有帮助。
func ShouldClaimProjection(sessionID string, tenantID int64, messageCount int,
	expectedDigest, actualDigest string) bool {

	if strings.TrimSpace(sessionID) == "" {
		return false
	}
	if tenantID <= 0 {
		return false
	}
	if messageCount <= 0 {
		return false
	}
	if !IsValidSourceDigest(expectedDigest) {
		return false
	}
	return expectedDigest == actualDigest
}

// DescribeProjectionClaim 返回投影声明的一行描述。
func DescribeProjectionClaim(claim ProjectionClaim) string {
	digest := claim.SourceDigest
	if len(digest) > 12 {
		digest = digest[:12]
	} else if digest == "" {
		digest = "-"
	}
	return fmt.Sprintf("projection claim: session=%s rev=%d digest=%s folds=%d",
		claim.SessionID, claim.MessageRevision, digest, len(claim.Folds))
}

// DescribeHistoryLoad 返回历史加载结果的一行描述。
func DescribeHistoryLoad(messages []HistoryMessage, folds []HistoryFold) string {
	toolCalls := 0
	for _, message := range messages {
		toolCalls += len(message.ToolCalls)
	}
	return fmt.Sprintf("history: %d message(s), %d tool call(s), %d fold(s)",
		len(messages), toolCalls, len(folds))
}
