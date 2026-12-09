package window

// 快速提问窗：main.cjs:167-255 的窗口生命周期（创建 / 定位 / 失焦隐藏 / 提交 / 取消）。
//
// 页面本体（frontend-vue/electron/quick-ask.html + quick-ask.js + quick-ask.css + preload）
// 不在 P1 的 dist 里，因此窗口地址可配（CHIRON_QUICK_ASK_URL），默认按原实现的相对路径
// /quick-ask.html 请求；页面与 window.quickAsk 桥接由 P3 的 shim 补齐（见验收「不确定项」）。

import (
	"log/slog"
	"math"
	"os"
	"strings"

	"github.com/wailsapp/wails/v3/pkg/application"
)

const (
	quickAskWindowName = "quick-ask"
	// 尺寸与定位参数抄自 main.cjs:167、:222-225。
	quickAskWidth        = 560
	quickAskHeight       = 172
	quickAskMinTop       = 72
	quickAskVertFraction = 0.2
	// quickAskURLEnv 让页面地址可替换（dist 里没进 quick-ask.html 时的过渡手段）。
	quickAskURLEnv     = "CHIRON_QUICK_ASK_URL"
	defaultQuickAskURL = "/quick-ask.html"
	// 背景色取自 main.cjs:187 的深色分支 '#161a1f'。
	quickAskBackgroundRed   = 0x16
	quickAskBackgroundGreen = 0x1a
	quickAskBackgroundBlue  = 0x1f
)

// QuickAskPayload 对应 quick-ask-preload.cjs:5 的 submit(text)。
type QuickAskPayload struct {
	Text string `json:"text"`
}

// QuickAskResult 对应 main.cjs:2564-2573 的返回值。
type QuickAskResult struct {
	OK     bool   `json:"ok"`
	Reason string `json:"reason,omitempty"`
}

func quickAskURL() string {
	if url := strings.TrimSpace(os.Getenv(quickAskURLEnv)); url != "" {
		return url
	}
	return defaultQuickAskURL
}

// ensureQuickAskWindow 对应 main.cjs:173-212：只建一次，失焦即隐藏。
func (s *Service) ensureQuickAskWindow() *application.WebviewWindow {
	if s.app == nil {
		return nil
	}
	s.quickAskMu.Lock()
	defer s.quickAskMu.Unlock()

	if s.quickAsk != nil {
		return s.quickAsk
	}

	x, y := quickAskPosition()
	s.quickAsk = s.app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:            quickAskWindowName,
		Title:           "快速提问",
		URL:             quickAskURL(),
		Width:           quickAskWidth,
		Height:          quickAskHeight,
		X:               x,
		Y:               y,
		InitialPosition: application.WindowXY,
		Frameless:       true,
		DisableResize:   true,
		AlwaysOnTop:     true,
		Hidden:          true,
		HideOnFocusLost: true,
		BackgroundColour: application.NewRGB(
			quickAskBackgroundRed, quickAskBackgroundGreen, quickAskBackgroundBlue,
		),
		Windows: application.WindowsWindow{
			// skipTaskbar: true（main.cjs:185）在 Wails 里只有创建期的静态开关。
			HiddenOnTaskbar: true,
		},
	})
	return s.quickAsk
}

// quickAskPosition 复刻 main.cjs:220-225：主屏 workArea 水平居中，纵向 20%（至少 72）。
//
// Electron 用 screen.getCursorScreenPoint() 跟随光标所在屏；Wails v3.1.0 没有光标坐标 API
// （inventory-ipc.md 的 G14），这里退化为主屏。
func quickAskPosition() (int, int) {
	_, primary := workAreas()
	if primary == nil {
		return 0, 0
	}
	x := primary.X + (primary.Width-quickAskWidth)/2
	offset := int(math.Round(float64(primary.Height-quickAskHeight) * quickAskVertFraction))
	if offset < quickAskMinTop {
		offset = quickAskMinTop
	}
	return x, primary.Y + offset
}

// showQuickAskWindow 对应 main.cjs:214-243：定位 → 显示 → 聚焦 → 重置。
func (s *Service) showQuickAskWindow() bool {
	win := s.ensureQuickAskWindow()
	if win == nil {
		return false
	}
	x, y := quickAskPosition()
	win.SetPosition(x, y)
	win.Show()
	win.Focus()
	win.EmitEvent(channelQuickAskReset)
	return true
}

// hideQuickAskWindow 对应 main.cjs:2575-2578 与 :199-203。
func (s *Service) hideQuickAskWindow() {
	s.quickAskMu.Lock()
	win := s.quickAsk
	s.quickAskMu.Unlock()
	if win != nil {
		win.Hide()
	}
}

// triggerQuickAsk 对应 main.cjs:249-255：快捷提问窗打不开就把请求转给主窗口。
func (s *Service) triggerQuickAsk() {
	if s.showQuickAskWindow() {
		return
	}
	win, err := s.mainWindow()
	if err != nil {
		slog.Warn("快捷提问触发失败：没有可用的主窗口", "err", err)
		return
	}
	s.showMainWindow()
	win.EmitEvent(channelQuickAsk)
}

// QuickAskSubmit 对应 main.cjs:2564-2573：trim + 8000 字符上限 + 空串拒收，
// 然后隐藏快捷窗、唤起主窗、把文本推给主窗。
func (s *Service) QuickAskSubmit(payload QuickAskPayload) QuickAskResult {
	text := strings.TrimSpace(payload.Text)
	if len(text) > 8000 {
		text = truncateRunes(text, 8000)
	}
	if text == "" {
		return QuickAskResult{OK: false, Reason: "empty"}
	}
	win, err := s.mainWindow()
	if err != nil {
		return QuickAskResult{OK: false, Reason: "no-window"}
	}
	s.hideQuickAskWindow()
	s.showMainWindow()
	win.EmitEvent(channelQuickAskText, map[string]any{"text": text})
	return QuickAskResult{OK: true}
}

// QuickAskCancel 对应 main.cjs:2575-2578：只隐藏，不做别的。
func (s *Service) QuickAskCancel() {
	s.hideQuickAskWindow()
}
