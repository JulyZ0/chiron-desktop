'use strict'
const fs = require('node:fs')
const path = require('node:path')
const crypto = require('node:crypto')
const childProcess = require('node:child_process')
const { killProcessTree, killOptions } = require('./proc-tree.cjs')
const { probeRuntime } = require('./runtime-probe.cjs')
const { PIP_INDEX_MIRRORS } = require('./shared.cjs')
const depLock = require('./dep-lock.cjs')

const RUNTIME_PYTHON_VERSION = '3.14.4'

const INSTALL_STAGES = Object.freeze({
  probing: 'probing',
  creatingVenv: 'creating-venv',
  installingDeps: 'installing-deps',
  syncingDeps: 'syncing-deps',
  verifying: 'verifying',
  ready: 'ready',
})

const MANIFEST_FILE = 'install.json'
const MANIFEST_VERSION = 1

const RUNTIME_TARGETS = Object.freeze({
  core: Object.freeze({
    id: 'core',
    rootName: 'runtime',
    sourcesDir: 'desktop-local',
    manifest: 'pyproject.toml',
    lock: 'requirements.lock',
    label: '本地核心',
    entry: 'launcher.py',
  }),
  engine: Object.freeze({
    id: 'engine',
    rootName: 'engine',
    sourcesDir: 'python-engine',
    lock: 'requirements.lock',
    manifest: 'requirements.txt',
    label: 'AI 引擎',
    entry: 'main.py',
  }),
  pageindex: Object.freeze({
    id: 'pageindex',
    rootName: 'pageindex',
    sourcesDir: 'pageindex-service',
    manifest: 'requirements.txt',
    label: '知识库索引服务',
    entry: 'search_api.py',
  }),
})

function resolveTarget(target) {
  const id = String(target === undefined || target === null || target === '' ? 'core' : target)
  const found = RUNTIME_TARGETS[id]
  if (!found) {
    throw new Error(`未知的安装目标：${id}（可选：${Object.keys(RUNTIME_TARGETS).join(' / ')}）`)
  }
  return found
}

const VENV_TIMEOUT_MS = 10 * 60 * 1000
const INSTALL_TIMEOUT_MS = 30 * 60 * 1000
const VERIFY_TIMEOUT_MS = 60000

const INSTALL_IDLE_TIMEOUT_MS = 90 * 1000

function runtimeRoot(userDataPath, target = 'core') {
  return path.join(userDataPath, 'local', resolveTarget(target).rootName)
}

const VENV_POINTER_FILE = 'venv.current'

function venvPointerPath(userDataPath, target = 'core') {
  return path.join(runtimeRoot(userDataPath, target), VENV_POINTER_FILE)
}

function readVenvPointer(userDataPath, target = 'core') {
  try {
    const raw = fs.readFileSync(venvPointerPath(userDataPath, target), 'utf8').trim()
    if (!raw) return ''
    return path.isAbsolute(raw) ? raw : path.join(runtimeRoot(userDataPath, target), raw)
  } catch {
    return ''
  }
}

function writeVenvPointer(userDataPath, target, dir) {
  const file = venvPointerPath(userDataPath, target)
  fs.mkdirSync(path.dirname(file), { recursive: true })
  const staging = `${file}.tmp`
  fs.writeFileSync(staging, `${path.basename(dir)}\n`, 'utf8')
  fs.renameSync(staging, file)
}

function venvDir(userDataPath, target = 'core') {
  const pointed = readVenvPointer(userDataPath, target)
  if (pointed) return pointed
  return path.join(runtimeRoot(userDataPath, target), 'venv')
}

function venvPython(userDataPath, target = 'core') {
  const base = venvDir(userDataPath, target)
  return process.platform === 'win32'
    ? path.join(base, 'Scripts', 'python.exe')
    : path.join(base, 'bin', 'python3')
}

