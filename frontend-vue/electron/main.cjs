const {
  app,
  BrowserWindow,
  WebContentsView,
  shell,
  Menu,
  ipcMain,
  session,
  dialog,
  Tray,
  Notification,
  globalShortcut,
  nativeImage,
  clipboard,
  powerMonitor,
  net,
  screen,
  nativeTheme,
  protocol,
} = require('electron')
const fs = require('node:fs')
const crypto = require('node:crypto')
const path = require('node:path')
const { execFile } = require('node:child_process')
const { fileURLToPath } = require('node:url')
const {
  resolveApiUrl,
  resolveMode,
  readDeviceSettings,
  readRuntimeDeviceSettings,
  readConfig,
  writeConfig,
  saveApiUrl,
  saveDeviceSettings,
  saveMode,
  markApiUrlPending,
  consumeApiUrlPending,
  probe,
} = require('./config.cjs')
const shared = require('./shared.cjs')
const browserViewModule = require('./browser-view.cjs')
const browserCdp = require('./browser-cdp.cjs')
const browserHighlight = require('./browser-highlight.cjs')
const { startHighlightServer } = require('./browser-highlight-server.cjs')
const captchaCsp = require('./captcha-csp.cjs')
const pluginHost = require('./plugin-host.cjs')
protocol.registerSchemesAsPrivileged([
  {
    scheme: pluginHost.SCHEME,
    privileges: { standard: true, secure: true, supportFetchAPI: true, corsEnabled: false },
  },
])
const engineEnvSettings = require('./engine-env.cjs')
const dataDirAcl = require('./data-dir-acl.cjs')
const { createSensitiveStoreGate } = require('./sensitive-store-gate.cjs')
const windowsHello = require('./windows-hello.cjs')
const accountVerify = require('./account-verify.cjs')
const twoFactor = require('./two-factor.cjs')
const ipcGuard = require('./ipc-guard.cjs')
const windowState = require('./window-state.cjs')
const shellDiagnostics = require('./shell-diagnostics.cjs')
const { createGlobalShortcut, DEFAULT_BINDING } = require('./global-shortcut.cjs')
const {
  API_URL_ARG_PREFIX,
  MODE_ARG_PREFIX,
  ALLOW_INSECURE_ARG_PREFIX,
  DEFAULT_DEV_URL,
  partitionFor,
  shouldQuitOnAllWindowsClosed,
  resolveStartupWindow,
  isAllowedPermission,
  PIP_INDEX_MIRRORS,
  RUNTIME_CANCEL_CHANNEL,
  RUNTIME_MIRROR_CHANNEL,
  AUTO_LOCK_CHANNEL,
  TITLEBAR_ARG_PREFIX,
  WINDOW_CHANNELS,
} = shared
const DEVICE_TOKEN_ARG_PREFIX = shared.DEVICE_TOKEN_ARG_PREFIX || '--chiron-device-token='
const tokenOrigin = require('./token-origin.cjs')
const { readToken, readTokenResult, writeToken, clearToken } = require('./token-store.cjs')
const { switchMode } = require('./mode-switch.cjs')
const { wipeLocalData, relaunchAfterWipe } = require('./wipe-data.cjs')
const { createDeviceFSBridge } = require('./device-fs.cjs')
const deviceFsModule = require('./device-fs.cjs')
const { createApprovedRoots, screenRootCandidate } = require('./approved-roots.cjs')
const openPathGuard = require('./open-path-guard.cjs')
const { createMountDeps } = require('./mount-deps.cjs')
const {
  parseLatestYml,
  compareVersions,
  pickLatestRelease,
  manifestUrlForTag,
  installerUrlForTag,
} = require('./update-check.cjs')
const {
  validateLatestManifest,
  gateInstallerLaunch,
} = require('./update-manifest.cjs')
const { normalizeUnread, trayTooltip, showWindowLabel } = require('./tray-badge.cjs')

const isDev = process.argv.includes('--dev')
const DEV_URL = process.env.CHIRON_DEV_URL || DEFAULT_DEV_URL

const WINDOW_BACKGROUND = '#161616'

const USE_CUSTOM_TITLEBAR = process.platform !== 'darwin'

let mainWindow = null

let currentApiUrl = ''

let forceSetup = false

function currentCloudTokenOrigin() {
  try {
    const settings = readDeviceSettings()
    if (resolveMode(settings) !== 'cloud') return ''
    return tokenOrigin.normalizeOrigin(resolveApiUrl(settings))
  } catch {
    return ''
  }
}


let currentMode = 'local'

let deviceBridge = null

let projectRoots = null

const sensitiveStoreGate = createSensitiveStoreGate({
  log: (level, message) => logMain(level, message),
})

let mountDeps = null
let localBackend = blankLocalBackend()

function blankLocalBackend() {
  return { ok: false, baseUrl: '', token: '', dataDir: '', via: '', reason: 'not-started', message: '' }
}

const configuredSessions = new WeakSet()

let localBackendStopped = false

let isQuitting = false

const TRAY_HINT_KEY = 'trayHintShown'

let startupComplete = false

let holdingWindows = 0

function holdingWindowQuota(fn) {
  holdingWindows += 1
  try {
    return fn()
  } finally {
    holdingWindows -= 1
  }
}

let tray = null
let trayUnreadCount = 0

const QUICK_ASK_WINDOW_SIZE = { width: 560, height: 172 }
const QUICK_ASK_RESET_CHANNEL = 'desktop:quick-ask-reset'

let quickAskWindow = null
let quickAskRevealPending = false

function createQuickAskWindow() {
  if (quickAskWindow && !quickAskWindow.isDestroyed()) return quickAskWindow
  const partition = partitionFor(currentMode || resolveMode(readDeviceSettings()))
  quickAskWindow = new BrowserWindow({
    width: QUICK_ASK_WINDOW_SIZE.width,
    height: QUICK_ASK_WINDOW_SIZE.height,
    show: false,
    frame: false,
    resizable: false,
    minimizable: false,
    maximizable: false,
    fullscreenable: false,
    skipTaskbar: true,
    alwaysOnTop: true,
    backgroundColor: nativeTheme.shouldUseDarkColors ? '#161a1f' : '#fbfbfa',
    webPreferences: {
      preload: path.join(__dirname, 'quick-ask-preload.cjs'),
      partition,
      contextIsolation: true,
      nodeIntegration: false,
      sandbox: true,
    },
  })
  registerTrustedWebContents(quickAskWindow.webContents, 'quickAsk')
  quickAskWindow.webContents.setWindowOpenHandler(() => ({ action: 'deny' }))
  quickAskWindow.webContents.on('will-navigate', event => event.preventDefault())
  quickAskWindow.on('blur', () => {
    if (quickAskWindow && !quickAskWindow.isDestroyed() && !quickAskWindow.webContents.isDevToolsOpened()) {
      quickAskWindow.hide()
    }
  })
  quickAskWindow.on('closed', () => {
    quickAskWindow = null
    quickAskRevealPending = false
  })
  quickAskWindow
    .loadFile(path.join(__dirname, 'quick-ask.html'))
    .catch(err => logMain('warn', `quick-ask window load failed: ${err && err.message}`))
  return quickAskWindow
}

function showQuickAskWindow() {
  const win = createQuickAskWindow()
  if (!win || win.isDestroyed()) return false
  const reveal = () => {
    if (!win || win.isDestroyed()) return
    try {
      const cursor = screen.getCursorScreenPoint()
      const area = screen.getDisplayNearestPoint(cursor).workArea
      win.setPosition(
        Math.round(area.x + (area.width - QUICK_ASK_WINDOW_SIZE.width) / 2),
        Math.round(area.y + Math.max(72, (area.height - QUICK_ASK_WINDOW_SIZE.height) * 0.2)),
      )
    } catch {
    }
    win.show()
    win.focus()
    win.webContents.send(QUICK_ASK_RESET_CHANNEL)
  }
  if (win.webContents.isLoading()) {
    quickAskRevealPending = true
    win.webContents.once('did-finish-load', () => {
      if (!quickAskRevealPending) return
      quickAskRevealPending = false
      reveal()
    })
  } else {
    reveal()
  }
  return true
}

let quickAskShortcut = null
const QUICK_ASK_SHORTCUT_SUPPORTED =
  process.platform === 'win32' || process.platform === 'darwin'

function triggerQuickAsk() {
  if (showQuickAskWindow()) return
  showMainWindow()
  if (mainWindow && !mainWindow.isDestroyed()) {
    mainWindow.webContents.send(shared.QUICK_ASK_CHANNEL)
  }
}

function quickAskShortcutState() {
  if (!QUICK_ASK_SHORTCUT_SUPPORTED) return { binding: '', status: 'unsupported', error: '' }
  if (!quickAskShortcut) return { binding: '', status: 'disabled', error: '' }
  return quickAskShortcut.read()
}

function registerQuickAskShortcut() {
  if (!QUICK_ASK_SHORTCUT_SUPPORTED) {
    logMain('info', 'global shortcut disabled on this platform')
    return quickAskShortcutState()
  }
  if (quickAskShortcut) return quickAskShortcutState()
  const raw = readConfig()
  const stored =
    raw && typeof raw === 'object' && raw.shortcuts && typeof raw.shortcuts.quickAsk === 'string'
      ? raw.shortcuts.quickAsk
      : DEFAULT_BINDING
  quickAskShortcut = createGlobalShortcut({
    globalShortcut,
    binding: stored,
    save: binding => saveDeviceSettings({ shortcuts: { quickAsk: binding } }),
    press: triggerQuickAsk,
  })
  const state = quickAskShortcut.start()
  if (state.status === 'unavailable') {
    logMain('warn', `quick-ask shortcut ${state.binding} is already in use by another program`)
  } else if (state.status !== 'registered' && state.status !== 'disabled') {
    logMain('warn', `quick-ask shortcut ${state.binding} not registered: ${state.error || state.status}`)
  }
  return state
}

function buildTrayMenu() {
  const shortcut = quickAskShortcutState()
  return Menu.buildFromTemplate([
    { label: showWindowLabel(trayUnreadCount), click: () => showMainWindow() },
    {
      label: '快速提问',
      ...(shortcut.binding ? { accelerator: shortcut.binding } : {}),
      click: () => {
        if (!showQuickAskWindow()) showMainWindow()
      },
    },
    { type: 'separator' },
    {
      label: '退出 Chiron',
      click: () => {
        isQuitting = true
        app.quit()
      },
    },
  ])
}

function createTray() {
  if (tray || process.platform !== 'win32') return
  const iconPath = path.join(__dirname, 'resources', 'icon-32.png')
  const image = nativeImage.createFromPath(iconPath)
  if (image.isEmpty()) {
    logMain('warn', `tray icon missing or unreadable: ${iconPath}`)
    return
  }
  tray = new Tray(image)
  tray.setToolTip(trayTooltip(trayUnreadCount))
  tray.on('click', () => showMainWindow())
  tray.on('double-click', () => showMainWindow())
  tray.setContextMenu(buildTrayMenu())
}

function showTrayHintOnce() {
  if (!tray || process.platform !== 'win32') return
  try {
    const cfg = readConfig() || {}
    if (cfg[TRAY_HINT_KEY]) return
    tray.displayBalloon({
      title: 'Chiron 仍在后台运行',
      content: '窗口已收进托盘，Agent 会继续运行。要彻底退出，请右键托盘图标选择「退出 Chiron」。',
    })
    writeConfig({ ...cfg, [TRAY_HINT_KEY]: true })
  } catch (err) {
    logMain('warn', `tray hint failed: ${err && err.message}`)
  }
}

function showMainWindow() {
  if (!mainWindow || mainWindow.isDestroyed()) {
    createWindow()
    return
  }
  mainWindow.restore()
  mainWindow.show()
  mainWindow.focus()
}

let installWindow = null

const RUNTIME_STAGE_CHANNEL = 'desktop:runtime-stage'

const APP_ID = 'com.chiron.agent'
const APP_ROOT = path.resolve(__dirname, '..')
const DEV_ORIGIN = (() => {
  try {
    return new URL(DEV_URL).origin
  } catch {
    return ''
  }
})()

function logMain(level, message) {
  const line = `${new Date().toISOString()} [${level}] ${message}\n`
  try {
    const file = path.join(app.getPath('userData'), 'logs', 'main.log')
    fs.mkdirSync(path.dirname(file), { recursive: true })
    fs.appendFileSync(file, line)
  } catch {
  }
  if (level === 'error') console.error(message)
}

function isTrustedUrl(rawUrl) {
  try {
    const url = new URL(rawUrl)
    if (url.protocol === 'file:') {
      const filePath = path.resolve(fileURLToPath(url))
      return filePath === APP_ROOT || filePath.startsWith(APP_ROOT + path.sep)
    }
    return isDev && url.origin === DEV_ORIGIN
  } catch {
    return false
  }
}

function buildCsp() {
  const local = "'self' file:"
  const connect = ["'self'", 'file:']
  if (currentApiUrl) {
    try {
      const api = new URL(currentApiUrl)
      connect.push(api.origin)
      connect.push(`${api.protocol === 'https:' ? 'wss' : 'ws'}://${api.host}`)
    } catch {
    }
  }
  const captcha = captchaCsp.buildCaptchaCsp()
  return [
    `default-src ${local}`,
    `script-src ${[local, "'wasm-unsafe-eval'", ...captcha.script].join(' ')}`,
    `style-src ${local} 'unsafe-inline'`,
    `img-src ${local} data: blob:`,
    `media-src ${local} data: blob:`,
    `font-src ${local} data:`,
    `connect-src ${[...connect, ...captcha.connect].join(' ')}`,
    `worker-src ${local} blob:`,
    `child-src ${local} blob:`,
    `frame-src ${[local, 'blob:', ...captcha.frame].join(' ')}`,
    "object-src 'none'",
    "base-uri 'none'",
    `form-action ${local}`,
  ].join('; ')
}

