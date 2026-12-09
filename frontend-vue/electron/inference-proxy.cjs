const http = require('node:http')
const crypto = require('node:crypto')

const DEFAULT_OLLAMA_BASE = 'http://127.0.0.1:11434'

const OLLAMA_URL_ENV = 'CHIRON_OLLAMA_URL'

const MAX_BODY_BYTES = 1024 * 1024
const UPSTREAM_TIMEOUT_MS = 120000

const ALLOWED_OPTIONS = Object.freeze(['temperature', 'max_tokens', 'top_p', 'stop'])

const PROVIDER_LOCAL = 'local'
const PROVIDER_OPENAI_COMPATIBLE = 'openai-compatible'
const PROVIDER_CLOUD = 'cloud'

const SECRETS_KEY_OLLAMA = 'ollama'
const SECRETS_KEY_OPENAI_COMPATIBLE = 'openai-compatible'

const EMPTY_SECRETS = Object.freeze({ active: '', providers: Object.freeze({}) })

let current = null

const stats = {
  requests: 0,
  rejected: 0,
  upstreamErrors: 0,
  lastStatus: 0,
  lastDurationMs: 0,
}

function getProxyUrl() {
  return current ? current.url : ''
}

function getProxyToken() {
  return current ? current.token : ''
}

function isProxyRunning() {
  return Boolean(current)
}

function getProxyStats() {
  return { ...stats, requests: stats.requests, running: Boolean(current) }
}

function sendJson(res, status, payload) {
  const body = Buffer.from(JSON.stringify(payload), 'utf8')
  res.writeHead(status, {
    'Content-Type': 'application/json; charset=utf-8',
    'Content-Length': body.length,
    'Cache-Control': 'no-store',
    'X-Content-Type-Options': 'nosniff',
  })
  res.end(body)
}

function applyCors(res) {
  res.setHeader('Access-Control-Allow-Origin', '*')
  res.setHeader('Access-Control-Allow-Methods', 'POST, OPTIONS')
  res.setHeader('Access-Control-Allow-Headers', 'authorization, content-type, x-chiron-proxy-token')
  res.setHeader('Access-Control-Max-Age', '600')
}

function readBody(req) {
  return new Promise((resolve, reject) => {
    const chunks = []
    let size = 0
    req.on('data', chunk => {
      size += chunk.length
      if (size > MAX_BODY_BYTES) {
        const err = new Error('request_too_large')
        err.status = 413
        reject(err)
        req.destroy()
        return
      }
      chunks.push(chunk)
    })
    req.on('end', () => {
      if (!size) return resolve({})
      try {
        resolve(JSON.parse(Buffer.concat(chunks).toString('utf8')))
      } catch {
        const err = new Error('invalid_json')
        err.status = 400
        reject(err)
      }
    })
    req.on('error', reject)
  })
}

function isAuthorized(req, token) {
  const header = String(req.headers.authorization || '')
  const bearer = header.toLowerCase().startsWith('bearer ') ? header.slice(7).trim() : ''
  const provided = bearer || String(req.headers['x-chiron-proxy-token'] || '').trim()
  if (!provided || !token) return false
  const a = Buffer.from(provided, 'utf8')
  const b = Buffer.from(token, 'utf8')
  if (a.length !== b.length) return false
  return crypto.timingSafeEqual(a, b)
}

function parseProvider(raw) {
  const value = String(raw == null ? '' : raw).trim().toLowerCase()
  if (!value) return ''
  if (value === 'local' || value === 'ollama' || value === 'localhost') return PROVIDER_LOCAL
  if (value === 'openai' || value === 'openai-compatible' || value === 'custom' || value === 'user') {
    return PROVIDER_OPENAI_COMPATIBLE
  }
  if (value === 'cloud' || value === 'remote') return PROVIDER_CLOUD
  return ''
}

function requestedProvider(raw) {
  const text = typeof raw === 'string' ? raw.trim() : ''
  return { provided: Boolean(text), provider: parseProvider(text) }
}

function normalizeMessages(raw) {
  if (!Array.isArray(raw)) return []
  const out = []
  for (const message of raw) {
    if (!message || typeof message !== 'object') continue
    const role = ['system', 'user', 'assistant'].includes(message.role) ? message.role : 'user'
    const content = typeof message.content === 'string' ? message.content : ''
    if (!content) continue
    out.push({ role, content })
  }
  return out
}

