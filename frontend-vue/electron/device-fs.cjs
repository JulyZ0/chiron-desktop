'use strict'

const fs = require('node:fs')
const fsp = fs.promises
const os = require('node:os')
const path = require('node:path')
const crypto = require('node:crypto')
const { spawn } = require('node:child_process')
const { killProcessTree, killOptions } = require('./proc-tree.cjs')
const { handleBrowserOp } = require('./device-browser.cjs')

const { isWithin, isUncPath, stripWindowsVerbatim } = require('./approved-roots.cjs')
const {
  buildDeviceProof,
  ensureDeviceIdentity,
} = require('./device-identity.cjs')

const MAX_READ_BYTES = 8 << 20
const MAX_LIST_ENTRIES = 500
const MAX_MIRROR_FILES = 5000
const MAX_MIRROR_BYTES = 200 * 1024 * 1024
const MAX_GIT_OUTPUT = 8 << 20
const GIT_TIMEOUT_MS = 30000
const RECONNECT_MS = 3000
const RECONNECT_MAX_MS = 30000
const TICKET_PATH = '/v1/device-fs/ticket'
const WS_CLOSE_UNAUTHORIZED = 4401
const WS_CLOSE_FORBIDDEN = 4403
const WS_OPEN = 1
const NOISE_DIRS = new Set([
  'node_modules', 'dist', 'build', 'target', '__pycache__', 'vendor', '.next', 'coverage',
])

const DEVICE_OPS = new Set([
  'canonicalize', 'stat', 'list', 'read', 'mkdir', 'remove', 'rename', 'git', 'hash', 'walk', 'write',
])

const GIT_NULL = process.platform === 'win32' ? 'NUL' : os.devNull
const DEVICE_GIT_SAFE_CONFIG = [
  ['core.hooksPath', GIT_NULL],
  ['core.fsmonitor', 'false'],
  ['core.pager', 'cat'],
  ['core.quotepath', 'false'],
  ['core.alternateRefsCommand', ''],
  ['credential.helper', ''],
  ['diff.external', ''],
  ['commit.gpgSign', 'false'],
  ['tag.gpgSign', 'false'],
  ['log.showSignature', 'false'],
  ['gpg.program', ''],
  ['core.sshCommand', ''],
  ['core.gitProxy', ''],
  ['core.askPass', ''],
  ['protocol.allow', 'never'],
  ['protocol.file.allow', 'never'],
  ['protocol.ext.allow', 'never'],
]
const DEVICE_GIT_SERVER_PREFIX = [
  '--no-optional-locks',
  '-c', 'core.quotepath=false',
  '-c', 'core.fsmonitor=false',
  '-c', 'core.alternateRefsCommand=',
  '-c', 'diff.external=',
  '-c', 'core.pager=cat',
]
const DEVICE_GIT_COMMANDS = new Map([
  ['rev-parse', [
    ['rev-parse', '--is-inside-work-tree'],
    ['rev-parse', '--show-toplevel'],
    ['rev-parse', '--short', 'HEAD'],
    ['rev-parse', '--short=8', 'HEAD'],
    ['rev-parse', '--abbrev-ref', 'HEAD'],
  ]],
  ['status', [
    ['status', '--porcelain=v1', '-z'],
    ['status', '--porcelain=v1', '-z', '--untracked-files=normal'],
  ]],
  ['symbolic-ref', [['symbolic-ref', '--short', '-q', 'HEAD']]],
  ['init', [['init', '-q']]],
])
const DEVICE_GIT_ENV_KEYS = new Set([
  'PATH', 'PATHEXT', 'SYSTEMROOT', 'SYSTEMDRIVE', 'WINDIR', 'COMSPEC', 'TEMP', 'TMP', 'TMPDIR',
])

