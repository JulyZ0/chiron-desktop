'use strict'
const crypto = require('node:crypto')
const fs = require('node:fs')
const path = require('node:path')

const totp = require('./totp.cjs')
const secrets = require('./secrets.cjs')

const FILE = 'two-factor.bin'
const VERSION = 1

const RECOVERY_CODE_COUNT = 10
const RECOVERY_ALPHABET = 'ABCDEFGHJKMNPQRSTUVWXYZ23456789'
const RECOVERY_GROUP = 4
const RECOVERY_GROUPS = 2

let injected = null

function deps() {
  if (injected) return injected
  return {
    get userDataPath() {
      const electron = require('electron')
      return electron.app.getPath('userData')
    },
    safeStorage: () => {
      const electron = require('electron')
      return electron.safeStorage
    },
  }
}

function filePath() {
  return path.join(deps().userDataPath, FILE)
}

function emptyState() {
  return {
    version: VERSION,
    enabled: false,
    secret: '',
    lastUsedStep: 0,
    recoveryCodes: [],
    enabledAt: '',
  }
}

function normalizeState(raw) {
  const out = emptyState()
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return out
  out.enabled = raw.enabled === true
  out.secret = typeof raw.secret === 'string' ? raw.secret.trim() : ''
  out.lastUsedStep = Number.isFinite(raw.lastUsedStep) ? Math.max(0, Math.trunc(raw.lastUsedStep)) : 0
  out.enabledAt = typeof raw.enabledAt === 'string' ? raw.enabledAt : ''
  const codes = Array.isArray(raw.recoveryCodes) ? raw.recoveryCodes : []
  out.recoveryCodes = codes
    .map(entry => {
      if (!entry || typeof entry !== 'object') return null
      const hash = typeof entry.hash === 'string' ? entry.hash.trim() : ''
      if (!/^[0-9a-f]{64}$/.test(hash)) return null
      const usedAt = typeof entry.usedAt === 'string' ? entry.usedAt : ''
      return { hash, usedAt }
    })
    .filter(Boolean)
  if (out.enabled && !out.secret) {
    out.enabled = false
    out.secret = ''
  }
  return out
}

async function readState() {
  try {
    const safeStorage = deps().safeStorage()
    if (!safeStorage || !(await secrets.encryptionAvailable(safeStorage))) return emptyState()
    let encrypted
    try {
      encrypted = await fs.promises.readFile(filePath())
    } catch {
      return emptyState()
    }
    if (!encrypted || encrypted.length === 0) return emptyState()
    const { text } = await secrets.decryptText(safeStorage, encrypted)
    return normalizeState(JSON.parse(text))
  } catch {
    return { ...emptyState(), unreadable: true }
  }
}

async function writeState(state) {
  try {
    const safeStorage = deps().safeStorage()
    if (!safeStorage || !(await secrets.encryptionAvailable(safeStorage))) return false
    const payload = JSON.stringify(normalizeState(state))
    const file = filePath()
    await fs.promises.mkdir(path.dirname(file), { recursive: true })
    const encrypted = await secrets.encryptText(safeStorage, payload)
    if (!encrypted || encrypted.length === 0) return false
    const tmp = `${file}.tmp`
    await fs.promises.writeFile(tmp, encrypted, { mode: 0o600 })
    await fs.promises.rename(tmp, file)
    return true
  } catch {
    return false
  }
}

function makeRecoveryCode() {
  let body = ''
  for (let i = 0; i < RECOVERY_GROUP * RECOVERY_GROUPS; i += 1) {
    body += RECOVERY_ALPHABET[crypto.randomInt(RECOVERY_ALPHABET.length)]
  }
  return `${body.slice(0, RECOVERY_GROUP)}-${body.slice(RECOVERY_GROUP)}`
}

function hashCode(code) {
  const normalized = String(code || '')
    .toUpperCase()
    .replace(/[^A-Z0-9]/g, '')
  return crypto.createHash('sha256').update(normalized, 'utf8').digest('hex')
}

function publicStatus(state) {
  return {
    enabled: state.enabled === true,
    enabledAt: state.enabledAt || '',
    recoveryCodesLeft: state.recoveryCodes.filter(c => !c.usedAt).length,
    unreadable: state.unreadable === true,
  }
}

