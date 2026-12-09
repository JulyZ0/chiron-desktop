const {
  MODE_LABELS,
  clearMode,
  configPath,
  markApiUrlPending,
  normalizeMode,
  readDeviceSettings,
  saveMode,
} = require('./config.cjs')
const { partitionFor } = require('./shared.cjs')

const CLEAR_STORAGES = ['cookies', 'localstorage', 'indexdb', 'cachestorage', 'serviceworkers']

function optionalRequire(id) {
  try {
    return require(id)
  } catch {
    return null
  }
}

function electronApi() {
  const electron = optionalRequire('electron')
  return electron && typeof electron === 'object' ? electron : {}
}

function tokenStore() {
  const store = optionalRequire('./token-store.cjs')
  return store && typeof store.clearToken === 'function' ? store : null
}

async function stopBackend(options, prevMode, result) {
  if (typeof options.stopBackend !== 'function') return
  await options.stopBackend({ mode: prevMode })
  result.cleaned.push('backend')
}

async function clearPartition(api, mode, result, log) {
  const partition = partitionFor(mode)
  const { session } = api
  if (!session || typeof session.fromPartition !== 'function') {
    throw new Error('拿不到 Electron session，无法清理旧模式的登录状态')
  }
  const ses = session.fromPartition(partition)
  if (!ses || typeof ses.clearStorageData !== 'function') {
    throw new Error(`拿不到会话分区 ${partition}，无法清理旧模式的登录状态`)
  }
  await ses.clearStorageData({ storages: CLEAR_STORAGES })
  result.cleaned.push(`storage:${partition}`)

  if (typeof ses.clearCache === 'function') {
    await ses.clearCache()
    result.cleaned.push(`http-cache:${partition}`)
  } else {
    result.warnings.push('当前 Electron 不支持 clearCache，HTTP 缓存未清理')
  }
  if (typeof ses.clearAuthCache === 'function') {
    await ses.clearAuthCache()
    result.cleaned.push(`auth-cache:${partition}`)
  } else {
    result.warnings.push('当前 Electron 不支持 clearAuthCache，HTTP 认证缓存未清理')
  }
  log('info', `cleared partition ${partition}`)
}

async function clearCloudToken(options, result, log) {
  const store = options.tokenStore || tokenStore()
  if (!store) {
    result.warnings.push('token-store 不可用，未清除云端 token')
    return
  }
  const ok = await store.clearToken()
  if (ok === false) {
    result.warnings.push('云端 token 清除失败（系统凭据库不可用），下次登录会重新写入')
    log('warn', 'clearToken returned false')
    return
  }
  result.cleaned.push('cloud-token')
}

async function removeLocalData(api, options, result, log) {
  const fsMod = options.fs || require('node:fs')
  const pathMod = options.path || require('node:path')
  const app = api.app
  const userData = app && typeof app.getPath === 'function' ? app.getPath('userData') : ''
  if (!userData) {
    result.warnings.push('拿不到 userData 目录，本地数据未删除')
    return
  }
  const target = pathMod.join(userData, 'local')
  await fsMod.promises.rm(target, { recursive: true, force: true })
  result.deletedLocalData = true
  result.cleaned.push(`data:${target}`)
  log('warn', `deleted local data: ${target}`)
}

function restartApp(api, result, log, schedule) {
  const app = api.app
  if (!app || typeof app.relaunch !== 'function') {
    result.warnings.push('拿不到 Electron app，模式已保存，需要手动重启才能生效')
    return
  }
  app.relaunch()
  result.restarted = true
  schedule(() => {
    try {
      if (typeof app.exit === 'function') app.exit(0)
      else if (typeof app.quit === 'function') app.quit()
    } catch (err) {
      log('error', `exit after mode switch failed: ${err && err.message}`)
    }
  })
}

function rollback(previous) {
  try {
    if (previous.modeChosen) saveMode(previous.mode)
    else clearMode()
    return true
  } catch {
    return false
  }
}

async function switchMode(options = {}) {
  const nextMode = normalizeMode(options.nextMode)
  const deleteLocalData = Boolean(options.deleteLocalData)
  const restartAfter = options.restart !== false
  const api = options.electron || electronApi()
  const log = typeof options.log === 'function' ? options.log : () => {}
  const schedule =
    typeof options.scheduleExit === 'function' ? options.scheduleExit : fn => setImmediate(fn)

  const settings = readDeviceSettings()
  const prevMode = settings.mode
  const result = {
    from: prevMode,
    to: nextMode,
    cleaned: [],
    warnings: [],
    deletedLocalData: false,
    restarted: false,
    skipped: false,
    needsApiUrl: false,
  }

  if (prevMode === nextMode) {
    result.skipped = true
    log('warn', `switchMode skipped: already in ${nextMode}`)
    return result
  }

  try {
    await stopBackend(options, prevMode, result)
    await clearPartition(api, prevMode, result, log)
    await clearCloudToken(options, result, log)
    if (deleteLocalData) await removeLocalData(api, options, result, log)
    saveMode(nextMode)
    const confirmApiUrl = nextMode === 'cloud' && !options.skipApiUrlConfirm
    markApiUrlPending(confirmApiUrl)
    result.needsApiUrl = confirmApiUrl
  } catch (err) {
    const rolledBack = rollback({ mode: prevMode, modeChosen: settings.modeChosen })
    const detail = (err && err.message) || String(err)
    const hint = rolledBack
      ? `仍停留在${MODE_LABELS[prevMode] || prevMode}`
      : `模式配置可能已损坏，请检查 ${safeConfigPath()}`
    const error = new Error(`切换运行模式失败：${detail}（${hint}）`)
    error.cause = err
    error.mode = prevMode
    error.rolledBack = rolledBack
    log('error', `switchMode failed: ${detail}`)
    throw error
  }

  if (restartAfter) restartApp(api, result, log, schedule)
  return result
}

function safeConfigPath() {
  try {
    return configPath()
  } catch {
    return 'config.json'
  }
}

module.exports = { switchMode, clearPartition, CLEAR_STORAGES, partitionFor }
