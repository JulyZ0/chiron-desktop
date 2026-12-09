const fs = require('node:fs')
const net = require('node:net')
const path = require('node:path')
const crypto = require('node:crypto')
const childProcess = require('node:child_process')
const { spawn } = childProcess
const DEFAULTS = require('./defaults.cjs')
const { probeRuntime } = require('./runtime-probe.cjs')

const COMPONENT_NAMES = DEFAULTS.COMPONENT_NAMES

const CORE_HEALTH_TIMEOUT_MS = DEFAULTS.CORE_HEALTH_TIMEOUT_MS
const CORE_READY_TIMEOUT_MS = DEFAULTS.CORE_READY_TIMEOUT_MS
const CORE_HEALTH_INTERVAL_MS = DEFAULTS.CORE_HEALTH_INTERVAL_MS
const CORE_STOP_TIMEOUT_MS = DEFAULTS.CORE_STOP_TIMEOUT_MS
const CORE_KILL_TIMEOUT_MS = DEFAULTS.CORE_KILL_TIMEOUT_MS
const CORE_STDERR_TAIL_BYTES = DEFAULTS.CORE_STDERR_TAIL_BYTES
const CORE_COMPONENTS_PATH = DEFAULTS.CORE_COMPONENTS_PATH
const CORE_LIST_TIMEOUT_MS = DEFAULTS.CORE_LIST_TIMEOUT_MS
const CORE_INSTALL_TIMEOUT_MS = DEFAULTS.CORE_INSTALL_TIMEOUT_MS
const CORE_ACTION_TIMEOUT_MS = DEFAULTS.CORE_ACTION_TIMEOUT_MS
const CORE_PORT_ATTEMPTS = DEFAULTS.CORE_PORT_ATTEMPTS

const CORE_ENV = Object.freeze({
  dataDir: 'CHIRON_DATA_DIR',
  port: 'CHIRON_PORT',
  deviceToken: 'CHIRON_DEVICE_TOKEN',
  inferenceProxy: 'CHIRON_INFERENCE_PROXY',
  python: 'CHIRON_PYTHON',
})

const CORE_ENV_ALIASES = Object.freeze({
  CHIRON_DATA_DIR: ['CHIRON_LOCAL_DATA_DIR'],
  CHIRON_PORT: ['CHIRON_LOCAL_PORT'],
  CHIRON_INFERENCE_PROXY: ['CHIRON_LOCAL_INFERENCE_PROXY'],
  CHIRON_DEVICE_TOKEN: [],
})

const state = {
  core: null,
  children: new Map(),
}

let injected = null

function runtime() {
  if (injected) return { spawn, spawnSync: childProcess.spawnSync, ...injected }
  const electron = require('electron')
  return { app: electron.app, spawn, spawnSync: childProcess.spawnSync }
}

function _setDeps(deps) {
  injected = deps || null
}

function _resetDeps() {
  injected = null
}

function _resetState() {
  state.core = null
  state.children.clear()
  runtimeProbeCache.clear()
}

function userDataDir() {
  const override = String(process.env.CHIRON_DESKTOP_USER_DATA || '').trim()
  if (override) return override
  const { app } = runtime()
  if (!app || typeof app.getPath !== 'function') {
    throw new Error('components.cjs 需要 Electron 的 app.getPath（纯 Node 环境请注入依赖）')
  }
  return app.getPath('userData')
}

function componentsRoot() {
  return path.join(userDataDir(), 'components')
}

function assertComponentName(name) {
  const target = String(name || '')
  if (!COMPONENT_NAMES.includes(target)) {
    throw new Error(`未知组件：${name}（可选：${COMPONENT_NAMES.join(' / ')}）`)
  }
  return target
}

function componentDir(name) {
  return path.join(componentsRoot(), assertComponentName(name))
}

