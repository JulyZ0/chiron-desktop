package stack

// probe_test.go：解释器探针与 runtime-state 存档/复用判定。

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestExtractMissingModule(t *testing.T) {
	cases := map[string]string{
		"ModuleNotFoundError: No module named 'redis'": "redis",
		`ModuleNotFoundError: No module named "a.b.c"`: "a.b.c",
		"MISS app.x: No module named psycopg2":         "psycopg2",
		"nothing to see here":                          "",
		"":                                             "",
	}
	for input, want := range cases {
		if got := ExtractMissingModule(input); got != want {
			t.Fatalf("ExtractMissingModule(%q) = %q，期望 %q", input, got, want)
		}
	}
}

func TestProbeDataEnv(t *testing.T) {
	env := ProbeDataEnv("/tmp/base")
	want := filepath.Join("/tmp/base", "chiron-runtime-probe", "skills")
	if env["SKILL_STORE_PATH"] != want {
		t.Fatalf("skills 路径不对：%s", env["SKILL_STORE_PATH"])
	}
	if len(env) != 6 {
		t.Fatalf("探针数据目录数量不对：%d", len(env))
	}
}

func TestProbeRuntimeRequiresInterpreter(t *testing.T) {
	result := ProbeRuntime(context.Background(), "", "", ProbeOptions{})
	if result.OK || result.Reason != "missing" {
		t.Fatalf("空解释器路径应当返回 missing：%+v", result)
	}
}

func TestProbeRuntimePasses(t *testing.T) {
	exe := helperExecutable(t)
	result := ProbeRuntime(context.Background(), exe, "", ProbeOptions{
		Timeout: 5 * time.Second,
		Env:     map[string]string{"STACK_PROBE_MODE": "ok"},
	})
	if !result.OK || result.Reason != "ok" {
		t.Fatalf("探针应当通过：%+v", result)
	}
}

func TestProbeRuntimeMissingDependency(t *testing.T) {
	exe := helperExecutable(t)
	result := ProbeRuntime(context.Background(), exe, "", ProbeOptions{
		Timeout: 5 * time.Second,
		Env:     map[string]string{"STACK_PROBE_MODE": "missing"},
	})
	if result.OK {
		t.Fatal("缺依赖时不该报 ok")
	}
	if result.Reason != "missing-dependency" || result.MissingModule != "redis" {
		t.Fatalf("缺依赖判定不对：%+v", result)
	}
	if !strings.Contains(result.Message, "缺少模块 redis") {
		t.Fatalf("提示文本不对：%s", result.Message)
	}
}

func TestProbeRuntimeFailure(t *testing.T) {
	exe := helperExecutable(t)
	result := ProbeRuntime(context.Background(), exe, "", ProbeOptions{Timeout: 5 * time.Second})
	if result.OK || result.Reason != "probe-failed" {
		t.Fatalf("探针失败判定不对：%+v", result)
	}
	if !strings.Contains(result.Message, "ImportError: boom") {
		t.Fatalf("提示文本没带最后一行：%s", result.Message)
	}
}

func TestProbeRuntimeTimeout(t *testing.T) {
	exe := helperExecutable(t)
	started := time.Now()
	result := ProbeRuntime(context.Background(), exe, "", ProbeOptions{
		Timeout: 200 * time.Millisecond,
		Env:     map[string]string{"STACK_PROBE_MODE": "sleep"},
	})
	if result.OK {
		t.Fatal("超时不该报 ok")
	}
	if elapsed := time.Since(started); elapsed > 3*time.Second {
		t.Fatalf("超时熔断太慢：%v", elapsed)
	}
	if !strings.Contains(result.Message, "超时") {
		t.Fatalf("超时提示不对：%s", result.Message)
	}
}

func TestRuntimeStateRoundTrip(t *testing.T) {
	dataDir := t.TempDir()
	if _, ok := ReadRuntimeState(dataDir); ok {
		t.Fatal("空目录不该读出状态")
	}
	if _, ok := ReadRuntimeState(""); ok {
		t.Fatal("空 dataDir 不该读出状态")
	}

	written, ok := WriteRuntimeState(dataDir, map[string]any{"gatewayPort": 4321, "enginePort": 9876})
	if !ok {
		t.Fatal("写状态失败")
	}
	if written["instanceId"] == "" || intField(written["instanceProtocol"]) != InstanceProtocol {
		t.Fatalf("默认字段不全：%+v", written)
	}
	if _, err := os.Stat(StatePathFor(dataDir)); err != nil {
		t.Fatalf("状态文件不存在：%v", err)
	}

	read, ok := ReadRuntimeState(dataDir)
	if !ok || intField(read["gatewayPort"]) != 4321 {
		t.Fatalf("读回来的状态不对：%+v", read)
	}

	if schema := intField(read["schema"]); schema != StateSchema {
		t.Fatalf("schema 不对：%d", schema)
	}

	// schema 不符按「没有存档」处理。
	raw, err := os.ReadFile(StatePathFor(dataDir))
	if err != nil {
		t.Fatalf("读文件失败：%v", err)
	}
	if err := os.WriteFile(StatePathFor(dataDir), []byte(strings.Replace(string(raw), `"schema": 1`, `"schema": 2`, 1)), 0o600); err != nil {
		t.Fatalf("改文件失败：%v", err)
	}
	if _, ok := ReadRuntimeState(dataDir); ok {
		t.Fatal("schema 不符时应当当作没有存档")
	}

	if !ClearRuntimeState(dataDir) {
		t.Fatal("清理状态失败")
	}
	if _, err := os.Stat(StatePathFor(dataDir)); !os.IsNotExist(err) {
		t.Fatal("清理后文件还在")
	}
	if !ClearRuntimeState(dataDir) {
		t.Fatal("重复清理应当成功（源文件语义：force）")
	}
	if ClearRuntimeState("") {
		t.Fatal("空 dataDir 不该报清理成功")
	}
}

