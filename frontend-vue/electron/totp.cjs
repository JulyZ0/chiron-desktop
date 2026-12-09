'use strict'
const crypto = require('node:crypto')

const STEP_SECONDS = 30
const DIGITS = 6
const ALLOWED_DRIFT_STEPS = 1

const BASE32_ALPHABET = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567'

function generateSecret() {
  return base32Encode(crypto.randomBytes(20))
}

function base32Encode(buffer) {
  const bytes = Buffer.from(buffer)
  let bits = 0
  let value = 0
  let out = ''
  for (const byte of bytes) {
    value = (value << 8) | byte
    bits += 8
    while (bits >= 5) {
      out += BASE32_ALPHABET[(value >>> (bits - 5)) & 31]
      bits -= 5
    }
  }
  if (bits > 0) out += BASE32_ALPHABET[(value << (5 - bits)) & 31]
  return out
}

function base32Decode(input) {
  const text = String(input || '')
    .toUpperCase()
    .replace(/[\s\-_=]/g, '')
  if (!text) return null
  let bits = 0
  let value = 0
  const out = []
  for (const ch of text) {
    const idx = BASE32_ALPHABET.indexOf(ch)
    if (idx === -1) return null
    value = (value << 5) | idx
    bits += 5
    if (bits >= 8) {
      out.push((value >>> (bits - 8)) & 0xff)
      bits -= 8
    }
  }
  return out.length ? Buffer.from(out) : null
}

function hotp(keyBuffer, counter) {
  const buf = Buffer.alloc(8)
  buf.writeBigUInt64BE(BigInt(counter))
  const digest = crypto.createHmac('sha1', keyBuffer).update(buf).digest()
  const offset = digest[digest.length - 1] & 0x0f
  const binary =
    ((digest[offset] & 0x7f) << 24) |
    ((digest[offset + 1] & 0xff) << 16) |
    ((digest[offset + 2] & 0xff) << 8) |
    (digest[offset + 3] & 0xff)
  return String(binary % 10 ** DIGITS).padStart(DIGITS, '0')
}

function totpAt(secret, nowSeconds) {
  const key = base32Decode(secret)
  if (!key) return ''
  const counter = Math.floor(Number(nowSeconds) / STEP_SECONDS)
  return hotp(key, counter)
}

function verifyTotp(secret, token, options = {}) {
  const key = base32Decode(secret)
  if (!key) return { ok: false, reason: 'invalid-secret' }
  const digits = String(token || '').replace(/\s/g, '')
  if (!new RegExp(`^\\d{${DIGITS}}$`).test(digits)) return { ok: false, reason: 'invalid-token' }

  const nowSeconds = Number(options.nowSeconds ?? Math.floor(Date.now() / 1000))
  const currentStep = Math.floor(nowSeconds / STEP_SECONDS)
  for (let drift = -ALLOWED_DRIFT_STEPS; drift <= ALLOWED_DRIFT_STEPS; drift += 1) {
    const step = currentStep + drift
    if (step < 0) continue
    const expected = hotp(key, step)
    if (crypto.timingSafeEqual(Buffer.from(expected), Buffer.from(digits))) {
      return { ok: true, matchedStep: step }
    }
  }
  return { ok: false, reason: 'mismatch' }
}

function otpauthUri(options = {}) {
  const issuer = String(options.issuer || 'Chiron')
  const account = String(options.account || 'local')
  const secret = String(options.secret || '')
  const params = new URLSearchParams({
    secret,
    issuer,
    algorithm: 'SHA1',
    digits: String(DIGITS),
    period: String(STEP_SECONDS),
  })
  return `otpauth://totp/${encodeURIComponent(`${issuer}:${account}`)}?${params.toString()}`
}

module.exports = {
  STEP_SECONDS,
  DIGITS,
  ALLOWED_DRIFT_STEPS,
  generateSecret,
  base32Encode,
  base32Decode,
  hotp,
  totpAt,
  verifyTotp,
  otpauthUri,
}
