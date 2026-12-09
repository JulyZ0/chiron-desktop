'use strict'

const childProcess = require('node:child_process')
const crypto = require('node:crypto')
const fs = require('node:fs')
const net = require('node:net')
const path = require('node:path')
const components = require('./components.cjs')
const runtimeState = require('./runtime-state.cjs')
const engineEnvSettings = require('./engine-env.cjs')
const { createSupervisor } = require('./supervisor.cjs')
const DEFAULTS = components.DEFAULTS

const LOCAL_DATA_SUBDIRS = {
  SKILL_STORE_PATH: 'skills',
  MEDIA_STORE_PATH: 'media',
  KNOWLEDGE_LOCAL_PATH: 'knowledge',
  KNOWLEDGE_SELFHOSTED_ROOT: 'knowledge_index',
  PLUGIN_DATA_DIR: 'plugins',
  SANDBOX_ROOT: 'sandbox',
  SPEECH_LOCAL_MODEL_DIR: 'models',
  LOG_DIR: 'logs',
}

function localDataPaths(dataDir) {
  const root = String(dataDir || '').trim()
  if (!root) return {}
  const paths = {}
  for (const [name, sub] of Object.entries(LOCAL_DATA_SUBDIRS)) {
    paths[name] = path.join(root, sub)
  }
  return paths
}

const AUDIT_DIR_ENV = 'LOG_DIR'

function resolveResourcesDir(options = {}) {
  return String(options.resourcesDir || process.resourcesPath || '').trim()
}

function resolveWebRoot(options = {}) {
  const resourcesDir = resolveResourcesDir(options)
  const candidates = []
  if (resourcesDir) candidates.push(path.join(resourcesDir, 'web'))
  if (options.devDist) candidates.push(String(options.devDist))
  for (const candidate of candidates) {
    try {
      if (fs.existsSync(path.join(candidate, 'index.html'))) return candidate
    } catch {
    }
  }
  return ''
}

const LAUNCHER_READY_EVENT = 'launcher-ready'
const LAUNCHER_ERROR_EVENT = 'launcher-error'

const LAUNCHER_TIMEOUT_MS = 180_000

const GATEWAY_TIMEOUT_MS = 90_000

const GATEWAY_HEALTH_PATH = '/health'
const GATEWAY_READY_PATH = '/ready'

const GATEWAY_SCHEMA_PATH = '/healthz'

const APP_SECRET_MIN_LENGTH = 32

const SECRET_DOMAIN_JWT = 'chiron-jwt'
const SECRET_DOMAIN_INTERNAL = 'chiron-internal'

function deriveSubsecret(appSecret, domain) {
  return crypto.createHmac('sha256', String(appSecret)).update(String(domain), 'utf8').digest('base64url')
}

function isValidPort(value) {
  const port = Number(value)
  return Number.isInteger(port) && port > 0 && port <= 65535
}

function applyLocalModeSecrets(env, appSecret) {
  env.JWT_SECRET = deriveSubsecret(appSecret, SECRET_DOMAIN_JWT)
  env.INTERNAL_TOKEN = deriveSubsecret(appSecret, SECRET_DOMAIN_INTERNAL)
}

const LOCAL_BOOTSTRAP_ENV = 'LOCAL_BOOTSTRAP'

const DISABLE_REGISTRATION_ENV = 'DISABLE_REGISTRATION'

const ENGINE_HEALTH_PATH = '/healthz'

const ENGINE_TIMEOUT_MS = 120_000
const IDLE_EXIT_CODE = 75

const KNOWLEDGE_SERVICE_HEALTH_PATH = '/healthz'
const KNOWLEDGE_SERVICE_TIMEOUT_MS = 120_000

const KNOWLEDGE_SERVICE_IDENTITY = 'pageindex-search'
const KNOWLEDGE_SERVICE_SCHEMA = '1'
const KNOWLEDGE_SERVICE_PROBE_TIMEOUT_MS = 1500

const PORT_ATTEMPTS = DEFAULTS.CORE_PORT_ATTEMPTS

let injected = null

let logSink = null

function log(msg) {
  if (typeof logSink === 'function') logSink(`[local-stack] ${msg}`)
}

function _setLog(fn) {
  logSink = typeof fn === 'function' ? fn : null
}

const state = {
  launcher: null,
  engine: null,
  extraEngines: [],
  stopping: false,
  knowledge: null,
  xerj: null,
  gateway: null,
  attached: null,
  supervisor: null,
  restartCtx: null,
}

function runtime() {
  if (injected) return { spawn: childProcess.spawn, ...injected }
  return { spawn: childProcess.spawn }
}

function _setDeps(deps = {}) {
  injected = deps
}

function _resetDeps() {
  injected = null
}

