const fs = require('node:fs')
const os = require('node:os')
const path = require('node:path')

const OWNER_GRANT = '(OI)(CI)F'

const BUILTIN_ALLOWED_PRINCIPALS = new Set(['SYSTEM', 'NT AUTHORITY\\SYSTEM', 'CREATOR OWNER'])

function currentAccount(env = process.env, userInfo = os.userInfo) {
  const domain = String(env?.USERDOMAIN || '').trim()
  const name = String(env?.USERNAME || '').trim()
  if (name) return domain ? `${domain}\\${name}` : name
  try {
    const info = userInfo()
    const fallback = String(info?.username || '').trim()
    return fallback
  } catch {
    return ''
  }
}

function buildIcaclsArgs(dir, account) {
  const grants = [account, 'SYSTEM'].filter(Boolean)
  const grantArgs = []
  for (const who of grants) grantArgs.push('/grant:r', `${who}:${OWNER_GRANT}`)
  return [
    [dir, ...grantArgs],
    [dir, '/inheritance:r'],
  ]
}

function normalizePrincipal(name) {
  return String(name || '').trim().replace(/\s+/g, ' ').toUpperCase()
}

function maskPrincipal(name) {
  const raw = String(name || '').trim()
  if (!raw) return '***'
  if (/^S-\d/i.test(raw)) {
    const parts = raw.split('-')
    return `${parts.slice(0, 3).join('-')}-***`
  }
  const cut = raw.lastIndexOf('\\')
  const domain = cut >= 0 ? raw.slice(0, cut) : ''
  const user = cut >= 0 ? raw.slice(cut + 1) : raw
  const maskUser = user.length <= 1
    ? '***'
    : `${user[0]}***${user.length > 2 ? user[user.length - 1] : ''}`
  if (!domain) return maskUser
  return `${domain[0]}***\\${maskUser}`
}

function parseIcaclsAcl(text, dir = '') {
  const out = []
  const lines = String(text || '').split(/\r?\n/)
  let strippedDir = String(dir || '').replace(/[\\/]+$/, '')
  for (const rawLine of lines) {
    const line = rawLine.trim()
    if (!line) continue
    const tail = line.match(/:((?:\([^)]*\))+)\s*$/)
    if (!tail) continue
    let head = line.slice(0, tail.index)
    if (strippedDir && head.toLowerCase().startsWith(strippedDir.toLowerCase())) {
      head = head.slice(strippedDir.length)
    }
    const principal = head.trim()
    if (!principal) continue
    const perms = tail[1]
    out.push({
      principal,
      perms,
      inherited: /\(I\)/i.test(perms),
      deny: /\(DENY\)|\(D;/i.test(perms),
    })
  }
  return out
}

function unauthorizedAces(aces, options = {}) {
  const allowed = new Set(BUILTIN_ALLOWED_PRINCIPALS)
  const account = normalizePrincipal(options.account)
  if (account) allowed.add(account)
  const accountUser = account.includes('\\') ? account.slice(account.lastIndexOf('\\') + 1) : account
  for (const extra of options.allowedExtra || []) {
    const normalized = normalizePrincipal(extra)
    if (normalized) allowed.add(normalized)
  }
  const result = []
  for (const ace of aces || []) {
    const normalized = normalizePrincipal(ace.principal)
    if (!normalized) continue
    if (allowed.has(normalized)) continue
    const user = normalized.includes('\\') ? normalized.slice(normalized.lastIndexOf('\\') + 1) : normalized
    if (accountUser && user === accountUser) continue
    if (normalized === 'CREATOR OWNER') continue
    result.push(ace)
  }
  return result
}

function describeDacl(aces) {
  return (aces || []).map(ace => ({
    principal: maskPrincipal(ace.principal),
    perms: String(ace.perms || ''),
    inherited: Boolean(ace.inherited),
  }))
}

function hardenDataDir(options = {}) {
  const dir = typeof options.dir === 'string' ? options.dir.trim() : ''
  const platform = options.platform || process.platform
  if (!dir) return { ok: false, reason: 'empty-dir' }
  if (!path.isAbsolute(dir)) return { ok: false, reason: 'not-absolute' }

  try {
    fs.mkdirSync(dir, { recursive: true })
  } catch (err) {
    return { ok: false, reason: `mkdir-failed: ${err?.message || err}` }
  }

  if (platform !== 'win32') {
    try {
      fs.chmodSync(dir, 0o700)
      return { ok: true, dacl: { platform, mode: '0700' } }
    } catch (err) {
      return { ok: false, reason: `chmod-failed: ${err?.message || err}` }
    }
  }

  const account = options.account !== undefined ? String(options.account).trim() : currentAccount()
  if (!account) return { ok: false, skipped: true, reason: 'no-account' }
  if (/["\r\n]/.test(account)) return { ok: false, skipped: true, reason: 'unsafe-account' }

  const exec =
    typeof options.exec === 'function'
      ? options.exec
      : (file, args) => require('node:child_process').execFileSync(file, args, {
        encoding: 'utf8',
        stdio: ['ignore', 'pipe', 'pipe'],
      })

  try {
    for (const args of buildIcaclsArgs(dir, account)) exec('icacls', args)
  } catch (err) {
    return { ok: false, reason: `icacls-failed: ${err?.message || err}` }
  }

  if (!options.audit) return { ok: true }

  const auditOptions = { account, allowedExtra: options.allowedExtra }
  let aces
  try {
    aces = parseIcaclsAcl(String(exec('icacls', [dir]) ?? ''), dir)
  } catch (err) {
    return { ok: false, reason: `acl-audit-failed: ${err?.message || err}` }
  }
  if (!aces.length) {
    return { ok: false, reason: 'acl-audit-empty' }
  }
  const offenders = unauthorizedAces(aces, auditOptions)
  if (!offenders.length) {
    return { ok: true, dacl: { entries: describeDacl(aces), residual: [] } }
  }

  for (const ace of offenders) {
    try {
      exec('icacls', [dir, ace.deny ? '/remove:d' : '/remove:g', ace.principal])
    } catch {
    }
  }

  let after
  try {
    after = parseIcaclsAcl(String(exec('icacls', [dir]) ?? ''), dir)
  } catch (err) {
    return { ok: false, reason: `acl-reaudit-failed: ${err?.message || err}` }
  }
  const residual = unauthorizedAces(after, auditOptions)
  if (residual.length) {
    return {
      ok: false,
      reason: 'acl-residual',
      dacl: { entries: describeDacl(after), residual: describeDacl(residual) },
    }
  }
  return { ok: true, dacl: { entries: describeDacl(after), residual: [] } }
}

function summarizeDacl(result) {
  const dacl = (result && result.dacl) || {}
  const entries = Array.isArray(dacl.entries) ? dacl.entries : []
  const residual = Array.isArray(dacl.residual) ? dacl.residual : []
  if (!entries.length && !residual.length) return 'dacl=<none>'
  const parts = [`entries=${entries.length}`, `residual=${residual.length}`]
  if (residual.length) parts.push(`residual_principals=${residual.map(r => r.principal).join(',')}`)
  return `dacl=(${parts.join(' ')})`
}

module.exports = {
  OWNER_GRANT,
  currentAccount,
  buildIcaclsArgs,
  parseIcaclsAcl,
  unauthorizedAces,
  describeDacl,
  maskPrincipal,
  normalizePrincipal,
  summarizeDacl,
  hardenDataDir,
}
