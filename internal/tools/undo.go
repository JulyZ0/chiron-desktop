package tools

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/redis/go-redis/v9"
)

// 写类工具的撤销快照（P7-2）。
//
// 对应 Python `app/agent/undo_stack.py` 的 `snapshot_before_write`：
//
//	文件不存在 → 记一条 existed=false（撤销时删掉新文件即可）
//	文件存在且 ≤256 KiB → 存 base64 内容
//	文件超过 256 KiB → 不存，返回「这次写入不可撤销」的告警文案
//	每个会话最多 20 条快照（LPUSH + LTRIM，新覆盖旧）
//
// 存储用 Redis（与 Python 一致，键前缀 `undo:<session>`），
// 因为本地栈现在内置了 Redis——快照随进程重启消失，这也正是想要的语义：
// 撤销是「本会话内」的能力，不是跨重启的备份。
const (
	// MaxUndoSnapshots 是每会话保留的快照条数。
	MaxUndoSnapshots = 20
	// MaxUndoSnapshotBytes 是单条快照的内容上限。
	MaxUndoSnapshotBytes = 256 * 1024
	// UndoKeyPrefix 是 Redis 键前缀。
	UndoKeyPrefix = "undo:"
)

// UndoSnapshot 是一条快照。
type UndoSnapshot struct {
	Path       string  `json:"path"`
	Existed    bool    `json:"existed"`
	ContentB64 string  `json:"content_b64,omitempty"`
	Tool       string  `json:"tool"`
	At         float64 `json:"at"`
}

// Describe 是快照的人类可读描述（对应 Python 的 Snapshot.describe）。
func (s UndoSnapshot) Describe() string {
	if !s.Existed {
		return fmt.Sprintf("%s 前的 %s（此前不存在）", s.Tool, s.Path)
	}
	size := len(s.ContentB64) * 3 / 4
	return fmt.Sprintf("%s 前的 %s（约 %d 字节）", s.Tool, s.Path, size)
}

// UndoStore 是快照存储的抽象。
//
// 抽出接口是为了让「上限判定 / 告警文案 / existed 语义」能在没有 Redis 的
// 环境里被测到——这些才是容易写错的部分，Redis 只是搬运。
type UndoStore interface {
	Push(ctx context.Context, sessionID string, snapshot UndoSnapshot) error
	List(ctx context.Context, sessionID string) ([]UndoSnapshot, error)
}

// RedisUndoStore 把快照存进 Redis 列表。
type RedisUndoStore struct {
	Client *redis.Client
}

func undoKey(sessionID string) string {
	if sessionID == "" {
		sessionID = "nosession"
	}
	return UndoKeyPrefix + sessionID
}

// Push 压入一条快照并裁剪到上限。
func (s *RedisUndoStore) Push(ctx context.Context, sessionID string, snapshot UndoSnapshot) error {
	if s == nil || s.Client == nil {
		return errors.New("snapshot store unavailable")
	}
	payload, err := json.Marshal(snapshot)
	if err != nil {
		return err
	}
	key := undoKey(sessionID)
	pipe := s.Client.TxPipeline()
	pipe.LPush(ctx, key, payload)
	pipe.LTrim(ctx, key, 0, MaxUndoSnapshots-1)
	_, err = pipe.Exec(ctx)
	return err
}

// List 读出会话内的快照（新到旧）。
func (s *RedisUndoStore) List(ctx context.Context, sessionID string) ([]UndoSnapshot, error) {
	if s == nil || s.Client == nil {
		return nil, errors.New("snapshot store unavailable")
	}
	raw, err := s.Client.LRange(ctx, undoKey(sessionID), 0, MaxUndoSnapshots-1).Result()
	if err != nil {
		return nil, err
	}
	out := make([]UndoSnapshot, 0, len(raw))
	for _, item := range raw {
		var snapshot UndoSnapshot
		if err := json.Unmarshal([]byte(item), &snapshot); err != nil {
			continue
		}
		out = append(out, snapshot)
	}
	return out, nil
}

// UndoStack 负责「写之前拍快照」。
type UndoStack struct {
	Store UndoStore
	// Now 可注入，便于测试；为空用 time.Now。
	Now func() time.Time
}

// SnapshotBeforeWrite 在写入前拍快照。
//
// 返回值是**告警文案**（写进结果里的 `undo_warning`）：空串表示快照成功，
// 非空表示「这次写入不可撤销」，但**不阻断写入**——与 Python 一致，
// 快照失败不该让用户改不了文件。
func (u *UndoStack) SnapshotBeforeWrite(ctx context.Context, sessionID, target, tool string) string {
	if u == nil || u.Store == nil {
		return "this write will NOT be undoable (snapshot store unavailable)"
	}
	now := time.Now
	if u.Now != nil {
		now = u.Now
	}

	info, err := os.Stat(target)
	if err != nil {
		if !os.IsNotExist(err) {
			return fmt.Sprintf("this write will NOT be undoable (%v)", err)
		}
		if pushErr := u.Store.Push(ctx, sessionID, UndoSnapshot{
			Path: target, Existed: false, Tool: tool, At: float64(now().UnixNano()) / 1e9,
		}); pushErr != nil {
			return "this write will NOT be undoable (snapshot store unavailable)"
		}
		return ""
	}
	if info.Size() > MaxUndoSnapshotBytes {
		return fmt.Sprintf("this write will NOT be undoable: existing file exceeds %dKB snapshot limit",
			MaxUndoSnapshotBytes/1024)
	}
	raw, readErr := os.ReadFile(target)
	if readErr != nil {
		return fmt.Sprintf("this write will NOT be undoable (%v)", readErr)
	}
	snapshot := UndoSnapshot{
		Path:       target,
		Existed:    true,
		ContentB64: base64.StdEncoding.EncodeToString(raw),
		Tool:       tool,
		At:         float64(now().UnixNano()) / 1e9,
	}
	if pushErr := u.Store.Push(ctx, sessionID, snapshot); pushErr != nil {
		return "this write will NOT be undoable (snapshot store unavailable)"
	}
	return ""
}
