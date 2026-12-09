package webview

// 设备侧浏览器操作：frontend-vue/electron/device-browser.cjs 的 Go 对等实现。
//
// 调用链（迁移前后不变）：python 引擎的 browser 工具 → 网关 /ws/device-fs →
// 壳进程的 device-fs 客户端 → `op == 'browser'` 时把 data_b64 解成请求交给本文件。
// 唯一区别是原实现靠 `view.webContents.executeJavaScript`（G6），这里靠 Viewport.Eval。
//
// 与 Electron 的差异（必须在 gaps.md 里看得见）：
//   - `screenshot` 不可实现：原实现是 `wc.capturePage().toPNG()`，Wails v3.1.0 没有页面截图 API；
//   - `title` 要多一次 Eval 才拿得到（Electron 的 wc.getTitle() 是本地属性）。

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	// BrowserDefaultTimeoutMS 抄自 device-browser.cjs:4。
	BrowserDefaultTimeoutMS = 15000

	// selectorSnippetLimit / eventTargetLimit / eventDetailLimit 抄自 .cjs 的 slice 上限。
	selectorSnippetLimit = 120
	eventTargetLimit     = 2000
	eventDetailLimit     = 200

	// readTextLimit / readHTMLLimit 抄自 device-browser.cjs:217-218。
	readTextLimit = 8000
	readHTMLLimit = 20000
)

// Selector 对应 normalizeSelector 的返回值。
type Selector struct {
	Kind  string `json:"kind"`
	Value string `json:"value,omitempty"`
	Label string `json:"label,omitempty"`
}

// NormalizeSelector 逐行移植 device-browser.cjs:6-20。
func NormalizeSelector(raw string) Selector {
	value := strings.TrimSpace(raw)
	if value == "" {
		return Selector{Kind: "none"}
	}
	if strings.HasPrefix(value, "text=") {
		return Selector{Kind: "text", Value: trimQuotes(value[5:])}
	}
	if strings.HasPrefix(value, "role=") {
		rest := value[5:]
		index := strings.Index(rest, "[")
		role := rest
		label := ""
		if index >= 0 {
			role = rest[:index]
			label = trimQuotes(strings.TrimSuffix(rest[index+1:], "]"))
			label = strings.TrimPrefix(label, "name=")
			label = trimQuotes(label)
		}
		return Selector{Kind: "role", Value: strings.TrimSpace(role), Label: label}
	}
	return Selector{Kind: "css", Value: value}
}

// trimQuotes 复刻 `.replace(/^["']|["']$/g, ”)`。
func trimQuotes(value string) string {
	return strings.Trim(value, `"'`)
}

// BuildResolverSource 逐行移植 device-browser.cjs:22-63（注入页面的选择器解析器）。
func BuildResolverSource() string {
	return `(() => {
    const norm = (raw) => {
      const s = String(raw || '').trim();
      if (!s) return { kind: 'none' };
      if (s.startsWith('text=')) return { kind: 'text', value: s.slice(5).replace(/^["']|["']$/g, '') };
      if (s.startsWith('role=')) {
        const rest = s.slice(5);
        const i = rest.indexOf('[');
        const role = (i < 0 ? rest : rest.slice(0, i)).trim();
        const label = i < 0 ? '' : rest.slice(i + 1).replace(/]$/, '').replace(/^name=["']?|["']?$/g, '');
        return { kind: 'role', value: role, label };
      }
      return { kind: 'css', value: s };
    };
    return (raw) => {
      const q = norm(raw);
      if (q.kind === 'none') return null;
      if (q.kind === 'css') {
        try { return document.querySelector(q.value); } catch (e) { return null; }
      }
      const all = Array.from(document.querySelectorAll('*'));
      if (q.kind === 'text') {
        return all.find((el) => (el.innerText || '').trim().includes(q.value)) || null;
      }
      const roleOf = (el) => {
        const explicit = el.getAttribute && el.getAttribute('role');
        if (explicit) return explicit;
        if (el.matches && el.matches('button,input[type=button],input[type=submit]')) return 'button';
        if (el.matches && el.matches('a[href]')) return 'link';
        if (el.matches && el.matches('input,textarea')) return 'textbox';
        return '';
      };
      return all.find((el) => {
        if (roleOf(el) !== q.value) return false;
        if (!q.label) return true;
        const name = (el.innerText || (el.getAttribute && el.getAttribute('aria-label')) || el.value || '').trim();
        return name.includes(q.label);
      }) || null;
    };
  })()`
}