function showLoadError(code, description, failedUrl) {
  if (!mainWindow || mainWindow.isDestroyed()) return
  if (code === -3) return
  if (failedUrl.includes('/error.html')) return
  logMain('error', `load failed (${code}) ${description} ${failedUrl}`)
  mainWindow
    .loadFile(path.join(__dirname, 'error.html'), {
      query: {
        code: String(code),
        desc: description || '',
        url: failedUrl || '',
        retry: failedUrl || '',
      },
    })
    .catch(err => logMain('error', `error page load failed: ${err.message}`))
}

process.on('uncaughtException', err => logMain('error', `uncaughtException: ${err?.stack || err}`))
process.on('unhandledRejection', reason => logMain('error', `unhandledRejection: ${reason}`))

function assertTrustedSender(event) {
  const verdict = ipcGuard.checkSender(event, {
    isTrustedUrl,
    allowedWebContents: trustedWebContents,
  })
  if (!verdict.ok) {
    logMain('warn', `blocked IPC (${verdict.reason}) from ${verdict.url || '<unknown>'}`)
    throw new Error('forbidden')
  }
  const kind = windowKindOf(verdict.webContentsId)
  const channel = String((event && event.channel) || '')
  if (channel && kind && !ipcGuard.canCall(kind, channel)) {
    logMain('warn', `blocked IPC channel=${channel} for window=${kind}`)
    throw new Error('forbidden')
  }
  return verdict
}

let browserViewHost = null

function getBrowserViewHost() {
  if (browserViewHost) return browserViewHost
  browserViewHost = browserViewModule.createBrowserViewHost(
    { WebContentsView },
    { getWindow: () => mainWindow },
  )
  return browserViewHost
}

let browserHighlightService = null

async function browserEngineEnv() {
  const env = {}

  if (isDev) env.CHIRON_DEV_URL = DEV_URL

  const cdpUrl = await browserCdp
    .readCdpEndpoint({ userDataDir: app.getPath('userData') })
    .catch(() => null)
  if (cdpUrl) env.CHIRON_BROWSER_CDP_URL = cdpUrl

  try {
    if (!browserHighlightService) {
      browserHighlightService = await startHighlightServer({
        token: crypto.randomBytes(24).toString('hex'),
        onHighlight: async (request) => {
          if (!browserViewHost) return { skipped: 'no-view' }
          const script = browserHighlight.buildHighlightScript(request)
          try {
            return await browserViewHost.executeJavaScript('main', script)
          } catch (err) {
            logMain('debug', `browser highlight failed: ${err?.message || err}`)
            return { skipped: 'error' }
          }
        },
      })
    }
    env.CHIRON_BROWSER_HIGHLIGHT_URL = browserHighlightService.url
    env.CHIRON_BROWSER_HIGHLIGHT_TOKEN = browserHighlightService.token
  } catch (err) {
    logMain('warn', `browser highlight server unavailable: ${err?.message || err}`)
  }

  return env
}

function browserViewForDevice() {
  if (!browserViewHost) return null
  return browserViewHost.getView('main')
}

function runPowerShell(script, timeoutMs) {
  return new Promise((resolve, reject) => {
    const encoded = Buffer.from(script, 'utf16le').toString('base64')
    execFile(
      'powershell.exe',
      ['-NoProfile', '-NonInteractive', '-ExecutionPolicy', 'Bypass', '-EncodedCommand', encoded],
      { timeout: timeoutMs, windowsHide: true, maxBuffer: 1024 * 1024 },
      (error, stdout, stderr) => {
        if (error) {
          reject(new Error(String(stderr || error.message || error)))
          return
        }
        resolve(String(stdout || ''))
      },
    )
  })
}

function registerBrowserViewIpc() {
  let lastNetworkPolicy = 'inherit'
  const flushNetworkPolicy = () => {
    if (!browserViewHost) return false
    return browserViewHost.setNetworkPolicy('main', lastNetworkPolicy)
  }
  const guard = (event) => {
    assertTrustedSender(event)
    return true
  }

  ipcMain.handle('desktop:browser-view-attach', (event, rect) => {
    guard(event)
    const host = getBrowserViewHost()
    const attached = host.attach('main', rect)
    deviceFsModule.setActiveBrowserView(browserViewForDevice())
    if (attached) flushNetworkPolicy()
    return attached
  })

  ipcMain.handle('desktop:browser-view-set-bounds', (event, rect) => {
    guard(event)
    if (!browserViewHost) return false
    return browserViewHost.setBounds('main', rect)
  })

  ipcMain.handle('desktop:browser-view-set-visible', (event, visible) => {
    guard(event)
    if (!browserViewHost) return false
    const minimized = Boolean(mainWindow && mainWindow.isMinimized && mainWindow.isMinimized())
    const show = browserViewModule.shouldShowView({
      visible: Boolean(visible),
      minimized,
      bounds: { width: 1, height: 1 },
    })
    return browserViewHost.setVisible('main', show)
  })

  ipcMain.handle('desktop:browser-view-network-policy', (event, policy) => {
    guard(event)
    lastNetworkPolicy = String(policy || 'inherit')
    return flushNetworkPolicy()
  })

  ipcMain.handle('desktop:browser-view-detach', (event) => {
    guard(event)
    if (!browserViewHost) return false
    return browserViewHost.detach('main')
  })

  ipcMain.handle('desktop:voice-status', async (event) => {
    if (guard(event)) return { available: false, cultures: [], reason: 'forbidden' }
    const script = [
      'Add-Type -AssemblyName System.Speech',
      '$c = @([System.Speech.Recognition.SpeechRecognitionEngine]::InstalledRecognizers | ForEach-Object { $_.Culture.Name })',
      'ConvertTo-Json -Compress -InputObject ([pscustomobject]@{ cultures = $c })',
    ].join('; ')
    try {
      const out = await runPowerShell(script, 20000)
      const data = JSON.parse(out.trim() || '{}')
      const rawCultures = data.cultures
      const cultures = (Array.isArray(rawCultures) ? rawCultures : rawCultures ? [rawCultures] : [])
        .map(name => String(name || ''))
        .filter(Boolean)
      return { available: cultures.length > 0, cultures, reason: cultures.length ? '' : 'no_recognizer' }
    } catch (error) {
      return { available: false, cultures: [], reason: String(error?.message || error || 'probe_failed') }
    }
  })

  ipcMain.handle('desktop:voice-listen', async (event, options) => {
    if (guard(event)) return { ok: false, text: '', error: 'forbidden' }
    const seconds = Math.min(60, Math.max(3, Number(options?.seconds) || 15))
    const script = [
      'Add-Type -AssemblyName System.Speech',
      '$e = $null',
      '$out = @{ ok = $false; text = ""; error = "engine_failed" }',
      'try {',
      '  $e = New-Object System.Speech.Recognition.SpeechRecognitionEngine',
      '  $e.SetInputToDefaultAudioDevice()',
      '  $e.InitialSilenceTimeout = [TimeSpan]::FromSeconds(' + seconds + ')',
      '  $e.BabbleTimeout = [TimeSpan]::FromSeconds(' + seconds + ')',
      '  $r = $e.Recognize()',
      '  if ($null -eq $r) { $out = @{ ok = $false; text = ""; error = "silence" } }',
      '  else { $out = @{ ok = $true; text = [string]$r.Text; error = "" } }',
      '} catch { $out = @{ ok = $false; text = ""; error = [string]$_.Exception.Message } }',
      'finally { if ($null -ne $e) { try { $e.Dispose() } catch { } } }',
      'ConvertTo-Json -Compress -InputObject $out',
    ].join('; ')
    try {
      const out = await runPowerShell(script, (seconds + 15) * 1000)
      const data = JSON.parse(out.trim() || '{}')
      return {
        ok: data.ok === true,
        text: typeof data.text === 'string' ? data.text : '',
        error: String(data.error || ''),
      }
    } catch (error) {
      return { ok: false, text: '', error: String(error?.message || error || 'listen_failed') }
    }
  })

  ipcMain.handle('desktop:browser-view-status', (event) => {
    guard(event)
    if (!browserViewHost) return { attached: false, webContentsId: null, url: '' }
    return {
      attached: true,
      webContentsId: browserViewHost.webContentsId('main'),
      url: browserViewHost.currentUrl('main'),
    }
  })
}

const trustedWebContents = new Set()
const webContentsKinds = new Map()

function registerTrustedWebContents(contents, kind) {
  if (!contents) return
  trustedWebContents.add(contents.id)
  webContentsKinds.set(contents.id, kind)
  contents.once('destroyed', () => {
    trustedWebContents.delete(contents.id)
    webContentsKinds.delete(contents.id)
  })
}

function windowKindOf(id) {
  return webContentsKinds.get(Number(id)) || ''
}

function windowStateOf(win) {
  return {
    maximized: win.isMaximized(),
    fullScreen: win.isFullScreen(),
    focused: win.isFocused(),
  }
}

function attachWindowStateBroadcast(win) {
  const push = () => {
    if (!win || win.isDestroyed() || win.webContents.isDestroyed()) return
    win.webContents.send(WINDOW_CHANNELS.state, windowStateOf(win))
  }
  for (const evt of ['maximize', 'unmaximize', 'enter-full-screen', 'leave-full-screen', 'focus', 'blur', 'resize']) {
    win.on(evt, push)
  }
}

function registerAutoLock() {
  const push = reason => {
    if (currentMode !== 'local') return
    for (const win of BrowserWindow.getAllWindows()) {
      if (win.isDestroyed() || win.webContents.isDestroyed()) continue
      win.webContents.send(AUTO_LOCK_CHANNEL, { reason })
    }
  }
  const maybeLock = reason => {
    if (currentMode !== 'local') return
    twoFactor
      .getStatus()
      .then(status => {
        if (!status.enabled) return
        logMain('info', `auto-lock on ${reason}`)
        push(reason)
      })
      .catch(err => logMain('warn', `auto-lock status failed: ${err?.message || err}`))
  }
  for (const evt of ['lock-screen', 'suspend', 'resume']) {
    powerMonitor.on(evt, () => maybeLock(evt))
  }
}

function registerWindowControlIpc() {
  const windowFor = event => {
    assertTrustedSender(event)
    const win = BrowserWindow.fromWebContents(event.sender)
    if (!win || win.isDestroyed()) throw new Error('no-window')
    return win
  }

  ipcMain.handle(WINDOW_CHANNELS.minimize, event => {
    windowFor(event).minimize()
    return true
  })

  ipcMain.handle(WINDOW_CHANNELS.toggleMaximize, event => {
    const win = windowFor(event)
    if (!win.isMaximizable()) return windowStateOf(win)
    if (win.isMaximized()) win.unmaximize()
    else win.maximize()
    return windowStateOf(win)
  })

  ipcMain.handle(WINDOW_CHANNELS.close, event => {
    windowFor(event).close()
    return true
  })

  ipcMain.handle(WINDOW_CHANNELS.getState, event => windowStateOf(windowFor(event)))
}

const optionalModules = new Map()
function loadOptionalModule(name) {
  if (optionalModules.has(name)) return optionalModules.get(name)
  let mod = null
  try {
    mod = require(name)
  } catch (err) {
    logMain('info', `optional module ${name} unavailable: ${err?.message || err}`)
  }
  optionalModules.set(name, mod)
  return mod
}

async function tryStartGoStack(options = {}) {
  const stack = loadOptionalModule('./local-stack.cjs')
  const components = loadOptionalModule('./components.cjs')
  if (!stack || !components) return null

  if (typeof stack._setLog === 'function') {
    stack._setLog(msg => logMain('info', msg))
  }

  const gatewayExe = resolveGatewayExe()
  if (!gatewayExe) {
    logMain('info', '本地网关不可用（未找到 chiron.exe），退回 desktop-local core')
    return null
  }

  let launch
  try {
    launch = await components.prepareCoreLaunch(options)
  } catch (err) {
    logMain('info', `引导器运行时不可用：${err?.message || err}`)
    const failure = new Error(err?.message || String(err))
    failure.reason = err?.reason || 'runtime-unavailable'
    failure.runtimeFailure = err
    throw failure
  }

  const dataDir = resolveLocalDataDir(options.dataDir)

  const engineLaunch = await prepareEngine(components, options)

  let knowledgeLaunch = null
  try {
    const knowledgeRuntime = await components.ensureKnowledgeServiceRuntime({
      userDataPath: app.getPath('userData'),
      onRuntimeStage: options.onRuntimeStage,
      onRuntimeLine: options.onRuntimeLine,
      indexUrl: options.indexUrl,
      signal: options.signal,
    })
    if (!knowledgeRuntime.ok) {
      logMain('warn', `知识库索引服务未就绪：${knowledgeRuntime.message || knowledgeRuntime.reason}`)
    }
    knowledgeLaunch = components.resolveKnowledgeServiceLaunch({
      userDataPath: app.getPath('userData'),
    })
  } catch (err) {
    logMain('warn', `知识库索引服务准备失败：${err?.message || err}`)
  }

  try {
    const fixedPort = Number(process.env.CHIRON_GATEWAY_PORT || 0)
    let port =
      Number(options.gatewayPort) > 0
        ? Number(options.gatewayPort)
        : fixedPort > 0
          ? fixedPort
          : 0
    if (!port) {
      const preferred = readPreferredGatewayPort(dataDir)
      if (preferred && (await components.isPortAvailable(preferred))) {
        port = preferred
      }
    }
    if (!port) port = await components.pickFreePort()
    rememberGatewayPort(dataDir, port)

    const appSecret = ensureAppSecret(dataDir)
    const started = await stack.startLocalStack({
      launcher: { command: launch.command, cwd: launch.cwd },
      dataDir,
      exe: gatewayExe,
      port,
      appSecret,
      engine: engineLaunch || undefined,
      knowledge: knowledgeLaunch || undefined,
      knowledgeSecrets:
        (await resolveKnowledgeSecrets({
          gatewayBaseUrl:
            typeof stack.getStackState === 'function' ? stack.getStackState()?.gateway?.baseUrl || '' : '',
          internalToken:
            typeof stack.deriveSubsecret === 'function'
              ? stack.deriveSubsecret(appSecret, 'chiron-internal')
              : '',
        })) || undefined,
      webRoot: resolveWebRoot(),
      onEngineExit: notifyEngineExit,
      onSupervisorGiveUp: notifySupervisorGiveUp,
      env: await browserEngineEnv(),
    })

    logMain(
      'info',
      `本地网关就绪 ${started.baseUrl}（pg=${started.launcher?.pgBackend} redis=${started.launcher?.redisBackend}）`,
    )
    logMain('info', `python-engine 就绪 ${started.engine?.address || '（接管既有实例）'}`)
    if (started.schemaMismatch) {
      logMain(
        'warn',
        `网关 schema 漂移：expected=${started.schemaMismatch.expected} ` +
          `actual=${started.schemaMismatch.actual}（前端会跳到 /schema-mismatch）`,
      )
    }
    engineExitNotified = false
    return {
      ok: true,
      baseUrl: started.baseUrl,
      token: '',
      dataDir,
      via: 'go-stack',
      reason: '',
      message: '',
      schemaMismatch: started.schemaMismatch || null,
    }
  } catch (err) {
    const message = err?.message || String(err)
    logMain('error', `本地网关启动失败：${message}`)
    const error = err instanceof Error ? err : new Error(message)
    error.reason = error.reason || 'gateway-stack-failed'
    throw error
  }
}

