export type RovingDir = 'ltr' | 'rtl'
export type RovingIntent = 'prev' | 'next' | 'first' | 'last'

export const ROVING_KEY_MAP: Readonly<Record<string, RovingIntent>> = {
  ArrowLeft: 'prev',
  ArrowUp: 'prev',
  ArrowRight: 'next',
  ArrowDown: 'next',
  PageUp: 'first',
  Home: 'first',
  PageDown: 'last',
  End: 'last',
}

export function documentDir(): RovingDir {
  if (typeof document === 'undefined') return 'ltr'
  return document.documentElement.getAttribute('dir') === 'rtl' ? 'rtl' : 'ltr'
}

export function resolveRovingIntent(key: string, dir: RovingDir = 'ltr'): RovingIntent | null {
  let k = key
  if (dir === 'rtl') {
    if (key === 'ArrowLeft') k = 'ArrowRight'
    else if (key === 'ArrowRight') k = 'ArrowLeft'
  }
  return ROVING_KEY_MAP[k] ?? null
}

export function nextRovingIndex(
  current: number,
  total: number,
  intent: RovingIntent,
  loop = true,
): number {
  if (total <= 0) return -1
  let i = current
  if (intent === 'first') i = 0
  else if (intent === 'last') i = total - 1
  else if (intent === 'prev') i = current - 1
  else i = current + 1
  if (loop) return ((i % total) + total) % total
  return Math.max(0, Math.min(total - 1, i))
}

export function rovingTabIndex(index: number, activeIndex: number): 0 | -1 {
  return index === activeIndex ? 0 : -1
}
