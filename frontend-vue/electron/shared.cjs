const path = require('node:path')

const USER_DATA_DIR_NAME = 'gh_JulyZ0_chiron'

const LEGACY_USER_DATA_DIR_NAME = 'gh_Athenavi_chiron'

function normalizeUserDataDirName(raw) {
  const value = typeof raw === 'string' ? raw.trim() : ''
  if (!value || value === '.' || value === '..') return ''
  if (value.includes('/') || value.includes('\\')) return ''
  return value
}

function isPathInside(parent, child) {
  const p = typeof parent === 'string' ? parent.trim() : ''
  const c = typeof child === 'string' ? child.trim() : ''
  if (!p || !c) return false
  if (!path.isAbsolute(p) || !path.isAbsolute(c)) return false
  const rel = path.relative(path.resolve(p), path.resolve(c))
  if (rel === '') return true
  return !rel.startsWith('..') && !path.isAbsolute(rel)
}

function resolveUserDataDir(options = {}) {
  const override = typeof options.override === 'string' ? options.override.trim() : ''
  const appData = typeof options.appData === 'string' ? options.appData.trim() : ''
  const enforceIsolation = options.enforceIsolation === true
  if (override) {
    if (!enforceIsolation || (appData && isPathInside(appData, override))) return override
  }
  if (!appData) return ''
  const requested =
    options.dirName !== undefined
      ? options.dirName
      : process.env.CHIRON_DESKTOP_USER_DATA_DIR_NAME
  const dirName = normalizeUserDataDirName(requested) || USER_DATA_DIR_NAME
  return path.join(appData, dirName)
}

const API_URL_ARG_PREFIX = '--chiron-api-url='
const MODE_ARG_PREFIX = '--chiron-mode='
const DEVICE_TOKEN_ARG_PREFIX = '--chiron-device-token='
const ALLOW_INSECURE_ARG_PREFIX = '--chiron-allow-insecure='
const DEFAULT_DEV_URL = 'http://localhost:5173'

const PARTITION_PREFIX = 'persist:chiron-'

const RUNTIME_CANCEL_CHANNEL = 'desktop:runtime-cancel'
const RUNTIME_MIRROR_CHANNEL = 'desktop:runtime-mirror'

const AUTO_LOCK_CHANNEL = 'desktop:auto-lock'

const ENGINE_CRASH_CHANNEL = 'desktop:engine-crash'
const QUICK_ASK_CHANNEL = 'desktop:quick-ask'

const QUICK_ASK_TEXT_CHANNEL = 'desktop:quick-ask-text'

const TITLEBAR_ARG_PREFIX = '--chiron-titlebar='

const WINDOW_CHANNELS = {
  minimize: 'desktop:window-minimize',
  toggleMaximize: 'desktop:window-toggle-maximize',
  close: 'desktop:window-close',
  getState: 'desktop:window-get-state',
  state: 'desktop:window-state',
}

const PIP_INDEX_MIRRORS = [
  { id: 'tuna', label: '清华 TUNA', url: 'https://pypi.tuna.tsinghua.edu.cn/simple' },
  { id: 'aliyun', label: '阿里云', url: 'https://mirrors.aliyun.com/pypi/simple' },
]

function partitionFor(mode) {
  void mode
  return `${PARTITION_PREFIX}local`
}

function shouldQuitOnAllWindowsClosed({ platform, startupComplete, holdingWindows }) {
  if (platform === 'darwin') return false
  if (!startupComplete) return false
  if (holdingWindows > 0) return false
  return true
}

const ALLOWED_PERMISSIONS = ['media', 'clipboard-read', 'clipboard-sanitized-write', 'fullscreen']

function isAllowedPermission(permission) {
  return ALLOWED_PERMISSIONS.includes(permission)
}

function pickDocumentResult(result) {
  if (!result || result.canceled) return null
  const filePath = Array.isArray(result.filePaths) ? result.filePaths[0] : ''
  if (!filePath) return null
  return { path: filePath, name: path.basename(filePath) }
}

function pickDirectoryResult(result) {
  if (!result || result.canceled) return null
  const dir = Array.isArray(result.filePaths) ? result.filePaths[0] : ''
  if (!dir) return null
  return { path: dir, name: path.basename(dir) || dir }
}

function resolveStartupWindow(options = {}) {
  const { localBackend, mode, apiUrl, pendingApiUrl, forceSetup } = options
  const base = typeof apiUrl === 'string' ? apiUrl : ''
  if (forceSetup) return { target: 'setup', apiUrl: mode === 'cloud' ? base : '' }
  if (mode === 'cloud') {
    if (pendingApiUrl || !base) return { target: 'setup', apiUrl: base }
    return { target: 'app', apiUrl: base }
  }
  const backend = localBackend || {}
  if (backend.ok && backend.baseUrl) return { target: 'app', apiUrl: backend.baseUrl }
  return { target: 'error', apiUrl: '' }
}

function shouldInjectHeaderCsp(details = {}) {
  const url = typeof details.url === 'string' ? details.url : ''
  if (!url.startsWith('file:')) return false
  const bareUrl = url.split('#')[0].split('?')[0]
  const isMainDocument = details.resourceType === 'mainFrame' || bareUrl.endsWith('/index.html')
  if (!isMainDocument) return false
  return !(/(^|[\/])(setup|install|error)\.html$/.test(bareUrl))
}

module.exports = {
  USER_DATA_DIR_NAME,
  LEGACY_USER_DATA_DIR_NAME,
  resolveUserDataDir,
  isPathInside,
  API_URL_ARG_PREFIX,
  MODE_ARG_PREFIX,
  DEVICE_TOKEN_ARG_PREFIX,
  ALLOW_INSECURE_ARG_PREFIX,
  DEFAULT_DEV_URL,
  PARTITION_PREFIX,
  RUNTIME_CANCEL_CHANNEL,
  RUNTIME_MIRROR_CHANNEL,
  AUTO_LOCK_CHANNEL,
  ENGINE_CRASH_CHANNEL,
  QUICK_ASK_CHANNEL,
  QUICK_ASK_TEXT_CHANNEL,
  TITLEBAR_ARG_PREFIX,
  WINDOW_CHANNELS,
  PIP_INDEX_MIRRORS,
  partitionFor,
  shouldQuitOnAllWindowsClosed,
  ALLOWED_PERMISSIONS,
  isAllowedPermission,
  pickDocumentResult,
  pickDirectoryResult,
  resolveStartupWindow,
  shouldInjectHeaderCsp,
}
