const GATE_REASON = 'data-dir-acl-failed'

function createSensitiveStoreGate(options = {}) {
  const log = typeof options.log === 'function' ? options.log : () => {}
  let state = { allowed: false, reason: 'not-evaluated', skipped: false }

  function applyHardenResult(result) {
    const ok = Boolean(result && result.ok)
    const skipped = Boolean(result && result.skipped)
    const reason = String((result && result.reason) || (ok ? 'ok' : 'unknown'))
    state = { allowed: ok, reason, skipped }
    if (!ok) {
      log('error', `敏感目录加固未通过（${reason}${skipped ? ', skipped' : ''}）：拒绝写入 token/secret`)
    }
    return { ...state }
  }

  function refusal(kind) {
    const what = String(kind || 'secret')
    return {
      ok: false,
      reason: GATE_REASON,
      message: `敏感数据目录加固未通过（${state.reason}），已拒绝写入 ${what}`,
    }
  }

  return {
    applyHardenResult,
    isAllowed: () => state.allowed,
    state: () => ({ ...state }),
    refusal,
  }
}

module.exports = { GATE_REASON, createSensitiveStoreGate }