func TestProbeExistingStackStates(t *testing.T) {
	serve := func(status int, body string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			_, _ = fmt.Fprint(w, body)
		}))
	}
	portOf := func(server *httptest.Server) int {
		return intField(server.URL[strings.LastIndex(server.URL, ":")+1:])
	}

	if got := ProbeExistingStack(context.Background(), nil, ExistingProbeOptions{}); got.Reason != "no-state" {
		t.Fatalf("空状态应当返回 no-state：%+v", got)
	}
	if got := ProbeExistingStack(context.Background(), map[string]any{}, ExistingProbeOptions{}); got.Reason != "no-gateway-port" {
		t.Fatalf("没有网关端口：%+v", got)
	}

	alive := serve(http.StatusOK, `{"data":{"postgres":"up","redis":"up","instance_id":"abc","protocol":1}}`)
	defer alive.Close()
	state := map[string]any{"gatewayPort": portOf(alive), "instanceId": "abc", "instanceProtocol": InstanceProtocol}
	got := ProbeExistingStack(context.Background(), state, ExistingProbeOptions{})
	if !got.Alive || got.Port != portOf(alive) || got.BaseURL == "" {
		t.Fatalf("健康实例应当复用：%+v", got)
	}

	// 依赖没起来
	down := serve(http.StatusOK, `{"data":{"postgres":"down","redis":"up","instance_id":"abc"}}`)
	defer down.Close()
	if got := ProbeExistingStack(context.Background(), map[string]any{
		"gatewayPort": portOf(down), "instanceId": "abc",
	}, ExistingProbeOptions{}); got.Alive || got.Reason != "dependencies-down" {
		t.Fatalf("依赖没起来应当判死：%+v", got)
	}

	// 实例身份不一致
	mismatch := serve(http.StatusOK, `{"data":{"postgres":"up","redis":"up","instance_id":"other"}}`)
	defer mismatch.Close()
	if got := ProbeExistingStack(context.Background(), map[string]any{
		"gatewayPort": portOf(mismatch), "instanceId": "abc",
	}, ExistingProbeOptions{}); got.Alive || got.Reason != "instance-mismatch" {
		t.Fatalf("实例不一致应当判死：%+v", got)
	}

	// 协议不一致
	protocol := serve(http.StatusOK, `{"data":{"postgres":"up","redis":"up","instance_id":"abc","protocol":9}}`)
	defer protocol.Close()
	if got := ProbeExistingStack(context.Background(), map[string]any{
		"gatewayPort": portOf(protocol), "instanceId": "abc",
	}, ExistingProbeOptions{}); got.Alive || got.Reason != "protocol-mismatch" {
		t.Fatalf("协议不一致应当判死：%+v", got)
	}

	// 存档缺 instanceId
	noID := serve(http.StatusOK, `{"data":{"postgres":"up","redis":"up","instance_id":"abc"}}`)
	defer noID.Close()
	if got := ProbeExistingStack(context.Background(), map[string]any{
		"gatewayPort": portOf(noID),
	}, ExistingProbeOptions{}); got.Alive || got.Reason != "state-without-instance-id" {
		t.Fatalf("存档缺 instanceId：%+v", got)
	}

	// 网关不健康
	unhealthy := serve(http.StatusInternalServerError, `{}`)
	defer unhealthy.Close()
	if got := ProbeExistingStack(context.Background(), map[string]any{
		"gatewayPort": portOf(unhealthy), "instanceId": "abc",
	}, ExistingProbeOptions{}); got.Alive || got.Reason != "gateway-unhealthy" {
		t.Fatalf("网关不健康应当判死：%+v", got)
	}

	// 端口没人监听
	closed, err := PickFreePort()
	if err != nil {
		t.Fatalf("取空闲端口失败：%v", err)
	}
	if got := ProbeExistingStack(context.Background(), map[string]any{
		"gatewayPort": closed, "instanceId": "abc",
	}, ExistingProbeOptions{Timeout: 300 * time.Millisecond}); got.Alive || got.Reason != "unreachable" {
		t.Fatalf("端口不通应当判死：%+v", got)
	}
}

func TestMergeEnvAndEnvMap(t *testing.T) {
	base := []string{"PATH=/bin", "APP_SECRET=old", "LONE"}
	merged := MergeEnv(base, map[string]string{"APP_SECRET": "new", "JWT_SECRET": "jwt"})
	env := EnvMap(merged)
	if env["APP_SECRET"] != "new" {
		t.Fatalf("覆盖没生效：%v", env)
	}
	if env["JWT_SECRET"] != "jwt" {
		t.Fatalf("新增没生效：%v", env)
	}
	if env["PATH"] != "/bin" {
		t.Fatalf("原有变量被吞掉：%v", env)
	}
	if len(merged) != 4 {
		t.Fatalf("条目数量不对：%v", merged)
	}

	// 键名大小写不敏感（Windows 环境变量的实际语义）。
	merged = MergeEnv([]string{"app_secret=old"}, map[string]string{"APP_SECRET": "new"})
	if len(merged) != 1 || merged[0] != "APP_SECRET=new" {
		t.Fatalf("大小写处理不对：%v", merged)
	}
}