async function readManifest(dir) {
  try {
    const raw = await fs.promises.readFile(path.join(dir, 'manifest.json'), 'utf8')
    const parsed = JSON.parse(raw)
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return null
    return parsed
  } catch {
    return null
  }
}

async function dirSize(dir) {
  let entries
  try {
    entries = await fs.promises.readdir(dir, { withFileTypes: true })
  } catch {
    return 0
  }
  let total = 0
  for (const entry of entries) {
    const full = path.join(dir, entry.name)
    try {
      if (entry.isDirectory()) total += await dirSize(full)
      else if (entry.isFile()) total += (await fs.promises.stat(full)).size
    } catch {
    }
  }
  return total
}

function repoRoot() {
  return path.resolve(__dirname, '..', '..')
}

function coreSourceDir(root = repoRoot()) {
  return path.join(root, 'desktop-local')
}

function packagedCoreDir() {
  if (!process.resourcesPath) return ''
  const candidate = path.join(process.resourcesPath, 'desktop-local')
  return fs.existsSync(path.join(candidate, 'app', 'launcher.py')) ? candidate : ''
}

function inspectLocalRuntime() {
  let userData
  try {
    userData = userDataDir()
  } catch {
    return { ready: false, reason: 'no-userdata', message: '无法确定本地数据目录' }
  }
  const sources = packagedCoreDir()
  if (!sources) {
    return { ready: true, reason: 'dev', message: '' }
  }
  const installer = require('./runtime-install.cjs')
  const rebinds = []
  const keep = (result) => {
    if (result && result.binding && result.binding.rebound) rebinds.push(result.binding)
    return result
  }
  const core = keep(
    installer.inspectRuntime({
      target: 'core',
      userDataPath: userData,
      sources,
      probe: probeBundledRuntime,
    }),
  )
  const knowledge = keep(inspectKnowledgeServiceRuntime({ userDataPath: userData }))
  if (!core.ready) return { ...core, rebinds, knowledge }
  return { ...keep(inspectEngineRuntime(userData)), rebinds, knowledge }
}

function packagedEngineDir() {
  if (!process.resourcesPath) return ''
  const candidate = path.join(process.resourcesPath, 'python-engine')
  return fs.existsSync(path.join(candidate, 'app', 'main.py')) ? candidate : ''
}

function devEngineDir() {
  const candidate = path.join(repoRoot(), 'python-engine')
  return fs.existsSync(path.join(candidate, 'app', 'main.py')) ? candidate : ''
}

function inspectEngineRuntime(userDataPath) {
  const sources = packagedEngineDir()
  if (!sources) return { ready: true, reason: 'dev', message: '' }
  let userData = String(userDataPath || '')
  if (!userData) {
    try {
      userData = userDataDir()
    } catch {
      return { ready: false, reason: 'no-userdata', message: '无法确定本地数据目录' }
    }
  }
  const installer = require('./runtime-install.cjs')
  return installer.inspectRuntime({
    target: 'engine',
    userDataPath: userData,
    sources,
    probe: probeBundledRuntime,
  })
}


function installedRuntimePython() {
  let base
  try {
    base = userDataDir()
  } catch {
    return ''
  }
  if (!base) return ''
  const venv = path.join(base, 'local', 'runtime', 'venv')
  const exe =
    process.platform === 'win32'
      ? path.join(venv, 'Scripts', 'python.exe')
      : path.join(venv, 'bin', 'python3')
  return fs.existsSync(exe) ? exe : ''
}

function coreBinaryPath() {
  const exeName = process.platform === 'win32' ? 'chiron-local.exe' : 'chiron-local'
  return path.join(componentsRoot(), 'core', exeName)
}

const runtimeProbeCache = new Map()

