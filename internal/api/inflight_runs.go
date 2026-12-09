package api


import (
	"context"
	"log/slog"
	"sync"
)

type InFlightRuns struct {
	mu      sync.Mutex
	runs    int
	idle    chan struct{}
	waiting bool
}

var (
	inFlightOnce sync.Once
	inFlightRuns *InFlightRuns
)

func InFlight() *InFlightRuns {
	inFlightOnce.Do(func() {
		inFlightRuns = &InFlightRuns{idle: make(chan struct{})}
		close(inFlightRuns.idle)
	})
	return inFlightRuns
}

func (r *InFlightRuns) Track() func() {
	if r == nil {
		return func() {}
	}
	r.mu.Lock()
	if r.runs == 0 {
		r.idle = make(chan struct{})
	}
	r.runs++
	r.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.runs--
			if r.runs <= 0 {
				r.runs = 0
				select {
				case <-r.idle:
				default:
					close(r.idle)
				}
			}
		})
	}
}

func (r *InFlightRuns) Count() int {
	if r == nil {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.runs
}

func (r *InFlightRuns) Drain(ctx context.Context) (bool, int) {
	if r == nil {
		return true, 0
	}
	for {
		r.mu.Lock()
		runs := r.runs
		idle := r.idle
		r.mu.Unlock()

		if runs == 0 {
			return true, 0
		}
		select {
		case <-idle:
		case <-ctx.Done():
			r.mu.Lock()
			remaining := r.runs
			r.mu.Unlock()
			return remaining == 0, remaining
		}
	}
}

func DrainInFlightRuns(ctx context.Context) {
	r := InFlight()
	count := r.Count()
	if count == 0 {
		return
	}
	slog.Info("waiting for in-flight agent runs", "runs", count)
	drained, remaining := r.Drain(ctx)
	if drained {
		slog.Info("in-flight agent runs drained")
		return
	}
	slog.Warn(
		"in-flight agent runs did NOT drain before shutdown "+"—— they are handed to recovery: "+
			"engine checkpoints are persisted per turn and the session run lock expires by TTL (5min), "+
			"so the next submit resumes from the last checkpoint instead of silently losing the turn",
		"remaining", remaining)
}
