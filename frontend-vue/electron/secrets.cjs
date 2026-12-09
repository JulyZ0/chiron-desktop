const fs = require('node:fs')
const path = require('node:path')

const SECRETS_FILE = 'secrets.bin'
const SECRETS_VERSION = 1

const PROVIDER_NAMES = Object.freeze(['ollama', 'openai-compatible'])

const PROVIDER_FIELDS = Object.freeze(['apiKey', 'baseUrl', 'model'])

let injected = null

function runtime() {
  if (injected) return injected
  const electron = require('electron')
  return { app: electron.app, safeStorage: electron.safeStorage }
}

function _setDeps(deps) {
  injected = deps || null
}

function _resetDeps() {
  injected = null
}

function secretsPath() {
  const { app } = runtime()
  if (!app || typeof app.getPath !== 'function') {
    throw new Error('secrets.cjs 需要 Electron 的 app.getPath（纯 Node 环境请注入依赖）')
  }
  return path.join(app.getPath('userData'), SECRETS_FILE)
}

function hasSafeStorage() {
  const { safeStorage } = runtime()
  return Boolean(safeStorage)
}

async function encryptionAvailable(safeStorage) {
  try {
    if (typeof safeStorage.isAsyncEncryptionAvailable === 'function') {
      return Boolean(await safeStorage.isAsyncEncryptionAvailable())
    }
    if (typeof safeStorage.isEncryptionAvailable === 'function') {
      return Boolean(safeStorage.isEncryptionAvailable())
    }
  } catch {
  }
  return false
}

async function encryptText(safeStorage, text) {
  if (typeof safeStorage.encryptStringAsync === 'function') {
    const out = await safeStorage.encryptStringAsync(text)
    return Buffer.isBuffer(out) ? out : Buffer.from(out)
  }
  const out = safeStorage.encryptString(text)
  return Buffer.isBuffer(out) ? out : Buffer.from(out)
}

async function decryptText(safeStorage, encrypted) {
  if (typeof safeStorage.decryptStringAsync === 'function') {
    const out = await safeStorage.decryptStringAsync(encrypted)
    if (out && typeof out === 'object' && 'result' in out) {
      return { text: String(out.result || ''), shouldReEncrypt: Boolean(out.shouldReEncrypt) }
    }
    return { text: String(out || ''), shouldReEncrypt: false }
  }
  return { text: String(safeStorage.decryptString(encrypted) || ''), shouldReEncrypt: false }
}

function normalizeSecrets(raw) {
  const result = { version: SECRETS_VERSION, active: '', providers: {} }
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return result
  if (typeof raw.active === 'string') result.active = raw.active.trim().toLowerCase()
  const providers = raw.providers
  if (!providers || typeof providers !== 'object' || Array.isArray(providers)) return result
  for (const [provider, entry] of Object.entries(providers)) {
    if (!entry || typeof entry !== 'object' || Array.isArray(entry)) continue
    const clean = {}
    for (const field of PROVIDER_FIELDS) {
      const value = entry[field]
      if (typeof value === 'string' && value.trim()) clean[field] = value.trim()
    }
    if (Object.keys(clean).length) result.providers[String(provider)] = clean
  }
  return result
}

async function readSecrets() {
  try {
    if (!hasSafeStorage()) return {}
    const { safeStorage } = runtime()
    if (!(await encryptionAvailable(safeStorage))) return {}
    let encrypted
    try {
      encrypted = await fs.promises.readFile(secretsPath())
    } catch {
      return {}
    }
    if (!encrypted || encrypted.length === 0) return {}
    const { text, shouldReEncrypt } = await decryptText(safeStorage, encrypted)
    const parsed = normalizeSecrets(JSON.parse(text))
    if (shouldReEncrypt) await writeSecrets(parsed)
    return parsed
  } catch {
    return {}
  }
}

async function writeSecrets(next) {
  try {
    if (!hasSafeStorage()) return false
    const { safeStorage } = runtime()
    if (!(await encryptionAvailable(safeStorage))) return false
    const payload = JSON.stringify(normalizeSecrets(next))
    const file = secretsPath()
    await fs.promises.mkdir(path.dirname(file), { recursive: true })
    const encrypted = await encryptText(safeStorage, payload)
    if (!encrypted || encrypted.length === 0) return false
    const tmp = `${file}.tmp`
    await fs.promises.writeFile(tmp, encrypted, { mode: 0o600 })
    await fs.promises.rename(tmp, file)
    return true
  } catch {
    return false
  }
}

async function clearSecrets() {
  try {
    await fs.promises.rm(secretsPath(), { force: true })
    return true
  } catch {
    return false
  }
}

function maskKey(key) {
  const text = String(key == null ? '' : key)
  if (!text) return ''
  if (text.length <= 12) return '••••••••'
  return `${text.slice(0, 4)}••••••${text.slice(-4)}`
}

async function readPublicSecrets() {
  const config = await readSecrets()
  const providers = {}
  for (const name of PROVIDER_NAMES) {
    providers[name] = { baseUrl: '', model: '', hasKey: false }
  }
  const stored = config && typeof config === 'object' && config.providers ? config.providers : {}
  for (const [name, entry] of Object.entries(stored)) {
    if (!entry || typeof entry !== 'object') continue
    providers[name] = {
      baseUrl: typeof entry.baseUrl === 'string' ? entry.baseUrl : '',
      model: typeof entry.model === 'string' ? entry.model : '',
      hasKey: typeof entry.apiKey === 'string' && entry.apiKey.length > 0,
    }
  }
  return {
    active: config && typeof config.active === 'string' ? config.active : '',
    providers,
    safeStorageAvailable: await safeStorageUsable(),
  }
}

async function safeStorageUsable() {
  try {
    if (!hasSafeStorage()) return false
    const { safeStorage } = runtime()
    return await encryptionAvailable(safeStorage)
  } catch {
    return false
  }
}

module.exports = {
  SECRETS_FILE,
  SECRETS_VERSION,
  PROVIDER_NAMES,
  secretsPath,
  normalizeSecrets,
  readSecrets,
  readPublicSecrets,
  writeSecrets,
  clearSecrets,
  maskKey,
  hasSafeStorage,
  encryptionAvailable,
  encryptText,
  decryptText,
  _setDeps,
  _resetDeps,
}
