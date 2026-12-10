package runtime

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// 锁文件：把"这次解析出的环境"固定下来（见 docs/plans.md §5.11）。
//
// 为什么必须有它：影子模式承诺"两天后重跑同一任务仍得到同一环境"。
// 只记 runtime 版本不够——`node 22 + pnpm 9.12` 与 `node 22 + pnpm 9.13`
// 是两个环境。所以锁文件记的是**完整环境快照**，并且带内容哈希
// （哈希变过 = 环境变过，便于判断"要不要重建")。
const (
	// LockfileName 是锁文件名。
	LockfileName = "runtimes.lock.json"
	// LockDirName 是工作区内的配置目录名。
	LockDirName = ".chiron"
	// LockfileSchema 是当前锁文件版本。
	LockfileSchema = 1
)

// LockProject 记录项目侧的构建工具声明。
//
// 这些不是我们安装的东西（`gradlew` / `mvnw` 自带并锁定构建工具版本），
// 但必须记下来：它们决定了"这个项目实际怎么构建"，是复现的一部分。
type LockProject struct {
	Language string `json:"language,omitempty"`
	Manager  string `json:"manager,omitempty"`
	LockFile string `json:"lock_file,omitempty"`
	LockHash string `json:"lock_sha256,omitempty"`
	// WrapperVersion 是 wrapper 声明的构建工具版本（如 gradle 8.5）。
	WrapperVersion string `json:"wrapper_version,omitempty"`
}

// Lockfile 是可复现的环境快照。
type Lockfile struct {
	Schema  int         `json:"schema"`
	Profile LockProfile `json:"profile"`
	// Runtimes 按 kind 排序存放（保证同一环境序列化结果稳定）。
	Runtimes []RuntimeRef `json:"runtimes"`
	Project  LockProject  `json:"project,omitempty"`
	// Hash 是内容哈希（不含字段本身），用于"环境是否变过"的快速判断。
	Hash string `json:"hash,omitempty"`
}

// LockProfile 标识锁文件属于哪个作用域。
type LockProfile struct {
	ScopeKind string `json:"scope_kind"`
	ScopeID   string `json:"scope_id"`
	// Key 是 profile 目录键（ProfileKey 的结果）。
	Key string `json:"key"`
}

// RuntimeRef 是一个 kind 的绑定。
type RuntimeRef struct {
	Kind    Kind   `json:"kind"`
	Version string `json:"version"`
	// Components 是该 kind 下的子组件版本（如 node 下的 pnpm）。
	Components map[string]string `json:"components,omitempty"`
}

// LockfilePath 返回某根目录下的锁文件路径。
func LockfilePath(root string) string {
	return filepath.Join(root, LockDirName, LockfileName)
}

// NewLockfile 构造并填充哈希。
func NewLockfile(profile LockProfile, refs []RuntimeRef, project LockProject) Lockfile {
	lock := Lockfile{Schema: LockfileSchema, Profile: profile, Runtimes: refs, Project: project}
	lock.normalize()
	lock.Hash = lock.computeHash()
	return lock
}

// normalize 排序 runtimes，保证序列化稳定。
func (l *Lockfile) normalize() {
	sort.Slice(l.Runtimes, func(i, j int) bool {
		return l.Runtimes[i].Kind < l.Runtimes[j].Kind
	})
	for index := range l.Runtimes {
		if len(l.Runtimes[index].Components) == 0 {
			l.Runtimes[index].Components = nil
		}
	}
}

