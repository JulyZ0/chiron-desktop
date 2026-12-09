package monitor

import (
	"sync"
	"time"
)


const XackWindowRetention = 15 * time.Minute

const XackWindowMax = 20000

type xackSample struct {
	at     time.Time
	stream string
}

type XackWindow struct {
	mu      sync.Mutex
	samples []xackSample
	pos     int
	count   int
}

func NewXackWindow(max int) *XackWindow {
	if max <= 0 {
		max = XackWindowMax
	}
	return &XackWindow{samples: make([]xackSample, max)}
}

var XackStats = NewXackWindow(XackWindowMax)

func RecordXack(stream string) {
	XackStats.Record(stream)
}

func (x *XackWindow) Record(stream string) {
	now := time.Now()
	x.mu.Lock()
	defer x.mu.Unlock()

	x.samples[x.pos] = xackSample{at: now, stream: stream}
	x.pos = (x.pos + 1) % len(x.samples)
	if x.count < len(x.samples) {
		x.count++
	}
	for x.count > 0 {
		oldest := x.samples[x.oldestIdx()]
		if now.Sub(oldest.at) <= XackWindowRetention {
			break
		}
		x.count--
	}
}

func (x *XackWindow) oldestIdx() int {
	start := x.pos - x.count
	for start < 0 {
		start += len(x.samples)
	}
	return start % len(x.samples)
}

type XackRate struct {
	PerMinutePerSecond float64 `json:"per_minute"`
	Samples            int64   `json:"samples"`
	WindowSeconds      int     `json:"window_seconds"`
	HasSamples         bool    `json:"has_samples"`
}

func (x *XackWindow) Rate(stream string, window time.Duration) XackRate {
	if window <= 0 || window > XackWindowRetention {
		window = XackWindowRetention
	}
	now := time.Now()
	cutoff := now.Add(-window)

	x.mu.Lock()
	var n int64
	var earliest time.Time
	for i := 0; i < x.count; i++ {
		s := x.samples[(x.oldestIdx()+i)%len(x.samples)]
		if s.at.Before(cutoff) {
			continue
		}
		if stream != "" && s.stream != stream {
			continue
		}
		n++
		if earliest.IsZero() || s.at.Before(earliest) {
			earliest = s.at
		}
	}
	x.mu.Unlock()

	out := XackRate{Samples: n, WindowSeconds: int(window.Seconds()), HasSamples: n > 0}
	if n == 0 {
		return out
	}
	span := now.Sub(earliest)
	if span < time.Second {
		span = time.Second
	}
	out.PerMinutePerSecond = round2(float64(n) / span.Minutes())
	return out
}

func (x *XackWindow) PerMinute(stream string, minutes int) []int64 {
	if minutes <= 0 {
		minutes = 15
	}
	now := time.Now()
	minuteStart := now.Truncate(time.Minute)
	from := minuteStart.Add(-time.Duration(minutes-1) * time.Minute)
	out := make([]int64, minutes)

	x.mu.Lock()
	for i := 0; i < x.count; i++ {
		s := x.samples[(x.oldestIdx()+i)%len(x.samples)]
		if s.at.Before(from) || s.at.After(now) {
			continue
		}
		if stream != "" && s.stream != stream {
			continue
		}
		idx := int(s.at.Sub(from) / time.Minute)
		if idx < 0 || idx >= minutes {
			continue
		}
		out[idx]++
	}
	x.mu.Unlock()
	return out
}

func round2(v float64) float64 {
	return float64(int64(v*100+0.5)) / 100
}