function isMirrorSecretFile(name) {
  const lower = name.toLowerCase()
  return lower === '.env' || lower.startsWith('.env.') || lower === '.npmrc' ||
    lower === '.netrc' || lower.startsWith('id_rsa') || lower.startsWith('id_ed25519') ||
    lower.startsWith('id_ecdsa') || lower.startsWith('id_dsa') || lower.startsWith('credentials') ||
    /\.(pem|key|p12|pfx|keystore|jks|ppk|kdbx)$/.test(lower)
}

function canonicalRootKey(input) {
  let p = String(input || '').trim()
  if (!p) return ''
  try {
    p = fs.realpathSync.native(p)
  } catch {
    p = path.resolve(p)
  }
  p = stripWindowsVerbatim(p)
  const isUnc = p.startsWith('\\\\') || p.startsWith('//')
  let q = p.replace(/\\/g, '/')
  q = path.posix.normalize(q)
  if (isUnc && !q.startsWith('//')) q = '/' + q
  if (process.platform === 'win32' || process.platform === 'darwin') q = q.toLowerCase()
  return q
}

function realpathStrict(p) {
  try {
    return stripWindowsVerbatim(fs.realpathSync.native(p))
  } catch {
    return ''
  }
}

function canonicalCandidate(input) {
  const raw = stripWindowsVerbatim(String(input || '').trim())
  if (!raw || !path.isAbsolute(raw)) return null
  let probe = path.resolve(raw)
  const tail = []
  let base = realpathStrict(probe)
  while (!base) {
    const parent = path.dirname(probe)
    if (parent === probe) return null
    tail.unshift(path.basename(probe))
    probe = parent
    base = realpathStrict(probe)
  }
  for (const segment of tail) {
    if (!segment || segment === '.' || segment === '..' || path.isAbsolute(segment)) return null
  }
  return { path: tail.length ? path.join(base, ...tail) : base }
}

function resolveInsideRoot(root, target) {
  const rawTarget = stripWindowsVerbatim(String(target || '').trim())
  if (!rawTarget || !path.isAbsolute(rawTarget)) return null
  if (isUncPath(rawTarget) || isUncPath(String(root || ''))) return null

  const rootCandidate = canonicalCandidate(root)
  if (!rootCandidate) return null
  let rootStat = null
  try {
    rootStat = fs.statSync(rootCandidate.path)
  } catch {
    rootStat = null
  }
  if (rootStat && !rootStat.isDirectory()) return null
  const targetCandidate = canonicalCandidate(rawTarget)
  if (!targetCandidate) return null
  return isWithin(rootCandidate.path, targetCandidate.path) ? targetCandidate.path : null
}

function ensureInside(root, target) {
  return resolveInsideRoot(root, target)
}


function sameArgs(left, right) {
  return left.length === right.length && left.every((value, index) => value === right[index])
}

function validateDeviceGitArgs(args) {
  if (!Array.isArray(args) || args.length === 0 || args.length > 64) {
    throw new Error('invalid git args')
  }
  if (args.some(arg => typeof arg !== 'string' || arg.length > 2048 || arg.includes('\u0000'))) {
    throw new Error('invalid git args')
  }
  const commandArgs = sameArgs(args.slice(0, DEVICE_GIT_SERVER_PREFIX.length), DEVICE_GIT_SERVER_PREFIX)
    ? args.slice(DEVICE_GIT_SERVER_PREFIX.length)
    : args
  const shapes = DEVICE_GIT_COMMANDS.get(commandArgs[0])
  if (!shapes || !shapes.some(shape => sameArgs(commandArgs, shape))) {
    throw new Error('invalid git args: disallowed git command or option')
  }
  return commandArgs
}

function deviceGitEnvironment() {
  const env = {}
  for (const [key, value] of Object.entries(process.env)) {
    if (DEVICE_GIT_ENV_KEYS.has(key.toUpperCase())) env[key] = value
  }
  return {
    ...env,
    GIT_CONFIG_NOSYSTEM: '1',
    GIT_CONFIG_GLOBAL: GIT_NULL,
    GIT_TERMINAL_PROMPT: '0',
    GIT_PAGER: 'cat',
    PAGER: 'cat',
    GIT_OPTIONAL_LOCKS: '0',
    GIT_ALLOW_PROTOCOL: '',
    GIT_PROTOCOL_FROM_USER: '0',
    LC_ALL: 'C',
    LANG: 'C',
  }
}

