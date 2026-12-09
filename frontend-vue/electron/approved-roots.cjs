const crypto = require('node:crypto')
const fs = require('node:fs')
const path = require('node:path')

const STATE_FILE = 'approved-roots.json'
const MAX_ROOTS = 64

function stripWindowsVerbatim(p) {
  const value = String(p || '')
  if (value.startsWith('\\\\?\\UNC\\')) return '\\\\' + value.slice(8)
  if (value.startsWith('\\\\?\\') || value.startsWith('\\\\.\\')) return value.slice(4)
  return value
}

function canonicalizeDir(input) {
  const raw = stripWindowsVerbatim(String(input || '').trim())
  if (!raw) return ''
  try {
    return stripWindowsVerbatim(fs.realpathSync.native(raw))
  } catch {
    return stripWindowsVerbatim(path.resolve(raw))
  }
}

function compareKey(p) {
  const value = stripWindowsVerbatim(String(p || '')).replace(/\\/g, '/').replace(/\/+$/, '')
  if (!value) return ''
  return process.platform === 'win32' || process.platform === 'darwin' ? value.toLowerCase() : value
}

function isWithin(root, target) {
  const r = compareKey(root)
  const t = compareKey(target)
  if (!r || !t) return false
  if (t === r) return true
  return t.startsWith(`${r}/`)
}

function isUncPath(p) {
  const value = stripWindowsVerbatim(String(p || '').trim())
  return value.startsWith('\\\\') || value.startsWith('//')
}

function screenRootCandidate(input, options = {}) {
  const platform = options.platform || process.platform
  const raw = String(input || '').trim()
  if (!raw) return { ok: false, reason: 'empty-root', message: '项目根为空' }
  if (isUncPath(raw)) {
    return { ok: false, reason: 'unc-root', message: '不接受 UNC / 网络共享作为项目根' }
  }
  if (!path.isAbsolute(raw)) return { ok: false, reason: 'root-not-absolute', message: '项目根必须是绝对路径' }
  const canonical = canonicalizeDir(raw)
  if (!canonical) return { ok: false, reason: 'empty-root', message: '项目根为空' }
  let st
  try {
    st = fs.statSync(canonical)
  } catch {
    return { ok: false, reason: 'root-missing', message: '项目根不存在' }
  }
  if (!st.isDirectory()) return { ok: false, reason: 'root-not-dir', message: '项目根不是目录' }
  const parsed = path.parse(canonical)
  if (compareKey(parsed.root) === compareKey(canonical) || canonical === parsed.root) {
    return { ok: false, reason: 'root-too-broad', message: '项目根不能是盘根或文件系统根' }
  }
  if (platform === 'win32' && canonical.length <= 3) {
    return { ok: false, reason: 'root-too-broad', message: '项目根不能是盘根' }
  }
  return { ok: true, root: canonical }
}

function createApprovedRoots(options = {}) {
  const dir = String(options.dir || '').trim()
  const log = typeof options.log === 'function' ? options.log : () => {}
  const file = path.join(dir, options.file || STATE_FILE)
  let roots = null

  function load() {
    if (roots) return roots
    roots = []
    try {
      const raw = JSON.parse(fs.readFileSync(file, 'utf8'))
      const list = Array.isArray(raw?.roots) ? raw.roots : []
      roots = list
        .filter(item => item && typeof item.root === 'string')
        .map(item => ({ root: item.root, addedAt: Number(item.addedAt) || 0 }))
        .filter(item => isAbsoluteRoot(item.root))
        .slice(0, MAX_ROOTS)
    } catch {
      roots = []
    }
    return roots
  }

  function isAbsoluteRoot(root) {
    return Boolean(root) && path.isAbsolute(root) && !isUncPath(root)
  }

  function persist() {
    if (!dir) return false
    try {
      fs.mkdirSync(dir, { recursive: true })
      const tmp = `${file}.tmp-${process.pid}-${crypto.randomUUID()}`
      fs.writeFileSync(tmp, JSON.stringify({ version: 1, roots: load() }, null, 2), { mode: 0o600 })
      fs.renameSync(tmp, file)
      return true
    } catch (err) {
      log('warn', `批准根持久化失败：${err?.message || err}`)
      return false
    }
  }

  return {
    list() {
      return load().map(item => item.root)
    },
    grant(candidate) {
      const screened = screenRootCandidate(candidate)
      if (!screened.ok) {
        const err = new Error(screened.message)
        err.reason = screened.reason
        throw err
      }
      const entries = load()
      if (!entries.some(item => compareKey(item.root) === compareKey(screened.root))) {
        if (entries.length >= MAX_ROOTS) throw new Error('批准的项目根过多')
        entries.push({ root: screened.root, addedAt: Date.now() })
        persist()
      }
      return screened.root
    },
    revoke(candidate) {
      const key = compareKey(canonicalizeDir(candidate) || candidate)
      const entries = load()
      const next = entries.filter(item => compareKey(item.root) !== key)
      if (next.length === entries.length) return false
      roots = next
      persist()
      return true
    },
    covers(target) {
      const canonical = canonicalizeDir(target)
      if (!canonical) return false
      return load().some(item => isWithin(item.root, canonical))
    },
    rootFor(target) {
      const canonical = canonicalizeDir(target)
      if (!canonical) return null
      const hit = load().find(item => isWithin(item.root, canonical))
      return hit ? hit.root : null
    },
  }
}

module.exports = {
  STATE_FILE,
  canonicalizeDir,
  compareKey,
  isWithin,
  isUncPath,
  stripWindowsVerbatim,
  screenRootCandidate,
  createApprovedRoots,
}
