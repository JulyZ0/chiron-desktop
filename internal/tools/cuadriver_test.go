package tools

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestMain 同时充当 cua-driver 的测试替身。
//
// 测试二进制被当成驱动拉起时必须完全安静：任何 testing 框架输出
// 都会混进 JSON-RPC 的 stdout，让客户端解析失败。
func TestMain(m *testing.M) {
	if os.Getenv("GO_WANT_CUA_HELPER") == "1" {
		runCuaHelper()
		os.Exit(0)
	}
	if len(os.Args) > 1 && os.Args[1] == "--version" {
		fmt.Println("cua-driver 0.34.1")
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func runCuaHelper() {
	scanner := bufio.NewScanner(os.Stdin)
	encoder := json.NewEncoder(os.Stdout)
	for scanner.Scan() {
		var request struct {
			ID     int64          `json:"id"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &request); err != nil {
			continue
		}
		if request.ID == 0 {
			continue
		}
		var result any
		var rpcError any
		switch request.Method {
		case "initialize":
			result = map[string]any{
				"protocolVersion": CuaProtocolVersion,
				"serverInfo":      map[string]any{"name": "fake-cua", "version": "0.34.1"},
				"capabilities":    map[string]any{},
			}
		case "tools/list":
			result = map[string]any{
				"tools": []map[string]any{{
					"name":        "list_apps",
					"description": "list applications",
					"inputSchema": map[string]any{"type": "object"},
				}},
			}
		case "tools/call":
			name, _ := request.Params["name"].(string)
			if name == "slow" {
				time.Sleep(2 * time.Second)
			}
			result = map[string]any{
				"content":           []map[string]any{{"type": "text", "text": "ok"}},
				"structuredContent": map[string]any{"ok": true},
			}
		default:
			rpcError = map[string]any{"code": -32601, "message": "method not found"}
		}
		reply := map[string]any{"jsonrpc": "2.0", "id": request.ID}
		if rpcError != nil {
			reply["error"] = rpcError
		} else {
			reply["result"] = result
		}
		if err := encoder.Encode(reply); err != nil {
			return
		}
	}
}

func cuaHelperPath(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	return exe
}

func newTestCuaDriver(t *testing.T, opts CuaDriverOptions) *CuaDriver {
	t.Helper()
	opts.Path = cuaHelperPath(t)
	opts.Env = append(opts.Env, "GO_WANT_CUA_HELPER=1")
	driver := NewCuaDriver(opts)
	t.Cleanup(driver.Close)
	return driver
}

func TestProbeCuaDriver(t *testing.T) {
	version, err := ProbeCuaDriver(context.Background(), cuaHelperPath(t))
	if err != nil {
		t.Fatalf("ProbeCuaDriver: %v", err)
	}
	if version != "0.34.1" {
		t.Fatalf("version = %q, want 0.34.1", version)
	}
}

func TestDiscoverCuaDriverFromEnv(t *testing.T) {
	want := filepath.Join(t.TempDir(), "cua-driver.exe")
	t.Setenv(CuaDriverEnv, want)
	if got := DiscoverCuaDriver(); got != want {
		t.Fatalf("DiscoverCuaDriver = %q, want %q", got, want)
	}
}

func TestCuaDriverLifecycle(t *testing.T) {
	driver := newTestCuaDriver(t, CuaDriverOptions{})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := driver.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if !driver.Alive() {
		t.Fatal("driver should be alive after Start")
	}
	if got := driver.Version(); got != "0.34.1" {
		t.Fatalf("Version = %q, want 0.34.1", got)
	}
	tools := driver.Tools()
	if len(tools) != 1 || tools[0].Name != "list_apps" {
		t.Fatalf("Tools = %+v", tools)
	}

	result, err := driver.Call(ctx, "list_apps", nil)
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if result.IsError {
		t.Fatalf("unexpected error result: %+v", result)
	}
	if len(result.Content) != 1 || result.Content[0].Text != "ok" {
		t.Fatalf("result = %+v", result)
	}

	driver.Close()
	if driver.Alive() {
		t.Fatal("driver should be closed")
	}
}

func TestCuaDriverIdleExit(t *testing.T) {
	driver := newTestCuaDriver(t, CuaDriverOptions{IdleTimeout: 150 * time.Millisecond})
	if err := driver.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if !driver.Alive() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("driver did not exit when idle")
}

func TestCuaDriverCallTimeout(t *testing.T) {
	driver := newTestCuaDriver(t, CuaDriverOptions{RequestTimeout: 100 * time.Millisecond})
	if err := driver.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if _, err := driver.Call(context.Background(), "slow", nil); err == nil {
		t.Fatal("expected timeout error")
	}
	if driver.Alive() {
		t.Fatal("driver should be recycled after a timed-out call")
	}
}

func TestCuaDriverMissingExecutable(t *testing.T) {
	driver := NewCuaDriver(CuaDriverOptions{
		Path: filepath.Join(t.TempDir(), "missing-cua-driver.exe"),
	})
	defer driver.Close()
	if err := driver.Start(context.Background()); err == nil {
		t.Fatal("expected start error for missing executable")
	}
}
