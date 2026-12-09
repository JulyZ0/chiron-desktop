package monitor

import (
	"math"
	"sort"
	"sync"
	"time"
)


const RequestSampleWindowMax = 20000

const RequestSampleRetention = 60 * time.Minute

type RequestSample struct {
	At       time.Time
	Duration time.Duration
	Status   int
	Class    string
}

type WindowBucket struct {
	At      time.Time `json:"at"`
	Count   int64     `json:"count"`
	Errors  int64     `json:"errors"`
	P95Ms   float64   `json:"p95_ms"`
	AvgMs   float64   `json:"avg_ms"`
}

type WindowSnapshot struct {
	WindowSeconds int
	From          time.Time
	To            time.Time
	HasSamples    bool
	Samples       int64
	Success       int64
	ClientErrors  int64
	ServerErrors  int64
	ErrorRatePct  float64
	P50Ms         float64
	P95Ms         float64
	P99Ms         float64
	MaxMs         float64
	Buckets       []WindowBucket
}

type RequestWindow struct {
	mu      sync.Mutex
	samples []RequestSample
	pos     int
	count   int
}

func NewRequestWindow(max int) *RequestWindow {
	if max <= 0 {
		max = RequestSampleWindowMax
	}
	return &RequestWindow{samples: make([]RequestSample, max)}
}

var RequestWindowStats = NewRequestWindow(RequestSampleWindowMax)

func (w *RequestWindow) Record(d time.Duration, status int) {
	w.RecordClass("", d, status)
}

func (w *RequestWindow) RecordClass(class string, d time.Duration, status int) {
	now := time.Now()
	w.mu.Lock()
	defer w.mu.Unlock()

	w.samples[w.pos] = RequestSample{At: now, Duration: d, Status: status, Class: class}
	w.pos = (w.pos + 1) % len(w.samples)
	if w.count < len(w.samples) {
		w.count++
	}

	for w.count > 0 {
		oldest := w.samples[w.oldestIndex()]
		if now.Sub(oldest.At) <= RequestSampleRetention {
			break
		}
		w.count--
	}
}

func (w *RequestWindow) oldestIndex() int {
	start := w.pos - w.count
	for start < 0 {
		start += len(w.samples)
	}
	return start % len(w.samples)
}

func trackable(status int) bool {
	return status != 101 && status != 304
}

func (w *RequestWindow) Snapshot(window time.Duration) WindowSnapshot {
	if window <= 0 || window > RequestSampleRetention {
		window = RequestSampleRetention
	}
	now := time.Now()
	cutoff := now.Add(-window)

	w.mu.Lock()
	durations := make([]time.Duration, 0, w.count)
	type marked struct {
		at     time.Time
		status int
		dur    time.Duration
	}
	kept := make([]marked, 0, w.count)
	for i := 0; i < w.count; i++ {
		s := w.samples[(w.oldestIndex()+i)%len(w.samples)]
		if s.At.Before(cutoff) {
			continue
		}
		kept = append(kept, marked{at: s.At, status: s.Status, dur: s.Duration})
		if trackable(s.Status) {
			durations = append(durations, s.Duration)
		}
	}
	w.mu.Unlock()

	snap := WindowSnapshot{
		WindowSeconds: int(window.Seconds()),
		From:          cutoff,
		To:            now,
		Samples:       int64(len(kept)),
		HasSamples:    len(kept) > 0,
	}
	if len(kept) == 0 {
		return snap
	}
	for _, s := range kept {
		switch {
		case s.status >= 500:
			snap.ServerErrors++
		case s.status >= 400:
			snap.ClientErrors++
		default:
			snap.Success++
		}
	}
	snap.ErrorRatePct = round1(float64(snap.ServerErrors) / float64(len(kept)) * 100)

	if len(durations) == 0 {
		return snap
	}
	sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
	snap.P50Ms = durationMs(durations[pick(len(durations), 50)])
	snap.P95Ms = durationMs(durations[pick(len(durations), 95)])
	snap.P99Ms = durationMs(durations[pick(len(durations), 99)])
	snap.MaxMs = durationMs(durations[len(durations)-1])

	const bucketCount = 24
	width := window / bucketCount
	if width <= 0 {
		width = time.Second
	}
	snap.Buckets = make([]WindowBucket, bucketCount)
	for i := range snap.Buckets {
		snap.Buckets[i].At = cutoff.Add(time.Duration(i) * width)
	}
	perBucket := make([][]time.Duration, bucketCount)
	for _, s := range kept {
		idx := int(s.at.Sub(cutoff) / width)
		if idx < 0 {
			idx = 0
		}
		if idx >= bucketCount {
			idx = bucketCount - 1
		}
		snap.Buckets[idx].Count++
		if s.status >= 500 {
			snap.Buckets[idx].Errors++
		}
		if trackable(s.status) {
			perBucket[idx] = append(perBucket[idx], s.dur)
		}
	}
	for i, ds := range perBucket {
		if len(ds) == 0 {
			continue
		}
		sort.Slice(ds, func(a, b int) bool { return ds[a] < ds[b] })
		snap.Buckets[i].P95Ms = durationMs(ds[pick(len(ds), 95)])
		var sum time.Duration
		for _, d := range ds {
			sum += d
		}
		snap.Buckets[i].AvgMs = durationMs(sum / time.Duration(len(ds)))
	}
	return snap
}

type IntervalStats struct {
	Count      int64   `json:"count"`
	Errors     int64   `json:"errors"`
	P95Ms      float64 `json:"p95_ms"`
	HasSamples bool    `json:"has_samples"`
}

func (w *RequestWindow) SnapshotInterval(from, to time.Time) IntervalStats {
	var out IntervalStats
	for _, st := range w.SnapshotIntervalByClass(from, to) {
		out.Count += st.Count
		out.Errors += st.Errors
		out.HasSamples = out.HasSamples || st.HasSamples
		if st.P95Ms > out.P95Ms {
			out.P95Ms = st.P95Ms
		}
	}
	return out
}

func (w *RequestWindow) SnapshotIntervalByClass(from, to time.Time) map[string]IntervalStats {
	type agg struct {
		count  int64
		errors int64
		durs   []time.Duration
	}
	byClass := make(map[string]*agg, 8)

	w.mu.Lock()
	for i := 0; i < w.count; i++ {
		s := w.samples[(w.oldestIndex()+i)%len(w.samples)]
		if s.At.Before(from) || !s.At.Before(to) {
			continue
		}
		a := byClass[s.Class]
		if a == nil {
			a = &agg{}
			byClass[s.Class] = a
		}
		a.count++
		if s.Status >= 500 {
			a.errors++
		}
		if trackable(s.Status) {
			a.durs = append(a.durs, s.Duration)
		}
	}
	w.mu.Unlock()

	out := make(map[string]IntervalStats, len(byClass))
	for class, a := range byClass {
		st := IntervalStats{Count: a.count, Errors: a.errors, HasSamples: a.count > 0}
		if len(a.durs) > 0 {
			sort.Slice(a.durs, func(i, j int) bool { return a.durs[i] < a.durs[j] })
			st.P95Ms = durationMs(a.durs[pick(len(a.durs), 95)])
		}
		out[class] = st
	}
	return out
}

func pick(n, percentile int) int {
	if n <= 1 {
		return 0
	}
	idx := (percentile*n + 99) / 100
	idx--
	if idx < 0 {
		return 0
	}
	if idx >= n {
		return n - 1
	}
	return idx
}

func durationMs(d time.Duration) float64 {
	return math.Round(float64(d.Microseconds())/10) / 100
}

func round1(v float64) float64 {
	return math.Round(v*10) / 10
}
