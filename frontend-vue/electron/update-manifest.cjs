'use strict'
const crypto = require('node:crypto')

const ALLOWED_MANIFEST_HOSTS = ['github.com', 'api.github.com', 'objects.githubusercontent.com']

const SHA512_BYTES = 64

function isAllowedHost(rawUrl) {
  try {
    const url = new URL(String(rawUrl || ''))
    if (url.protocol !== 'https:') return false
    const host = url.hostname.toLowerCase()
    return ALLOWED_MANIFEST_HOSTS.includes(host) || host.endsWith('.githubusercontent.com')
  } catch {
    return false
  }
}

function isValidVersion(version) {
  const text = String(version || '').trim().replace(/^v/i, '')
  if (!text) return false
  if (text.includes('/') || text.includes('\\') || text.includes('..')) return false
  return /^\d+(\.\d+){0,2}(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$/.test(text)
}

function validateLatestManifest(parsed, options = {}) {
  const errors = []
  const platform = String(options.platform || process.platform)
  const arch = String(options.arch || process.arch)

  if (!parsed || typeof parsed !== 'object') {
    return { ok: false, errors: ['manifest-missing'] }
  }
  const version = String(parsed.version || '').trim()
  if (!isValidVersion(version)) errors.push('version-invalid')

  const file = parsed.file || null
  if (!file || typeof file.url !== 'string' || !file.url) {
    errors.push('installer-missing')
    return { ok: false, errors }
  }

  const url = String(file.url)
  const absolute = /^[a-z][a-z0-9+.-]*:/i.test(url)
  if (absolute && !isAllowedHost(url)) errors.push('installer-host-not-allowed')
  const name = url.split('?')[0].split('/').pop() || ''
  if (platform === 'win32' && !/\.(exe|msi)$/i.test(name)) errors.push('installer-extension')
  if (url.includes('..') || url.includes('\\') || name.includes('/') || name.includes('\\')) {
    errors.push('installer-name-unsafe')
  }

  const lower = name.toLowerCase()
  const wantsArm = arch === 'arm64'
  if (lower.includes('arm64') && !wantsArm) errors.push('arch-mismatch')
  if (lower.includes('x64') && wantsArm) errors.push('arch-mismatch')

  const hasSize =
    file.size !== undefined && file.size !== null && String(file.size).trim() !== ''
  let size = null
  if (hasSize) {
    size = Number(file.size)
    if (!Number.isInteger(size) || size <= 0) errors.push('size-invalid')
  }

  const sha512 = String(file.sha512 || '').trim()
  if (!sha512) {
    errors.push('sha512-missing')
  } else if (!isValidSha512(sha512)) {
    errors.push('sha512-invalid')
  }

  if (errors.length) return { ok: false, errors }
  return {
    ok: true,
    manifest: {
      version,
      file: { url, size, sha512 },
      notes: typeof parsed.notes === 'string' ? parsed.notes : '',
    },
  }
}

function isValidSha512(value) {
  const text = String(value || '').trim().replace(/-/g, '+').replace(/_/g, '/')
  let buf
  try {
    buf = Buffer.from(text, 'base64')
  } catch {
    return false
  }
  return buf.length === SHA512_BYTES
}

function sha512Base64(buffer) {
  return crypto.createHash('sha512').update(buffer).digest('base64')
}

function digestMatches(buffer, expected) {
  const want = String(expected || '').trim()
  if (!want) return false
  const got = sha512Base64(buffer)
  const a = Buffer.from(got.replace(/-/g, '+').replace(/_/g, '/'), 'base64')
  const b = Buffer.from(want.replace(/-/g, '+').replace(/_/g, '/'), 'base64')
  if (a.length !== b.length) return false
  return crypto.timingSafeEqual(a, b)
}

function verifySignature(payload, signatureBase64, publicKeyBase64) {
  const key = String(publicKeyBase64 || '').trim()
  if (!key) return { ok: false, reason: 'no-public-key' }
  const sig = String(signatureBase64 || '').trim()
  if (!sig) return { ok: false, reason: 'missing-signature' }
  try {
    const publicKey = crypto.createPublicKey({
      key: Buffer.from(key, 'base64'),
      format: 'der',
      type: 'spki',
    })
    const body = Buffer.isBuffer(payload) ? payload : Buffer.from(String(payload), 'utf8')
    const ok = crypto.verify(null, body, publicKey, Buffer.from(sig, 'base64'))
    return ok ? { ok: true } : { ok: false, reason: 'bad-signature' }
  } catch (err) {
    return { ok: false, reason: `signature-error:${(err && err.message) || err}` }
  }
}

function gateInstallerLaunch(input = {}) {
  const buffer = input.buffer
  if (!buffer || !Buffer.isBuffer(buffer) || buffer.length === 0) {
    return { ok: false, reason: 'installer-missing' }
  }
  const manifest = input.manifest || {}
  const expected = String((manifest.file && manifest.file.sha512) || '')
  if (!expected) return { ok: false, reason: 'sha512-missing' }
  if (!digestMatches(buffer, expected)) return { ok: false, reason: 'sha512-mismatch' }

  const sig = verifySignature(buffer, input.installerSignature, input.publicKey)
  if (!sig.ok) return { ok: false, reason: sig.reason }
  return { ok: true }
}

module.exports = {
  ALLOWED_MANIFEST_HOSTS,
  isAllowedHost,
  isValidVersion,
  isValidSha512,
  sha512Base64,
  digestMatches,
  validateLatestManifest,
  verifySignature,
  gateInstallerLaunch,
}
