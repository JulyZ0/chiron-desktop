package secure

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// testNow 是测试统一的时间基准（2026-01-01T00:00:00Z 之后的某个整分钟）。
var testNow = time.Unix(1767225600, 0) // 2026-01-01T00:00:00Z

// fakeBox 是 secretBox 的内存替身。
//
// 它故意用「SEAL + XOR」而不是明文：测试可以据此断言落盘内容里不含明文，
// 从而验证「没有降级成明文文件」这条硬约束。
type fakeBox struct {
	available   bool
	failEncrypt bool
	failDecrypt bool
}

const fakeBoxPrefix = "SEAL:"

func (b fakeBox) Available() (bool, error) {
	if !b.available {
		return false, nil
	}
	return true, nil
}

func (b fakeBox) Encrypt(plaintext []byte) ([]byte, error) {
	if b.failEncrypt {
		return nil, errSecretBoxDecrypt
	}
	out := make([]byte, 0, len(fakeBoxPrefix)+len(plaintext))
	out = append(out, fakeBoxPrefix...)
	for _, c := range plaintext {
		out = append(out, c^0x5a)
	}
	return out, nil
}

func (b fakeBox) Decrypt(blob []byte) ([]byte, error) {
	if b.failDecrypt {
		return nil, errSecretBoxDecrypt
	}
	if len(blob) < len(fakeBoxPrefix) || string(blob[:len(fakeBoxPrefix)]) != fakeBoxPrefix {
		return nil, errSecretBoxDecrypt
	}
	out := make([]byte, 0, len(blob)-len(fakeBoxPrefix))
	for _, c := range blob[len(fakeBoxPrefix):] {
		out = append(out, c^0x5a)
	}
	return out, nil
}

// fakeHello 是 helloVerifier 的替身。
type fakeHello struct {
	availability    string
	availabilityErr error
	verification    string
	verificationErr error
	verifMessages   []string
}

func (h *fakeHello) CheckAvailability() (string, error) {
	return h.availability, h.availabilityErr
}

func (h *fakeHello) RequestVerification(message string) (string, error) {
	h.verifMessages = append(h.verifMessages, message)
	return h.verification, h.verificationErr
}

// scriptedProbe 是 sessionProbe 的替身：按顺序吐出预设采样。
type scriptedProbe struct {
	snapshots []sessionSnapshot
	index     int
}

func (p *scriptedProbe) Supported() bool { return true }

func (p *scriptedProbe) Snapshot() (sessionSnapshot, error) {
	if p.index >= len(p.snapshots) {
		return sessionSnapshot{}, io.EOF
	}
	snapshot := p.snapshots[p.index]
	p.index++
	return snapshot, nil
}

// testEnv 是最小可用的 secureEnv：临时目录 + 内存加密 + 已通过的闸门。
type testEnv struct {
	env   *secureEnv
	dir   string
	emits []string
	hello *fakeHello
}

func newTestEnv(t *testing.T, opts ...func(*secureEnv)) *testEnv {
	t.Helper()
	dir := t.TempDir()
	hello := &fakeHello{availability: "Available", verification: helloVerified}
	harness := &testEnv{dir: dir, hello: hello}
	env := &secureEnv{
		box:   fakeBox{available: true},
		gate:  newSensitiveGate(discardLogger()),
		log:   discardLogger(),
		clock: func() time.Time { return testNow },
		account: accountVerifier{run: func(parts accountParts, password string) (*logonVerdict, error) {
			if password == "correct-horse" {
				return &logonVerdict{Verified: true}, nil
			}
			return &logonVerdict{Code: accountBadCredential}, nil
		}},
		hello:   hello,
		session: &scriptedProbe{},
		emit: func(name string, _ any) {
			harness.emits = append(harness.emits, name)
		},
		dir: func() (string, error) { return dir, nil },
	}
	for _, opt := range opts {
		opt(env)
	}
	// 源实现里闸门默认是关闭的，测试默认喂一个「加固通过」，
	// 需要验证拒绝路径的用例自己再覆盖。
	env.gate.applyHardenResult(true, "ok", false)
	harness.env = env
	// 环境变量优先于配置文件，测试里必须清空，否则会被开发机环境影响。
	t.Setenv(envDesktopMode, "")
	t.Setenv(envAPIURL, "")
	t.Setenv(envUserData, "")
	t.Setenv(envUserDataDirNam, "")
	return harness
}

func discardLogger() logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// writeConfig 往测试目录写 config.json（模拟 config.cjs 的磁盘形态）。
func (h *testEnv) writeConfig(t *testing.T, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(h.dir, configFileName), []byte(body), 0o600); err != nil {
		t.Fatalf("写 config.json 失败: %v", err)
	}
}

func (h *testEnv) readFile(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(h.dir, name))
	if err != nil {
		t.Fatalf("读 %s 失败: %v", name, err)
	}
	return raw
}

func (h *testEnv) exists(name string) bool {
	_, err := os.Stat(filepath.Join(h.dir, name))
	return err == nil
}

func statFile(h *testEnv, name string) (os.FileInfo, error) {
	return os.Stat(filepath.Join(h.dir, name))
}

func writeFileForTest(h *testEnv, name string, data []byte) error {
	return os.WriteFile(filepath.Join(h.dir, name), data, 0o600)
}

func strPtr(value string) *string { return &value }

// writeFileAt 按绝对路径写文件（含父目录创建）。
func writeFileAt(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

// readFileAt 按绝对路径读文件。
func readFileAt(path string) ([]byte, error) {
	return os.ReadFile(path)
}

// statFileAt 按绝对路径取文件信息。
func statFileAt(path string) (os.FileInfo, error) { return os.Stat(path) }
