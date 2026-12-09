'use strict'

const fs = require('node:fs')
const path = require('node:path')

const ENGINE_ENV_FILE = 'engine-env.json'

const ENGINE_TOGGLES = Object.freeze([
  Object.freeze({
    env: 'SUPERAGENT_TAKEOVER_ENABLED',
    type: 'boolean',
    default: false,
  }),
  Object.freeze({
    env: 'MEMORY_DISTILL_ENABLED',
    type: 'boolean',
    default: false,
  }),
])

const BY_ENV = Object.freeze(
  ENGINE_TOGGLES.reduce((acc, item) => {
    acc[item.env] = item
    return acc
  }, {}),
)

function isPlainObject(value) {
  return Boolean(value) && typeof value === 'object' && !Array.isArray(value)
}

function normalizeValue(type, value) {
  if (type === 'boolean') {
    if (typeof value === 'boolean') return value
    if (value === 1 || value === '1') return true
    if (value === 0 || value === '0') return false
    if (typeof value === 'string') {
      const text = value.trim().toLowerCase()
      if (text === 'true' || text === 'on' || text === 'yes') return true
      if (text === 'false' || text === 'off' || text === 'no') return false
    }
    return undefined
  }
  return undefined
}

function normalizeToggles(raw) {
  const src = isPlainObject(raw) ? raw : {}
  const out = {}
  for (const [env, value] of Object.entries(src)) {
    const spec = BY_ENV[env]
    if (!spec) continue
    const normalized = normalizeValue(spec.type, value)
    if (normalized === undefined) continue
    out[env] = normalized
  }
  return out
}

function togglesToEnv(toggles) {
  const normalized = normalizeToggles(toggles)
  const env = {}
  for (const [name, value] of Object.entries(normalized)) {
    env[name] = value ? 'true' : 'false'
  }
  return env
}

function mergeIntoEnv(baseEnv, toggles) {
  return { ...(isPlainObject(baseEnv) ? baseEnv : {}), ...togglesToEnv(toggles) }
}

function engineEnvPath(dataDir) {
  return path.join(String(dataDir || ''), ENGINE_ENV_FILE)
}

function readEngineEnvSettings(dataDir) {
  const file = engineEnvPath(dataDir)
  let data
  try {
    data = JSON.parse(fs.readFileSync(file, 'utf8'))
  } catch {
    return {}
  }
  return normalizeToggles(isPlainObject(data) ? data.toggles : undefined)
}

function writeEngineEnvSettings(dataDir, toggles) {
  const file = engineEnvPath(dataDir)
  const normalized = normalizeToggles(toggles)
  fs.mkdirSync(String(dataDir || ''), { recursive: true })
  fs.writeFileSync(file, `${JSON.stringify({ toggles: normalized }, null, 2)}\n`, 'utf8')
  return normalized
}

module.exports = {
  ENGINE_ENV_FILE,
  ENGINE_TOGGLES,
  BY_ENV,
  engineEnvPath,
  normalizeToggles,
  togglesToEnv,
  mergeIntoEnv,
  readEngineEnvSettings,
  writeEngineEnvSettings,
}