function deviceGitPrefix() {
  const prefix = ['--no-pager', '--no-optional-locks']
  for (const [key, value] of DEVICE_GIT_SAFE_CONFIG) prefix.push('-c', `${key}=${value}`)
  return prefix
}

function deviceGitConfigOverrides(stdout) {
  const filters = new Set()
  const diffDrivers = new Set()
  const aliases = new Set()
  const pagers = new Set()
  for (const entry of stdout.split('\0')) {
    if (!entry) continue
    const separator = entry.indexOf('\n')
    if (separator <= 0) throw new Error('malformed git configuration listing')
    const key = entry.slice(0, separator)
    const lowered = key.toLowerCase()
    const attribute = lowered.slice(lowered.lastIndexOf('.') + 1)
    if (lowered.startsWith('filter.') && ['clean', 'smudge', 'process'].includes(attribute)) {
      const driver = key.slice('filter.'.length, -(attribute.length + 1))
      if (!driver) throw new Error('malformed git filter configuration')
      filters.add(driver)
    } else if (lowered.startsWith('diff.') && ['textconv', 'command'].includes(attribute)) {
      const driver = key.slice('diff.'.length, -(attribute.length + 1))
      if (!driver) throw new Error('malformed git diff configuration')
      diffDrivers.add(driver)
    } else if (lowered.startsWith('alias.') && lowered.length > 'alias.'.length) {
      const name = key.slice('alias.'.length)
      if (!name) throw new Error('malformed git alias configuration')
      aliases.add(name)
    } else if (lowered.startsWith('pager.') && lowered.length > 'pager.'.length) {
      const name = key.slice('pager.'.length)
      if (!name) throw new Error('malformed git pager configuration')
      pagers.add(name)
    }
  }
  const overrides = []
  for (const driver of [...filters].sort()) {
    for (const attribute of ['clean', 'smudge', 'process']) {
      overrides.push('-c', `filter.${driver}.${attribute}=`)
    }
    overrides.push('-c', `filter.${driver}.required=false`)
  }
  for (const driver of [...diffDrivers].sort()) {
    overrides.push('-c', `diff.${driver}.textconv=`, '-c', `diff.${driver}.command=`)
  }
  for (const name of [...aliases].sort()) overrides.push('-c', `alias.${name}=`)
  for (const name of [...pagers].sort()) overrides.push('-c', `pager.${name}=cat`)
  return overrides
}

async function ensureRootApproved(msg, deps = {}) {
  const check = typeof deps.isRootGranted === 'function' ? deps.isRootGranted : null
  if (!check) return
  const op = String((msg && msg.op) || '')
  const candidates = []
  if (msg && msg.root) candidates.push(String(msg.root))
  if (op === 'canonicalize' && msg && msg.path) candidates.push(String(msg.path))
  for (const candidate of candidates) {
    if (check(candidate)) continue
    let approved = false
    if (typeof deps.requestRootApproval === 'function') {
      try {
        approved = Boolean(await deps.requestRootApproval({
          root: candidate,
          op,
          path: String((msg && msg.path) || ''),
        }))
      } catch {
        approved = false
      }
    }
    if (!approved || !check(candidate)) throw new Error('root not granted')
  }
}

async function handleBrowserMessage(msg, deps = {}) {
  let request
  try {
    const raw = Buffer.from(String((msg && msg.data_b64) || ''), 'base64').toString('utf8')
    request = JSON.parse(raw)
  } catch (err) {
    throw new Error(`invalid browser payload: ${String((err && err.message) || err)}`)
  }
  return handleBrowserOp(request, deps)
}

let activeBrowserView = null

function setActiveBrowserView(view) {
  activeBrowserView = view
}

