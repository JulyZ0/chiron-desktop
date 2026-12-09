import { t } from '../i18n'

export interface KbCitation {
  kb_id: string
  doc_id: string
  doc_name: string
  page: number | null
  block_id: string
  snippet: string
}

function asString(value: unknown): string {
  return typeof value === 'string' ? value.trim() : ''
}

function asPage(value: unknown): number | null {
  return typeof value === 'number' && Number.isFinite(value) && value > 0 ? Math.floor(value) : null
}

export function normalizeKbCitations(raw: unknown): KbCitation[] {
  if (!Array.isArray(raw)) return []
  const out: KbCitation[] = []
  const seen = new Set<string>()
  for (const item of raw) {
    if (!item || typeof item !== 'object') continue
    const record = item as Record<string, unknown>
    const citation: KbCitation = {
      kb_id: asString(record.kb_id),
      doc_id: asString(record.doc_id),
      doc_name: asString(record.doc_name) || asString(record.name),
      page: asPage(record.page),
      block_id: asString(record.block_id),
      snippet: asString(record.snippet),
    }
    if (!citation.kb_id && !citation.doc_id && !citation.doc_name) continue
    const key = `${citation.kb_id}|${citation.doc_id}|${citation.doc_name}|${citation.page ?? ''}|${citation.block_id}|${citation.snippet.slice(0, 80)}`
    if (seen.has(key)) continue
    seen.add(key)
    out.push(citation)
  }
  return out
}

export function buildKbCitationLink(citation: Partial<KbCitation> | null | undefined): string {
  const kbId = asString(citation?.kb_id)
  if (!kbId) return ''
  const base = `/knowledge/${encodeURIComponent(kbId)}`
  const docId = asString(citation?.doc_id)
  if (!docId) return base
  const params = new URLSearchParams({ doc: docId })
  const page = asPage(citation?.page)
  if (page) params.set('page', String(page))
  return `${base}?${params.toString()}`

}

export function kbCitationLabel(citation: Partial<KbCitation> | null | undefined): string {
  const name = asString(citation?.doc_name) || ''
  const page = asPage(citation?.page)
  const base = name || t('knowledge.document')
  return page ? t('knowledge.citation_doc_page', { doc: base, page }) : base
}

export interface KbCitationView {
  key: string
  label: string
  to: string
  snippet: string
}

export function kbCitationViews(
  raw: unknown,
  options: { linkable?: boolean } = {},
): KbCitationView[] {
  const linkable = options.linkable !== false
  return normalizeKbCitations(raw).map((citation, index) => ({
    key: `${citation.kb_id}-${citation.doc_id}-${index}`,
    label: kbCitationLabel(citation),
    to: linkable ? buildKbCitationLink(citation) : '',
    snippet: citation.snippet,
  }))
}

const INTERNAL_KB_LINK_PREFIXES = ['/knowledge', '/chat', '/agents', '/kb/']

export function isInternalAppLink(href: string): boolean {
  const value = asString(href)
  if (!value || !value.startsWith('/')) return false
  return INTERNAL_KB_LINK_PREFIXES.some(prefix => value === prefix || value.startsWith(`${prefix}/`) || value.startsWith(`${prefix}?`))
}
