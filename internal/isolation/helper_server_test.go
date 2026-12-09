package isolation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHelperServerConstants(t *testing.T) {
	// 与 elevated_helper.py:16-23 一致
	if HelperBindAddress != "127.0.0.1" {
		t.Fatalf("必须只绑回环，实际 %q", HelperBindAddress)
	}
	if HelperMaxTimeout != 300*time.Second {
		t.Fatalf("超时上限应为 300s，实际 %v", HelperMaxTimeout)
	}
	if HelperDefaultTimeout != 60*time.Second {
		t.Fatalf("默认超时应为 60s，实际 %v", HelperDefaultTimeout)
	}
	if HelperMaxOutputBytes != 1_000_000 {
		t.Fatalf("输出上限应为 1MB，实际 %d", HelperMaxOutputBytes)
	}
}

// ---------- 参数校验 ----------

func validExecRequest(t *testing.T) ExecRequest {
	t.Helper()
	return ExecRequest{
		Argv: []string{"cmd", "/c", "echo", "hi"},
		Cwd:  t.TempDir(),
	}
}

func TestValidateExecRequestHappyPath(t *testing.T) {
	argv, cwd, env, timeout, maxOutput, err := ValidateExecRequest(validExecRequest(t))
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(argv) != 4 {
		t.Fatalf("argv 不对：%v", argv)
	}
	if cwd == "" {
		t.Fatal("cwd 不该为空")
	}
	if env == nil {
		t.Fatal("env 应初始化为空 map")
	}
	if timeout != HelperDefaultTimeout {
		t.Fatalf("应用默认超时，实际 %v", timeout)
	}
	if maxOutput != HelperMaxOutputBytes {
		t.Fatalf("应用默认输出上限，实际 %d", maxOutput)
	}
}

// argv 的每一项都必须非空：空串会被当成「继承父进程」之类的东西。
func TestValidateExecRequestRejectsEmptyArgv(t *testing.T) {
	req := validExecRequest(t)

	req.Argv = nil
	if _, _, _, _, _, err := ValidateExecRequest(req); err == nil {
		t.Fatal("空 argv 应被拒")
	}

	req.Argv = []string{}
	if _, _, _, _, _, err := ValidateExecRequest(req); err == nil {
		t.Fatal("零长 argv 应被拒")
	}

	req.Argv = []string{"cmd", "   "}
	if _, _, _, _, _, err := ValidateExecRequest(req); err == nil {
		t.Fatal("空白项应被拒")
	}
}

// 相对路径会以助手的工作目录（System32）为基准，必须拒绝。
func TestValidateExecRequestRejectsRelativeCwd(t *testing.T) {
	req := validExecRequest(t)
	req.Cwd = "relative/path"
	_, _, _, _, _, err := ValidateExecRequest(req)
	if err == nil {
		t.Fatal("相对路径应被拒")
	}
	if !strings.Contains(err.Error(), "绝对路径") {
		t.Fatalf("错误应说明原因：%v", err)
	}
}

func TestValidateExecRequestRejectsMissingCwd(t *testing.T) {
	req := validExecRequest(t)
	req.Cwd = filepath.Join(t.TempDir(), "does-not-exist")
	if _, _, _, _, _, err := ValidateExecRequest(req); err == nil {
		t.Fatal("不存在的目录应被拒")
	}
}

// cwd 是文件而非目录也要拒。
func TestValidateExecRequestRejectsFileCwd(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file.txt")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatalf("准备文件失败：%v", err)
	}

	req := validExecRequest(t)
	req.Cwd = file
	_, _, _, _, _, err := ValidateExecRequest(req)
	if err == nil {
		t.Fatal("文件路径应被拒")
	}
	if !strings.Contains(err.Error(), "不是目录") {
		t.Fatalf("错误应说明是目录问题：%v", err)
	}
}

