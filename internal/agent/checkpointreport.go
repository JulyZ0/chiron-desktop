package agent

import (
	"encoding/json"
	limits "github.com/JulyZ0/chiron-desktop/internal/config/limits"
	"strings"
)

// 检查点上报的常量。对应 checkpoint_hooks.py:76。
const (
// IngestUntrackedMax 是上报时未跟踪文件的数量上限。
//
// 5000：一次提交后新增几千个文件是可能的（比如解压了依赖），
// 全量上报会把请求体撑到几十 MB。超出部分截断并计数。
)

// IngestUntrackedMax 由 internal/config/limits 管理（config.toml 与环境变量可覆盖）。
var IngestUntrackedMax = limits.Current.IngestUntrackedMax

// ArtifactDigest 是一个产物的摘要。
type ArtifactDigest struct {
	Name   string
	SHA256 string
	Size   int64
}

// Dict 转成对外字典。
func (d ArtifactDigest) Dict() map[string]any {
	return map[string]any{
		"name":   d.Name,
		"sha256": d.SHA256,
		"size":   d.Size,
	}
}

// ParseArtifactDigests 解析产物摘要列表。
//
// 对应 _parse_ads。**五道过滤**：
//
//  1. 空文本 → 空列表
//  2. 非 JSON → 空列表
//  3. 顶层不是数组 → 空列表
//  4. 条目不是对象 → 跳过
//  5. **缺 name 或 sha256 → 跳过**
//
// 第 5 条是核心：没有摘要的产物条目无法被校验，
// 留着它等于让服务端存一条「无法验证」的记录。
//
// size 缺失时取 0（不是错误）——大小是辅助信息。
func ParseArtifactDigests(raw string) []ArtifactDigest {
	if strings.TrimSpace(raw) == "" {
		return nil
	}

	var parsed any
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return nil
	}

	items, isList := parsed.([]any)
	if !isList {
		return nil
	}

	out := make([]ArtifactDigest, 0, len(items))
	for _, item := range items {
		object, isObject := item.(map[string]any)
		if !isObject {
			continue
		}
		name := stringValue(object["name"])
		sha := stringValue(object["sha256"])
		if name == "" || sha == "" {
			continue
		}
		out = append(out, ArtifactDigest{
			Name:   name,
			SHA256: sha,
			Size:   toInt64Value(object["size"]),
		})
	}
	return out
}

// CheckpointReportInput 是一次检查点上报的输入。
type CheckpointReportInput struct {
	SessionID string
	// Kind 是检查点类型。
	Kind string
	// Succeeded 表示检查点是否成功。
	Succeeded bool
	// CommitSHA 是提交哈希。
	CommitSHA string
	// Untracked 是未跟踪文件。
	Untracked []string
}

// ValidateCheckpointReport 校验上报的前置条件。
//
// 对应 report_checkpoint 开头的三道检查。返回空串表示可以上报。
//
// **第 3 条是关键**：`succeeded && !commit_sha` → 拒绝。
//
// 「成功但没有提交哈希」是矛盾状态。上报出去会让服务端
// 建出一条**无法核对来源**的记录——出了问题也查不到对应
// 哪个提交。宁可不上报，也不要上报一条不可验证的成功记录。
func ValidateCheckpointReport(input CheckpointReportInput) string {
	if input.SessionID == "" {
		return "missing session_id"
	}
	if input.Kind == "" {
		return "missing checkpoint kind"
	}
	if input.Succeeded && input.CommitSHA == "" {
		return "checkpoint reported as succeeded but has no commit sha"
	}
	return ""
}

// TruncateUntracked 截断未跟踪文件列表。
//
// 对应 report_checkpoint 里的截断逻辑。返回 (保留的, 被截掉的条数)。
//
// **截断要明确计数**：只说「截断了」而不给数量，
// 服务端就无法判断这次检查点覆盖了多少文件。
func TruncateUntracked(untracked []string) ([]string, int) {
	if len(untracked) <= IngestUntrackedMax {
		return untracked, 0
	}
	return untracked[:IngestUntrackedMax], len(untracked) - IngestUntrackedMax
}

// CheckpointPayload 是上报载荷。
type CheckpointPayload struct {
	SessionID string
	TurnID    string
	Kind      string
	Succeeded bool
	CommitSHA string
	Untracked []string
	Truncated int
}

// BuildCheckpointPayload 构造上报载荷。
//
// 对应 report_checkpoint 里的载荷构造。
//
// **截断数为 0 时省略该字段**：只有真的截断了才需要说明，
// 恒发的 0 会让服务端难以区分「没截断」与「字段没实现」。
func BuildCheckpointPayload(input CheckpointReportInput, turnID string) CheckpointPayload {
	kept, truncated := TruncateUntracked(input.Untracked)

	payload := CheckpointPayload{
		SessionID: input.SessionID,
		TurnID:    turnID,
		Kind:      input.Kind,
		Succeeded: input.Succeeded,
		CommitSHA: input.CommitSHA,
		Untracked: kept,
		Truncated: truncated,
	}
	if payload.Untracked == nil {
		payload.Untracked = []string{}
	}
	return payload
}

// Dict 转成对外字典。
func (p CheckpointPayload) Dict() map[string]any {
	out := map[string]any{
		"session_id": p.SessionID,
		"kind":       p.Kind,
		"succeeded":  p.Succeeded,
		"untracked":  p.Untracked,
	}
	if p.TurnID != "" {
		out["turn_id"] = p.TurnID
	}
	if p.CommitSHA != "" {
		out["commit_sha"] = p.CommitSHA
	}
	if p.Truncated > 0 {
		out["untracked_truncated"] = p.Truncated
	}
	return out
}

// CheckpointReportTarget 是上报目标。
type CheckpointReportTarget struct {
	BaseURL string
	Token   string
}

// ResolveCheckpointTarget 归一上报目标。
//
// 对应 report_checkpoint 里 base_url / token 的解析回退。
// **没有地址就跳过上报**：宁可不上报，也不要打到错误的地址。
func ResolveCheckpointTarget(baseURL, token, fallbackURL, fallbackToken string) (CheckpointReportTarget, bool) {
	addr := strings.TrimSpace(baseURL)
	tok := token

	if addr == "" || tok == "" {
		if addr == "" {
			addr = strings.TrimSpace(fallbackURL)
		}
		if tok == "" {
			tok = fallbackToken
		}
	}

	if addr == "" {
		return CheckpointReportTarget{}, false
	}
	return CheckpointReportTarget{BaseURL: addr, Token: tok}, true
}

// DescribeCheckpointReport 返回上报的一行描述。
func DescribeCheckpointReport(payload CheckpointPayload) string {
	state := "failed"
	if payload.Succeeded {
		state = "succeeded"
	}
	desc := payload.Kind + " " + state
	if payload.CommitSHA != "" {
		desc += " @" + truncateRunes(payload.CommitSHA, 12)
	}
	if payload.Truncated > 0 {
		desc += " (untracked truncated by " + itoaValue(payload.Truncated) + ")"
	}
	return desc
}