function downloadedUv(userDataPath) {
  if (!userDataPath) return ''
  const exe = process.platform === 'win32' ? 'uv.exe' : 'uv'
  const candidate = path.join(runtimeRoot(userDataPath), 'bin', exe)
  return fs.existsSync(candidate) ? candidate : ''
}

function bundledAssetRoot(resourcesPath = process.resourcesPath) {
  return resourcesPath || ''
}

function platformKey() {
  return `${process.platform}-${process.arch}`
}

function bundledPython(resourcesPath = process.resourcesPath) {
  const runtime = bundledRuntime(resourcesPath)
  if (!runtime.dir) return ''
  return interpreterUnderHome(homeForRuntime(runtime.dir))
}

function bundledUv(resourcesPath = process.resourcesPath) {
  const root = bundledAssetRoot(resourcesPath)
  if (!root) return ''
  const exe = process.platform === 'win32' ? 'uv.exe' : 'uv'
  const candidate = path.join(root, 'uv', platformKey(), exe)
  return fs.existsSync(candidate) ? candidate : ''
}

const VENV_CFG_FILE = 'pyvenv.cfg'

function pathFor(platform) {
  return platform === 'win32' ? path.win32 : path.posix
}

function homeForRuntime(runtimeDir, platform = process.platform) {
  return platform === 'win32' ? runtimeDir : pathFor(platform).join(runtimeDir, 'bin')
}

function interpreterUnderHome(homeDir, platform = process.platform) {
  const pm = pathFor(platform)
  return platform === 'win32' ? pm.join(homeDir, 'python.exe') : pm.join(homeDir, 'python3')
}

function minorVersion(version) {
  const m = /^(\d+)\.(\d+)/.exec(String(version || ''))
  return m ? `${m[1]}.${m[2]}` : ''
}

function readVenvCfg(venvPath) {
  if (!venvPath) return null
  const file = path.join(venvPath, VENV_CFG_FILE)
  let text
  try {
    text = fs.readFileSync(file, 'utf8')
  } catch {
    return null
  }
  const pick = key => {
    const m = text.match(new RegExp(`^${key}[ \\t]*=[ \\t]*(.*)$`, 'm'))
    return m ? m[1].trim() : ''
  }
  const home = pick('home')
  if (!home) return null
  return { home, versionInfo: pick('version_info') || pick('version'), file, text }
}

function bundledRuntime(resourcesPath = process.resourcesPath) {
  const root = bundledAssetRoot(resourcesPath)
  const none = { dir: '', version: '' }
  if (!root) return none
  const base = path.join(root, 'python-runtime', platformKey())
  let entries
  try {
    entries = fs.readdirSync(base, { withFileTypes: true })
  } catch {
    return none
  }
  for (const entry of entries) {
    if (!entry.isDirectory()) continue
    const dir = path.join(base, entry.name)
    if (!fs.existsSync(interpreterUnderHome(homeForRuntime(dir)))) continue
    const m = /^cpython-(\d+\.\d+\.\d+)-/.exec(entry.name)
    return { dir, version: m ? m[1] : '' }
  }
  return none
}

function relinkPosixInterpreter(venvPath, runtimeDir) {
  const target = interpreterUnderHome(homeForRuntime(runtimeDir))
  if (!fs.existsSync(target)) return []
  const relinked = []
  for (const name of ['python3', 'python']) {
    const link = path.join(venvPath, 'bin', name)
    let stat
    try {
      stat = fs.lstatSync(link)
    } catch {
      continue
    }
    if (!stat.isSymbolicLink() || fs.existsSync(link)) continue
    try {
      fs.unlinkSync(link)
      fs.symlinkSync(target, link)
      relinked.push(link)
    } catch {
    }
  }
  return relinked
}