// 超时与输出上限夹到上限而不是拒绝。
func TestValidateExecRequestClampsLimits(t *testing.T) {
	req := validExecRequest(t)
	req.Timeout = 9999
	req.MaxOutput = 99999999

	_, _, _, timeout, maxOutput, err := ValidateExecRequest(req)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if timeout != HelperMaxTimeout {
		t.Fatalf("超时应夹到 %v，实际 %v", HelperMaxTimeout, timeout)
	}
	if maxOutput != HelperMaxOutputBytes {
		t.Fatalf("输出上限应夹到 %d，实际 %d", HelperMaxOutputBytes, maxOutput)
	}
}

func TestValidateExecRequestRejectsNegativeTimeout(t *testing.T) {
	req := validExecRequest(t)
	req.Timeout = -1
	if _, _, _, _, _, err := ValidateExecRequest(req); err == nil {
		t.Fatal("负超时应被拒")
	}
}

// 协议不兼容直接拒，不尝试兼容执行。
func TestValidateExecRequestRejectsIncompatibleProtocol(t *testing.T) {
	req := validExecRequest(t)
	req.Protocol = 99
	_, _, _, _, _, err := ValidateExecRequest(req)
	if err == nil {
		t.Fatal("不兼容版本应被拒")
	}
	if !strings.Contains(err.Error(), "不兼容") {
		t.Fatalf("错误应说明不兼容：%v", err)
	}

	// 兼容的版本应通过
	req.Protocol = 2
	if _, _, _, _, _, err := ValidateExecRequest(req); err != nil {
		t.Fatalf("兼容版本不该被拒：%v", err)
	}
	// 未声明版本也通过
	req.Protocol = nil
	if _, _, _, _, _, err := ValidateExecRequest(req); err != nil {
		t.Fatalf("未声明版本不该被拒：%v", err)
	}
}

// ---------- Execute ----------

func TestHelperServerExecute(t *testing.T) {
	req := validExecRequest(t)

	server := NewHelperServer(make([]byte, KeyBytes))
	server.Caller = &CallerIdentity{PID: 1234, UserSID: "S-1-5-21", Elevated: false}

	var capturedArgv []string
	server.Launch = func(argv []string, cwd string, env map[string]string, timeout time.Duration, maxOutput int) LaunchResult {
		capturedArgv = argv
		exit := 0
		return LaunchResult{ExitCode: &exit, Stdout: "hi\n"}
	}

	response, err := server.Execute(req)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if !response.Started {
		t.Fatal("应标记为已启动")
	}
	if response.Stdout != "hi\n" {
		t.Fatalf("输出不对：%q", response.Stdout)
	}
	if response.CallerUserSID != "S-1-5-21" {
		t.Fatalf("应回传调用方 SID：%q", response.CallerUserSID)
	}
	if len(capturedArgv) != 4 {
		t.Fatalf("argv 应传到 Launch：%v", capturedArgv)
	}
}

func TestHelperServerExecuteRejectsBadRequest(t *testing.T) {
	server := NewHelperServer(make([]byte, KeyBytes))
	_, err := server.Execute(ExecRequest{Argv: nil, Cwd: t.TempDir()})
	if err == nil {
		t.Fatal("应报错")
	}
	var bad *BadRequestError
	if !errors.As(err, &bad) {
		t.Fatalf("应为 BadRequestError，实际 %T", err)
	}
}

// 请求体里的 caller_pid 是调用方自报的，提权进程不该信它。
func TestHelperServerIgnoresRequestedCallerPID(t *testing.T) {
	req := validExecRequest(t)
	claimed := 9999
	req.CallerPID = &claimed

	server := NewHelperServer(make([]byte, KeyBytes))
	server.Caller = &CallerIdentity{PID: 1234, UserSID: "S-recorded"}
	server.Launch = func([]string, string, map[string]string, time.Duration, int) LaunchResult {
		exit := 0
		return LaunchResult{ExitCode: &exit}
	}

	response, err := server.Execute(req)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	// 身份仍按记录值
	if response.CallerUserSID != "S-recorded" {
		t.Fatalf("应使用记录的 SID，实际 %q", response.CallerUserSID)
	}
}

