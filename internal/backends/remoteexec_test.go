package backends

import (
	"errors"
	"strings"
	"sync"
	"testing"
)

func TestRemoteExecConstants(t *testing.T) {
	if RemoteExecRunPath != "/v1/internal/exec/run" {
		t.Fatalf("执行路径不对：%q", RemoteExecRunPath)
	}
	if RemoteExecHealthPath != "/v1/internal/exec/health" {
		t.Fatalf("健康路径不对：%q", RemoteExecHealthPath)
	}
	if RemoteExecDefaultTimeoutSeconds != 60.0 {
		t.Fatalf("默认超时不对：%v", RemoteExecDefaultTimeoutSeconds)
	}
	if RemoteExecAnyTenant != "*" {
		t.Fatalf("通配符不对：%q", RemoteExecAnyTenant)
	}
	if RemoteExecOptOutEnv != "SANDBOX_BACKEND" {
		t.Fatalf("退出开关名不对：%q", RemoteExecOptOutEnv)
	}
}

// ---------- 分流决策 ----------

// **没有地址不分流**。
func TestShouldUseServiceNoURL(t *testing.T) {
	backend := NewRemoteExecBackend(&fakeExecBackend{}, RemoteExecOptions{
		URL:     "",
		Tenants: []string{"t1"},
	}, nil, nil)

	if backend.ShouldUseService(nil) {
		t.Fatal("无地址不该分流")
	}
}

// **空租户集合表示全部**。
func TestShouldUseServiceEmptyTenants(t *testing.T) {
	backend := NewRemoteExecBackend(&fakeExecBackend{}, RemoteExecOptions{
		URL: "http://sandbox",
	}, nil, nil)

	if !backend.ShouldUseService(nil) {
		t.Fatal("空集合应表示全部")
	}
}

// **`*` 通配符也表示全部**。
func TestShouldUseServiceAnyTenant(t *testing.T) {
	backend := NewRemoteExecBackend(&fakeExecBackend{}, RemoteExecOptions{
		URL:     "http://sandbox",
		Tenants: []string{RemoteExecAnyTenant},
	}, nil, nil)

	if !backend.ShouldUseService(nil) {
		t.Fatal("`*` 应表示全部")
	}

	// 混合：有 `*` 就是全部
	backend = NewRemoteExecBackend(&fakeExecBackend{}, RemoteExecOptions{
		URL:     "http://sandbox",
		Tenants: []string{"t1", RemoteExecAnyTenant},
	}, nil, nil)
	if !backend.ShouldUseService(nil) {
		t.Fatal("含 `*` 应表示全部")
	}
}

// **只有集合里的非空租户才分流**。
func TestShouldUseServiceTenantList(t *testing.T) {
	backend := NewRemoteExecBackend(&fakeExecBackend{}, RemoteExecOptions{
		URL:     "http://sandbox",
		Tenants: []string{"t1", "t2"},
	}, nil, nil)

	// 显式指定
	one := "t1"
	if !backend.ShouldUseService(&one) {
		t.Fatal("t1 应分流")
	}
	two := "t2"
	if !backend.ShouldUseService(&two) {
		t.Fatal("t2 应分流")
	}

	// 不在集合
	other := "t3"
	if backend.ShouldUseService(&other) {
		t.Fatal("t3 不该分流")
	}

	// **空租户不分流**
	empty := ""
	if backend.ShouldUseService(&empty) {
		t.Fatal("空租户不该分流")
	}
}

// 从身份函数取租户。
func TestShouldUseServiceIdentity(t *testing.T) {
	backend := NewRemoteExecBackend(&fakeExecBackend{}, RemoteExecOptions{
		URL:     "http://sandbox",
		Tenants: []string{"t1"},
	}, nil, func() (string, string, string) { return "t1", "u1", "s1" })

	if !backend.ShouldUseService(nil) {
		t.Fatal("应从身份取到 t1")
	}

	// 身份返回空
	anon := NewRemoteExecBackend(&fakeExecBackend{}, RemoteExecOptions{
		URL:     "http://sandbox",
		Tenants: []string{"t1"},
	}, nil, func() (string, string, string) { return "", "", "" })
	if anon.ShouldUseService(nil) {
		t.Fatal("空身份不该分流")
	}
}