function rebindVenvBinding(options = {}) {
  const target = resolveTarget(options.target)
  const userDataPath = String(options.userDataPath || '')
  if (!userDataPath) return { rebound: false, reason: 'no-user-data' }
  const venv = options.venvPath || venvDir(userDataPath, target.id)

  const cfg = readVenvCfg(venv)
  if (!cfg) return { rebound: false, reason: 'no-binding-file', venv }
  if (fs.existsSync(interpreterUnderHome(cfg.home))) {
    return { rebound: false, reason: 'binding-ok', venv }
  }

  const runtime = bundledRuntime(options.resourcesPath)
  if (!runtime.dir) return { rebound: false, reason: 'no-bundled-runtime', venv, from: cfg.home }
  const venvMinor = minorVersion(cfg.versionInfo)
  const runtimeMinor = minorVersion(runtime.version)
  if (!venvMinor || !runtimeMinor || venvMinor !== runtimeMinor) {
    return {
      rebound: false,
      reason: 'version-mismatch',
      venv,
      from: cfg.home,
      message:
        `这份 Python 环境是 ${cfg.versionInfo || '未记录版本'} 建的，当前安装包带的是 ` +
        `${runtime.version || '未记录版本'}，不能改绑（扩展按 Python minor 的 ABI 编译），需要重建环境`,
    }
  }
  const newHome = homeForRuntime(runtime.dir)

  const next = cfg.text.replace(/^(home[ \t]*=[ \t]*).*$/m, (matched, prefix) => `${prefix}${newHome}`)
  if (next === cfg.text) {
    return { rebound: false, reason: 'write-failed', venv, from: cfg.home, detail: 'home 行没被替换' }
  }
  try {
    const staging = `${cfg.file}.tmp`
    fs.writeFileSync(staging, next, 'utf8')
    fs.renameSync(staging, cfg.file)
  } catch (err) {
    return { rebound: false, reason: 'write-failed', venv, from: cfg.home, detail: err?.message || String(err) }
  }
  const relinked = process.platform === 'win32' ? [] : relinkPosixInterpreter(venv, runtime.dir)
  return { rebound: true, reason: 'rebound', target: target.id, venv, from: cfg.home, to: newHome, relinked }
}

function resolveUv(userDataPath, resourcesPath = process.resourcesPath) {
  const bundled = bundledUv(resourcesPath)
  if (bundled) return bundled
  return downloadedUv(userDataPath)
}

function sourcesFor(target, resourcesPath = process.resourcesPath) {
  if (!resourcesPath) return ''
  const spec = resolveTarget(target)
  const candidate = path.join(resourcesPath, spec.sourcesDir)
  return fs.existsSync(path.join(candidate, 'app', spec.entry)) ? candidate : ''
}

function coreSources(resourcesPath = process.resourcesPath) {
  return sourcesFor('core', resourcesPath)
}

function manifestPath(userDataPath, target = 'core') {
  return path.join(runtimeRoot(userDataPath, target), MANIFEST_FILE)
}

function dependencyFingerprint(sources, target = 'core') {
  const spec = path.join(sources, resolveTarget(target).manifest)
  let body = ''
  try {
    body = fs.readFileSync(spec, 'utf8')
  } catch {
    return ''
  }
  return crypto
    .createHash('sha256')
    .update(`${RUNTIME_PYTHON_VERSION}\u0000${body}`)
    .digest('hex')
}

function readManifest(userDataPath, target = 'core') {
  try {
    const raw = fs.readFileSync(manifestPath(userDataPath, target), 'utf8')
    const parsed = JSON.parse(raw)
    if (!parsed || parsed.version !== MANIFEST_VERSION) return null
    return parsed
  } catch {
    return null
  }
}

function writeManifest(userDataPath, fields, target = 'core') {
  const file = manifestPath(userDataPath, target)
  const payload = {
    version: MANIFEST_VERSION,
    pythonVersion: RUNTIME_PYTHON_VERSION,
    installedAt: new Date().toISOString(),
    ...fields,
  }
  try {
    fs.mkdirSync(path.dirname(file), { recursive: true })
    const staging = `${file}.tmp`
    fs.writeFileSync(staging, `${JSON.stringify(payload, null, 2)}\n`, 'utf8')
    fs.renameSync(staging, file)
    return payload
  } catch {
    return payload
  }
}

