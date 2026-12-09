package webview

// Host 状态机的行为测试：用一个假 Viewport 覆盖 createBrowserViewHost 的全部分支。
// 这些用例不碰 GUI，也不依赖 Wails 应用。

import (
	"encoding/json"
	"errors"
	"sync"
	"testing"
)

type fakeViewport struct {
	mu sync.Mutex

	id     uint
	attach int
	detach int
	close  int

	attached bool
	visible  bool
	bounds   []PhysicalRect
	scripts  []string
	evals    []string

	navURLs    []string
	navErr     error
	currentURL string

	evalFunc func(script string) ([]byte, error)

	attachErr error
}

func (f *fakeViewport) WindowID() uint {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.id
}

func (f *fakeViewport) Attach() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.attachErr != nil {
		return f.attachErr
	}
	f.attach++
	f.attached = true
	return nil
}

func (f *fakeViewport) Detach() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.detach++
	f.attached = false
	return nil
}

func (f *fakeViewport) SetBounds(bounds PhysicalRect) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.bounds = append(f.bounds, bounds)
}

func (f *fakeViewport) SetVisible(visible bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.visible = visible
}

func (f *fakeViewport) Navigate(rawURL string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.navErr != nil {
		return f.navErr
	}
	f.navURLs = append(f.navURLs, rawURL)
	f.currentURL = rawURL
	return nil
}

func (f *fakeViewport) ExecJS(script string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.scripts = append(f.scripts, script)
	return nil
}

func (f *fakeViewport) Eval(script string) ([]byte, error) {
	f.mu.Lock()
	evalFunc := f.evalFunc
	f.evals = append(f.evals, script)
	current := f.currentURL
	f.mu.Unlock()
	if evalFunc != nil {
		return evalFunc(script)
	}
	return json.Marshal(map[string]any{"title": "t", "url": current})
}

func (f *fakeViewport) CurrentURL() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.currentURL
}

func (f *fakeViewport) Close() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.close++
}

func (f *fakeViewport) lastBound(t *testing.T) PhysicalRect {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.bounds) == 0 {
		t.Fatalf("没有记录到任何 bounds")
	}
	return f.bounds[len(f.bounds)-1]
}

func newHostWithFake(view *fakeViewport) (*Host, *int) {
	calls := 0
	host := NewHost(func(string) (Viewport, error) {
		calls++
		return view, nil
	})
	return host, &calls
}

func TestHostAttachCreatesViewAndPositions(t *testing.T) {
	view := &fakeViewport{id: 42}
	host, calls := newHostWithFake(view)

	result, err := host.Attach(MainHostID, Rect{X: 10, Y: 20, Width: 300, Height: 200}, Scale{ScaleFactor: 1.5})
	if err != nil {
		t.Fatalf("Attach 失败: %v", err)
	}
	if !result.Attached || result.WebContentsID != 42 {
		t.Fatalf("Attach 返回 %+v, want {true 42}", result)
	}
	if *calls != 1 {
		t.Fatalf("factory 被调用 %d 次, want 1", *calls)
	}
	want := PhysicalRect{X: 15, Y: 30, Width: 450, Height: 300}
	if got := view.lastBound(t); got != want {
		t.Fatalf("bounds = %+v, want %+v", got, want)
	}
	// attach 之后 visible 标记为 true（browser-view.cjs:167），但 SetVisible 由调用方决定。
	if result.WebContentsID != view.id {
		t.Fatalf("WebContentsID = %d, want %d", result.WebContentsID, view.id)
	}
}

func TestHostAttachIsIdempotent(t *testing.T) {
	view := &fakeViewport{id: 1}
	host, calls := newHostWithFake(view)

	if _, err := host.Attach(MainHostID, Rect{Width: 10, Height: 10}, Scale{}); err != nil {
		t.Fatalf("第一次 Attach 失败: %v", err)
	}
	if _, err := host.Attach(MainHostID, Rect{Width: 20, Height: 20}, Scale{}); err != nil {
		t.Fatalf("第二次 Attach 失败: %v", err)
	}
	if *calls != 1 {
		t.Fatalf("factory 被调用 %d 次, want 1", *calls)
	}
	if view.attach != 1 {
		t.Fatalf("view.Attach 被调用 %d 次, want 1", view.attach)
	}
	if got := view.lastBound(t); got.Width != 20 {
		t.Fatalf("第二次 attach 没更新 bounds: %+v", got)
	}
}

