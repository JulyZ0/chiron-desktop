'use strict'

const BROWSER_PARTITION = 'persist:chiron-browser'

const VIEW_BACKGROUND = '#ffffff'

const ALLOWED_PROTOCOLS = new Set(['http:', 'https:'])

function isAllowedNavigationUrl(rawUrl) {
  const url = String(rawUrl ?? '').trim()
  if (!url) return false
  if (url === 'about:blank') return true
  try {
    return ALLOWED_PROTOCOLS.has(new URL(url).protocol)
  } catch {
    return false
  }
}

function toViewBounds(cssRect, options = {}) {
  const zoomFactor = Number(options.zoomFactor) > 0 ? Number(options.zoomFactor) : 1
  const scaleFactor = Number(options.scaleFactor) > 0 ? Number(options.scaleFactor) : 1
  const rect = cssRect && typeof cssRect === 'object' ? cssRect : {}

  const num = (value) => {
    const n = Number(value)
    return Number.isFinite(n) ? n : 0
  }

  const factor = zoomFactor * scaleFactor
  const round = (value) => Math.round(value)

  return {
    x: round(num(rect.x) * factor),
    y: round(num(rect.y) * factor),
    width: Math.max(1, round(num(rect.width) * factor)),
    height: Math.max(1, round(num(rect.height) * factor)),
  }
}

function shouldShowView(state = {}) {
  const { visible, bounds, minimized } = state
  if (!visible || minimized) return false
  if (!bounds || typeof bounds !== 'object') return false
  return Number(bounds.width) > 0 && Number(bounds.height) > 0
}

function cdpEndpoint(port) {
  const n = Number(port)
  if (!Number.isInteger(n) || n <= 0 || n > 65535) return null
  return `http://127.0.0.1:${n}`
}

function pickViewPage(pages, options = {}) {
  const list = Array.isArray(pages) ? pages.filter(Boolean) : []
  if (!list.length) return null

  if (typeof options.matches === 'function') {
    const hit = list.find((page) => options.matches(page))
    if (hit) return hit
  }

  const wantedUrl = String(options.url ?? '').trim()
  if (wantedUrl) {
    const urlOf = (page) =>
      String(typeof page.url === 'function' ? page.url() : (page.url ?? ''))
    const byUrl = list.find((page) => urlOf(page) === wantedUrl)
    if (byUrl) return byUrl
  }

  return list.length === 1 ? list[0] : null
}

function shouldAllowNetworkRequest(rawUrl, policy) {
  if (policy !== 'offline') return true
  const url = String(rawUrl ?? '').trim()
  if (!url) return false
  let parsed
  try {
    parsed = new URL(url)
  } catch {
    return false
  }
  const protocol = parsed.protocol.toLowerCase()
  if (protocol === 'data:' || protocol === 'blob:' || protocol === 'about:') return true
  if (protocol !== 'http:' && protocol !== 'https:') return false

  const host = parsed.hostname.toLowerCase().replace(/^\[|\]$/g, '')
  if (host === 'localhost' || host === '::1' || host === '0.0.0.0') return true
  if (/^127\.\d{1,3}\.\d{1,3}\.\d{1,3}$/.test(host)) return true
  if (/^10\./.test(host)) return true
  if (/^192\.168\./.test(host)) return true
  if (/^169\.254\./.test(host)) return true
  const m = /^172\.(\d{1,3})\./.exec(host)
  if (m) {
    const second = Number(m[1])
    if (second >= 16 && second <= 31) return true
  }
  return false
}

