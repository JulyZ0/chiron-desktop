package stack

import (
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
)

// EnsureAppSecret 对应 main.cjs:949 的 ensureAppSecret。
//
// 读 <dataDir>/auth/app-secret；不存在或短于 32 字符就生成 32 字节随机 hex（64 字符）
// 并落盘 0600。落盘失败只记警告、仍返回本次生成的 secret —— 与源实现一致，
// 因为内存里的值够本次启动用，落盘失败只影响下次复用。
//
// 为什么必须有它：引擎在启动时校验 APP_SECRET 长度（< 32 直接拒绝启动），
// 而 stack 自己不会生成。P2 移植时漏了这一步，症状是
// 「python-engine 未能启动（env-failed）：APP_SECRET 至少需要 32 个字符，当前 0 个」。
func EnsureAppSecret(dataDir string) (string, error) {
	file := filepath.Join(dataDir, "auth", "app-secret")
	if raw, err := os.ReadFile(file); err == nil {
		if existing := strings.TrimSpace(string(raw)); len(existing) >= AppSecretMinLength {
			return existing, nil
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
	if err := os.WriteFile(file, []byte(secret), 0o600); err != nil {
		return secret, err
	}
	return secret, nil
}