function resolveGatewayExe() {
  const exeName = process.platform === 'win32' ? 'chiron.exe' : 'chiron'
  const candidates = []
  if (process.resourcesPath) candidates.push(path.join(process.resourcesPath, exeName))
  candidates.push(path.join(__dirname, '..', '..', exeName))
  for (const candidate of candidates) {
    if (fs.existsSync(candidate)) return candidate
  }
  return ''
}

function resolveWebRoot() {
  const stack = loadOptionalModule('./local-stack.cjs')
  if (!stack || typeof stack.resolveWebRoot !== 'function') return ''
  return stack.resolveWebRoot({
    resourcesDir: process.resourcesPath,
    devDist: path.join(__dirname, '..', 'dist'),
  })
}

async function prepareEngine(components, options) {
  await components.ensureEngineRuntime(options)
  return components.resolveEngineLaunch({ userDataPath: app.getPath('userData') })
}

async function resolveKnowledgeSecrets(options = {}) {
  const mod = loadOptionalModule('./secrets.cjs')
  if (!mod || typeof mod.readSecrets !== 'function') return null
  let secrets
  try {
    secrets = await mod.readSecrets()
  } catch (err) {
    logMain('warn', `读取模型配置失败，知识库将退回环境变量: ${err?.message || err}`)
    return null
  }
  if (!secrets || typeof secrets !== 'object') {
    return fetchGatewayKnowledgeModel(options.gatewayBaseUrl, options.internalToken)
  }

  const providers = secrets.providers && typeof secrets.providers === 'object' ? secrets.providers : {}
  const pick = name => (providers[name] && typeof providers[name] === 'object' ? providers[name] : null)
  const active = String(secrets.active || '').trim().toLowerCase()
  const wanted = active === 'openai' ? 'openai-compatible' : active
  const entry =
    pick(wanted) ||
    pick('openai-compatible') ||
    pick('openai') ||
    pick('ollama')
  if (!entry) return null

  const model = String(entry.model || '').trim()
  if (!model) return fetchGatewayKnowledgeModel(options.gatewayBaseUrl, options.internalToken)
  return {
    model,
    baseUrl: String(entry.baseUrl || '').trim(),
    apiKey: String(entry.apiKey || '').trim(),
  }
}

async function fetchGatewayKnowledgeModel(baseUrl, internalToken = '') {
  const base = String(baseUrl || process.env.CHIRON_GATEWAY_URL || process.env.GATEWAY_INTERNAL_URL || '')
    .trim()
    .replace(/\/+$/, '')
  if (!base) return null
  const token = String(internalToken || process.env.INTERNAL_TOKEN || '').trim()
  if (!token) return null
  try {
    const resp = await runtime().fetch(`${base}/v1/internal/knowledge-model`, {
      headers: { 'X-Internal-Token': token, Accept: 'application/json' },
      signal: AbortSignal.timeout ? AbortSignal.timeout(3000) : undefined,
    })
    if (!resp.ok) return null
    const body = await resp.json()
    const payload = body && typeof body.data === 'object' && body.data ? body.data : body
    if (!payload || !payload.available || !payload.chat_model) return null
    return {
      model: String(payload.chat_model || '').trim(),
      baseUrl: String(payload.base_url || '').trim(),
      apiKey: String(payload.api_key || '').trim(),
    }
  } catch (err) {
    logMain('info', `网关模型配置不可用（检索服务会自行重试）：${err?.message || err}`)
    return null
  }
}

function ensureAppSecret(dataDir) {
  const file = path.join(dataDir, 'auth', 'app-secret')
  try {
    const existing = fs.readFileSync(file, 'utf8').trim()
    if (existing.length >= 32) return existing
  } catch {
  }
  const secret = crypto.randomBytes(32).toString('hex')
  try {
    fs.mkdirSync(path.dirname(file), { recursive: true })
    fs.writeFileSync(file, secret, { mode: 0o600 })
  } catch (err) {
    logMain('warn', `无法持久化 APP_SECRET：${err?.message || err}`)
  }
  return secret
}

function resolveLocalDataDir(explicit) {
  return explicit ? String(explicit) : path.join(app.getPath('userData'), 'local')
}

const GATEWAY_PORT_PREF_FILENAME = 'gateway-port.pref'

function readPreferredGatewayPort(dataDir) {
  try {
    const raw = fs.readFileSync(path.join(String(dataDir || ''), GATEWAY_PORT_PREF_FILENAME), 'utf8').trim()
    const port = Number(raw)
    return Number.isInteger(port) && port > 0 && port < 65536 ? port : 0
  } catch {
    return 0
  }
}

function rememberGatewayPort(dataDir, port) {
  const value = Number(port)
  if (!dataDir || !Number.isInteger(value) || value <= 0) return
  const target = path.join(String(dataDir), GATEWAY_PORT_PREF_FILENAME)
  try {
    fs.mkdirSync(path.dirname(target), { recursive: true })
    fs.writeFileSync(target, String(value), { encoding: 'utf8', mode: 0o600 })
  } catch {
  }
}

async function startLocalBackend(options = {}) {
  if (currentMode !== 'local') {
    return {
      ok: false,
      baseUrl: '',
      token: '',
      dataDir: '',
      reason: 'not-local',
      message: `当前是${currentMode}模式，不启动本地后端`,
    }
  }
  const components = loadOptionalModule('./components.cjs')
  if (!components) {
    return {
      ok: false,
      baseUrl: '',
      token: '',
      dataDir: '',
      reason: 'components-missing',
      message: '本地组件未随此版本安装',
    }
  }
  try {
    const goStack = await tryStartGoStack(options)
    if (goStack && goStack.ok) return goStack
  } catch (err) {
    const message = err?.message || String(err)
    logMain('error', `本地网关链路失败：${message}`)
    const cancelled = isAbortError(err) || /安装已被取消|用户取消了这次安装/.test(message)
    return {
      ok: false,
      baseUrl: '',
      token: '',
      dataDir: '',
      reason: cancelled ? 'install-cancelled' : err?.reason || 'stack-failed',
      message,
    }
  }

  return {
    ok: false,
    baseUrl: '',
    token: '',
    dataDir: '',
    reason: 'gateway-unavailable',
    message:
      '本地网关不可用：未找到 chiron 二进制或本地运行时尚未就绪。' +
      '请确认安装包完整（resources/chiron），或先执行一次运行时安装后重启应用。',
  }
}

function openInstallWindow() {
  if (installWindow && !installWindow.isDestroyed()) return installWindow
  installWindow = new BrowserWindow({
    width: 520,
    height: 620,
    resizable: false,
    maximizable: false,
    fullscreenable: false,
    backgroundColor: WINDOW_BACKGROUND,
    show: false,
    title: 'Chiron — 正在准备本地环境',
    webPreferences: {
      preload: path.join(__dirname, 'preload.cjs'),
      partition: partitionFor('local'),
      contextIsolation: true,
      nodeIntegration: false,
      sandbox: false,
      additionalArguments: [`${MODE_ARG_PREFIX}local`, `${TITLEBAR_ARG_PREFIX}native`],
    },
  })
  installWindow.once('ready-to-show', () => {
    if (installWindow && !installWindow.isDestroyed()) installWindow.show()
  })
  installWindow.on('closed', () => {
    installWindow = null
  })
  installWindow.loadFile(path.join(__dirname, 'install.html')).catch(err => {
    logMain('warn', `install page load failed: ${err?.message || err}`)
  })
  return installWindow
}

function closeInstallWindow() {
  const win = installWindow
  installWindow = null
  if (win && !win.isDestroyed()) win.destroy()
}

function broadcastRuntimeStage(info) {
  const win = installWindow
  if (!win || win.isDestroyed()) return
  try {
    win.webContents.send(RUNTIME_STAGE_CHANNEL, info)
  } catch {
  }
}

function isAbortError(err) {
  if (!err) return false
  if (err.name === 'AbortError') return true
  return err.code === 'ABORT_ERR'
}

const runtimeInstallControl = {
  controller: null,
  indexUrl: '',

  reset() {
    if (this.controller) {
      try {
        this.controller.abort('安装已重新开始')
      } catch {
      }
    }
    this.controller = new AbortController()
    return this.controller
  },

  cancel(reason = '用户取消了这次安装') {
    const controller = this.controller
    if (!controller || controller.signal.aborted) return { ok: false, reason: 'not-running' }
    try {
      controller.abort(reason)
    } catch {
    }
    logMain('info', `运行时安装已取消：${reason}`)
    return { ok: true }
  },

  signal() {
    return this.controller ? this.controller.signal : undefined
  },
}

function handleRuntimeCancel() {
  const result = runtimeInstallControl.cancel()
  if (result.ok) {
    broadcastRuntimeStage({
      stage: 'cancelled',
      message: '已取消安装。可以重试，或改用镜像源后重试。',
      failed: true,
      retryableWithMirror: true,
    })
  }
  return result
}

function handleRuntimeMirrorRetry() {
  const mirror = PIP_INDEX_MIRRORS[0]
  if (!mirror) return { ok: false, reason: 'no-mirror' }
  runtimeInstallControl.indexUrl = mirror.url
  logMain('info', `运行时安装改用镜像源：${mirror.label} ${mirror.url}`)
  runtimeInstallControl.cancel(`改用镜像源 ${mirror.label} 重试`)
  return { ok: true, mirror }
}

function inspectLocalRuntime() {
  const components = loadOptionalModule('./components.cjs')
  if (!components || typeof components.inspectLocalRuntime !== 'function') {
    return { ready: true, reason: 'unknown', message: '' }
  }
  try {
    const result = components.inspectLocalRuntime()
    for (const b of Array.isArray(result?.rebinds) ? result.rebinds : []) {
      if (!b || !b.rebound) continue
      logMain('info', `runtime python binding rebound (${b.target}): ${b.from} -> ${b.to}`)
    }
    return result && typeof result === 'object' ? result : { ready: true, reason: 'unknown', message: '' }
  } catch (err) {
    logMain('warn', `runtime inspect failed: ${err?.message || err}`)
    return { ready: true, reason: 'unknown', message: '' }
  }
}

async function stopLocalBackend() {
  if (localBackendStopped || !localBackend.ok) return false
  const ownership = localBackend
  localBackend = blankLocalBackend()
  localBackendStopped = true

  const via = ownership.via
  if (!via) {
    logMain('info', 'local backend 未曾成功启动，无需停止')
    return false
  }

  const stoppers = {
    'go-stack': () => {
      const stack = loadOptionalModule('./local-stack.cjs')
      return stack && typeof stack.stopLocalStack === 'function' ? stack.stopLocalStack() : null
    },
  }
  const stopper = stoppers[via]
  if (!stopper) {
    logMain('warn', `本地后端链路未知（via=${via}），没有对应的停止函数：进程可能未被回收`)
    return false
  }

  try {
    const result = await stopper()
    if (result === null) {
      logMain('warn', `本地后端链路 ${via} 的停止函数不可用：进程可能未被回收`)
      return false
    }
    const detail =
      via === 'go-stack' && result && typeof result === 'object'
        ? `（gateway=${Boolean(result.gatewayStopped)} engine=${Boolean(result.engineStopped)} launcher=${Boolean(result.launcherStopped)}）`
        : `（core=${Boolean(result)}）`
    logMain('info', `local backend stopped ${via}${detail}`)
    return true
  } catch (err) {
    logMain('warn', `local backend stop failed (${via}): ${err?.message || err}`)
    return false
  }
}

