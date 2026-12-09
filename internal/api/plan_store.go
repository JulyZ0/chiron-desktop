package api


import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/db"
)

const (
	planKeyPrefix = "plan:"

	planTTL = 24 * time.Hour
)

var (
	errPlanNotFound         = errors.New("plan not found")
	errPlanStoreUnavailable = errors.New("plan store unavailable")
)

type Plan struct {
	PlanID    string `json:"plan_id"`
	SessionID string `json:"session_id"`
	TurnID    string `json:"turn_id"`
	Revision  int    `json:"revision"`
	Content   string `json:"content"`
	Approved  bool   `json:"approved"`
	Epoch     int    `json:"epoch"`
}

type planDecideResult int

const (
	planDecideOK planDecideResult = iota
	planDecideNotFound
	planDecideRevisionMismatch
)

func planKey(sessionID string) string {
	return db.RedisKey(planKeyPrefix + sessionID)
}

func boolString(v bool) string {
	if v {
		return "1"
	}
	return "0"
}

func planToFields(p Plan) []interface{} {
	return []interface{}{
		"plan_id", p.PlanID,
		"session_id", p.SessionID,
		"turn_id", p.TurnID,
		"revision", strconv.Itoa(p.Revision),
		"content", p.Content,
		"approved", boolString(p.Approved),
		"epoch", strconv.Itoa(p.Epoch),
	}
}

func planFromHash(h map[string]string) *Plan {
	if len(h) == 0 || h["plan_id"] == "" {
		return nil
	}
	revision, _ := strconv.Atoi(h["revision"])
	epoch, _ := strconv.Atoi(h["epoch"])
	return &Plan{
		PlanID:    h["plan_id"],
		SessionID: h["session_id"],
		TurnID:    h["turn_id"],
		Revision:  revision,
		Content:   h["content"],
		Approved:  h["approved"] == "1",
		Epoch:     epoch,
	}
}

func savePlan(ctx context.Context, rdb db.RedisClient, p Plan) error {
	if rdb == nil || p.SessionID == "" {
		return errPlanStoreUnavailable
	}
	key := planKey(p.SessionID)
	args := append([]interface{}{"HSET", key}, planToFields(p)...)
	if err := rdb.Do(ctx, args...).Err(); err != nil {
		return err
	}
	if err := rdb.Do(ctx, "EXPIRE", key, int(planTTL.Seconds())).Err(); err != nil {
		return err
	}
	return nil
}

func loadPlan(ctx context.Context, rdb db.RedisClient, sessionID string) (*Plan, error) {
	if rdb == nil {
		return nil, errPlanStoreUnavailable
	}
	if sessionID == "" {
		return nil, errPlanNotFound
	}
	pairs, err := db.HashAll(ctx, rdb, planKey(sessionID))
	if err != nil {
		return nil, err
	}
	return planFromHash(pairs), nil
}

func revisePlan(ctx context.Context, rdb db.RedisClient, sessionID, planID, content string) (*Plan, error) {
	current, err := loadPlan(ctx, rdb, sessionID)
	if err != nil {
		return nil, err
	}
	next := Plan{
		PlanID:    planID,
		SessionID: sessionID,
		Revision:  1,
		Content:   content,
	}
	if current != nil {
		next.Revision = current.Revision + 1
		next.TurnID = current.TurnID
		next.Epoch = current.Epoch
		next.Approved = false
	}
	if err := savePlan(ctx, rdb, next); err != nil {
		return nil, err
	}
	return &next, nil
}

const planDecideScript = `
local key = KEYS[1]
if redis.call('EXISTS', key) == 0 then
  return 1
end
local storedID = redis.call('HGET', key, 'plan_id')
if (not storedID) or storedID ~= ARGV[4] then
  return 3
end
local current = redis.call('HGET', key, 'revision')
if (not current) or current ~= ARGV[1] then
  return 2
end
if ARGV[2] == 'approve' then
  redis.call('HSET', key, 'approved', '1')
  redis.call('HINCRBY', key, 'epoch', 1)
else
  redis.call('HSET', key, 'approved', '0')
end
redis.call('EXPIRE', key, ARGV[3])
return 0
`

func decidePlan(ctx context.Context, rdb db.RedisClient, sessionID, planID, action string, revision int) (planDecideResult, error) {
	if rdb == nil {
		return planDecideNotFound, errPlanStoreUnavailable
	}
	if sessionID == "" || planID == "" {
		return planDecideNotFound, nil
	}
	raw, err := rdb.Eval(ctx, planDecideScript,
		[]string{planKey(sessionID)},
		strconv.Itoa(revision),
		action,
		int(planTTL.Seconds()),
		planID,
	).Int64()
	if err != nil {
		return planDecideNotFound, err
	}
	switch raw {
	case 0:
		return planDecideOK, nil
	case 1, 3:
		return planDecideNotFound, nil
	case 2:
		return planDecideRevisionMismatch, nil
	default:
		return planDecideNotFound, errPlanStoreUnavailable
	}
}

func approveEpoch(ctx context.Context, rdb db.RedisClient, sessionID string) (int, error) {
	p, err := loadPlan(ctx, rdb, sessionID)
	if err != nil {
		return 0, err
	}
	if p == nil || !p.Approved {
		return 0, nil
	}
	return p.Epoch, nil
}

func applyPlanEpoch(ctx context.Context, rdb db.RedisClient, llmConfig map[string]interface{}, sessionID string) {
	if llmConfig == nil || sessionID == "" || rdb == nil {
		return
	}
	epoch, err := approveEpoch(ctx, rdb, sessionID)
	if err != nil {
		slog.Warn("plan epoch unavailable; engine will refuse state changes in executing phase",
			"session", sessionID, "error", err)
		return
	}
	if epoch > 0 {
		llmConfig["plan_epoch"] = epoch
	}
}
