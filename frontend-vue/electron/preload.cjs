const { contextBridge, ipcRenderer } = require('electron')
const shared = require('./shared.cjs')
const { API_URL_ARG_PREFIX, MODE_ARG_PREFIX, ALLOW_INSECURE_ARG_PREFIX, TITLEBAR_ARG_PREFIX } = shared

const DEVICE_TOKEN_ARG_PREFIX = shared.DEVICE_TOKEN_ARG_PREFIX || '--chiron-device-token='

const apiFromArgv = process.argv.find(a => a.startsWith(API_URL_ARG_PREFIX))
const apiUrl = apiFromArgv
  ? apiFromArgv.slice(API_URL_ARG_PREFIX.length)
  : process.env.CHIRON_API_URL || ''

const modeFromArgv = process.argv.find(a => a.startsWith(MODE_ARG_PREFIX))
const rawMode = (
  modeFromArgv ? modeFromArgv.slice(MODE_ARG_PREFIX.length) : process.env.CHIRON_DESKTOP_MODE || ''
).toLowerCase()
const mode = rawMode === 'local' || rawMode === 'cloud' ? rawMode : 'local'

const allowInsecureArg = process.argv.find(a => a.startsWith(ALLOW_INSECURE_ARG_PREFIX))
const allowInsecure = allowInsecureArg
  ? allowInsecureArg.slice(ALLOW_INSECURE_ARG_PREFIX.length) === '1'
  : false

const deviceTokenFromArgv = process.argv.find(a => a.startsWith(DEVICE_TOKEN_ARG_PREFIX))
const deviceToken = deviceTokenFromArgv
  ? deviceTokenFromArgv.slice(DEVICE_TOKEN_ARG_PREFIX.length)
  :
    mode === 'local'
    ? process.env.CHIRON_DEVICE_TOKEN || ''
    : ''

const titleBarFromArgv = process.argv.find(a => a.startsWith(TITLEBAR_ARG_PREFIX))
const rawTitleBar = titleBarFromArgv ? titleBarFromArgv.slice(TITLEBAR_ARG_PREFIX.length) : ''
const titleBarMode = rawTitleBar === 'custom' || rawTitleBar === 'inset' ? rawTitleBar : 'native'

