export interface UploadOwner {
  userId: string
  tenantId: string
  mode: string
  origin: string
}

export interface UploadEnvelope {
  v: 2
  uploadId: string
  owner: UploadOwner
  fingerprint: string
  savedAt: string
}

export const UPLOAD_ENVELOPE_VERSION = 2

export function normalizeUploadOwner(raw: Partial<UploadOwner> | undefined | null): UploadOwner {
  return {
    userId: String(raw?.userId ?? ''),
    tenantId: String(raw?.tenantId ?? ''),
    mode: String(raw?.mode ?? ''),
    origin: String(raw?.origin ?? '').trim(),
  }
}

export function sameUploadOwner(a: UploadOwner, b: UploadOwner): boolean {
  return (
    a.userId === b.userId &&
    a.tenantId === b.tenantId &&
    a.mode === b.mode &&
    a.origin === b.origin
  )
}

export function canPersistUpload(owner: UploadOwner): boolean {
  return Boolean(owner.userId) && Boolean(owner.origin)
}

export function encodeUploadEnvelope(input: {
  uploadId: string
  owner: UploadOwner
  fingerprint: string
  savedAt?: string
}): string {
  const uploadId = String(input.uploadId || '')
  const owner = normalizeUploadOwner(input.owner)
  if (!uploadId) return ''
  if (!canPersistUpload(owner)) return ''
  const envelope: UploadEnvelope = {
    v: UPLOAD_ENVELOPE_VERSION,
    uploadId,
    owner,
    fingerprint: String(input.fingerprint || ''),
    savedAt: input.savedAt || new Date().toISOString(),
  }
  return JSON.stringify(envelope)
}

export type UploadEnvelopeVerdict =
  | { usable: true; uploadId: string }
  | { usable: false; reason: 'empty' | 'legacy' | 'malformed' | 'owner-mismatch' | 'fingerprint-mismatch' }

export function decodeUploadEnvelope(
  raw: string | null | undefined,
  current: UploadOwner,
  expectedFingerprint?: string,
): UploadEnvelopeVerdict {
  const text = String(raw ?? '').trim()
  if (!text) return { usable: false, reason: 'empty' }

  let parsed: unknown
  try {
    parsed = JSON.parse(text)
  } catch {
    return { usable: false, reason: 'legacy' }
  }
  if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
    return { usable: false, reason: 'malformed' }
  }
  const env = parsed as Partial<UploadEnvelope>
  if (env.v !== UPLOAD_ENVELOPE_VERSION) return { usable: false, reason: 'malformed' }
  const uploadId = typeof env.uploadId === 'string' ? env.uploadId : ''
  if (!uploadId) return { usable: false, reason: 'malformed' }

  const storedOwner = normalizeUploadOwner(env.owner)
  if (!sameUploadOwner(storedOwner, normalizeUploadOwner(current))) {
    return { usable: false, reason: 'owner-mismatch' }
  }
  if (expectedFingerprint !== undefined && String(env.fingerprint || '') !== expectedFingerprint) {
    return { usable: false, reason: 'fingerprint-mismatch' }
  }
  return { usable: true, uploadId }
}

export function uploadStorageKey(input: {
  purpose: string
  parentId?: string
  fingerprint: string
}): string {
  const parent = String(input.parentId || '')
  return `chunk-upload:${input.purpose}:${parent}:${input.fingerprint}`
}
