export const INK_MAX_STAGGER = 12

export const INK_MAX_TAIL_CHARS = 2000

export interface RevealSlice {
  prefix: string
  tail: string[]
  overflow: boolean
}

export function revealSlice(text: string, baseChars: number): RevealSlice {
  const chars = Array.from(text || '')
  const base = Math.min(Math.max(Math.trunc(baseChars) || 0, 0), chars.length)
  const tailChars = chars.slice(base)
  const overflow = tailChars.length > INK_MAX_TAIL_CHARS
  return {
    prefix: chars.slice(0, base).join(''),
    tail: overflow ? [] : tailChars,
    overflow,
  }
}

export function inkIndexFor(i: number): number {
  return Math.min(Math.max(i, 0), INK_MAX_STAGGER)
}

export function nextBaseChars(before: string, now: string): number {
  const prev = Array.from(before || '').length
  const next = Array.from(now || '').length
  return next >= prev ? prev : 0
}
