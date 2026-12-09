package tools

import (
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// signatureBytes 是文件指纹取样的字节数。
//
// 1024：文件的改动通常体现在开头（配置、代码）。取全文件会让
// 大文件的指纹计算变慢，而取 1024 已经能抓住绝大多数变化。
const signatureBytes = 1024

// FileSignature 是一个文件的指纹。
type FileSignature struct {
	ModTimeNanos int64
	Size         int64
	HeadHash     string
}

// Equal 判断两个指纹是否相同。
func (s FileSignature) Equal(other FileSignature) bool {
	return s.ModTimeNanos == other.ModTimeNanos &&
		s.Size == other.Size &&
		s.HeadHash == other.HeadHash
}

// SignatureOf 计算一个文件的指纹。
//
// 对应 _signature。三个分量：
//   - 修改时间（纳秒）——最灵敏
//   - 大小——兜住「改了内容但 mtime 没变」的编辑器
//   - 头部 md5——兜住「大小相同但内容不同」
//
// **md5 在这里是变更检测，不是安全用途**：不需要抗碰撞，
// 只需要快。
func SignatureOf(path string) (FileSignature, error) {
	info, err := os.Stat(path)
	if err != nil {
		return FileSignature{}, err
	}

	signature := FileSignature{
		ModTimeNanos: info.ModTime().UnixNano(),
		Size:         info.Size(),
	}

	handle, err := os.Open(path)
	if err != nil {
		// 打不开就没头部哈希，但仍返回时间与大小
		return signature, nil
	}
	defer func() { _ = handle.Close() }()

	head := make([]byte, signatureBytes)
	read, _ := handle.Read(head)
	if read > 0 {
		sum := md5.Sum(head[:read])
		signature.HeadHash = hex.EncodeToString(sum[:])
	}
	return signature, nil
}

// FSGuard 强制「写之前先读」。
//
// 对应 fs_guard 模块。目的：防止模型不看清内容就覆盖文件。
//
// 三种拒绝情形：
//   - 文件存在但从未读过
//   - 读过但文件已经没了
//   - 读过但文件在读取后被改过
type FSGuard struct {
	mu sync.Mutex
	// observed 是「租户:用户:绝对路径」→ 指纹。
	observed map[string]FileSignature
	// requireObservation 开关。关闭时只检查「读过但变了」。
	requireObservation bool
	// tenantPrefix 是租户与用户前缀。
	tenantPrefix string
}

// NewFSGuard 返回一个守卫。
//
// requireObservation 对应 settings.fs_require_observation。
// 关闭时只拦「读过但改了」——那种情况几乎一定是并发修改，
// 而「从未读过」在简单场景下（新建文件）不该被拦。
func NewFSGuard(tenantID, userID string, requireObservation bool) *FSGuard {
	if tenantID == "" {
		tenantID = "default"
	}
	if userID == "" {
		userID = "anonymous"
	}
	return &FSGuard{
		observed:           map[string]FileSignature{},
		requireObservation: requireObservation,
		tenantPrefix:       tenantID + ":" + userID + ":",
	}
}

// keyFor 构造观察记录的键。
//
// 带租户与用户前缀：不同租户的相同路径是不同的文件。
func (g *FSGuard) keyFor(path string) string {
	absolute, err := filepath.Abs(path)
	if err != nil {
		absolute = path
	}
	return g.tenantPrefix + absolute
}

// Observe 记录一次读取。
//
// 对应 observe。**失败时静默忽略**：文件读不到就没法记录，
// 而记录失败不该影响读取本身。
func (g *FSGuard) Observe(path string) {
	signature, err := SignatureOf(path)
	if err != nil {
		return
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.observed[g.keyFor(path)] = signature
}

// CheckBeforeWrite 判断是否可以写入。
//
// 对应 check_before_write。返回空串表示可以写。
func (g *FSGuard) CheckBeforeWrite(path string) string {
	exists := false
	if _, err := os.Stat(path); err == nil {
		exists = true
	}

	g.mu.Lock()
	recorded, hasRecord := g.observed[g.keyFor(path)]
	g.mu.Unlock()

	if !hasRecord {
		if g.requireObservation && exists {
			return "file exists but was never read — call read_file first (read-before-write is enforced)"
		}
		return ""
	}

	if !exists {
		return "file was read earlier but no longer exists — re-read before writing"
	}

	current, err := SignatureOf(path)
	if err != nil {
		return "file cannot be inspected — re-read before writing"
	}
	if !current.Equal(recorded) {
		return "file changed since it was last read — call read_file first to refresh"
	}
	return ""
}

// Forget 删除一条观察记录。
//
// 写入成功后调用：文件内容已经变了，旧指纹不再有效。
func (g *FSGuard) Forget(path string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.observed, g.keyFor(path))
}

// Clear 清空全部记录。
func (g *FSGuard) Clear() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.observed = map[string]FileSignature{}
}

// ObservedCount 返回已观察的文件数。
func (g *FSGuard) ObservedCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.observed)
}

// DescribeSignature 返回指纹的可读描述（便于日志）。
func DescribeSignature(signature FileSignature) string {
	head := signature.HeadHash
	if head == "" {
		head = "-"
	} else if len(head) > 8 {
		head = head[:8]
	}
	return fmt.Sprintf("mtime=%s size=%d head=%s",
		time.Unix(0, signature.ModTimeNanos).Format("2006-01-02T15:04:05"),
		signature.Size, head)
}