function configureSession(partition) {
  const winSession = session.fromPartition(partition)
  if (configuredSessions.has(winSession)) return winSession
  configuredSessions.add(winSession)

  pluginHost.registerProtocol(winSession)

  winSession.webRequest.onHeadersReceived((details, callback) => {
    const responseHeaders = details.responseHeaders || {}
    const isApiRequest =
      currentApiUrl &&
      (details.url === currentApiUrl || details.url.startsWith(`${currentApiUrl}/`))
    if (isApiRequest) {
      responseHeaders['Access-Control-Allow-Origin'] = ['null']
    }
    if (shared.shouldInjectHeaderCsp(details)) {
      responseHeaders['Content-Security-Policy'] = [buildCsp()]
    }
    callback({ responseHeaders })
  })

  winSession.setPermissionRequestHandler((wc, permission, callback, details) => {
    const requestingUrl = details?.requestingUrl || wc.getURL()
    if (!isTrustedUrl(requestingUrl) || !isAllowedPermission(permission)) {
      logMain('warn', `denied permission ${permission} from ${requestingUrl}`)
      callback(false)
      return
    }
    if (permission === 'media') {
      const types = details?.mediaTypes || []
      callback(types.length === 0 || types.every(type => type === 'audio'))
      return
    }
    callback(true)
  })
  winSession.setPermissionCheckHandler((wc, permission, requestingOrigin, details) => {
    const requestingUrl = details?.requestingUrl || wc.getURL() || requestingOrigin
    if (!isTrustedUrl(requestingUrl) || !isAllowedPermission(permission)) return false
    if (permission === 'media' && details?.mediaType === 'video') return false
    return true
  })

  winSession.on('will-download', (_event, item) => {
    logMain('info', `download start: ${item.getFilename()} ${item.getURL()}`)
    item.once('done', (_e, state) => {
      logMain(
        state === 'completed' ? 'info' : 'warn',
        `download ${state}: ${item.getFilename()} -> ${item.getSavePath()}`,
      )
    })
  })

  return winSession
}

async function askInitialMode(settings) {
  if (!settings.needsModeChoice) return false
  const { response } = await dialog.showMessageBox({
    type: 'question',
    title: '选择运行模式',
    message: '这台设备要如何运行 Chiron？',
    detail:
      '本地模式：数据与模型都在本机运行，免登录。\n' +
      '连接服务器：使用团队 Chiron 服务，用账号密码或 API Key 登录。',
    buttons: ['使用本地模式', '连接服务器'],
    defaultId: 0,
    cancelId: 0,
    noLink: true,
  })
  if (response === 1) {
    saveMode('cloud')
    markApiUrlPending(true)
    logMain('info', `initial mode recorded: cloud (was ${settings.mode})`)
  } else {
    saveMode('local')
    logMain('info', `initial mode recorded: local (was ${settings.mode})`)
  }
  return true
}

async function confirmModeSwitch(nextMode) {
  const label = nextMode === 'local' ? '本地模式' : '云端模式'
  const detail =
    nextMode === 'local'
      ? '应用会重启并尝试启动本机后端；本地组件未安装时会显示提示页。本地数据目录不会被删除。'
      : '应用会重启，并清空本地模式下的登录状态与缓存。本地数据目录不会被删除。'
  const { response } = await dialog.showMessageBox({
    type: 'question',
    title: '切换运行模式',
    message: `切换到${label}？`,
    detail,
    buttons: ['切换并重启', '取消'],
    defaultId: 1,
    cancelId: 1,
    noLink: true,
  })
  if (response !== 0) return
  try {
    await applyModeSwitch(nextMode, {})
  } catch (err) {
    dialog.showErrorBox('切换运行模式失败', err?.message || String(err))
  }
}

function recordLocalStart(status) {
  if (!status || !status.ok) return
  try {
    const patch = { local: { lastStartedAt: new Date().toISOString() } }
    if (status.dataDir) patch.local.dataDir = String(status.dataDir)
    saveDeviceSettings(patch)
  } catch (err) {
    logMain('warn', `record local start failed: ${err?.message || err}`)
  }
}

async function applyModeSwitch(mode, opts) {
  const result = await switchMode({
    nextMode: mode,
    deleteLocalData: Boolean(opts && opts.deleteLocalData),
    skipApiUrlConfirm: Boolean(opts && opts.skipApiUrlConfirm),
    stopBackend: async () => {
      if (currentMode === 'local') {
        await stopLocalBackend()
      }
    },
    electron: { app, session },
    log: logMain,
  })
  return result
}

function restartNow() {
  void (async () => {
    try {
      if (currentMode === 'local') {
        await stopLocalBackend()
      }
    } catch (err) {
      logMain('warn', `stop before restart failed: ${err?.message || err}`)
    }
    app.relaunch()
    setImmediate(() => app.exit(0))
  })()
}

async function askLocalBackendRecovery(status) {
  const actions = ['retry', 'quit']
  const installFailed =
    status?.reason === 'runtime-unavailable' || status?.reason === 'install-failed'
  const message = installFailed
    ? '本地运行时没能装好，Chiron 打不开主界面'
    : '本机后端没能启动，Chiron 打不开主界面'
  const hint = installFailed
    ? '这是首次启动准备 Python 环境时的失败，通常与网络有关（下载依赖超时）。\n' +
      '可以重试一次；若反复失败，请检查网络或在安装窗口里切换镜像源。'
    : '可以重试一次，或退出应用排查安装。'
  try {
    const { response } = await dialog.showMessageBox({
      type: 'warning',
      title: '本地模式未就绪',
      message,
      detail: `${status.message || '未知原因'}\n\n${hint}`,
      buttons: ['重试启动', '退出'],
      defaultId: 0,
      cancelId: 2,
      noLink: true,
    })
    return actions[response] || 'quit'
  } catch (err) {
    logMain('warn', `local recovery dialog failed: ${err?.message || err}`)
    return 'quit'
  }
}

let engineExitNotified = false

function notifyEngineExit(info = {}) {
  const how =
    info.code === null || info.code === undefined
      ? `信号 ${info.signal || '未知'}`
      : `退出码 ${info.code}`
  const tail = String(info.stderrTail || '').trim().split('\n').slice(-8).join('\n')
  logMain('error', `python-engine 运行中退出（${how}）${tail ? `\n${tail}` : ''}`)
  if (engineExitNotified) return
  engineExitNotified = true

  const win = mainWindow && !mainWindow.isDestroyed() ? mainWindow : null
  if (!win) return
  dialog
    .showMessageBox(win, {
      type: 'error',
      title: '本地 AI 引擎已停止',
      message: '聊天、知识库与记忆现在都不可用',
      detail:
        `python-engine 进程退出了（${how}）。界面与本地数据库还在，所以其它页面照常，` +
        '但一发消息就会失败。\n\n' +
        (tail ? `引擎输出（尾部）：\n${tail}\n\n` : '') +
        '可以立刻重启应用；若反复出现，请连同这条信息一起反馈。',
      buttons: ['重启应用', '稍后手动重启'],
      defaultId: 0,
      cancelId: 1,
      noLink: true,
    })
    .then(({ response }) => {
      if (response === 0) restartNow()
    })
    .catch(err => logMain('warn', `engine exit dialog failed: ${err?.message || err}`))
}

let supervisorGaveUpNotified = false

function forwardEngineCrash(crashLog) {
  const win = mainWindow && !mainWindow.isDestroyed() ? mainWindow : null
  if (!win || !crashLog || !crashLog.path) return
  try {
    win.webContents.send(shared.ENGINE_CRASH_CHANNEL, {
      path: String(crashLog.path),
      lastLine: String(crashLog.lastLine || ''),
      at: String(crashLog.at || ''),
    })
  } catch (err) {
    logMain('warn', `engine crash log forward failed: ${err?.message || err}`)
  }
}

function notifySupervisorGiveUp(role, info = {}) {
  const label = role === 'gateway' ? '本地网关' : role === 'engine' ? '本地 AI 引擎' : String(role)
  const tail = String(info.stderrTail || '').trim().split('\n').slice(-8).join('\n')
  const crashLog = info.crashLog || null
  const crashText = crashLog
    ? `崩溃日志：${crashLog.path}` +
      (crashLog.lastLine ? `\n最后一行：${crashLog.lastLine}` : '')
    : ''
  forwardEngineCrash(crashLog)
  logMain(
    'error',
    `本地组件 ${role} 连续崩溃已达上限，停止自愈（code=${info.code} signal=${info.signal || ''}` +
      (info.reason ? ` reason=${info.reason}` : '') +
      '）' +
      (crashLog ? `\n${crashText}` : '') +
      (tail ? `\n${tail}` : ''),
  )
  if (supervisorGaveUpNotified) return
  supervisorGaveUpNotified = true

  const win = mainWindow && !mainWindow.isDestroyed() ? mainWindow : null
  if (!win) return
  dialog
    .showMessageBox(win, {
      type: 'error',
      title: `${label}反复崩溃，已停止自动重启`,
      message: '本地后端无法自行恢复，功能会持续不可用',
      detail:
        `${label}在短时间内连续崩溃（连续 3 次，或 10 分钟内累计 3 次），` +
        '自动重启已停止：' +
        '为避免反复重建拖垮机器，不再继续尝试。\n\n' +
        (crashText ? `${crashText}\n\n` : '') +
        (tail ? `最近的输出（尾部）：\n${tail}\n\n` : '') +
        '重启应用会重新尝试一次完整的启动。若反复出现，请连同这条信息一起反馈。',
      buttons: ['重启应用', '稍后手动重启'],
      defaultId: 0,
      cancelId: 1,
      noLink: true,
    })
    .then(({ response }) => {
      if (response === 0) restartNow()
    })
    .catch(err => logMain('warn', `supervisor give-up dialog failed: ${err?.message || err}`))
}

async function startLocalBackendWithProgress(options = {}) {
  const runtime = inspectLocalRuntime()
  const knowledgeNeedsInstall = Boolean(runtime.knowledge) && runtime.knowledge.ready === false
  if (runtime.ready && !knowledgeNeedsInstall) return startLocalBackend(options)
  logMain(
    'info',
    runtime.ready
      ? `knowledge runtime not ready (${runtime.knowledge?.reason}): ${runtime.knowledge?.message || ''}`
      : `local runtime not ready (${runtime.reason}): ${runtime.message || ''}`,
  )
  openInstallWindow()
  try {
    return await startLocalBackend({
      ...options,
      onRuntimeStage: info => broadcastRuntimeStage(info),
      onRuntimeLine: line => logMain('info', `[runtime] ${line}`),
    })
  } finally {
    closeInstallWindow()
  }
}

async function confirmUnlockWithHello(options = {}) {
  const message = options.message || '确认是您本人正在打开 Chiron'
  const failTitle = options.failTitle || '未通过身份确认'
  const failBody =
    options.failBody || 'Chiron 需要先确认是您本人才能打开。请重新启动应用并完成 Windows Hello 验证。'
  if (process.platform !== 'win32') return true

  let availability = null
  try {
    availability = await windowsHello.checkAvailability()
  } catch (err) {
    logMain('warn', `Windows Hello 可用性探测失败，跳过确认：${err?.message || err}`)
    return true
  }
  if (availability !== 'Available') {
    logMain('info', `Windows Hello 不可用（${availability || 'unknown'}），跳过二次确认`)
    return true
  }

  let result = null
  try {
    result = await windowsHello.requestVerificationResult(message)
  } catch (err) {
    logMain('warn', `Windows Hello 确认调用失败，跳过：${err?.message || err}`)
    return true
  }

  if (result === 'Verified') {
    logMain('info', 'Windows Hello 二次确认通过')
    return true
  }

  logMain('warn', `Windows Hello 二次确认未通过（${result || 'unknown'}），退出应用`)
  dialog.showErrorBox(failTitle, failBody)
  return false
}

async function confirmSensitiveAction(options = {}) {
  const message = options.message || '确认执行此操作'
  const password = typeof options.password === 'string' ? options.password : ''

  if (process.platform !== 'win32') {
    return {
      ok: false,
      reason: 'verification-unavailable',
      message: '当前平台没有可用的原生身份验证，已拒绝执行该操作（请改用设置页的显式确认）',
    }
  }

  let availability = null
  try {
    availability = await windowsHello.checkAvailability()
  } catch (err) {
    logMain('warn', `Windows Hello 探测失败，转密码验证：${err?.message || err}`)
    availability = null
  }

  if (availability === 'Available') {
    let result = null
    try {
      result = await windowsHello.requestVerificationResult(message)
    } catch (err) {
      logMain('warn', `Windows Hello 调用失败，转密码验证：${err?.message || err}`)
      result = null
    }
    if (result === 'Verified') return { ok: true, reason: 'verified', message: '' }
    if (result === 'Canceled' || result === 'RetriesExhausted') {
      return { ok: false, reason: 'denied', message: '身份确认未通过' }
    }
  }

  if (!password) {
    return {
      ok: false,
      reason: 'needs-password',
      message: '未检测到可用的 Windows Hello，请输入当前 Windows 账户密码以确认身份',
    }
  }

  const account = dataDirAcl.currentAccount()
  const result = await accountVerify.verifyAccountPassword({ account, password })
  if (result.ok) return { ok: true, reason: 'verified', message: '' }

  if (result.reason === 'unavailable' || result.reason === 'unsupported') {
    logMain('warn', `账户验证不可用：${result.message || result.reason}`)
    return { ok: false, reason: 'verification-unavailable', message: result.message }
  }

  logMain('warn', `账户密码验证未通过：${result.reason}`)
  return { ok: false, reason: result.reason, message: result.message }
}