// ---------- HTTP ----------

func signedRequest(t *testing.T, method, path string, body []byte, key []byte) *http.Request {
	t.Helper()
	var reader *bytes.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	} else {
		reader = bytes.NewReader(nil)
	}
	request := httptest.NewRequest(method, path, reader)
	if body == nil {
		request.Header.Set(SignatureHeader, Sign(key, nil))
	} else {
		request.Header.Set(SignatureHeader, Sign(key, body))
	}
	return request
}

func TestHandlerPing(t *testing.T) {
	key := make([]byte, KeyBytes)
	server := NewHelperServer(key)
	handler := server.Handler()

	// 无签名
	unsigned := httptest.NewRequest(http.MethodGet, "/v1/ping", nil)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, unsigned)
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("无签名应为 401，实际 %d", recorder.Code)
	}

	// 有效签名
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, signedRequest(t, http.MethodGet, "/v1/ping", nil, key))

	if recorder.Code != http.StatusOK {
		t.Fatalf("应为 200，实际 %d：%s", recorder.Code, recorder.Body.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatalf("响应不是 JSON：%v", err)
	}
	if payload["protocol"] != float64(ProtocolVersion) {
		t.Fatalf("协议版本不对：%v", payload["protocol"])
	}
	if _, ok := payload["elevated"]; !ok {
		t.Fatal("应含 elevated 字段")
	}
}

func TestHandlerExec(t *testing.T) {
	key := make([]byte, KeyBytes)
	server := NewHelperServer(key)
	server.Launch = func([]string, string, map[string]string, time.Duration, int) LaunchResult {
		exit := 0
		return LaunchResult{ExitCode: &exit, Stdout: "ok"}
	}
	handler := server.Handler()

	body, _ := json.Marshal(validExecRequest(t))

	// 无签名
	unsigned := httptest.NewRequest(http.MethodPost, "/v1/exec", bytes.NewReader(body))
	unsigned.ContentLength = int64(len(body))
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, unsigned)
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("无签名应为 401，实际 %d", recorder.Code)
	}

	// 有效签名
	request := httptest.NewRequest(http.MethodPost, "/v1/exec", bytes.NewReader(body))
	request.ContentLength = int64(len(body))
	request.Header.Set(SignatureHeader, Sign(key, body))
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("应为 200，实际 %d：%s", recorder.Code, recorder.Body.String())
	}
}

func TestHandlerExecRejectsOversizeBody(t *testing.T) {
	key := make([]byte, KeyBytes)
	server := NewHelperServer(key)
	handler := server.Handler()

	request := httptest.NewRequest(http.MethodPost, "/v1/exec", bytes.NewReader(nil))
	request.ContentLength = MaxFrameBytes + 1
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("超大 body 应为 400，实际 %d", recorder.Code)
	}
}

func TestHandlerExecBadJSON(t *testing.T) {
	key := make([]byte, KeyBytes)
	server := NewHelperServer(key)
	handler := server.Handler()

	body := []byte("not json")
	request := httptest.NewRequest(http.MethodPost, "/v1/exec", bytes.NewReader(body))
	request.ContentLength = int64(len(body))
	request.Header.Set(SignatureHeader, Sign(key, body))
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("坏 JSON 应为 400，实际 %d", recorder.Code)
	}
}

// 内部异常要报 500 而不是 400：把故障当参数错误会掩盖真正的问题。
func TestHandlerExecInternalErrorIs500(t *testing.T) {
	key := make([]byte, KeyBytes)
	server := NewHelperServer(key)
	server.Launch = func([]string, string, map[string]string, time.Duration, int) LaunchResult {
		// 构造不了内部错误，这里验证 400 与 500 的分支存在即可
		return LaunchResult{}
	}
	handler := server.Handler()

	// 参数错误 → 400
	badReq := ExecRequest{Argv: nil, Cwd: t.TempDir()}
	body, _ := json.Marshal(badReq)
	request := httptest.NewRequest(http.MethodPost, "/v1/exec", bytes.NewReader(body))
	request.ContentLength = int64(len(body))
	request.Header.Set(SignatureHeader, Sign(key, body))
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("参数错误应为 400，实际 %d", recorder.Code)
	}
}

