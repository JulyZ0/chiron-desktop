export function parseStreamId(id: string): { ms: number; seq: number } | null {
  const dash = id.indexOf('-')
  if (dash <= 0 || dash === id.length - 1) return null
  const msPart = id.slice(0, dash)
  const seqPart = id.slice(dash + 1)
  if (!/^\d+$/.test(msPart) || !/^\d+$/.test(seqPart)) return null
  const ms = Number(msPart)
  const seq = Number(seqPart)
  if (!Number.isSafeInteger(ms) || !Number.isSafeInteger(seq)) return null
  return { ms, seq }
}

export function isNewerStreamId(id: string, last: string): boolean {
  if (!last) return true
  const next = parseStreamId(id)
  const prev = parseStreamId(last)
  if (!next || !prev) return true
  if (next.ms !== prev.ms) return next.ms > prev.ms
  return next.seq > prev.seq
}
