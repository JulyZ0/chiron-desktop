//go:build windows

package main

// P6/P7：Win32 层面把第二个 Wails 窗口改造成主窗口的真子窗口。
//
// Wails v3.1.0 只用 CreateWindowEx 建顶层窗口（webview_window_windows.go 里没有 WS_CHILD
// 分支，也没有 SetParent 调用），所以「子视图」只能靠宿主自己改样式与父子关系。

import (
	"fmt"
	"time"
	"unsafe"

	"github.com/wailsapp/wails/v3/pkg/application"
	"golang.org/x/sys/windows"
)

const (
	gwlStyle   = uintptr(0xFFFFFFF0) // GWL_STYLE = -16
	gwlexStyle = uintptr(0xFFFFFFEC) // GWL_EXSTYLE = -20
	wsChild    = 0x40000000
	wsPopup    = 0x80000000
)

var (
	user32             = windows.NewLazySystemDLL("user32.dll")
	pSetParent         = user32.NewProc("SetParent")
	pGetParent         = user32.NewProc("GetParent")
	pGetWindowLongPtrW = user32.NewProc("GetWindowLongPtrW")
	pSetWindowLongPtrW = user32.NewProc("SetWindowLongPtrW")
	pGetWindowRect     = user32.NewProc("GetWindowRect")
	pIsWindow          = user32.NewProc("IsWindow")
	pIsWindowVisible   = user32.NewProc("IsWindowVisible")
	pMoveWindow        = user32.NewProc("MoveWindow")
	pGetClientRect     = user32.NewProc("GetClientRect")
	pClientToScreen    = user32.NewProc("ClientToScreen")
)

type rect struct{ Left, Top, Right, Bottom int32 }

type point struct{ X, Y int32 }

type winRectT struct{ Left, Top, Right, Bottom int32 }

// clientOrigin 返回窗口客户区左上角的屏幕坐标（物理像素）。
func clientOrigin(hwnd uintptr) (point, winRectT, bool) {
	var pt point
	var cr winRectT
	if hwnd == 0 {
		return pt, cr, false
	}
	ok, _, _ := pGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&cr)))
	if ok == 0 {
		return pt, cr, false
	}
	pClientToScreen.Call(hwnd, uintptr(unsafe.Pointer(&pt)))
	return pt, cr, true
}

func hwndOf(w application.Window) uintptr {
	if w == nil {
		return 0
	}
	return uintptr(w.NativeWindow())
}

func winRect(hwnd uintptr) (rect, bool) {
	var r rect
	if hwnd == 0 {
		return r, false
	}
	ok, _, _ := pGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&r)))
	return r, ok != 0
}

func styleOf(hwnd uintptr) uintptr {
	v, _, _ := pGetWindowLongPtrW.Call(hwnd, gwlStyle)
	return v
}

func exStyleOf(hwnd uintptr) uintptr {
	v, _, _ := pGetWindowLongPtrW.Call(hwnd, gwlexStyle)
	return v
}

func setStyle(hwnd uintptr, style uintptr) {
	pSetWindowLongPtrW.Call(hwnd, gwlStyle, style)
}

func parentOf(hwnd uintptr) uintptr {
	v, _, _ := pGetParent.Call(hwnd)
	return v
}

func isWindow(hwnd uintptr) bool {
	ok, _, _ := pIsWindow.Call(hwnd)
	return ok != 0
}

func isVisible(hwnd uintptr) bool {
	ok, _, _ := pIsWindowVisible.Call(hwnd)
	return ok != 0
}