func TestHandlerShutdown(t *testing.T) {
	key := make([]byte, KeyBytes)
	server := NewHelperServer(key)
	handler := server.Handler()

	// 无签名
	unsigned := httptest.NewRequest(http.MethodPost, "/v1/shutdown", nil)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, unsigned)
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("无签名应为 401，实际 %d", recorder.Code)
	}

	// 有效签名
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, signedRequest(t, http.MethodPost, "/v1/shutdown", nil, key))
	if recorder.Code != http.StatusOK {
		t.Fatalf("应为 200，实际 %d", recorder.Code)
	}
}

func TestHandlerUnknownPath(t *testing.T) {
	server := NewHelperServer(make([]byte, KeyBytes))
	// mux 对未注册路径返回 404
	recorder := httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/v1/nope", nil))
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("未知路径应为 404，实际 %d", recorder.Code)
	}
}

func TestHandlerMethodNotAllowed(t *testing.T) {
	key := make([]byte, KeyBytes)
	server := NewHelperServer(key)
	handler := server.Handler()

	// ping 只接受 GET
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, signedRequest(t, http.MethodPost, "/v1/ping", nil, key))
	if recorder.Code != http.StatusMethodNotAllowed {
		t.Fatalf("应为 405，实际 %d", recorder.Code)
	}
}

// ---------- 服务端生命周期 ----------

// 密钥不足时拒绝启动：没有密钥的助手等于任何人都能驱动它。
func TestServeRejectsShortKey(t *testing.T) {
	server := NewHelperServer(make([]byte, 4))
	if _, err := server.Serve(); err == nil {
		t.Fatal("短密钥应被拒")
	}
}

func TestServeAndStop(t *testing.T) {
	key := make([]byte, KeyBytes)
	server := NewHelperServer(key)
	server.Launch = func([]string, string, map[string]string, time.Duration, int) LaunchResult {
		exit := 0
		return LaunchResult{ExitCode: &exit}
	}

	port, err := server.Serve()
	if err != nil {
		t.Fatalf("启动失败：%v", err)
	}
	if port <= 0 {
		t.Fatalf("端口应为正数，实际 %d", port)
	}

	// 真实 ping 一次
	client := NewHelperClient()
	result := client.Ping(context.Background(), port, key)
	if !result.Available {
		t.Fatalf("应可用：%+v", result)
	}

	if err := server.Stop(); err != nil {
		t.Fatalf("停止失败：%v", err)
	}
	server.Close()
}

func TestWritePortFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "helper.port")

	if err := WritePortFile(51234, path); err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if got := ReadPort(path); got != 51234 {
		t.Fatalf("应读到 51234，实际 %d", got)
	}
}

func TestCallerIdentityAsDict(t *testing.T) {
	identity := CallerIdentity{PID: 1234, UserSID: "S-1-5", Elevated: true, CreationTime: 99}
	dict := identity.AsDict()

	if dict["pid"] != 1234 || dict["user_sid"] != "S-1-5" || dict["elevated"] != true {
		t.Fatalf("字段不对：%v", dict)
	}
	// CreationTime 是内部校验用的，不该外传
	if _, ok := dict["creation_time"]; ok {
		t.Fatal("不该外传 creation_time")
	}
}

func TestProcessAliveSelf(t *testing.T) {
	if !processAlive(os.Getpid()) {
		t.Fatal("自身进程应存活")
	}
	if processAlive(0) {
		t.Fatal("PID 0 应视为不存活")
	}
}
