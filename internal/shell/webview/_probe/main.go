// 能力探测程序（不属于产品代码）。
//
// 目录名以 `_` 开头，Go 工具链的 ./... 通配会忽略它，因此不会进 go build/go vet/go test。
//
//	go run ./internal/shell/webview/_probe                       # 无窗口探测（G5/G6/G8 行为）
//	PROBE_VISUAL=1 go run ./internal/shell/webview/_probe       # 额外做像素取证（会弹窗）
//
// 目的（对应 docs/plans/gaps.md 的 G5/G6/G8）：
//
//	P0  主窗口就绪
//	P1  运行时创建第二个窗口（Wails 无「子视图」API 时的唯一替代路径）
//	P2  反证：未回发 wails:runtime:ready 的窗口，ExecJS 静默排队、永不执行
//	P2b 哨兵页回发 ready 之后 ExecJS 才可用
//	P2c 握手后再导航到远端 URL，标记保持，ExecJS 继续可用
//	P3  JS 结果经 loopback HTTP（no-cors POST）回送
//	P3b 同一结果经 RawMessageHandler 回送（不依赖 CORS/PNA 的通道）
//	P4  远端页面里的运行时面：window._wails / window.go / chrome.webview
//	P5  Cookie 可见性（G8：无分区会话的后果）
//	P6  SetParent + WS_CHILD 能否把第二个窗口做成主窗口的真子窗口
//	P7  子窗口化之后 WebView2 是否仍然存活、是否跟随父窗口
package main

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

var (
	mu       sync.Mutex
	results  = map[string]string{}
	pending  = map[string]chan string{}
	listenAt string
	rawMsgs  []string
)

func hiddenMode() bool { return os.Getenv("PROBE_VISUAL") == "" }

func record(id, value string) {
	mu.Lock()
	results[id] = value
	ch, ok := pending[id]
	mu.Unlock()
	if ok {
		select {
		case ch <- value:
		default:
		}
	}
}

func waitFor(id string, timeout time.Duration) (string, bool) {
	ch := make(chan string, 1)
	mu.Lock()
	if v, ok := results[id]; ok {
		mu.Unlock()
		return v, true
	}
	pending[id] = ch
	mu.Unlock()
	select {
	case v := <-ch:
		return v, true
	case <-time.After(timeout):
		return "", false
	}
}

