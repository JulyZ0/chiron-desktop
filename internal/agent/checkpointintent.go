package agent

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// 还原意图（restore intent）的落盘记录。
//
// 对应 Python `git_checkpoint.RestoreIntent` + `begin/finish/pending`：
//
//	还原开始前写 `<state_dir>/restore-intent/pending.json`
//	还原结束后删掉
//
// **为什么需要这个文件**：还原是"删文件 + 覆盖文件"的操作，进程如果在中途
// 被杀（用户关窗口、断电），下次启动时没人知道目录处于半还原状态。这个文件
// 就是"上次还原没走完"的证据，恢复逻辑据此提示用户或触发补偿。
//
// 写入必须是**原子的**（临时文件 + fsync + rename）：写到一半断电留下半个 JSON
// 等于没有记录，而且会让恢复逻辑解析失败。
const (
	// RestoreIntentDir 是意图目录名。
	RestoreIntentDir = "restore-intent"
	// RestoreIntentFilename 是意图文件名。
	RestoreIntentFilename = "pending.json"
	// RestoreIntentSchema 是文件格式版本。
	RestoreIntentSchema = 1
)

// RestoreIntent 是一次还原的意图。
type RestoreIntent struct {
	CheckpointID string  `json:"checkpoint_id"`
	StartedHead  string  `json:"started_head"`
	StartedAt    float64 `json:"started_at"`
	CreatedAt    string  `json:"created_at"`
	Root         string  `json:"root"`
	TargetTree   string  `json:"target_tree"`
	Schema       int     `json:"schema"`
}

// AgeSeconds 返回意图距今的秒数（不小于 0）。
func (i RestoreIntent) AgeSeconds() float64 {
	age := float64(time.Now().UnixNano())/1e9 - i.StartedAt
	if age < 0 {
		return 0
	}
	return age
}

// RestoreIntentPath 返回意图文件路径。
func RestoreIntentPath(stateDir string) string {
	return filepath.Join(stateDir, RestoreIntentDir, RestoreIntentFilename)
}

// BeginRestoreIntent 写一条意图记录。
func BeginRestoreIntent(stateDir, checkpointID, startedHead, root, targetTree string) (*RestoreIntent, error) {
	intent := &RestoreIntent{
		CheckpointID: checkpointID,
		StartedHead:  startedHead,
		StartedAt:    float64(time.Now().UnixNano()) / 1e9,
		CreatedAt:    time.Now().UTC().Format(time.RFC3339Nano),
		Root:         root,
		TargetTree:   targetTree,
		Schema:       RestoreIntentSchema,
	}
	path := RestoreIntentPath(stateDir)
	if err := writeJSONAtomic(path, intent); err != nil {
		return nil, err
	}
	return intent, nil
}

// FinishRestoreIntent 删除意图记录；返回是否真的删掉了。
func FinishRestoreIntent(stateDir string) bool {
	if err := os.Remove(RestoreIntentPath(stateDir)); err != nil {
		return false
	}
	return true
}

// PendingRestoreIntent 读现有意图；没有或损坏返回 nil。
//
// **损坏也返回 nil 而不是报错**：这是"上次是否异常退出"的提示，
// 读不出来就当没有，不能让一个坏文件阻止用户继续工作。
func PendingRestoreIntent(stateDir string) *RestoreIntent {
	raw, err := os.ReadFile(RestoreIntentPath(stateDir))
	if err != nil {
		return nil
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil
	}
	schema, ok := payload["schema"].(float64)
	if !ok || schema < 1 {
		return nil
	}
	startedAt, ok := payload["started_at"].(float64)
	if !ok {
		return nil
	}
	intent := &RestoreIntent{
		StartedAt: startedAt,
		Schema:    int(schema),
	}
	if value, ok := payload["checkpoint_id"].(string); ok {
		intent.CheckpointID = value
	}
	if value, ok := payload["started_head"].(string); ok {
		intent.StartedHead = value
	}
	if value, ok := payload["created_at"].(string); ok {
		intent.CreatedAt = value
	}
	if value, ok := payload["root"].(string); ok {
		intent.Root = value
	}
	if value, ok := payload["target_tree"].(string); ok {
		intent.TargetTree = value
	}
	return intent
}

// writeJSONAtomic 原子写一个 JSON 文件（临时文件 + rename）。
func writeJSONAtomic(path string, payload any) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create intent dir: %w", err)
	}
	raw, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')

	temp, err := os.CreateTemp(dir, ".intent-*.tmp")
	if err != nil {
		return err
	}
	tempName := temp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tempName)
		}
	}()
	if _, err := temp.Write(raw); err != nil {
		_ = temp.Close()
		return err
	}
	// fsync：断电时"文件存在但内容为空"比"文件不存在"更难查。
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tempName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}
