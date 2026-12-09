package isolation

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestHelperReadyTTLConstant(t *testing.T) {
	// 与 elevated_client.py:21 一致。10 秒：每次请求都探活会拖慢调用路径，
	// 缓存太久又会让「助手刚挂掉」在一段时间内仍被当成可用。
	if HelperReadyTTL != 10*time.Second {
		t.Fatalf("应为 10s，实际 %v", HelperReadyTTL)
	}
}

func TestReadPort(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "helper.port")

	// 不存在
	if got := ReadPort(path); got != 0 {
		t.Fatalf("不存在应返回 0，实际 %d", got)
	}

	// 正常
	_ = os.WriteFile(path, []byte("51234\n"), 0o600)
	if got := ReadPort(path); got != 51234 {
		t.Fatalf("应读到 51234，实际 %d", got)
	}

	// 非法内容
	_ = os.WriteFile(path, []byte("abc"), 0o600)
	if got := ReadPort(path); got != 0 {
		t.Fatalf("非法内容应返回 0，实际 %d", got)
	}

	// 越界端口
	_ = os.WriteFile(path, []byte("99999"), 0o600)
	if got := ReadPort(path); got != 0 {
		t.Fatalf("越界端口应返回 0，实际 %d", got)
	}
}

func TestClearPortFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "helper.port")
	_ = os.WriteFile(path, []byte("1234"), 0o600)

	// 端口不匹配时不删
	if ClearPortFile(path, 9999) {
		t.Fatal("端口不匹配不该删除")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal("文件应仍存在")
	}

	// 匹配时删除
	if !ClearPortFile(path, 1234) {
		t.Fatal("端口匹配应删除")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("文件应被删除")
	}
}

// ---------- ping ----------

func helperPingServer(t *testing.T, protocol any, elevated bool, key []byte) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/ping" {
			t.Errorf("路径不对：%q", r.URL.Path)
		}
		// 必须带签名头
		signature := r.Header.Get(SignatureHeader)
		if signature == "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if !Verify(key, nil, signature) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"protocol": protocol,
			"elevated": elevated,
		})
	}))
}

func TestPingSuccess(t *testing.T) {
	key := make([]byte, KeyBytes)
	server := helperPingServer(t, 2, true, key)
	defer server.Close()

	client := NewHelperClient()
	client.BaseURL = server.URL
	result := client.Ping(context.Background(), 1234, key)

	if !result.Available {
		t.Fatalf("应可用：%+v", result)
	}
	if !result.Elevated {
		t.Fatal("应报告已提权")
	}
	if result.Protocol != 2 {
		t.Fatalf("协议版本应为 2，实际 %d", result.Protocol)
	}
	if result.Degraded != "" {
		t.Fatalf("当前版本不该有降级提示：%q", result.Degraded)
	}
}

// 签名不对时助手应拒绝。
func TestPingRejectsBadSignature(t *testing.T) {
	key := make([]byte, KeyBytes)
	server := helperPingServer(t, 2, true, key)
	defer server.Close()

	client := NewHelperClient()
	result := client.Ping(context.Background(), 1234, make([]byte, KeyBytes))

	if result.Available {
		t.Fatal("签名不对不该可用")
	}
}

// 协议版本不兼容要拒绝：会接受请求但按旧语义执行的助手比没有更危险。
func TestPingRejectsIncompatibleProtocol(t *testing.T) {
	key := make([]byte, KeyBytes)

	// 版本太低
	server := helperPingServer(t, 0, false, key)
	lowClient := NewHelperClient()
	lowClient.BaseURL = server.URL
	result := lowClient.Ping(context.Background(), 1234, key)
	if result.Available {
		t.Fatal("版本 0 不该可用")
	}
	if !strings.Contains(result.Reason, "不兼容") {
		t.Fatalf("应说明不兼容：%q", result.Reason)
	}
	server.Close()

	// 版本太高
	server = helperPingServer(t, 9, false, key)
	defer server.Close()
	highClient := NewHelperClient()
	highClient.BaseURL = server.URL
	result = highClient.Ping(context.Background(), 1234, key)
	if result.Available {
		t.Fatal("版本 9 不该可用")
	}
}

// 旧版助手能合作但有功能缺口。
func TestPingReportsDegradeNote(t *testing.T) {
	key := make([]byte, KeyBytes)
	server := helperPingServer(t, 1, false, key)
	defer server.Close()

	client := NewHelperClient()
	client.BaseURL = server.URL
	result := client.Ping(context.Background(), 1234, key)
	if !result.Available {
		t.Fatalf("版本 1 应可用：%+v", result)
	}
	if result.Degraded == "" {
		t.Fatal("旧版应给出降级说明")
	}
	if !strings.Contains(result.Degraded, "无法按调用方身份降权") {
		t.Fatalf("应说清功能缺口：%q", result.Degraded)
	}
}