function assetRootFor(options, sources) {
  if (options.resourcesPath) return String(options.resourcesPath)
  if (sources) return path.dirname(sources)
  return process.resourcesPath || ''
}

function inspectRuntime(options = {}) {
  const target = resolveTarget(options.target)
  const userDataPath = String(options.userDataPath || '')
  const sources =
    options.sources !== undefined ? options.sources : sourcesFor(target.id, options.resourcesPath)

  const binding = rebindVenvBinding({
    userDataPath,
    target: target.id,
    resourcesPath: assetRootFor(options, sources),
  })

  const python = userDataPath ? venvPython(userDataPath, target.id) : ''
  const base = { venvPython: python, target: target.id, targetLabel: target.label, binding }

  if (!python || !fs.existsSync(python)) {
    return {
      ...base,
      ready: false,
      reason: 'venv-missing',
      message: `尚未创建${target.label}的 Python 环境（首次启动需要安装）`,
    }
  }
  if (!sources) {
    return {
      ...base,
      ready: false,
      reason: 'sources-missing',
      message: `安装包内缺少 ${target.sourcesDir} 源码，无法校验${target.label}环境`,
    }
  }

  const probeFn =
    typeof options.probe === 'function'
      ? options.probe
      : (python_, cwd_) =>
          probeRuntime(options.spawnSync || childProcess.spawnSync, python_, cwd_, {
            timeout: VERIFY_TIMEOUT_MS,
          })
  const probe = probeFn(python, sources, target.label)
  if (probe.ok) {
    return { ...base, ready: true, reason: 'ok', message: '' }
  }
  return {
    ...base,
    ready: false,
    reason: probe.reason,
    missingModule: probe.missingModule || '',
    message: probe.message,
  }
}

function streamLines(stream, onLine) {
  if (!stream) return () => {}
  let buffer = ''
  stream.on('data', chunk => {
    buffer += chunk.toString()
    let index
    while ((index = buffer.indexOf('\n')) >= 0) {
      const line = buffer.slice(0, index).replace(/\r$/, '')
      buffer = buffer.slice(index + 1)
      if (line.trim()) onLine(line)
    }
  })
  stream.on('end', () => {
    if (buffer.trim()) onLine(buffer.trim())
  })
  return () => {}
}

