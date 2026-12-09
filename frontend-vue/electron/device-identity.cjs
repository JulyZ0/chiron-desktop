const crypto = require('node:crypto')
const fs = require('node:fs')
const path = require('node:path')

const KEY_FILE = 'device-key.pem'
const PROOF_VERSION = 1

function proofMessage({ deviceId, issuedAt, nonce }) {
  return [
    `chiron-device-proof/v${PROOF_VERSION}`,
    `device_id=${deviceId}`,
    `issued_at=${issuedAt}`,
    `nonce=${nonce}`,
  ].join('\n')
}

function ensureDeviceIdentity(options = {}) {
  const dir = String(options.dir || '').trim()
  const log = typeof options.log === 'function' ? options.log : () => {}
  const file = path.join(dir, options.keyFile || KEY_FILE)
  if (!dir) return { ok: false, reason: 'no-dir' }

  try {
    const existing = fs.readFileSync(file, 'utf8')
    const privateKey = crypto.createPrivateKey(existing)
    return describeIdentity(privateKey)
  } catch (err) {
    if (err && err.code !== 'ENOENT') {
      log('warn', `device identity 读取失败：${err?.message || err}`)
      return { ok: false, reason: 'read-failed' }
    }
  }

  try {
    const { privateKey, publicKey } = crypto.generateKeyPairSync('ed25519')
    const pem = privateKey.export({ type: 'pkcs8', format: 'pem' })
    fs.mkdirSync(dir, { recursive: true })
    fs.writeFileSync(file, pem, { mode: 0o600 })
    return describeIdentity(privateKey)
  } catch (err) {
    log('warn', `device identity 生成失败：${err?.message || err}`)
    return { ok: false, reason: 'generate-failed' }
  }
}

function describeIdentity(privateKey) {
  const publicKey = crypto.createPublicKey(privateKey)
  const publicRaw = publicKey.export({ type: 'spki', format: 'der' })
  return {
    ok: true,
    privateKey,
    publicKey,
    publicKeySpki: publicRaw.toString('base64'),
    keyId: crypto.createHash('sha256').update(publicRaw).digest('hex').slice(0, 32),
  }
}

function buildDeviceProof(input = {}) {
  const identity = input.identity
  if (!identity || !identity.privateKey) throw new Error('device identity unavailable')
  const deviceId = String(input.deviceId || '').trim()
  if (!deviceId) throw new Error('device id required')
  const issuedAt = Number(input.issuedAt) || Date.now()
  const nonce = String(input.nonce || crypto.randomBytes(16).toString('hex'))
  const signature = crypto.sign(
    null,
    Buffer.from(proofMessage({ deviceId, issuedAt, nonce }), 'utf8'),
    identity.privateKey,
  ).toString('base64')
  return {
    version: PROOF_VERSION,
    nonce,
    issued_at: issuedAt,
    signature,
    public_key: identity.publicKeySpki,
    key_id: identity.keyId,
  }
}

function verifyDeviceProof(input = {}) {
  const proof = input.proof || {}
  if (proof.version !== PROOF_VERSION) return false
  const deviceId = String(input.deviceId || '').trim()
  if (!deviceId) return false
  let publicKey = input.publicKey
  if (!publicKey) {
    try {
      publicKey = crypto.createPublicKey({
        key: Buffer.from(String(proof.public_key || ''), 'base64'),
        format: 'der',
        type: 'spki',
      })
    } catch {
      return false
    }
  }
  try {
    return crypto.verify(
      null,
      Buffer.from(proofMessage({
        deviceId,
        issuedAt: proof.issued_at,
        nonce: proof.nonce,
      }), 'utf8'),
      publicKey,
      Buffer.from(String(proof.signature || ''), 'base64'),
    )
  } catch {
    return false
  }
}

module.exports = {
  KEY_FILE,
  PROOF_VERSION,
  proofMessage,
  ensureDeviceIdentity,
  buildDeviceProof,
  verifyDeviceProof,
}
