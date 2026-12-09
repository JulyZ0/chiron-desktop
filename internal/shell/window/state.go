package window

// 窗口位置/尺寸持久化：frontend-vue/electron/window-state.cjs(127 行) 的 Go 对等实现。
// 函数逐条对照：stateFile / loadState / saveState / grabbable / placement / track。
//
// 落盘位置与 Electron 一致：<userData>/window-state.json（main.cjs:1628/1667 用的
// 是 app.getPath('userData')，shared.cjs:3 把它定为 %APPDATA%/gh_JulyZ0_chiron）。

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

const (
	// saveDelayMS 抄自 window-state.cjs:5 的 SAVE_DELAY_MS。
	saveDelayMS = 400
	// grab 抄自 window-state.cjs:7 的 GRAB：判定「标题栏还能抓住」的抓取框。
	grabWidth  = 120
	grabHeight = 40

	stateFileName = "window-state.json"
)

// savedState 是 window-state.cjs:17-41 的磁盘结构。x/y 用指针表示「可能不存在」：
// 原实现只在 x、y 都是整数时才写入这两项。
type savedState struct {
	X         *int `json:"x,omitempty"`
	Y         *int `json:"y,omitempty"`
	Width     int  `json:"width"`
	Height    int  `json:"height"`
	Maximized bool `json:"maximized"`
}

// screenArea 对应 Electron 的 display.workArea（DIP 坐标）。
type screenArea struct {
	X      int
	Y      int
	Width  int
	Height int
}

// placementResult 对应 placement() 的返回值。原实现落屏成功时给 x/y，
// 否则只给 width/height，因此用 HasPosition 表达「有没有 x/y」。
type placementResult struct {
	X           int
	Y           int
	Width       int
	Height      int
	HasPosition bool
	Maximized   bool
}

// stateFile 对应 window-state.cjs:9-13：userData 为空时返回空串（不落盘）。
func stateFile(userDataDir string) string {
	dir := strings.TrimSpace(userDataDir)
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, stateFileName)
}

