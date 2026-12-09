package webview

// 高亮：frontend-vue/electron/browser-highlight.cjs 的逐行移植。
//
// 三个纯函数 + 两个常量。注入脚本必须与原实现字节级等价（含注释与缩进），
// 因为它是直接扔进远端页面的可执行文本：testdata/goldens.json 里的期望值由 node 跑
// 原 .cjs 生成，HighlightScriptMatchesElectron 逐字节比对。

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"strings"
)

const (
	// HighlightTTLMs 抄自 browser-highlight.cjs:3。
	HighlightTTLMs = 1600

	// OverlayID 抄自 browser-highlight.cjs:5。
	OverlayID = "__chiron_action_overlay__"
)

// highlightPayload 的字段顺序必须与 .cjs 的 payload 字面量一致（JSON.stringify 按插入序输出）。
type highlightPayload struct {
	Selector  string  `json:"selector"`
	Label     string  `json:"label"`
	Action    string  `json:"action"`
	Seq       float64 `json:"seq"`
	TTL       int     `json:"ttl"`
	OverlayID string  `json:"overlayId"`
}

// HighlightInput 对应 buildHighlightScript 的入参。
//
// Label 用指针是刻意的：.cjs 里是 `String(input.label ?? input.action ?? ”)`，是「空值合并」
// 而不是「空串合并」——显式传 label:” 时结果是空串，只有「没传」才回落到 action。
type HighlightInput struct {
	Selector string
	Label    *string
	Action   string
	Seq      float64
}

// StringPtr 是构造 HighlightInput.Label 的便捷函数。
func StringPtr(value string) *string { return &value }

// BuildHighlightScript 逐行移植 browser-highlight.cjs:7-105。
func BuildHighlightScript(input HighlightInput) string {
	label := ""
	if input.Label != nil {
		label = *input.Label
	} else {
		label = input.Action
	}
	action := input.Action
	var seq float64
	if !isNonFinite(input.Seq) {
		// .cjs: Number.isFinite(Number(input.seq)) ? Number(input.seq) : 0 —— 不取整。
		seq = input.Seq
	}
	payload := highlightPayload{
		Selector:  input.Selector,
		Label:     label,
		Action:    action,
		Seq:       seq,
		TTL:       HighlightTTLMs,
		OverlayID: OverlayID,
	}
	return fmt.Sprintf(highlightScriptTemplate, mustJSON(payload))
}

// BuildClearScript 逐行移植 browser-highlight.cjs:107-117。
func BuildClearScript() string {
	return fmt.Sprintf(clearScriptTemplate, quoteJS(OverlayID))
}

// HighlightRequest 是校验通过之后的请求体（对应 .cjs 的 { action, selector, label, seq }）。
type HighlightRequest struct {
	Action   string `json:"action"`
	Selector string `json:"selector"`
	Label    string `json:"label"`
	Seq      int64  `json:"seq"`
}

// HighlightCheck 是 validateHighlightRequest 的结论。
type HighlightCheck struct {
	OK      bool
	Reason  string
	Request HighlightRequest
}

// ValidateHighlightRequest 逐行移植 browser-highlight.cjs:119-137。
func ValidateHighlightRequest(body []byte, expectedToken string) HighlightCheck {
	if len(bytes.TrimSpace(body)) == 0 {
		return HighlightCheck{Reason: "bad-body"}
	}
	// .cjs 只判 `!body || typeof body !== 'object'`：数组也算 object，因此 JSON 数组会走到
	// token 校验并返回 bad-token；裸字符串/数字则按 bad-body 处理。这里逐情况对齐。
	var decoded any
	if err := json.Unmarshal(body, &decoded); err != nil || decoded == nil {
		return HighlightCheck{Reason: "bad-body"}
	}
	raw, isObject := decoded.(map[string]any)
	if !isObject {
		if _, isArray := decoded.([]any); !isArray {
			return HighlightCheck{Reason: "bad-body"}
		}
		raw = map[string]any{}
	}
	token := stringField(raw, "token")
	if expectedToken == "" || token != expectedToken {
		return HighlightCheck{Reason: "bad-token"}
	}
	action := strings.TrimSpace(stringField(raw, "action"))
	if action == "" {
		return HighlightCheck{Reason: "no-action"}
	}
	selector := truncate(stringField(raw, "selector"), 2000)
	label := truncate(stringField(raw, "label"), 200)
	seq := numberField(raw, "seq")
	var seqValue int64
	if !isNonFinite(seq) && seq > 0 {
		seqValue = int64(seq) // .cjs: Math.floor(seq)
	}
	return HighlightCheck{
		OK:      true,
		Request: HighlightRequest{Action: action, Selector: selector, Label: label, Seq: seqValue},
	}
}