// computeHash 计算内容哈希（忽略 Hash 字段自身）。
func (l Lockfile) computeHash() string {
	clone := l
	clone.Hash = ""
	raw, err := json.Marshal(clone)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// ParseLockfile 解析并校验锁文件。
func ParseLockfile(raw []byte) (Lockfile, error) {
	var lock Lockfile
	if err := json.Unmarshal(raw, &lock); err != nil {
		return Lockfile{}, fmt.Errorf("锁文件不是合法 JSON：%w", err)
	}
	if lock.Schema != LockfileSchema {
		return Lockfile{}, fmt.Errorf("锁文件 schema=%d，本构建只支持 %d（请重新解析生成）",
			lock.Schema, LockfileSchema)
	}
	if len(lock.Runtimes) == 0 {
		return Lockfile{}, fmt.Errorf("锁文件里没有任何运行时绑定")
	}
	for index, ref := range lock.Runtimes {
		if _, err := ParseKind(string(ref.Kind)); err != nil {
			return Lockfile{}, fmt.Errorf("锁文件第 %d 项：%w", index+1, err)
		}
		if strings.TrimSpace(ref.Version) == "" {
			return Lockfile{}, fmt.Errorf("锁文件第 %d 项：版本为空", index+1)
		}
	}
	lock.normalize()
	return lock, nil
}

// ReadLockfile 读目录下的锁文件；不存在返回 (nil, nil)。
func ReadLockfile(root string) (*Lockfile, error) {
	raw, err := os.ReadFile(LockfilePath(root))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("读锁文件失败：%w", err)
	}
	lock, parseErr := ParseLockfile(raw)
	if parseErr != nil {
		return nil, parseErr
	}
	return &lock, nil
}

// WriteLockfile 原子写锁文件（同目录 staging + rename）。
func WriteLockfile(root string, lock Lockfile) error {
	lock.normalize()
	lock.Hash = lock.computeHash()
	raw, err := json.MarshalIndent(lock, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化锁文件失败：%w", err)
	}
	raw = append(raw, '\n')

	dir := filepath.Join(root, LockDirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("建 .chiron 目录失败：%w", err)
	}
	target := LockfilePath(root)
	staging, err := os.CreateTemp(dir, ".lock-*.tmp")
	if err != nil {
		return fmt.Errorf("建临时文件失败：%w", err)
	}
	stagingPath := staging.Name()
	if _, err := staging.Write(raw); err != nil {
		_ = staging.Close()
		_ = os.Remove(stagingPath)
		return fmt.Errorf("写临时锁文件失败：%w", err)
	}
	if err := staging.Close(); err != nil {
		_ = os.Remove(stagingPath)
		return fmt.Errorf("关闭临时锁文件失败：%w", err)
	}
	if err := os.Rename(stagingPath, target); err != nil {
		_ = os.Remove(stagingPath)
		return fmt.Errorf("落盘锁文件失败：%w", err)
	}
	return nil
}

// LockMismatch 描述"锁文件要求的版本不可用"。
type LockMismatch struct {
	Kind      Kind
	Version   string
	Available []string
	// Reason 是原因：missing（没装/清单里没有）或 blocked（被策略禁用）。
	Reason string
}

// Error 实现 error。
func (m LockMismatch) Error() string {
	reason := "不可用"
	if m.Reason == "blocked" {
		reason = "被策略禁用"
	}
	return fmt.Sprintf("%s %s %s（可用：%s）", m.Kind, m.Version, reason,
		strings.Join(sortedVersions(m.Available), " / "))
}

// VerifyLock 检查锁文件里的每个绑定是否都能落地。
//
// 语义是 **fail-closed**：任何一项不可用就整份拒绝，**不偷偷换成别的版本**。
// 换版本等于悄悄改变环境，用户以为在复现、实际跑在另一套工具链上。
func VerifyLock(lock Lockfile, availableByKind map[Kind][]string, blocked map[Kind]map[string]bool) ([]LockMismatch, error) {
	if len(lock.Runtimes) == 0 {
		return nil, fmt.Errorf("锁文件里没有任何运行时绑定")
	}
	var mismatches []LockMismatch
	for _, ref := range lock.Runtimes {
		if isBlocked, ok := blocked[ref.Kind]; ok && isBlocked[ref.Version] {
			mismatches = append(mismatches, LockMismatch{
				Kind: ref.Kind, Version: ref.Version,
				Available: availableByKind[ref.Kind], Reason: "blocked",
			})
			continue
		}
		available := availableByKind[ref.Kind]
		found := false
		for _, version := range available {
			if version == ref.Version {
				found = true
				break
			}
		}
		if !found {
			mismatches = append(mismatches, LockMismatch{
				Kind: ref.Kind, Version: ref.Version,
				Available: available, Reason: "missing",
			})
		}
	}
	if len(mismatches) > 0 {
		parts := make([]string, 0, len(mismatches))
		for _, mismatch := range mismatches {
			parts = append(parts, mismatch.Error())
		}
		return mismatches, fmt.Errorf("锁文件无法满足：%s", strings.Join(parts, "；"))
	}
	return nil, nil
}