function getActiveBrowserView() {
  return activeBrowserView
}

async function handleDeviceOp(msg, deps = {}) {
  const op = String((msg && msg.op) || '')
  if (!DEVICE_OPS.has(op)) throw new Error(`unsupported op: ${op}`)
  await ensureRootApproved(msg, deps)
  const rawPath = String((msg && msg.path) || '').trim()
  if (op === 'canonicalize') {
    if (!rawPath || !path.isAbsolute(rawPath)) throw new Error('path must be absolute')
    if (isUncPath(rawPath)) throw new Error('unc path rejected')
    const clean = realpathStrict(rawPath) || stripWindowsVerbatim(path.resolve(rawPath))
    let st = null
    try {
      st = await fsp.stat(clean)
    } catch {
    }
    return {
      clean_path: clean,
      root_key: canonicalRootKey(clean),
      exists: Boolean(st),
      is_dir: Boolean(st && st.isDirectory()),
    }
  }

  const root = String((msg && msg.root) || '')
  const abs = ensureInside(root, rawPath)
  if (!abs) throw new Error('path outside project root')

  if (op === 'stat') {
    const st = await fsp.stat(abs)
    return {
      stat: {
        size: st.size,
        is_dir: st.isDirectory(),
        mode: st.isFile() ? 'regular' : st.isDirectory() ? 'dir' : 'other',
      },
      is_dir: st.isDirectory(),
    }
  }

  if (op === 'list') {
    const entries = await fsp.readdir(abs, { withFileTypes: true })
    const truncated = entries.length > MAX_LIST_ENTRIES
    const list = entries.slice(0, MAX_LIST_ENTRIES).map(e => ({
      name: e.name,
      is_dir: e.isDirectory(),
      size: 0,
    }))
    return { entries: list, truncated }
  }

  if (op === 'read') {
    const max = Math.max(1, Math.min(Number(msg.max_bytes) || 65536, MAX_READ_BYTES))
    const offset = Math.max(0, Number(msg.offset) || 0)
    const fh = await fsp.open(abs, 'r')
    try {
      const buf = Buffer.alloc(max + 1)
      const { bytesRead } = await fh.read(buf, 0, max + 1, offset)
      const truncated = bytesRead > max
      const data = buf.subarray(0, Math.min(bytesRead, max))
      return { data_b64: data.toString('base64'), truncated }
    } finally {
      await fh.close()
    }
  }

  if (op === 'mkdir') {
    await fsp.mkdir(abs, { recursive: true })
    return {}
  }

  if (op === 'remove') {
    let st = null
    try {
      st = await fsp.lstat(abs)
    } catch (err) {
      if (err && err.code === 'ENOENT') return {}
      throw err
    }
    const expected = String(msg.expected_hash || '').toLowerCase()
    if (expected && !st.isDirectory()) {
      const current = await sha256File(abs)
      if (current !== expected) throw new Error('conflict')
    }
    if (st.isDirectory()) {
      await fsp.rm(abs, { recursive: true, force: true })
    } else {
      await fsp.unlink(abs)
    }
    return {}
  }

  if (op === 'rename') {
    const to = ensureInside(root, String(msg.to || ''))
    if (!to) throw new Error('path outside project root')
    await fsp.rename(abs, to)
    return {}
  }

  if (op === 'git') {
    const args = Array.isArray(msg.args) ? msg.args : []
    validateDeviceGitArgs(args)
    const timeout = Math.max(1000, Math.min(Number(msg.timeout_ms) || GIT_TIMEOUT_MS, 120000))
    return await runDeviceGit(abs, args, timeout)
  }

  if (op === 'hash') {
    return { hash: await sha256File(abs) }
  }

  if (op === 'walk') {
    const rootAbs = realpathStrict(root)
    if (!rootAbs) throw new Error('path outside project root')
    const files = []
    let bytes = 0
    let truncated = false
    const stack = ['']
    while (stack.length) {
      const rel = stack.pop()
      const dirAbs = rel ? path.join(rootAbs, rel) : rootAbs
      let entries
      try {
        entries = await fsp.readdir(dirAbs, { withFileTypes: true })
      } catch {
        continue
      }
      for (const e of entries) {
        if (e.name === '.git' || (e.isDirectory() && e.name === '.ssh') ||
          (!e.isDirectory() && isMirrorSecretFile(e.name))) continue
        const childRel = rel ? `${rel}/${e.name}` : e.name
        if (e.isDirectory()) {
          if (NOISE_DIRS.has(e.name)) continue
          stack.push(childRel)
          continue
        }
        if (!e.isFile()) continue
        let st
        try {
          st = await fsp.stat(path.join(rootAbs, childRel))
        } catch {
          continue
        }
        bytes += st.size
        if (files.length >= MAX_MIRROR_FILES || bytes > MAX_MIRROR_BYTES) {
          truncated = true
          break
        }
        files.push({ name: childRel, is_dir: false, size: st.size })
      }
      if (truncated) break
    }
    return { entries: files, truncated }
  }

  if (op === 'write') {
    const data = Buffer.from(String(msg.data_b64 || ''), 'base64')
    const expected = String(msg.expected_hash || '').toLowerCase()
    const existingHash = await sha256FileOrEmpty(abs)
    if (expected && existingHash && existingHash !== expected) {
      throw new Error('conflict')
    }
    if (expected && !existingHash) {
      throw new Error('conflict')
    }
    await fsp.mkdir(path.dirname(abs), { recursive: true })
    const tmp = `${abs}.chiron-tmp-${process.pid}-${Date.now()}`
    await fsp.writeFile(tmp, data)
    await fsp.rename(tmp, abs)
    return { hash: await sha256File(abs) }
  }

  throw new Error(`unsupported op: ${op}`)
}