// 租户列表去空白与空项。
func TestRemoteExecTenantNormalization(t *testing.T) {
	backend := NewRemoteExecBackend(&fakeExecBackend{}, RemoteExecOptions{
		URL:     "http://sandbox",
		Tenants: []string{"  t1  ", "", "   ", "t2"},
	}, nil, nil)

	one := "t1"
	if !backend.ShouldUseService(&one) {
		t.Fatal("应去空白")
	}
	two := "t2"
	if !backend.ShouldUseService(&two) {
		t.Fatal("t2 应保留")
	}
}

// ---------- 执行分流 ----------

// 不分流时走内层。
func TestRemoteExecFallsToInner(t *testing.T) {
	inner := &fakeExecBackend{result: ExecuteResult{Output: "inner", HasExitCode: true}}
	backend := NewRemoteExecBackend(inner, RemoteExecOptions{URL: ""}, nil, nil)

	result := backend.Execute("ls", 0)

	if result.Output != "inner" {
		t.Fatalf("应走内层：%q", result.Output)
	}
}

// 分流时走远程。
func TestRemoteExecUsesService(t *testing.T) {
	inner := &fakeExecBackend{result: ExecuteResult{Output: "inner"}}

	var capturedPath string
	var capturedPayload map[string]any
	call := func(path string, payload map[string]any, headers map[string]string,
		timeout float64) (int, map[string]any, error) {
		capturedPath = path
		capturedPayload = payload
		return 200, map[string]any{
			"stdout": "remote-out", "stderr": "remote-err", "exit_code": 0,
		}, nil
	}

	backend := NewRemoteExecBackend(inner, RemoteExecOptions{
		URL:   "http://sandbox/",
		Token: "secret",
	}, call, func() (string, string, string) { return "t1", "u1", "s1" })

	result := backend.Execute("echo hi", 30)

	if result.HasError() {
		t.Fatalf("不该报错：%q", result.Error)
	}
	// **stdout 与 stderr 拼接**
	if result.Output != "remote-outremote-err" {
		t.Fatalf("输出不对：%q", result.Output)
	}
	if !result.HasExitCode || result.ExitCode != 0 {
		t.Fatalf("退出码不对：%+v", result)
	}

	// 路径正确
	if capturedPath != RemoteExecRunPath {
		t.Fatalf("路径不对：%q", capturedPath)
	}
	// 载荷含身份
	if capturedPayload["tenant_id"] != "t1" {
		t.Fatalf("载荷租户不对：%v", capturedPayload)
	}
	if capturedPayload["command"] != "echo hi" {
		t.Fatalf("载荷命令不对：%v", capturedPayload)
	}
}

// **五道失败路径都拒绝回退**。
func TestRemoteExecUnavailable(t *testing.T) {
	cases := []struct {
		name string
		call RemoteExecRemoteCall
	}{
		{
			name: "未配置",
			call: nil,
		},
		{
			name: "连接失败",
			call: func(string, map[string]any, map[string]string, float64) (int, map[string]any, error) {
				return 0, nil, errors.New("connection refused")
			},
		},
		{
			name: "非 200",
			call: func(string, map[string]any, map[string]string, float64) (int, map[string]any, error) {
				return 500, map[string]any{"error": "boom"}, nil
			},
		},
		{
			name: "响应为空",
			call: func(string, map[string]any, map[string]string, float64) (int, map[string]any, error) {
				return 200, nil, nil
			},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			inner := &fakeExecBackend{result: ExecuteResult{Output: "SHOULD NOT BE USED"}}
			backend := NewRemoteExecBackend(inner, RemoteExecOptions{
				URL: "http://sandbox",
			}, c.call, nil)

			result := backend.Execute("ls", 0)

			// **必须报错**
			if !result.HasError() {
				t.Fatal("应报错")
			}
			// **不该回退到内层**
			if result.Output == "SHOULD NOT BE USED" {
				t.Fatal("不该回退到进程内执行")
			}
			if !strings.Contains(result.Error, "sandbox service unavailable") {
				t.Fatalf("错误不对：%q", result.Error)
			}
			// **应指路退出开关**
			if !strings.Contains(result.Error, RemoteExecOptOutEnv) {
				t.Fatalf("应指路退出开关：%q", result.Error)
			}
			if !strings.Contains(result.Error, "refusing to fall back") {
				t.Fatalf("应说明拒绝回退：%q", result.Error)
			}
		})
	}
}