// BuildPaintSource 逐行移植 device-browser.cjs:65-111（命中后画框）。
func BuildPaintSource(label string, seq int) string {
	payload, err := json.Marshal(struct {
		Label string `json:"label"`
		Seq   int    `json:"seq"`
		TTL   int    `json:"ttl"`
	}{Label: label, Seq: seq, TTL: HighlightTTLMs})
	if err != nil {
		payload = []byte(`{"label":"","seq":0,"ttl":1600}`)
	}
	return `(() => {
    const P = ` + string(payload) + `;
    const el = document.__chironTarget;
    if (!el) return { ok: false };
    const r = el.getBoundingClientRect();
    let host = document.getElementById('__chiron_action_overlay__');
    if (!host) {
      host = document.createElement('div');
      host.id = '__chiron_action_overlay__';
      host.style.cssText = 'position:fixed;inset:0;pointer-events:none;z-index:2147483647;';
      (document.body || document.documentElement).appendChild(host);
    }
    const box = document.createElement('div');
    box.style.cssText = [
      'position:fixed',
      'left:' + r.left + 'px',
      'top:' + r.top + 'px',
      'width:' + r.width + 'px',
      'height:' + r.height + 'px',
      'border:2px solid #2f7cf6',
      'border-radius:4px',
      'box-sizing:border-box',
      'transition:opacity 240ms ease',
      'opacity:1',
    ].join(';');
    if (P.label) {
      const badge = document.createElement('div');
      badge.textContent = (P.seq ? P.seq + ' ' : '') + P.label;
      badge.style.cssText = 'position:absolute;left:-2px;top:-22px;padding:2px 6px;border-radius:4px;' +
        'font:600 12px/1.6 system-ui,sans-serif;color:#fff;background:#2f7cf6;white-space:nowrap;' +
        'max-width:360px;overflow:hidden;text-overflow:ellipsis;';
      box.appendChild(badge);
    }
    host.appendChild(box);
    setTimeout(() => {
      box.style.opacity = '0';
      setTimeout(() => box.remove(), 260);
    }, P.ttl);
    return { ok: true };
  })()`
}

// BrowserRequest 是 handleBrowserOp 的 request（device-browser.cjs:114-116）。
type BrowserRequest struct {
	Op        string         `json:"op"`
	Params    map[string]any `json:"params"`
	SessionID string         `json:"session_id"`
}

// BrowserEvent 对应 .cjs 里 push 出来的事件项，字段名不能改（网关把它原样转给前端）。
type BrowserEvent struct {
	Phase     string `json:"phase"`
	Action    string `json:"action"`
	Target    string `json:"target"`
	Detail    string `json:"detail"`
	ElapsedMS int64  `json:"elapsed_ms"`
	At        int64  `json:"at"`
}

// BrowserOpResult 对应 .cjs 的 { result, events }。
type BrowserOpResult struct {
	Result map[string]any `json:"result"`
	Events []BrowserEvent `json:"events"`
}

// BrowserOps 是 handleBrowserOp 的等价物。GetView 对应 device-fs.cjs:853 的
// `getView: () => getActiveBrowserView()`：拿当前活动视图，忽略 session_id。
type BrowserOps struct {
	GetView func() Viewport
	// Policy 返回当前宿主视图的网络策略（browser-view.cjs:74 的 policy）。
	Policy func() string
	Now    func() time.Time
}

func (o *BrowserOps) now() time.Time {
	if o != nil && o.Now != nil {
		return o.Now()
	}
	return time.Now()
}

func (o *BrowserOps) policy() string {
	if o != nil && o.Policy != nil {
		return o.Policy()
	}
	return defaultNetworkPolicy
}

func (o *BrowserOps) view() Viewport {
	if o == nil || o.GetView == nil {
		return nil
	}
	return o.GetView()
}

