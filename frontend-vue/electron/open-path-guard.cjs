const fs = require('node:fs')
const path = require('node:path')

const { canonicalizeDir, isUncPath, isWithin, screenRootCandidate } = require('./approved-roots.cjs')

const EXECUTABLE_EXTS = new Set([
  'exe', 'com', 'bat', 'cmd', 'ps1', 'psm1', 'psd1', 'vbs', 'vbe', 'js', 'jse', 'mjs', 'cjs',
  'wsf', 'wsh', 'msi', 'msp', 'mst', 'scr', 'pif', 'cpl', 'lnk', 'url', 'reg', 'hta', 'jar',
  'py', 'pyw', 'sh', 'bash', 'zsh', 'pl', 'rb', 'app', 'command', 'desktop', 'appimage',
  'dll', 'ocx', 'sys', 'drv', 'scf', 'gadget', 'chm', 'hh', 'apk', 'deb', 'rpm', 'pkg', 'dmg',
  'html', 'htm', 'svg', 'xhtml', 'shtml',
])

const SAFE_DOCUMENT_EXTS = new Set([
  'txt', 'md', 'markdown', 'rst', 'log', 'adoc', 'csv', 'tsv', 'json', 'jsonl', 'ndjson',
  'yaml', 'yml', 'toml', 'ini', 'conf', 'cfg', 'xml', 'sql', 'ipynb',
  'pdf', 'doc', 'docx', 'xls', 'xlsx', 'ppt', 'pptx', 'odt', 'ods', 'odp', 'rtf', 'epub',
  'png', 'jpg', 'jpeg', 'gif', 'webp', 'bmp', 'ico', 'tif', 'tiff', 'psd', 'heic',
  'mp3', 'wav', 'flac', 'ogg', 'm4a', 'mp4', 'mkv', 'avi', 'mov', 'webm',
  'zip', '7z', 'rar', 'gz', 'tgz', 'bz2', 'xz', 'tar', 'woff', 'woff2', 'ttf', 'otf',
])

function extensionOf(target) {
  const base = path.basename(String(target || ''))
  const dot = base.lastIndexOf('.')
  if (dot <= 0 || dot === base.length - 1) return ''
  return base.slice(dot + 1).toLowerCase()
}

function classifyTarget(input = {}) {
  const platform = input.platform || process.platform
  if (input.isDirectory) return 'dir'
  const ext = extensionOf(input.target)
  if (EXECUTABLE_EXTS.has(ext)) return 'executable'
  if (SAFE_DOCUMENT_EXTS.has(ext)) return 'document'
  if (platform !== 'win32' && Number(input.mode || 0) & 0o111) return 'executable'
  return 'unknown'
}

function fail(reason, message, extra = {}) {
  return { ok: false, reason, message, ...extra }
}

async function authorizeOpenPath(request = {}) {
  const platform = request.platform || process.platform
  const rawTarget = String(request.target || '').trim()
  const reveal = Boolean(request.reveal)
  const roots = Array.isArray(request.roots) ? request.roots.filter(Boolean) : []
  const stat = typeof request.stat === 'function' ? request.stat : fs.promises.stat

  if (!rawTarget) return fail('empty-path', '路径为空')
  if (isUncPath(rawTarget)) {
    return fail('unc-path', '不接受 UNC / 网络路径（可能泄露凭据或挂起）')
  }
  if (!path.isAbsolute(rawTarget)) return fail('not-absolute', '只能打开绝对路径')
  if (platform === 'win32' && /^[a-zA-Z]:$/.test(rawTarget)) {
    return fail('not-absolute', '只能打开绝对路径')
  }

  const target = canonicalizeDir(rawTarget)
  let st
  try {
    st = await stat(target)
  } catch {
    return fail('missing', '路径不存在')
  }

  let approvedRoot = roots.find(root => isWithin(root, target)) || ''
  if (!approvedRoot) {
    const declared = String(request.root || '').trim()
    const candidate = declared
      ? screenRootCandidate(declared, { platform })
      : { ok: false, reason: 'no-declared-root', message: '路径不在已授权的项目根内' }
    if (!candidate.ok) {
      return fail('outside-approved-root',
        `路径不在已授权的项目根内（${candidate.message}）`, { kind: 'blocked' })
    }
    if (!isWithin(candidate.root, target)) {
      return fail('outside-approved-root', '路径不在声明的项目根内', { kind: 'blocked' })
    }
    const approved = typeof request.confirmRoot === 'function'
      ? Boolean(await request.confirmRoot({ root: candidate.root, target }))
      : false
    if (!approved) {
      return fail('root-not-approved', '用户未批准该项目根', { kind: 'blocked' })
    }
    approvedRoot = candidate.root
  }

  const kind = classifyTarget({
    target,
    isDirectory: typeof st.isDirectory === 'function' ? st.isDirectory() : false,
    mode: st.mode,
    platform,
  })

  if (reveal) {
    return { ok: true, action: 'reveal', path: target, kind, approvedRoot }
  }
  if (kind === 'dir') {
    return { ok: true, action: 'open', path: target, kind, approvedRoot }
  }
  if (kind === 'document') {
    return { ok: true, action: 'open', path: target, kind, approvedRoot }
  }

  const confirm = typeof request.confirmExecutable === 'function' ? request.confirmExecutable : null
  const confirmed = confirm ? Boolean(await confirm({ path: target, kind, ext: extensionOf(target) })) : false
  if (!confirmed) {
    return fail(
      kind === 'executable' ? 'executable-needs-confirmation' : 'unknown-needs-confirmation',
      kind === 'executable'
        ? '该文件类型可执行，需要你在系统对话框中单独确认'
        : '该文件类型不在安全文档白名单内，需要你单独确认',
      { kind, path: target, approvedRoot },
    )
  }
  return { ok: true, action: 'open', path: target, kind, approvedRoot }
}

module.exports = {
  EXECUTABLE_EXTS,
  SAFE_DOCUMENT_EXTS,
  extensionOf,
  classifyTarget,
  authorizeOpenPath,
}
