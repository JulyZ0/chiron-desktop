package id

import (
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/JulyZ0/chiron-desktop/config"
)

const (
	epochMillis int64 = 1700000000000

	workerBits  uint8 = 10
	seqBits     uint8 = 12
	workerShift       = seqBits
	timeShift         = seqBits + workerBits
	workerMax         = -1 ^ (-1 << workerBits)
	seqMax            = -1 ^ (-1 << seqBits)
)

var (
	defaultGenerator *Generator
	once             sync.Once
)

type Generator struct {
	mu       sync.Mutex
	workerID int64
	lastTime int64
	seq      int64
}

func New(workerID int64) (*Generator, error) {
	if workerID < 0 || workerID > workerMax {
		return nil, fmt.Errorf("worker ID must be between 0 and %d", workerMax)
	}
	return &Generator{workerID: workerID}, nil
}

func (g *Generator) Next() string {
	return base62Encode(g.nextInt64())
}

func (g *Generator) nextInt64() int64 {
	g.mu.Lock()
	defer g.mu.Unlock()

	now := time.Now().UnixMilli() - epochMillis
	if now < 0 {
		g.seq = (g.seq + 1) & seqMax
		return (0 << timeShift) | (g.workerID << workerShift) | g.seq
	}
	if now <= g.lastTime {
		g.seq = (g.seq + 1) & seqMax
		if g.seq == 0 {
			for now <= g.lastTime {
				now = time.Now().UnixMilli() - epochMillis
			}
			g.lastTime = now
		}
		return (g.lastTime << timeShift) | (g.workerID << workerShift) | g.seq
	}

	g.seq = 0
	g.lastTime = now
	return (now << timeShift) | (g.workerID << workerShift) | g.seq
}

const workerIDFile = "worker.id"

func resolveWorkerID() int64 {
	if v := os.Getenv("WORKER_ID"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n >= 0 && n <= workerMax {
			return n
		}
	}
	if host, err := os.Hostname(); err == nil {
		if n, ok := workerIDFromHostname(host); ok {
			return n
		}
	}
	path := filepath.Join(config.GetDefaultDataDir(), workerIDFile)
	if b, err := os.ReadFile(path); err == nil {
		if n, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64); err == nil && n >= 0 && n <= workerMax {
			return n
		}
	}
	n := rand.Int63n(workerMax + 1)
	if dir := filepath.Dir(path); dir != "" {
		_ = os.MkdirAll(dir, 0o755)
	}
	if err := os.WriteFile(path, []byte(strconv.FormatInt(n, 10)), 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "id: failed to persist worker id: %v\n", err)
	}
	return n
}

func workerIDFromHostname(host string) (int64, bool) {
	i := len(host)
	for i > 0 && host[i-1] >= '0' && host[i-1] <= '9' {
		i--
	}
	if i == len(host) {
		return 0, false
	}
	n, err := strconv.ParseInt(host[i:], 10, 64)
	if err != nil || n < 0 || n > workerMax {
		return 0, false
	}
	return n, true
}

func NextID() string {
	once.Do(func() {
		wid := resolveWorkerID()
		defaultGenerator, _ = New(wid)
	})
	return defaultGenerator.Next()
}

const base62Chars = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

func base62Encode(n int64) string {
	if n == 0 {
		return "0"
	}
	buf := make([]byte, 0, 12)
	for n > 0 {
		buf = append(buf, base62Chars[n%62])
		n /= 62
	}
	for i, j := 0, len(buf)-1; i < j; i, j = i+1, j-1 {
		buf[i], buf[j] = buf[j], buf[i]
	}
	return string(buf)
}
