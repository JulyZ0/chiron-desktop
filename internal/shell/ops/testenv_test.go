package ops

// testenv_test.go：本组的测试替身。
//
// 所有用例都在 tempdir 里跑：不碰真实 userData、不发网络请求、不重启进程、
// 不弹身份确认。擦除流程的闸门用 fakeConfirm 替换（生产路径固定是
// secure.ConfirmSensitiveAction，见 opsEnv.confirm 的注释）。

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/shell/secure"
)

// newTestEnv 造一个隔离的 opsEnv：tempdir + 固定时钟 + 指定版本与打包态。
func newTestEnv(t *testing.T, version string, packaged bool) *opsEnv {
	t.Helper()
	dir := t.TempDir()
	at := time.Date(2026, 12, 9, 4, 0, 0, 0, time.UTC)
	return &opsEnv{
		log:      testLogger(t),
		now:      func() time.Time { return at },
		dir:      func() (string, error) { return dir, nil },
		version:  func() string { return version },
		packaged: func() bool { return packaged },
	}
}

// refuseConfirm 是「闸门拒绝」的替身。
func refuseConfirm(reason, message string) func(string, string) secure.HelloConfirmResult {
	return func(string, string) secure.HelloConfirmResult {
		return secure.HelloConfirmResult{OK: false, Reason: reason, Message: message}
	}
}

// approveConfirm 是「闸门通过」的替身（只在测试里出现）。
func approveConfirm() func(string, string) secure.HelloConfirmResult {
	return func(string, string) secure.HelloConfirmResult {
		return secure.HelloConfirmResult{OK: true, Verified: true, Reason: "verified"}
	}
}

// writeFile 在目录下写一个文件（自动建父目录）。
func writeFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("建目录失败 %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("写文件失败 %s: %v", path, err)
	}
	return path
}

// exists 判断路径是否存在。
func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