function pickOptions(input) {
  const source = input && typeof input.options === 'object' && input.options ? input.options : {}
  const picked = {}
  for (const key of ALLOWED_OPTIONS) {
    const value = input && input[key] !== undefined ? input[key] : source[key]
    if (value === undefined || value === null) continue
    picked[key] = value
  }
  return picked
}

function buildRequest(input, fallbackModel = '') {
  const requested = typeof input.model === 'string' ? input.model.trim() : ''
  const model = requested || String(fallbackModel || '').trim()
  if (!model) {
    const err = new Error('missing_model')
    err.status = 400
    throw err
  }
  const messages = normalizeMessages(input.messages)
  if (!messages.length) {
    const err = new Error('missing_messages')
    err.status = 400
    throw err
  }
  return { model, messages, options: pickOptions(input) }
}

async function readSecretsSafe(readSecrets) {
  if (typeof readSecrets !== 'function') return EMPTY_SECRETS
  try {
    const secrets = await readSecrets()
    if (!secrets || typeof secrets !== 'object' || Array.isArray(secrets)) return EMPTY_SECRETS
    return secrets
  } catch {
    return EMPTY_SECRETS
  }
}

function providerEntry(secrets, provider) {
  const providers = secrets && typeof secrets.providers === 'object' && secrets.providers
    ? secrets.providers
    : {}
  const entry = provider === PROVIDER_OPENAI_COMPATIBLE
    ? providers[SECRETS_KEY_OPENAI_COMPATIBLE] || providers.openai
    : providers[SECRETS_KEY_OLLAMA] || providers.local
  return entry && typeof entry === 'object' && !Array.isArray(entry) ? entry : {}
}

function entryText(entry, field) {
  const value = entry && typeof entry === 'object' ? entry[field] : ''
  return typeof value === 'string' ? value.trim() : ''
}

function resolveProvider(inputProvider, secrets) {
  const requested = requestedProvider(inputProvider)
  if (requested.provided && !requested.provider) throw httpError(400, 'unknown_provider')
  const configured = parseProvider(secrets && secrets.active)
  return requested.provider || configured || PROVIDER_LOCAL
}

function httpError(status, message) {
  const err = new Error(message)
  err.status = status
  return err
}

function resolveOllamaBase(deps, entry) {
  const fromSecrets = entryText(entry, 'baseUrl')
  const injected = deps && typeof deps.ollamaBaseUrl === 'string' ? deps.ollamaBaseUrl.trim() : ''
  return (fromSecrets || injected || DEFAULT_OLLAMA_BASE).replace(/\/+$/, '')
}

async function callOllama(deps, request, entry) {
  const body = { model: request.model, messages: request.messages, stream: false }
  const options = {}
  if (request.options.temperature !== undefined) options.temperature = request.options.temperature
  if (request.options.top_p !== undefined) options.top_p = request.options.top_p
  if (request.options.max_tokens !== undefined) options.num_predict = request.options.max_tokens
  if (request.options.stop !== undefined) options.stop = request.options.stop
  if (Object.keys(options).length) body.options = options

  const res = await deps.fetchImpl(`${resolveOllamaBase(deps, entry)}/api/chat`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
    signal: AbortSignal.timeout(UPSTREAM_TIMEOUT_MS),
  })
  if (!res.ok) throw httpError(502, 'upstream_error')
  const payload = await res.json()
  const content = payload && payload.message && typeof payload.message.content === 'string'
    ? payload.message.content
    : ''
  const promptTokens = Number(payload && payload.prompt_eval_count) || 0
  const completionTokens = Number(payload && payload.eval_count) || 0
  return {
    content,
    usage: {
      prompt_tokens: promptTokens,
      completion_tokens: completionTokens,
      total_tokens: promptTokens + completionTokens,
    },
    provider: PROVIDER_LOCAL,
    model: (payload && typeof payload.model === 'string' && payload.model) || request.model,
  }
}