// 超时归一。
func TestRemoteExecTimeout(t *testing.T) {
	var captured float64
	call := func(_ string, _ map[string]any, _ map[string]string, timeout float64) (
		int, map[string]any, error) {
		captured = timeout
		return 200, map[string]any{}, nil
	}

	backend := NewRemoteExecBackend(&fakeExecBackend{}, RemoteExecOptions{
		URL:            "http://sandbox",
		TimeoutSeconds: 90,
	}, call, nil)

	// **非正值用默认**
	backend.Execute("ls", 0)
	if captured != 90 {
		t.Fatalf("应用配置超时：%v", captured)
	}

	// 显式值优先
	backend.Execute("ls", 15)
	if captured != 15 {
		t.Fatalf("应用显式超时：%v", captured)
	}

	// 配置也为零时用常量
	noTimeout := NewRemoteExecBackend(&fakeExecBackend{}, RemoteExecOptions{
		URL: "http://sandbox",
	}, call, nil)
	noTimeout.Execute("ls", 0)
	if captured != RemoteExecDefaultTimeoutSeconds {
		t.Fatalf("应用默认：%v", captured)
	}
}

// 退出码类型判断。
func TestRemoteExecExitCode(t *testing.T) {
	// 缺失退出码
	call := func(string, map[string]any, map[string]string, float64) (int, map[string]any, error) {
		return 200, map[string]any{"stdout": "x"}, nil
	}
	backend := NewRemoteExecBackend(&fakeExecBackend{}, RemoteExecOptions{
		URL: "http://sandbox",
	}, call, nil)

	result := backend.Execute("ls", 0)
	if result.HasExitCode {
		t.Fatal("不该有退出码")
	}

	// **非整数退出码也当作没有**
	call = func(string, map[string]any, map[string]string, float64) (int, map[string]any, error) {
		return 200, map[string]any{"exit_code": "abc"}, nil
	}
	backend = NewRemoteExecBackend(&fakeExecBackend{}, RemoteExecOptions{
		URL: "http://sandbox",
	}, call, nil)
	result = backend.Execute("ls", 0)
	if result.HasExitCode {
		t.Fatal("非整数不该有退出码")
	}

	// 浮点整数可用
	call = func(string, map[string]any, map[string]string, float64) (int, map[string]any, error) {
		return 200, map[string]any{"exit_code": float64(3)}, nil
	}
	backend = NewRemoteExecBackend(&fakeExecBackend{}, RemoteExecOptions{
		URL: "http://sandbox",
	}, call, nil)
	result = backend.Execute("ls", 0)
	if !result.HasExitCode || result.ExitCode != 3 {
		t.Fatalf("应用浮点整数：%+v", result)
	}
}

// 截断标记透传。
func TestRemoteExecTruncated(t *testing.T) {
	call := func(string, map[string]any, map[string]string, float64) (int, map[string]any, error) {
		return 200, map[string]any{"truncated": true}, nil
	}
	backend := NewRemoteExecBackend(&fakeExecBackend{}, RemoteExecOptions{
		URL: "http://sandbox",
	}, call, nil)

	result := backend.Execute("ls", 0)

	if !result.Truncated {
		t.Fatal("应透传截断")
	}
}

// ---------- 并发限制 ----------