function probeBundledRuntime(pythonPath, cwd = '', label = '本地核心') {
  if (!pythonPath) return { ok: false, reason: 'missing', message: '未找到随包 Python 运行时' }
  const cacheKey = `${pythonPath}\u0000${cwd}`
  const cached = runtimeProbeCache.get(cacheKey)
  if (cached) return cached

  const probe = runtime().spawnSync
  if (typeof probe !== 'function') {
    return { ok: true, reason: 'unverified', message: '' }
  }

  const result = probeRuntime(probe, pythonPath, cwd)
  if (result.ok) {
    runtimeProbeCache.set(cacheKey, result)
    return result
  }

  return {
    ...result,
    message: `解释器 ${pythonPath} 无法导入${label}：${result.message || '未知原因'}`,
  }
}

function runtimeGuidance(probe) {
  const lines = [probe.message || '本地运行时不可用']
  if (probe.reason === 'sources-missing') {
    lines.push(
      '安装包内缺少本地核心源码（resources/desktop-local）。这是安装包不完整，请重新安装。',
      '开发者请确认打包前 desktop-local/ 存在且 electron-builder.yml 的 extraResources 覆盖了它。',
    )
  } else if (probe.reason === 'missing' || probe.reason === 'venv-missing') {
    lines.push(
      '本地 Python 环境尚未建好。首次启动会用随包解释器建环境并按依赖清单安装；',
      '若装不起来，多半是取依赖失败 —— 设好 CHIRON_PIP_INDEX_URL 指向可用镜像后重启会重试。',
      '开发者也可以设 CHIRON_PYTHON 指向一个已装好依赖的解释器，跳过自动安装。',
    )
  } else if (probe.reason === 'missing-dependency') {
    lines.push(
      '本地环境里缺少依赖包。重启应用会自动补齐（依赖声明变过时会重建环境）；',
      '网络不佳时可设置 `CHIRON_PIP_INDEX_URL` 指向可用镜像源后再重启。',
    )
  } else {
    lines.push(
      '可以在应用内点"重启本地后端"重试；仍失败请把日志（userData/logs/main.log）一起反馈。',
      '开发者可用 `CHIRON_PYTHON` 指定一个已装好依赖的解释器，跳过自动安装。',
    )
  }
  return lines.join('\n')
}

function resolveCoreLaunch(root = repoRoot()) {
  const exe = coreBinaryPath()
  if (fs.existsSync(exe)) return { command: exe, args: [], kind: 'binary', cwd: root }

  const packaged = packagedCoreDir()
  if (packaged) {
    const attempted = []
    const installed = installedRuntimePython()
    if (!installed) {
      attempted.push({
        python: 'userData/local/runtime/venv',
        probe: {
          ok: false,
          reason: 'venv-missing',
          message: '本地运行时尚未创建（正常情况下首次启动会按需下载组件并安装）',
        },
      })
    }
    for (const candidate of [installed, process.env[CORE_ENV.python]]) {
      const python = String(candidate || '').trim()
      if (!python) continue
      if (attempted.some(item => item.python === python)) continue
      const probe = probeBundledRuntime(python, packaged)
      attempted.push({ python, probe })
      if (!probe.ok) continue
      if (python !== installed) {
        process.stderr.write(
          `[chiron] 未用自建运行时，改用 ${python}（已确认能 import 随包 desktop-local）\n`,
        )
      }
      return { command: python, args: ['-m', 'app.launcher'], kind: 'packaged', cwd: packaged }
    }

    const detail = attempted.map(item => `  - ${item.python}：${item.probe.message}`).join('\n')
    const guidance = runtimeGuidance((attempted[0] && attempted[0].probe) || {})
    const error = new Error(
      `本地运行时不可用（已尝试 ${attempted.length} 个解释器）：\n${detail}\n\n${guidance}`,
    )
    error.retryable = false
    error.guidance = guidance
    error.runtimeAttempts = attempted
    throw error
  }

  const script = path.join(root, 'desktop-local', 'app', 'launcher.py')
  if (fs.existsSync(script)) {
    return {
      command: process.env[CORE_ENV.python] || 'python',
      args: ['-m', 'app.launcher'],
      kind: 'dev',
      cwd: coreSourceDir(root),
    }
  }
  throw new Error(
    `未找到本地引导器：请安装 ${exe}，或保留 desktop-local/app/launcher.py 以开发态启动`,
  )
}