function createWindow() {
  const settings = readDeviceSettings()
  currentMode = resolveMode(settings)
  const partition = partitionFor(currentMode)

  const route = resolveStartupWindow({
    localBackend,
    mode: currentMode,
    apiUrl: currentMode === 'cloud' ? resolveApiUrl(settings) : '',
    pendingApiUrl: currentMode === 'cloud' ? consumeApiUrlPending() : false,
    forceSetup,
  })
  const apiUrl = route.apiUrl
  const target = route.target
  currentApiUrl = apiUrl
  configureSession(partition)

  const isDialog = target !== 'app'

  const frameless = USE_CUSTOM_TITLEBAR && target === 'app'
  const windowChrome = target !== 'app' ? {} : frameless ? { frame: false } : { titleBarStyle: 'hiddenInset' }

  const additionalArguments = [`${MODE_ARG_PREFIX}${currentMode}`]
  if (apiUrl) additionalArguments.push(`${API_URL_ARG_PREFIX}${apiUrl}`)
  additionalArguments.push(`${ALLOW_INSECURE_ARG_PREFIX}${settings.allowInsecure === true ? '1' : '0'}`)
  if (currentMode === 'local' && localBackend.token) {
    additionalArguments.push(`${DEVICE_TOKEN_ARG_PREFIX}${localBackend.token}`)
  }
  const titleBarMode = target !== 'app' ? 'native' : frameless ? 'custom' : 'inset'
  additionalArguments.push(`${TITLEBAR_ARG_PREFIX}${titleBarMode}`)

  const restoreRect =
    target === 'app'
      ? windowState.placement({
          saved: windowState.loadState(windowState.stateFile(app.getPath('userData'))),
          areas: screen.getAllDisplays().map(display => display.workArea),
          primary: screen.getPrimaryDisplay().workArea,
          fallback: { width: 1440, height: 900 },
          min: { width: 960, height: 640 },
        })
      : {}

  mainWindow = new BrowserWindow({
    ...(restoreRect.x !== undefined ? { x: restoreRect.x, y: restoreRect.y } : {}),
    width: restoreRect.width || (isDialog ? 520 : 1440),
    height: restoreRect.height || (isDialog ? 620 : 900),
    minWidth: isDialog ? 420 : 960,
    minHeight: isDialog ? 480 : 640,
    resizable: !isDialog,
    backgroundColor: WINDOW_BACKGROUND,
    show: false,
    autoHideMenuBar: true,
    ...windowChrome,
    webPreferences: {
      preload: path.join(
        __dirname,
        target === 'app' ? 'preload.cjs' : 'aux-preload.cjs',
      ),
      partition,
      contextIsolation: true,
      nodeIntegration: false,
      sandbox: false,
      plugins: true,
      additionalArguments,
    },
  })

  registerTrustedWebContents(mainWindow.webContents, target === 'app' ? 'main' : target)

  mainWindow.once('ready-to-show', () => mainWindow.show())

  if (target === 'app') {
    if (restoreRect.maximized) mainWindow.maximize()
    windowState.track(mainWindow, windowState.stateFile(app.getPath('userData')))
  }

  if (target === 'app') {
    createTray()
    registerQuickAskShortcut()
    mainWindow.on('minimize', () => {
      browserViewHost?.setVisible('main', false)
      if (!tray || !mainWindow || mainWindow.isDestroyed()) return
      mainWindow.setSkipTaskbar(true)
    })
    mainWindow.on('restore', () => {
      if (!mainWindow || mainWindow.isDestroyed()) return
      mainWindow.setSkipTaskbar(false)
    })

    mainWindow.on('close', event => {
      if (isQuitting) return
      if (!tray || !mainWindow || mainWindow.isDestroyed()) return
      event.preventDefault()
      mainWindow.hide()
      showTrayHintOnce()
      logMain('info', 'main window hidden to tray; local backend and agent keep running')
    })
  }

  attachWindowStateBroadcast(mainWindow)

  mainWindow.webContents.setWindowOpenHandler(({ url }) => {
    if (/^https?:/i.test(url)) shell.openExternal(url)
    return { action: 'deny' }
  })

  mainWindow.webContents.on('will-navigate', (event, url) => {
    if (isTrustedUrl(url)) return
    event.preventDefault()
    if (/^https?:/i.test(url)) shell.openExternal(url)
    else logMain('warn', `blocked navigation: ${url}`)
  })

  mainWindow.webContents.on('did-fail-load', (_event, code, description, validatedURL, isMainFrame) => {
    if (!isMainFrame) return
    showLoadError(code, description, validatedURL)
  })

  mainWindow.webContents.on('render-process-gone', (_event, details) => {
    logMain('error', `renderer gone: ${details.reason} exitCode=${details.exitCode}`)
    if (details.reason === 'clean-exit' || !mainWindow || mainWindow.isDestroyed()) return
    const choice = dialog.showMessageBoxSync(mainWindow, {
      type: 'error',
      title: '页面进程已退出',
      message: `界面进程异常退出（${details.reason}）。`,
      buttons: ['重新加载', '关闭'],
      defaultId: 0,
      cancelId: 1,
    })
    if (choice === 0) mainWindow.reload()
  })

  mainWindow.on('unresponsive', () => {
    logMain('warn', 'window unresponsive')
    if (!mainWindow || mainWindow.isDestroyed()) return
    const choice = dialog.showMessageBoxSync(mainWindow, {
      type: 'warning',
      title: '界面无响应',
      message: '界面暂时没有响应，是否重新加载？',
      buttons: ['继续等待', '重新加载'],
      defaultId: 0,
      cancelId: 1,
    })
    if (choice === 1) mainWindow.reload()
  })

  if (isDev && target === 'app') {
    mainWindow.loadURL(DEV_URL)
    mainWindow.webContents.openDevTools({ mode: 'detach' })
  } else if (target === 'setup') {
    mainWindow.loadFile(path.join(__dirname, 'setup.html'))
  } else if (target === 'error') {
    mainWindow.loadFile(path.join(__dirname, 'error.html'), {
      query: {
        code: localBackend.reason || '',
        desc: localBackend.message || '本地后端未就绪',
        url: '',
        retry: '',
      },
    })
  } else {
    mainWindow.loadFile(path.join(__dirname, '..', 'dist', 'index.html'))
  }

  mainWindow.on('closed', () => {
    try {
      browserViewHost?.destroyAll()
    } catch (err) {
      logMain('debug', `browser view destroy failed: ${err?.message || err}`)
    }
    browserViewHost = null
    mainWindow = null
  })

  syncDeviceBridge()
}

function syncDeviceBridge() {
  if (!deviceBridge) return
  if (currentMode === 'cloud' && currentApiUrl) {
    deviceBridge.start(currentApiUrl).catch(err => {
      logMain('warn', `device fs bridge start failed: ${err?.message || err}`)
    })
  } else {
    deviceBridge.stop()
  }
}

function relaunchIntoApp() {
  const old = mainWindow
  mainWindow = null
  holdingWindowQuota(() => {
    if (old) old.destroy()
    createWindow()
  })
}

function relaunchIntoSetup() {
  const old = mainWindow
  mainWindow = null
  holdingWindowQuota(() => {
    if (old) old.destroy()
    forceSetup = true
    try {
      createWindow()
    } finally {
      forceSetup = false
    }
  })
}

async function confirmProjectRootApproval(rootCanonical, targetPath) {
  const detailLines = [`目录：${rootCanonical}`]
  if (targetPath && targetPath !== rootCanonical) detailLines.push(`目标：${targetPath}`)
  detailLines.push('', '批准后桌面端才能读写/打开该目录内的文件；随时可在设置里撤销。')
  const options = {
    type: 'warning',
    title: '授权项目根目录',
    message: '桌面端请求访问一个尚未授权的目录',
    detail: detailLines.join('\n'),
    buttons: ['允许', '取消'],
    defaultId: 1,
    cancelId: 1,
    noLink: true,
  }
  try {
    const result = mainWindow && !mainWindow.isDestroyed()
      ? await dialog.showMessageBox(mainWindow, options)
      : await dialog.showMessageBox(options)
    const approved = result && result.response === 0
    logMain(approved ? 'info' : 'warn', `项目根授权${approved ? '通过' : '被用户拒绝'}`)
    return approved
  } catch (err) {
    logMain('error', `项目根授权对话框失败：${err?.message || err}`)
    return false
  }
}

async function confirmExecutableOpen(info = {}) {
  const file = String(info.path || '')
  const name = path.basename(file)
  const ext = String(info.ext || '')
  const options = {
    type: 'warning',
    title: '确认打开可执行内容',
    message: `即将用系统默认程序打开：${name}`,
    detail: [
      `路径：${file}`,
      `类型：${info.kind || 'unknown'}${ext ? `（.${ext}）` : ''}`,
      '',
      '打开它可能执行代码（脚本、安装器、快捷方式都在此列）。',
      '确认请勾选下面的复选框后再点「打开」。',
    ].join('\n'),
    buttons: ['打开', '取消'],
    defaultId: 1,
    cancelId: 1,
    noLink: true,
    checkboxLabel: '我确认要打开这个可执行文件',
    checkboxChecked: false,
  }
  try {
    const result = mainWindow && !mainWindow.isDestroyed()
      ? await dialog.showMessageBox(mainWindow, options)
      : await dialog.showMessageBox(options)
    const approved = Boolean(result && result.response === 0 && result.checkboxChecked)
    logMain(approved ? 'warn' : 'info', `可执行文件打开确认${approved ? '通过' : '未通过'}：${name}`)
    return approved
  } catch (err) {
    logMain('error', `可执行打开确认对话框失败：${err?.message || err}`)
    return false
  }
}

const UPDATE_REPO = process.env.CHIRON_UPDATE_REPO || 'JulyZ0/chiron-desktop'
const UPDATE_MANIFEST_URL = `https://github.com/${UPDATE_REPO}/releases/latest/download/latest.yml`
const UPDATE_HTTP_TIMEOUT_MS = 15000
const UPDATE_DOWNLOAD_TIMEOUT_MS = 30 * 60 * 1000

let lastUpdate = null
let updateJob = null
let updateTask = null
let updateJobSavedAt = 0

async function httpsGetBuffer(url, _redirects = 5, timeoutMs = UPDATE_HTTP_TIMEOUT_MS) {
  const controller = new AbortController()
  const timer = setTimeout(() => controller.abort(), timeoutMs)
  try {
    const res = await net.fetch(url, {
      redirect: 'follow',
      signal: controller.signal,
      headers: { 'User-Agent': `Chiron/${app.getVersion()}` },
    })
    if (!res.ok) {
      const error = new Error(`HTTP ${res.status}`)
      error.status = res.status
      throw error
    }
    return Buffer.from(await res.arrayBuffer())
  } finally {
    clearTimeout(timer)
  }
}

function buildUpdateCheckResult(current, manifest, release) {
  if (!manifest.version || !manifest.file?.url) {
    return { ok: false, reason: 'manifest', message: '更新清单缺少版本或安装包地址', current }
  }
  const hasUpdate = compareVersions(manifest.version, current) > 0
  lastUpdate = hasUpdate
    ? (release ? { ...manifest, tag: release.tag } : manifest)
    : null
  return {
    ok: true,
    current,
    latest: manifest.version,
    hasUpdate,
    releaseUrl: release?.htmlUrl || `https://github.com/${UPDATE_REPO}/releases/latest`,
  }
}

async function checkUpdateViaReleaseList(current) {
  const listUrl = `https://api.github.com/repos/${UPDATE_REPO}/releases?per_page=30`
  let release = null
  try {
    const raw = await httpsGetBuffer(listUrl)
    release = pickLatestRelease(JSON.parse(raw.toString('utf8')), {
      current,
      channel: String(process.env.CHIRON_UPDATE_CHANNEL || '').trim() || undefined,
      withdrawn: String(process.env.CHIRON_UPDATE_WITHDRAWN || '')
        .split(',')
        .map(t => t.trim())
        .filter(Boolean),
      pin: String(process.env.CHIRON_UPDATE_PIN || '').trim() || undefined,
    })
  } catch (err) {
    return {
      ok: false,
      reason: 'not-published',
      message: `更新清单不可用（latest.yml 404），读取发布列表也失败：${err?.message || String(err)}。请到发布页手动下载：https://github.com/${UPDATE_REPO}/releases`,
      current,
    }
  }
  if (!release) {
    return {
      ok: false,
      reason: 'not-published',
      message: `没有找到公开的安装包（Release 可能仍是草稿）。请到发布页手动下载：https://github.com/${UPDATE_REPO}/releases`,
      current,
    }
  }
  let manifest
  try {
    const text = (await httpsGetBuffer(manifestUrlForTag(UPDATE_REPO, release.tag))).toString('utf8')
    const validated = validateLatestManifest(parseLatestYml(text))
    if (!validated.ok) {
      return {
        ok: false,
        reason: 'manifest-invalid',
        message: `更新清单不合法（${validated.errors.join(', ')}）。请到发布页手动下载：https://github.com/${UPDATE_REPO}/releases`,
        current,
      }
    }
    manifest = { ...validated.manifest, notes: validated.manifest.notes || '' }
  } catch (err) {
    return {
      ok: false,
      reason: 'not-published',
      message: `公开版本 ${release.tag} 的更新清单不可用（${err?.message || String(err)}）。请到发布页手动下载：${release.htmlUrl || `https://github.com/${UPDATE_REPO}/releases`}`,
      current,
    }
  }
  return buildUpdateCheckResult(current, manifest, release)
}

async function checkAppUpdate() {
  const current = app.getVersion()
  if (!app.isPackaged) {
    return { ok: false, reason: 'unpackaged', message: '开发模式不检查更新', current }
  }
  let text = ''
  try {
    text = (await httpsGetBuffer(UPDATE_MANIFEST_URL)).toString('utf8')
  } catch (err) {
    if (err?.status === 404) {
      return checkUpdateViaReleaseList(current)
    }
    return { ok: false, reason: 'network', message: err?.message || String(err), current }
  }
  const validated = validateLatestManifest(parseLatestYml(text))
  if (!validated.ok) {
    return {
      ok: false,
      reason: 'manifest-invalid',
      message: `更新清单不合法（${validated.errors.join(', ')}）。请到发布页手动下载：https://github.com/${UPDATE_REPO}/releases`,
      current,
    }
  }
  return buildUpdateCheckResult(current, validated.manifest, null)
}