async function sha256FileOrEmpty(abs) {
  try {
    return await sha256File(abs)
  } catch (err) {
    if (err && err.code === 'ENOENT') return ''
    throw err
  }
}

async function sha256File(abs) {
  return new Promise((resolve, reject) => {
    const h = crypto.createHash('sha256')
    const stream = fs.createReadStream(abs)
    stream.on('data', chunk => h.update(chunk))
    stream.on('error', reject)
    stream.on('end', () => resolve(h.digest('hex')))
  })
}

function runGitProcess(cwd, args, timeoutMs, spawnGit) {
  return new Promise(resolve => {
    let child
    try {
      const env = deviceGitEnvironment()
      env.GIT_CEILING_DIRECTORIES = path.dirname(path.resolve(cwd))
      child = spawnGit('git', args, {
        cwd,
        windowsHide: true,
        stdio: ['ignore', 'pipe', 'pipe'],
        env,
        ...killOptions(),
      })
    } catch (err) {
      const missing = err && err.code === 'ENOENT'
      resolve({
        code: missing ? 127 : -1,
        stdout: '',
        stderr: missing ? 'git not found' : String(err.message || err),
        truncated: false,
      })
      return
    }
    let stdout = []
    let stderr = []
    let stdoutBytes = 0
    let stderrBytes = 0
    let truncated = false
    let done = false
    let timer = null
    const outputText = chunks => Buffer.concat(chunks).toString('utf8')
    const finish = payload => {
      if (done) return
      done = true
      if (timer) clearTimeout(timer)
      resolve({ ...payload, stdout: outputText(stdout), stderr: outputText(stderr) })
    }
    timer = setTimeout(() => {
      void killProcessTree(child, {})
      stderr.push(Buffer.from(`git timeout after ${timeoutMs}ms`))
      finish({ code: -1, truncated })
    }, timeoutMs)
    child.stdout.on('data', chunk => {
      if (stdoutBytes >= MAX_GIT_OUTPUT) {
        truncated = true
        return
      }
      const data = chunk.length > MAX_GIT_OUTPUT - stdoutBytes
        ? chunk.subarray(0, MAX_GIT_OUTPUT - stdoutBytes)
        : chunk
      stdout.push(data)
      stdoutBytes += data.length
      if (data.length < chunk.length) truncated = true
    })
    child.stderr.on('data', chunk => {
      if (stderrBytes >= 64 * 1024) return
      const data = chunk.length > 64 * 1024 - stderrBytes
        ? chunk.subarray(0, 64 * 1024 - stderrBytes)
        : chunk
      stderr.push(data)
      stderrBytes += data.length
    })
    child.on('error', err => {
      const missing = err && err.code === 'ENOENT'
      stderr.push(Buffer.from(missing ? 'git not found' : String(err.message || err)))
      finish({ code: missing ? 127 : -1 })
    })
    child.on('close', code => finish({ code: code == null ? -1 : code }))
  })
}