let installInFlight = null

async function installRuntimeIfPossible(root, options = {}) {
  const sources = packagedCoreDir()
  if (!sources) return false
  const installer = require('./runtime-install.cjs')

  let userData
  try {
    userData = userDataDir()
  } catch {
    return false
  }

  if (installInFlight) {
    await installInFlight
    return true
  }

  installInFlight = installer.ensureRuntime({
    userDataPath: userData,
    sources,
    probe: probeBundledRuntime,
    onStage: typeof options.onRuntimeStage === 'function' ? options.onRuntimeStage : undefined,
    onLine: typeof options.onRuntimeLine === 'function' ? options.onRuntimeLine : undefined,
    force: options.reinstallRuntime === true,
    indexUrl: options.indexUrl,
    signal: options.signal,
    idleTimeout: options.idleTimeout,
    fetch: runtime().fetch,
  })

  try {
    await installInFlight
  } catch (err) {
    const error = new Error(
      `本地运行时自动安装失败：${err && err.message ? err.message : err}\n\n` +
        '这是首次启动必须完成的一步，没有它本地功能无法使用。\n' +
        '常见原因：\n' +
        '  - 网络不通或过慢：在安装窗口点「改用国内镜像重试」，或设 CHIRON_PIP_INDEX_URL 后重启；\n' +
        '  - 磁盘空间不足（运行时约 400MB）：清理后重启应用会自动重试；\n' +
        '  - 安全软件拦截了 uv：请放行后重启。',
    )
    error.reason = err?.reason === 'network-stalled' ? 'install-network-stalled' : 'runtime-unavailable'
    error.retryable = false
    error.installFailed = true
    throw error
  } finally {
    installInFlight = null
  }

  runtimeProbeCache.clear()
  return true
}

async function prepareCoreLaunch(options = {}) {
  const root = options.repoRoot || repoRoot()
  let firstError
  try {
    return resolveCoreLaunch(root)
  } catch (err) {
    firstError = err
  }
  if (!(await installRuntimeIfPossible(root, options))) throw firstError
  return resolveCoreLaunch(root)
}

let engineInstallInFlight = null

async function ensureEngineRuntime(options = {}) {
  const sources = packagedEngineDir()
  if (!sources) return { ok: true, reason: 'dev', venvPython: '', installed: false }

  let userData = String(options.userDataPath || '')
  if (!userData) {
    try {
      userData = userDataDir()
    } catch {
      throw new Error('无法确定本地数据目录，python-engine 的依赖无处可装')
    }
  }

  const installer = require('./runtime-install.cjs')
  const inspect = () =>
    installer.inspectRuntime({
      target: 'engine',
      userDataPath: userData,
      sources,
      probe: probeBundledRuntime,
    })

  const current = inspect()
  if (current.ready) return { ok: true, reason: 'ok', venvPython: current.venvPython, installed: false }

  if (engineInstallInFlight) {
    await engineInstallInFlight
    const after = inspect()
    return {
      ok: after.ready,
      reason: after.ready ? 'reused-install' : 'reused-install-failed',
      venvPython: after.venvPython,
      installed: true,
      message: after.message,
    }
  }

  engineInstallInFlight = installer.ensureRuntime({
    target: 'engine',
    userDataPath: userData,
    sources,
    probe: probeBundledRuntime,
    onStage: typeof options.onRuntimeStage === 'function' ? options.onRuntimeStage : undefined,
    onLine: typeof options.onRuntimeLine === 'function' ? options.onRuntimeLine : undefined,
    force: options.reinstallEngine === true,
    indexUrl: options.indexUrl,
    signal: options.signal,
    idleTimeout: options.idleTimeout,
  })

  try {
    const result = await engineInstallInFlight
    runtimeProbeCache.clear()
    return { ok: true, reason: 'installed', venvPython: result.venvPython, installed: true }
  } catch (err) {
    const message = err && err.message ? err.message : String(err)
    const error = new Error(
      `AI 引擎的依赖没能装好：${message}\n\n` +
        '本地模式的聊天、知识库、记忆与图谱都由 python-engine 实现，没有它这些功能都不可用。\n' +
        '常见原因：\n' +
        '  - 网络不通或过慢：可设 CHIRON_PIP_INDEX_URL 指向可用的镜像源后重启；\n' +
        '  - 磁盘空间不足（引擎环境约需 1GB）：清理后重启应用会自动重试；\n' +
        '  - 安全软件拦截了 uv：请放行后重启。',
    )
    error.reason = 'engine-deps-install-failed'
    throw error
  } finally {
    engineInstallInFlight = null
  }
}