func TestHostAttachPropagatesViewportError(t *testing.T) {
	view := &fakeViewport{attachErr: errors.New("boom")}
	host, _ := newHostWithFake(view)
	if _, err := host.Attach(MainHostID, Rect{Width: 1, Height: 1}, Scale{}); err == nil {
		t.Fatal("view.Attach 出错时 Host.Attach 必须返回错误")
	}
}

func TestHostWithoutFactoryReportsUnavailable(t *testing.T) {
	host := NewHost(nil)
	if _, err := host.Attach(MainHostID, Rect{Width: 1, Height: 1}, Scale{}); !errors.Is(err, ErrViewportUnavailable) {
		t.Fatalf("err = %v, want ErrViewportUnavailable", err)
	}
}

func TestHostSetBoundsUnknownHost(t *testing.T) {
	host, _ := newHostWithFake(&fakeViewport{})
	if host.SetBounds(MainHostID, Rect{Width: 1, Height: 1}, Scale{}) {
		t.Fatal("没有宿主条目时 SetBounds 必须返回 false")
	}
}

func TestHostSetVisibleSkipsWhenNotAttached(t *testing.T) {
	// browser-view.cjs:178-186：只有 attached 时才真的调 setVisible；visible 标记一定会更新。
	view := &fakeViewport{id: 3}
	host, _ := newHostWithFake(view)
	if _, err := host.Attach(MainHostID, Rect{Width: 5, Height: 5}, Scale{}); err != nil {
		t.Fatalf("Attach 失败: %v", err)
	}
	if _, err := host.Detach(MainHostID); err != nil {
		t.Fatalf("Detach 失败: %v", err)
	}
	view.visible = false
	if !host.SetVisible(MainHostID, true) {
		t.Fatal("宿主存在时 SetVisible 必须返回 true")
	}
	if view.visible {
		t.Fatal("已 detach 的视图不应被 SetVisible(true) 打开")
	}
	// 重新 attach 之后才应该真的下发给视图。
	if _, err := host.Attach(MainHostID, Rect{Width: 5, Height: 5}, Scale{}); err != nil {
		t.Fatalf("二次 Attach 失败: %v", err)
	}
	if !host.SetVisible(MainHostID, true) {
		t.Fatal("SetVisible 应返回 true")
	}
	if !view.visible {
		t.Fatal("attached 之后 SetVisible(true) 必须下发到视图")
	}
}

func TestHostDetachTwiceIsNoOp(t *testing.T) {
	view := &fakeViewport{id: 4}
	host, _ := newHostWithFake(view)
	if _, err := host.Attach(MainHostID, Rect{Width: 5, Height: 5}, Scale{}); err != nil {
		t.Fatalf("Attach 失败: %v", err)
	}
	if detached, err := host.Detach(MainHostID); err != nil || !detached {
		t.Fatalf("第一次 Detach 应返回 (true,nil): %v %v", detached, err)
	}
	if detached, err := host.Detach(MainHostID); err != nil || detached {
		t.Fatalf("第二次 Detach 应返回 (false,nil): %v %v", detached, err)
	}
	if view.detach != 1 {
		t.Fatalf("view.Detach 被调用 %d 次, want 1", view.detach)
	}
}

func TestHostDestroyRemovesEntryAndClosesView(t *testing.T) {
	view := &fakeViewport{id: 5}
	host, _ := newHostWithFake(view)
	if _, err := host.Attach(MainHostID, Rect{Width: 5, Height: 5}, Scale{}); err != nil {
		t.Fatalf("Attach 失败: %v", err)
	}
	if !host.Destroy(MainHostID) {
		t.Fatal("Destroy 应返回 true")
	}
	if view.close != 1 {
		t.Fatalf("view.Close 被调用 %d 次, want 1", view.close)
	}
	if host.View(MainHostID) != nil {
		t.Fatal("Destroy 之后不应再有视图")
	}
	if host.Destroy(MainHostID) {
		t.Fatal("重复 Destroy 应返回 false")
	}
}

