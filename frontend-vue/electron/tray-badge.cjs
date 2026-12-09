'use strict'

function normalizeUnread(value) {
  const n = Number(value)
  if (!Number.isFinite(n) || n <= 0) return 0
  return Math.min(999, Math.floor(n))
}

function trayTooltip(count, base = 'Chiron') {
  const n = normalizeUnread(count)
  return n > 0 ? `${base} · ${n} 条未读通知` : base
}

function showWindowLabel(count) {
  const n = normalizeUnread(count)
  return n > 0 ? `显示主窗口（${n} 条未读）` : '显示主窗口'
}

module.exports = { normalizeUnread, trayTooltip, showWindowLabel }
