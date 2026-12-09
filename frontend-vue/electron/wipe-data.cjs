const fsDefault = require('node:fs')
const pathDefault = require('node:path')

const CLEAR_STORAGES = ['cookies', 'localstorage', 'indexdb', 'cachestorage', 'serviceworkers']

async function wipeLocalData(options = {}) {
  const electron = options.electron || {}
  const fsMod = options.fs || fsDefault
  const pathMod = options.path || pathDefault
  const log = typeof options.log === 'function' ? options.log : () => {}
  const result = { cleaned: [], warnings: [] }

  if (typeof options.stopBackend === 'function') {
    try {
      await options.stopBackend()
      result.cleaned.push('backend')
    } catch (err) {
      throw new Error(`停止本地后端失败，未执行清空：${(err && err.message) || err}`)
    }
  }

  const partition = options.partition || 'persist:chiron-local'
  const ses = electron.session && typeof electron.session.fromPartition === 'function'
    ? electron.session.fromPartition(partition)
    : null
  if (ses && typeof ses.clearStorageData === 'function') {
    await ses.clearStorageData({ storages: CLEAR_STORAGES })
    result.cleaned.push(`storage:${partition}`)
  } else {
    result.warnings.push('拿不到渲染进程会话，界面缓存未清理')
  }
  for (const method of ['clearCache', 'clearAuthCache']) {
    if (ses && typeof ses[method] === 'function') {
      await ses[method]()
      result.cleaned.push(`${method}:${partition}`)
    }
  }

  const tokenStore = options.tokenStore
  if (tokenStore && typeof tokenStore.clearToken === 'function') {
    try {
      const ok = await tokenStore.clearToken()
      if (ok === false) result.warnings.push('设备 token 清除失败（系统凭据库不可用）')
      else result.cleaned.push('device-token')
    } catch (err) {
      result.warnings.push(`设备 token 清除异常：${(err && err.message) || err}`)
    }
  }

  const app = electron.app
  const userData = app && typeof app.getPath === 'function' ? app.getPath('userData') : ''
  if (!userData) {
    throw new Error('拿不到 userData 目录，无法清空本地数据')
  }

  const removeOne = async (label, absPath) => {
    try {
      await fsMod.promises.rm(absPath, { recursive: true, force: true })
      result.cleaned.push(`${label}:${absPath}`)
    } catch (err) {
      result.warnings.push(`${label} 未能删除（${absPath}）：${(err && err.message) || err}`)
    }
  }

  await removeOne('data', pathMod.join(userData, 'local'))

  for (const [label, name] of [
    ['settings', 'config.json'],
    ['token', 'token.bin'],
    ['secrets', 'secrets.bin'],
    ['device-id', 'device-id'],
    ['approved-roots', 'approved-roots.json'],
    ['two-factor', 'two-factor.json'],
    ['runtime-state', 'runtime-state.json'],
  ]) {
    await removeOne(label, pathMod.join(userData, name))
  }

  await removeOne('updates', pathMod.join(userData, 'updates'))

  const partitions = Array.isArray(options.partitions) && options.partitions.length
    ? options.partitions
    : ['persist:chiron-local', 'persist:chiron-cloud']
  for (const name of partitions) {
    await removeOne(
      `partition:${name}`,
      pathMod.join(userData, 'Partitions', String(name).replace(/^persist:/, '')),
    )
  }

  if (options.keepLogs !== true) {
    await removeOne('logs', pathMod.join(userData, 'logs'))
  }

  log('warn', `wiped user data under: ${userData}`)

  return result
}

function relaunchAfterWipe(electron, log, schedule = fn => setImmediate(fn)) {
  const app = electron && electron.app
  if (!app || typeof app.relaunch !== 'function') {
    log('warn', '拿不到 Electron app，数据已清空但需要手动重启')
    return false
  }
  app.relaunch()
  schedule(() => {
    try {
      if (typeof app.exit === 'function') app.exit(0)
      else if (typeof app.quit === 'function') app.quit()
    } catch (err) {
      log('error', `exit after wipe failed: ${(err && err.message) || err}`)
    }
  })
  return true
}

module.exports = { wipeLocalData, relaunchAfterWipe, CLEAR_STORAGES }