let knowledgeInstallInFlight = null

async function ensureKnowledgeServiceRuntime(options = {}) {
  const sources = packagedKnowledgeServiceDir()
  if (!sources) return { ok: true, reason: 'dev', venvPython: '', installed: false }

  let userData = String(options.userDataPath || '')
  if (!userData) {
    try {
      userData = userDataDir()
    } catch {
      return { ok: false, reason: 'no-userdata', message: '无法确定本地数据目录' }
    }
  }

  const installer = require('./runtime-install.cjs')
  const inspect = () =>
    installer.inspectRuntime({
      target: 'pageindex',
      userDataPath: userData,
      sources,
      probe: probeBundledRuntime,
    })

  const current = inspect()
  if (current.ready) {
    return { ok: true, reason: 'ok', venvPython: current.venvPython, installed: false }
  }

  if (knowledgeInstallInFlight) {
    await knowledgeInstallInFlight
    const after = inspect()
    return {
      ok: after.ready,
      reason: after.ready ? 'reused-install' : 'reused-install-failed',
      venvPython: after.venvPython,
      installed: true,
      message: after.message,
    }
  }

  knowledgeInstallInFlight = installer.ensureRuntime({
    target: 'pageindex',
    userDataPath: userData,
    sources,
    probe: probeBundledRuntime,
    onStage: typeof options.onRuntimeStage === 'function' ? options.onRuntimeStage : undefined,
    onLine: typeof options.onRuntimeLine === 'function' ? options.onRuntimeLine : undefined,
    force: options.reinstallKnowledge === true,
    indexUrl: options.indexUrl,
    signal: options.signal,
    idleTimeout: options.idleTimeout,
  })

  try {
    const result = await knowledgeInstallInFlight
    runtimeProbeCache.clear()
    return { ok: true, reason: 'installed', venvPython: result.venvPython, installed: true }
  } catch (err) {
    const message = err && err.message ? err.message : String(err)
    return {
      ok: false,
      reason: 'knowledge-deps-install-failed',
      message:
        `知识库索引服务的依赖没能装好：${message}\n\n` +
        '没装好时，知识库仍可创建与上传文档，但"建立索引"和"检索"不可用。\n' +
        '常见原因：网络不通或过慢（可设 CHIRON_PIP_INDEX_URL 指向镜像源后重启）、' +
        '磁盘空间不足（该环境约需 400MB）、安全软件拦截了 uv。',
    }
  } finally {
    knowledgeInstallInFlight = null
  }
}

function inspectKnowledgeServiceRuntime(options = {}) {
  const sources = packagedKnowledgeServiceDir()
  if (!sources) return { ready: true, reason: 'dev', message: '' }
  let userData = String(options.userDataPath || '')
  if (!userData) {
    try {
      userData = userDataDir()
    } catch {
      return { ready: false, reason: 'no-userdata', message: '无法确定本地数据目录' }
    }
  }
  const installer = require('./runtime-install.cjs')
  return installer.inspectRuntime({
    target: 'pageindex',
    userDataPath: userData,
    sources,
    probe: probeBundledRuntime,
  })
}

