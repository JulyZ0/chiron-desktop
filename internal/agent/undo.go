package agent

import (
	"encoding/base64"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
)

// 撤销栈的常量。对应 undo_stack.py:12-16。
const (
	// MaxSnapshots 是每个会话保留的快照数。
	//
	// 20 个：够撤销一轮里的一串文件操作，又不会把 Redis 撑大。
	MaxSnapshots = 20
	// SnapshotTTLSeconds 是快照的存活时间（1 天）。
	//
	// 1 天：撤销是「刚刚那步做错了」的操作，隔天再撤销的诉求很少，
	// 而保留更久会让快照堆积。
	SnapshotTTLSeconds = 24 * 60 * 60
	// MaxSnapshotBytes 是单个快照的大小上限（256 KB）。
	//
	// 256 KB：超过这个大小的文件，快照会让 Redis 内存迅速膨胀。
	// 超限时明确告诉用户「这次写入不可撤销」，而不是悄悄降级。
	MaxSnapshotBytes = 256 * 1024
	// SubagentSessionPrefix 是子代理会话的前缀。
	SubagentSessionPrefix = "sub:"
)

// LineageSessions 解析子代理会话的血缘链。
//
// 对应 lineage_sessions。子代理会话 ID 形如 `sub:parent:run`，
// 它的祖先链是 `[parent, ...parent 的祖先]`。
//
// 递归的原因：子代理还能再派子代理，链条可以任意深。
// 快照要同时推给所有祖先——撤销时不论从哪一层发起都能找到。
func LineageSessions(sessionID string) []string {
	if !strings.HasPrefix(sessionID, SubagentSessionPrefix) {
		return nil
	}

	body := sessionID[len(SubagentSessionPrefix):]
	// rpartition(":")：从右边找最后一个冒号
	index := strings.LastIndex(body, ":")
	if index <= 0 {
		return nil
	}

	parent := body[:index]
	if parent == "" {
		return nil
	}

	return append([]string{parent}, LineageSessions(parent)...)
}

// Snapshot 是一次写入前的文件快照。对应 Snapshot。
type Snapshot struct {
	// Path 是文件的绝对路径。
	Path string
	// Existed 表示写入前文件是否存在。
	//
	// 撤销时据此决定「写回原内容」还是「删除新文件」。
	Existed bool
	// Content 是文本形式的内容（可能因编码问题失真）。
	Content string
	// Tool 是触发写入的工具名。
	Tool string
	// At 是快照时间戳。
	At float64
	// ContentB64 是 base64 形式的内容（优先使用）。
	//
	// 两份内容并存：base64 保证字节精确，text 保证可读
	// （日志里能看出快照了什么）。恢复时优先 base64。
	ContentB64 string
}

// Describe 返回人类可读的快照描述。
//
// 对应 describe。带上大小：用户看到「12 字节」与「250 KB」
// 对这次撤销的期待是不同的。
func (s Snapshot) Describe() string {
	size := len([]byte(s.Content))
	if !s.Existed {
		return fmt.Sprintf("%s 之前的 %s（此前不存在）", s.Tool, s.Path)
	}
	return fmt.Sprintf("%s 之前的 %s（%d 字节）", s.Tool, s.Path, size)
}

// Fingerprint 计算快照的去重指纹。
//
// 对应 _fingerprint。用 `\x1f`（单元分隔符）而不是普通的 `|` 或 `,`：
// 路径与内容里出现分隔符的概率不低，用控制字符几乎不会撞。
func Fingerprint(snapshot Snapshot) string {
	existed := "0"
	if snapshot.Existed {
		existed = "1"
	}
	content := snapshot.ContentB64
	if content == "" {
		content = snapshot.Content
	}
	return strings.Join([]string{
		snapshot.Path,
		fmt.Sprintf("%.6f", snapshot.At),
		snapshot.Tool,
		existed,
		content,
	}, "\x1f")
}

// UndoKey 返回撤销栈的 Redis 键。
func UndoKey(sessionID string) string {
	if sessionID == "" {
		sessionID = "nosession"
	}
	return "undo:" + sessionID
}

// SameTarget 判断快照路径与目标路径是否指向同一个文件。
//
// 对应 _same_target。**相对路径按工作区解析后再比**：
// 快照里存的是绝对路径，而用户可能用相对路径指定目标。
//
// 比不出来时返回 false 而不是 true：宁可多留一条快照，
// 也不能误删别人的文件。
func SameTarget(snapshotPath, target, workspaceRoot string) bool {
	if snapshotPath == target {
		return true
	}

	candidate := target
	if !filepath.IsAbs(candidate) {
		if workspaceRoot == "" {
			return false
		}
		candidate = filepath.Join(workspaceRoot, candidate)
	}

	resolvedSnapshot, err := filepath.Abs(snapshotPath)
	if err != nil {
		return false
	}
	resolvedCandidate, err := filepath.Abs(candidate)
	if err != nil {
		return false
	}

	return filepath.Clean(resolvedSnapshot) == filepath.Clean(resolvedCandidate)
}

// SnapshotBytes 返回快照的真实内容。
//
// 对应 _snapshot_bytes。**base64 优先**：它是字节精确的。
// 文本形式在遇到非 UTF-8 内容时会有替换字符，用它恢复会损坏文件。
func SnapshotBytes(snapshot Snapshot) []byte {
	if snapshot.ContentB64 != "" {
		decoded, err := base64.StdEncoding.DecodeString(snapshot.ContentB64)
		if err == nil {
			return decoded
		}
		slog.Warn("快照 base64 解码失败，退回文本形式", "path", snapshot.Path, "err", err)
	}
	return []byte(snapshot.Content)
}

