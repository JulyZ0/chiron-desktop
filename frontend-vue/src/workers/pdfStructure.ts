export interface PdfSummary {
  pages: number
  sizes: Array<[number, number]>
}

export type PdfParseResult =
  | { ok: true; summary: PdfSummary }
  | { ok: false; reason: string }

const HEADER_PROBE_BYTES = 1024

const MAX_SCAN_BYTES = 48 * 1024 * 1024

const MAX_SIZES = 512

const MAX_PAGES = 200_000

const PAGE_OBJECT_RE = /\/Type\s*\/Page(?![a-zA-Z])/g
const MEDIA_BOX_RE = /\/MediaBox\s*\[\s*(-?\d+(?:\.\d+)?)\s+(-?\d+(?:\.\d+)?)\s+(-?\d+(?:\.\d+)?)\s+(-?\d+(?:\.\d+)?)\s*\]/g
const PAGE_TREE_COUNT_RE = /\/Count\s+(\d+)/g

function toByteString(bytes: Uint8Array): string {
  const CHUNK = 0x4000
  let out = ''
  for (let offset = 0; offset < bytes.length; offset += CHUNK) {
    const slice = bytes.subarray(offset, Math.min(offset + CHUNK, bytes.length))
    out += String.fromCharCode(...slice)
  }
  return out
}

function round2(value: number): number {
  return Math.round(value * 100) / 100
}

export function summarizePdf(bytes: Uint8Array): PdfParseResult {
  if (!bytes || bytes.byteLength === 0) return { ok: false, reason: 'empty' }
  if (bytes.byteLength > MAX_SCAN_BYTES) return { ok: false, reason: 'too-large-to-scan' }

  const header = toByteString(bytes.subarray(0, Math.min(HEADER_PROBE_BYTES, bytes.byteLength)))
  if (!header.includes('%PDF-')) return { ok: false, reason: 'not-pdf' }

  const text = toByteString(bytes)

  const sizes: Array<[number, number]> = []
  for (const match of text.matchAll(MEDIA_BOX_RE)) {
    const x0 = Number(match[1])
    const y0 = Number(match[2])
    const x1 = Number(match[3])
    const y1 = Number(match[4])
    if (![x0, y0, x1, y1].every(Number.isFinite)) continue
    const width = round2(Math.abs(x1 - x0))
    const height = round2(Math.abs(y1 - y0))
    if (width <= 0 || height <= 0) continue
    sizes.push([width, height])
    if (sizes.length >= MAX_SIZES) break
  }

  const pageObjects = (text.match(PAGE_OBJECT_RE) ?? []).length
  if (pageObjects > 0 && pageObjects <= MAX_PAGES) {
    return { ok: true, summary: { pages: pageObjects, sizes } }
  }

  let maxCount = 0
  for (const match of text.matchAll(PAGE_TREE_COUNT_RE)) {
    const count = Number(match[1])
    if (Number.isFinite(count) && count > maxCount) maxCount = count
  }
  if (maxCount > 0 && maxCount <= MAX_PAGES) {
    return { ok: true, summary: { pages: maxCount, sizes: [] } }
  }

  return { ok: false, reason: 'no-page-structure' }
}