function resolveEngineLaunch(options = {}) {
  const explicit = String(process.env.CHIRON_PYTHON || '').trim()

  const packaged = packagedEngineDir()
  if (packaged) {
    let userData = String(options.userDataPath || '')
    if (!userData) {
      try {
        userData = userDataDir()
      } catch {
        return null
      }
    }
    const installer = require('./runtime-install.cjs')
    const venv = installer.venvPython(userData, 'engine')
    const command = explicit || (fs.existsSync(venv) ? venv : '')
    if (!command) return null
    return { command, args: ['-m', 'app.main'], cwd: packaged, kind: 'packaged' }
  }

  const dev = devEngineDir()
  if (!dev) return null
  return { command: explicit || 'python', args: ['-m', 'app.main'], cwd: dev, kind: 'dev' }
}

function devKnowledgeServiceDir() {
  const candidate = path.join(repoRoot(), 'pageindex-service')
  return fs.existsSync(path.join(candidate, 'app', 'search_api.py')) ? candidate : ''
}

function packagedKnowledgeServiceDir() {
  if (!process.resourcesPath) return ''
  const candidate = path.join(process.resourcesPath, 'pageindex-service')
  return fs.existsSync(path.join(candidate, 'app', 'search_api.py')) ? candidate : ''
}

function resolveKnowledgeServiceLaunch(options = {}) {
  const explicit = String(process.env.CHIRON_PAGEINDEX_PYTHON || '').trim()
  const devPython = String(process.env.CHIRON_PYTHON || '').trim()
  const args = ['-m', 'uvicorn', 'app.search_api:app', '--host', '127.0.0.1']

  const packaged = packagedKnowledgeServiceDir()
  if (packaged) {
    let userData = String(options.userDataPath || '')
    if (!userData) {
      try {
        userData = userDataDir()
      } catch {
        return null
      }
    }
    const installer = require('./runtime-install.cjs')
    const venv = installer.venvPython(userData, 'pageindex')
    const command = explicit || (fs.existsSync(venv) ? venv : '')
    if (!command) return null
    return { command, args, cwd: packaged, kind: 'packaged' }
  }

  const dev = devKnowledgeServiceDir()
  if (!dev) return null
  return { command: explicit || devPython || 'python', args, cwd: dev, kind: 'dev' }
}

function buildCoreEnv(options = {}) {
  const env = { ...process.env, ...(options.env || {}) }
  const set = (name, value) => {
    if (value === undefined || value === null || value === '') return
    env[name] = String(value)
    for (const alias of CORE_ENV_ALIASES[name] || []) env[alias] = String(value)
  }
  set(CORE_ENV.dataDir, options.dataDir)
  set(CORE_ENV.port, options.port)
  set(CORE_ENV.deviceToken, options.token)
  set(CORE_ENV.inferenceProxy, options.inferenceProxyUrl)
  if (!env.CHIRON_LOCAL_AUTH_ENABLED) {
    env.CHIRON_LOCAL_AUTH_ENABLED = options.authEnabled === false ? '0' : '1'
  }
  return env
}

function coreCliArgs(options = {}) {
  const args = []
  if (options.dataDir) args.push('--data-dir', String(options.dataDir))
  if (options.port !== undefined && options.port !== null) args.push('--port', String(options.port))
  if (options.inferenceProxyUrl) args.push('--inference-proxy', String(options.inferenceProxyUrl))
  return args
}

function createLineReader(onLine) {
  let buffer = ''
  return chunk => {
    buffer += chunk
    let index = buffer.indexOf('\n')
    while (index >= 0) {
      const line = buffer.slice(0, index).replace(/\r$/, '')
      buffer = buffer.slice(index + 1)
      if (line.trim()) onLine(line)
      index = buffer.indexOf('\n')
    }
    if (buffer.length > 64 * 1024) buffer = buffer.slice(-4096)
  }
}

