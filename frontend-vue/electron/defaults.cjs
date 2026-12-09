'use strict'
const DEFAULT_HOST = '127.0.0.1'
const DEFAULT_CORE_PORT = 0
const DEFAULT_HEALTH_PATH = '/healthz'
const DEFAULT_READY_PATH = '/readyz'

const COMPONENT_NAMES = Object.freeze(['core', 'pageindex', 'langextract'])

const CORE_PORT_ATTEMPTS = 3
const CORE_HEALTH_TIMEOUT_MS = 30000
const CORE_READY_TIMEOUT_MS = 20000
const CORE_HEALTH_INTERVAL_MS = 200
const CORE_PROBE_TIMEOUT_MS = 1000
const CORE_STOP_TIMEOUT_MS = 5000
const CORE_KILL_TIMEOUT_MS = 2000
const CORE_STDERR_TAIL_BYTES = 2000

const CORE_COMPONENTS_PATH = '/v1/components'
const CORE_LIST_TIMEOUT_MS = 5000
const CORE_INSTALL_TIMEOUT_MS = 120000
const CORE_ACTION_TIMEOUT_MS = 60000

const PORT_CONFLICT_PATTERNS = Object.freeze([
  'address already in use',
  'address in use',
  'eaddrinuse',
  'only one usage of each socket address',
  'port is already allocated',
  'could not bind',
  'failed to bind',
  'cannot bind',
  'bind failed',
  'another server might be running',
  'port already in use',
])

function isPortConflict(text) {
  const value = String(text || '').toLowerCase()
  if (!value) return false
  return PORT_CONFLICT_PATTERNS.some(pattern => value.includes(pattern))
}

module.exports = {
  DEFAULT_HOST,
  DEFAULT_CORE_PORT,
  DEFAULT_HEALTH_PATH,
  DEFAULT_READY_PATH,
  COMPONENT_NAMES,
  CORE_PORT_ATTEMPTS,
  CORE_HEALTH_TIMEOUT_MS,
  CORE_READY_TIMEOUT_MS,
  CORE_HEALTH_INTERVAL_MS,
  CORE_PROBE_TIMEOUT_MS,
  CORE_STOP_TIMEOUT_MS,
  CORE_KILL_TIMEOUT_MS,
  CORE_STDERR_TAIL_BYTES,
  CORE_COMPONENTS_PATH,
  CORE_LIST_TIMEOUT_MS,
  CORE_INSTALL_TIMEOUT_MS,
  CORE_ACTION_TIMEOUT_MS,
  PORT_CONFLICT_PATTERNS,
  isPortConflict,
}
