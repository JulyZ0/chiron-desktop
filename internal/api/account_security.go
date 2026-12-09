package api


import (
	"context"
	"crypto/rand"
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
)

const (
	userStatusActive   = "active"
	userStatusDisabled = "disabled"
	userStatusDeleted  = "deleted"

	loginMaxFailures = 5
	loginLockTTL     = 15 * time.Minute
	loginFailPrefix  = "login:fail:"
)

func userStatus(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return userStatusActive
	}
	return s
}

func loginFailKey(email string) string {
	return db.RedisKey(loginFailPrefix + strings.ToLower(strings.TrimSpace(email)))
}

func loginLockRemaining(ctx context.Context, email string) time.Duration {
	if db.Redis == nil {
		return 0
	}
	n, err := db.Redis.Get(ctx, loginFailKey(email)).Int()
	if err != nil || n < loginMaxFailures {
		return 0
	}
	ttl, err := db.Redis.Do(ctx, "TTL", loginFailKey(email)).Int()
	if err != nil || ttl <= 0 {
		return loginLockTTL
	}
	return time.Duration(ttl) * time.Second
}

func recordLoginFailure(ctx context.Context, email string) bool {
	if db.Redis == nil {
		return false
	}
	key := loginFailKey(email)
	n, err := db.Redis.Incr(ctx, key).Result()
	if err != nil {
		return false
	}
	if n == 1 {
		db.Redis.Expire(ctx, key, loginLockTTL)
	}
	return n >= loginMaxFailures
}

func clearLoginFailures(ctx context.Context, email string) {
	if db.Redis == nil {
		return
	}
	db.Redis.Del(ctx, loginFailKey(email))
}

const passwordAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789!@#$%^&*"

func generateTemporaryPassword() (string, error) {
	pick := func(bucket string) (byte, error) {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(bucket))))
		if err != nil {
			return 0, err
		}
		return bucket[n.Int64()], nil
	}

	const (
		upper   = "ABCDEFGHJKLMNPQRSTUVWXYZ"
		lower   = "abcdefghijkmnopqrstuvwxyz"
		digits  = "23456789"
		symbols = "!@#$%^&*"
	)
	out := make([]byte, 0, 18)
	for _, bucket := range []string{upper, lower, digits, symbols} {
		b, err := pick(bucket)
		if err != nil {
			return "", err
		}
		out = append(out, b)
	}
	for len(out) < 18 {
		b, err := pick(passwordAlphabet)
		if err != nil {
			return "", err
		}
		out = append(out, b)
	}
	for i := len(out) - 1; i > 0; i-- {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(i+1)))
		if err != nil {
			return "", err
		}
		j := int(n.Int64())
		out[i], out[j] = out[j], out[i]
	}
	pwd := string(out)
	if ok, msg := auth.ValidatePasswordComplexity(pwd); !ok {
		return "", fmt.Errorf("generated password violates policy: %s", msg)
	}
	return pwd, nil
}