function runCommand(command, args, options = {}) {
  const spawnImpl = options.spawn || childProcess.spawn
  const timeout = options.timeout || INSTALL_TIMEOUT_MS
  const idleTimeout = options.idleTimeout === undefined ? INSTALL_IDLE_TIMEOUT_MS : options.idleTimeout
  const tailLimit = options.tailLimit || 40
  const signal = options.signal

  return new Promise((resolve, reject) => {
    let child
    try {
      child = spawnImpl(command, args, {
        cwd: options.cwd,
        env: { ...process.env, ...(options.env || {}) },
        windowsHide: true,
        stdio: ['ignore', 'pipe', 'pipe'],
        ...killOptions(),
      })
    } catch (err) {
      reject(new Error(`无法执行 ${path.basename(command)}：${err && err.message ? err.message : err}`))
      return
    }

    let settled = false
    let idleTimer = null

    const stopChild = () => {
      void killProcessTree(child, { log: options.log })
    }

    const bail = error => {
      if (settled) return
      settled = true
      clearTimeout(timer)
      if (idleTimer) clearTimeout(idleTimer)
      if (signal && typeof signal.removeEventListener === 'function') {
        signal.removeEventListener('abort', onAbort)
      }
      stopChild()
      reject(error)
    }

    const onAbort = () => {
      const reason = signal && signal.reason
      bail(new Error(reason ? String(reason) : '安装已被取消'))
    }

    const armIdle = () => {
      if (!idleTimeout || settled) return
      if (idleTimer) clearTimeout(idleTimer)
      idleTimer = setTimeout(() => {
        if (settled) return
        settled = true
        clearTimeout(timer)
        stopChild()
        const seconds = Math.round(idleTimeout / 1000)
        const err = new Error(
          `${path.basename(command)} 连续 ${seconds}s 没有任何输出，已判定为网络阻塞并中止` +
            (tail.length ? `\n\n最后的输出：\n${tail.slice(-5).join('\n')}` : ''),
        )
        err.reason = 'network-stalled'
        err.lastOutput = tail.slice(-5)
        reject(err)
      }, idleTimeout)
      if (typeof idleTimer.unref === 'function') idleTimer.unref()
    }

    const tail = []
    const remember = line => {
      tail.push(line)
      if (tail.length > tailLimit) tail.shift()
      if (typeof options.onLine === 'function') options.onLine(line)
      armIdle()
    }
    streamLines(child.stdout, remember)
    streamLines(child.stderr, remember)

    const timer = setTimeout(() => {
      bail(new Error(`${path.basename(command)} 超时（${Math.round(timeout / 1000)}s）`))
    }, timeout)
    if (typeof timer.unref === 'function') timer.unref()

    armIdle()

    if (signal) {
      if (signal.aborted) {
        onAbort()
        return
      }
      if (typeof signal.addEventListener === 'function') signal.addEventListener('abort', onAbort)
    }

    child.on('error', err => {
      bail(new Error(`无法执行 ${path.basename(command)}：${err && err.message ? err.message : err}`))
    })
    child.on('close', code => {
      if (settled) return
      settled = true
      clearTimeout(timer)
      if (idleTimer) clearTimeout(idleTimer)
      if (signal && typeof signal.removeEventListener === 'function') {
        signal.removeEventListener('abort', onAbort)
      }
      if (code === 0) {
        resolve({ code, tail })
        return
      }
      reject(
        new Error(
          `${path.basename(command)} ${args[0] || ''} 失败（退出码 ${code}）：\n${tail.join('\n')}`,
        ),
      )
    })
  })
}

function readDepLock(sources, target) {
  const file = path.join(sources, resolveTarget(target).lock || 'requirements.lock')
  try {
    return fs.readFileSync(file, 'utf8')
  } catch {
    return ''
  }
}

function pipInstallArgs(vpython, sources, indexUrl, target = 'core', policy = null) {
  const manifestPath = path.join(sources, resolveTarget(target).manifest)
  const lockPath = path.join(sources, resolveTarget(target).lock || 'requirements.lock')
  const effectivePolicy = policy || { ok: true, requireHashes: false }
  const useLock = effectivePolicy.requireHashes && fs.existsSync(lockPath)
  const sourcePath = useLock ? lockPath : manifestPath
  return [
    'pip',
    'install',
    '--python',
    vpython,
    ...depLock.supplyChainArgs(effectivePolicy, sourcePath, indexUrl),
  ]
}

function indexCandidates(explicitIndexUrl) {
  const explicit = String(explicitIndexUrl || '').trim()
  if (explicit) return [explicit]
  return [...PIP_INDEX_MIRRORS.map(entry => entry.url), '']
}

function uvEnv(userDataPath, target = 'core') {
  return { UV_PYTHON_INSTALL_DIR: path.join(runtimeRoot(userDataPath, target), 'python') }
}

function sleepSync(ms) {
  if (!ms || ms <= 0) return
  const wait = new Int32Array(new SharedArrayBuffer(4))
  Atomics.wait(wait, 0, 0, ms)
}

