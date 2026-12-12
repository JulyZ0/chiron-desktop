package engine

// 运行归属与实例信息的 Redis 读取。
//
// 键名沿用历史格式（engine:run:* / engine:instance:* / subagent:run:*），
// 因为升级中的进程可能仍在读写同一批键；这些键与 Python 引擎的进程无关。

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/db"
)

const (
	runRecordPrefix   = "engine:run:"
	instanceKeyPrefix = "engine:instance:"
	subagentRunPrefix = "subagent:run:"
	runLookupTimeout  = 250 * time.Millisecond
)

var (
	affinityRedisMu sync.RWMutex
	affinityRedis   db.RedisClient
)

// SetAffinityRedis 注入用于运行归属查询的 Redis 客户端。
func SetAffinityRedis(rdb db.RedisClient) {
	affinityRedisMu.Lock()
	defer affinityRedisMu.Unlock()
	affinityRedis = rdb
}

func affinityRedisClient() db.RedisClient {
	affinityRedisMu.RLock()
	defer affinityRedisMu.RUnlock()
	return affinityRedis
}

type runRecord struct {
	InstanceID string `json:"instance_id"`
	RunToken   string `json:"run_token"`
	OwnerUID   string `json:"owner_uid,omitempty"`
	URL        string `json:"url,omitempty"`
}

type engineInstanceRecord struct {
	URL         string  `json:"url"`
	Version     string  `json:"version,omitempty"`
	LastSeen    string  `json:"last_seen,omitempty"`
	InstanceID  string  `json:"instance_id,omitempty"`
	StartedAt   int64   `json:"started_at,omitempty"`
	ActiveTasks int     `json:"active_tasks,omitempty"`
	CPUPercent  float64 `json:"cpu_percent,omitempty"`
	MemoryMB    float64 `json:"memory_mb,omitempty"`
	Sig         string  `json:"sig,omitempty"`
}

// EngineInstance 是自注册实例的展示形状（保留给 /metrics）。
type EngineInstance struct {
	ID          string  `json:"id"`
	URL         string  `json:"url"`
	Version     string  `json:"version,omitempty"`
	LastSeen    string  `json:"last_seen,omitempty"`
	StartedAt   int64   `json:"started_at,omitempty"`
	ActiveTasks int     `json:"active_tasks"`
	CPUPercent  float64 `json:"cpu_percent"`
	MemoryMB    float64 `json:"memory_mb"`
}

// errEngineRegistryUnavailable 表示没有可用的 Redis。
var errEngineRegistryUnavailable = errors.New("engine registry unavailable")

// ListLiveInstances 列出 Redis 中仍有记录的实例。
//
// Python 引擎已经移除，正常情况下这里为空；保留读取是为了升级期
// 旧进程留下的心跳记录仍能在指标里显示，而不是假装仓库里没这回事。
func ListLiveInstances(ctx context.Context, rdb db.RedisClient) ([]EngineInstance, error) {
	if rdb == nil {
		return nil, errEngineRegistryUnavailable
	}
	prefix := db.RedisKey(instanceKeyPrefix)
	keys, err := rdb.ScanAll(ctx, prefix+"*", 200)
	if err != nil {
		return nil, err
	}
	out := make([]EngineInstance, 0, len(keys))
	for _, key := range keys {
		data, err := rdb.Get(ctx, key).Bytes()
		if err != nil {
			continue
		}
		var rec engineInstanceRecord
		if json.Unmarshal(data, &rec) != nil || rec.URL == "" {
			continue
		}
		out = append(out, EngineInstance{
			ID:          strings.TrimPrefix(key, prefix),
			URL:         rec.URL,
			Version:     rec.Version,
			LastSeen:    rec.LastSeen,
			StartedAt:   rec.StartedAt,
			ActiveTasks: rec.ActiveTasks,
			CPUPercent:  rec.CPUPercent,
			MemoryMB:    rec.MemoryMB,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// RunOwner 查询会话当前运行归属。
func RunOwner(ctx context.Context, sessionID string) (runRecord, bool) {
	var rec runRecord
	if sessionID == "" {
		return rec, false
	}
	rdb := affinityRedisClient()
	if rdb == nil {
		return rec, false
	}
	lctx, cancel := context.WithTimeout(ctx, runLookupTimeout)
	defer cancel()
	data, err := rdb.Get(lctx, db.RedisKey(runRecordPrefix)+sessionID).Bytes()
	if err != nil {
		return rec, false
	}
	if err := json.Unmarshal(data, &rec); err != nil || rec.InstanceID == "" {
		return rec, false
	}
	return rec, true
}

// RunOwnerURL 查询会话运行归属，并解析出实例 URL。
func RunOwnerURL(ctx context.Context, sessionID string) (string, runRecord, bool) {
	rec, ok := RunOwner(ctx, sessionID)
	if !ok {
		return "", rec, false
	}
	if rec.URL != "" {
		return rec.URL, rec, true
	}
	url := instanceURL(ctx, rec.InstanceID)
	if url == "" {
		return "", rec, false
	}
	return url, rec, true
}

func instanceURL(ctx context.Context, instanceID string) string {
	rdb := affinityRedisClient()
	if rdb == nil || instanceID == "" {
		return ""
	}
	lctx, cancel := context.WithTimeout(ctx, runLookupTimeout)
	defer cancel()
	data, err := rdb.Get(lctx, db.RedisKey(instanceKeyPrefix)+instanceID).Bytes()
	if err != nil {
		return ""
	}
	var rec engineInstanceRecord
	if err := json.Unmarshal(data, &rec); err != nil {
		return ""
	}
	return rec.URL
}

// SubagentOwner 是子代理运行归属。
type SubagentOwner struct {
	InstanceID string `json:"instance_id"`
	URL        string `json:"url,omitempty"`
	Token      string `json:"token,omitempty"`
	RunID      string `json:"run_id,omitempty"`
	SessionID  string `json:"session_id,omitempty"`
	TenantID   string `json:"tenant_id,omitempty"`
}

// SubagentRunOwner 查询子代理运行归属。
func SubagentRunOwner(ctx context.Context, runID string) (SubagentOwner, bool) {
	var rec SubagentOwner
	if runID == "" {
		return rec, false
	}
	rdb := affinityRedisClient()
	if rdb == nil {
		return rec, false
	}
	lctx, cancel := context.WithTimeout(ctx, runLookupTimeout)
	defer cancel()
	data, err := rdb.Get(lctx, db.RedisKey(subagentRunPrefix)+runID).Bytes()
	if err != nil {
		return rec, false
	}
	if err := json.Unmarshal(data, &rec); err != nil || rec.InstanceID == "" {
		return rec, false
	}
	return rec, true
}

// SubagentRunOwnerURL 查询子代理运行归属，并解析出实例 URL。
func SubagentRunOwnerURL(ctx context.Context, runID string) (string, SubagentOwner, bool) {
	rec, ok := SubagentRunOwner(ctx, runID)
	if !ok {
		return "", rec, false
	}
	if rec.URL != "" {
		return rec.URL, rec, true
	}
	url := instanceURL(ctx, rec.InstanceID)
	if url == "" {
		return "", rec, false
	}
	return url, rec, true
}

type ctxRunAffinityKey struct{}

// WithRunAffinity 标记该请求应当按会话归属处理。
func WithRunAffinity(ctx context.Context, sessionID string) context.Context {
	return context.WithValue(WithSession(ctx, sessionID), ctxRunAffinityKey{}, true)
}