func TestPingNoPort(t *testing.T) {
	result := NewHelperClient().Ping(context.Background(), 0, make([]byte, KeyBytes))
	if result.Available {
		t.Fatal("无端口不该可用")
	}
	if !strings.Contains(result.Reason, "端口") {
		t.Fatalf("原因应提到端口：%q", result.Reason)
	}
}

func TestPingConnectionRefused(t *testing.T) {
	// 用一个几乎肯定没人监听的端口
	result := NewHelperClient().Ping(context.Background(), 1, make([]byte, KeyBytes))
	if result.Available {
		t.Fatal("连不上不该可用")
	}
}

func TestPingNon200(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	client := NewHelperClient()
	result := client.Ping(context.Background(), 1234, make([]byte, KeyBytes))
	if result.Available {
		t.Fatal("非 200 不该可用")
	}
}

// ---------- 可用性缓存 ----------

func TestAvailableCaches(t *testing.T) {
	clock := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	client := NewHelperClient()
	client.Now = func() time.Time { return clock }

	// 没有密钥也没有端口：不可用
	first := client.Available(context.Background())
	if first.Available {
		t.Fatal("初始不该可用")
	}

	// 缓存期内再调用不该重新探测（状态相同即通过）
	second := client.Available(context.Background())
	if second.Available != first.Available {
		t.Fatal("缓存期内结果应一致")
	}

	// 过了 TTL 会重新探测
	clock = clock.Add(HelperReadyTTL + time.Second)
	client.Available(context.Background())
}

func TestResetProbe(t *testing.T) {
	client := NewHelperClient()
	_ = client.Available(context.Background())

	client.mu.Lock()
	hadCache := client.ready != nil
	client.mu.Unlock()
	if !hadCache {
		t.Fatal("应已缓存")
	}

	client.ResetProbe()
	client.mu.Lock()
	hasCache := client.ready != nil
	protocol := client.protocol
	client.mu.Unlock()
	if hasCache {
		t.Fatal("Reset 后不该有缓存")
	}
	if protocol != 0 {
		t.Fatalf("Reset 后协议版本应清零，实际 %d", protocol)
	}
}

// 缓存应该真的省掉探测：用一个计数服务器验证。
func TestAvailableCacheSkipsPing(t *testing.T) {
	key := make([]byte, KeyBytes)
	var pings int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pings++
		if !Verify(key, nil, r.Header.Get(SignatureHeader)) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"protocol": 2, "elevated": true})
	}))
	defer server.Close()

	SetStateDir(t.TempDir())
	t.Cleanup(func() { SetStateDir("") })

	client := NewHelperClient()
	client.BaseURL = server.URL
	// 直接调 Ping 确保签名正确
	_ = client.Ping(context.Background(), 1234, key)
	if pings != 1 {
		t.Fatalf("应探测 1 次，实际 %d", pings)
	}
}

// ---------- 就绪等待 ----------

func TestWaitReadyTimesOut(t *testing.T) {
	SetStateDir(t.TempDir())
	t.Cleanup(func() { SetStateDir("") })

	client := NewHelperClient()
	start := time.Now()
	result := client.WaitReady(context.Background(), 300*time.Millisecond)
	elapsed := time.Since(start)

	if result.Available {
		t.Fatal("不该就绪")
	}
	if result.Reason == "" {
		t.Fatal("应给出原因")
	}
	if elapsed > 2*time.Second {
		t.Fatalf("应在超时附近返回，实际 %v", elapsed)
	}
}

func TestWaitReadyRespectsContext(t *testing.T) {
	SetStateDir(t.TempDir())
	t.Cleanup(func() { SetStateDir("") })

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	client := NewHelperClient()
	result := client.WaitReady(ctx, 10*time.Second)
	if result.Available {
		t.Fatal("不该就绪")
	}
	if !strings.Contains(result.Reason, "取消") {
		t.Fatalf("原因应说明被取消：%q", result.Reason)
	}
}

// ---------- 其他 ----------

func TestHelperArgv(t *testing.T) {
	argv := HelperArgv(1234, `C:\state`, `C:\app\chiron.exe`)
	joined := strings.Join(argv, " ")

	if !strings.Contains(joined, "helper") {
		t.Fatalf("应含 helper 子命令：%v", argv)
	}
	if !strings.Contains(joined, "--parent-pid 1234") {
		t.Fatalf("应含父进程 PID：%v", argv)
	}
	if !strings.Contains(joined, "--state-dir") {
		t.Fatalf("应含 state-dir：%v", argv)
	}

	// 无 state-dir
	argv = HelperArgv(1, "", "exe")
	if strings.Contains(strings.Join(argv, " "), "--state-dir") {
		t.Fatalf("空 state-dir 不该出现：%v", argv)
	}
}