// stringField 复刻 `String(body.x ?? ”)`：非字符串一律当空串（数字/布尔不参与拼接）。
func stringField(body map[string]any, key string) string {
	value, ok := body[key]
	if !ok || value == nil {
		return ""
	}
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}

// numberField 复刻 `Number(body.x)`：非数值给 NaN。
func numberField(body map[string]any, key string) float64 {
	value, ok := body[key]
	if !ok || value == nil {
		return nan()
	}
	if number, ok := value.(float64); ok {
		return number
	}
	return nan()
}

func isNonFinite(value float64) bool {
	return math.IsNaN(value) || math.IsInf(value, 0)
}

func nan() float64 {
	return math.NaN()
}

// mustJSON 复刻 JSON.stringify：不转义 <、>、&，也不把 U+2028/2029 转成 \u 序列。
func mustJSON(value any) string {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return "{}"
	}
	out := strings.TrimRight(buf.String(), "\n")
	out = strings.ReplaceAll(out, `\u2028`, "\u2028")
	out = strings.ReplaceAll(out, `\u2029`, "\u2029")
	return out
}

// highlightScriptTemplate 是 browser-highlight.cjs:17-104 的原文（%s 处是 payload）。
// 不要「顺手美化」：缩进与注释都属于注入内容，改了就不再等价。
const highlightScriptTemplate = `(() => {
  const P = %s;
  try {
    const doc = document;
    let host = doc.getElementById(P.overlayId);
    if (!host) {
      host = doc.createElement('div');
      host.id = P.overlayId;
      // 覆盖层本身不吃事件：一旦吃事件，高亮就会拦住用户/agent 的下一次点击。
      host.style.cssText = 'position:fixed;inset:0;pointer-events:none;z-index:2147483647;';
      (doc.body || doc.documentElement).appendChild(host);
    }

    const paint = (rect, text, found) => {
      const box = doc.createElement('div');
      // 颜色写死是有意的：高亮必须与站点主题无关，跟着主题走会在深色站点上消失。
      const color = found ? '#2f7cf6' : '#e5484d';
      box.style.cssText = [
        'position:fixed',
        'left:' + rect.left + 'px',
        'top:' + rect.top + 'px',
        'width:' + rect.width + 'px',
        'height:' + rect.height + 'px',
        'border:2px solid ' + color,
        'border-radius:4px',
        'box-sizing:border-box',
        'box-shadow:0 0 0 9999px rgba(0,0,0,0.06)',
        'transition:opacity 240ms ease',
        'opacity:1',
      ].join(';');

      const badge = doc.createElement('div');
      const seq = P.seq ? P.seq + ' ' : '';
      badge.textContent = seq + (text || '');
      badge.style.cssText = [
        'position:absolute',
        'left:-2px',
        'top:-22px',
        'max-width:360px',
        'padding:2px 6px',
        'border-radius:4px',
        'font:600 12px/1.6 system-ui,sans-serif',
        'color:#fff',
        'background:' + color,
        'white-space:nowrap',
        'overflow:hidden',
        'text-overflow:ellipsis',
      ].join(';');
      box.appendChild(badge);
      host.appendChild(box);

      const drop = () => {
        box.style.opacity = '0';
        setTimeout(() => box.remove(), 260);
      };
      setTimeout(drop, P.ttl);
      return drop;
    };

    let rect = null;
    let text = P.label || P.action;
    if (P.selector) {
      try {
        const el = doc.querySelector(P.selector);
        if (el) {
          rect = el.getBoundingClientRect();
          const tag = el.tagName ? el.tagName.toLowerCase() : '';
          const own = (el.innerText || el.value || el.getAttribute('aria-label') || '')
            .trim().slice(0, 40);
          text = (text ? text + ' · ' : '') + (own || tag);
        }
      } catch (e) {
        // Playwright 语义的选择器（text= / role=）不是合法 CSS：退化为整页提示。
        rect = null;
      }
    }

    if (!rect || (!rect.width && !rect.height)) {
      // 定位不到也要给反馈：用户至少知道"agent 试图操作、但没找到目标"。
      rect = { left: 8, top: 8, width: Math.min(520, window.innerWidth - 16), height: 44 };
      return { ok: true, found: false, painted: 'fallback', label: text || P.action };
    }
    paint(rect, text, true);
    return { ok: true, found: true, painted: 'element', label: text };
  } catch (e) {
    return { ok: false, error: String((e && e.message) || e) };
  }
})()`

// clearScriptTemplate 是 browser-highlight.cjs:108-116 的原文。
const clearScriptTemplate = `(() => {
  try {
    const el = document.getElementById(%s);
    if (el) el.remove();
    return { ok: true };
  } catch (e) {
    return { ok: false, error: String((e && e.message) || e) };
  }
})()`