function updateRootDir() {
  return path.join(app.getPath('userData'), 'updates')
}

function updateStatePath() {
  return path.join(updateRootDir(), 'state.json')
}

function updateJobSnapshot() {
  if (!updateJob) return { state: 'idle' }
  return { ...updateJob }
}

async function persistUpdateJob(force = false) {
  if (!updateJob) return
  const now = Date.now()
  if (!force && now - updateJobSavedAt < 1000) return
  updateJobSavedAt = now
  try {
    await fs.promises.mkdir(updateRootDir(), { recursive: true })
    const tmp = `${updateStatePath()}.tmp`
    await fs.promises.writeFile(tmp, JSON.stringify(updateJob), 'utf8')
    await fs.promises.rename(tmp, updateStatePath())
  } catch (err) {
    logMain('warn', `update state persist failed: ${err?.message || err}`)
  }
}

async function loadUpdateJob() {
  if (updateJob) return
  try {
    const raw = await fs.promises.readFile(updateStatePath(), 'utf8')
    const parsed = JSON.parse(raw)
    if (!validUpdateJob(parsed)) return
    if (parsed.state === 'downloading' || parsed.state === 'verifying' || parsed.state === 'launching') {
      parsed.state = 'paused'
    }
    updateJob = parsed
  } catch {
  }
}

function validUpdateJob(job) {
  if (!job || typeof job !== 'object') return false
  if (!job.version || !job.asset || !job.url) return false
  if (!/\.(exe|msi)$/i.test(job.asset)) return false
  if (!String(job.url).startsWith(`https://github.com/${UPDATE_REPO}/releases/download/`)) return false
  return true
}

function newUpdateJobFromLatest() {
  const file = lastUpdate.file
  return {
    state: 'downloading',
    version: lastUpdate.version,
    url: installerUrlForTag(UPDATE_REPO, lastUpdate.tag || '', file.url),
    asset: path.basename(file.url),
    sha512: file.sha512 || '',
    total: 0,
    downloaded: 0,
    message: '',
  }
}

async function sha512File(file) {
  return new Promise((resolve, reject) => {
    const h = crypto.createHash('sha512')
    const s = fs.createReadStream(file)
    s.on('data', c => h.update(c))
    s.on('error', reject)
    s.on('end', () => resolve(h.digest('base64')))
  })
}

async function runUpdateJob() {
  const job = updateJob
  const dir = path.join(updateRootDir(), job.version)
  await fs.promises.mkdir(dir, { recursive: true })
  const part = path.join(dir, `${job.asset}.part`)
  const final = path.join(dir, job.asset)

  const openInstaller = async () => {
    let bytes = null
    try {
      bytes = await fs.promises.readFile(final)
    } catch (err) {
      job.state = 'error'
      job.message = `读取安装包失败：${(err && err.message) || err}`
      await persistUpdateJob(true)
      return
    }
    const gate = gateInstallerLaunch({
      buffer: bytes,
      manifest: { file: { sha512: job.sha512 } },
      installerSignature: job.signature || '',
      publicKey: String(process.env.CHIRON_UPDATE_PUBKEY || '').trim(),
    })
    if (!gate.ok) {
      job.state = 'error'
      job.message = `安装包未通过校验（${gate.reason}），已拒绝启动`
      logMain('error', `installer launch refused: ${gate.reason}`)
      await persistUpdateJob(true)
      return
    }

    const failure = await shell.openPath(final)
    if (failure) {
      job.state = 'error'
      job.message = failure
      await persistUpdateJob(true)
      return
    }
    job.state = 'ready'
    job.message = ''
    await persistUpdateJob(true)
  }

  if (fs.existsSync(final)) {
    if (!job.sha512) {
      job.state = 'error'
      job.message = '缓存安装包缺少摘要，已拒绝启动（请重新下载）'
      await persistUpdateJob(true)
      return
    }
    if ((await sha512File(final)) === job.sha512) {
      job.downloaded = job.total || fs.statSync(final).size
      await openInstaller()
      return
    }
    await fs.promises.rm(final, { force: true }).catch(() => {})
  }

  let start = 0
  try {
    start = (await fs.promises.stat(part)).size
  } catch {
    start = 0
  }
  job.downloaded = start
  job.state = 'downloading'
  await persistUpdateJob(true)

  const controller = new AbortController()
  const timer = setTimeout(() => controller.abort(), UPDATE_DOWNLOAD_TIMEOUT_MS)
  let handle = null
  try {
    const headers = { 'User-Agent': `Chiron/${app.getVersion()}` }
    if (start > 0) headers.Range = `bytes=${start}-`
    const res = await net.fetch(job.url, {
      redirect: 'follow',
      signal: controller.signal,
      headers,
    })
    if (!res.ok && res.status !== 416) {
      const err = new Error(`HTTP ${res.status}`)
      err.status = res.status
      throw err
    }

    if (res.status === 416 && start > 0) {
      job.downloaded = start
      job.total = start
    } else {
      const append = res.status === 206 && start > 0
      if (!append) {
        start = 0
        job.downloaded = 0
      }
      const range = res.headers.get('content-range') || ''
      const rangeTotal = Number((range.match(/\/(\d+)$/) || [])[1] || 0)
      const len = Number(res.headers.get('content-length') || 0)
      job.total = rangeTotal || (len > 0 ? start + len : 0)
      handle = await fs.promises.open(part, append ? 'a' : 'w')
      const reader = res.body?.getReader()
      if (!reader) throw new Error('download stream unavailable')
      for (;;) {
        const { done, value } = await reader.read()
        if (done) break
        if (value && value.byteLength) {
          await handle.write(value)
          job.downloaded += value.byteLength
          await persistUpdateJob()
        }
      }
    }
    if (handle) {
      await handle.close()
      handle = null
    }

    job.state = 'verifying'
    await persistUpdateJob(true)
    if (job.sha512) {
      const actual = await sha512File(part)
      if (actual !== job.sha512) {
        await fs.promises.rm(part, { force: true }).catch(() => {})
        job.downloaded = 0
        job.total = 0
        throw Object.assign(new Error('安装包校验失败（SHA-512 不一致），已删除并拒绝执行'), {
          reason: 'checksum',
        })
      }
    }
    await fs.promises.rename(part, final)
    job.state = 'launching'
    await persistUpdateJob(true)
    await openInstaller()
  } catch (err) {
    if (handle) await handle.close().catch(() => {})
    job.state = 'error'
    job.message = err?.message || String(err)
    job.reason = err?.reason || 'download'
    await persistUpdateJob(true)
  } finally {
    clearTimeout(timer)
  }
}

async function startUpdateInstall() {
  await loadUpdateJob()
  if (updateTask) return { ok: true, started: true, status: updateJobSnapshot() }
  if (lastUpdate) {
    const fresh = newUpdateJobFromLatest()
    if (!updateJob || updateJob.version !== fresh.version) updateJob = fresh
  }
  if (!updateJob || !validUpdateJob(updateJob)) {
    return { ok: false, reason: 'no-update', message: '请先检查更新' }
  }
  if (updateJob.state === 'ready') {
    updateTask = runUpdateJob().finally(() => {
      updateTask = null
    })
    return { ok: true, started: true, status: updateJobSnapshot() }
  }
  updateJob.state = 'downloading'
  updateJob.message = ''
  await persistUpdateJob(true)
  updateTask = runUpdateJob().finally(() => {
    updateTask = null
  })
  return { ok: true, started: true, status: updateJobSnapshot() }
}

const enforceUserDataIsolation = true

try {
  let resolvedUserData = shared.resolveUserDataDir({
    appData: app.getPath('appData'),
    override: process.env.CHIRON_DESKTOP_USER_DATA,
    enforceIsolation: enforceUserDataIsolation,
  })
  const usingDefaultName =
    !String(process.env.CHIRON_DESKTOP_USER_DATA || '').trim() &&
    !String(process.env.CHIRON_DESKTOP_USER_DATA_DIR_NAME || '').trim()
  if (resolvedUserData && usingDefaultName) {
    const legacyUserData = path.join(app.getPath('appData'), shared.LEGACY_USER_DATA_DIR_NAME)
    if (!fs.existsSync(resolvedUserData) && fs.existsSync(legacyUserData)) {
      try {
        fs.renameSync(legacyUserData, resolvedUserData)
        logMain('info', `userData 已从旧目录迁移：${legacyUserData} -> ${resolvedUserData}`)
      } catch (err) {
        logMain('warn', `userData 目录迁移失败，继续使用旧目录：${err?.message || err}`)
        resolvedUserData = legacyUserData
      }
    }
  }
  if (resolvedUserData) app.setPath('userData', resolvedUserData)
} catch (err) {
  logMain('warn', `userData 目录改写失败，沿用默认值：${err?.message || err}`)
}

if (enforceUserDataIsolation) {
  let aclResult = { ok: false, reason: 'not-run' }
  try {
    aclResult = dataDirAcl.hardenDataDir({ dir: app.getPath('userData'), audit: true })
  } catch (err) {
    aclResult = { ok: false, reason: `harden-threw: ${err?.message || err}` }
  }
  sensitiveStoreGate.applyHardenResult(aclResult)
  logMain(aclResult.ok ? 'info' : 'error',
    `数据目录权限收口：${aclResult.ok ? '通过' : `未通过（${aclResult.reason}）`} ${dataDirAcl.summarizeDacl(aclResult)}`)
}

projectRoots = createApprovedRoots({
  dir: app.getPath('userData'),
  log: (level, message) => logMain(level, message),
})

browserCdp.enableCdp(app, { enabled: process.env.CHIRON_BROWSER_EMBEDDED !== '0' })

