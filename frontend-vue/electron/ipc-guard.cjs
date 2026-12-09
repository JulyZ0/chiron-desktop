'use strict'


function checkSender(event, options = {}) {
  const isTrustedUrl = options.isTrustedUrl
  const requireMainFrame = options.requireMainFrame !== false
  const allowed = options.allowedWebContents

  const frame = event && event.senderFrame
  const sender = event && event.sender
  const webContentsId = Number((sender && sender.id) ?? NaN)

  if (!frame) {
    const fallbackUrl = typeof sender?.getURL === 'function' ? sender.getURL() : ''
    return { ok: false, reason: 'no-sender-frame', url: String(fallbackUrl || ''), webContentsId }
  }

  if (requireMainFrame && frame.parent !== null && frame.parent !== undefined) {
    return { ok: false, reason: 'not-main-frame', url: String(frame.url || ''), webContentsId }
  }

  const url = String(frame.url || '')
  if (typeof isTrustedUrl !== 'function' || !isTrustedUrl(url)) {
    return { ok: false, reason: 'untrusted-url', url, webContentsId }
  }

  if (allowed) {
    const ids = allowed instanceof Set ? allowed : new Set(allowed)
    if (ids.size > 0 && !ids.has(webContentsId)) {
      return { ok: false, reason: 'unregistered-window', url, webContentsId }
    }
  }

  return { ok: true, url, webContentsId }
}

const WINDOW_CAPABILITIES = {
  main: new Set([
    'desktop:begin-two-factor',
    'desktop:check-update',
    'desktop:clear-token',
    'desktop:confirm-two-factor',
    'desktop:copy-text',
    'desktop:disable-two-factor',
    'desktop:get-device-bridge-status',
    'desktop:get-device-id',
    'desktop:get-engine-env-settings',
    'desktop:get-global-shortcuts',
    'desktop:get-hello-availability',
    'desktop:get-model-config',
    'desktop:get-os-account',
    'desktop:get-token',
    'desktop:get-two-factor-status',
    'desktop:grant-project-root',
    'desktop:install-mount-dep',
    'desktop:install-update',
    'desktop:mount-deps-status',
    'desktop:notify-native',
    'desktop:open-path',
    'desktop:open-setup',
    'desktop:pick-directory',
    'desktop:pick-document',
    'desktop:project-roots',
    'desktop:regenerate-recovery-codes',
    'desktop:reset-two-factor',
    'desktop:restart-component',
    'desktop:restart-local-backend',
    'desktop:revoke-project-root',
    'desktop:save-engine-env-settings',
    'desktop:save-model-config',
    'desktop:save-token',
    'desktop:set-global-shortcut',
    'desktop:shell-graphics',
    'desktop:shell-process-memory',
    'desktop:tray-unread',
    'desktop:update-status',
    'desktop:verify-lock-password',
    'desktop:wipe-local-data',
  ]),
  setup: new Set([
    'desktop:get-app-info',
    'desktop:get-device-settings',
    'desktop:restart',
    'desktop:set-api-url',
    'desktop:set-mode',
    'desktop:test-api-url',
  ]),
  error: new Set(['desktop:get-app-info', 'desktop:restart']),
  quickAsk: new Set(['desktop:quick-ask-submit', 'desktop:quick-ask-cancel']),
}

function canCall(windowKind, channel) {
  const caps = WINDOW_CAPABILITIES[String(windowKind || '')]
  if (!caps) return false
  return caps.has(String(channel || ''))
}

module.exports = { checkSender, canCall, WINDOW_CAPABILITIES }
