package webview

// 与真实 .cjs 的对拍：testdata/goldens.json 由 _probe/gen_goldens.cjs 用 node 直接跑
// frontend-vue/electron/browser-view.cjs、browser-highlight.cjs、browser-cdp.cjs、
// device-browser.cjs 生成。这里逐组比对，任何一行不齐都会红。

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"
)

type goldens struct {
	IsAllowedNavigationURL []struct {
		URL      string `json:"url"`
		Expected bool   `json:"expected"`
	} `json:"isAllowedNavigationUrl"`
	ToViewBounds []struct {
		Rect struct {
			X      json.RawMessage `json:"x"`
			Y      json.RawMessage `json:"y"`
			Width  json.RawMessage `json:"width"`
			Height json.RawMessage `json:"height"`
		} `json:"rect"`
		Options struct {
			ZoomFactor  float64 `json:"zoomFactor"`
			ScaleFactor float64 `json:"scaleFactor"`
		} `json:"options"`
		Expected struct {
			X      *int `json:"x"`
			Y      *int `json:"y"`
			Width  *int `json:"width"`
			Height *int `json:"height"`
		} `json:"expected"`
	} `json:"toViewBounds"`
	ShouldShowView []struct {
		State struct {
			Visible   bool `json:"visible"`
			Minimized bool `json:"minimized"`
			Bounds    *struct {
				Width  float64 `json:"width"`
				Height float64 `json:"height"`
			} `json:"bounds"`
		} `json:"state"`
		Expected bool `json:"expected"`
	} `json:"shouldShowView"`
	CDPEndpoint []struct {
		Port     json.RawMessage `json:"port"`
		Expected *string         `json:"expected"`
	} `json:"cdpEndpoint"`
	PickViewPage []struct {
		URLs          []string `json:"urls"`
		URL           string   `json:"url"`
		MatchURL      *string  `json:"matchUrl"`
		ExpectedIndex int      `json:"expectedIndex"`
	} `json:"pickViewPage"`
	ShouldAllowNetworkRequest []struct {
		URL     string `json:"url"`
		Policy  string `json:"policy"`
		Allowed bool   `json:"allowed"`
	} `json:"shouldAllowNetworkRequest"`
	BuildHighlightScript []struct {
		Input struct {
			Selector string  `json:"selector"`
			Label    *string `json:"label"`
			Action   string  `json:"action"`
			Seq      any     `json:"seq"`
		} `json:"input"`
		Script string `json:"script"`
	} `json:"buildHighlightScript"`
	BuildClearScript         string `json:"buildClearScript"`
	ValidateHighlightRequest []struct {
		Body   json.RawMessage `json:"body"`
		Token  string          `json:"token"`
		Result struct {
			OK      bool   `json:"ok"`
			Reason  string `json:"reason"`
			Request *struct {
				Action   string `json:"action"`
				Selector string `json:"selector"`
				Label    string `json:"label"`
				Seq      int64  `json:"seq"`
			} `json:"request"`
		} `json:"result"`
	} `json:"validateHighlightRequest"`
	ParseActivePort []struct {
		Content  string  `json:"content"`
		Expected *string `json:"expected"`
	} `json:"parseActivePort"`
	BuildResolverSource string `json:"buildResolverSource"`
	BuildPaintSource    string `json:"buildPaintSource"`
	BuildPaintSourceSeq string `json:"buildPaintSourceSeq"`
	NormalizeSelector   []struct {
		Raw      string `json:"raw"`
		Expected struct {
			Kind  string `json:"kind"`
			Value string `json:"value"`
			Label string `json:"label"`
		} `json:"expected"`
	} `json:"normalizeSelector"`
}

func loadGoldens(t *testing.T) goldens {
	t.Helper()
	path := filepath.Join("testdata", "goldens.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读不到 %s：%v（先跑 node internal/shell/webview/_probe/gen_goldens.cjs）", path, err)
	}
	var data goldens
	if err := json.Unmarshal(raw, &data); err != nil {
		t.Fatalf("解析 goldens.json 失败: %v", err)
	}
	return data
}

// rawToFloat 把 JSON 里的数字/字符串/NaN(null) 转成 Go 侧 toViewBounds 的入参。
func rawToFloat(raw json.RawMessage) float64 {
	if len(raw) == 0 || string(raw) == "null" {
		return 0
	}
	var number float64
	if err := json.Unmarshal(raw, &number); err == nil {
		return number
	}
	// 字符串（'abc'）在 JS 里 Number() 之后是 NaN，经过 JSON 变成 null，上面已经处理；
	// 这里只兜底成 0，与 num() 一致。
	return 0
}

