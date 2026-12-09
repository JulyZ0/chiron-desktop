const fs = require('node:fs')
const path = require('node:path')
const apiUrlPolicy = require('./api-url-policy.cjs')
const { DEFAULT_BINDING, normalizeBinding } = require('./global-shortcut.cjs')

let electronApp = null
try {
  const electron = require('electron')
  if (electron && typeof electron === 'object' && electron.app) electronApp = electron.app
} catch {
}

const MODES = ['local', 'cloud']
const MODE_LABELS = { local: '本地模式', cloud: '云端模式' }
const NEW_INSTALL_MODE = 'local'

const DEFAULT_DEVICE_SETTINGS = {
  mode: NEW_INSTALL_MODE,
  apiUrl: '',
  allowInsecure: false,
  local: { dataDir: '', lastStartedAt: '' },
  ui: { locale: 'zh-CN', theme: 'system' },
  migration: { legacyCloudDetected: false, modeChosenAt: '' },
  setup: { pendingApiUrl: false },
  shortcuts: { quickAsk: DEFAULT_BINDING },
}

function asString(value) {
  return typeof value === 'string' ? value : ''
}

function isPlainObject(value) {
  return Boolean(value) && typeof value === 'object' && !Array.isArray(value)
}

function normalizeApiUrl(raw) {
  const trimmed = String(raw || '').trim().replace(/\/+$/, '')
  if (!trimmed) return ''
  let parsed
  try {
    parsed = new URL(trimmed)
  } catch {
    throw new Error('地址格式不正确，需要形如 http://127.0.0.1:8080')
  }
  if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') {
    throw new Error('只支持 http:// 或 https://')
  }
  return trimmed
}

function normalizeMode(raw) {
  const mode = String(raw ?? '').trim().toLowerCase()
  if (!MODES.includes(mode)) {
    throw new Error(`运行模式只能是 ${MODES.join(' / ')}，收到 ${JSON.stringify(raw)}`)
  }
  return mode
}

function userDataDir() {
  const override = String(process.env.CHIRON_DESKTOP_USER_DATA || '').trim()
  if (override) return override
  if (!electronApp || typeof electronApp.getPath !== 'function') {
    throw new Error('Electron app 不可用，且未设置 CHIRON_DESKTOP_USER_DATA')
  }
  return electronApp.getPath('userData')
}

function configPath() {
  return path.join(userDataDir(), 'config.json')
}

function readConfigFile() {
  try {
    const text = fs.readFileSync(configPath(), 'utf8')
    return { exists: true, data: JSON.parse(text) }
  } catch (err) {
    if (err && err.code === 'ENOENT') return { exists: false, data: {} }
    if (err instanceof SyntaxError || (err && err.name === 'SyntaxError')) return { exists: true, data: {} }
    return { exists: false, data: {} }
  }
}

function readConfig() {
  return readConfigFile().data
}

function writeConfig(data) {
  const file = configPath()
  fs.mkdirSync(path.dirname(file), { recursive: true })
  fs.writeFileSync(file, JSON.stringify(data, null, 2), 'utf8')
}

function shapeDeviceSettings(raw, options = {}) {
  const configExists = options.configExists !== false
  const src = isPlainObject(raw) ? raw : {}
  const declaredMode = MODES.includes(src.mode) ? src.mode : ''
  const apiUrl = asString(src.apiUrl)
  const local = isPlainObject(src.local) ? src.local : {}
  const ui = isPlainObject(src.ui) ? src.ui : {}
  const migration = isPlainObject(src.migration) ? src.migration : {}
  const setup = isPlainObject(src.setup) ? src.setup : {}
  const shortcuts = isPlainObject(src.shortcuts) ? src.shortcuts : {}

  const modeChosen = Boolean(declaredMode)
  const needsMigration = configExists && !modeChosen
  const needsModeChoice = !modeChosen
  const legacyCloudDetected =
    Boolean(migration.legacyCloudDetected) || (needsMigration && Boolean(apiUrl))

  return {
    mode: declaredMode || NEW_INSTALL_MODE,
    apiUrl,
    allowInsecure: src.allowInsecure === true,
    local: {
      dataDir: asString(local.dataDir),
      lastStartedAt: asString(local.lastStartedAt),
    },
    ui: {
      locale: asString(ui.locale) || DEFAULT_DEVICE_SETTINGS.ui.locale,
      theme: asString(ui.theme) || DEFAULT_DEVICE_SETTINGS.ui.theme,
    },
    migration: {
      legacyCloudDetected,
      modeChosenAt: asString(migration.modeChosenAt),
    },
    setup: { pendingApiUrl: Boolean(setup.pendingApiUrl) },
    shortcuts: { quickAsk: asString(shortcuts.quickAsk) },
    needsMigration,
    needsModeChoice,
    modeChosen,
  }
}