// Handle 逐行移植 device-browser.cjs:113-290。
func (o *BrowserOps) Handle(request BrowserRequest) (BrowserOpResult, error) {
	op := strings.TrimSpace(request.Op)
	params := request.Params
	if params == nil {
		params = map[string]any{}
	}
	started := o.now()
	events := make([]BrowserEvent, 0, 4)
	push := func(phase, target, detail string) {
		events = append(events, BrowserEvent{
			Phase:     phase,
			Action:    defaultString(op, "unknown"),
			Target:    truncate(target, eventTargetLimit),
			Detail:    truncate(detail, eventDetailLimit),
			ElapsedMS: o.now().Sub(started).Milliseconds(),
			At:        o.now().UnixMilli(),
		})
	}

	if op == "" {
		return BrowserOpResult{}, errors.New("browser op is required")
	}
	view := o.view()
	if view == nil {
		return BrowserOpResult{}, errors.New(
			"browser view is not available: open the browser panel in the desktop app first")
	}

	push("start", firstString(params, "url", "selector"), "开始 "+op)

	locate := func(selector string) (string, error) {
		script := `(() => {
         const resolve = ` + BuildResolverSource() + `;
         const el = resolve(` + quoteJS(selector) + `);
         if (el) { document.__chironTarget = el; return { ok: true, tag: el.tagName }; }
         return { ok: false };
       })()`
		raw, err := view.Eval(script)
		if err != nil {
			return "", err
		}
		var found struct {
			OK  bool   `json:"ok"`
			Tag string `json:"tag"`
		}
		if err := json.Unmarshal(raw, &found); err != nil {
			return "", err
		}
		if !found.OK {
			return "", fmt.Errorf("element not found for selector: %s", truncate(selector, selectorSnippetLimit))
		}
		tag := found.Tag
		if tag == "" {
			tag = "元素"
		}
		push("element", selector, "命中 "+tag)
		label := stringParam(params, "label")
		if label == "" {
			label = op
		}
		_ = view.ExecJS(BuildPaintSource(label, 0))
		return tag, nil
	}

	switch op {
	case "navigate":
		target := strings.TrimSpace(stringParam(params, "url"))
		if target == "" {
			return BrowserOpResult{}, errors.New("url is required")
		}
		if !IsAllowedNavigationURL(target) {
			return BrowserOpResult{}, fmt.Errorf("navigation not allowed: %s", target)
		}
		// G8 的部分执法点：offline 策略下只允许本地地址（原实现是 onBeforeRequest 拦子请求，
		// 这里只能拦顶层导航，边界见 gaps.md）。
		if !ShouldAllowNetworkRequest(target, o.policy()) {
			return BrowserOpResult{}, fmt.Errorf("offline policy blocked navigation: %s", truncate(target, urlLogLimit))
		}
		if err := view.Navigate(target); err != nil {
			return BrowserOpResult{}, err
		}
		push("done", target, "页面已加载")
		meta := o.pageMeta(view)
		return BrowserOpResult{
			Result: map[string]any{"url": meta.URL, "title": meta.Title, "status": 0},
			Events: events,
		}, nil

	case "click":
		if _, err := locate(stringParam(params, "selector")); err != nil {
			return BrowserOpResult{}, err
		}
		if err := view.ExecJS(`(() => { const el = document.__chironTarget; if (!el) return false; el.click(); return true; })()`); err != nil {
			return BrowserOpResult{}, err
		}
		push("done", "", "已点击")
		meta := o.pageMeta(view)
		return BrowserOpResult{
			Result: map[string]any{"ok": true, "url": meta.URL, "title": meta.Title},
			Events: events,
		}, nil

	case "type":
		if _, err := locate(stringParam(params, "selector")); err != nil {
			return BrowserOpResult{}, err
		}
		text := stringParam(params, "text")
		script := `(() => {
           const el = document.__chironTarget;
           if (!el) return false;
           el.focus();
           el.value = ` + quoteJS(text) + `;
           el.dispatchEvent(new Event('input', { bubbles: true }));
           el.dispatchEvent(new Event('change', { bubbles: true }));
           return true;
         })()`
		if err := view.ExecJS(script); err != nil {
			return BrowserOpResult{}, err
		}
		push("done", "", fmt.Sprintf("已输入 %d 字符", len([]rune(text))))
		meta := o.pageMeta(view)
		return BrowserOpResult{
			Result: map[string]any{"ok": true, "url": meta.URL, "title": meta.Title},
			Events: events,
		}, nil

	case "read":
		if _, err := locate(stringParam(params, "selector")); err != nil {
			return BrowserOpResult{}, err
		}
		raw, err := view.Eval(`(() => {
           const el = document.__chironTarget;
           if (!el) return { text: '', html: '' };
           return { text: el.innerText || '', html: el.innerHTML || '' };
         })()`)
		if err != nil {
			return BrowserOpResult{}, err
		}
		var out struct {
			Text string `json:"text"`
			HTML string `json:"html"`
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			return BrowserOpResult{}, err
		}
		push("done", "", "已读取元素")
		meta := o.pageMeta(view)
		text := truncate(out.Text, readTextLimit)
		html := truncate(out.HTML, readHTMLLimit)
		return BrowserOpResult{
			Result: map[string]any{
				"text":      text,
				"html":      html,
				"truncated": len([]rune(out.Text)) > readTextLimit || len([]rune(out.HTML)) > readHTMLLimit,
				"url":       meta.URL,
				"title":     meta.Title,
			},
			Events: events,
		}, nil

	case "screenshot":
		// 原实现：wc.capturePage().toPNG()。Wails v3.1.0 没有页面截图 API（见 gaps.md G6 结论）。
		return BrowserOpResult{}, errors.New(
			"browser screenshot is not supported on this client: " +
				"Wails v3.1.0 exposes no page-capture API; use the CDP target instead")

	case "scroll":
		direction := stringParam(params, "direction")
		if direction == "" {
			direction = "down"
		}
		amount := 500
		if value, ok := numberParam(params, "amount"); ok {
			amount = int(value)
		}
		var delta [2]int
		switch direction {
		case "down":
			delta = [2]int{0, amount}
		case "up":
			delta = [2]int{0, -amount}
		case "right":
			delta = [2]int{amount, 0}
		case "left":
			delta = [2]int{-amount, 0}
		default:
			return BrowserOpResult{}, errors.New("direction must be up/down/left/right")
		}
		if err := view.ExecJS(fmt.Sprintf("window.scrollBy(%d, %d)", delta[0], delta[1])); err != nil {
			return BrowserOpResult{}, err
		}
		push("done", "", "滚动 "+direction)
		meta := o.pageMeta(view)
		return BrowserOpResult{
			Result: map[string]any{
				"ok": true, "direction": direction, "amount": amount,
				"url": meta.URL, "title": meta.Title,
			},
			Events: events,
		}, nil

	case "get_state":
		raw, err := view.Eval(`(() => {
           const t = document.body ? document.body.innerText || '' : '';
           return { text: t.slice(0, 8000), full: t.length };
         })()`)
		if err != nil {
			return BrowserOpResult{}, err
		}
		var out struct {
			Text string `json:"text"`
			Full int    `json:"full"`
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			return BrowserOpResult{}, err
		}
		push("done", "", "已读取页面状态")
		meta := o.pageMeta(view)
		return BrowserOpResult{
			Result: map[string]any{
				"text":      out.Text,
				"truncated": out.Full > readTextLimit,
				"url":       meta.URL,
				"title":     meta.Title,
			},
			Events: events,
		}, nil

	case "tab_list", "tab_create", "tab_switch", "tab_close":
		return BrowserOpResult{}, fmt.Errorf(
			"browser %s is not supported on the desktop client: one view per session", op)

	default:
		return BrowserOpResult{}, fmt.Errorf("unsupported browser op: %s", op)
	}
}