function removeVenv(userDataPath, target = 'core', options = {}) {
  const spec = resolveTarget(target)
  const dir = venvDir(userDataPath, spec.id)
  if (!fs.existsSync(dir)) return dir
  const rm = options.rm || (p => fs.rmSync(p, { recursive: true, force: true }))
  const rename = options.rename || fs.renameSync
  const retries = options.retries === undefined ? 5 : options.retries
  const delay = options.retryDelayMs === undefined ? 400 : options.retryDelayMs
  let lastErr = null
  for (let attempt = 0; attempt < retries; attempt++) {
    try {
      rm(dir)
      return dir
    } catch (err) {
      lastErr = err
      sleepSync(delay)
    }
  }

  const stamp = `${Date.now()}-${crypto.randomBytes(3).toString('hex')}`
  const stale = `${dir}.stale-${stamp}`
  try {
    rename(dir, stale)
    if (typeof options.onFallback === 'function') {
      options.onFallback({ from: dir, to: dir, moved: stale })
    }
    return dir
  } catch (renameErr) {
    lastErr = renameErr
  }

  const fallback = path.join(runtimeRoot(userDataPath, spec.id), `venv-${stamp}`)
  try {
    writeVenvPointer(userDataPath, spec.id, fallback)
  } catch (err) {
    throw new Error(
      `无法清理旧的${spec.label}环境（${dir}）：${lastErr && lastErr.message ? lastErr.message : lastErr}\n` +
        `也无法切换到新目录（${fallback}）：${err && err.message ? err.message : err}\n` +
        '通常是某个进程仍在占用该目录（安全软件扫描、上次没退干净的 core/引擎）。' +
        '请关闭占用该目录的程序或在安全软件中放行它后重试；重启电脑也能解决。',
    )
  }
  if (typeof options.onFallback === 'function') {
    options.onFallback({ from: dir, to: fallback, moved: '' })
  }
  return fallback
}

