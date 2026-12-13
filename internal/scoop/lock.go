package scoop

import (
	"sync"
	"time"
)

// Locks 是进程内的按键互斥。
//
// 与 tools.Serializer 的语义一致（同一 key 串行），额外提供 TryLock：
// 同名安装进行中时第二次请求要立刻返回 scoop.locked，而不是排队。
type Locks struct {
	mu      sync.Mutex
	held    map[string]bool
	waiters map[string]*sync.Cond
}

// NewLocks 构造一个互斥集合。
func NewLocks() *Locks {
	return &Locks{held: map[string]bool{}, waiters: map[string]*sync.Cond{}}
}

// TryLock 尝试立刻获取 key。ok=false 表示已有操作在进行。
func (l *Locks) TryLock(key string) (func(), bool) {
	return l.acquire(key, false)
}

// Lock 阻塞获取 key。
func (l *Locks) Lock(key string) func() {
	release, _ := l.acquire(key, true)
	return release
}

// Held 返回某个 key 当前是否被占用。
func (l *Locks) Held(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.held[key]
}

func (l *Locks) acquire(key string, block bool) (func(), bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for l.held[key] && block {
		cond := l.waiters[key]
		if cond == nil {
			cond = sync.NewCond(&l.mu)
			l.waiters[key] = cond
		}
		cond.Wait()
	}
	if l.held[key] {
		return nil, false
	}
	l.held[key] = true
	return func() {
		l.mu.Lock()
		delete(l.held, key)
		if cond := l.waiters[key]; cond != nil {
			cond.Broadcast()
		}
		l.mu.Unlock()
	}, true
}

// globalLockKey 是 scoop 写共享 buckets/cache 时必须持有的键。
const globalLockKey = "scoop:_global"

// sleep 是测试可替换的等待函数（保留给重试逻辑）。
var sleep = time.Sleep
