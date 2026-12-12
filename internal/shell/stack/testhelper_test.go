package stack

// testhelper_test.go：测试用的「假引导器 / 假网关 / 假引擎 / 假知识库服务」。
//
// 做法是把测试二进制自己当子进程重跑（Go 社区的标准套路），角色由 argv 决定，
// 因此 startLocalStack 的命令拼装、环境注入、就绪探测全部走真实代码：
//   - 引导器：args 以 `-m app.launcher` 开头
//   - 引擎：args 以 `-m app.main` 开头
//   - 索引 worker：args 以 `-m app.index_worker` 开头
//   - 知识库服务：args 以 `--port` 开头
//   - 网关：没有参数
//
// 角色判定必须在 flag.Parse 之前完成，所以放在 TestMain 里。

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	if role := helperRole(os.Args); role != "" {
		os.Exit(runHelperProcess(role, os.Args))
	}
	os.Exit(m.Run())
}

func helperRole(args []string) string {
	if len(args) < 2 {
		return "gateway"
	}
	first := args[1]
	if strings.HasPrefix(first, "-test.") || first == "-test" || first == "-h" || first == "--help" {
		return ""
	}
	switch first {
	case "-m":
		if len(args) >= 3 {
			switch args[2] {
			case "app.launcher":
				return "launcher"
			case "app.main":
				return "engine"
			case "app.index_worker":
				return "knowledge-worker"
			case "app.sleep":
				return "sleeper"
			case "app.stream":
				return "stream"
			}
		}
	case "--port":
		return "knowledge"
	case "-c":
		return "probe"
	}
	return ""
}

func runHelperProcess(role string, args []string) int {
	switch role {
	case "launcher":
		return helperLauncher()
	case "engine":
		return helperHTTP("engine", args)
	case "gateway":
		return helperHTTP("gateway", args)
	case "knowledge":
		return helperHTTP("knowledge", args)
	case "probe":
		return helperProbe()
	case "stream":
		return helperStream()
	case "knowledge-worker", "sleeper":
		time.Sleep(time.Hour)
		return 0
	}
	return 0
}

// helperProbe 冒充被探针调用的 Python 解释器（`-c <RUNTIME_PROBE_CODE>`）。
func helperProbe() int {
	switch os.Getenv("STACK_PROBE_MODE") {
	case "ok":
		return 0
	case "missing":
		fmt.Println("MISS app.agent.runner: ModuleNotFoundError: No module named 'redis'")
		return 1
	case "sleep":
		time.Sleep(5 * time.Second)
		return 1
	}
	fmt.Println("Traceback (most recent call last):")
	fmt.Println("ImportError: boom")
	return 1
}

// helperStream 给 RunCommand 用：按模式打印、失败、挂住。
func helperStream() int {
	fmt.Println("line-1")
	fmt.Println("line-2")
	fmt.Println("line-3")
	switch os.Getenv("STACK_STREAM_MODE") {
	case "fail":
		fmt.Fprintln(os.Stderr, "boom")
		return 3
	case "sleep":
		time.Sleep(5 * time.Second)
		return 0
	case "quiet":
		time.Sleep(5 * time.Second)
		return 0
	}
	return 0
}

// helperLauncher 复刻 `python -m app.launcher` 的可观察行为：
// 打一行 JSON 就绪事件，然后靠 stdin EOF 收尾。
func helperLauncher() int {
	mode := os.Getenv("STACK_LAUNCHER_MODE")
	switch mode {
	case "slow":
		time.Sleep(600 * time.Millisecond)
		return 0
	case "error":
		fmt.Println(`{"event":"launcher-error","error":"embedded postgres failed"}`)
		time.Sleep(300 * time.Millisecond)
		return 0
	case "exit":
		return 7
	}

	// 用 json.Marshal 生成：Windows 路径里的反斜杠必须转义，否则就绪行不是合法 JSON
	// （引导器那边同样会拒收，这正是 parseLauncherLine 的行为）。
	ready := map[string]any{
		"event":         LauncherReadyEvent,
		"pg_dsn":        "postgres://chiron@127.0.0.1:5432/chiron",
		"redis_addr":    "127.0.0.1:6379",
		"data_dir":      os.Getenv("STACK_TEST_DATA_DIR"),
		"pg_backend":    "embedded",
		"pg_port":       5432,
		"redis_backend": "embedded",
		"redis_port":    6379,
		"migration":     map[string]any{"applied": 3},
		"startup_ms":    12,
	}
	encoded, err := json.Marshal(ready)
	if err != nil {
		fmt.Fprintln(os.Stderr, "helper: "+err.Error())
		return 2
	}
	fmt.Println(string(encoded))
	fmt.Println("这是噪声行，必须被忽略：{not json}")

	_, err = io.Copy(io.Discard, os.Stdin)
	if err != nil {
		return 0
	}
	return 0
}

func helperHTTP(kind string, args []string) int {
	port := 0
	switch kind {
	case "engine":
		if os.Getenv("STACK_ENGINE_MODE") == "crash" {
			fmt.Fprintln(os.Stderr, "engine exploded on boot")
			return 1
		}
		port = atoiOrZero(os.Getenv("HTTP_PORT"))
	case "gateway":
		if os.Getenv("STACK_GATEWAY_MODE") == "silent" {
			time.Sleep(time.Hour)
			return 0
		}
		port = atoiOrZero(os.Getenv("PORT"))
	case "knowledge":
		port = atoiOrZero(os.Getenv("PAGEINDEX_PORT"))
		for i := 0; i+1 < len(args); i++ {
			if args[i] == "--port" {
				port = atoiOrZero(args[i+1])
			}
		}
	}
	if port == 0 {
		fmt.Fprintln(os.Stderr, "helper: 缺端口")
		return 2
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/ready", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"data":{"postgres":"up","redis":"up","instance_id":%q,"protocol":1}}`,
			os.Getenv("CHIRON_INSTANCE_ID"))
	})
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case kind == "gateway" && os.Getenv("STACK_SCHEMA_MISMATCH") == "1":
			_, _ = fmt.Fprint(w, `{"status":"schema_mismatch","expected":"0009","actual":"0007",`+
				`"reason":"missing table","missing_tables":["conversations"],"fix":"schema 由 Go 侧 bootstrap 建立"}`)
		case kind == "knowledge":
			_, _ = fmt.Fprint(w, `{"service":"pageindex-search","engine":"pageindex==1.2.3",`+
				`"schema":"1","worker_alive":true}`)
		default:
			_, _ = fmt.Fprint(w, `{"status":"ok"}`)
		}
	})

	server := &http.Server{Addr: fmt.Sprintf("127.0.0.1:%d", port), Handler: mux}
	if err := server.ListenAndServe(); err != nil {
		fmt.Fprintln(os.Stderr, "helper: "+err.Error())
		return 1
	}
	return 0
}

func atoiOrZero(text string) int {
	value, err := strconv.Atoi(strings.TrimSpace(text))
	if err != nil {
		return 0
	}
	return value
}
