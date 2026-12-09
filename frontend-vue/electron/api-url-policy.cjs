'use strict'

const LOOPBACK_HOSTS = new Set(['localhost', '127.0.0.1', '::1', '[::1]'])

function isLoopbackHost(hostname) {
  const host = String(hostname || '').toLowerCase().replace(/^\[|\]$/g, '')
  if (LOOPBACK_HOSTS.has(host) || LOOPBACK_HOSTS.has(`[${host}]`)) return true
  return /^127\./.test(host)
}

function classifyApiUrl(raw, options = {}) {
  const text = String(raw || '').trim()
  if (!text) return { ok: false, reason: 'empty', message: '服务地址为空' }

  let url
  try {
    url = new URL(text)
  } catch {
    return { ok: false, reason: 'unparsable', message: `无法解析的服务地址：${text}` }
  }
  if (url.protocol !== 'https:' && url.protocol !== 'http:') {
    return { ok: false, reason: 'scheme', message: `只接受 http(s) 地址，收到 ${url.protocol}` }
  }
  if (url.username || url.password) {
    return { ok: false, reason: 'credentials-in-url', message: '服务地址不能内嵌用户名/密码' }
  }

  const loopback = isLoopbackHost(url.hostname)
  if (url.protocol === 'http:' && !loopback && options.allowInsecure !== true) {
    return {
      ok: false,
      reason: 'insecure-scheme',
      isLoopback: false,
      message: '远程服务必须使用 HTTPS；如确需明文，请显式开启「允许不安全连接」',
    }
  }

  return { ok: true, url: url.origin, isLoopback: loopback }
}

function canSendCredentials(raw, options = {}) {
  const verdict = classifyApiUrl(raw, { allowInsecure: true })
  if (!verdict.ok) return { ok: false, reason: verdict.reason }
  if (verdict.url.startsWith('https:') || verdict.isLoopback) return { ok: true }
  if (verdict.url.startsWith('http:') && options.allowInsecure === true) return { ok: true }
  return { ok: false, reason: 'plaintext-non-loopback' }
}

module.exports = { LOOPBACK_HOSTS, isLoopbackHost, classifyApiUrl, canSendCredentials }