// pageMeta 取当前页面的 url/title（Electron 的 wc.getURL()/wc.getTitle() 的等价物）。
// url 用宿主记录的当前地址；title 只能问页面（多一次 Eval）。
func (o *BrowserOps) pageMeta(view Viewport) struct{ URL, Title string } {
	meta := struct{ URL, Title string }{URL: view.CurrentURL()}
	if raw, err := view.Eval(`document.title || ''`); err == nil {
		var title string
		if json.Unmarshal(raw, &title) == nil {
			meta.Title = title
		}
	}
	return meta
}

// BrowserPayloadResult 是回给 device-fs 通道的 payload（device-fs.cjs:851-857 的展开体）。
type BrowserPayloadResult struct {
	Result map[string]any `json:"result,omitempty"`
	Events []BrowserEvent `json:"events,omitempty"`
}

// HandleBrowserPayload 是给 2d 的 BrowserHandler 钩子用的适配器。
//
// payload 是 device-fs 通道里已解 base64 的 JSON 明文（device-fs.cjs:278-287 → device-browser.cjs:113）。
// 返回体按原实现形状给出 {result, events}；调用方负责补 id/ok 两个字段
// （device-fs.cjs:855 的 `{ id, ok: true, ...result }`）。
func HandleBrowserPayload(ops *BrowserOps, payload []byte) (BrowserPayloadResult, error) {
	var request BrowserRequest
	if err := json.Unmarshal(payload, &request); err != nil {
		return BrowserPayloadResult{}, fmt.Errorf("invalid browser payload: %w", err)
	}
	outcome, err := ops.Handle(request)
	if err != nil {
		return BrowserPayloadResult{}, err
	}
	return BrowserPayloadResult{Result: outcome.Result, Events: outcome.Events}, nil
}

func defaultString(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

func stringParam(params map[string]any, key string) string {
	value, ok := params[key]
	if !ok || value == nil {
		return ""
	}
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}

func numberParam(params map[string]any, key string) (float64, bool) {
	value, ok := params[key]
	if !ok || value == nil {
		return 0, false
	}
	switch number := value.(type) {
	case float64:
		return number, true
	case float32:
		return float64(number), true
	case int:
		return float64(number), true
	case int64:
		return float64(number), true
	case json.Number:
		parsed, err := number.Float64()
		if err != nil {
			return 0, false
		}
		return parsed, true
	}
	return 0, false
}

func firstString(params map[string]any, keys ...string) string {
	for _, key := range keys {
		if value := stringParam(params, key); value != "" {
			return value
		}
	}
	return ""
}