contextBridge.exposeInMainWorld('chironDesktop', {
  platform: process.platform,
  versions: {
    electron: process.versions.electron,
    chrome: process.versions.chrome,
  },
  apiUrl,
  mode,
  allowInsecure,
  deviceToken,
  isDesktop: true,

  getDeviceSettings: () => ipcRenderer.invoke('desktop:get-device-settings'),

  shellGraphics: () => ipcRenderer.invoke('desktop:shell-graphics'),
  shellProcessMemory: () => ipcRenderer.invoke('desktop:shell-process-memory'),

  getGlobalShortcuts: () => ipcRenderer.invoke('desktop:get-global-shortcuts'),
  setGlobalShortcut: binding =>
    ipcRenderer.invoke('desktop:set-global-shortcut', {
      binding: typeof binding === 'string' ? binding : null,
    }),

  getOsAccount: () => ipcRenderer.invoke('desktop:get-os-account'),
  verifyLockPassword: payload => {
    const body =
      payload && typeof payload === 'object'
        ? { password: String(payload.password || ''), token: String(payload.token || '') }
        : { password: String(payload || ''), token: '' }
    return ipcRenderer.invoke('desktop:verify-lock-password', body)
  },
  getTwoFactorStatus: () => ipcRenderer.invoke('desktop:get-two-factor-status'),
  onQuickAsk: callback => {
    if (typeof callback !== 'function') return () => {}
    const handler = () => callback()
    ipcRenderer.on(shared.QUICK_ASK_CHANNEL, handler)
    return () => ipcRenderer.removeListener(shared.QUICK_ASK_CHANNEL, handler)
  },
  onQuickAskText: callback => {
    if (typeof callback !== 'function') return () => {}
    const handler = (_event, payload) => {
      const text = typeof payload?.text === 'string' ? payload.text : ''
      if (text) callback(text)
    }
    ipcRenderer.on(shared.QUICK_ASK_TEXT_CHANNEL, handler)
    return () => ipcRenderer.removeListener(shared.QUICK_ASK_TEXT_CHANNEL, handler)
  },
  setTrayUnread: count => {
    const n = Number(count)
    ipcRenderer.send('desktop:tray-unread', { count: Number.isFinite(n) && n > 0 ? n : 0 })
  },
  notifyNative: payload => {
    const title = typeof payload?.title === 'string' ? payload.title : ''
    const body = typeof payload?.body === 'string' ? payload.body : ''
    if (!title && !body) return
    ipcRenderer.send('desktop:notify-native', { title, body })
  },
  onAutoLock: callback => {
    if (typeof callback !== 'function') return () => {}
    const handler = (_event, payload) => callback(payload || {})
    ipcRenderer.on(shared.AUTO_LOCK_CHANNEL, handler)
    return () => ipcRenderer.removeListener(shared.AUTO_LOCK_CHANNEL, handler)
  },
  voiceStatus: () => ipcRenderer.invoke('desktop:voice-status'),
  voiceListen: options => ipcRenderer.invoke('desktop:voice-listen', options || {}),
  beginTwoFactor: () => ipcRenderer.invoke('desktop:begin-two-factor'),
  confirmTwoFactor: token => ipcRenderer.invoke('desktop:confirm-two-factor', { token: token || '' }),
  disableTwoFactor: password =>
    ipcRenderer.invoke('desktop:disable-two-factor', { password: password || '' }),
  regenerateRecoveryCodes: password =>
    ipcRenderer.invoke('desktop:regenerate-recovery-codes', { password: password || '' }),
  setMode: (nextMode, opts) => ipcRenderer.invoke('desktop:set-mode', nextMode, opts || {}),
  restart: () => ipcRenderer.invoke('desktop:restart'),
  wipeLocalData: password => ipcRenderer.invoke('desktop:wipe-local-data', { password: password || '' }),
  getHelloAvailability: () => ipcRenderer.invoke('desktop:get-hello-availability'),
  openSetup: () => ipcRenderer.invoke('desktop:open-setup'),

  testApiUrl: url => ipcRenderer.invoke('desktop:test-api-url', url),
  setApiUrl: (url, options) => ipcRenderer.invoke('desktop:set-api-url', url, options),
  getToken: () => ipcRenderer.invoke('desktop:get-token'),
  saveToken: token => ipcRenderer.invoke('desktop:save-token', token),
  clearToken: () => ipcRenderer.invoke('desktop:clear-token'),

  pickDocument: () => ipcRenderer.invoke('desktop:pick-document'),

  pickDirectory: () => ipcRenderer.invoke('desktop:pick-directory'),

  getDeviceId: () => ipcRenderer.invoke('desktop:get-device-id'),
  getDeviceBridgeStatus: () => ipcRenderer.invoke('desktop:get-device-bridge-status'),
  getMountDepsStatus: () => ipcRenderer.invoke('desktop:mount-deps-status'),
  installMountDep: name => ipcRenderer.invoke('desktop:install-mount-dep', name),

  openPath: (payload) => ipcRenderer.invoke('desktop:open-path', payload || {}),

  listProjectRoots: () => ipcRenderer.invoke('desktop:project-roots'),
  grantProjectRoot: root => ipcRenderer.invoke('desktop:grant-project-root', root),
  revokeProjectRoot: root => ipcRenderer.invoke('desktop:revoke-project-root', root),

  getModelConfig: () => ipcRenderer.invoke('desktop:get-model-config'),
  saveModelConfig: config => ipcRenderer.invoke('desktop:save-model-config', config || {}),
  restartLocalBackend: () => ipcRenderer.invoke('desktop:restart-local-backend'),

  restartComponent: name => ipcRenderer.invoke('desktop:restart-component', { name: name || '' }),

  getEngineEnvSettings: () => ipcRenderer.invoke('desktop:get-engine-env-settings'),
  saveEngineEnvSettings: toggles =>
    ipcRenderer.invoke('desktop:save-engine-env-settings', toggles || {}),

  getAppInfo: () => ipcRenderer.invoke('desktop:get-app-info'),
  checkUpdate: () => ipcRenderer.invoke('desktop:check-update'),
  installUpdate: () => ipcRenderer.invoke('desktop:install-update'),
  getUpdateStatus: () => ipcRenderer.invoke('desktop:update-status'),

  copyText: text => ipcRenderer.invoke('desktop:copy-text', typeof text === 'string' ? text : ''),


  onRuntimeInstallStage: callback => {
    if (typeof callback !== 'function') return () => {}
    const handler = (_event, info) => callback(info)
    ipcRenderer.on('desktop:runtime-stage', handler)
    return () => ipcRenderer.removeListener('desktop:runtime-stage', handler)
  },

  onEngineCrash: callback => {
    if (typeof callback !== 'function') return () => {}
    const handler = (_event, info) => callback(info)
    ipcRenderer.on(shared.ENGINE_CRASH_CHANNEL, handler)
    return () => ipcRenderer.removeListener(shared.ENGINE_CRASH_CHANNEL, handler)
  },

  cancelRuntimeInstall: () => ipcRenderer.invoke(shared.RUNTIME_CANCEL_CHANNEL),

  retryRuntimeInstallWithMirror: () => ipcRenderer.invoke(shared.RUNTIME_MIRROR_CHANNEL),

  titleBar: {
    mode: titleBarMode,
    minimize: () => ipcRenderer.invoke(shared.WINDOW_CHANNELS.minimize),
    toggleMaximize: () => ipcRenderer.invoke(shared.WINDOW_CHANNELS.toggleMaximize),
    close: () => ipcRenderer.invoke(shared.WINDOW_CHANNELS.close),
    getState: () => ipcRenderer.invoke(shared.WINDOW_CHANNELS.getState),
    onStateChange: callback => {
      if (typeof callback !== 'function') return () => {}
      const handler = (_event, state) => callback(state)
      ipcRenderer.on(shared.WINDOW_CHANNELS.state, handler)
      return () => ipcRenderer.removeListener(shared.WINDOW_CHANNELS.state, handler)
    },
  },

  browserView: {
    attach: rect => ipcRenderer.invoke('desktop:browser-view-attach', rect),
    setBounds: rect => ipcRenderer.invoke('desktop:browser-view-set-bounds', rect),
    setVisible: visible => ipcRenderer.invoke('desktop:browser-view-set-visible', visible),
    detach: () => ipcRenderer.invoke('desktop:browser-view-detach', null),
    setNetworkPolicy: policy =>
      ipcRenderer.invoke('desktop:browser-view-network-policy', policy),
    status: () => ipcRenderer.invoke('desktop:browser-view-status', null),
  },
})
