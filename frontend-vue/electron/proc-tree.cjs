'use strict'

async function killProcessTree(child, options = {}) {
  if (!child || typeof child !== 'object') return false
  const pid = typeof child.pid === 'number' ? child.pid : 0
  const platform = options.platform || process.platform
  const spawnSync = options.spawnSync || require('node:child_process').spawnSync
  const log = typeof options.log === 'function' ? options.log : () => {}

  let acted = false

  if (platform === 'win32') {
    if (pid > 0) {
      try {
        const res = spawnSync('taskkill', ['/T', '/F', '/PID', String(pid)], {
          windowsHide: true,
          encoding: 'utf8',
        })
        acted = true
        if (res && typeof res.status === 'number' && res.status !== 0) {
          log('warn', `taskkill /T 返回 ${res.status}: ${String(res.stderr || '').trim()}`)
        }
      } catch (err) {
        log('warn', `taskkill /T 失败: ${(err && err.message) || err}`)
      }
    }
  } else if (pid > 0) {
    try {
      process.kill(-pid, 'SIGKILL')
      acted = true
    } catch {
    }
  }

  try {
    child.kill('SIGKILL')
    acted = true
  } catch {
  }

  return acted
}

function killOptions(platform = process.platform) {
  if (platform === 'win32') return {}
  return { detached: true }
}

module.exports = { killProcessTree, killOptions }