// loadState 对应 window-state.cjs:17-33：读不到/格式不对/尺寸非正整数一律返回 nil。
func loadState(file string) *savedState {
	if file == "" {
		return nil
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	var probe any
	if err := json.Unmarshal(raw, &probe); err != nil {
		return nil
	}
	if probe == nil {
		return nil
	}
	switch probe.(type) {
	case map[string]any:
	case []any:
		return nil
	default:
		return nil
	}

	// 先解到宽松结构，才能复刻「必须是整数」的判断（JSON 数字可能是浮点）。
	var loose struct {
		X         *float64 `json:"x"`
		Y         *float64 `json:"y"`
		Width     *float64 `json:"width"`
		Height    *float64 `json:"height"`
		Maximized any      `json:"maximized"`
	}
	if err := json.Unmarshal(raw, &loose); err != nil {
		return nil
	}
	if !whole(loose.Width) || !whole(loose.Height) {
		return nil
	}
	width, height := int(*loose.Width), int(*loose.Height)
	if width <= 0 || height <= 0 {
		return nil
	}

	out := &savedState{Width: width, Height: height}
	if whole(loose.X) && whole(loose.Y) {
		x, y := int(*loose.X), int(*loose.Y)
		out.X, out.Y = &x, &y
	}
	if flag, ok := loose.Maximized.(bool); ok && flag {
		out.Maximized = true
	}
	return out
}

// whole 对应 window-state.cjs:15 的 whole()：有限整数。
func whole(value *float64) bool {
	if value == nil {
		return false
	}
	f := *value
	if f != f || f > 1e9 || f < -1e9 {
		return false
	}
	return f == float64(int64(f))
}

// saveState 对应 window-state.cjs:35-41：mkdir -p、写 .tmp、再 rename。
func saveState(file string, state savedState) error {
	if file == "" {
		return fmt.Errorf("no-state-file")
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	payload, err := json.Marshal(state)
	if err != nil {
		return err
	}
	tmp := file + ".tmp"
	if err := os.WriteFile(tmp, payload, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, file)
}

// grabbable 对应 window-state.cjs:43-56：保存的窗口标题栏至少有一截留在某块屏上。
func grabbable(saved *savedState, areas []screenArea) *screenArea {
	if saved == nil || saved.X == nil || saved.Y == nil {
		return nil
	}
	x, y := *saved.X, *saved.Y
	for _, area := range areas {
		across := min(x+saved.Width, area.X+area.Width) - max(x, area.X)
		enoughWidth := across >= min(grabWidth, saved.Width)
		grabTop := y
		grabBottom := y + min(grabHeight, saved.Height)
		if enoughWidth && grabTop >= area.Y && grabBottom <= area.Y+area.Height {
			found := area
			return &found
		}
	}
	return nil
}

// placement 对应 window-state.cjs:58-81。
func placement(saved *savedState, areas []screenArea, primary *screenArea, fallback screenArea, minWidth, minHeight int) placementResult {
	base := placementResult{Width: fallback.Width, Height: fallback.Height}
	if saved == nil {
		return base
	}

	home := grabbable(saved, areas)
	area := home
	if area == nil {
		area = primary
	}
	if area == nil || area.Width <= 0 || area.Height <= 0 {
		base.Maximized = saved.Maximized
		return base
	}

	width := max(minWidth, min(saved.Width, area.Width))
	height := max(minHeight, min(saved.Height, area.Height))
	if home == nil {
		return placementResult{Width: width, Height: height, Maximized: saved.Maximized}
	}

	clamp := func(value, lo, span int) int { return max(lo, min(value, lo+span)) }
	return placementResult{
		X:           clamp(*saved.X, area.X, area.Width-width),
		Y:           clamp(*saved.Y, area.Y, area.Height-height),
		Width:       width,
		Height:      height,
		HasPosition: true,
		Maximized:   saved.Maximized,
	}
}

// stateTracker 对应 window-state.cjs:89-116 的 track()：
// resize/move/maximize/unmaximize 后延迟 400ms 落盘，close 时立即 flush。
type stateTracker struct {
	win   application.Window
	file  string
	delay time.Duration

	mu        sync.Mutex
	pending   *time.Timer
	normal    application.Rect
	hasNormal bool
}

func newStateTracker(win application.Window, file string) *stateTracker {
	return &stateTracker{win: win, file: file, delay: saveDelayMS * time.Millisecond}
}

// attach 对应 window-state.cjs:109-113 的事件表与 close 钩子。
func (t *stateTracker) attach() {
	for _, eventType := range []events.WindowEventType{
		events.Common.WindowDidResize,
		events.Common.WindowDidMove,
		events.Common.WindowMaximise,
		events.Common.WindowUnMaximise,
	} {
		t.win.OnWindowEvent(eventType, func(*application.WindowEvent) { t.schedule() })
	}
}

// schedule 对应 window-state.cjs:104-107 的 later()。
func (t *stateTracker) schedule() {
	if t == nil || t.win == nil || t.file == "" {
		return
	}
	t.mu.Lock()
	if t.pending != nil {
		t.pending.Stop()
	}
	t.pending = time.AfterFunc(t.delay, t.flush)
	t.mu.Unlock()
}

// flush 对应 window-state.cjs:95-102：最小化/全屏时不落盘（settled 判定）。
func (t *stateTracker) flush() {
	if t == nil || t.win == nil || t.file == "" {
		return
	}
	t.mu.Lock()
	if t.pending != nil {
		t.pending.Stop()
		t.pending = nil
	}
	t.mu.Unlock()

	if t.win.IsMinimised() || t.win.IsFullscreen() {
		return
	}
	state, ok := t.capture()
	if !ok {
		return
	}
	_ = saveState(t.file, state)
}

// capture 对应 window-state.cjs:85-87 的 capture()。
//
// Electron 的 getNormalBounds() 在最大化时返回还原后的矩形，Wails 的 Bounds() 返回
// 当前（最大化）矩形，所以这里自己记住最近一次非最大化时的矩形。
func (t *stateTracker) capture() (savedState, bool) {
	bounds := t.win.Bounds()
	maximized := t.win.IsMaximised()

	t.mu.Lock()
	if !maximized {
		t.normal = bounds
		t.hasNormal = true
	} else if t.hasNormal {
		bounds = t.normal
	} else {
		// 从没见过还原态尺寸：宁可不写，也不要把最大化尺寸当成正常尺寸存下去。
		t.mu.Unlock()
		return savedState{}, false
	}
	t.mu.Unlock()

	if bounds.Width <= 0 || bounds.Height <= 0 {
		return savedState{}, false
	}
	x, y := bounds.X, bounds.Y
	return savedState{X: &x, Y: &y, Width: bounds.Width, Height: bounds.Height, Maximized: maximized}, true
}