function createBrowserViewHost(electron, options = {}) {
  const { WebContentsView } = electron || {}
  if (typeof WebContentsView !== 'function') {
    throw new Error('createBrowserViewHost 需要 electron.WebContentsView')
  }

  const partition = String(options.partition || BROWSER_PARTITION)
  const hosts = new Map()

  function ensureHost(hostId) {
    const key = String(hostId || 'default')
    const existing = hosts.get(key)
    if (existing) return existing

    const window = options.getWindow ? options.getWindow(key) : null
    const destroyed = window && typeof window.isDestroyed === 'function' && window.isDestroyed()
    if (!window || destroyed) {
      throw new Error(`找不到可用于承载浏览器的窗口：${key}`)
    }

    const view = new WebContentsView({
      webPreferences: {
        partition,
        contextIsolation: true,
        nodeIntegration: false,
        sandbox: true,
      },
    })
    if (typeof view.setBackgroundColor === 'function') {
      view.setBackgroundColor(VIEW_BACKGROUND)
    }

    const wc = view.webContents
    if (wc.session && typeof wc.session.webRequest.onBeforeRequest === 'function') {
      wc.session.webRequest.onBeforeRequest((details, callback) => {
        const policy = entry.networkPolicy
        if (shouldAllowNetworkRequest(details.url, policy)) {
          callback({})
          return
        }
        console.warn('[browser-view] 离线策略拦截:', String(details.url).slice(0, 200))
        callback({ cancel: true })
      })
    }

    wc.on('will-navigate', (event, url) => {
      if (!isAllowedNavigationUrl(url)) {
        event.preventDefault()
        console.warn('[browser-view] 拒绝导航（非 http/https）:', String(url).slice(0, 200))
      }
    })
    wc.setWindowOpenHandler(() => ({ action: 'deny' }))

    const entry = { view, window, visible: false, attached: false, partition, networkPolicy: 'inherit' }
    hosts.set(key, entry)
    return entry
  }

  async function attach(hostId, bounds) {
    const entry = ensureHost(hostId)
    if (!entry.attached) {
      entry.window.contentView.addChildView(entry.view)
      entry.attached = true
    }
    entry.view.setBounds(toViewBounds(bounds))
    entry.visible = true
    return { attached: true, webContentsId: entry.view.webContents.id }
  }

  function setBounds(hostId, bounds) {
    const entry = hosts.get(String(hostId || 'default'))
    if (!entry) return false
    entry.view.setBounds(toViewBounds(bounds))
    return true
  }

  function setVisible(hostId, visible) {
    const entry = hosts.get(String(hostId || 'default'))
    if (!entry) return false
    entry.visible = Boolean(visible)
    if (entry.attached && typeof entry.view.setVisible === 'function') {
      entry.view.setVisible(Boolean(visible))
    }
    return true
  }

  function detach(hostId) {
    const entry = hosts.get(String(hostId || 'default'))
    if (!entry || !entry.attached) return false
    try {
      entry.window.contentView.removeChildView(entry.view)
    } catch {
    }
    entry.attached = false
    return true
  }

  function destroy(hostId) {
    const key = String(hostId || 'default')
    const entry = hosts.get(key)
    if (!entry) return false
    detach(key)
    try {
      entry.view.webContents.close()
    } catch {
    }
    hosts.delete(key)
    return true
  }

  async function navigate(hostId, url) {
    if (!isAllowedNavigationUrl(url)) {
      throw new Error(`不允许导航到该地址：${String(url).slice(0, 120)}`)
    }
    const entry = ensureHost(hostId)
    await entry.view.webContents.loadURL(url)
    return { url: entry.view.webContents.getURL() }
  }

  async function executeJavaScript(hostId, script) {
    const entry = hosts.get(String(hostId || 'default'))
    if (!entry) throw new Error(`视图不存在：${hostId}`)
    return entry.view.webContents.executeJavaScript(String(script), true)
  }

  function setNetworkPolicy(hostId, policy) {
    const entry = hosts.get(String(hostId || 'default'))
    if (!entry) return false
    entry.networkPolicy = String(policy || 'inherit')
    return true
  }

  function getView(hostId) {
    const entry = hosts.get(String(hostId || 'default'))
    return entry ? entry.view : null
  }

  function webContentsId(hostId) {
    const entry = hosts.get(String(hostId || 'default'))
    return entry ? entry.view.webContents.id : null
  }

  function currentUrl(hostId) {
    const entry = hosts.get(String(hostId || 'default'))
    return entry ? entry.view.webContents.getURL() : ''
  }

  function destroyAll() {
    for (const key of [...hosts.keys()]) destroy(key)
  }

  return {
    attach,
    setBounds,
    setVisible,
    detach,
    destroy,
    destroyAll,
    navigate,
    executeJavaScript,
    webContentsId,
    getView,
    currentUrl,
    setNetworkPolicy,
    partition,
  }
}

module.exports = {
  BROWSER_PARTITION,
  isAllowedNavigationUrl,
  toViewBounds,
  shouldShowView,
  cdpEndpoint,
  pickViewPage,
  shouldAllowNetworkRequest,
  createBrowserViewHost,
}