func TestIsAllowedNavigationURLMatchesElectron(t *testing.T) {
	data := loadGoldens(t)
	for _, item := range data.IsAllowedNavigationURL {
		if got := IsAllowedNavigationURL(item.URL); got != item.Expected {
			t.Errorf("IsAllowedNavigationURL(%q) = %v, want %v", item.URL, got, item.Expected)
		}
	}
}

func TestToViewBoundsMatchesElectron(t *testing.T) {
	data := loadGoldens(t)
	for i, item := range data.ToViewBounds {
		rect := Rect{
			X:      rawToFloat(item.Rect.X),
			Y:      rawToFloat(item.Rect.Y),
			Width:  rawToFloat(item.Rect.Width),
			Height: rawToFloat(item.Rect.Height),
		}
		got := ToViewBounds(rect, Scale{
			Zoom:        item.Options.ZoomFactor,
			ScaleFactor: item.Options.ScaleFactor,
		})
		want := PhysicalRect{
			X:      derefInt(item.Expected.X),
			Y:      derefInt(item.Expected.Y),
			Width:  derefInt(item.Expected.Width),
			Height: derefInt(item.Expected.Height),
		}
		if got != want {
			t.Errorf("case %d: ToViewBounds(%+v) = %+v, want %+v", i, rect, got, want)
		}
	}
}

func derefInt(value *int) int {
	if value == nil {
		return 0
	}
	return *value
}

func TestShouldShowViewMatchesElectron(t *testing.T) {
	data := loadGoldens(t)
	for i, item := range data.ShouldShowView {
		state := ViewState{Visible: item.State.Visible, Minimized: item.State.Minimized}
		if item.State.Bounds != nil {
			state.Bounds = &Rect{Width: item.State.Bounds.Width, Height: item.State.Bounds.Height}
		}
		if got := ShouldShowView(state); got != item.Expected {
			t.Errorf("case %d: ShouldShowView(%+v) = %v, want %v", i, state, got, item.Expected)
		}
	}
}

func TestCDPEndpointMatchesElectron(t *testing.T) {
	data := loadGoldens(t)
	for i, item := range data.CDPEndpoint {
		var port int
		nonInteger := false
		if len(item.Port) > 0 && string(item.Port) != "null" {
			var number float64
			if err := json.Unmarshal(item.Port, &number); err == nil {
				// .cjs 用 Number.isInteger 判定，1.5 这种应判为无效。
				if number != math.Trunc(number) {
					nonInteger = true
				}
				port = int(number)
			}
			var text string
			if err := json.Unmarshal(item.Port, &text); err == nil {
				// '9222' → JS Number() 得 9222，且 isInteger 为真。
				var parsed float64
				if json.Unmarshal([]byte(text), &parsed) == nil {
					port = int(parsed)
				}
			}
		}
		if nonInteger {
			// Go 的端口是 int，装不下 1.5；原实现在这里返回 null。跳过是唯一诚实的比对方式。
			continue
		}
		got, ok := CDPEndpoint(port)
		if item.Expected == nil {
			if ok {
				t.Errorf("case %d: CDPEndpoint(%v) = %q, want none", i, port, got)
			}
			continue
		}
		if !ok || got != *item.Expected {
			t.Errorf("case %d: CDPEndpoint(%v) = (%q,%v), want %q", i, port, got, ok, *item.Expected)
		}
	}
}

func TestPickViewPageMatchesElectron(t *testing.T) {
	data := loadGoldens(t)
	for i, item := range data.PickViewPage {
		pages := make([]*ViewPage, 0, len(item.URLs))
		for _, url := range item.URLs {
			if url == "" {
				pages = append(pages, nil)
				continue
			}
			pages = append(pages, &ViewPage{URL: url})
		}
		options := PickViewOptions{URL: item.URL}
		if item.MatchURL != nil {
			target := *item.MatchURL
			options.Matches = func(page ViewPage) bool { return page.URL == target }
		}
		hit := PickViewPage(pages, options)
		gotIndex := -1
		if hit != nil {
			for index, page := range pages {
				if page == hit {
					gotIndex = index
				}
			}
		}
		if gotIndex != item.ExpectedIndex {
			t.Errorf("case %d: PickViewPage = index %d, want %d", i, gotIndex, item.ExpectedIndex)
		}
	}
}

