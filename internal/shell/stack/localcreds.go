package stack

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/shell/secure"
)

// 本地凭据的落盘与保护。
//
// 分两类：
//
//	APP_SECRET（根密钥）  必须用户作用域加密（Windows: DPAPI）。它签发令牌，
//	                      明文落盘等于把所有人的会话交出去。
//	PG / Redis 口令       本地服务口令，6 位以上的随机 hex，0600 文件。
//	                      它们只对本机 loopback 有用，且服务端只监听 127.0.0.1。
//
// Windows 上 0600 不会映射成 ACL，所以第一类**只**认 DPAPI 密文；
// 读不出（换用户/换机器）就重建，绝不回退明文。

// appSecretFilePrefix 标记 DPAPI 密文。前缀让旧明文文件可识别，
// 也避免把任意二进制误当密文解密。
const appSecretFilePrefix = "chiron-dpapi:v1:"

// EnsureAppSecret 对应 main.cjs:949 的 ensureAppSecret。
//
// 读 <dataDir>/auth/app-secret；不存在或短于 32 字符就生成 32 字节随机 hex（64 字符）
// 并落盘。Windows 上落盘的是 DPAPI 密文；其他平台 0600 明文（无系统凭据库）。
//
// 落盘失败只记警告、仍返回本次生成的 secret —— 与源实现一致，
// 因为内存里的值够本次启动用，落盘失败只影响下次复用。
func EnsureAppSecret(dataDir string) (string, error) {
	file := filepath.Join(dataDir, "auth", "app-secret")
	if raw, err := os.ReadFile(file); err == nil {
		if secret, ok := decodeAppSecret(file, raw); ok && len(secret) >= AppSecretMinLength {
			return secret, nil
		}
	}

	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	secret := hex.EncodeToString(buf)

	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return secret, err
	}
	if err := writeAppSecret(file, secret); err != nil {
		return secret, err
	}
	return secret, nil
}

// decodeAppSecret 解析落盘内容：优先 DPAPI 密文，其次兼容旧明文。
func decodeAppSecret(file string, raw []byte) (string, bool) {
	text := strings.TrimSpace(string(raw))
	if strings.HasPrefix(text, appSecretFilePrefix) {
		blob, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(text, appSecretFilePrefix))
		if err != nil {
			return "", false
		}
		plain, err := secure.DecryptForUser(blob)
		if err != nil {
			return "", false
		}
		return strings.TrimSpace(string(plain)), true
	}
	// 旧版本写的是明文：认出来并立刻升级成密文。
	if text != "" {
		if err := writeAppSecret(file, text); err != nil {
			// 升级失败不影响本次使用；下次启动再试。
			_ = err
		}
		return text, true
	}
	return "", false
}

// writeAppSecret 把 secret 加密落盘。
//
// Windows 上加密失败必须返回错误（fail-closed）：明文写下去就再也收不回来。
// 其他平台没有可用后端，退回 0600 明文（与改造前一致）。
func writeAppSecret(file, secret string) error {
	blob, err := secure.EncryptForUser([]byte(secret))
	if err != nil {
		if runtime.GOOS == "windows" {
			return err
		}
		return os.WriteFile(file, []byte(secret), 0o600)
	}
	encoded := appSecretFilePrefix + base64.StdEncoding.EncodeToString(blob)
	return os.WriteFile(file, []byte(encoded), 0o600)
}

// ---------- PG / Redis 本地口令 ----------

// LocalPGPasswordPath 是 PG 超级用户口令文件。
//
// 刻意**不放在 pg 数据目录里**：initdb 要求目标目录为空，把口令文件
// 放进去会让首次初始化失败。
func LocalPGPasswordPath(userDataDir string) string {
	return filepath.Join(userDataDir, "local", "pg-password")
}

// LocalRedisPasswordPath 是 Redis requirepass 口令文件。
func LocalRedisPasswordPath(userDataDir string) string {
	return filepath.Join(userDataDir, "local", "redis-password")
}

// EnsureLocalPassword 读取或生成一个 32 字节随机 hex 口令（64 字符），0600 落盘。
//
// 口令只含 hex 字符：initdb 的 pwfile、redis.conf 的 requirepass、
// DSN 的 URL 都不需要再转义。
func EnsureLocalPassword(file string) (string, error) {
	if raw, err := os.ReadFile(file); err == nil {
		if existing := strings.TrimSpace(string(raw)); len(existing) >= 32 {
			return existing, nil
		}
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	password := hex.EncodeToString(buf)
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return "", err
	}
	if err := os.WriteFile(file, []byte(password), 0o600); err != nil {
		return "", err
	}
	return password, nil
}

// WritePGPasswordFile 为 initdb --pwfile 写一个临时明文文件，返回路径。
// 调用方必须在 initdb 结束后删除它。
func WritePGPasswordFile(dir, password string) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	file, err := os.CreateTemp(dir, "pg-pw-*")
	if err != nil {
		return "", err
	}
	path := file.Name()
	if _, err := file.WriteString(password + "\n"); err != nil {
		_ = file.Close()
		_ = os.Remove(path)
		return "", err
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return path, nil
}

// errPGPasswordLost 表示"连接成功建立、但服务端拒绝了我们的口令"。
//
// 措辞刻意不把"删数据目录"放在首位：那会丢掉全部本地会话，应当是最后手段。
var errPGPasswordLost = errors.New(
	"本地 PostgreSQL 已收紧认证（scram-sha-256），但 local/pg-password 与库里的口令不一致。" +
		"请先恢复该口令文件（备份或上次安装目录里的副本）；" +
		"只有在确认本地数据可以放弃时，才删除 local/pg 数据目录重建——那会丢掉全部本地会话")
