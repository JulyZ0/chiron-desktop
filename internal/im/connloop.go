package im

import (
	"context"
	"log/slog"
	"time"
)

const (
	defaultInitialDelay = 1 * time.Second
	defaultMaxDelay     = 30 * time.Second
	defaultResetAfter   = 60 * time.Second
)

type RetryConfig struct {
	InitialDelay time.Duration
	MaxDelay     time.Duration
	ResetAfter   time.Duration
}

func (c RetryConfig) withDefaults() RetryConfig {
	if c.InitialDelay <= 0 {
		c.InitialDelay = defaultInitialDelay
	}
	if c.MaxDelay <= 0 {
		c.MaxDelay = defaultMaxDelay
	}
	if c.MaxDelay < c.InitialDelay {
		c.MaxDelay = c.InitialDelay
	}
	if c.ResetAfter <= 0 {
		c.ResetAfter = defaultResetAfter
	}
	return c
}

func SleepCtx(ctx context.Context, d time.Duration) bool {
	if ctx.Err() != nil {
		return false
	}
	if d <= 0 {
		return true
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func nextDelay(cur, max time.Duration) time.Duration {
	next := cur * 2
	if next <= 0 || next > max {
		next = max
	}
	return next
}

func RunWithRetry(ctx context.Context, log *slog.Logger, name string, cfg RetryConfig, attempt func(context.Context) error) {
	if log == nil {
		log = slog.Default()
	}
	cfg = cfg.withDefaults()
	delay := cfg.InitialDelay
	for {
		if ctx.Err() != nil {
			return
		}
		start := time.Now()
		err := attempt(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			log.Error(name+" connection failed", "err", err)
		} else {
			log.Warn(name + " connection closed")
		}
		if time.Since(start) >= cfg.ResetAfter {
			delay = cfg.InitialDelay
		}
		if !SleepCtx(ctx, delay) {
			return
		}
		delay = nextDelay(delay, cfg.MaxDelay)
	}
}