async function runDeviceGit(cwd, args, timeoutMs, deps = {}) {
  const commandArgs = validateDeviceGitArgs(args)
  const spawnGit = deps.spawnGit || spawn
  const prefix = deviceGitPrefix()
  const deadline = Date.now() + timeoutMs
  const probe = await runGitProcess(
    cwd,
    [...prefix, 'config', '--includes', '--null', '--list'],
    Math.min(timeoutMs, 10000),
    spawnGit,
  )
  if (probe.code === 127 && probe.stderr === 'git not found') return probe
  if (probe.code !== 0 || probe.truncated) {
    const detail = probe.stderr.trim() || `exit ${probe.code}`
    return {
      code: -1,
      stdout: '',
      stderr: `git repository configuration probe failed: ${detail}`,
      truncated: false,
    }
  }
  let overrides
  try {
    overrides = deviceGitConfigOverrides(probe.stdout)
  } catch (err) {
    return {
      code: -1,
      stdout: '',
      stderr: `git repository configuration probe failed: ${String(err.message || err)}`,
      truncated: false,
    }
  }
  return runGitProcess(
    cwd,
    [...prefix, ...overrides, ...commandArgs],
    Math.max(1, deadline - Date.now()),
    spawnGit,
  )
}

function toWsUrl(apiUrl) {
  const u = new URL(String(apiUrl || ''))
  if (u.protocol === 'https:') u.protocol = 'wss:'
  else if (u.protocol === 'http:') u.protocol = 'ws:'
  else throw new Error('unsupported api url protocol')
  u.pathname = '/ws/device-fs'
  u.search = ''
  u.hash = ''
  return u
}

async function requestDeviceTicket({
  apiUrl,
  token,
  deviceId,
  identity,
  fetchFn = globalThis.fetch,
  now = Date.now,
}) {
  let url
  try {
    url = new URL(String(apiUrl || ''))
  } catch {
    return { ok: false, message: 'invalid api url' }
  }
  if (url.protocol !== 'http:' && url.protocol !== 'https:') {
    return { ok: false, message: 'unsupported api url protocol' }
  }
  if (!identity || !identity.privateKey) {
    return { ok: false, message: 'device identity unavailable' }
  }
  if (typeof fetchFn !== 'function') {
    return { ok: false, message: 'fetch is unavailable in this runtime' }
  }
  url.pathname = TICKET_PATH
  url.search = ''
  url.hash = ''

  let proof
  try {
    proof = buildDeviceProof({ identity, deviceId, issuedAt: Number(now()) })
  } catch (err) {
    return { ok: false, message: `device proof failed: ${(err && err.message) || err}` }
  }

  let res
  try {
    res = await fetchFn(url.toString(), {
      method: 'POST',
      headers: { authorization: `Bearer ${token}`, 'content-type': 'application/json' },
      body: JSON.stringify({ device_id: deviceId, ...proof }),
    })
  } catch (err) {
    return { ok: false, message: `ticket request failed: ${(err && err.message) || err}` }
  }

  const status = Number(res && res.status)
  if (status === 401 || status === 403) {
    return { ok: false, revoked: true, message: 'device bridge unauthorized (ticket rejected)' }
  }
  if (status === 404 || status === 405 || status === 501) {
    return {
      ok: false,
      message: 'device ticket endpoint unavailable (server support required)',
    }
  }
  if (!res.ok) return { ok: false, message: `ticket endpoint returned ${status}` }

  let payload
  try {
    payload = typeof res.json === 'function' ? await res.json() : null
  } catch {
    payload = null
  }
  const ticket = String((payload && payload.ticket) || '').trim()
  if (!ticket) return { ok: false, message: 'ticket endpoint returned no ticket' }
  return { ok: true, ticket, expiresIn: Number((payload && payload.expires_in) || 0) || 0 }
}