function readDeviceSettings() {
  const { exists, data } = readConfigFile()
  return shapeDeviceSettings(data, { configExists: exists })
}

function mergeDeep(base, patch) {
  const out = { ...(isPlainObject(base) ? base : {}) }
  for (const [key, value] of Object.entries(isPlainObject(patch) ? patch : {})) {
    if (value === undefined) continue
    if (isPlainObject(value)) out[key] = mergeDeep(out[key], value)
    else out[key] = value
  }
  return out
}

function sanitizePatch(patch) {
  const src = isPlainObject(patch) ? patch : {}
  const out = {}
  if (src.mode !== undefined) out.mode = normalizeMode(src.mode)
  if (src.apiUrl !== undefined) out.apiUrl = normalizeApiUrl(src.apiUrl)
  if (src.allowInsecure !== undefined) out.allowInsecure = src.allowInsecure === true
  if (src.local !== undefined) {
    const local = isPlainObject(src.local) ? src.local : {}
    out.local = {}
    for (const key of ['dataDir', 'lastStartedAt']) {
      if (local[key] !== undefined) out.local[key] = asString(local[key])
    }
  }
  if (src.ui !== undefined) {
    const ui = isPlainObject(src.ui) ? src.ui : {}
    out.ui = {}
    for (const key of ['locale', 'theme']) {
      if (ui[key] !== undefined) out.ui[key] = asString(ui[key])
    }
  }
  if (src.migration !== undefined) {
    const migration = isPlainObject(src.migration) ? src.migration : {}
    out.migration = {}
    if (migration.legacyCloudDetected !== undefined) {
      out.migration.legacyCloudDetected = Boolean(migration.legacyCloudDetected)
    }
    if (migration.modeChosenAt !== undefined) {
      out.migration.modeChosenAt = asString(migration.modeChosenAt)
    }
  }
  if (src.setup !== undefined) {
    const setup = isPlainObject(src.setup) ? src.setup : {}
    out.setup = {}
    if (setup.pendingApiUrl !== undefined) out.setup.pendingApiUrl = Boolean(setup.pendingApiUrl)
  }
  if (src.shortcuts !== undefined) {
    const shortcuts = isPlainObject(src.shortcuts) ? src.shortcuts : {}
    out.shortcuts = {}
    if (shortcuts.quickAsk !== undefined) {
      const verdict = normalizeBinding(shortcuts.quickAsk)
      if (verdict.ok) out.shortcuts.quickAsk = verdict.binding
    }
  }
  return out
}

function toDiskShape(settings) {
  const local = isPlainObject(settings.local) ? settings.local : {}
  const ui = isPlainObject(settings.ui) ? settings.ui : {}
  const migration = isPlainObject(settings.migration) ? settings.migration : {}
  const setup = isPlainObject(settings.setup) ? settings.setup : {}
  const shortcuts = isPlainObject(settings.shortcuts) ? settings.shortcuts : {}
  return {
    mode: normalizeMode(settings.mode),
    apiUrl: asString(settings.apiUrl),
    allowInsecure: settings.allowInsecure === true,
    local: { dataDir: asString(local.dataDir), lastStartedAt: asString(local.lastStartedAt) },
    ui: {
      locale: asString(ui.locale) || DEFAULT_DEVICE_SETTINGS.ui.locale,
      theme: asString(ui.theme) || DEFAULT_DEVICE_SETTINGS.ui.theme,
    },
    migration: {
      legacyCloudDetected: Boolean(migration.legacyCloudDetected),
      modeChosenAt: asString(migration.modeChosenAt),
    },
    setup: { pendingApiUrl: Boolean(setup.pendingApiUrl) },
    shortcuts: { quickAsk: asString(shortcuts.quickAsk) },
  }
}

