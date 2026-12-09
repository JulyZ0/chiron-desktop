'use strict'

const http = require('node:http')

const { buildHighlightScript, validateHighlightRequest } = require('./browser-highlight.cjs')

const MAX_BODY_BYTES = 32 * 1024

function startHighlightServer(options = {}) {
  const token = String(options.token || '')
  const onHighlight = options.onHighlight
  if (!token) {
    return Promise.reject(new Error('高亮服务需要 token'))
  }
  if (typeof onHighlight !== 'function') {
    return Promise.reject(new Error('高亮服务需要 onHighlight 回调'))
  }

  const host = String(options.host || '127.0.0.1')

  const server = http.createServer((req, res) => {
    const reply = (status, payload) => {
      const body = JSON.stringify(payload)
      res.writeHead(status, {
        'content-type': 'application/json; charset=utf-8',
        'content-length': Buffer.byteLength(body),
        'cache-control': 'no-store',
      })
      res.end(body)
    }

    if (req.method !== 'POST') {
      reply(405, { ok: false, error: 'method-not-allowed' })
      return
    }
    if (req.url !== '/highlight') {
      reply(404, { ok: false, error: 'not-found' })
      return
    }

    let size = 0
    const chunks = []
    req.on('data', (chunk) => {
      size += chunk.length
      if (size > MAX_BODY_BYTES) {
        reply(413, { ok: false, error: 'too-large' })
        req.destroy()
        return
      }
      chunks.push(chunk)
    })
    req.on('end', () => {
      if (size > MAX_BODY_BYTES) return
      let body = null
      try {
        body = JSON.parse(Buffer.concat(chunks).toString('utf8') || '{}')
      } catch {
        reply(400, { ok: false, error: 'bad-json' })
        return
      }
      const check = validateHighlightRequest(body, token)
      if (!check.ok) {
        reply(403, { ok: false, error: check.reason })
        return
      }
      Promise.resolve()
        .then(() => onHighlight(check.request))
        .then((result) => reply(200, { ok: true, result: result || null }))
        .catch((err) => reply(200, { ok: false, error: String((err && err.message) || err) }))
    })
    req.on('error', () => {
    })
  })

  return new Promise((resolve, reject) => {
    server.once('error', reject)
    server.listen(Number.isInteger(options.port) ? options.port : 0, host, () => {
      const addr = server.address()
      const port = addr && typeof addr === 'object' ? addr.port : 0
      resolve({
        url: `http://${host}:${port}`,
        port,
        token,
        close: () =>
          new Promise((done) => {
            server.close(() => done())
            server.closeAllConnections?.()
          }),
      })
    })
  })
}

module.exports = { startHighlightServer, MAX_BODY_BYTES, buildHighlightScript }