async function getStatus() {
  return publicStatus(await readState())
}

const enrollments = new Map()

function accountKey(account) {
  return String(account || 'local')
}

function beginEnrollment(options = {}) {
  const account = accountKey(options.account)
  const secret = totp.generateSecret()
  enrollments.set(account, secret)
  return {
    secret,
    otpauth: totp.otpauthUri({
      issuer: options.issuer || 'Chiron',
      account,
      secret,
    }),
  }
}

async function confirmEnrollment(token, options = {}) {
  const account = accountKey(options.account)
  const secret = enrollments.get(account)
  if (!secret) return { ok: false, reason: 'no-enrollment' }

  const check = totp.verifyTotp(secret, token)
  if (!check.ok) {
    return { ok: false, reason: check.reason || 'mismatch' }
  }

  const codes = Array.from({ length: RECOVERY_CODE_COUNT }, () => makeRecoveryCode())
  const state = emptyState()
  state.enabled = true
  state.secret = secret
  state.enabledAt = new Date().toISOString()
  state.lastUsedStep = check.matchedStep || 0
  state.recoveryCodes = codes.map(code => ({ hash: hashCode(code), usedAt: '' }))

  if (!(await writeState(state))) {
    return { ok: false, reason: 'write-failed' }
  }
  enrollments.delete(account)
  return { ok: true, recoveryCodes: codes }
}

async function disable() {
  enrollments.clear()
  try {
    await fs.promises.rm(filePath(), { force: true })
    return { ok: true }
  } catch {
    return { ok: false, reason: 'delete-failed' }
  }
}

async function reset() {
  const status = await getStatus()
  if (!status.unreadable) {
    return {
      ok: false,
      reason: 'not-unreadable',
      message: '2FA 状态正常，重置请走「停用」并输入密码',
    }
  }
  try {
    await fs.promises.rm(filePath(), { force: true })
  } catch (err) {
    return { ok: false, reason: 'reset-failed', message: (err && err.message) || String(err) }
  }
  return { ok: true, reason: 'reset', message: '已清除无法读取的 2FA 配置，请重新启用' }
}

async function verify(token) {
  const state = await readState()
  if (!state.enabled) return { ok: true, skipped: true }

  const raw = String(token || '').trim()
  if (!raw) return { ok: false, reason: 'needs-token' }

  const asHash = hashCode(raw)
  const idx = state.recoveryCodes.findIndex(c => c.hash === asHash && !c.usedAt)
  if (idx >= 0) {
    state.recoveryCodes[idx] = { ...state.recoveryCodes[idx], usedAt: new Date().toISOString() }
    if (!(await writeState(state))) return { ok: false, reason: 'write-failed' }
    return { ok: true, via: 'recovery', recoveryCodesLeft: publicStatus(state).recoveryCodesLeft }
  }

  const check = totp.verifyTotp(state.secret, raw)
  if (!check.ok) return { ok: false, reason: check.reason || 'mismatch' }
  if (check.matchedStep !== undefined && check.matchedStep <= state.lastUsedStep) {
    return { ok: false, reason: 'replayed' }
  }
  state.lastUsedStep = check.matchedStep || state.lastUsedStep
  if (!(await writeState(state))) return { ok: false, reason: 'write-failed' }
  return { ok: true, via: 'totp' }
}

async function regenerateRecoveryCodes() {
  const state = await readState()
  if (!state.enabled) return { ok: false, reason: 'not-enabled' }
  const codes = Array.from({ length: RECOVERY_CODE_COUNT }, () => makeRecoveryCode())
  state.recoveryCodes = codes.map(code => ({ hash: hashCode(code), usedAt: '' }))
  if (!(await writeState(state))) return { ok: false, reason: 'write-failed' }
  return { ok: true, recoveryCodes: codes }
}

function _setDeps(next) {
  injected = next || null
}

function _resetDeps() {
  injected = null
  enrollments.clear()
}

module.exports = {
  reset,
  FILE,
  VERSION,
  RECOVERY_CODE_COUNT,
  emptyState,
  normalizeState,
  publicStatus,
  getStatus,
  beginEnrollment,
  confirmEnrollment,
  disable,
  verify,
  regenerateRecoveryCodes,
  makeRecoveryCode,
  hashCode,
  _setDeps,
  _resetDeps,
}