async function callOpenAICompatible(deps, request, entry) {
  const apiKey = entryText(entry, 'apiKey')
  const baseUrl = entryText(entry, 'baseUrl')
  if (!apiKey) throw httpError(400, 'missing_provider_key')
  if (!baseUrl) throw httpError(400, 'missing_provider_base_url')

  const body = { model: request.model, messages: request.messages, stream: false, ...request.options }
  const res = await deps.fetchImpl(`${baseUrl.replace(/\/+$/, '')}/chat/completions`, {
    method: 'POST',
    headers: {
      'Content-Type': 'application/json',
      Authorization: `Bearer ${apiKey}`,
    },
    body: JSON.stringify(body),
    signal: AbortSignal.timeout(UPSTREAM_TIMEOUT_MS),
  })
  if (!res.ok) throw httpError(502, 'upstream_error')
  const payload = await res.json()
  const choice = payload && Array.isArray(payload.choices) ? payload.choices[0] : null
  const content = choice && choice.message && typeof choice.message.content === 'string'
    ? choice.message.content
    : ''
  const usage = payload && payload.usage && typeof payload.usage === 'object'
    ? {
      prompt_tokens: Number(payload.usage.prompt_tokens) || 0,
      completion_tokens: Number(payload.usage.completion_tokens) || 0,
      total_tokens: Number(payload.usage.total_tokens) || 0,
    }
    : { prompt_tokens: 0, completion_tokens: 0, total_tokens: 0 }
  return {
    content,
    usage,
    provider: PROVIDER_OPENAI_COMPATIBLE,
    model: (payload && typeof payload.model === 'string' && payload.model) || request.model,
  }
}

async function handleInfer(req, res, deps) {
  const startedAt = Date.now()
  stats.requests += 1
  let input
  try {
    input = await readBody(req)
  } catch (err) {
    stats.rejected += 1
    return sendJson(res, err.status || 400, { error: err.message })
  }
  try {
    const secrets = await readSecretsSafe(deps.readSecrets)
    const provider = resolveProvider(input.provider, secrets)
    if (provider === PROVIDER_CLOUD) throw httpError(501, 'cloud_not_implemented')

    const entry = providerEntry(secrets, provider)
    const request = buildRequest(input, entryText(entry, 'model'))
    const result = provider === PROVIDER_LOCAL
      ? await callOllama(deps, request, entry)
      : await callOpenAICompatible(deps, request, entry)

    stats.lastStatus = 200
    stats.lastDurationMs = Date.now() - startedAt
    return sendJson(res, 200, result)
  } catch (err) {
    const status = err && err.status ? err.status : 502
    if (status === 502) stats.upstreamErrors += 1
    else stats.rejected += 1
    stats.lastStatus = status
    stats.lastDurationMs = Date.now() - startedAt
    return sendJson(res, status, { error: err && err.message ? err.message : 'infer_failed' })
  }
}

function createHandler(token, deps) {
  return (req, res) => {
    applyCors(res)
    const pathname = (() => {
      try {
        return new URL(req.url || '/', 'http://127.0.0.1').pathname
      } catch {
        return ''
      }
    })()

    if (req.method === 'OPTIONS') {
      res.writeHead(204)
      res.end()
      return
    }
    if (!isAuthorized(req, token)) {
      stats.rejected += 1
      sendJson(res, 401, { error: 'invalid_token' })
      return
    }
    if (pathname !== '/infer') {
      sendJson(res, 404, { error: 'not_found' })
      return
    }
    if (req.method !== 'POST') {
      sendJson(res, 405, { error: 'method_not_allowed' })
      return
    }
    handleInfer(req, res, deps).catch(() => {
      if (!res.headersSent) sendJson(res, 500, { error: 'internal_error' })
      else res.end()
    })
  }
}

async function startProxy(options = {}) {
  if (current) return { url: current.url, token: current.token, port: current.port }

  const deps = {
    readSecrets: options.readSecrets || (() => require('./secrets.cjs').readSecrets()),
    fetchImpl: options.fetchImpl || globalThis.fetch,
    ollamaBaseUrl: options.ollamaBaseUrl || process.env[OLLAMA_URL_ENV] || DEFAULT_OLLAMA_BASE,
  }
  const token = crypto.randomBytes(32).toString('hex')
  const server = http.createServer(createHandler(token, deps))

  await new Promise((resolve, reject) => {
    const onError = err => reject(err)
    server.once('error', onError)
    server.listen(options.port || 0, '127.0.0.1', () => {
      server.removeListener('error', onError)
      resolve()
    })
  })

  const { port } = server.address()
  current = { server, port, url: `http://127.0.0.1:${port}`, token, deps }
  return { url: current.url, token, port }
}

async function stopProxy() {
  const snapshot = current
  if (!snapshot) return false
  current = null
  await new Promise(resolve => {
    snapshot.server.close(() => resolve())
    if (typeof snapshot.server.closeAllConnections === 'function') snapshot.server.closeAllConnections()
  })
  return true
}

module.exports = {
  DEFAULT_OLLAMA_BASE,
  OLLAMA_URL_ENV,
  MAX_BODY_BYTES,
  startProxy,
  stopProxy,
  getProxyUrl,
  getProxyToken,
  getProxyStats,
  isProxyRunning,
}