async function ensureRuntime(options = {}) {
  const target = resolveTarget(options.target)
  const userDataPath = String(options.userDataPath || '')
  if (!userDataPath) throw new Error('ensureRuntime 需要 userDataPath')

  const sources =
    options.sources !== undefined ? options.sources : sourcesFor(target.id, options.resourcesPath)
  if (!sources) {
    throw new Error(
      `安装包内缺少 ${target.sourcesDir} 源码（resources/${target.sourcesDir}），` +
        `无法准备${target.label}环境。这是安装包不完整，请重新安装。`,
    )
  }

  const onStage = typeof options.onStage === 'function' ? options.onStage : () => {}
  let vpython = venvPython(userDataPath, target.id)
  const indexUrl = String(options.indexUrl || process.env.CHIRON_PIP_INDEX_URL || '').trim()
  const fingerprint = dependencyFingerprint(sources, target.id)

  const stages = []
  const stage = (id, message) => {
    stages.push(id)
    onStage({ stage: id, message, target: target.id, targetLabel: target.label })
  }

  onStage({
    stage: INSTALL_STAGES.probing,
    message: `检查${target.label}环境`,
    target: target.id,
    targetLabel: target.label,
  })

  const assetRoot = assetRootFor(options, sources)

  const binding = rebindVenvBinding({ userDataPath, target: target.id, resourcesPath: assetRoot })
  const notice = typeof options.onLine === 'function' ? options.onLine : () => {}
  if (binding.rebound) {
    notice(
      `${target.label}环境的 Python 绑定已失效（原指向 ${binding.from}），` +
        `改绑到安装包自带的 ${binding.to}` +
        (binding.relinked && binding.relinked.length ? `，重建解释器链接 ${binding.relinked.length} 个` : ''),
    )
  }

  let probeNote = ''
  let trySync = false
  if (!options.force && fs.existsSync(vpython)) {
    const current = inspectRuntime({ ...options, target: target.id, userDataPath, sources })
    if (current.ready) {
      if (!readManifest(userDataPath, target.id)) {
        writeManifest(userDataPath, { dependencyFingerprint: fingerprint }, target.id)
      }
      onStage({
        stage: INSTALL_STAGES.ready,
        message: `${target.label}环境就绪`,
        target: target.id,
        targetLabel: target.label,
      })
      return {
        ok: true,
        venvPython: vpython,
        target: target.id,
        reinstalled: false,
        repaired: false,
        stages: [INSTALL_STAGES.ready],
      }
    }
    probeNote = `（原状态：${current.message}）`
    const manifest = readManifest(userDataPath, target.id)
    trySync = Boolean(manifest && fingerprint && manifest.dependencyFingerprint === fingerprint)
    if (binding.reason === 'version-mismatch') {
      probeNote = `（${binding.message}）`
      trySync = false
    }
    if (!trySync && binding.reason !== 'version-mismatch') probeNote += '，依赖声明已变更或无安装记录，将重建'
  }

  const uv =
    options.uvPath !== undefined && options.uvPath
      ? String(options.uvPath)
      : resolveUv(userDataPath, assetRoot)
  if (!uv) {
    throw new Error(
      `安装包内缺少 uv（resources/uv），无法准备${target.label}环境。这是安装包不完整，请重新安装。`,
    )
  }
  const uvPath = uv

  const runUv = (args, timeout, label) =>
    runCommand(uvPath, args, {
      timeout,
      spawn: options.spawn,
      onLine: options.onLine,
      env: uvEnv(userDataPath, target.id),
      signal: options.signal,
      idleTimeout: options.idleTimeout,
    }).catch(err => {
      err.message = `${label}失败：${err.message}`
      throw err
    })

  const installWithSources = async (label, timeout) => {
    const lockText = readDepLock(sources, target.id)
    const policy = depLock.installPolicy({
      lockText,
      allowUnpinned: String(process.env.CHIRON_ALLOW_UNPINNED_DEPS || '') === '1',
    })
    if (!policy.ok) {
      throw new Error(`${target.label} 依赖安装被拒绝：${policy.message}`)
    }
    if (policy.unpinned) {
      notice(`[runtime] ${label}：${policy.message}`)
    }

    const candidates = indexCandidates(indexUrl).filter(candidate => {
      if (!candidate) return true
      const verdict = depLock.approvedIndexUrl(candidate)
      if (!verdict.ok) {
        notice(`[runtime] 跳过未批准的依赖源（${verdict.reason}）：${candidate}`)
        return false
      }
      return true
    })
    if (candidates.length === 0) {
      throw new Error(`${target.label} 没有可用的依赖源（全部未通过批准名单）`)
    }

    const tried = []
    let lastError = null
    for (const candidate of candidates) {
      const sourceName = candidate ? (PIP_INDEX_MIRRORS.find(m => m.url === candidate)?.label || candidate) : '官方源'
      tried.push(sourceName)
      try {
        if (candidate) {
          notice(`[runtime] ${label}使用源：${sourceName}`)
        } else {
          notice(`[runtime] ${label}使用源：PyPI 官方`)
        }
        await runUv(pipInstallArgs(vpython, sources, candidate, target.id, policy), timeout, label)
        return
      } catch (err) {
        lastError = err
        if (options.signal && options.signal.aborted) throw err
      }
    }
    const err = lastError || new Error(`${label}失败`)
    err.message = `${err.message}\n已尝试的依赖源：${tried.join(' → ')}`
    throw err
  }

  if (trySync) {
    stage(INSTALL_STAGES.syncingDeps, `同步${target.label}依赖${probeNote}`)
    try {
      await installWithSources('同步依赖', INSTALL_TIMEOUT_MS)
      stage(INSTALL_STAGES.verifying, `验证${target.label}环境`)
      const afterSync = inspectRuntime({ ...options, target: target.id, userDataPath, sources })
      if (afterSync.ready) {
        writeManifest(userDataPath, { dependencyFingerprint: fingerprint }, target.id)
        stage(INSTALL_STAGES.ready, `${target.label}环境就绪`)
        return {
          ok: true,
          venvPython: vpython,
          target: target.id,
          reinstalled: false,
          repaired: true,
          stages,
        }
      }
      probeNote = `（同步后仍不可用：${afterSync.message}）`
    } catch {
      probeNote = '（增量同步失败）'
    }
  }

  const activeVenv = removeVenv(userDataPath, target.id, {
    onFallback: info => {
      notice(
        `[runtime] 旧${target.label}环境无法删除（${info.from}），` +
          (info.moved
            ? `已移动到 ${info.moved}`
            : `已切换到新目录 ${info.to}；旧目录会在重启后可清理`),
      )
    },
  })
  if (activeVenv !== venvDir(userDataPath, target.id)) {
    try {
      writeVenvPointer(userDataPath, target.id, activeVenv)
    } catch {
    }
  }
  vpython = venvPython(userDataPath, target.id)

  const bundled = bundledPython(assetRoot)
  const pythonArg =
    options.pythonPath !== undefined && options.pythonPath
      ? String(options.pythonPath)
      : bundled || RUNTIME_PYTHON_VERSION

  if (!options.pythonPath && !bundled) {
    throw new Error(
      `安装包内缺少 Python 运行时（resources/python-runtime/${platformKey()}）。` +
        '这是安装包不完整，请重新安装。',
    )
  }

  stage(
    INSTALL_STAGES.creatingVenv,
    `为${target.label}创建 Python ${RUNTIME_PYTHON_VERSION} 环境${probeNote}`,
  )
  await runUv(
    [
      'venv',
      '--python',
      pythonArg,
      '--python-preference',
      'only-managed',
      venvDir(userDataPath, target.id),
    ],
    VENV_TIMEOUT_MS,
    '创建 Python 环境',
  )

  if (!fs.existsSync(vpython)) {
    throw new Error(`uv 报告建好了环境，但找不到解释器 ${vpython}。请重试；若反复出现请反馈此日志。`)
  }

  stage(INSTALL_STAGES.installingDeps, `安装${target.label}依赖`)
  await installWithSources('安装依赖', INSTALL_TIMEOUT_MS)

  stage(INSTALL_STAGES.verifying, `验证${target.label}环境`)
  const verified = inspectRuntime({ ...options, target: target.id, userDataPath, sources })
  if (!verified.ready) {
    throw new Error(
      `依赖装完了，但${target.label}仍无法导入：${verified.message}\n` +
        `这通常意味着 ${target.manifest} 里少了某个包。请把这段信息连同日志一起反馈。`,
    )
  }

  writeManifest(userDataPath, { dependencyFingerprint: fingerprint }, target.id)
  stage(INSTALL_STAGES.ready, `${target.label}环境就绪`)
  return {
    ok: true,
    venvPython: vpython,
    target: target.id,
    reinstalled: true,
    repaired: false,
    stages,
  }
}

module.exports = {
  RUNTIME_PYTHON_VERSION,
  INSTALL_STAGES,
  RUNTIME_TARGETS,
  resolveTarget,
  runtimeRoot,
  venvDir,
  venvPointerPath,
  readVenvPointer,
  writeVenvPointer,
  removeVenv,
  venvPython,
  manifestPath,
  dependencyFingerprint,
  readManifest,
  writeManifest,
  downloadedUv,
  resolveUv,
  bundledPython,
  bundledRuntime,
  readVenvCfg,
  rebindVenvBinding,
  sourcesFor,
  coreSources,
  inspectRuntime,
  ensureRuntime,
  _internal: {
    runCommand,
    pipInstallArgs,
    readDepLock,
    indexCandidates,
    homeForRuntime,
    interpreterUnderHome,
    minorVersion,
    relinkPosixInterpreter,
    assetRootFor,
  },
}
