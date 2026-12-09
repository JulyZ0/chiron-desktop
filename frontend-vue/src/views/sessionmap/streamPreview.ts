import type { ChatItem } from '../../components/chat/chat-types'

export const STREAM_PREVIEW_MAX_CHARS = 240

export function pickStreamPreview(items: readonly ChatItem[]): string {
  for (let i = items.length - 1; i >= 0; i -= 1) {
    const item = items[i]
    if (!item) continue
    if (item.kind === 'text') {
      if (item.role !== 'assistant' || !item.streaming) continue
      return tail(item.content)
    }
    if (item.kind === 'reasoning') {
      if (!item.streaming) continue
      return tail(item.content)
    }
  }
  return ''
}

function tail(text: string): string {
  const trimmed = text.trim()
  if (trimmed.length <= STREAM_PREVIEW_MAX_CHARS) return trimmed
  return `…${trimmed.slice(-STREAM_PREVIEW_MAX_CHARS)}`
}
