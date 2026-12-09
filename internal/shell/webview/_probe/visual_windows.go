//go:build windows

package main

// 像素取证：SetParent + WS_CHILD 之后，远端页面到底有没有真的画进主窗口里，
// 以及「把兄弟窗口变成子窗口」会不会破坏主窗口自身的渲染。

import (
	"fmt"
	"image/png"
	"os"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
)

func runVisual(mainWin, view application.Window) {
	mainWin.SetPosition(120, 120)
	mainWin.SetSize(900, 700)
	mainWin.SetAlwaysOnTop(true)
	mainWin.Show()
	mainWin.Focus()
	// 把浮窗挪开，先看清主窗口自己的渲染
	view.SetPosition(1700, 120)
	view.Show()
	time.Sleep(2000 * time.Millisecond)

	mainRect, ok := winRect(hwndOf(mainWin))
	if !ok {
		step("V0", "拿不到主窗口矩形")
		return
	}
	step("V0", fmt.Sprintf("main rect = %d,%d %dx%d；浮窗 rect=%v",
		mainRect.Left, mainRect.Top, mainRect.Right-mainRect.Left, mainRect.Bottom-mainRect.Top, rectString(view)))

	// 0) 基线：未重挂，主窗口自己画什么
	capture("V0b", "shot_0_baseline.png", mainRect)

	// 客户区原点（客户区坐标 → 屏幕坐标的换算基准）
	if origin, cr, ok := clientOrigin(hwndOf(mainWin)); ok {
		step("V0c", fmt.Sprintf("main client origin=%d,%d clientSize=%dx%d windowOrigin=%d,%d border=%d,%d",
			origin.X, origin.Y, cr.Right-cr.Left, cr.Bottom-cr.Top,
			mainRect.Left, mainRect.Top, origin.X-mainRect.Left, origin.Y-mainRect.Top))
	}
	// 窗口缩放因子（CSS px → 物理 px）
	step("V0d", fmt.Sprintf("main zoom=%v mainSize=%dx%d", mainWin.GetZoom(), mainWin.Width(), mainWin.Height()))

	// 1) 重挂 + 摆到客户区 (40,70,500x340)
	embedChild(mainWin, view, 40, 70, 500, 340)
	time.Sleep(2000 * time.Millisecond)
	capture("V1", "shot_1_embedded.png", mainRect)
	if r, ok := winRect(hwndOf(view)); ok {
		capture("V1b", "shot_1_child.png", r)
	}

	// 1c) setVisible 语义：隐藏子窗口后主窗口应恢复干净
	view.Hide()
	time.Sleep(1200 * time.Millisecond)
	capture("V1c", "shot_1c_hidden.png", mainRect)
	view.Show()
	time.Sleep(1200 * time.Millisecond)
	capture("V1d", "shot_1d_shown.png", mainRect)

	// 2) 移动主窗口：子窗口应跟着走
	mainWin.SetPosition(300, 320)
	time.Sleep(1800 * time.Millisecond)
	movedRect, _ := winRect(hwndOf(mainWin))
	capture("V2", "shot_2_moved.png", movedRect)

	// 3) 越界裁剪：把子窗口摆到父客户区右边界之外
	embedChild(mainWin, view, 700, 70, 500, 340)
	time.Sleep(1800 * time.Millisecond)
	capture("V3", "shot_3_clip.png", movedRect)

	mainWin.SetAlwaysOnTop(false)
}

func capture(tag, path string, r rect) {
	if err := captureScreenRect(path, r); err != nil {
		step(tag, path+" 截图失败: "+err.Error())
		return
	}
	step(tag, path+" "+summarizeFile(path))
}

func summarizeFile(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return "open failed: " + err.Error()
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		return "decode failed: " + err.Error()
	}
	return summarize(img)
}

func rectString(w application.Window) string {
	r, ok := winRect(hwndOf(w))
	if !ok {
		return "n/a"
	}
	return fmt.Sprintf("%d,%d %dx%d", r.Left, r.Top, r.Right-r.Left, r.Bottom-r.Top)
}

// embedChild 把 view 挂成主窗口的子窗口并摆放。
func embedChild(mainWin, view application.Window, x, y, w, h int) {
	mainHWND := hwndOf(mainWin)
	viewHWND := hwndOf(view)
	if mainHWND == 0 || viewHWND == 0 {
		step("EMBED", "HWND 不可用")
		return
	}
	if parentOf(viewHWND) != mainHWND {
		pSetParent.Call(viewHWND, mainHWND)
		style := styleOf(viewHWND)
		style |= wsChild
		style &^= wsPopup
		setStyle(viewHWND, style)
	}
	pMoveWindow.Call(viewHWND, uintptr(x), uintptr(y), uintptr(w), uintptr(h), 1)
	step("EMBED", fmt.Sprintf("parent=0x%x style=0x%x move=(%d,%d %dx%d)",
		parentOf(viewHWND), styleOf(viewHWND), x, y, w, h))
}
