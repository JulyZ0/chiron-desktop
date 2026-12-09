package engine

import (
	"context"
	"encoding/json"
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

type SubagentOwner struct {
	InstanceID string `json:"instance_id"`
	URL        string `json:"url,omitempty"`
	Token      string `json:"token,omitempty"`
	RunID      string `json:"run_id,omitempty"`
	SessionID  string `json:"session_id,omitempty"`
	TenantID   string `json:"tenant_id,omitempty"`
}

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

func (c *PythonClient) isKnownHealthy(url string) bool {
	if url == "" {
		return false
	}
	now := time.Now().Unix()
	for _, e := range c.snapshot() {
		if e.url == url {
			return e.cooldownUntil <= now
		}
	}
	return false
}
