'use strict'

const fs = require('node:fs')
const path = require('node:path')

const ACTIVE_PORT_FILE = 'DevToolsActivePort'

function enableCdp(app, options = {}) {
  if (options.enabled === false) return false
  const append = app && app.commandLine && app.commandLine.appendSwitch
  if (typeof append !== 'function') return false
  append.call(app.commandLine, 'remote-debugging-address', '127.0.0.1')
  append.call(app.commandLine, 'remote-debugging-port', '0')
  return true
}

function parseActivePort(content) {
  const text = String(content ?? '')
  const firstLine = text.split(/\r?\n/, 1)[0].trim()
  if (!firstLine) return null
  const port = Number(firstLine)
  if (!Number.isInteger(port) || port <= 0 || port > 65535) return null
  return `http://127.0.0.1:${port}`
}

async function readCdpEndpoint(options = {}) {
  const userDataDir = String(options.userDataDir || '')
  if (!userDataDir) return null
  const target = path.join(userDataDir, ACTIVE_PORT_FILE)
  const timeoutMs = Number.isFinite(Number(options.timeoutMs)) ? Number(options.timeoutMs) : 5000
  const intervalMs = Number.isFinite(Number(options.intervalMs)) ? Number(options.intervalMs) : 100
  const readFile = options.readFile || ((p) => fs.promises.readFile(p, 'utf8'))
  const sleep =
    options.sleep || ((ms) => new Promise((resolve) => setTimeout(resolve, ms)))

  const deadline = Date.now() + timeoutMs
  for (;;) {
    try {
      const endpoint = parseActivePort(await readFile(target))
      if (endpoint) return endpoint
    } catch {
    }
    if (Date.now() >= deadline) return null
    await sleep(intervalMs)
  }
}

module.exports = {
  ACTIVE_PORT_FILE,
  enableCdp,
  parseActivePort,
  readCdpEndpoint,
}