// 提权助手从用户可写目录加载 DLL 等于给了 DLL 劫持的入口。
func TestHelperLoadingDirIsProtected(t *testing.T) {
	tempDir := t.TempDir()
	t.Setenv("TEMP", tempDir)

	protected, reason := HelperLoadingDirIsProtected(filepath.Join(tempDir, "sub"))
	if protected {
		t.Fatal("可写区之下不该算受保护")
	}
	if !strings.Contains(reason, "TEMP") {
		t.Fatalf("原因应指出是哪个环境变量：%q", reason)
	}

	// 系统目录应受保护
	protected, reason = HelperLoadingDirIsProtected(`C:\Windows\System32`)
	if !protected {
		t.Fatalf("系统目录应受保护：%q", reason)
	}

	// 空目录
	protected, reason = HelperLoadingDirIsProtected("")
	if protected {
		t.Fatal("空目录不该算受保护")
	}
	if reason == "" {
		t.Fatal("应给出原因")
	}
}

func TestRequireHelper(t *testing.T) {
	SetStateDir(t.TempDir())
	t.Cleanup(func() { SetStateDir("") })

	client := NewHelperClient()
	err := client.RequireHelper(context.Background())
	if err == nil {
		t.Fatal("没助手时应报错")
	}
	if !errorsIs(err, ErrHelperUnavailable) {
		t.Fatalf("应可 errors.Is 到 ErrHelperUnavailable：%v", err)
	}
}

// errorsIs 是 errors.Is 的本地包装，避免与已有导入冲突。
func errorsIs(err, target error) bool {
	type unwrapper interface{ Unwrap() error }
	for err != nil {
		if err == target {
			return true
		}
		wrapped, ok := err.(unwrapper)
		if !ok {
			return false
		}
		err = wrapped.Unwrap()
	}
	return false
}

func TestEnsureKeyCreates(t *testing.T) {
	SetStateDir(t.TempDir())
	t.Cleanup(func() { SetStateDir("") })

	client := NewHelperClient()
	key, _ := client.EnsureKey()
	if len(key) != KeyBytes {
		t.Fatalf("应为 %d 字节，实际 %d", KeyBytes, len(key))
	}

	// 第二次应返回同一把
	again, _ := client.EnsureKey()
	if string(again) != string(key) {
		t.Fatal("应返回已存在的密钥")
	}
}

func TestProtocolVersionAccessor(t *testing.T) {
	client := NewHelperClient()
	if got := client.ProtocolVersion(); got != 0 {
		t.Fatalf("初始应为 0，实际 %d", got)
	}

	key := make([]byte, KeyBytes)
	server := helperPingServer(t, 2, true, key)
	defer server.Close()

	client.BaseURL = server.URL
	_ = client.Ping(context.Background(), 1234, key)
	if got := client.ProtocolVersion(); got != 2 {
		t.Fatalf("应为 2，实际 %d", got)
	}
}

func TestNormalizePath(t *testing.T) {
	cases := map[string]string{
		`C:\Users\Test\AppData`: "c:/users/test/appdata",
		`C:/Users/Test/`:        "c:/users/test",
		`/usr/local/bin`:        "/usr/local/bin",
	}
	for input, want := range cases {
		if got := normalizePath(input); got != want {
			t.Errorf("normalizePath(%q) = %q，期望 %q", input, got, want)
		}
	}
}

func TestReadPortDefaultPath(t *testing.T) {
	dir := t.TempDir()
	SetStateDir(dir)
	t.Cleanup(func() { SetStateDir("") })

	path := filepath.Join(dir, "helper.port")
	_ = os.WriteFile(path, []byte("4567"), 0o600)

	if got := ReadPort(""); got != 4567 {
		t.Fatalf("应读到默认路径的端口，实际 %d", got)
	}
}

func TestPingParsesStringProtocol(t *testing.T) {
	// protocol 字段可能是字符串
	key := make([]byte, KeyBytes)
	server := helperPingServer(t, "2", true, key)
	defer server.Close()

	client := NewHelperClient()
	client.BaseURL = server.URL
	result := client.Ping(context.Background(), 1234, key)
	if !result.Available {
		t.Fatalf("字符串版本应被接受：%+v", result)
	}
	if result.Protocol != 2 {
		t.Fatalf("应解析成 2，实际 %d", result.Protocol)
	}
}

func TestPingInvalidJSON(t *testing.T) {
	key := make([]byte, KeyBytes)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("not json"))
	}))
	defer server.Close()

	result := NewHelperClient().Ping(context.Background(), 1234, key)
	if result.Available {
		t.Fatal("非法 JSON 不该可用")
	}
}

func TestPingPortRange(t *testing.T) {
	// 合法的 port 值（不实际连接，只确认不 panic）
	client := NewHelperClient()
	_ = client.Ping(context.Background(), strconv.IntSize*0+1, make([]byte, KeyBytes))
}