function createDeviceFSBridge({
  app,
  readToken,
  log = () => {},
  reconnectMs = RECONNECT_MS,
  maxReconnectMs = RECONNECT_MAX_MS,
  isRootGranted = null,
  requestRootApproval = null,
  exchangeTicket = null,
  identity = null,
  fetchFn = null,
}) {
  let ws = null
  let stopped = true
  let connected = false
  let lastError = ''
  let deviceId = ''
  let timer = null
  let currentApiUrl = ''
  let seq = 0
  let dialing = false
  let backoff = 0
  let revoked = false
  let cachedIdentity = identity

  function stateFile() {
    return path.join(app.getPath('userData'), 'device-id')
  }

  function deviceIdentity() {
    if (cachedIdentity) return cachedIdentity
    cachedIdentity = ensureDeviceIdentity({
      dir: app.getPath('userData'),
      log,
    })
    return cachedIdentity
  }

  function ensureDeviceId() {
    if (deviceId) return deviceId
    try {
      const raw = fs.readFileSync(stateFile(), 'utf8').trim()
      if (raw) {
        deviceId = raw
        return deviceId
      }
    } catch {
    }
    deviceId = crypto.randomUUID()
    try {
      fs.mkdirSync(path.dirname(stateFile()), { recursive: true })
      fs.writeFileSync(stateFile(), deviceId, 'utf8')
      fs.chmodSync(stateFile(), 0o600)
    } catch (err) {
      log('warn', `device-id persist failed: ${err.message}`)
    }
    return deviceId
  }

  function schedule(delay) {
    if (stopped) return
    if (timer) return
    let wait = delay
    if (wait == null) {
      wait = Math.min(reconnectMs * Math.pow(2, Math.min(backoff, 5)), maxReconnectMs)
      backoff = Math.min(backoff + 1, 6)
    }
    timer = setTimeout(() => {
      timer = null
      void connectOnce()
    }, wait)
  }

  function sendOn(socket, payload) {
    if (!socket || socket.readyState !== WS_OPEN) return
    try {
      socket.send(payload)
    } catch (err) {
      log('warn', `device fs reply failed: ${(err && err.message) || err}`)
    }
  }

  async function connectOnce() {
    if (stopped || !currentApiUrl || dialing || revoked) return
    dialing = true
    try {
      let token = ''
      try {
        token = String((await readToken()) || '').trim()
      } catch {
        token = ''
      }
      if (stopped || !currentApiUrl) return
      if (!token) {
        lastError = 'not signed in'
        schedule(5000)
        return
      }
      let baseUrl
      try {
        baseUrl = toWsUrl(currentApiUrl)
      } catch (err) {
        lastError = err.message
        return
      }
      const id = ensureDeviceId()

      const ticketResult = exchangeTicket
        ? await exchangeTicket({
          apiUrl: currentApiUrl,
          token,
          deviceId: id,
          identity: deviceIdentity(),
        })
        : await requestDeviceTicket({
          apiUrl: currentApiUrl,
          token,
          deviceId: id,
          identity: deviceIdentity(),
          fetchFn: fetchFn || globalThis.fetch,
        })
      if (stopped) return
      if (!ticketResult || !ticketResult.ok) {
        if (ticketResult && ticketResult.revoked) {
          revoked = true
          lastError = String(ticketResult.message || 'device bridge revoked')
          log('error', `device fs bridge revoked: ${lastError}`)
          return
        }
        lastError = String((ticketResult && ticketResult.message) || 'ticket unavailable')
        log('warn', `device fs bridge ticket failed: ${lastError}`)
        schedule()
        return
      }

      const url = baseUrl
      url.searchParams.set('device_id', id)
      url.searchParams.set('ticket', String(ticketResult.ticket))

      if (typeof WebSocket !== 'function') {
        lastError = 'WebSocket is unavailable in this runtime'
        return
      }
      let socket
      try {
        socket = new WebSocket(url.toString())
      } catch (err) {
        lastError = err.message
        schedule()
        return
      }
      ws = socket
      socket.addEventListener('open', () => {
        if (ws !== socket) return
        connected = true
        lastError = ''
        backoff = 0
        log('info', `device fs bridge connected (device=${id})`)
      })
      socket.addEventListener('message', ev => {
        let msg
        try {
          msg = JSON.parse(String(ev.data))
        } catch {
          return
        }
        if (!msg || !msg.id || msg.id === 'hello') return
        const replyId = msg.id
        void (async () => {
          let payload
          try {
            const isBrowser = String((msg && msg.op) || '') === 'browser'
            const result = isBrowser
              ? await handleBrowserMessage(msg, { getView: () => getActiveBrowserView() })
              : await handleDeviceOp(msg, { isRootGranted, requestRootApproval })
            payload = JSON.stringify({ id: replyId, ok: true, ...result })
          } catch (err) {
            payload = JSON.stringify({ id: replyId, ok: false, error: String((err && err.message) || err) })
          }
          sendOn(socket, payload)
        })()
      })
      socket.addEventListener('close', event => {
        if (ws !== socket) return
        connected = false
        ws = null
        const code = Number(event && event.code)
        if (code === WS_CLOSE_UNAUTHORIZED || code === WS_CLOSE_FORBIDDEN) {
          revoked = true
          lastError = `device bridge closed by server (${code})`
          log('error', `device fs bridge revoked: ${lastError}`)
          return
        }
        if (!stopped) {
          log('warn', 'device fs bridge disconnected; retrying')
          schedule()
        }
      })
      socket.addEventListener('error', () => {
        if (ws !== socket) return
        lastError = 'websocket error'
      })
    } finally {
      dialing = false
    }
  }

  function close() {
    connected = false
    const socket = ws
    ws = null
    if (socket) {
      try {
        socket.close()
      } catch {
      }
    }
  }

  async function start(apiUrl) {
    const next = String(apiUrl || '').trim()
    if (!next) return
    if (!stopped && currentApiUrl === next && (connected || ws)) return
    stopped = false
    revoked = false
    currentApiUrl = next
    backoff = 0
    if (timer) {
      clearTimeout(timer)
      timer = null
    }
    close()
    await connectOnce()
  }

  function stop() {
    stopped = true
    backoff = 0
    if (timer) {
      clearTimeout(timer)
      timer = null
    }
    close()
    currentApiUrl = ''
  }

  function notifyTokenChanged() {
    if (stopped || !currentApiUrl) return
    revoked = false
    close()
    if (timer) {
      clearTimeout(timer)
      timer = null
    }
    void connectOnce()
  }

  function status() {
    return {
      deviceId: deviceId || null,
      connected,
      endpoint: currentApiUrl,
      lastError,
      revoked,
      seq: ++seq,
    }
  }

  return { start, stop, notifyTokenChanged, status, ensureDeviceId }
}

module.exports = {
  setActiveBrowserView,
  createDeviceFSBridge,
  handleDeviceOp,
  runDeviceGit,
  requestDeviceTicket,
  canonicalRootKey,
  ensureInside,
  resolveInsideRoot,
  toWsUrl,
  DEVICE_OPS,
  TICKET_PATH,
}