func probeReparent(mainWin, view application.Window) {
	mainHWND := hwndOf(mainWin)
	viewHWND := hwndOf(view)
	step("P6a", fmt.Sprintf("mainHWND=0x%x viewHWND=0x%x", mainHWND, viewHWND))
	if mainHWND == 0 || viewHWND == 0 {
		step("P6", "NativeWindow() 拿不到 HWND，无法继续")
		return
	}
	step("P6b", fmt.Sprintf("view style=0x%x ex=0x%x childBit=%v parent=0x%x",
		styleOf(viewHWND), exStyleOf(viewHWND), styleOf(viewHWND)&wsChild != 0, parentOf(viewHWND)))

	mainBefore, _ := winRect(mainHWND)
	if r, ok := winRect(viewHWND); ok {
		step("P6c", fmt.Sprintf("view rect before = %d,%d %dx%d", r.Left, r.Top, r.Right-r.Left, r.Bottom-r.Top))
	}
	step("P6c", fmt.Sprintf("main rect before = %d,%d %dx%d",
		mainBefore.Left, mainBefore.Top, mainBefore.Right-mainBefore.Left, mainBefore.Bottom-mainBefore.Top))

	// 1) 设父
	prev, _, setErr := pSetParent.Call(viewHWND, mainHWND)
	step("P6d", fmt.Sprintf("SetParent -> prevParent=0x%x now parent=0x%x (want 0x%x) err=%v",
		prev, parentOf(viewHWND), mainHWND, setErr))

	// 2) 改样式：WS_CHILD，去掉 WS_POPUP
	style := styleOf(viewHWND)
	style |= wsChild
	style &^= wsPopup
	setStyle(viewHWND, style)
	step("P6e", fmt.Sprintf("style after=0x%x childBit=%v isWindow=%v isVisible=%v",
		styleOf(viewHWND), styleOf(viewHWND)&wsChild != 0, isWindow(viewHWND), isVisible(viewHWND)))

	// 3) 摆到父窗口客户区 (40,60) 400x300
	pMoveWindow.Call(viewHWND, 40, 60, 400, 300, 1)
	childRect, _ := winRect(viewHWND)
	step("P6f", fmt.Sprintf("child screen rect = %d,%d %dx%d", childRect.Left, childRect.Top,
		childRect.Right-childRect.Left, childRect.Bottom-childRect.Top))

	// 4) 移动/缩放父窗口，看子窗口是否跟随（「真嵌入」与「浮窗」的分水岭）
	mainWin.SetPosition(220, 180)
	mainWin.SetSize(700, 520)
	time.Sleep(600 * time.Millisecond)
	mainAfter, _ := winRect(mainHWND)
	childAfter, _ := winRect(viewHWND)
	step("P7a", fmt.Sprintf("main moved %d,%d %dx%d -> %d,%d %dx%d",
		mainBefore.Left, mainBefore.Top, mainBefore.Right-mainBefore.Left, mainBefore.Bottom-mainBefore.Top,
		mainAfter.Left, mainAfter.Top, mainAfter.Right-mainAfter.Left, mainAfter.Bottom-mainAfter.Top))
	step("P7b", fmt.Sprintf("child after parent move = %d,%d %dx%d dLeft=%d dTop=%d",
		childAfter.Left, childAfter.Top, childAfter.Right-childAfter.Left, childAfter.Bottom-childAfter.Top,
		childAfter.Left-childRect.Left, childAfter.Top-childRect.Top))

	// 5) 子窗口化之后 WebView2 还能不能执行 JS
	view.ExecJS(fmt.Sprintf(`(async () => {
  const t = (document.getElementById('t') || {}).textContent || 'nil';
  try { await fetch('http://%s/r', { method: 'POST', mode: 'no-cors',
    body: 'P7c|execjs_after_reparent title=' + document.title + ' text=' + t + ' inner=' + (window.innerWidth + 'x' + window.innerHeight) }); } catch (e) {
    try { const i = new Image(); i.src = 'http://%s/r?id=P7c&v=imgfallback'; } catch (e2) {}
  }
})()`, listenAt, listenAt))
	if v, ok := waitFor("P7c", 6*time.Second); ok {
		step("P7c", v)
	} else {
		step("P7c", "reparent 之后 ExecJS 没有回音（渲染进程可能已死）")
	}

	// 6) 主窗口还能不能正常执行 JS（父窗口没被带崩）
	mainWin.ExecJS(fmt.Sprintf(`(async () => {
  try { await fetch('http://%s/r', { method: 'POST', mode: 'no-cors',
    body: 'P7d|main_alive inner=' + (window.innerWidth + 'x' + window.innerHeight) + ' origin=' + location.origin }); } catch (e) {}
})()`, listenAt))
	if v, ok := waitFor("P7d", 6*time.Second); ok {
		step("P7d", v)
	} else {
		step("P7d", "主窗口 ExecJS 无回音")
	}

	// 7) 复位，避免探测残留
	mainWin.SetPosition(int(mainBefore.Left), int(mainBefore.Top))
	mainWin.SetSize(int(mainBefore.Right-mainBefore.Left), int(mainBefore.Bottom-mainBefore.Top))
}
