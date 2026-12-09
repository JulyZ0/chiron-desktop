import type { ChatItem } from './chat-types'

export interface SearchOptions {
  caseSensitive?: boolean
}

export function findMatches(
  items: readonly ChatItem[],
  query: string,
  options: SearchOptions = {},
): number[] {
  const raw = query.trim()
  if (!raw) return []
  const needle = options.caseSensitive ? raw : raw.toLowerCase()
  const hits: number[] = []
  for (let i = 0; i < items.length; i++) {
    const text = searchableText(items[i])
    if (!text) continue
    const haystack = options.caseSensitive ? text : text.toLowerCase()
    if (haystack.includes(needle)) hits.push(i)
  }
  return hits
}

export function searchableText(item: ChatItem | undefined): string {
  if (!item) return ''
  if (item.kind === 'text' || item.kind === 'reasoning') return item.content || ''
  return ''
}

export function matchExcerpt(text: string, query: string, radius = 24): string {
  const raw = query.trim()
  if (!raw) return ''
  const at = text.toLowerCase().indexOf(raw.toLowerCase())
  if (at < 0) return collapse(text.slice(0, radius * 2))
  const start = Math.max(0, at - radius)
  const end = Math.min(text.length, at + raw.length + radius)
  const lead = start > 0 ? '…' : ''
  const trail = end < text.length ? '…' : ''
  return `${lead}${collapse(text.slice(start, end))}${trail}`
}

function collapse(text: string): string {
  return text.replace(/\s+/g, ' ').trim()
}
