'use strict'


const fs = require('node:fs')
const path = require('node:path')

const SCHEME = 'chiron-plugin'
const MAX_ASSET_BYTES = 20 * 1024 * 1024

const CSP = [
  "default-src 'self'",
  "script-src 'self'",
  "style-src 'self' 'unsafe-inline'",
  "img-src 'self' data:",
  "font-src 'self'",
  "connect-src 'none'",
  "frame-src 'none'",
  "object-src 'none'",
  "base-uri 'none'",
].join('; ')

const MIME = {
  '.html': 'text/html; charset=utf-8',
  '.js': 'text/javascript; charset=utf-8',
  '.mjs': 'text/javascript; charset=utf-8',
  '.css': 'text/css; charset=utf-8',
  '.json': 'application/json; charset=utf-8',
  '.svg': 'image/svg+xml',
  '.png': 'image/png',
  '.jpg': 'image/jpeg',
  '.jpeg': 'image/jpeg',
  '.gif': 'image/gif',
  '.webp': 'image/webp',
  '.woff2': 'font/woff2',
  '.woff': 'font/woff',
  '.ttf': 'font/ttf',
  '.wasm': 'application/wasm',
}

function pluginRoot(resourcesPath = process.resourcesPath) {
  const override = String(process.env.CHIRON_ZCODE_PLUGINS_PATH || '').trim()
  if (override) return override
  if (resourcesPath) return path.join(resourcesPath, 'zcode-plugins')
  return path.join(__dirname, '..', '..', 'bundled', 'zcode-plugins')
}

function readManifest(root) {
  try {
    const raw = fs.readFileSync(path.join(root, 'manifest.json'), 'utf8')
    const manifest = JSON.parse(raw)
    return manifest && Array.isArray(manifest.plugins) ? manifest : null
  } catch {
    return null
  }
}

function findSurfacePackage(root, pluginName) {
  const manifest = readManifest(root)
  if (!manifest) return null
  return (
    manifest.plugins.find(
      p =>
        p &&
        p.name === pluginName &&
        p.license_status === 'ok' &&
        p.path &&
        p.ui &&
        typeof p.ui === 'object'
    ) || null
  )
}

function entryOf(pkg) {
  if (!pkg || !pkg.ui) return 'index.html'
  if (typeof pkg.ui.entry === 'string' && pkg.ui.entry) return pkg.ui.entry
  const surfaces = Array.isArray(pkg.ui.surfaces) ? pkg.ui.surfaces : []
  const first = surfaces[0]
  if (!first) return 'index.html'
  if (typeof first.entry === 'string' && first.entry) return first.entry
  if (typeof first.resourceUri === 'string') {
    const tail = first.resourceUri.split('/').pop()
    if (tail) return tail
  }
  return 'index.html'
}

function uiRootOf(root, pkg) {
  const rel = typeof pkg.ui.root === 'string' && pkg.ui.root ? pkg.ui.root : 'ui'
  return path.resolve(root, pkg.path, rel)
}

function resolveAsset(root, pluginName, assetPath) {
  const pkg = findSurfacePackage(root, pluginName)
  if (!pkg) return null
  const uiRoot = uiRootOf(root, pkg)
  const rel = String(assetPath || '').replace(/^[/\\]+/, '')
  const target = path.resolve(uiRoot, rel || entryOf(pkg))
  if (target !== uiRoot && !target.startsWith(uiRoot + path.sep)) return null
  try {
    const realRoot = fs.realpathSync(uiRoot)
    const realTarget = fs.realpathSync(target)
    if (realTarget !== realRoot && !realTarget.startsWith(realRoot + path.sep)) return null
    const stat = fs.statSync(realTarget)
    if (!stat.isFile() || stat.size > MAX_ASSET_BYTES) return null
    return { file: realTarget, pkg }
  } catch {
    return null
  }
}

function contentType(file) {
  return MIME[path.extname(file).toLowerCase()] || 'application/octet-stream'
}

function handleRequest(root, request) {
  let url
  try {
    url = new URL(request.url)
  } catch {
    return new Response('Bad Request', { status: 400 })
  }
  const pluginName = url.hostname
  let assetPath
  try {
    assetPath = decodeURIComponent(url.pathname || '/')
  } catch {
    return new Response('Bad Request', { status: 400 })
  }
  const resolved = resolveAsset(root, pluginName, assetPath)
  if (!resolved) return new Response('Not Found', { status: 404 })

  const data = fs.readFileSync(resolved.file)
  return new Response(data, {
    status: 200,
    headers: {
      'content-type': contentType(resolved.file),
      'content-security-policy': CSP,
      'x-content-type-options': 'nosniff',
      'cross-origin-resource-policy': 'same-origin',
      'cache-control': 'no-store',
    },
  })
}

function registerProtocol(ses, resourcesPath) {
  if (!ses || !ses.protocol || typeof ses.protocol.handle !== 'function') return false
  if (ses.__chironPluginProtocol) return false
  ses.__chironPluginProtocol = true
  const root = pluginRoot(resourcesPath)
  ses.protocol.handle(SCHEME, request => handleRequest(root, request))
  return true
}

module.exports = {
  SCHEME,
  CSP,
  pluginRoot,
  findSurfacePackage,
  entryOf,
  resolveAsset,
  handleRequest,
  registerProtocol,
}
