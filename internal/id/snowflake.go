package id

import (
	cryptorand "crypto/rand"
	"encoding/binary"
	"fmt"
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
			// 这一毫秒的 4096 个序号用完了，只能等下一毫秒。
			// 这里不能空转：ID 生成速率高时会把一个核烧满，还会让等锁的
			// goroutine 全部排队。按剩余毫秒数睡过去即可。
			for now <= g.lastTime {
				time.Sleep(time.Duration(g.lastTime-now+1) * time.Millisecond)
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
	n := randomWorkerID()
	if dir := filepath.Dir(path); dir != "" {
		_ = os.MkdirAll(dir, 0o755)
	}
	if err := os.WriteFile(path, []byte(strconv.FormatInt(n, 10)), 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "id: failed to persist worker id: %v\n", err)
	}
	return n
}

// randomWorkerID 用 CSPRNG 取一个 worker ID。
//
// 原来用 math/rand：两个进程同时首次启动时可能撞号，
// 撞号后两个进程各自生成的雪花 ID 会整段重复（时间戳与序号都从 0 起）。
func randomWorkerID() int64 {
	var buffer [2]byte
	if _, err := cryptorand.Read(buffer[:]); err != nil {
		return time.Now().UnixNano() & workerMax
	}
	// workerMax 是 2 的幂减一，直接掩码即均匀分布。
	return int64(binary.BigEndian.Uint16(buffer[:])) & workerMax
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