function _resetState() {
  if (state.supervisor && typeof state.supervisor.stop === 'function') {
    try {
      state.supervisor.stop()
    } catch {
    }
  }
  state.launcher = null
  state.engine = null
  state.extraEngines = []
  state.stopping = false
  state.engineFailure = null
  state.knowledge = null
  state.gateway = null
  state.attached = null
  state.ownedDataDir = ''
  state.supervisor = null
  state.restartCtx = null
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

function parseLauncherLine(line) {
  const text = String(line || '').trim()
  if (!text.startsWith('{')) return null
  let parsed
  try {
    parsed = JSON.parse(text)
  } catch {
    return null
  }
  if (!parsed || typeof parsed !== 'object') return null

  if (parsed.event === LAUNCHER_ERROR_EVENT) {
    return { event: LAUNCHER_ERROR_EVENT, error: String(parsed.error || '未知错误') }
  }
  if (parsed.event !== LAUNCHER_READY_EVENT) return null

  const pgDsn = typeof parsed.pg_dsn === 'string' ? parsed.pg_dsn.trim() : ''
  const redisAddr = typeof parsed.redis_addr === 'string' ? parsed.redis_addr.trim() : ''
  return {
    event: LAUNCHER_READY_EVENT,
    pgDsn,
    redisAddr,
    dataDir: typeof parsed.data_dir === 'string' ? parsed.data_dir : '',
    pgBackend: typeof parsed.pg_backend === 'string' ? parsed.pg_backend : '',
    pgPort: Number(parsed.pg_port) || 0,
    redisBackend: typeof parsed.redis_backend === 'string' ? parsed.redis_backend : '',
    redisPort: Number(parsed.redis_port) || 0,
    migration: parsed.migration && typeof parsed.migration === 'object' ? parsed.migration : null,
    startupMs: Number(parsed.startup_ms) || 0,
  }
}

function buildGatewayEnv(info, options = {}) {
  if (!info || typeof info !== 'object') throw new Error('缺少引导器连接信息，无法启动网关')
  const pgDsn = String(info.pgDsn || '').trim()
  if (!pgDsn) {
    throw new Error('引导器未提供 PostgreSQL DSN，网关无法启动')
  }

  const appSecret = String(options.appSecret || '').trim()
  if (appSecret.length < APP_SECRET_MIN_LENGTH) {
    throw new Error(
      `APP_SECRET 至少需要 ${APP_SECRET_MIN_LENGTH} 个字符（网关会拒绝启动），当前 ${appSecret.length} 个`,
    )
  }

  const port = Number(options.port)
  if (!Number.isInteger(port) || port <= 0 || port > 65535) {
    throw new Error(`网关端口非法：${options.port}`)
  }

  const env = { ...process.env, ...(options.env || {}) }
  env.POSTGRES_DSN = pgDsn
  env.PORT = String(port)
  env.APP_SECRET = appSecret
  if ((options.env || {}).BIND_HOST === undefined) {
    env.BIND_HOST = '127.0.0.1'
  }
  applyLocalModeSecrets(env, appSecret)

  const gatewayDataDir = String(options.dataDir || '').trim()

  const instanceId = String(options.instanceId || '').trim()
  if (instanceId) {
    env.CHIRON_INSTANCE_ID = instanceId
    env.CHIRON_INSTANCE_PROTOCOL = String(options.instanceProtocol || 1)
    const dataDirKey = String(options.dataDirKey || '').trim()
    if (dataDirKey) env.CHIRON_DATA_DIR_KEY = dataDirKey
  }

  const dataPaths = localDataPaths(gatewayDataDir)
  if (dataPaths.PLUGIN_DATA_DIR) {
    env.CHIRON_DATA_DIR = gatewayDataDir
    env.STORAGE_ROOT = gatewayDataDir
    env.PLUGIN_DATA_DIR = dataPaths.PLUGIN_DATA_DIR
  }

  const redisAddr = String(info.redisAddr || '').trim()
  if (redisAddr) env.REDIS_ADDR = redisAddr

  const engineAddr = String(options.pythonEngineAddress || '').trim()
  if (engineAddr) env.PYTHON_ENGINE_ADDRESS = engineAddr

  if ((options.env || {}).AGENT_SUBMIT_TIMEOUT === undefined) {
    env.AGENT_SUBMIT_TIMEOUT = '15m'
  }
  if ((options.env || {}).AGENT_GOAL_TIMEOUT === undefined) {
    env.AGENT_GOAL_TIMEOUT = '72h'
  }

  const resourcesDir = resolveResourcesDir(options)
  const migrationsVersions = resourcesDir
    ? path.join(resourcesDir, 'migrations', 'versions')
    : ''
  if (resourcesDir && fs.existsSync(migrationsVersions)) {
    if (!env.CHIRON_RESOURCES_DIR) env.CHIRON_RESOURCES_DIR = resourcesDir
    if (!env.MIGRATIONS_DIR) env.MIGRATIONS_DIR = migrationsVersions
  }

  const webRoot =
    String(options.webRoot || '').trim() || resolveWebRoot(options)
  if (webRoot) env.CHIRON_WEB_ROOT = webRoot

  if (!env[LOCAL_BOOTSTRAP_ENV]) env[LOCAL_BOOTSTRAP_ENV] = '1'

  env[DISABLE_REGISTRATION_ENV] = '1'

  return env
}

function startLauncher(options = {}) {
  const { spawn: spawnImpl } = runtime()
  const launcher = options.launcher
  if (!launcher || !launcher.command) throw new Error('缺少引导器启动信息（command）')

  const args = ['-m', 'app.launcher']
  if (options.dataDir) args.push('--data-dir', String(options.dataDir))

  let child
  try {
    child = spawnImpl(launcher.command, args, {
      stdio: ['pipe', 'pipe', 'pipe'],
      cwd: launcher.cwd || process.cwd(),
      windowsHide: true,
      env: {
        ...process.env,
        PYTHONUTF8: '1',
        PYTHONIOENCODING: 'utf-8',
        ...(options.env || {}),
      },
    })
  } catch (err) {
    throw new Error(`引导器启动失败：${(err && err.message) || 'spawn 出错'}`)
  }

  const record = {
    child,
    dataDir: options.dataDir || '',
    info: null,
    stderrTail: '',
    exited: false,
    exitCode: null,
    startedAt: new Date().toISOString(),
  }
  state.launcher = record

  return new Promise((resolve, reject) => {
    let settled = false

    const finish = (error, value) => {
      if (settled) return
      settled = true
      clearTimeout(timer)
      if (error) reject(error)
      else resolve(value)
    }

    const timer = setTimeout(() => {
      finish(
        makeLauncherError(
          `引导器在 ${Math.round(LAUNCHER_TIMEOUT_MS / 1000)}s 内没有就绪`,
          record,
        ),
      )
    }, options.timeoutMs || LAUNCHER_TIMEOUT_MS)
    if (typeof timer.unref === 'function') timer.unref()

    if (child.stdout) {
      const feed = createLineReader(line => {
        const parsed = parseLauncherLine(line)
        if (!parsed) return
        if (parsed.event === LAUNCHER_ERROR_EVENT) {
          const err = makeLauncherError(`引导器内部错误：${parsed.error}`, record)
          if (parsed.code) err.reason = String(parsed.code)
          if (parsed.log) err.logPath = String(parsed.log)
          finish(err)
          return
        }
        record.info = parsed
        finish(null, { child, info: parsed, stderrTail: record.stderrTail })
      })
      child.stdout.on('data', chunk => feed(chunk.toString('utf8')))
    }

    if (child.stderr) {
      child.stderr.on('data', chunk => {
        record.stderrTail = tailOf(`${record.stderrTail}${chunk.toString('utf8')}`, 8192)
      })
    }

    child.once('error', err => {
      record.exited = true
      finish(makeLauncherError(`引导器进程错误：${(err && err.message) || err}`, record))
    })

    child.once('exit', code => {
      record.exited = true
      record.exitCode = code
      finish(makeLauncherError(`引导器未就绪即退出（退出码 ${code}）`, record))
    })
  })
}

function tailOf(text, max) {
  const value = String(text || '')
  return value.length <= max ? value : value.slice(-max)
}

function withStderr(stderrTail, title = '输出') {
  const tail = String(stderrTail || '').trim()
  return tail ? `\n\n${title}（尾部）：\n${tail}` : ''
}

function makeLauncherError(message, record) {
  const err = new Error(`${message}${describeRecord(record)}`)
  err.stderrTail = record ? record.stderrTail : ''
  return err
}

function describeRecord(record) {
  const tail = record && record.stderrTail ? String(record.stderrTail).trim() : ''
  return tail ? `\n\n引导器输出（尾部）：\n${tail}` : ''
}

const LAUNCHER_EXIT_GRACE_MS = 20000

async function stopLauncher(graceMs = LAUNCHER_EXIT_GRACE_MS) {
  const record = state.launcher
  if (!record) return false
  state.launcher = null
  if (!record.child || record.exited) return true

  const child = record.child
  try {
    if (child.stdin && !child.stdin.destroyed) child.stdin.end()
  } catch {
  }

  if (await waitExit(child, graceMs)) return true

  try {
    components.killProcessTree(child)
  } catch {
    try {
      child.kill('SIGKILL')
    } catch {
    }
  }
  await waitExit(child, 5000)
  return false
}

function waitExit(child, timeoutMs) {
  if (!child || child.exitCode !== null || child.signalCode) return Promise.resolve(true)
  return new Promise(resolve => {
    let done = false
    const finish = value => {
      if (done) return
      done = true
      clearTimeout(timer)
      resolve(value)
    }
    const timer = setTimeout(() => finish(false), timeoutMs)
    child.once('exit', () => finish(true))
  })
}

async function startGateway(info, options = {}) {
  const exe = options.exe
  if (!exe) throw new Error('未找到 Go 网关可执行文件')

  const attempts = options.retryPortConflict === false ? 1 : PORT_ATTEMPTS
  const tried = []

  for (let index = 0; index < attempts; index += 1) {
    const port = index === 0 ? Number(options.port) : await components.pickFreePort()
    try {
      return await spawnGatewayOnce(info, { ...options, port })
    } catch (err) {
      const text = `${(err && err.stderrTail) || ''}\n${(err && err.message) || ''}`
      const portConflict = DEFAULTS.isPortConflict(text)
      await stopGateway()
      tried.push({
        attempt: index + 1,
        port,
        portConflict,
        message: (err && err.message) || String(err),
      })
      if (!portConflict) break
    }
  }

  const last = tried[tried.length - 1]
  const err = new Error(last ? last.message : '网关启动失败')
  err.attempts = tried
  err.portConflict = Boolean(last && last.portConflict)
  throw err
}

function dataDirKeyOf(dataDir) {
  const text = String(dataDir || '').trim()
  if (!text) return ''
  const normalized = text.replace(/\\/g, '/').toLowerCase()
  return require('node:crypto').createHash('sha256').update(normalized).digest('hex').slice(0, 16)
}

async function spawnGatewayOnce(info, options = {}) {
  const { spawn: spawnImpl } = runtime()
  const port = Number(options.port)
  const env = buildGatewayEnv(info, { ...options, port })

  const child = spawnImpl(options.exe, [], {
    stdio: ['ignore', 'pipe', 'pipe'],
    cwd: options.cwd || process.cwd(),
    windowsHide: true,
    env,
  })

  const record = {
    child,
    port,
    baseUrl: `http://${DEFAULTS.DEFAULT_HOST}:${port}`,
    stderrTail: '',
    stdoutTail: '',
    exited: false,
    exitCode: null,
    startedAt: new Date().toISOString(),
  }
  state.gateway = record

  if (child.stdout) {
    child.stdout.on('data', chunk => {
      record.stdoutTail = tailOf(`${record.stdoutTail}${chunk.toString('utf8')}`, 8192)
    })
  }
  if (child.stderr) {
    child.stderr.on('data', chunk => {
      record.stderrTail = tailOf(`${record.stderrTail}${chunk.toString('utf8')}`, 8192)
    })
  }
  child.once('error', err => {
    record.exited = true
    record.spawnError = (err && err.message) || String(err)
  })
  child.once('exit', code => {
    record.exited = true
    record.exitCode = code
  })

  const deadline = Date.now() + (options.timeoutMs || GATEWAY_TIMEOUT_MS)
  while (Date.now() < deadline) {
    if (record.exited) {
      throw gatewayError(`网关启动后立即退出（退出码 ${record.exitCode}）`, record)
    }
    const schemaMismatch = await probeSchemaMismatchInfo(record.baseUrl)
    if (schemaMismatch) {
      log(
        `网关 schema 漂移：expected=${schemaMismatch.expected} actual=${schemaMismatch.actual}` +
          `（由前端 /schema-mismatch 页展示修复命令）`,
      )
      return {
        child,
        record,
        baseUrl: record.baseUrl,
        port,
        ready: { postgres: 'unknown', redis: 'unknown', schemaMismatch: true },
        schemaMismatch,
        stderrTail: record.stderrTail,
      }
    }
    if (await probeHttp(record.baseUrl, GATEWAY_HEALTH_PATH)) {
      const ready = await probeReadyJson(record.baseUrl)
      if (ready.ok) {
        return { child, record, baseUrl: record.baseUrl, port, ready, stderrTail: record.stderrTail }
      }
    }
    await sleep(options.intervalMs || 500)
  }

  throw gatewayError(
    `网关在 ${Math.round((options.timeoutMs || GATEWAY_TIMEOUT_MS) / 1000)}s 内未就绪`,
    record,
  )
}

function gatewayError(message, record) {
  const err = new Error(`${message}${describeRecord(record)}`)
  err.stderrTail = record ? record.stderrTail : ''
  err.stdoutTail = record ? record.stdoutTail : ''
  return err
}

async function probeSchemaMismatchInfo(baseUrl) {
  try {
    const res = await fetch(`${baseUrl}${GATEWAY_SCHEMA_PATH}`, { method: 'GET' })
    if (!res.ok) return null
    const body = await res.json()
    if (!body || body.status !== 'schema_mismatch') return null
    return {
      expected: String(body.expected || ''),
      actual: String(body.actual || ''),
      reason: String(body.reason || ''),
      missing: Array.isArray(body.missing_tables) ? body.missing_tables.map(String) : [],
      fix: String(body.fix || 'run alembic upgrade head'),
    }
  } catch {
    return null
  }
}

async function probeHttp(baseUrl, pathname) {
  try {
    const res = await fetch(`${baseUrl}${pathname}`, { method: 'GET' })
    return res.ok
  } catch {
    return false
  }
}

async function probeReadyJson(baseUrl) {
  try {
    const res = await fetch(`${baseUrl}${GATEWAY_READY_PATH}`, { method: 'GET' })
    if (!res.ok) return { ok: false, status: res.status }
    const body = await res.json()
    const data = (body && body.data) || {}
    return {
      ok: data.postgres === 'up' && data.redis === 'up',
      postgres: data.postgres || '',
      redis: data.redis || '',
    }
  } catch (err) {
    return { ok: false, reason: (err && err.message) || String(err) }
  }
}

function sleep(ms) {
  return new Promise(resolve => setTimeout(resolve, ms))
}

function evaluateKnowledgeHealth(body) {
  if (!body || typeof body !== 'object' || Array.isArray(body)) {
    return { trusted: false, reason: 'not-pageindex', detail: '响应不是 JSON 对象' }
  }
  const service = String(body.service || '').trim()
  if (service !== KNOWLEDGE_SERVICE_IDENTITY) {
    return {
      trusted: false,
      reason: 'not-pageindex',
      detail: service ? `占用方自报服务名 ${service}` : '响应里没有服务身份字段',
    }
  }
  const engine = String(body.engine || '').trim()
  if (!engine || engine === 'pageindex==unknown') {
    return { trusted: false, reason: 'unknown-version', detail: '服务身份相符但没有可用版本' }
  }
  const rawSchema = body.schema
  if (rawSchema !== undefined && rawSchema !== null && rawSchema !== '') {
    if (String(rawSchema) !== KNOWLEDGE_SERVICE_SCHEMA) {
      return {
        trusted: false,
        reason: 'schema-mismatch',
        detail: `索引布局版本 ${rawSchema} ≠ ${KNOWLEDGE_SERVICE_SCHEMA}`,
      }
    }
  }
  return { trusted: true, service, engine, schema: rawSchema === undefined ? '' : String(rawSchema) }
}

async function probeKnowledgeEndpoint(port) {
  const candidate = Number(port)
  const baseUrl = `http://${DEFAULTS.DEFAULT_HOST}:${candidate}`
  if (!isValidPort(candidate)) return { state: 'free', port: candidate, baseUrl }
  if (!(await components.isPortListening(candidate))) {
    return { state: 'free', port: candidate, baseUrl }
  }

  let res = null
  try {
    const signal = typeof AbortSignal !== 'undefined' && typeof AbortSignal.timeout === 'function'
      ? AbortSignal.timeout(KNOWLEDGE_SERVICE_PROBE_TIMEOUT_MS)
      : undefined
    res = await fetch(`${baseUrl}${KNOWLEDGE_SERVICE_HEALTH_PATH}`, { method: 'GET', signal })
  } catch (err) {
    return {
      state: 'foreign',
      port: candidate,
      baseUrl,
      reason: 'not-http',
      detail: `端口已监听但 /healthz 无响应（${(err && err.message) || '连接失败'}）`,
    }
  }

  let body = null
  try {
    body = await res.json()
  } catch {
    body = null
  }
  const verdict = evaluateKnowledgeHealth(body)
  if (verdict.trusted) {
    return { state: 'trusted', port: candidate, baseUrl, ...verdict, health: body }
  }
  return {
    state: 'foreign',
    port: candidate,
    baseUrl,
    httpStatus: res && res.status,
    ...verdict,
  }
}

function knowledgePortOccupiedMessage(port, probe) {
  const detail = probe && probe.detail ? `（${probe.detail}）` : ''
  const foreign = !probe || probe.reason === 'not-pageindex' || probe.reason === 'not-http'
  const headline = foreign
    ? `知识库服务端口 ${port} 已被其它程序占用${detail}，它不是本应用的知识库索引服务`
    : `端口 ${port} 上的知识库服务无法复用${detail}（需要重启它才能与新版本协同）`
  return (
    `${headline}。为避免打断那个程序，没有终止它。请结束占用该端口的进程后点「重启」；` +
    `引擎仍指向 http://${DEFAULTS.DEFAULT_HOST}:${port}，换端口不会自动同步。`
  )
}

async function stopGateway() {
  const record = state.gateway
  if (!record) return false
  record.stopping = true
  state.gateway = null
  if (!record.child || record.exited) return true
  const child = record.child
  try {
    child.kill('SIGTERM')
  } catch {
  }
  if (await waitExit(child, 5000)) return true
  try {
    components.killProcessTree(child)
  } catch {
    try {
      child.kill('SIGKILL')
    } catch {
    }
  }
  await waitExit(child, 5000)
  return true
}

function buildEngineEnv(info, options = {}) {
  if (!info || typeof info !== 'object') throw new Error('缺少引导器连接信息，无法启动引擎')

  const pgDsn = String(info.pgDsn || '').trim()
  if (!pgDsn) throw new Error('引导器未提供 PostgreSQL DSN，引擎无法启动')

  const appSecret = String(options.appSecret || '').trim()
  if (appSecret.length < APP_SECRET_MIN_LENGTH) {
    throw new Error(
      `APP_SECRET 至少需要 ${APP_SECRET_MIN_LENGTH} 个字符（引擎会拒绝启动），当前 ${appSecret.length} 个`,
    )
  }

  const port = Number(options.port)
  if (!Number.isInteger(port) || port <= 0 || port > 65535) {
    throw new Error(`引擎端口非法：${options.port}`)
  }

  const engineToggles =
    options.engineToggles !== undefined
      ? options.engineToggles
      : engineEnvSettings.readEngineEnvSettings(options.dataDir)

  const env = {
    ...process.env,
    ...engineEnvSettings.togglesToEnv(engineToggles),
    ...(options.env || {}),
  }
  env.APP_SECRET = appSecret
  env.POSTGRES_DSN = pgDsn
  applyLocalModeSecrets(env, appSecret)
  env.HTTP_HOST = '127.0.0.1'
  env.HTTP_PORT = String(port)
  if ((options.env || {}).ENGINE_ADVERTISE_URL === undefined) {
    env.ENGINE_ADVERTISE_URL = String(options.advertiseUrl || `http://127.0.0.1:${port}`)
  }
  env.DEGRADED_MODE = 'true'

  if ((options.env || {}).SANDBOX_BACKEND === undefined) env.SANDBOX_BACKEND = 'local'

  if ((options.env || {}).SANDBOX_ISOLATION_ALLOW_DOWNGRADE === undefined) {
    env.SANDBOX_ISOLATION_ALLOW_DOWNGRADE = 'true'
  }

  if ((options.env || {}).PLAYWRIGHT_BROWSERS_PATH === undefined) {
    const resourcesPath = resolveResourcesDir(options)
    if (resourcesPath) {
      const bundledBrowsers = path.join(resourcesPath, 'playwright-browsers', resourcePlatformKey())
      if (fs.existsSync(bundledBrowsers)) env.PLAYWRIGHT_BROWSERS_PATH = bundledBrowsers
    }
  }

  const dataPaths = localDataPaths(options.dataDir)
  for (const name of [
    'SKILL_STORE_PATH',
    'MEDIA_STORE_PATH',
    'KNOWLEDGE_LOCAL_PATH',
    'PLUGIN_DATA_DIR',
    'SANDBOX_ROOT',
    'SPEECH_LOCAL_MODEL_DIR',
  ]) {
    if (dataPaths[name] && (options.env || {})[name] === undefined) env[name] = dataPaths[name]
  }

  const resourcesDir = resolveResourcesDir(options)
  if (resourcesDir && (options.env || {}).CHIRON_RESOURCES_DIR === undefined) {
    env.CHIRON_RESOURCES_DIR = resourcesDir
  }
  if (dataPaths[AUDIT_DIR_ENV] && (options.env || {})[AUDIT_DIR_ENV] === undefined) {
    env[AUDIT_DIR_ENV] = dataPaths[AUDIT_DIR_ENV]
  }
  if (resourcesDir && (options.env || {}).CHIRON_ZCODE_PLUGINS_PATH === undefined) {
    env.CHIRON_ZCODE_PLUGINS_PATH = path.join(resourcesDir, 'zcode-plugins')
  }

  const gatewayPort = Number(options.gatewayPort)
  if (isValidPort(gatewayPort)) {
    env.GATEWAY_INTERNAL_URL = `http://${DEFAULTS.DEFAULT_HOST}:${gatewayPort}`
  }

  const kbServicePort = Number(options.knowledgeServicePort)
  if (isValidPort(kbServicePort)) {
    env.KNOWLEDGE_SERVICE_URL = `http://${DEFAULTS.DEFAULT_HOST}:${kbServicePort}`
  }

  const redisAddr = String(info.redisAddr || '').trim()
  if (redisAddr) {
    env.REDIS_URL = redisAddr.includes('://') ? redisAddr : `redis://${redisAddr}`
  }

  return env
}

function buildKnowledgeServiceEnv(info, options = {}) {
  const env = { ...process.env, ...(options.env || {}) }

  const appSecret = String(options.appSecret || '').trim()
  if (appSecret) {
    env.APP_SECRET = appSecret
    applyLocalModeSecrets(env, appSecret)
  }

  const pgDsn = String((info && info.pgDsn) || '').trim()
  if (pgDsn) env.POSTGRES_DSN = pgDsn

  const redisAddr = String((info && info.redisAddr) || '').trim()
  if (redisAddr) {
    env.REDIS_URL = redisAddr.includes('://') ? redisAddr : `redis://${redisAddr}`
  }

  const port = Number(options.port)
  if (isValidPort(port)) env.PAGEINDEX_PORT = String(port)

  const gatewayPort = Number(options.gatewayPort)
  if (isValidPort(gatewayPort)) {
    env.GATEWAY_INTERNAL_URL = `http://${DEFAULTS.DEFAULT_HOST}:${gatewayPort}`
  }

  const dataPaths = localDataPaths(options.dataDir)
  for (const name of ['KNOWLEDGE_LOCAL_PATH', 'KNOWLEDGE_SELFHOSTED_ROOT']) {
    if (dataPaths[name] && (options.env || {})[name] === undefined) env[name] = dataPaths[name]
  }

  const kbSecrets = options.knowledgeSecrets && typeof options.knowledgeSecrets === 'object'
    ? options.knowledgeSecrets
    : null
  if (kbSecrets) {
    const kbModel = String(kbSecrets.model || '').trim()
    if (kbModel) {
      if (!env.KNOWLEDGE_SELFHOSTED_CHAT_MODEL) env.KNOWLEDGE_SELFHOSTED_CHAT_MODEL = kbModel
      if (!env.KNOWLEDGE_SELFHOSTED_INDEX_MODEL) env.KNOWLEDGE_SELFHOSTED_INDEX_MODEL = kbModel
    }
    const kbBaseUrl = String(kbSecrets.baseUrl || '').trim()
    if (kbBaseUrl && !env.KNOWLEDGE_SELFHOSTED_LLM_BASE_URL) {
      env.KNOWLEDGE_SELFHOSTED_LLM_BASE_URL = kbBaseUrl
    }
    const kbApiKey = String(kbSecrets.apiKey || '').trim()
    if (kbApiKey && !env.KNOWLEDGE_SELFHOSTED_LLM_API_KEY) {
      env.KNOWLEDGE_SELFHOSTED_LLM_API_KEY = kbApiKey
    }
  }

  const pickEnv = (...names) => {
    for (const name of names) {
      const value = String((options.env || {})[name] ?? process.env[name] ?? '').trim()
      if (value) return value
    }
    return ''
  }
  const chatModel = pickEnv('OPENAI_MODEL', 'LLM_MODEL')
  if (chatModel) {
    if (!env.KNOWLEDGE_SELFHOSTED_CHAT_MODEL) env.KNOWLEDGE_SELFHOSTED_CHAT_MODEL = chatModel
    if (!env.KNOWLEDGE_SELFHOSTED_INDEX_MODEL) env.KNOWLEDGE_SELFHOSTED_INDEX_MODEL = chatModel
  }
  const llmBaseUrl = pickEnv('LLM_BASE_URL', 'OPENAI_BASE_URL')
  if (llmBaseUrl && !env.KNOWLEDGE_SELFHOSTED_LLM_BASE_URL) {
    env.KNOWLEDGE_SELFHOSTED_LLM_BASE_URL = llmBaseUrl
  }
  const llmApiKey = pickEnv('LLM_API_KEY', 'OPENAI_API_KEY')
  if (llmApiKey && !env.KNOWLEDGE_SELFHOSTED_LLM_API_KEY) {
    env.KNOWLEDGE_SELFHOSTED_LLM_API_KEY = llmApiKey
  }
  return env
}

function spawnTracked(command, args, options = {}) {
  const { spawn: spawnImpl } = runtime()
  const child = spawnImpl(command, args, {
    stdio: ['ignore', 'pipe', 'pipe'],
    cwd: options.cwd || process.cwd(),
    windowsHide: true,
    env: options.env,
  })
  const record = {
    child,
    stderrTail: '',
    stdoutTail: '',
    exited: false,
    exitCode: null,
    stopping: false,
    startedAt: new Date().toISOString(),
  }
  if (child.stdout) {
    child.stdout.on('data', chunk => {
      record.stdoutTail = tailOf(`${record.stdoutTail}${chunk.toString('utf8')}`, 8192)
    })
  }
  if (child.stderr) {
    child.stderr.on('data', chunk => {
      record.stderrTail = tailOf(`${record.stderrTail}${chunk.toString('utf8')}`, 8192)
    })
  }
  child.once('error', err => {
    record.exited = true
    record.spawnError = (err && err.message) || String(err)
  })
  child.once('exit', code => {
    record.exited = true
    record.exitCode = code
  })
  return record
}

async function startKnowledgeService(info, options = {}) {
  const launch = options.knowledge
  if (!launch || !launch.command) {
    return { ok: false, reason: 'not-installed', message: '知识库检索服务未安装' }
  }

  const attempts = options.retryPortConflict === false ? 1 : PORT_ATTEMPTS
  let last = null

  for (let index = 0; index < attempts; index += 1) {
    let port = index === 0 ? Number(options.port) : await components.pickFreePort()

    if (index === 0 && options.reuseExisting !== false && isValidPort(port)) {
      const probe = await probeKnowledgeEndpoint(port)
      if (probe.state === 'trusted') {
        return adoptKnowledgeService(info, { ...options, port }, probe)
      }
      if (probe.state === 'foreign') {
        if (options.retryPortConflict === false) {
          return {
            ok: false,
            reason: 'port-occupied',
            message: knowledgePortOccupiedMessage(port, probe),
            port,
            baseUrl: probe.baseUrl,
          }
        }
        log(`知识库端口 ${port} 已被占用（${probe.detail || probe.reason}），首次启动改用其它端口`)
        port = await components.pickFreePort()
      }
    }

    const result = await spawnKnowledgeServiceOnce(info, { ...options, port })
    if (result.ok) return result

    last = result
    await stopKnowledgeService()
    if (!DEFAULTS.isPortConflict(`${result.stderrTail || ''}\n${result.message || ''}`)) break
  }
  return last
}

function adoptKnowledgeService(info, options, probe) {
  const port = Number(options.port)
  const baseUrl = probe.baseUrl || `http://${DEFAULTS.DEFAULT_HOST}:${port}`
  const health = probe.health || null
  const workerAlive = Boolean(health && health.worker_alive === true)

  state.knowledge = {
    service: null,
    worker: null,
    port,
    baseUrl,
    ready: true,
    adopted: true,
    health,
  }
  if (!workerAlive) {
    superviseKnowledgeWorker(options.knowledge, buildKnowledgeServiceEnv(info, { ...options, port }))
  }
  log(
    `复用已在运行的 pageindex（:${port}，${probe.engine || '版本未知'}）：` +
      `${workerAlive ? '索引 worker 也在，不重复拉起' : '补齐索引 worker'}`,
  )
  return {
    ok: true,
    reused: true,
    port,
    baseUrl,
    address: `${DEFAULTS.DEFAULT_HOST}:${port}`,
    health,
  }
}


async function spawnKnowledgeServiceOnce(info, options = {}) {
  const launch = options.knowledge
  const port = Number(options.port)
  const env = buildKnowledgeServiceEnv(info, { ...options, port })
  const baseUrl = `http://${DEFAULTS.DEFAULT_HOST}:${port}`

  let service
  try {
    service = spawnTracked(launch.command, [...(launch.args || []), '--port', String(port)], {
      cwd: launch.cwd,
      env,
    })
  } catch (err) {
    return {
      ok: false,
      reason: 'spawn-failed',
      message: (err && err.message) || 'spawn 出错',
      port,
      baseUrl,
    }
  }
  state.knowledge = { service, worker: null, port, baseUrl, ready: false }
  const record = state.knowledge
  service.child.once('exit', code => {
    if (!record.ready || service.stopping || state.knowledge !== record) return
    const tail = String(service.stderrTail || '').trim().slice(-400)
    console.warn(`[knowledge] 检索服务退出（code ${code}）${tail ? `
${tail}` : ''}`)
    void restartKnowledgeService(info, options, 1)
  })

  const deadline = Date.now() + (options.timeoutMs || KNOWLEDGE_SERVICE_TIMEOUT_MS)
  while (Date.now() < deadline) {
    if (service.exited) {
      return {
        ok: false,
        reason: 'exited',
        message: `知识库服务启动后立即退出（退出码 ${service.exitCode}）`,
        stderrTail: service.stderrTail,
        port,
        baseUrl,
      }
    }
    if (await probeHttp(baseUrl, KNOWLEDGE_SERVICE_HEALTH_PATH)) {
      if (service.exited) {
        return {
          ok: false,
          reason: 'exited',
          message: `知识库服务启动后立即退出（退出码 ${service.exitCode}）`,
          stderrTail: service.stderrTail,
          port,
          baseUrl,
        }
      }
      record.ready = true
      superviseKnowledgeWorker(launch, env)
      return { ok: true, port, baseUrl, address: `${DEFAULTS.DEFAULT_HOST}:${port}` }
    }
    await sleep(options.intervalMs || 500)
  }

  return {
    ok: false,
    reason: 'timeout',
    message: `知识库服务在 ${Math.round((options.timeoutMs || KNOWLEDGE_SERVICE_TIMEOUT_MS) / 1000)}s 内未开始监听`,
    stderrTail: service.stderrTail,
    port,
    baseUrl,
  }
}

const KNOWLEDGE_SERVICE_MAX_RESTARTS = 3

async function restartKnowledgeService(info, options, attempt) {
  if (attempt > KNOWLEDGE_SERVICE_MAX_RESTARTS) return
  await stopKnowledgeService()
  await sleep(Number(options.knowledgeRestartDelayMs) >= 0 ? Number(options.knowledgeRestartDelayMs) : 3000)
  const result = await startKnowledgeService(info, { ...options, retryPortConflict: false })
  if (result.ok) return
  const tail = String(result.stderrTail || '').trim().slice(-400)
  console.warn(
    `[knowledge] 重启失败（${attempt}/${KNOWLEDGE_SERVICE_MAX_RESTARTS}）：` +
      `${result.message || result.reason || 'unknown'}${tail ? `
${tail}` : ''}`,
  )
  if (result.reason === 'port-occupied') return
  await restartKnowledgeService(info, options, attempt + 1)
}

const KNOWLEDGE_WORKER_MAX_RESTARTS = 3
const KNOWLEDGE_WORKER_RESTART_DELAY_MS = 5000

function superviseKnowledgeWorker(launch, env, attempt = 0) {
  const record = state.knowledge
  if (!record) return
  let worker
  try {
    worker = spawnTracked(launch.command, ['-m', 'app.index_worker'], { cwd: launch.cwd, env })
  } catch (err) {
    record.worker = null
    record.workerError = (err && err.message) || 'worker spawn failed'
    return
  }
  record.worker = worker
  record.workerRestarts = attempt
  worker.child.once('exit', (code) => {
    if (worker.stopping || state.knowledge !== record || record.worker !== worker) return
    const tail = String(worker.stderrTail || '').trim()
    record.workerError = `worker exited (code ${code})${tail ? ': ' + tail.slice(-400) : ''}`
    record.worker = null
    if (attempt >= KNOWLEDGE_WORKER_MAX_RESTARTS) return
    setTimeout(() => {
      if (state.knowledge !== record || record.worker !== null) return
      superviseKnowledgeWorker(launch, env, attempt + 1)
    }, KNOWLEDGE_WORKER_RESTART_DELAY_MS)
  })
}

async function stopKnowledgeService() {
  const record = state.knowledge
  if (!record) return false
  state.knowledge = null

  for (const proc of [record.worker, record.service]) {
    if (!proc) continue
    proc.stopping = true
    if (!proc.child || proc.exited) continue
    try {
      proc.child.kill('SIGTERM')
    } catch {
    }
    if (await waitExit(proc.child, 5000)) continue
    try {
      components.killProcessTree(proc.child)
    } catch {
      try {
        proc.child.kill('SIGKILL')
      } catch {
      }
    }
    await waitExit(proc.child, 3000)
  }
  return true
}

async function startEngine(info, options = {}) {
  const launch = options.engine
  if (!launch || !launch.command) {
    return { ok: false, reason: 'no-launch', message: '未找到 python-engine 启动信息' }
  }

  const attempts = options.retryPortConflict === false ? 1 : PORT_ATTEMPTS
  const tried = []
  let last = null

  for (let index = 0; index < attempts; index += 1) {
    const port = index === 0 ? Number(options.port) : await components.pickFreePort()
    const result = await spawnEngineOnce(info, { ...options, port })
    if (result.ok) return result

    tried.push({ attempt: index + 1, port, reason: result.reason, message: result.message })
    last = result
    if (!DEFAULTS.isPortConflict(`${result.stderrTail || ''}\n${result.message || ''}`)) break
    await stopEngine()
  }

  return { ...last, attempts: tried }
}

function enginePoolSize() {
  const n = Number.parseInt(String(process.env.CHIRON_ENGINE_POOL_SIZE || '1'), 10)
  if (!Number.isFinite(n)) return 1
  return Math.max(1, Math.min(4, n))
}

function startExtraEngines(info, options, ports) {
  if (!ports.length) return
  state.extraEngines = []
  for (const port of ports) {
    void spawnExtraEngine(info, options, port)
  }
}

async function spawnExtraEngine(info, options, port) {
  const idleSeconds = Math.max(
    60,
    Number.parseInt(String(process.env.CHIRON_ENGINE_IDLE_SECONDS || '1800'), 10) || 1800,
  )
  const record = await startEngine(info, {
    ...options,
    port,
    advertiseUrl: `http://127.0.0.1:${port}`,
    trackAsPrimary: false,
    retryPortConflict: false,
    env: {
      ...(options.env || {}),
      ENGINE_REPLICA: 'true',
      ENGINE_IDLE_SHUTDOWN_SECONDS: String(idleSeconds),
    },
  })
  if (!record.ok) {
    console.warn(`[engine-pool] 额外引擎 :${port} 启动失败（${record.reason || 'unknown'}）：${record.message || ''}`)
    return
  }
  state.extraEngines = [...(state.extraEngines || []), record]
  const child = record.child
  if (!child) return
  child.once('exit', code => {
    if (record.stopping || state.stopping) return
    if (code === IDLE_EXIT_CODE) {
      state.extraEngines = (state.extraEngines || []).filter(r => r !== record)
      return
    }
    if (!state.extraEngines) return
    setTimeout(() => {
      if (state.stopping || !state.extraEngines) return
      void spawnExtraEngine(info, options, port)
    }, 2000)
  })
}

async function stopExtraEngines() {
  const records = state.extraEngines || []
  state.extraEngines = []
  for (const record of records) {
    if (!record || !record.child || record.exited) continue
    record.stopping = true
    try {
      record.child.kill('SIGTERM')
    } catch {
    }
    await waitExit(record.child, 5000)
  }
}

async function spawnEngineOnce(info, options = {}) {  const { spawn: spawnImpl } = runtime()
  const launch = options.engine
  const port = Number(options.port)
  const env = buildEngineEnv(info, { ...options, port })

  let child
  try {
    child = spawnImpl(launch.command, launch.args || ['-m', 'app.main'], {
      stdio: ['ignore', 'pipe', 'pipe'],
      cwd: launch.cwd || process.cwd(),
      windowsHide: true,
      env,
    })
  } catch (err) {
    return { ok: false, reason: 'spawn-failed', message: (err && err.message) || 'spawn 出错' }
  }

  const record = {
    child,
    port,
    address: `127.0.0.1:${port}`,
    baseUrl: `http://127.0.0.1:${port}`,
    stderrTail: '',
    stdoutTail: '',
    exited: false,
    exitCode: null,
    startedAt: new Date().toISOString(),
  }
  if (options.trackAsPrimary !== false) {
    state.engine = record
  }

  if (child.stdout) {
    child.stdout.on('data', chunk => {
      record.stdoutTail = tailOf(`${record.stdoutTail}${chunk.toString('utf8')}`, 8192)
    })
  }
  if (child.stderr) {
    child.stderr.on('data', chunk => {
      record.stderrTail = tailOf(`${record.stderrTail}${chunk.toString('utf8')}`, 8192)
    })
  }
  child.once('error', err => {
    record.exited = true
    record.spawnError = (err && err.message) || String(err)
  })
  child.once('exit', code => {
    record.exited = true
    record.exitCode = code
  })

  const deadline = Date.now() + (options.timeoutMs || ENGINE_TIMEOUT_MS)
  while (Date.now() < deadline) {
    if (record.exited) {
      return {
        ok: false,
        reason: 'exited',
        message: `引擎启动后立即退出（退出码 ${record.exitCode}）`,
        stderrTail: record.stderrTail,
      }
    }
    if (await probeHttp(record.baseUrl, ENGINE_HEALTH_PATH)) {
      return { ok: true, record, child, address: record.address, port, baseUrl: record.baseUrl }
    }
    await sleep(options.intervalMs || 500)
  }

  return {
    ok: false,
    reason: 'timeout',
    message: `引擎在 ${Math.round((options.timeoutMs || ENGINE_TIMEOUT_MS) / 1000)}s 内未开始监听`,
    stderrTail: record.stderrTail,
  }
}

function watchEngineExit(engineRecord, onExit) {
  const child = engineRecord && engineRecord.child
  if (!child || typeof onExit !== 'function') return
  child.once('exit', (code, signal) => {
    if (engineRecord.stopping) return
    onExit({
      code: code === null || code === undefined ? null : code,
      signal: signal || '',
      address: engineRecord.address || '',
      stderrTail: engineRecord.stderrTail || '',
      at: new Date().toISOString(),
    })
  })
}

async function restartProcess(role) {
  const ctx = state.restartCtx
  if (!ctx) return { ok: false, reason: 'no-context' }

  if (role === 'engine') {
    const result = await startEngine(ctx.info, {
      ...ctx.options,
      port: ctx.enginePort,
      gatewayPort: ctx.gatewayPort,
      knowledgeServicePort: ctx.knowledgeServicePort,
      retryPortConflict: false,
    })
    if (!result.ok) {
      return { ok: false, reason: result.reason || 'engine-failed', message: result.message }
    }
    if (ctx.onEngineExit) watchEngineExit(result.record, ctx.onEngineExit)
    watchEngineRestart(result.record, state.supervisor)
    return { ok: true, address: result.address, port: result.port }
  }

  if (role === 'gateway') {
    try {
      const result = await startGateway(ctx.info, {
        ...ctx.options,
        port: ctx.gatewayPort,
        pythonEngineAddress: ctx.engineAddress,
        retryPortConflict: false,
      })
      watchGatewayExit(result.record, state.supervisor)
      return { ok: true, baseUrl: result.baseUrl, port: result.port }
    } catch (err) {
      return {
        ok: false,
        reason: err && err.reason ? err.reason : 'gateway-failed',
        message: (err && err.message) || String(err),
      }
    }
  }

  if (role === 'knowledge') {
    const port = Number(ctx.knowledgeServicePort)
    if (!isValidPort(port)) {
      return {
        ok: false,
        reason: 'no-endpoint',
        message: '启动时未预留知识库服务端口，请重启本地后端',
      }
    }
    await stopKnowledgeService()
    const result = await startKnowledgeService(ctx.info, {
      ...ctx.options,
      port,
      retryPortConflict: false,
    })
    if (!result.ok) {
      return {
        ok: false,
        reason: result.reason || 'knowledge-failed',
        message: `${result.message || '知识库服务重启失败'}（保持引擎 endpoint :${port}，未切换端口）`,
      }
    }
    ctx.knowledgeServicePort = result.port
    return { ok: true, port: result.port, baseUrl: result.baseUrl, reused: Boolean(result.reused) }
  }

  return { ok: false, reason: 'not-supervised' }
}

function watchEngineRestart(engineRecord, supervisor) {
  const child = engineRecord && engineRecord.child
  if (!child || !supervisor) return
  child.once('exit', (code, signal) => {
    if (engineRecord.stopping) return
    supervisor.handleExit('engine', {
      code: code === null || code === undefined ? null : code,
      signal: signal || '',
      stderrTail: engineRecord.stderrTail || '',
      at: new Date().toISOString(),
    })
  })
}

function watchGatewayExit(gatewayRecord, supervisor) {
  const child = gatewayRecord && gatewayRecord.child
  if (!child) return
  child.once('exit', (code, signal) => {
    if (gatewayRecord.stopping) return
    supervisor.handleExit('gateway', {
      code: code === null || code === undefined ? null : code,
      signal: signal || '',
      at: new Date().toISOString(),
    })
  })
}

const ENGINE_CRASH_LOG_PATTERN = /^engine-crash-.*\.log$/
const ENGINE_FAULTHANDLER_LOG = 'engine-faulthandler.log'
const CRASH_LOG_TAIL_BYTES = 16 * 1024

const FAULTHANDLER_FATAL_MARKERS = [
  'Fatal Python error',
  'Windows fatal exception',
  'Current thread 0x',
]

const CRASH_REPORT_END_MARK = '=== end ==='

function readLastNonEmptyLine(file) {
  let fd = null
  try {
    const size = fs.statSync(file).size
    const start = Math.max(0, size - CRASH_LOG_TAIL_BYTES)
    fd = fs.openSync(file, 'r')
    const buf = Buffer.alloc(size - start)
    fs.readSync(fd, buf, 0, buf.length, start)
    const lines = buf
      .toString('utf8')
      .split(/\r?\n/)
      .map(line => line.trim())
      .filter(Boolean)
    for (let i = lines.length - 1; i >= 0; i -= 1) {
      if (lines[i] !== CRASH_REPORT_END_MARK) return lines[i].slice(0, 300)
    }
    return ''
  } catch {
    return ''
  } finally {
    if (fd !== null) {
      try {
        fs.closeSync(fd)
      } catch {
      }
    }
  }
}

function hasFaulthandlerDump(file) {
  let text = ''
  try {
    const size = fs.statSync(file).size
    const start = Math.max(0, size - CRASH_LOG_TAIL_BYTES)
    const fd = fs.openSync(file, 'r')
    try {
      const buf = Buffer.alloc(size - start)
      fs.readSync(fd, buf, 0, buf.length, start)
      text = buf.toString('utf8')
    } finally {
      fs.closeSync(fd)
    }
  } catch {
    return false
  }
  return FAULTHANDLER_FATAL_MARKERS.some(marker => text.includes(marker))
}

function engineCrashLogInfo(logDir) {
  const dir = String(logDir || '').trim()
  if (!dir) return null
  let entries = []
  try {
    entries = fs.readdirSync(dir, { withFileTypes: true })
  } catch {
    return null
  }
  let best = null
  for (const entry of entries) {
    if (!entry.isFile()) continue
    const isFaulthandler = entry.name === ENGINE_FAULTHANDLER_LOG
    if (!isFaulthandler && !ENGINE_CRASH_LOG_PATTERN.test(entry.name)) continue
    const full = path.join(dir, entry.name)
    let stat
    try {
      stat = fs.statSync(full)
    } catch {
      continue
    }
    if (!stat.size) continue
    if (isFaulthandler && !hasFaulthandlerDump(full)) continue
    if (!best || stat.mtimeMs >= best.mtimeMs) {
      best = { path: full, size: stat.size, mtimeMs: stat.mtimeMs }
    }
  }
  if (!best) return null
  return {
    path: best.path,
    lastLine: readLastNonEmptyLine(best.path),
    at: new Date(best.mtimeMs).toISOString(),
    size: best.size,
  }
}

function engineLogDir() {
  const ctx = state.restartCtx
  if (!ctx) return ''
  const envLog = ctx.options && ctx.options.env && ctx.options.env.LOG_DIR
  if (envLog) return String(envLog)
  const paths = localDataPaths(ctx.options ? ctx.options.dataDir : '')
  return paths.LOG_DIR || ''
}

function installSupervisor(options = {}) {
  if (state.supervisor) return state.supervisor

  const onGiveUp = options.onSupervisorGiveUp
  const overrides = options.supervisorOptions || {}
  const sup = createSupervisor({
    restart: role => restartProcess(role),
    onGiveUp: (role, info) => {
      const crashLog = role === 'engine' ? engineCrashLogInfo(engineLogDir()) : null
      if (crashLog) {
        log(`engine crash log: ${crashLog.path} | last: ${crashLog.lastLine || '(empty)'}`)
      }
      if (typeof onGiveUp === 'function') onGiveUp(role, crashLog ? { ...info, crashLog } : info)
      log(`supervisor gave up on ${role}`)
    },
    log: msg => log(msg),
    ...overrides,
  })
  state.supervisor = sup
  return sup
}

async function stopEngine() {
  const record = state.engine
  if (!record) return false
  record.stopping = true
  state.engine = null
  if (!record.child || record.exited) return true
  const child = record.child
  try {
    child.kill('SIGTERM')
  } catch {
  }
  if (await waitExit(child, 8000)) return true
  try {
    components.killProcessTree(child)
  } catch {
    try {
      child.kill('SIGKILL')
    } catch {
    }
  }
  await waitExit(child, 5000)
  return true
}

async function startLocalStack(options = {}) {
  const dataDir = String(options.dataDir || '')
  state.stopping = false

  const instanceId = runtimeState.newInstanceId()
  const dataDirKey = dataDirKeyOf(dataDir)

  if (dataDir && options.reuseExisting !== false) {
    const existing = runtimeState.readRuntimeState(dataDir)
    const probe = await runtimeState.probeExistingStack(existing, { fetch: options.fetch })
    if (probe.alive) {
      state.attached = { dataDir, baseUrl: probe.baseUrl, port: probe.port }
      return {
        baseUrl: probe.baseUrl,
        port: probe.port,
        ready: { postgres: 'up', redis: 'up' },
        reused: true,
        launcher: existing.launcher || null,
        engine: existing.engine || { ok: true },
      }
    }
  }

  const launcherResult = await startLauncher(options)
  try {
    const xerjResult = await startXerj({ ...options, dataDir })
    if (!xerjResult.ok && xerjResult.reason !== 'disabled') {
      log(`Xerj 未启动（${xerjResult.reason}）：编码检索降级，其余功能不受影响`)
    }
    const enginePort = options.engine ? options.enginePort || (await components.pickFreePort()) : 0
    const extraEnginePorts = []
    if (options.engine) {
      for (let i = 1; i < enginePoolSize(); i += 1) {
        extraEnginePorts.push(await components.pickFreePort())
      }
    }
    const gatewayPort = isValidPort(options.port) ? Number(options.port) : await components.pickFreePort()
    const knowledgePort = options.knowledge
      ? options.knowledgePort || (await components.pickFreePort())
      : 0
    const knowledgeResult = options.knowledge
      ? await startKnowledgeService(launcherResult.info, {
          ...options,
          port: knowledgePort,
          gatewayPort,
        })
      : { ok: false, reason: 'not-installed' }
    const knowledgeServicePort = knowledgeResult.ok
      ? knowledgeResult.port
      : (isValidPort(knowledgeResult.port) ? knowledgeResult.port : knowledgePort)
    if (!knowledgeResult.ok) {
      const tail = String(knowledgeResult.stderrTail || '').trim().slice(-600)
      console.warn(
        `[knowledge] 检索服务未启动（${knowledgeResult.reason || 'unknown'}）：` +
          `${knowledgeResult.message || ''}${tail ? `
${tail}` : ''}`,
      )
    }
    const engineResult = await startEngine(launcherResult.info, {
      ...options,
      port: enginePort,
      gatewayPort,
      knowledgeServicePort,
    })
    if (!engineResult.ok) {
      const err = new Error(
        `python-engine 未能启动（${engineResult.reason || 'unknown'}）：${engineResult.message || '原因未知'}` +
          withStderr(engineResult.stderrTail),
      )
      err.reason = engineResult.reason || 'engine-failed'
      err.engineFailure = engineResult
      state.engineFailure = engineResult
      throw err
    }
    state.engineFailure = null

    state.restartCtx = {
      info: launcherResult.info,
      options,
      enginePort,
      gatewayPort,
      knowledgeServicePort,
      engineAddress: engineResult.address,
      onEngineExit: options.onEngineExit,
    }
    const supervisor = installSupervisor(options)

    watchEngineExit(engineResult.record, options.onEngineExit)
    supervisor.markAlive('engine')
    watchEngineRestart(engineResult.record, supervisor)

    const gatewayResult = await startGateway(launcherResult.info, {
      ...options,
      port: gatewayPort,
      pythonEngineAddress: engineResult.address,
      instanceId,
      instanceProtocol: runtimeState.INSTANCE_PROTOCOL,
      dataDirKey,
    })

    watchGatewayExit(gatewayResult.record, supervisor)
    supervisor.markAlive('gateway')

    if (Number(gatewayResult.port) !== gatewayPort) {
      const err = new Error(
        `网关没能落在预定端口 ${gatewayPort}（实际 ${gatewayResult.port}）：` +
          `引擎已按前者配置 GATEWAY_INTERNAL_URL，换号会让它回调到不存在的地址`,
      )
      err.reason = 'gateway-port-drift'
      throw err
    }

    startExtraEngines(launcherResult.info, {
      ...options,
      gatewayPort,
      knowledgeServicePort,
    }, extraEnginePorts)
    if (dataDir) {
      runtimeState.writeRuntimeState(dataDir, {
        instanceId,
        instanceProtocol: runtimeState.INSTANCE_PROTOCOL,
        dataDirKey,
        gatewayPort: gatewayResult.port,
        enginePort: engineResult.port,
        enginePorts: [engineResult.port, ...extraEnginePorts],
        pgPort: launcherResult.info && launcherResult.info.pgPort,
        redisPort: launcherResult.info && launcherResult.info.redisPort,
        pgBackend: launcherResult.info && launcherResult.info.pgBackend,
        redisBackend: launcherResult.info && launcherResult.info.redisBackend,
        launcher: {
          pgPort: launcherResult.info && launcherResult.info.pgPort,
          redisPort: launcherResult.info && launcherResult.info.redisPort,
          pgBackend: launcherResult.info && launcherResult.info.pgBackend,
          redisBackend: launcherResult.info && launcherResult.info.redisBackend,
        },
        engine: { ok: true, address: engineResult.address, port: engineResult.port },
      })
    }
    state.ownedDataDir = dataDir

    return {
      baseUrl: gatewayResult.baseUrl,
      port: gatewayResult.port,
      ready: gatewayResult.ready,
      schemaMismatch: gatewayResult.schemaMismatch || null,
      launcher: launcherResult.info,
      engine: { ok: true, address: engineResult.address, port: engineResult.port },
    }
  } catch (err) {
    await stopEngine()
    await stopLauncher()
    throw err
  }
}


function resourcePlatformKey() {
  if (process.platform === 'win32') return 'win32-x64'
  if (process.platform === 'darwin') return process.arch === 'arm64' ? 'darwin-arm64' : 'darwin-x64'
  return 'linux-x64'
}

function resolveXerjExe(options = {}) {
  const resources = resolveResourcesDir(options)
  if (!resources) return ''
  const exe = process.platform === 'win32' ? 'xerj.exe' : 'xerj'
  const bundled = path.join(resources, 'xerj', resourcePlatformKey(), exe)
  return fs.existsSync(bundled) ? bundled : ''
}

function resolveXerjConfig(options = {}) {
  const resources = resolveResourcesDir(options)
  if (resources) {
    const bundled = path.join(resources, 'xerj.toml')
    if (fs.existsSync(bundled)) return bundled
  }
  const dev = path.resolve(__dirname, '..', '..', 'xerj.toml')
  return fs.existsSync(dev) ? dev : ''
}

function waitForTcp(port, host, timeoutMs) {
  return new Promise(resolve => {
    const deadline = Date.now() + timeoutMs
    const attempt = () => {
      const socket = net.connect({ port, host })
      const finish = ok => {
        socket.removeAllListeners()
        socket.destroy()
        if (ok) resolve(true)
        else if (Date.now() >= deadline) resolve(false)
        else setTimeout(attempt, 250)
      }
      socket.once('connect', () => finish(true))
      socket.once('error', () => finish(false))
      socket.setTimeout(1000, () => finish(false))
    }
    attempt()
  })
}

async function startXerj(options = {}) {
  if (options.xerj === false) return { ok: false, reason: 'disabled' }
  const exe = resolveXerjExe(options)
  if (!exe) return { ok: false, reason: 'not-installed' }
  const dataDir = path.join(String(options.dataDir || ''), 'xerj')
  try {
    fs.mkdirSync(dataDir, { recursive: true })
  } catch (err) {
    return { ok: false, reason: 'data-dir', message: err && err.message }
  }
  const args = ['--insecure', '--bind', '127.0.0.1', '--data-dir', dataDir]
  const config = resolveXerjConfig(options)
  if (config) args.push('--config', config)
  let child
  try {
    child = childProcess.spawn(exe, args, {
      stdio: ['ignore', 'pipe', 'pipe'],
      windowsHide: true,
      env: { ...process.env },
    })
  } catch (err) {
    return { ok: false, reason: 'spawn-failed', message: (err && err.message) || 'spawn 出错' }
  }
  const record = { child, exe, args, dataDir, stdoutTail: '', stderrTail: '', exited: false }
  const append = (key, chunk) => {
    record[key] = (record[key] + chunk.toString()).slice(-4000)
  }
  if (child.stdout) child.stdout.on('data', chunk => append('stdoutTail', chunk))
  if (child.stderr) child.stderr.on('data', chunk => append('stderrTail', chunk))
  child.once('error', err => {
    record.exited = true
    record.error = err && err.message
  })
  child.once('exit', code => {
    record.exited = true
    record.exitCode = code
  })
  state.xerj = record
  const up = await waitForTcp(9200, '127.0.0.1', 8000)
  if (!up) {
    log(`Xerj 未在 8s 内监听 9200（${exe}）：编码检索会降级；插件页会显示不可用`)
  } else {
    log(`Xerj 已就绪：http://127.0.0.1:9200`)
  }
  return { ok: true, port: 9200, up, pid: child.pid }
}

async function stopXerj() {
  const record = state.xerj
  state.xerj = null
  if (!record || !record.child || record.exited) return false
  try {
    record.child.kill()
  } catch {
    return false
  }
  return true
}

async function stopLocalStack() {
  if (state.attached) {
    state.attached = null
    return { gatewayStopped: false, engineStopped: false, launcherStopped: false, detached: true }
  }

  if (state.supervisor) {
    state.supervisor.stop()
    state.supervisor = null
  }
  state.restartCtx = null
  state.stopping = true
  await stopExtraEngines()

  const gatewayStopped = await stopGateway()
  const engineStopped = await stopEngine()
  const knowledgeStopped = await stopKnowledgeService()
  await stopXerj()
  const launcherStopped = await stopLauncher()
  if (state.ownedDataDir) {
    runtimeState.clearRuntimeState(state.ownedDataDir)
    state.ownedDataDir = ''
  }
  return { gatewayStopped, engineStopped, knowledgeStopped, launcherStopped }
}

function getStackState() {
  return {
    launcher: state.launcher
      ? { pid: state.launcher.child && state.launcher.child.pid, info: state.launcher.info }
      : null,
    engine: state.engine
      ? {
          pid: state.engine.child && state.engine.child.pid,
          port: state.engine.port,
          address: state.engine.address,
        }
      : null,
    engineFailure: state.engineFailure || null,
    gateway: state.gateway
      ? { pid: state.gateway.child && state.gateway.child.pid, port: state.gateway.port, baseUrl: state.gateway.baseUrl }
      : null,
    knowledge: state.knowledge
      ? {
          pid: state.knowledge.service && state.knowledge.service.child ? state.knowledge.service.child.pid : null,
          port: state.knowledge.port,
          baseUrl: state.knowledge.baseUrl,
          adopted: Boolean(state.knowledge.adopted),
        }
      : null,
  }
}

module.exports = {
  LAUNCHER_READY_EVENT,
  LAUNCHER_ERROR_EVENT,
  GATEWAY_HEALTH_PATH,
  GATEWAY_READY_PATH,
  GATEWAY_SCHEMA_PATH,
  probeSchemaMismatchInfo,
  ENGINE_HEALTH_PATH,
  KNOWLEDGE_SERVICE_HEALTH_PATH,
  KNOWLEDGE_SERVICE_TIMEOUT_MS,
  KNOWLEDGE_SERVICE_IDENTITY,
  KNOWLEDGE_SERVICE_SCHEMA,
  evaluateKnowledgeHealth,
  probeKnowledgeEndpoint,
  LAUNCHER_TIMEOUT_MS,
  LAUNCHER_EXIT_GRACE_MS,
  GATEWAY_TIMEOUT_MS,
  ENGINE_TIMEOUT_MS,
  APP_SECRET_MIN_LENGTH,
  SECRET_DOMAIN_JWT,
  SECRET_DOMAIN_INTERNAL,
  deriveSubsecret,
  LOCAL_BOOTSTRAP_ENV,
  DISABLE_REGISTRATION_ENV,
  resolveResourcesDir,
  resolveWebRoot,
  parseLauncherLine,
  buildGatewayEnv,
  buildEngineEnv,
  startLauncher,
  stopLauncher,
  startEngine,
  stopEngine,
  startKnowledgeService,
  stopKnowledgeService,
  buildKnowledgeServiceEnv,
  startGateway,
  stopGateway,
  startLocalStack,
  stopLocalStack,
  getStackState,
  restartProcess,
  engineCrashLogInfo,
  _setDeps,
  _setLog,
  _resetDeps,
  _resetState,
}
