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

function collapse(text: string): string {
  return text.replace(/\s+/g, ' ').trim()
}