func TestHostNavigateValidatesURL(t *testing.T) {
	view := &fakeViewport{id: 6}
	host, _ := newHostWithFake(view)
	if _, err := host.Navigate(MainHostID, "file:///c:/x.html"); err == nil {
		t.Fatal("非 http(s) 地址必须被拒绝")
	}
	got, err := host.Navigate(MainHostID, "https://example.com/a")
	if err != nil {
		t.Fatalf("Navigate 失败: %v", err)
	}
	if got != "https://example.com/a" {
		t.Fatalf("返回 url = %q", got)
	}
	if len(view.navURLs) != 1 {
		t.Fatalf("view.Navigate 被调用 %d 次, want 1", len(view.navURLs))
	}
}

func TestHostExecuteJavaScriptUnknownHost(t *testing.T) {
	host, _ := newHostWithFake(&fakeViewport{})
	if _, err := host.ExecuteJavaScript(MainHostID, "1"); err == nil {
		t.Fatal("没有视图时必须报错")
	}
	if err := host.ExecJavaScriptOnly(MainHostID, "1"); err == nil {
		t.Fatal("没有视图时必须报错")
	}
}

func TestHostNetworkPolicyDefaultsAndUpdate(t *testing.T) {
	view := &fakeViewport{id: 7}
	host, _ := newHostWithFake(view)
	// browser-view.cjs:227-232：条目不存在时 SetNetworkPolicy 返回 false。
	if host.SetNetworkPolicy(MainHostID, "offline") {
		t.Fatal("没有视图条目时 SetNetworkPolicy 必须返回 false")
	}
	if _, err := host.Attach(MainHostID, Rect{Width: 5, Height: 5}, Scale{}); err != nil {
		t.Fatalf("Attach 失败: %v", err)
	}
	if got := host.NetworkPolicy(MainHostID); got != defaultNetworkPolicy {
		t.Fatalf("默认策略 = %q, want %q", got, defaultNetworkPolicy)
	}
	if !host.SetNetworkPolicy(MainHostID, "offline") {
		t.Fatal("SetNetworkPolicy 应返回 true")
	}
	if got := host.NetworkPolicy(MainHostID); got != "offline" {
		t.Fatalf("策略 = %q, want offline", got)
	}
	if !host.SetNetworkPolicy(MainHostID, "") {
		t.Fatal("空策略应回落为 inherit 并返回 true")
	}
	if got := host.NetworkPolicy(MainHostID); got != defaultNetworkPolicy {
		t.Fatalf("空策略之后 = %q, want %q", got, defaultNetworkPolicy)
	}
}

func TestHostStatusUnknownHostReportsAttachedLikeElectron(t *testing.T) {
	host, _ := newHostWithFake(&fakeViewport{id: 8})
	// main.cjs:631-636：host 存在即 attached:true，条目不存在时 id=0、url=''。
	status := host.Status(MainHostID)
	if !status.Attached || status.WebContentsID != 0 || status.URL != "" {
		t.Fatalf("Status = %+v, want {true 0 \"\"}", status)
	}
	if _, ok := host.WebContentsID(MainHostID); ok {
		t.Fatal("没有条目时 WebContentsID 应返回 false")
	}
	if got := host.CurrentURL(MainHostID); got != "" {
		t.Fatalf("CurrentURL = %q, want 空", got)
	}
}

func TestHostDestroyAll(t *testing.T) {
	view := &fakeViewport{id: 9}
	host, _ := newHostWithFake(view)
	if _, err := host.Attach("a", Rect{Width: 1, Height: 1}, Scale{}); err != nil {
		t.Fatalf("Attach a 失败: %v", err)
	}
	if _, err := host.Attach("b", Rect{Width: 1, Height: 1}, Scale{}); err != nil {
		t.Fatalf("Attach b 失败: %v", err)
	}
	host.DestroyAll()
	if host.View("a") != nil || host.View("b") != nil {
		t.Fatal("DestroyAll 之后不应还有视图")
	}
}

func TestHostPartition(t *testing.T) {
	host := NewHost(nil)
	if host.Partition() != BrowserPartition {
		t.Fatalf("partition = %q, want %q", host.Partition(), BrowserPartition)
	}
}