const KNOWN_KEYS = [
  'mode',
  'apiUrl',
  'allowInsecure',
  'local',
  'ui',
  'migration',
  'setup',
  'shortcuts',
  'needsMigration',
  'modeChosen',
]

function saveDeviceSettings(patch = {}) {
  const { data } = readConfigFile()
  const current = shapeDeviceSettings(data, { configExists: true })
  const cleaned = sanitizePatch(patch)
  const next = mergeDeep(current, cleaned)
  const disk = {}
  for (const [key, value] of Object.entries(isPlainObject(data) ? data : {})) {
    if (!KNOWN_KEYS.includes(key)) disk[key] = value
  }
  const shape = toDiskShape(next)
  if (!next.modeChosen && cleaned.mode === undefined) delete shape.mode
  Object.assign(disk, shape)
  writeConfig(disk)
  return shapeDeviceSettings(disk, { configExists: true })
}

function saveMode(mode) {
  const nextMode = normalizeMode(mode)
  const settings = saveDeviceSettings({
    mode: nextMode,
    migration: { legacyCloudDetected: false, modeChosenAt: new Date().toISOString() },
  })
  return settings.mode
}

function clearMode() {
  const { data } = readConfigFile()
  const disk = { ...(isPlainObject(data) ? data : {}) }
  delete disk.mode
  const migration = isPlainObject(disk.migration) ? { ...disk.migration } : {}
  migration.modeChosenAt = ''
  disk.migration = migration
  writeConfig(disk)
  return readDeviceSettings()
}

function resolveMode(settings = readDeviceSettings()) {
  const fromEnv = String(process.env.CHIRON_DESKTOP_MODE || '').trim().toLowerCase()
  if (MODES.includes(fromEnv)) return fromEnv
  try {
    return normalizeMode(settings.mode)
  } catch {
    return NEW_INSTALL_MODE
  }
}

function readRuntimeDeviceSettings() {
  const settings = readDeviceSettings()
  return { ...settings, mode: resolveMode(settings) }
}

function resolveApiUrl(settings = readDeviceSettings()) {
  if (resolveMode(settings) !== 'cloud') return ''
  const fromEnv = String(process.env.CHIRON_API_URL || '').trim()
  try {
    if (fromEnv) return normalizeApiUrl(fromEnv)
    return normalizeApiUrl(settings.apiUrl)
  } catch {
    return ''
  }
}

function saveApiUrl(raw, options = {}) {
  const verdict = apiUrlPolicy.classifyApiUrl(raw, {
    allowInsecure: options.allowInsecure === true,
  })
  if (!verdict.ok) {
    const err = new Error(verdict.message || verdict.reason)
    err.reason = verdict.reason
    throw err
  }
  return saveDeviceSettings({
    apiUrl: verdict.url,
    allowInsecure: options.allowInsecure === true,
  }).apiUrl
}

function markApiUrlPending(pending = true) {
  return saveDeviceSettings({ setup: { pendingApiUrl: Boolean(pending) } }).setup.pendingApiUrl
}

function consumeApiUrlPending() {
  if (!readDeviceSettings().setup.pendingApiUrl) return false
  saveDeviceSettings({ setup: { pendingApiUrl: false } })
  return true
}

async function probe(apiUrl) {
  const base = normalizeApiUrl(apiUrl)
  if (!base) throw new Error('请先填写服务地址')
  const controller = new AbortController()
  const timer = setTimeout(() => controller.abort(), 5000)
  try {
    const res = await fetch(`${base}/health`, { signal: controller.signal })
    if (!res.ok) throw new Error(`服务返回 ${res.status}`)
    return true
  } catch (err) {
    if (err.name === 'AbortError') throw new Error('连接超时（5 秒）')
    throw new Error(err.message || '连接失败')
  } finally {
    clearTimeout(timer)
  }
}

module.exports = {
  MODES,
  MODE_LABELS,
  NEW_INSTALL_MODE,
  DEFAULT_DEVICE_SETTINGS,
  normalizeApiUrl,
  normalizeMode,
  userDataDir,
  configPath,
  readConfigFile,
  readConfig,
  readDeviceSettings,
  readRuntimeDeviceSettings,
  saveDeviceSettings,
  saveMode,
  clearMode,
  resolveMode,
  resolveApiUrl,
  saveApiUrl,
  markApiUrlPending,
  consumeApiUrlPending,
  probe,
}