// 还原结果的三种前缀。
const (
	// RestoreRestored 表示内容已写回。
	RestoreRestored = "restored"
	// RestoreRemoved 表示新文件已删除。
	RestoreRemoved = "removed"
	// RestoreRefused 表示拒绝还原（越界或无法校验）。
	RestoreRefused = "refused"
	// RestoreFailed 表示还原失败。
	RestoreFailed = "failed"
)

// IsRestoreFailure 判断还原结果是否是失败。
//
// 对应 pop_and_restore 里对 "failed" 与 "refused" 前缀的判断。
func IsRestoreFailure(message string) bool {
	return strings.HasPrefix(message, RestoreFailed) || strings.HasPrefix(message, RestoreRefused)
}

// RestoreOutcome 是一次还原的结果。
type RestoreOutcome struct {
	// Message 是给用户看的说明。
	Message string
	// Requeue 表示应该把快照放回栈里。
	//
	// 只有失败/拒绝时才放回：成功了还放回去会让下一次撤销重复同一操作。
	Requeue bool
}

// InterpretRestore 把还原消息转成结果。
//
// 对应 pop_and_restore 里对失败结果的处理。
// 失败时附上「是否已放回」的说明——这决定了用户能不能重试。
func InterpretRestore(message string, requeued bool) RestoreOutcome {
	if !IsRestoreFailure(message) {
		return RestoreOutcome{Message: message, Requeue: false}
	}

	suffix := "（快照已丢失，无法重试）"
	if requeued {
		suffix = "（已放回撤销栈，可重试）"
	}
	return RestoreOutcome{Message: message + suffix, Requeue: true}
}

// VerifyWorkspaceBoundary 校验路径在工作区之内。
//
// 对应 restore 里的边界检查。返回空串表示通过。
//
// **无法校验时也拒绝**：`filepath.Abs` 失败说明路径本身有问题，
// 此时写入的风险大于收益。
func VerifyWorkspaceBoundary(path, workspaceRoot string) string {
	if workspaceRoot == "" {
		return RestoreRefused + ": workspace root is unknown"
	}

	base, err := filepath.Abs(workspaceRoot)
	if err != nil {
		return fmt.Sprintf("%s: cannot resolve workspace boundary (%v)", RestoreRefused, err)
	}

	target, err := filepath.Abs(path)
	if err != nil {
		return fmt.Sprintf("%s: cannot verify workspace boundary (%v)", RestoreRefused, err)
	}

	relative, err := filepath.Rel(base, target)
	if err != nil {
		return fmt.Sprintf("%s: %s is outside the workspace", RestoreRefused, path)
	}
	if relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return fmt.Sprintf("%s: %s is outside the workspace", RestoreRefused, path)
	}
	return ""
}

// RestoreMessage 构造还原结果的说明文字。
//
// 对应 restore() 里的三个 return 分支。
func RestoreMessage(kind, path string, byteCount int) string {
	switch kind {
	case RestoreRestored:
		return fmt.Sprintf("restored %s（%d 字节）", path, byteCount)
	case RestoreRemoved:
		return fmt.Sprintf("removed %s（它是那次写入新建的）", path)
	default:
		return fmt.Sprintf("%s 已不存在（无需处理）", path)
	}
}

// WriteNoFollow 写入文件但拒绝穿过符号链接。
//
// 对应 _write_no_follow。**这是一个安全边界**：
// 如果目标是个指向 `/etc/passwd` 的符号链接，普通的写入会
// 顺着链接改到工作区外面。撤销功能不该成为越权写入的通道。
//
// Go 没有 O_NOFOLLOW 的跨平台封装，改用两步检查：
// 先 Lstat 确认不是链接，再用 O_EXCL 创建。
func WriteNoFollow(path string, data []byte) error {
	info, err := os.Lstat(path)
	if err == nil && info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("agent: 拒绝穿过符号链接写入: %s", path)
	}
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("agent: 检查目标文件: %w", err)
	}

	// 先删再独占创建：O_EXCL 保证了「创建」而不是「顺着已有文件写」
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("agent: 清理旧文件: %w", err)
	}

	handle, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("agent: 创建文件: %w", err)
	}
	defer func() { _ = handle.Close() }()

	if _, err := handle.Write(data); err != nil {
		return fmt.Errorf("agent: 写入文件: %w", err)
	}
	return nil
}

// SnapshotTooLargeMessage 返回「文件太大无法快照」的提示。
//
// 对应 snapshot_before_write 里的超限分支。**明确告诉用户这次
// 写入不可撤销**，而不是悄悄降级——用户以为能撤销却撤不了更糟。
func SnapshotTooLargeMessage(limitBytes int) string {
	if limitBytes <= 0 {
		limitBytes = MaxSnapshotBytes
	}
	return fmt.Sprintf("this write will NOT be undoable: existing file exceeds %dKB snapshot limit",
		limitBytes/1024)
}

// SnapshotUnavailableMessage 返回「快照存储不可用」的提示。
const SnapshotUnavailableMessage = "this write will NOT be undoable (snapshot store unavailable)"
