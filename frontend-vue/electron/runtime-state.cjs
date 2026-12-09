'use strict'

const fs = require('node:fs')
const path = require('node:path')

const INSTANCE_PROTOCOL = 1

function newInstanceId() {
  const { randomBytes } = require('node:crypto')
  return randomBytes(16).toString('hex')
}

const STATE_SCHEMA = 1

const STATE_FILENAME = 'runtime-state.json'

function statePathFor(dataDir) {
  return path.join(String(dataDir || ''), STATE_FILENAME)
}

function readRuntimeState(dataDir) {
  if (!dataDir) return null
  try {
    const raw = fs.readFileSync(statePathFor(dataDir), 'utf8')
    const parsed = JSON.parse(raw)
    if (!parsed || typeof parsed !== 'object') return null
    if (parsed.schema !== STATE_SCHEMA) return null
    return parsed
  } catch {
    return null
  }
}

function writeRuntimeState(dataDir, payload) {
  if (!dataDir) return null
  const target = statePathFor(dataDir)
  const tmp = `${target}.${process.pid}.tmp`
  const body = {
    schema: STATE_SCHEMA,
    instanceId: (payload && payload.instanceId) || newInstanceId(),
    instanceProtocol: INSTANCE_PROTOCOL,
    pid: process.pid,
    startedAt: new Date().toISOString(),
    ...payload,
  }
  try {
    fs.mkdirSync(path.dirname(target), { recursive: true })
    fs.writeFileSync(tmp, JSON.stringify(body, null, 2), { encoding: 'utf8', mode: 0o600 })
    fs.renameSync(tmp, target)
    return body
  } catch {
    try {
      fs.rmSync(tmp, { force: true })
    } catch {
    }
    return null
  }
}

function clearRuntimeState(dataDir) {
  if (!dataDir) return false
  try {
    fs.rmSync(statePathFor(dataDir), { force: true })
    return true
  } catch {
    return false
  }
}

async function probeExistingStack(runtimeState, options = {}) {
  if (!runtimeState) return { alive: false, reason: 'no-state' }
  const fetchImpl = options.fetch || globalThis.fetch
  if (typeof fetchImpl !== 'function') return { alive: false, reason: 'no-fetch' }

  const timeoutMs = Number(options.timeoutMs) || 800
  const gatewayPort = Number(runtimeState.gatewayPort) || 0
  if (!gatewayPort) return { alive: false, reason: 'no-gateway-port' }

  const controller = typeof AbortController === 'function' ? new AbortController() : null
  const timer = controller ? setTimeout(() => controller.abort(), timeoutMs) : null
  try {
    const res = await fetchImpl(`http://127.0.0.1:${gatewayPort}/ready`, {
      signal: controller ? controller.signal : undefined,
    })
    if (!res || !res.ok) return { alive: false, reason: 'gateway-unhealthy' }
    const body = typeof res.json === 'function' ? await res.json() : null
    const data = (body && body.data) || {}
    if (data.postgres !== 'up' || data.redis !== 'up') {
      return { alive: false, reason: 'dependencies-down' }
    }

    const expectedId = String(runtimeState.instanceId || '')
    const expectedProtocol = Number(runtimeState.instanceProtocol) || INSTANCE_PROTOCOL
    const actualId = String(data.instance_id || '')
    if (!expectedId) return { alive: false, reason: 'state-without-instance-id' }
    if (!actualId) return { alive: false, reason: 'identity-not-echoed' }
    if (actualId !== expectedId) return { alive: false, reason: 'instance-mismatch' }
    const actualProtocol = Number(data.protocol)
    if (Number.isFinite(actualProtocol) && actualProtocol !== expectedProtocol) {
      return { alive: false, reason: 'protocol-mismatch' }
    }

    return { alive: true, baseUrl: `http://127.0.0.1:${gatewayPort}`, port: gatewayPort }
  } catch (err) {
    return { alive: false, reason: 'unreachable', message: (err && err.message) || String(err) }
  } finally {
    if (timer) clearTimeout(timer)
  }
}

module.exports = {
  INSTANCE_PROTOCOL,
  newInstanceId,
  STATE_SCHEMA,
  STATE_FILENAME,
  statePathFor,
  readRuntimeState,
  writeRuntimeState,
  clearRuntimeState,
  probeExistingStack,
}
