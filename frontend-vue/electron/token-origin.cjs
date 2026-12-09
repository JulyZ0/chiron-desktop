'use strict'

const DEFAULT_PORTS = { 'http:': '80', 'https:': '443' }

const ENVELOPE_VERSION = 2

function normalizeOrigin(raw) {
  const text = String(raw ?? '').trim()
  if (!text) return ''
  let url
  try {
    url = new URL(text)
  } catch {
    return ''
  }
  if (url.protocol !== 'http:' && url.protocol !== 'https:') return ''
  const host = url.hostname.toLowerCase()
  if (!host) return ''
  const port = url.port || DEFAULT_PORTS[url.protocol]
  return `${url.protocol}//${host}:${port}`
}

function sameOrigin(a, b) {
  const left = normalizeOrigin(a)
  return Boolean(left) && left === normalizeOrigin(b)
}

function encodeEnvelope(input = {}) {
  const token = String(input.token ?? '')
  const origin = normalizeOrigin(input.origin)
  if (!token) throw new Error('云端凭据不能为空')
  if (!origin) throw new Error('缺少可信的 API origin，拒绝保存云端凭据')
  const savedAt = typeof input.savedAt === 'string' && input.savedAt
    ? input.savedAt
    : new Date().toISOString()
  return JSON.stringify({ v: ENVELOPE_VERSION, origin, token, savedAt })
}

function decodeEnvelope(raw) {
  const text = String(raw ?? '')
  if (!text.trim()) return { ok: false, reason: 'empty' }
  let parsed
  try {
    parsed = JSON.parse(text)
  } catch {
    return { ok: false, reason: 'legacy' }
  }
  if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
    return { ok: false, reason: 'malformed' }
  }
  if (parsed.v !== ENVELOPE_VERSION) return { ok: false, reason: 'version' }
  const token = typeof parsed.token === 'string' ? parsed.token : ''
  const origin = normalizeOrigin(parsed.origin)
  if (!token || !origin) return { ok: false, reason: 'malformed' }
  return {
    ok: true,
    token,
    origin,
    savedAt: typeof parsed.savedAt === 'string' ? parsed.savedAt : '',
  }
}

function evaluateStoredToken(raw, expectedOrigin) {
  const expected = normalizeOrigin(expectedOrigin)
  const decoded = decodeEnvelope(raw)
  if (!decoded.ok) {
    return { token: '', clear: decoded.reason !== 'empty', reason: decoded.reason }
  }
  if (!expected) return { token: '', clear: false, reason: 'no-expected-origin' }
  if (decoded.origin !== expected) return { token: '', clear: true, reason: 'origin-mismatch' }
  return { token: decoded.token, clear: false, reason: 'ok' }
}

module.exports = {
  DEFAULT_PORTS,
  ENVELOPE_VERSION,
  normalizeOrigin,
  sameOrigin,
  encodeEnvelope,
  decodeEnvelope,
  evaluateStoredToken,
}
