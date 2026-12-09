import type { PdfSummary } from '../workers/pdfStructure'

export type { PdfSummary }

export interface PdfWorkerLike {
  onmessage: ((event: MessageEvent) => void) | null
  onerror: ((event: ErrorEvent) => void) | null
  postMessage(message: unknown, transfer: Transferable[]): void
  terminate(): void
}

export interface ParsePdfSummaryOptions {
  timeoutMs?: number
  createWorker?: () => PdfWorkerLike | null
}

export const DEFAULT_PDF_WORKER_TIMEOUT_MS = 4000

function createModuleWorker(): PdfWorkerLike | null {
  if (typeof Worker === 'undefined') return null
  return new Worker(new URL('../workers/pdfParse.worker.ts', import.meta.url), { type: 'module' })
}

function readSummary(data: unknown): PdfSummary | null {
  if (!data || typeof data !== 'object') return null
  const message = data as { ok?: unknown; summary?: unknown }
  if (message.ok !== true) return null
  if (!message.summary || typeof message.summary !== 'object') return null

  const { pages, sizes } = message.summary as { pages?: unknown; sizes?: unknown }
  if (typeof pages !== 'number' || !Number.isInteger(pages) || pages <= 0) return null
  if (!Array.isArray(sizes)) return null

  const parsedSizes: Array<[number, number]> = []
  for (const entry of sizes) {
    if (!Array.isArray(entry) || entry.length !== 2) return null
    const width = entry[0] as unknown
    const height = entry[1] as unknown
    if (typeof width !== 'number' || typeof height !== 'number') return null
    if (!Number.isFinite(width) || !Number.isFinite(height)) return null
    parsedSizes.push([width, height])
  }
  return { pages, sizes: parsedSizes }
}

export function parsePdfSummary(
  bytes: ArrayBuffer,
  options: ParsePdfSummaryOptions = {},
): Promise<PdfSummary | null> {
  if (!(bytes instanceof ArrayBuffer) || bytes.byteLength === 0) return Promise.resolve(null)

  const createWorker = options.createWorker ?? createModuleWorker
  let worker: PdfWorkerLike | null = null
  try {
    worker = createWorker()
  } catch {
    return Promise.resolve(null)
  }
  if (!worker) return Promise.resolve(null)

  const target = worker
  const timeoutMs = options.timeoutMs ?? DEFAULT_PDF_WORKER_TIMEOUT_MS

  return new Promise<PdfSummary | null>((resolve) => {
    let settled = false

    const finish = (value: PdfSummary | null) => {
      if (settled) return
      settled = true
      clearTimeout(timer)
      try {
        target.terminate()
      } catch {
      }
      resolve(value)
    }

    const timer = setTimeout(() => finish(null), timeoutMs)

    target.onmessage = (event) => finish(readSummary(event.data))
    target.onerror = () => finish(null)

    try {
      target.postMessage({ id: 1, bytes }, [bytes])
    } catch {
      finish(null)
    }
  })
}