func main() {
	tmp, err := os.MkdirTemp("", "wvprobe")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(tmp)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		panic(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	listenAt = fmt.Sprintf("127.0.0.1:%d", port)

	mux := http.NewServeMux()
	mux.HandleFunc("/ready", func(w http.ResponseWriter, r *http.Request) {
		step("READY", "哨兵 img 打点成功 w="+r.URL.Query().Get("w")+" ua="+r.UserAgent())
		record("ready", r.URL.Query().Get("w"))
		w.Header().Set("content-type", "image/gif")
		w.Write([]byte("GIF89a\x01\x00\x01\x00\x80\x00\x00\x00\x00\x00\xff\xff\xff!\xf9\x04\x01\x00\x00\x00\x00,\x00\x00\x00\x00\x01\x00\x01\x00\x00\x02\x02D\x01\x00;"))
	})
	mux.HandleFunc("/r", func(w http.ResponseWriter, r *http.Request) {
		body := make([]byte, 1<<20)
		n, _ := r.Body.Read(body)
		if n > 0 {
			payload := string(body[:n])
			if i := indexByte(payload, '|'); i >= 0 {
				record(payload[:i], payload[i+1:])
			} else {
				record(payload, "")
			}
		} else {
			record(r.URL.Query().Get("id"), r.URL.Query().Get("v"))
		}
		w.Header().Set("access-control-allow-origin", "*")
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodOptions {
			w.Header().Set("access-control-allow-origin", "*")
			w.Header().Set("access-control-allow-private-network", "true")
			w.Header().Set("access-control-allow-headers", "*")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.Header().Set("content-type", "text/html; charset=utf-8")
		fmt.Fprintf(w, `<!doctype html><html><head><meta charset="utf-8"><title>view:%s</title>
<style>html,body{margin:0;height:100%%;background:#00ff00;color:#ff0000;font:700 40px sans-serif}</style>
</head><body><h1 id="t">VIEW PAGE %s</h1><div>remote content area</div></body></html>`, r.URL.Path, r.URL.Path)
	})
	go func() { _ = http.Serve(ln, mux) }()

	winOpts := application.WindowsOptions{
		WebviewUserDataPath:           filepath.Join(tmp, "wv2"),
		DisableQuitOnLastWindowClosed: true,
	}
	if os.Getenv("PROBE_CDP") != "" {
		winOpts.AdditionalBrowserArgs = []string{"--remote-debugging-port=0"}
	}

	app := application.New(application.Options{
		Name:        "wvprobe",
		Description: "webview capability probe",
		Windows:     winOpts,
		RawMessageHandler: func(window application.Window, message string, origin *application.OriginInfo) {
			mu.Lock()
			rawMsgs = append(rawMsgs, fmt.Sprintf("win=%s msg=%s origin=%v", window.Name(), message, origin))
			mu.Unlock()
			if i := indexByte(message, '|'); i > 1 && message[0] == 'R' {
				record(message[:i], message[i+1:])
			}
		},
	})

	// OnCreate 在窗口 Run 之前打回调：可以在这里挂监听，避免错过瞬时事件
	app.Window.OnCreate(func(w application.Window) {
		step("EVT", fmt.Sprintf("OnCreate name=%q", w.Name()))
		w.OnWindowEvent(events.Common.WindowRuntimeReady, func(*application.WindowEvent) {
			step("EVT", fmt.Sprintf("WindowRuntimeReady name=%q", w.Name()))
			record("readyEvent", w.Name())
		})
		w.OnWindowEvent(events.Windows.WebViewNavigationCompleted, func(*application.WindowEvent) {
			step("EVT", fmt.Sprintf("WebViewNavigationCompleted name=%q url?", w.Name()))
			record("navEvent", w.Name())
		})
	})

	mainWin := app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:   "main",
		Title:  "probe-main",
		Width:  900,
		Height: 700,
		Hidden: hiddenMode(),
		HTML: `<!doctype html><html><head><style>
html,body{margin:0;height:100%;background:#ffffff;color:#000000;font:700 34px sans-serif}
</style></head><body><h1>MAIN SHELL</h1></body></html>`,
	})

	go func() {
		time.Sleep(2500 * time.Millisecond)
		step("P0", fmt.Sprintf("main window name=%q id=%d hidden=%v", mainWin.Name(), mainWin.ID(), hiddenMode()))

		// ---------------- P1：运行时创建第二个窗口 ----------------
		start := time.Now()
		view := app.Window.NewWithOptions(application.WebviewWindowOptions{
			Name:          "view",
			Title:         "probe-view",
			Width:         600,
			Height:        400,
			X:             120,
			Y:             120,
			Frameless:     true,
			DisableResize: true,
			Hidden:        hiddenMode(),
			// 哨兵页：只有页面回发 wails:runtime:ready，ExecJS 的队列才会被放行
			HTML: fmt.Sprintf(`<!doctype html><html><head><title>sentinel</title></head><body>
<script>
  try { window.chrome.webview.postMessage('wails:runtime:ready'); } catch (e) {}
  try { window.chrome.webview.postMessage('Rsentinel|ok'); } catch (e) {}
</script>
<img src="http://%s/ready?w=view" width="1" height="1">
sentinel</body></html>`, listenAt),
			Windows: application.WindowsWindow{HiddenOnTaskbar: true},
		})
		step("P1", fmt.Sprintf("created=%v name=%q id=%d afterRun=yes took=%s",
			view != nil, view.Name(), view.ID(), time.Since(start)))
		got, ok := app.Window.GetByName("view")
		step("P1b", fmt.Sprintf("GetByName(view) ok=%v sameID=%v", ok, ok && got.ID() == view.ID()))

		// ---------------- P2：反证 —— 未握手窗口的 ExecJS 不执行 ----------------
		mainWin.ExecJS(`window.chrome.webview.postMessage('RnoSentinelMain|execjs_ran')`)
		if _, ok := waitFor("RnoSentinelMain", 1500*time.Millisecond); ok {
			step("P2", "反证失败：主窗口未握手也执行了 ExecJS（与源码不符）")
		} else {
			step("P2", "反证成立：未回发 wails:runtime:ready 的窗口，ExecJS 静默排队不执行")
		}
		if v, ok := waitFor("Rsentinel", 6*time.Second); ok {
			step("P2b", "哨兵握手成功，RawMessageHandler 收到 sentinel="+v)
		} else {
			step("P2b", "哨兵没有回音")
		}

		// ---------------- P2c：握手后导航到远端页面 ----------------
		target := fmt.Sprintf("http://%s/page", listenAt)
		view.SetURL(target)
		time.Sleep(2500 * time.Millisecond)
		step("P2c", "view 已导航到 "+target)

		// ---------------- P3：ExecJS + loopback HTTP 回送 ----------------
		view.ExecJS(fmt.Sprintf(`(async () => {
  const t = (document.getElementById('t') || {}).textContent || 'nil';
  const payload = 'P3|title=' + document.title + ' text=' + t + ' origin=' + location.origin;
  try { await fetch('http://%s/r', { method: 'POST', mode: 'no-cors', body: payload });
        window.chrome.webview.postMessage('Rhttpok|' + location.origin); } catch (e) {
    window.chrome.webview.postMessage('Rhttperr|' + e);
  }
})()`, listenAt))
		if v, ok := waitFor("P3", 6*time.Second); ok {
			step("P3", "ExecJS 生效 + loopback HTTP 回送成功: "+v)
		} else {
			step("P3", "loopback HTTP 回送失败")
		}

		// ---------------- P3b：RawMessageHandler 回送 ----------------
		view.ExecJS(`(() => {
  window.chrome.webview.postMessage('Rraw|' + JSON.stringify({
    title: document.title, w: window.innerWidth, h: window.innerHeight,
    ua: navigator.userAgent.slice(0, 20) }));
})()`)
		if v, ok := waitFor("Rraw", 6*time.Second); ok {
			step("P3b", "RawMessageHandler 通道 OK: "+v)
		} else {
			step("P3b", "RawMessageHandler 通道无回音")
		}

		// ---------------- P4：远端页面里的运行时/绑定面 ----------------
		view.ExecJS(`(() => {
  const parts = [
    'wails=' + (typeof window._wails),
    'invoke=' + (window._wails ? typeof window._wails.invoke : 'n/a'),
    'go=' + (typeof window.go),
    'chromeWebview=' + (typeof (window.chrome && window.chrome.webview && window.chrome.webview.postMessage)),
    'flags=' + (window._wails && window._wails.flags ? Object.keys(window._wails.flags).join('/') : 'none')
  ];
  window.chrome.webview.postMessage('P4|' + parts.join(' '));
})()`)
		if v, ok := waitFor("P4", 6*time.Second); ok {
			step("P4", v)
		} else {
			step("P4", "no answer")
		}

		// ---------------- P5：Cookie 可见性（无分区会话） ----------------
		view.ExecJS(`(() => {
  document.cookie = 'probe_cookie=from_view; path=/';
  window.chrome.webview.postMessage('P5a|cookie=' + document.cookie + ' origin=' + location.origin);
})()`)
		if v, ok := waitFor("P5a", 5*time.Second); ok {
			step("P5a", v)
		} else {
			step("P5a", "no answer")
		}
		mainWin.ExecJS(`window.chrome.webview.postMessage('RmainQueued|still_queued')`)
		if _, ok := waitFor("RmainQueued", 1200*time.Millisecond); ok {
			step("P5b", "主窗口 ExecJS 可用（说明它已握手）")
		} else {
			step("P5b", "主窗口 ExecJS 仍不可用：InitialHTML 窗口永远不会自己握手")
		}

		// ---------------- P8：CDP 端点（PROBE_CDP=1 时） ----------------
		if os.Getenv("PROBE_CDP") != "" {
			probeCDP(filepath.Join(tmp, "wv2"))
		}

		// ---------------- P6/P7：WS_CHILD + SetParent ----------------
		if os.Getenv("PROBE_VISUAL") != "" {
			runVisual(mainWin, view)
		} else {
			probeReparent(mainWin, view)
		}

		time.Sleep(300 * time.Millisecond)
		dump()
		app.Quit()
	}()

	if err := app.Run(); err != nil {
		step("RUN", "error: "+err.Error())
		dump()
	}
}

func step(tag, msg string) { fmt.Printf("[%s] %s\n", tag, msg) }

func dump() {
	mu.Lock()
	defer mu.Unlock()
	keys := make([]string, 0, len(results))
	for k := range results {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	fmt.Println("---- collected ----")
	for _, k := range keys {
		fmt.Printf("%s = %s\n", k, results[k])
	}
	fmt.Println("---- raw messages ----")
	for _, m := range rawMsgs {
		fmt.Println(m)
	}
	fmt.Println("-------------------")
}

func indexByte(s string, b byte) int {
	for i := 0; i < len(s); i++ {
		if s[i] == b {
			return i
		}
	}
	return -1
}
