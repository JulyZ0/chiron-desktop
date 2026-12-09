import { summarizePdf } from './pdfStructure'

export interface PdfWorkerRequest {
  id: number
  bytes: ArrayBuffer
}

export type PdfWorkerResponse =
  | { id: number; ok: true; summary: { pages: number; sizes: Array<[number, number]> } }
  | { id: number; ok: false; reason: string }

interface WorkerScope {
  addEventListener(type: 'message', listener: (event: MessageEvent<PdfWorkerRequest>) => void): void
  postMessage(message: PdfWorkerResponse): void
}

const scope = globalThis as unknown as WorkerScope

scope.addEventListener('message', (event) => {
  const request = event.data
  const id = typeof request?.id === 'number' ? request.id : 0
  try {
    const result = summarizePdf(new Uint8Array(request.bytes))
    if (result.ok) {
      scope.postMessage({ id, ok: true, summary: result.summary })
    } else {
      scope.postMessage({ id, ok: false, reason: result.reason })
    }
  } catch (error) {
    scope.postMessage({ id, ok: false, reason: error instanceof Error ? error.message : 'worker-crashed' })
  }
})
