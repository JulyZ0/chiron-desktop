'use strict'
const os = require('node:os')
const path = require('node:path')

const RUNTIME_PROBE_CODE = [
  'import importlib, pkgutil, sys',
  'missing = []',
  'try:',
  '    import app',
  'except Exception as e:',
  '    print("MISS app: %s: %s" % (type(e).__name__, e))',
  '    sys.exit(1)',
  'def _onerror(name):',
  '    print("MISS %s: %s" % (name, sys.exc_info()[1]))',
  '    missing.append(name)',
  'mods = list(pkgutil.walk_packages(app.__path__, "app.", onerror=_onerror))',
  'for m in mods:',
  '    try:',
  '        importlib.import_module(m.name)',
  '    except Exception as e:',
  '        print("MISS %s: %s: %s" % (m.name, type(e).__name__, e))',
  '        missing.append(m.name)',
  'sys.exit(1 if missing else 0)',
].join('\n')

const PROBE_ENV = {
  APP_SECRET: 'chiron-runtime-probe-placeholder-secret-0000000000',
  JWT_SECRET: 'chiron-runtime-probe-placeholder-jwt-secret-00000000',
}

function probeDataEnv(baseDir) {
  const root = path.join(baseDir, 'chiron-runtime-probe')
  return {
    SKILL_STORE_PATH: path.join(root, 'skills'),
    MEDIA_STORE_PATH: path.join(root, 'media'),
    KNOWLEDGE_LOCAL_PATH: path.join(root, 'knowledge'),
    PLUGIN_DATA_DIR: path.join(root, 'plugins'),
    SANDBOX_ROOT: path.join(root, 'sandbox'),
    LOG_DIR: path.join(root, 'logs'),
  }
}

function extractMissingModule(output) {
  const match = String(output || '').match(/No module named ['"]?([A-Za-z_][\w.]*)/)
  return match ? match[1] : ''
}

function probeRuntime(spawnSync, pythonPath, cwd, options = {}) {
  if (!pythonPath) {
    return { ok: false, reason: 'missing', message: '未提供解释器路径' }
  }
  if (typeof spawnSync !== 'function') {
    return { ok: true, reason: 'unverified', message: '' }
  }

  let result
  try {
    result = spawnSync(pythonPath, ['-c', RUNTIME_PROBE_CODE], {
      timeout: options.timeout || 30000,
      windowsHide: true,
      encoding: 'utf8',
      ...(cwd ? { cwd } : {}),
      env: {
        ...process.env,
        ...PROBE_ENV,
        ...probeDataEnv(os.tmpdir()),
        PYTHONNOUSERSITE: '1',
        ...(options.env || {}),
      },
    })
  } catch (err) {
    return {
      ok: false,
      reason: 'probe-failed',
      message: err && err.message ? err.message : String(err),
    }
  }

  if (result && result.status === 0) {
    return { ok: true, reason: 'ok', message: '' }
  }

  const output = String((result && (result.stderr || '')) + (result && (result.stdout || '')) || '')
  const missing = extractMissingModule(output)
  const lastLine = output.trim().split('\n').pop() || '未知原因'
  return {
    ok: false,
    reason: missing ? 'missing-dependency' : 'probe-failed',
    missingModule: missing,
    message: missing
      ? `解释器 ${pythonPath} 缺少模块 ${missing}`
      : `解释器 ${pythonPath} 无法导入随包的本地代码：${lastLine}`,
  }
}

module.exports = {
  RUNTIME_PROBE_CODE,
  PROBE_ENV,
  probeDataEnv,
  extractMissingModule,
  probeRuntime,
}