// **并发上限生效**。
func TestRemoteExecConcurrency(t *testing.T) {
	var mu sync.Mutex
	active := 0
	maxSeen := 0

	call := func(string, map[string]any, map[string]string, float64) (int, map[string]any, error) {
		mu.Lock()
		active++
		if active > maxSeen {
			maxSeen = active
		}
		mu.Unlock()

		// 短暂占用
		for i := 0; i < 1000; i++ {
			_ = i
		}

		mu.Lock()
		active--
		mu.Unlock()
		return 200, map[string]any{}, nil
	}

	backend := NewRemoteExecBackend(&fakeExecBackend{}, RemoteExecOptions{
		URL:            "http://sandbox",
		MaxConcurrency: 2,
	}, call, nil)

	var group sync.WaitGroup
	for i := 0; i < 20; i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			backend.Execute("ls", 0)
		}()
	}
	group.Wait()

	if maxSeen > 2 {
		t.Fatalf("并发不该超过 2：%d", maxSeen)
	}
}

// ---------- 委托 ----------

// **文件操作全部委托内层**。
func TestRemoteExecDelegatesFileOps(t *testing.T) {
	recorder := &recordingBackend{}
	backend := NewRemoteExecBackend(recorder, RemoteExecOptions{
		URL: "http://sandbox",
	}, nil, nil)

	backend.Read("a.txt", 0, 10)
	if recorder.lastRead != "a.txt" {
		t.Fatal("read 未委托")
	}
	backend.Write("b.txt", "x")
	if recorder.lastWrite != "b.txt" {
		t.Fatal("write 未委托")
	}
	backend.Edit("c.txt", "o", "n")
	if recorder.lastEdit != "c.txt" {
		t.Fatal("edit 未委托")
	}
	backend.Delete("d.txt")
	if recorder.lastDelete != "d.txt" {
		t.Fatal("delete 未委托")
	}
	backend.Ls("sub")
	if recorder.lastLs != "sub" {
		t.Fatal("ls 未委托")
	}
	backend.Glob("*.go", "src")
	if recorder.lastGlobPath != "src" {
		t.Fatal("glob 未委托")
	}
	backend.Grep("x", "src", 10)
	if recorder.lastGrepPath != "src" {
		t.Fatal("grep 未委托")
	}
}

// 内层为 nil 时文件操作安全失败。
func TestRemoteExecNilInner(t *testing.T) {
	backend := NewRemoteExecBackend(nil, RemoteExecOptions{URL: ""}, nil, nil)

	if !backend.Read("a", 0, 10).HasError() {
		t.Fatal("read 应报错")
	}
	if !backend.Write("a", "x").HasError() {
		t.Fatal("write 应报错")
	}
	if backend.Stat("a") != nil {
		t.Fatal("stat 应返回 nil")
	}
	if !backend.Ls(".").HasError() {
		t.Fatal("ls 应报错")
	}
	if backend.SupportsExecution() {
		t.Fatal("无内层不该支持执行")
	}
}

// **执行能力直接采信内层**。
func TestRemoteExecSupportsExecution(t *testing.T) {
	// 内层支持
	yes := NewRemoteExecBackend(&fakeExecBackend{}, RemoteExecOptions{URL: ""}, nil, nil)
	if !yes.SupportsExecution() {
		t.Fatal("应支持")
	}

	// 内层不支持
	no := NewRemoteExecBackend(&nonExecBackend{}, RemoteExecOptions{URL: ""}, nil, nil)
	if no.SupportsExecution() {
		t.Fatal("不该支持")
	}
}

// fakeExecBackend 是可执行后端。
type fakeExecBackend struct {
	fakeBackend
	result ExecuteResult
}

func (f *fakeExecBackend) SupportsExecution() bool { return true }

func (f *fakeExecBackend) Execute(string, float64) ExecuteResult {
	return f.result
}

// nonExecBackend 有 Execute 方法但报告不支持执行。
//
// 接口要求有 `Execute`（构造函数的参数类型是 ExecutingBackend），
// 而 `SupportsExecution()` 可以返回 false——那是「有这个方法但
// 当前环境不允许执行」的合法情形。
type nonExecBackend struct {
	fakeBackend
}

func (n *nonExecBackend) Execute(string, float64) ExecuteResult {
	return ExecuteResult{Error: "not supported"}
}

