export const TAG_MAX_LEN = 64

export function normalizeTag(raw: unknown): string {
  const text = typeof raw === 'string' ? raw.trim() : ''
  if (!text) return ''
  const chars = Array.from(text)
  return chars.length > TAG_MAX_LEN ? chars.slice(0, TAG_MAX_LEN).join('') : text
}

export function mergeTagOptions(
  used: readonly string[],
  preset: readonly string[] = [],
): string[] {
  const seen = new Set<string>()
  const out: string[] = []
  for (const tag of [...preset, ...used]) {
    const value = typeof tag === 'string' ? tag.trim() : ''
    if (!value || seen.has(value)) continue
    seen.add(value)
    out.push(value)
  }
  return out
}