func TestShouldAllowNetworkRequestMatchesElectron(t *testing.T) {
	data := loadGoldens(t)
	for _, item := range data.ShouldAllowNetworkRequest {
		if got := ShouldAllowNetworkRequest(item.URL, item.Policy); got != item.Allowed {
			t.Errorf("ShouldAllowNetworkRequest(%q, %q) = %v, want %v", item.URL, item.Policy, got, item.Allowed)
		}
	}
}

func TestBuildHighlightScriptMatchesElectron(t *testing.T) {
	data := loadGoldens(t)
	for i, item := range data.BuildHighlightScript {
		var seq float64
		switch value := item.Input.Seq.(type) {
		case float64:
			seq = value
		case string:
			// JS 的 Number('abc') 是 NaN，原实现落到 0。
			seq = 0
		}
		got := BuildHighlightScript(HighlightInput{
			Selector: item.Input.Selector,
			Label:    item.Input.Label,
			Action:   item.Input.Action,
			Seq:      seq,
		})
		if got != item.Script {
			t.Errorf("case %d: 高亮脚本与 Electron 不一致\n--- got ---\n%s\n--- want ---\n%s", i, got, item.Script)
		}
	}
}

func TestBuildClearScriptMatchesElectron(t *testing.T) {
	data := loadGoldens(t)
	if got := BuildClearScript(); got != data.BuildClearScript {
		t.Errorf("清理脚本不一致\n--- got ---\n%s\n--- want ---\n%s", got, data.BuildClearScript)
	}
}

func TestValidateHighlightRequestMatchesElectron(t *testing.T) {
	data := loadGoldens(t)
	for i, item := range data.ValidateHighlightRequest {
		body := []byte(item.Body)
		if string(item.Body) == "null" {
			body = nil
		}
		got := ValidateHighlightRequest(body, item.Token)
		if got.OK != item.Result.OK {
			t.Errorf("case %d: ok = %v, want %v (reason=%q)", i, got.OK, item.Result.OK, got.Reason)
			continue
		}
		if !item.Result.OK {
			if got.Reason != item.Result.Reason {
				t.Errorf("case %d: reason = %q, want %q", i, got.Reason, item.Result.Reason)
			}
			continue
		}
		if item.Result.Request == nil {
			t.Errorf("case %d: golden 缺少 request", i)
			continue
		}
		want := HighlightRequest{
			Action:   item.Result.Request.Action,
			Selector: item.Result.Request.Selector,
			Label:    item.Result.Request.Label,
			Seq:      item.Result.Request.Seq,
		}
		if got.Request != want {
			t.Errorf("case %d: request = %+v, want %+v", i, got.Request, want)
		}
	}
}

func TestParseActivePortMatchesElectron(t *testing.T) {
	data := loadGoldens(t)
	for _, item := range data.ParseActivePort {
		got, ok := ParseActivePort(item.Content)
		if item.Expected == nil {
			if ok {
				t.Errorf("ParseActivePort(%q) = %q, want none", item.Content, got)
			}
			continue
		}
		if !ok || got != *item.Expected {
			t.Errorf("ParseActivePort(%q) = (%q,%v), want %q", item.Content, got, ok, *item.Expected)
		}
	}
}

func TestBuildResolverSourceMatchesElectron(t *testing.T) {
	data := loadGoldens(t)
	if got := BuildResolverSource(); got != data.BuildResolverSource {
		t.Errorf("选择器解析器与 Electron 不一致\n--- got ---\n%s\n--- want ---\n%s", got, data.BuildResolverSource)
	}
}

func TestBuildPaintSourceMatchesElectron(t *testing.T) {
	data := loadGoldens(t)
	if got := BuildPaintSource("点击", 0); got != data.BuildPaintSource {
		t.Errorf("画框脚本与 Electron 不一致\n--- got ---\n%s\n--- want ---\n%s", got, data.BuildPaintSource)
	}
	if got := BuildPaintSource("标签", 7); got != data.BuildPaintSourceSeq {
		t.Errorf("画框脚本(seq) 与 Electron 不一致\n--- got ---\n%s\n--- want ---\n%s", got, data.BuildPaintSourceSeq)
	}
}

func TestNormalizeSelectorMatchesElectron(t *testing.T) {
	data := loadGoldens(t)
	for _, item := range data.NormalizeSelector {
		got := NormalizeSelector(item.Raw)
		want := Selector{Kind: item.Expected.Kind, Value: item.Expected.Value, Label: item.Expected.Label}
		if got != want {
			t.Errorf("NormalizeSelector(%q) = %+v, want %+v", item.Raw, got, want)
		}
	}
}
