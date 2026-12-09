'use strict'

const APPROVED_INDEXES = [
  'https://pypi.org/simple',
  'https://pypi.tuna.tsinghua.edu.cn/simple',
  'https://mirrors.aliyun.com/pypi/simple',
]

const APPROVED_INDEX_HOSTS = new Set(
  APPROVED_INDEXES.map((u) => new URL(u).hostname.toLowerCase()),
)

function approvedIndexUrl(raw) {
  const text = String(raw || '').trim()
  if (!text) return { ok: true, url: '' }
  let url
  try {
    url = new URL(text)
  } catch {
    return { ok: false, reason: 'unparsable-index-url' }
  }
  if (url.protocol !== 'https:') {
    return { ok: false, reason: 'index-not-https' }
  }
  if (!APPROVED_INDEX_HOSTS.has(url.hostname.toLowerCase())) {
    return { ok: false, reason: 'index-host-not-approved' }
  }
  return { ok: true, url: url.toString() }
}

function inspectLock(text) {
  const entries = []
  let current = ''
  for (const rawLine of String(text || '').split(/\r?\n/)) {
    const line = rawLine.trim()
    if (!line || line.startsWith('#')) continue
    if (line.startsWith('-') && current) {
      current += ' ' + line
      continue
    }
    if (current) entries.push(current)
    current = line
  }
  if (current) entries.push(current)

  if (entries.length === 0) return { ok: false, count: 0, reason: 'lock-empty' }

  const unpinned = []
  const unhashed = []
  for (const entry of entries) {
    const name = entry.split(/[\s#]/)[0]
    if (!/[=]=/.test(entry) || /[<>~]=/.test(entry)) unpinned.push(name)
    if (!/--hash=(sha256|sha512):[0-9a-fA-F]+/.test(entry)) unhashed.push(name)
  }
  if (unpinned.length) return { ok: false, count: entries.length, reason: 'lock-not-pinned', packages: unpinned }
  if (unhashed.length) return { ok: false, count: entries.length, reason: 'lock-not-hashed', packages: unhashed }
  return { ok: true, count: entries.length }
}

function installPolicy(input = {}) {
  const lockText = typeof input.lockText === 'string' ? input.lockText : ''
  const allowUnpinned = input.allowUnpinned === true

  if (lockText.trim()) {
    const lock = inspectLock(lockText)
    if (!lock.ok) {
      return {
        ok: false,
        reason: lock.reason,
        message:
          `requirements.lock 不可信（${lock.reason}` +
          (lock.packages ? `：${lock.packages.slice(0, 3).join(', ')}` : '') +
          '）。依赖必须精确固定版本并带 sha256/sha512 哈希。',
      }
    }
    return { ok: true, requireHashes: true, unpinned: false, packages: lock.count }
  }

  if (!allowUnpinned) {
    return {
      ok: false,
      reason: 'no-lock',
      message:
        '缺少 requirements.lock：默认拒绝联网安装依赖（无法证明装进来的字节是哪一份）。' +
        '如需临时放行，请显式设置 CHIRON_ALLOW_UNPINNED_DEPS=1。',
    }
  }
  return {
    ok: true,
    requireHashes: false,
    unpinned: true,
    message: '未启用哈希锁（CHIRON_ALLOW_UNPINNED_DEPS=1）：本次安装的依赖不可验证。',
  }
}

function supplyChainArgs(policy, lockPath, indexUrl) {
  const args = []
  if (policy && policy.ok && policy.requireHashes) args.push('--require-hashes')
  if (lockPath) args.push('-r', lockPath)
  if (indexUrl) args.push('--index-url', indexUrl)
  return args
}

module.exports = {
  APPROVED_INDEXES,
  APPROVED_INDEX_HOSTS,
  approvedIndexUrl,
  inspectLock,
  installPolicy,
  supplyChainArgs,
}