const gotLock = app.requestSingleInstanceLock()
if (!gotLock) {
  app.quit()
} else {
  app.on('second-instance', () => {
    showMainWindow()
  })

  app.whenReady().then(async () => {
    if (process.platform === 'win32') app.setAppUserModelId(APP_ID)

    try {
      await askInitialMode(readDeviceSettings())
    } catch (err) {
      logMain('warn', `initial mode selection failed: ${err?.message || err}`)
    }

    currentMode = resolveMode(readDeviceSettings())
    if (currentMode === 'local' && enforceUserDataIsolation) {
      if (!(await confirmUnlockWithHello())) {
        app.quit()
        return
      }
    }

    logMain('info', `starting in ${currentMode} mode`)
    if (currentMode === 'local') {
      const runtimeState = inspectLocalRuntime()
      const knowledgeNeedsInstall =
        Boolean(runtimeState.knowledge) && runtimeState.knowledge.ready === false
      const needsInstall = !runtimeState.ready || knowledgeNeedsInstall
      if (needsInstall) {
        const why = runtimeState.ready
          ? `knowledge runtime not ready (${runtimeState.knowledge?.reason}): ${runtimeState.knowledge?.message || ''}`
          : `local runtime not ready (${runtimeState.reason}): ${runtimeState.message || ''}`
        logMain('info', why)
        openInstallWindow()
      }

      const runtimeHooks = needsInstall
        ? {
            onRuntimeStage: info => broadcastRuntimeStage(info),
            onRuntimeLine: line => logMain('info', `[runtime] ${line}`),
          }
        : {}

      const runOnce = () => {
        const controller = runtimeInstallControl.reset()
        return startLocalBackend({
          ...runtimeHooks,
          signal: controller.signal,
          indexUrl: runtimeInstallControl.indexUrl || undefined,
        })
      }

      try {
        localBackend = await runOnce()
        let attempts = 0
        while (!localBackend.ok && attempts < 2) {
          const cancelled = localBackend.reason === 'install-cancelled'
          broadcastRuntimeStage({
            stage: 'failed',
            message: localBackend.message || '安装未完成',
            failed: true,
            retryableWithMirror: !cancelled,
          })
          if (cancelled) break
          attempts += 1
          const action = await askLocalBackendRecovery(localBackend)
          if (action === 'quit') {
            app.quit()
            return
          }
          localBackend = await runOnce()
        }
      } finally {
        closeInstallWindow()
      }
      recordLocalStart(localBackend)
    }

    Menu.setApplicationMenu(
      Menu.buildFromTemplate([
        {
          label: app.name,
          submenu: [
            { role: 'about' },
            { type: 'separator' },
            { role: 'hide' },
            { role: 'hideOthers' },
            { role: 'unhide' },
            { type: 'separator' },
            { role: 'quit' },
          ],
        },
        {
          label: '编辑',
          submenu: [
            { role: 'undo' },
            { role: 'redo' },
            { type: 'separator' },
            { role: 'cut' },
            { role: 'copy' },
            { role: 'paste' },
            { role: 'selectAll' },
          ],
        },
        {
          label: '视图',
          submenu: [
            { role: 'reload' },
            { role: 'forceReload' },
            { role: 'toggleDevTools' },
            { type: 'separator' },
            { role: 'resetZoom' },
            { role: 'zoomIn' },
            { role: 'zoomOut' },
            { type: 'separator' },
            { role: 'togglefullscreen' },
            { type: 'separator' },
          ],
        },
      ]),
    )

    ipcMain.handle('desktop:test-api-url', (event, url) => {
      assertTrustedSender(event)
      return probe(url)
    })

    registerWindowControlIpc()
    registerAutoLock()
    registerBrowserViewIpc()

    ipcMain.handle(RUNTIME_CANCEL_CHANNEL, event => {
      assertTrustedSender(event)
      return handleRuntimeCancel()
    })
    ipcMain.handle(RUNTIME_MIRROR_CHANNEL, event => {
      assertTrustedSender(event)
      return handleRuntimeMirrorRetry()
    })
    ipcMain.handle('desktop:set-api-url', async (event, url, options) => {
      assertTrustedSender(event)
      const before = currentCloudTokenOrigin()
      saveApiUrl(url, { allowInsecure: options && options.allowInsecure === true })
      const after = currentCloudTokenOrigin()
      if (!tokenOrigin.sameOrigin(before, after)) {
        await clearToken()
        deviceBridge?.notifyTokenChanged()
        logMain('info', `服务地址已切换（${before || 'unset'} → ${after || 'unset'}），已清除旧登录凭据`)
      }
      if (currentMode === 'cloud') {
        relaunchIntoApp()
        return true
      }
      await applyModeSwitch('cloud', { skipApiUrlConfirm: true })
      return true
    })

    ipcMain.handle('desktop:open-setup', event => {
      assertTrustedSender(event)
      relaunchIntoSetup()
      return true
    })

    ipcMain.handle('desktop:get-token', async event => {
      assertTrustedSender(event)
      const origin = currentCloudTokenOrigin()
      const result = await readTokenResult(origin)
      if (result.cleared) {
        logMain('warn', `已清除不属于当前服务地址的登录凭据（${result.reason}）`)
      }
      return result.token
    })
    ipcMain.handle('desktop:save-token', async (event, token) => {
      assertTrustedSender(event)
      const next = String(token || '')
      if (next && !sensitiveStoreGate.isAllowed()) {
        const refusal = sensitiveStoreGate.refusal('token')
        logMain('error', `拒绝保存登录凭据：${refusal.message}`)
        return false
      }
      const ok = await writeToken(next, currentCloudTokenOrigin())
      deviceBridge?.notifyTokenChanged()
      return ok
    })
    ipcMain.handle('desktop:clear-token', event => {
      assertTrustedSender(event)
      const ok = clearToken()
      deviceBridge?.notifyTokenChanged()
      return ok
    })
    ipcMain.handle('desktop:get-device-id', event => {
      assertTrustedSender(event)
      return deviceBridge ? deviceBridge.ensureDeviceId() : null
    })
    ipcMain.handle('desktop:get-device-bridge-status', event => {
      assertTrustedSender(event)
      return deviceBridge ? deviceBridge.status() : null
    })
    ipcMain.handle('desktop:mount-deps-status', event => {
      assertTrustedSender(event)
      return mountDeps ? mountDeps.status() : null
    })
    ipcMain.handle('desktop:install-mount-dep', (event, name) => {
      assertTrustedSender(event)
      return mountDeps ? mountDeps.install(String(name || '')) : { ok: false, reason: 'unsupported' }
    })

    ipcMain.handle('desktop:get-device-settings', event => {
      assertTrustedSender(event)
      return readRuntimeDeviceSettings()
    })

    ipcMain.handle('desktop:shell-graphics', event => {
      assertTrustedSender(event)
      return shellDiagnostics.graphicsReport({
        app,
        argv: process.argv,
        disableGpuEnv: process.env.CHIRON_DISABLE_GPU,
      })
    })

    ipcMain.handle('desktop:shell-process-memory', event => {
      assertTrustedSender(event)
      try {
        return { ok: true, rows: shellDiagnostics.processMemoryRows(app.getAppMetrics()) }
      } catch (err) {
        return { ok: false, rows: [], reason: err?.message || String(err) }
      }
    })

    ipcMain.handle('desktop:get-global-shortcuts', event => {
      assertTrustedSender(event)
      return quickAskShortcutState()
    })

    ipcMain.handle('desktop:set-global-shortcut', (event, payload) => {
      assertTrustedSender(event)
      if (!QUICK_ASK_SHORTCUT_SUPPORTED) return { binding: '', status: 'unsupported', error: '' }
      const binding = typeof payload === 'string' ? payload : payload?.binding
      if (typeof binding !== 'string') return { ...quickAskShortcutState(), error: 'not-a-string' }
      if (!quickAskShortcut) {
        registerQuickAskShortcut()
      }
      const state = quickAskShortcut ? quickAskShortcut.apply(binding) : quickAskShortcutState()
      if (tray) tray.setContextMenu(buildTrayMenu())
      if (state.status === 'unavailable') {
        logMain('warn', `quick-ask shortcut ${state.binding} rejected: already in use`)
      } else if (state.error && state.error !== 'unavailable') {
        logMain('warn', `quick-ask shortcut ${binding} rejected: ${state.error}`)
      } else {
        logMain('info', `quick-ask shortcut now ${state.status} (${state.binding || 'none'})`)
      }
      return state
    })

    ipcMain.handle('desktop:copy-text', (event, text) => {
      assertTrustedSender(event)
      if (typeof text !== 'string') return { ok: false, reason: 'not-a-string' }
      const MAX_COPY_LENGTH = 4 * 1024 * 1024
      if (text.length > MAX_COPY_LENGTH) return { ok: false, reason: 'too-large' }
      try {
        clipboard.writeText(text)
        return { ok: true }
      } catch (err) {
        logMain('warn', `clipboard write failed: ${err?.message || err}`)
        return { ok: false, reason: 'write-failed', message: err?.message || String(err) }
      }
    })
    const isQuickAskSender = event => {
      assertTrustedSender(event)
      return Boolean(
        quickAskWindow &&
          !quickAskWindow.isDestroyed() &&
          event.sender === quickAskWindow.webContents,
      )
    }

    ipcMain.handle('desktop:quick-ask-submit', (event, payload) => {
      if (!isQuickAskSender(event)) return { ok: false, reason: 'unexpected-sender' }
      const text = String(payload?.text ?? '').trim().slice(0, 8000)
      if (!text) return { ok: false, reason: 'empty' }
      if (!mainWindow || mainWindow.isDestroyed()) return { ok: false, reason: 'no-window' }
      quickAskWindow.hide()
      showMainWindow()
      mainWindow.webContents.send(shared.QUICK_ASK_TEXT_CHANNEL, { text })
      return { ok: true }
    })

    ipcMain.on('desktop:quick-ask-cancel', event => {
      if (!isQuickAskSender(event)) return
      quickAskWindow.hide()
    })

    ipcMain.on('desktop:tray-unread', (event, payload) => {
      assertTrustedSender(event)
      const next = normalizeUnread(payload?.count)
      if (next === trayUnreadCount) return
      trayUnreadCount = next
      if (!tray) return
      tray.setToolTip(trayTooltip(trayUnreadCount))
      tray.setContextMenu(buildTrayMenu())
    })

    ipcMain.on('desktop:notify-native', (event, payload) => {
      assertTrustedSender(event)
      if (!Notification.isSupported()) return
      const title = String(payload?.title || 'Chiron').slice(0, 120)
      const body = String(payload?.body || '').slice(0, 500)
      if (!body) return
      try {
        const notice = new Notification({ title, body })
        notice.on('click', () => showMainWindow())
        notice.show()
      } catch (err) {
        logMain('warn', `native notification failed: ${err && err.message}`)
      }
    })

    ipcMain.handle('desktop:get-engine-env-settings', event => {
      assertTrustedSender(event)
      const dataDir = resolveLocalDataDir()
      return {
        ok: true,
        dataDir,
        toggles: engineEnvSettings.ENGINE_TOGGLES.map(spec => ({ ...spec })),
        values: engineEnvSettings.readEngineEnvSettings(dataDir),
      }
    })

    ipcMain.handle('desktop:save-engine-env-settings', (event, toggles) => {
      assertTrustedSender(event)
      try {
        const dataDir = resolveLocalDataDir()
        const saved = engineEnvSettings.writeEngineEnvSettings(dataDir, toggles)
        logMain('info', `engine env toggles saved: ${JSON.stringify(saved)}`)
        return { ok: true, values: saved }
      } catch (err) {
        return { ok: false, reason: 'write-failed', message: err?.message || String(err) }
      }
    })

    ipcMain.handle('desktop:get-os-account', event => {
      assertTrustedSender(event)
      return dataDirAcl.currentAccount()
    })

    ipcMain.handle('desktop:verify-lock-password', async (event, payload) => {
      assertTrustedSender(event)
      if (currentMode !== 'local') {
        return { ok: false, reason: 'not-local', message: '只有本地模式需要解锁' }
      }
      const password = payload && typeof payload.password === 'string' ? payload.password : ''
      const secondFactor = payload && typeof payload.token === 'string' ? payload.token : ''
      if (!password) {
        return { ok: false, reason: 'needs-password', message: '请输入当前 Windows 账户密码' }
      }
      const account = dataDirAcl.currentAccount()
      const result = await accountVerify.verifyAccountPassword({ account, password })
      if (!result.ok) {
        if (result.reason === 'unavailable' || result.reason === 'unsupported') {
          logMain('warn', `解锁验证不可用：${result.message || result.reason}`)
          return {
            ok: false,
            reason: 'verification-unavailable',
            message: result.message,
            account,
          }
        }
        logMain('warn', `解锁验证未通过：${result.reason}`)
        return { ok: false, reason: result.reason, message: result.message, account }
      }

      const status = await twoFactor.getStatus()
      if (status.unreadable) {
        logMain('error', '2FA 配置不可读：拒绝解锁，要求显式重置')
        return {
          ok: false,
          reason: 'second-factor-unreadable',
          recoverable: 'reset-two-factor',
          message:
            '第二因素配置无法读取（密钥损坏或被系统重置）。已拒绝解锁；请在 2FA 面板重置后重试。',
          account,
        }
      }
      if (status.enabled) {
        if (!secondFactor) {
          return { ok: false, reason: 'needs-second-factor', message: '请输入验证码', account }
        }
        const second = await twoFactor.verify(secondFactor)
        if (!second.ok) {
          logMain('warn', `第二因素验证未通过：${second.reason}`)
          return {
            ok: false,
            reason:
              second.reason === 'needs-token'
                ? 'needs-second-factor'
                : second.reason || 'bad-second-factor',
            message: second.reason === 'replayed' ? '这个验证码刚用过，请等下一个' : '验证码不正确',
            account,
          }
        }
      }

      logMain('info', '解锁验证通过')
      return { ok: true, reason: 'verified', message: '' }
    })

    ipcMain.handle('desktop:get-two-factor-status', async event => {
      assertTrustedSender(event)
      return { ok: true, status: await twoFactor.getStatus() }
    })

    ipcMain.handle('desktop:begin-two-factor', async event => {
      assertTrustedSender(event)
      if (currentMode !== 'local') {
        return { ok: false, reason: 'not-local', message: '只有本地模式支持第二因素' }
      }
      const status = await twoFactor.getStatus()
      if (status.enabled) {
        return { ok: false, reason: 'already-enabled', message: '第二因素已启用' }
      }
      const started = twoFactor.beginEnrollment({ account: dataDirAcl.currentAccount() })
      return { ok: true, secret: started.secret, otpauth: started.otpauth }
    })

    ipcMain.handle('desktop:confirm-two-factor', async (event, payload) => {
      assertTrustedSender(event)
      if (currentMode !== 'local') {
        return { ok: false, reason: 'not-local', message: '只有本地模式支持第二因素' }
      }
      const token = payload && typeof payload.token === 'string' ? payload.token : ''
      const result = await twoFactor.confirmEnrollment(token, {
        account: dataDirAcl.currentAccount(),
      })
      if (!result.ok) {
        logMain('warn', `第二因素启用失败：${result.reason}`)
        return { ok: false, reason: result.reason, message: '验证码不正确或配置写入失败' }
      }
      logMain('info', '第二因素已启用')
      return { ok: true, recoveryCodes: result.recoveryCodes }
    })

    ipcMain.handle('desktop:disable-two-factor', async (event, payload) => {

    ipcMain.handle('desktop:reset-two-factor', async event => {
      assertTrustedSender(event)
      const result = await twoFactor.reset()
      logMain(result.ok ? 'warn' : 'info', `2FA reset: ${result.reason}`)
      return { ...result, status: await twoFactor.getStatus() }
    })
      assertTrustedSender(event)
      if (currentMode !== 'local') {
        return { ok: false, reason: 'not-local', message: '只有本地模式支持第二因素' }
      }
      const password = payload && typeof payload.password === 'string' ? payload.password : ''
      if (!password) {
        return { ok: false, reason: 'needs-password', message: '停用第二因素需要验证账户密码' }
      }
      const account = dataDirAcl.currentAccount()
      const verified = await accountVerify.verifyAccountPassword({ account, password })
      if (!verified.ok) {
        return {
          ok: false,
          reason: verified.reason === 'bad-credential' ? 'bad-credential' : 'verify-failed',
          message: verified.message || '账户密码验证未通过',
        }
      }
      const result = await twoFactor.disable()
      if (!result.ok) return { ok: false, reason: result.reason, message: '删除配置失败' }
      logMain('info', '第二因素已停用')
      return { ok: true }
    })

    ipcMain.handle('desktop:regenerate-recovery-codes', async (event, payload) => {
      assertTrustedSender(event)
      if (currentMode !== 'local') {
        return { ok: false, reason: 'not-local', message: '只有本地模式支持第二因素' }
      }
      const password = payload && typeof payload.password === 'string' ? payload.password : ''
      if (!password) {
        return { ok: false, reason: 'needs-password', message: '重新生成恢复码需要验证账户密码' }
      }
      const verified = await accountVerify.verifyAccountPassword({
        account: dataDirAcl.currentAccount(),
        password,
      })
      if (!verified.ok) {
        return {
          ok: false,
          reason: verified.reason === 'bad-credential' ? 'bad-credential' : 'verify-failed',
          message: verified.message || '账户密码验证未通过',
        }
      }
      const result = await twoFactor.regenerateRecoveryCodes()
      if (!result.ok) return { ok: false, reason: result.reason, message: '写入失败' }
      return { ok: true, recoveryCodes: result.recoveryCodes }
    })

    ipcMain.handle('desktop:set-mode', (event, mode, opts) => {
      assertTrustedSender(event)
      return applyModeSwitch(mode, opts)
    })
    ipcMain.handle('desktop:restart', event => {
      assertTrustedSender(event)
      restartNow()
      return true
    })

    ipcMain.handle('desktop:get-hello-availability', async event => {
      assertTrustedSender(event)
      if (process.platform !== 'win32') {
        return { available: false, platform: process.platform }
      }
      try {
        const availability = await windowsHello.checkAvailability()
        return { available: availability === 'Available', availability: availability || 'unknown' }
      } catch (err) {
        logMain('warn', `Windows Hello 可用性探测失败：${err?.message || err}`)
        return { available: false, availability: 'unknown' }
      }
    })

    ipcMain.handle('desktop:wipe-local-data', async (event, payload) => {
      assertTrustedSender(event)

      if (currentMode !== 'local') {
        return { ok: false, reason: 'not-local', message: '当前不是本地模式' }
      }

      const auth = await confirmSensitiveAction({
        message: '确认清空 Chiron 的全部本机数据',
        password: payload && typeof payload.password === 'string' ? payload.password : '',
      })
      if (!auth.ok) {
        const dataDir = currentMode === 'local'
          ? path.join(app.getPath('userData'), 'local')
          : ''
        return { ok: false, reason: auth.reason, message: auth.message, dataDir }
      }

      try {
        const result = await wipeLocalData({
          electron: { app, session },
          stopBackend: async () => {
            if (currentMode === 'local') await stopLocalBackend()
          },
          tokenStore: { clearToken },
          log: logMain,
        })
        const relaunched = relaunchAfterWipe({ app }, logMain)
        return {
          ok: true,
          relaunched,
          cleaned: result.cleaned,
          warnings: result.warnings,
        }
      } catch (err) {
        logMain('error', `wipe local data failed: ${err?.message || err}`)
        return { ok: false, reason: 'wipe-failed', message: err?.message || String(err) }
      }
    })

    ipcMain.handle('desktop:pick-document', async event => {
      assertTrustedSender(event)
      const owner = BrowserWindow.fromWebContents(event.sender)
      const options = { title: '选择文档', properties: ['openFile'] }
      const result = owner
        ? await dialog.showOpenDialog(owner, options)
        : await dialog.showOpenDialog(options)
      return shared.pickDocumentResult(result)
    })

    ipcMain.handle('desktop:pick-directory', async event => {
      assertTrustedSender(event)
      const owner = BrowserWindow.fromWebContents(event.sender)
      const options = {
        title: '选择项目文件夹',
        properties: ['openDirectory', 'createDirectory'],
      }
      const result = owner
        ? await dialog.showOpenDialog(owner, options)
        : await dialog.showOpenDialog(options)
      return shared.pickDirectoryResult(result)
    })

    const MODEL_CONFIG_PROVIDERS = new Set(['ollama', 'openai-compatible'])

    function optionalSecrets() {
      const mod = loadOptionalModule('./secrets.cjs')
      if (!mod || typeof mod.readSecrets !== 'function' || typeof mod.writeSecrets !== 'function') {
        return null
      }
      return mod
    }

    function mergeProviderEntry(previous, patch) {
      const merged = { ...(previous && typeof previous === 'object' ? previous : {}) }
      for (const field of ['baseUrl', 'model']) {
        if (typeof patch[field] === 'string') merged[field] = patch[field].trim()
      }
      if (typeof patch.apiKey === 'string' && patch.apiKey.trim()) merged.apiKey = patch.apiKey.trim()
      if (patch.clearApiKey === true) delete merged.apiKey
      return merged
    }

    ipcMain.handle('desktop:get-model-config', async event => {
      assertTrustedSender(event)
      const mod = optionalSecrets()
      if (!mod || typeof mod.readPublicSecrets !== 'function') {
        return { ok: false, reason: 'secrets-unavailable', message: '当前版本不支持模型配置（secrets.cjs 未随包发布）' }
      }
      try {
        return { ok: true, config: await mod.readPublicSecrets() }
      } catch (err) {
        return { ok: false, reason: 'read-failed', message: err?.message || String(err) }
      }
    })

    ipcMain.handle('desktop:save-model-config', async (event, payload) => {
      assertTrustedSender(event)
      if (!sensitiveStoreGate.isAllowed()) {
        const refusal = sensitiveStoreGate.refusal('provider key')
        logMain('error', `拒绝保存模型密钥：${refusal.message}`)
        return refusal
      }
      const mod = optionalSecrets()
      if (!mod) {
        return { ok: false, reason: 'secrets-unavailable', message: '当前版本不支持模型配置（secrets.cjs 未随包发布）' }
      }
      try {
        const incoming = payload && typeof payload === 'object' ? payload : {}
        const current = await mod.readSecrets()
        const next = {
          version: current && current.version ? current.version : undefined,
          active: current && typeof current.active === 'string' ? current.active : '',
          providers: { ...(current && current.providers ? current.providers : {}) },
        }
        if (typeof incoming.active === 'string') next.active = incoming.active.trim().toLowerCase()
        const patches = incoming.providers && typeof incoming.providers === 'object' ? incoming.providers : {}
        for (const [name, patch] of Object.entries(patches)) {
          if (!MODEL_CONFIG_PROVIDERS.has(name)) {
            return { ok: false, reason: 'unknown-provider', message: `未知的模型服务：${name}` }
          }
          next.providers[name] = mergeProviderEntry(next.providers[name], patch && typeof patch === 'object' ? patch : {})
        }
        const written = await mod.writeSecrets(next)
        if (!written) {
          return {
            ok: false,
            reason: 'write-failed',
            message: '无法写入密钥库：系统加密存储（safeStorage）不可用或写入失败，配置未保存',
          }
        }
        logMain('info', `model config saved (active: ${next.active || 'default'})`)
        const config = typeof mod.readPublicSecrets === 'function' ? await mod.readPublicSecrets() : null
        return { ok: true, config }
      } catch (err) {
        return { ok: false, reason: 'save-failed', message: err?.message || String(err) }
      }
    })

    ipcMain.handle('desktop:restart-local-backend', async event => {
      assertTrustedSender(event)
      if (currentMode !== 'local') {
        return { ok: false, reason: 'not-local', message: '当前不是本地模式，没有可重启的本地后端' }
      }
      try {
        await stopLocalBackend()
        localBackendStopped = false
        localBackend = await startLocalBackendWithProgress()
        recordLocalStart(localBackend)
        const nextBaseUrl = localBackend.ok ? String(localBackend.baseUrl || '') : ''
        const needsRebuild = Boolean(nextBaseUrl) && nextBaseUrl !== currentApiUrl
        if (needsRebuild) {
          logMain('info', `本地后端端口已变（${currentApiUrl || '(空)'} → ${nextBaseUrl}），重建窗口以换掉注入的 API 地址`)
          setImmediate(() => {
            try {
              relaunchIntoApp()
            } catch (err) {
              logMain('warn', `重建窗口失败：${err && err.message ? err.message : err}`)
            }
          })
        }
        return {
          ok: Boolean(localBackend.ok),
          reason: localBackend.reason,
          message: localBackend.message,
          baseUrl: nextBaseUrl,
          reloading: needsRebuild,
        }
      } catch (err) {
        return { ok: false, reason: 'restart-failed', message: err?.message || String(err) }
      }
    })

    ipcMain.handle('desktop:restart-component', async (event, payload) => {
      assertTrustedSender(event)
      if (currentMode !== 'local') {
        return { ok: false, reason: 'not-local', message: '当前不是本地模式，没有本地组件可重启' }
      }
      const name = String((payload && payload.name) || '')
      const ALLOWED = new Set(['engine', 'gateway', 'knowledge'])
      if (!ALLOWED.has(name)) {
        return { ok: false, reason: 'unknown-component', message: `不支持重启的组件：${name || '(空)'}` }
      }
      const stack = loadOptionalModule('./local-stack.cjs')
      if (!stack || typeof stack.restartProcess !== 'function') {
        return { ok: false, reason: 'unsupported', message: '当前外壳版本不支持单组件重启' }
      }
      try {
        const result = await stack.restartProcess(name)
        const ok = Boolean(result && result.ok)
        logMain(ok ? 'info' : 'warn', `重启组件 ${name}：${ok ? '成功' : (result && result.reason) || '失败'}`)
        return {
          ok,
          reason: (result && result.reason) || '',
          message: (result && result.message) || '',
        }
      } catch (err) {
        return { ok: false, reason: 'restart-failed', message: err?.message || String(err) }
      }
    })

    ipcMain.handle('desktop:open-path', async (event, payload) => {
      assertTrustedSender(event)
      const target = payload && typeof payload === 'object' ? String(payload.path || '') : ''
      const reveal = Boolean(payload && payload.reveal)
      const declaredRoot = payload && typeof payload === 'object' ? String(payload.root || '') : ''
      if (!projectRoots) return { ok: false, reason: 'not-ready', message: '应用尚未就绪' }
      const verdict = await openPathGuard.authorizeOpenPath({
        target,
        reveal,
        root: declaredRoot,
        roots: projectRoots.list(),
        platform: process.platform,
        confirmRoot: async ({ root }) => confirmProjectRootApproval(root, target),
        confirmExecutable: async info => confirmExecutableOpen(info),
      })
      if (!verdict.ok) {
        if (verdict.reason !== 'missing' && verdict.reason !== 'empty-path') {
          logMain('warn', `打开路径被拒（${verdict.reason}）：${verdict.path || target}`)
        }
        return {
          ok: false,
          reason: verdict.reason || 'blocked',
          message: verdict.message || '打开失败',
          kind: verdict.kind,
        }
      }
      if (verdict.action === 'reveal') {
        shell.showItemInFolder(verdict.path)
        return { ok: true, action: 'reveal' }
      }
      const failure = await shell.openPath(verdict.path)
      if (failure) return { ok: false, reason: 'open-failed', message: failure }
      return { ok: true, action: 'open' }
    })

    ipcMain.handle('desktop:project-roots', event => {
      assertTrustedSender(event)
      return { roots: projectRoots ? projectRoots.list() : [] }
    })
    ipcMain.handle('desktop:grant-project-root', async (event, candidate) => {
      assertTrustedSender(event)
      if (!projectRoots) return { ok: false, reason: 'not-ready' }
      const value = String(candidate || '').trim()
      const screened = screenRootCandidate(value)
      if (!screened.ok) return { ok: false, reason: screened.reason, message: screened.message }
      const approved = await confirmProjectRootApproval(screened.root, screened.root)
      if (!approved) return { ok: false, reason: 'root-not-approved', message: '用户未批准该项目根' }
      try {
        const root = projectRoots.grant(screened.root)
        return { ok: true, root }
      } catch (err) {
        return { ok: false, reason: err?.reason || 'grant-failed', message: err?.message || String(err) }
      }
    })
    ipcMain.handle('desktop:revoke-project-root', (event, root) => {
      assertTrustedSender(event)
      if (!projectRoots) return { ok: false, reason: 'not-ready' }
      const removed = projectRoots.revoke(String(root || ''))
      logMain('info', `撤销项目根授权：${removed ? '已移除' : '未命中'}`)
      return { ok: removed, roots: projectRoots.list() }
    })

    ipcMain.handle('desktop:get-app-info', event => {
      assertTrustedSender(event)
      return {
        version: app.getVersion(),
        electron: process.versions.electron,
        chrome: process.versions.chrome,
        packaged: app.isPackaged,
      }
    })
    ipcMain.handle('desktop:check-update', async event => {
      assertTrustedSender(event)
      return checkAppUpdate()
    })
    ipcMain.handle('desktop:install-update', async event => {
      assertTrustedSender(event)
      return startUpdateInstall()
    })
    ipcMain.handle('desktop:update-status', async event => {
      assertTrustedSender(event)
      await loadUpdateJob()
      return updateJobSnapshot()
    })

    if (!deviceBridge) {
      deviceBridge = createDeviceFSBridge({
        app,
        readToken,
        log: logMain,
        isRootGranted: candidate => (projectRoots ? projectRoots.covers(candidate) : false),
        requestRootApproval: async info => {
          const screened = screenRootCandidate(info.root)
          if (!screened.ok) {
            logMain('warn', `设备桥请求的根不可授权（${screened.reason}）`)
            return false
          }
          const approved = await confirmProjectRootApproval(screened.root, info.path || screened.root)
          if (!approved) return false
          try {
            projectRoots.grant(screened.root)
            return true
          } catch (err) {
            logMain('warn', `设备桥根授权写入失败：${err?.message || err}`)
            return false
          }
        },
      })
    }
    if (!mountDeps) {
      mountDeps = createMountDeps({ app, net, shell, log: logMain })
    }
    createWindow()
    startupComplete = true

    app.on('activate', () => {
      if (BrowserWindow.getAllWindows().length === 0) createWindow()
    })
  })

  app.on('window-all-closed', () => {
    if (
      !shouldQuitOnAllWindowsClosed({
        platform: process.platform,
        startupComplete,
        holdingWindows,
      })
    ) {
      logMain(
        'info',
        `window-all-closed ignored (startupComplete=${startupComplete}, holdingWindows=${holdingWindows})`,
      )
      return
    }
    app.quit()
  })

  app.on('before-quit', event => {
    globalShortcut.unregisterAll()
    isQuitting = true
    deviceBridge?.stop()
    if (tray) {
      tray.destroy()
      tray = null
    }
    if (currentMode !== 'local' || localBackendStopped || !localBackend.ok) return
    event.preventDefault()
    void stopLocalBackend().finally(() => app.quit())
  })
}

module.exports = { DEVICE_TOKEN_ARG_PREFIX }
