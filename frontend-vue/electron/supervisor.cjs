'use strict'

const DEFAULT_BACKOFF_MS = [1000, 2000, 4000]

const DEFAULT_MAX_RESTARTS = 3

const DEFAULT_STABLE_MS = 60_000

const DEFAULT_CRASH_WINDOW_MS = 10 * 60_000
const DEFAULT_MAX_CRASHES_PER_WINDOW = 3

function createSupervisor(options = {}) {
  const restart = options.restart
  if (typeof restart !== 'function') throw new Error('createSupervisor 需要 restart 回调')

  const onGiveUp = options.onGiveUp || (() => {})
  const backoffMs = Array.isArray(options.backoffMs) && options.backoffMs.length
    ? options.backoffMs
    : DEFAULT_BACKOFF_MS
  const maxRestarts = Number.isInteger(options.maxRestarts) ? options.maxRestarts : DEFAULT_MAX_RESTARTS
  const stableMs = Number.isFinite(options.stableMs) ? options.stableMs : DEFAULT_STABLE_MS
  const crashWindowMs = Number.isFinite(options.crashWindowMs)
    ? options.crashWindowMs
    : DEFAULT_CRASH_WINDOW_MS
  const maxCrashesInWindow = Number.isInteger(options.maxCrashesInWindow)
    ? options.maxCrashesInWindow
    : DEFAULT_MAX_CRASHES_PER_WINDOW
  const now = options.now || Date.now
  const schedule = options.setTimeout || setTimeout
  const unschedule = options.clearTimeout || clearTimeout
  const log = options.log || (() => {})

  let active = true
  const timers = new Map()
  const slots = new Map()

  function slot(role) {
    if (!slots.has(role)) {
      slots.set(role, { restarts: 0, upSince: null, pending: false, crashes: [], stopped: false })
    }
    return slots.get(role)
  }

  function markAlive(role) {
    slot(role).upSince = now()
  }

  function sleep(ms) {
    return new Promise(resolve => {
      const timer = schedule(() => {
        timers.delete(timer)
        resolve()
      }, ms)
      timers.set(timer, resolve)
    })
  }

  async function handleExit(role, info = {}) {
    const s = slot(role)
    if (!active) return { action: 'ignored', reason: 'stopped' }
    if (s.stopped) return { action: 'ignored', reason: 'gave-up' }
    if (s.pending) return { action: 'ignored', reason: 'pending' }

    const t = now()
    s.crashes = s.crashes.filter(ts => t - ts < crashWindowMs)
    s.crashes.push(t)

    if (s.upSince !== null && t - s.upSince >= stableMs) s.restarts = 0
    s.upSince = null

    const windowHit = s.crashes.length >= maxCrashesInWindow
    if (windowHit || s.restarts >= maxRestarts) {
      const reason = windowHit ? 'crash-loop' : 'budget-exhausted'
      s.stopped = true
      log(
        reason === 'crash-loop'
          ? `${role}: ${Math.round(crashWindowMs / 60000)} 分钟内崩溃 ${s.crashes.length} 次，判定为崩溃循环，停止自愈`
          : `${role}: 连续崩溃已达上限（${maxRestarts} 次），不再重启`,
      )
      onGiveUp(role, { ...info, reason, crashesInWindow: s.crashes.length })
      return {
        action: 'give-up',
        restarts: s.restarts,
        reason,
        crashesInWindow: s.crashes.length,
      }
    }

    s.pending = true
    const attempt = s.restarts + 1
    const delay = backoffMs[Math.min(s.restarts, backoffMs.length - 1)]
    s.restarts = attempt

    try {
      log(`${role}: 非预期退出（code=${info.code} signal=${info.signal || ''}），${delay}ms 后第 ${attempt} 次重启`)
      await sleep(delay)
      if (!active) return { action: 'ignored', reason: 'stopped' }
      const result = await restart(role, attempt, info)
      if (result && result.ok) {
        markAlive(role)
        log(`${role}: 第 ${attempt} 次重启成功`)
        return { action: 'restart', attempt, result }
      }
      log(`${role}: 第 ${attempt} 次重启失败（${(result && (result.reason || result.message)) || 'unknown'}）`)
    } catch (err) {
      log(`${role}: 第 ${attempt} 次重启抛错（${(err && err.message) || err}）`)
    } finally {
      s.pending = false
    }

    return handleExit(role, { ...info, restartFailed: true })
  }

  function stop() {
    active = false
    for (const [timer, resolve] of timers) {
      unschedule(timer)
      resolve()
    }
    timers.clear()
  }

  function snapshot(role) {
    const s = slot(role)
    return {
      restarts: s.restarts,
      pending: s.pending,
      active,
      stopped: s.stopped,
      crashesInWindow: s.crashes.length,
    }
  }

  return { handleExit, markAlive, stop, snapshot }
}

module.exports = {
  createSupervisor,
  DEFAULT_BACKOFF_MS,
  DEFAULT_MAX_RESTARTS,
  DEFAULT_STABLE_MS,
  DEFAULT_CRASH_WINDOW_MS,
  DEFAULT_MAX_CRASHES_PER_WINDOW,
}
