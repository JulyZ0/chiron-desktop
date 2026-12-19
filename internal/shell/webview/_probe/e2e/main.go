// 端到端验证：用真实的 Wails 应用跑一遍 webview 包的生产代码路径。
//
//	go run ./internal/shell/webview/_probe/e2e
//
// 覆盖：Services() 注册 → BrowserViewAttach（建窗口 + 哨兵握手 + Win32 重挂）→
// BrowserOps navigate/read/get_state → highlight 服务端到端 → setVisible/detach → status。
// 任一环节失败都会打印原因；退出码非 0 表示有断言没过。
package main

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

	netcfg "github.com/JulyZ0/chiron-desktop/internal/config/netcfg"
	"github.com/JulyZ0/chiron-desktop/internal/shell/webview"
)

var failures int

func check(label string, ok bool, detail string) {
	if ok {
		fmt.Printf("[PASS] %s %s\n", label, detail)
		return
	}
	failures++
	fmt.Printf("[FAIL] %s %s\n", label, detail)
}

func main() {
	tmp, err := os.MkdirTemp("", "wve2e")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(tmp)

	// 一个「远端站点」：绿色页面 + #t 文本，供 read/get_state 断言。
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		panic(err)
	}
	pageURL := fmt.Sprintf("http://%s/page", ln.Addr().String())
	go func() {
		_ = http.Serve(ln, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("content-type", "text/html; charset=utf-8")
			fmt.Fprint(w, `<!doctype html><html><head><meta charset="utf-8"><title>e2e page</title>
<style>html,body{margin:0;height:100%;background:#00ff00}</style></head>
<body><h1 id="t">E2E TARGET</h1><button id="b">按钮</button></body></html>`)
		}))
	}()

	service := webview.New()
	app := application.New(application.Options{
		Name:        "wve2e",
		Description: "webview end-to-end probe",
		Services:    []application.Service{application.NewService(service)},
		Windows: application.WindowsOptions{
			WebviewUserDataPath:           filepath.Join(tmp, "udf"),
			DisableQuitOnLastWindowClosed: true,
		},
	})

	mainWin := app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:   "main",
		Title:  "e2e-main",
		Width:  900,
		Height: 700,
		Hidden: os.Getenv("E2E_VISIBLE") == "",
		HTML: `<!doctype html><html><head><style>
html,body{margin:0;height:100%;background:#ffffff;color:#000;font:700 30px sans-serif}
</style></head><body><h1>MAIN SHELL</h1></body></html>`,
	})

	go func() {
		defer app.Quit()
		time.Sleep(2500 * time.Millisecond)

		// 1) attach：建视图窗口 + 哨兵握手 + 重挂为子窗口
		attach, err := service.BrowserViewAttach(webview.Rect{X: 40, Y: 70, Width: 500, Height: 340})
		check("attach", err == nil && attach.Attached && attach.WebContentsID > 0,
			fmt.Sprintf("%+v err=%v", attach, err))
		if err != nil {
			report()
			return
		}
		check("status-after-attach", func() bool {
			status := service.BrowserViewStatus()
			return status.Attached && status.WebContentsID == attach.WebContentsID
		}(), fmt.Sprintf("%+v", service.BrowserViewStatus()))

		// 2) 网络策略：先记 offline（此时应记在 Service 上），attach 后已下发
		check("network-policy", service.BrowserViewSetNetworkPolicy("inherit"), "")

		ops := service.BrowserOps()

		// 3) navigate（走 BrowserOps，等价 python 的 browser_navigate）
		outcome, err := ops.Handle(webview.BrowserRequest{
			Op:     "navigate",
			Params: map[string]any{"url": pageURL},
		})
		check("navigate", err == nil && outcome.Result["url"] == pageURL,
			fmt.Sprintf("result=%v err=%v", outcome.Result, err))

		// 4) read：#t 的文本必须是远端页面的内容（证明 Eval 真的在视图里执行）
		read, err := ops.Handle(webview.BrowserRequest{
			Op:     "read",
			Params: map[string]any{"selector": "#t"},
		})
		text, _ := read.Result["text"].(string)
		check("read", err == nil && strings.Contains(text, "E2E TARGET"),
			fmt.Sprintf("text=%q title=%v err=%v", text, read.Result["title"], err))

		// 5) click：通过 text= 选择器命中按钮
		click, err := ops.Handle(webview.BrowserRequest{
			Op:     "click",
			Params: map[string]any{"selector": "text=按钮"},
		})
		check("click", err == nil && click.Result["ok"] == true,
			fmt.Sprintf("result=%v err=%v events=%d", click.Result, err, len(click.Events)))

		// 6) get_state
		state, err := ops.Handle(webview.BrowserRequest{Op: "get_state"})
		body, _ := state.Result["text"].(string)
		check("get_state", err == nil && strings.Contains(body, "E2E TARGET"),
			fmt.Sprintf("text=%q err=%v", truncate(body, 60), err))

		// 6b) 像素取证（E2E_VISIBLE=1 时）：截主窗口，看远端页面是否真的嵌在里面
		if os.Getenv("E2E_VISIBLE") != "" {
			mainWin.SetPosition(120, 120)
			mainWin.SetSize(900, 700)
			mainWin.SetAlwaysOnTop(true)
			mainWin.Show()
			mainWin.Focus()
			time.Sleep(2000 * time.Millisecond)
			if r, ok := winRectFor(mainWin); ok {
				if err := captureScreenRect("e2e_embedded.png", r); err != nil {
					fmt.Printf("[WARN] 截图失败: %v\n", err)
				} else {
					fmt.Printf("[SHOT] e2e_embedded.png rect=%d,%d %dx%d\n",
						r.Left, r.Top, r.Right-r.Left, r.Bottom-r.Top)
				}
			}
		}

		// 7) 高亮服务端到端：POST /highlight → 视图里注入覆盖层 → 回 {found:true}
		url, token, err := service.EnsureHighlightServer()
		if err != nil {
			check("highlight-boot", false, err.Error())
		} else {
			payload := fmt.Sprintf(`{"token":%q,"action":"click","selector":"#b","label":"点击","seq":1}`, token)
			client := &http.Client{Timeout: 10 * time.Second}
			resp, err := client.Post(url+"/highlight", "application/json", strings.NewReader(payload))
			var parsed map[string]any
			if err == nil {
				defer resp.Body.Close()
				_ = json.NewDecoder(resp.Body).Decode(&parsed)
			}
			result, _ := parsed["result"].(map[string]any)
			check("highlight", err == nil && parsed["ok"] == true && result["found"] == true,
				fmt.Sprintf("resp=%v err=%v", parsed, err))

			// 清理覆盖层
			if err := service.ClearHighlight(); err != nil {
				check("highlight-clear", false, err.Error())
			} else {
				check("highlight-clear", true, "")
			}
		}

		// 8) setVisible(false/true)：子窗口 hide/show
		check("set-visible-false", service.BrowserViewSetVisible(false), "")
		time.Sleep(300 * time.Millisecond)
		check("set-visible-true", service.BrowserViewSetVisible(true), "")

		// 9) 重新 setBounds（ResizeObserver 会持续调用）
		check("set-bounds", service.BrowserViewSetBounds(webview.Rect{X: 60, Y: 90, Width: 420, Height: 300}), "")

		// 10) EngineEnv（交接项：2b 的引擎环境要用）
		env := service.EngineEnv()
		check("engine-env", strings.HasPrefix(env["CHIRON_BROWSER_HIGHLIGHT_URL"], "http://"+netcfg.Loopback+":"),
			fmt.Sprintf("%v", env))

		// 11) detach
		check("detach", service.BrowserViewDetach(), "")
		check("detach-again", service.BrowserViewDetach() == false, "第二次应返回 false")

		report()
	}()

	if err := app.Run(); err != nil {
		fmt.Printf("[FAIL] app.Run: %v\n", err)
		failures++
	}
	if failures > 0 {
		os.Exit(1)
	}
}

func report() {
	if failures == 0 {
		fmt.Println("=== e2e: ALL PASS ===")
		return
	}
	fmt.Printf("=== e2e: %d FAILURE(S) ===\n", failures)
}

func truncate(value string, limit int) string {
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit]) + "..."
}

func winRectFor(window application.Window) (rect, bool) {
	return winRect(uintptr(window.NativeWindow()))
}
