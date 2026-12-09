'use strict'

const HIGHLIGHT_TTL_MS = 1600

const OVERLAY_ID = '__chiron_action_overlay__'

function buildHighlightScript(input = {}) {
  const payload = {
    selector: String(input.selector ?? ''),
    label: String(input.label ?? input.action ?? ''),
    action: String(input.action ?? ''),
    seq: Number.isFinite(Number(input.seq)) ? Number(input.seq) : 0,
    ttl: HIGHLIGHT_TTL_MS,
    overlayId: OVERLAY_ID,
  }

  return `(() => {
  const P = ${JSON.stringify(payload)};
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
}

function buildClearScript() {
  return `(() => {
  try {
    const el = document.getElementById(${JSON.stringify(OVERLAY_ID)});
    if (el) el.remove();
    return { ok: true };
  } catch (e) {
    return { ok: false, error: String((e && e.message) || e) };
  }
})()`
}

function validateHighlightRequest(body, expectedToken) {
  if (!body || typeof body !== 'object') return { ok: false, reason: 'bad-body' }
  const token = String(body.token ?? '')
  if (!expectedToken || token !== expectedToken) return { ok: false, reason: 'bad-token' }
  const action = String(body.action ?? '').trim()
  if (!action) return { ok: false, reason: 'no-action' }
  const selector = String(body.selector ?? '').slice(0, 2000)
  const label = String(body.label ?? '').slice(0, 200)
  const seq = Number(body.seq)
  return {
    ok: true,
    request: {
      action,
      selector,
      label,
      seq: Number.isFinite(seq) && seq > 0 ? Math.floor(seq) : 0,
    },
  }
}

module.exports = {
  HIGHLIGHT_TTL_MS,
  OVERLAY_ID,
  buildHighlightScript,
  buildClearScript,
  validateHighlightRequest,
}
