const { app, safeStorage } = require('electron')
const fs = require('node:fs')
const path = require('node:path')
const tokenOrigin = require('./token-origin.cjs')

function tokenPath() {
  return path.join(app.getPath('userData'), 'token.bin')
}

async function removeStoredToken() {
  try {
    await fs.promises.rm(tokenPath(), { force: true })
    return true
  } catch {
    return false
  }
}

async function readTokenResult(expectedOrigin) {
  try {
    if (!(await safeStorage.isAsyncEncryptionAvailable())) {
      return { token: '', cleared: false, reason: 'encryption-unavailable' }
    }
    const encrypted = await fs.promises.readFile(tokenPath())
    const { result, shouldReEncrypt } = await safeStorage.decryptStringAsync(encrypted)
    const verdict = tokenOrigin.evaluateStoredToken(result, expectedOrigin)
    if (verdict.clear) {
      await removeStoredToken()
      return { token: '', cleared: true, reason: verdict.reason }
    }
    if (shouldReEncrypt && verdict.token) {
      const decoded = tokenOrigin.decodeEnvelope(result)
      if (decoded.ok) await writeToken(decoded.token, decoded.origin)
    }
    return { token: verdict.token, cleared: false, reason: verdict.reason }
  } catch (err) {
    if (err && err.code === 'ENOENT') return { token: '', cleared: false, reason: 'empty' }
    return { token: '', cleared: false, reason: 'error' }
  }
}

async function readToken(expectedOrigin) {
  return (await readTokenResult(expectedOrigin)).token
}

async function writeToken(token, origin) {
  const value = String(token ?? '')
  if (!value) return removeStoredToken()
  let envelope
  try {
    envelope = tokenOrigin.encodeEnvelope({ token: value, origin })
  } catch {
    return false
  }
  try {
    if (!(await safeStorage.isAsyncEncryptionAvailable())) return false
    const file = tokenPath()
    await fs.promises.mkdir(path.dirname(file), { recursive: true })
    const encrypted = await safeStorage.encryptStringAsync(envelope)
    await fs.promises.writeFile(file, encrypted, { mode: 0o600 })
    return true
  } catch {
    return false
  }
}

async function clearToken() {
  return removeStoredToken()
}

module.exports = { tokenPath, readToken, readTokenResult, writeToken, clearToken }
