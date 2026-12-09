import { api } from '../api'
import {
  canPersistUpload,
  decodeUploadEnvelope,
  encodeUploadEnvelope,
  normalizeUploadOwner,
  uploadStorageKey,
  type UploadOwner,
} from './uploadIdentity'

export type UploadPurpose = 'media' | 'kb_doc' | 'generic'

export interface ChunkUploadOptions {
  purpose: UploadPurpose
  parentId?: string
  category?: string
  chunkSize?: number
  concurrency?: number
}

export interface ChunkUploadHandle {
  uploadId: string
  onProgress: (fn: (pct: number) => void) => void
  pause: () => void
  resume: () => void
  abort: () => void
  done: Promise<{ file_url: string; upload_id: string; size: number; asset_id?: string; duplicate?: boolean }>
}

const DEFAULT_CHUNK = 2 * 1024 * 1024
const DEFAULT_CONCURRENCY = 3

const sleep = (ms: number) => new Promise<void>(r => setTimeout(r, ms))

function currentUploadOwner(): UploadOwner {
  let userId = ''
  let tenantId = ''
  try {
    const stored = JSON.parse(localStorage.getItem('user') || '{}') as {
      id?: unknown
      tenant_id?: unknown
      tenantId?: unknown
    }
    if (typeof stored.id === 'string') userId = stored.id
    const tenant = stored.tenant_id ?? stored.tenantId
    if (typeof tenant === 'string') tenantId = tenant
    else if (typeof tenant === 'number') tenantId = String(tenant)
  } catch {
  }
  let mode = ''
  try {
    mode = String((globalThis as { __chironDeviceMode?: string }).__chironDeviceMode || '')
  } catch {
    mode = ''
  }
  return normalizeUploadOwner({
    userId,
    tenantId,
    mode,
    origin: typeof window !== 'undefined' ? window.location?.origin || '' : '',
  })
}

async function uploadChunk(uploadId: string, index: number, blob: Blob): Promise<void> {
  await api.put(`/v1/uploads/${uploadId}/chunks/${index}`, blob, {
    headers: { 'Content-Type': 'application/octet-stream' },
    timeout: 120000,
  })
}

export async function createChunkUpload(file: File, opts: ChunkUploadOptions): Promise<ChunkUploadHandle> {
  const chunkSize = opts.chunkSize || DEFAULT_CHUNK
  const concurrency = Math.max(1, opts.concurrency || DEFAULT_CONCURRENCY)
  const chunkCount = Math.max(1, Math.ceil(file.size / chunkSize))

  const fileFingerprint = `${file.name}:${file.size}:${file.lastModified}:${chunkSize}`
  const owner = currentUploadOwner()
  const storageKey = uploadStorageKey({
    purpose: opts.purpose,
    parentId: opts.parentId,
    fingerprint: fileFingerprint,
  })
  const storedRaw = localStorage.getItem(storageKey)
  const verdict = decodeUploadEnvelope(storedRaw, owner, fileFingerprint)
  let uploadId = verdict.usable ? verdict.uploadId : ''
  if (!verdict.usable && storedRaw) {
    localStorage.removeItem(storageKey)
  }
  let received: number[] = []
  if (uploadId) {
    try {
      const res = await api.get(`/v1/uploads/${uploadId}`)
      received = (res.data?.data?.received_chunks as number[]) || []
    } catch {
      uploadId = ''
    }
  }
  if (!uploadId) {
    const res = await api.post('/v1/uploads', {
      name: file.name,
      size: file.size,
      mime_type: file.type || '',
      purpose: opts.purpose,
      parent_id: opts.parentId || '',
      category: opts.category || '',
      chunk_size: chunkSize,
    })
    uploadId = res.data?.data?.upload_id
    if (uploadId && canPersistUpload(owner)) {
      localStorage.setItem(
        storageKey,
        encodeUploadEnvelope({ uploadId, owner, fingerprint: fileFingerprint }),
      )
    }
  }

  const receivedSet = new Set(received)
  let paused = false
  let aborted = false
  let doneCount = receivedSet.size
  const progressFns: Array<(p: number) => void> = []
  const notify = () => {
    const pct = Math.min(99, Math.round((doneCount / chunkCount) * 100))
    progressFns.forEach(fn => fn(pct))
  }

  const runChunk = async (index: number) => {
    if (aborted || receivedSet.has(index)) return
    const start = index * chunkSize
    const end = Math.min(file.size, start + chunkSize)
    const blob = file.slice(start, end)
    for (let attempt = 0; attempt < 3; attempt++) {
      try {
        await uploadChunk(uploadId, index, blob)
        receivedSet.add(index)
        doneCount++
        notify()
        return
      } catch (e) {
        if (aborted) return
        if (attempt === 2) throw e
        await sleep(1000 * 2 ** attempt)
      }
    }
  }

  const donePromise = (async () => {
    let idx = 0
    const worker = async () => {
      while (true) {
        if (aborted) throw new Error('upload aborted')
        if (paused) { await sleep(200); continue }
        const i = idx++
        if (i >= chunkCount) return
        await runChunk(i)
      }
    }
    const workers = Array.from({ length: Math.min(concurrency, chunkCount) }, () => worker())
    await Promise.all(workers)
    if (aborted) throw new Error('upload aborted')
    const res = await api.post(`/v1/uploads/${uploadId}/complete`)
    localStorage.removeItem(storageKey)
    const data = res.data?.data
    progressFns.forEach(fn => fn(100))
    return data as { file_url: string; upload_id: string; size: number; asset_id?: string; duplicate?: boolean }
  })()

  return {
    uploadId,
    onProgress: (fn) => { progressFns.push(fn); fn(Math.min(99, Math.round((doneCount / chunkCount) * 100))) },
    pause: () => { paused = true },
    resume: () => { paused = false },
    abort: () => { aborted = true },
    done: donePromise,
  }
}
