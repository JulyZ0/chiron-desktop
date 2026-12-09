let pending = false
let pendingText = ''

const EVENT = 'chiron:quick-ask'
const TEXT_EVENT = 'chiron:quick-ask-text'

export function requestQuickAsk(): void {
  pending = true
  window.dispatchEvent(new Event(EVENT))
}

export function consumeQuickAsk(): boolean {
  if (!pending) return false
  pending = false
  return true
}

export function onQuickAsk(cb: () => void): () => void {
  const handler = (): void => {
    pending = false
    cb()
  }
  window.addEventListener(EVENT, handler)
  return () => window.removeEventListener(EVENT, handler)
}

export function submitQuickAskText(text: string): void {
  const value = String(text || '').trim()
  if (!value) return
  pendingText = value
  window.dispatchEvent(new Event(TEXT_EVENT))
}

export function consumeQuickAskText(): string {
  const value = pendingText
  pendingText = ''
  return value
}

export function onQuickAskText(cb: (text: string) => void): () => void {
  const handler = (): void => {
    const value = consumeQuickAskText()
    if (value) cb(value)
  }
  window.addEventListener(TEXT_EVENT, handler)
  return () => window.removeEventListener(TEXT_EVENT, handler)
}