func (n *nonExecBackend) SupportsExecution() bool { return false }

// ---------- 描述 ----------

func TestDescribeRemoteExec(t *testing.T) {
	// nil
	if got := DescribeRemoteExec(nil); !strings.Contains(got, "disabled") {
		t.Fatalf("应说明禁用：%q", got)
	}

	// 无地址
	backend := NewRemoteExecBackend(&fakeExecBackend{}, RemoteExecOptions{}, nil, nil)
	if got := DescribeRemoteExec(backend); !strings.Contains(got, "disabled") {
		t.Fatalf("应说明禁用：%q", got)
	}

	// 全部租户
	backend = NewRemoteExecBackend(&fakeExecBackend{}, RemoteExecOptions{
		URL: "http://sandbox",
	}, nil, nil)
	if got := DescribeRemoteExec(backend); !strings.Contains(got, "all tenants") {
		t.Fatalf("应说明全部租户：%q", got)
	}

	// 指定租户（排序）
	backend = NewRemoteExecBackend(&fakeExecBackend{}, RemoteExecOptions{
		URL:     "http://sandbox",
		Tenants: []string{"t2", "t1"},
	}, nil, nil)
	desc := DescribeRemoteExec(backend)
	if !strings.Contains(desc, "t1, t2") {
		t.Fatalf("应排序列出：%q", desc)
	}

	// 并发限制
	backend = NewRemoteExecBackend(&fakeExecBackend{}, RemoteExecOptions{
		URL:            "http://sandbox",
		MaxConcurrency: 4,
	}, nil, nil)
	if got := DescribeRemoteExec(backend); !strings.Contains(got, "max 4") {
		t.Fatalf("应说明并发：%q", got)
	}
}

// ---------- 端到端 ----------

// 分流决策 + 执行 + 失败拒绝回退的完整链路。
func TestRemoteExecEndToEnd(t *testing.T) {
	var calls int
	call := func(path string, payload map[string]any, headers map[string]string,
		timeout float64) (int, map[string]any, error) {
		calls++
		// 令牌头
		if headers[FilestoreInternalTokenHeader] != "secret" {
			return 401, nil, nil
		}
		return 200, map[string]any{"stdout": "ok", "exit_code": 0}, nil
	}

	inner := &fakeExecBackend{result: ExecuteResult{Output: "local"}}
	backend := NewRemoteExecBackend(inner, RemoteExecOptions{
		URL:     "http://sandbox/",
		Token:   "secret",
		Tenants: []string{"t1"},
	}, call, func() (string, string, string) { return "t1", "u1", "s1" })

	// 1. t1 走远程
	result := backend.Execute("ls", 0)
	if result.Output != "ok" {
		t.Fatalf("应走远程：%q", result.Output)
	}
	if calls != 1 {
		t.Fatalf("应调用 1 次：%d", calls)
	}

	// 2. t2 不走远程
	two := "t2"
	if backend.ShouldUseService(&two) {
		t.Fatal("t2 不该分流")
	}
}

// 令牌错误的完整链路。
func TestRemoteExecTokenRejectedEndToEnd(t *testing.T) {
	call := func(_ string, _ map[string]any, headers map[string]string, _ float64) (
		int, map[string]any, error) {
		if headers[FilestoreInternalTokenHeader] != "expected" {
			return 401, nil, nil
		}
		return 200, map[string]any{}, nil
	}

	inner := &fakeExecBackend{result: ExecuteResult{Output: "LOCAL FALLBACK"}}
	backend := NewRemoteExecBackend(inner, RemoteExecOptions{
		URL:   "http://sandbox",
		Token: "wrong",
	}, call, nil)

	result := backend.Execute("ls", 0)

	// **认证失败也要拒绝回退**
	if !result.HasError() {
		t.Fatal("应报错")
	}
	if result.Output == "LOCAL FALLBACK" {
		t.Fatal("不该回退")
	}
	if !strings.Contains(result.Error, "HTTP 401") {
		t.Fatalf("应含状态码：%q", result.Error)
	}
}
