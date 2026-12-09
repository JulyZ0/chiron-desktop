package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/JulyZ0/chiron-desktop/internal/db"
)

const sessionEpochKeyPrefix = "jwt:epoch:"

const sessionEpochTTL = 25 * time.Hour

const authRevocationChannelSuffix = "jwt:blacklist:sync"

func authRevocationChannel() string {
	return db.RedisKey(authRevocationChannelSuffix)
}

func broadcastSessionEpochRevocation(userID string, epoch int64) {
	if db.Redis == nil || userID == "" || epoch <= 0 {
		return
	}
	payload, err := json.Marshal(wsAuthEpochEvent{
		Type:   wsAuthEpochEventType,
		UserID: userID,
		Epoch:  epoch,
	})
	if err != nil {
		slog.Warn("session revoke event encode failed", "user_id", userID, "error", err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := db.Redis.Publish(ctx, authRevocationChannel(), string(payload)).Err(); err != nil {
		slog.Warn("session revoke event broadcast failed", "user_id", userID, "error", err)
	}
}

func revokeUserSessions(ctx context.Context, userID string) error {
	if userID == "" {
		return errors.New("session revoke: empty user id")
	}
	if db.Redis == nil {
		return errors.New("session revoke store unavailable (redis not configured)")
	}
	epoch := time.Now().Unix()
	if err := db.Redis.Set(ctx, db.RedisKey(sessionEpochKeyPrefix+userID), epoch, sessionEpochTTL).Err(); err != nil {
		return err
	}
	broadcastSessionEpochRevocation(userID, epoch)
	return nil
}

func tokenRevokedByEpoch(ctx context.Context, userID string, issuedAtUnix int64, hasIssuedAt bool) (bool, error) {
	epoch, err := sessionEpoch(ctx, userID)
	if err != nil {
		return false, err
	}
	return hasIssuedAt && epoch > 0 && epoch > issuedAtUnix, nil
}

func sessionEpoch(ctx context.Context, userID string) (int64, error) {
	if userID == "" {
		return 0, nil
	}
	if db.Redis == nil {
		return 0, errors.New("session revoke store unavailable (redis not configured)")
	}
	epoch, err := db.Redis.Get(ctx, db.RedisKey(sessionEpochKeyPrefix+userID)).Int64()
	if errors.Is(err, redis.Nil) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return epoch, nil
}