function tailOf(text, max) {
  const value = String(text || '')
  return value.length <= max ? value : value.slice(-max)
}

function redactSecrets(text) {
  return String(text || '')
    .replace(/(\b[a-z][a-z0-9+.-]*:\/\/[^/\s:@]+):([^/\s@]+)@/gi, '$1:***@')
    .replace(/(password|passwd|token|secret|api[_-]?key)\s*[=:]\s*["']?[^\s"',;]+/gi, '$1=***')
}


function pickFreePort() {
  return new Promise((resolve, reject) => {
    const server = net.createServer()
    server.unref()
    server.once('error', reject)
    server.listen(0, '127.0.0.1', () => {
      const { port } = server.address()
      server.close(() => resolve(port))
    })
  })
}

function isPortAvailable(port) {
  return new Promise((resolve) => {
    const candidate = Number(port)
    if (!Number.isInteger(candidate) || candidate <= 0 || candidate > 65535) {
      resolve(false)
      return
    }
    const server = net.createServer()
    server.unref()
    server.once('error', () => resolve(false))
    server.listen(candidate, '127.0.0.1', () => {
      server.close(() => resolve(true))
    })
  })
}

function isPortListening(port, timeoutMs = 500) {
  return new Promise((resolve) => {
    const candidate = Number(port)
    if (!Number.isInteger(candidate) || candidate <= 0 || candidate > 65535) {
      resolve(false)
      return
    }
    let settled = false
    const finish = (value) => {
      if (settled) return
      settled = true
      socket.destroy()
      resolve(value)
    }
    const socket = net.connect({ host: '127.0.0.1', port: candidate })
    socket.unref()
    socket.setTimeout(Math.max(50, Number(timeoutMs) || 500), () => finish(false))
    socket.once('connect', () => finish(true))
    socket.once('error', () => finish(false))
  })
}

function sleep(ms) {
  return new Promise(resolve => setTimeout(resolve, ms))
}

function killProcessTree(child, pid) {
  const injectedKill = injected && typeof injected.killTree === 'function' ? injected.killTree : null
  if (injectedKill) return injectedKill(child, pid) !== false
  if (process.platform !== 'win32') return false
  if (!child || typeof child.spawnfile !== 'string' || !child.spawnfile) return false
  const target = Number.isInteger(pid) && pid > 0 ? pid : child.pid
  if (!Number.isInteger(target) || target <= 0) return false
  try {
    const result = childProcess.spawnSync('taskkill', ['/PID', String(target), '/T', '/F'], {
      windowsHide: true,
      timeout: CORE_KILL_TIMEOUT_MS,
    })
    return Boolean(result) && result.status === 0
  } catch {
    return false
  }
}

function httpFetch() {
  const injected = runtime()
  return injected.fetch || fetch
}

module.exports = {
  COMPONENT_NAMES,
  CORE_HEALTH_TIMEOUT_MS,
  CORE_ENV,
  CORE_ENV_ALIASES,
  DEFAULTS,
  CORE_PORT_ATTEMPTS,
  isPortConflict: DEFAULTS.isPortConflict,
  killProcessTree,
  pickFreePort,
  isPortAvailable,
  isPortListening,
  componentsRoot,
  componentDir,
  coreBinaryPath,
  coreSourceDir,
  resolveCoreLaunch,
  prepareCoreLaunch,
  buildCoreEnv,
  coreCliArgs,
  redactSecrets,
  probeBundledRuntime,
  inspectLocalRuntime,
  inspectEngineRuntime,
  ensureEngineRuntime,
  resolveEngineLaunch,
  resolveKnowledgeServiceLaunch,
  inspectKnowledgeServiceRuntime,
  ensureKnowledgeServiceRuntime,
  packagedKnowledgeServiceDir,
  packagedEngineDir,
  _setDeps,
  _resetDeps,
  _resetState,
}
