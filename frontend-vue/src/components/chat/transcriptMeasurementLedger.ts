export interface Ledger {
  stage(key: string, size: number): void
  publish(): ReadonlyMap<string, number> | null
  sizes(): ReadonlyMap<string, number>
  committedCount(): number
  pendingCount(): number
  discard(): void
}

export function createLedger(): Ledger {
  const committed = new Map<string, number>()
  let staged: Map<string, number> | null = null

  return {
    stage(key, size) {
      if (!key || !Number.isFinite(size) || size < 0) return
      if (!staged) staged = new Map()
      staged.set(key, size)
    },

    publish() {
      const batch = staged
      staged = null
      if (!batch || batch.size === 0) return null

      let changed = false
      for (const [k, v] of batch) {
        if (committed.get(k) !== v) { changed = true; break }
      }
      if (!changed) return null

      const next = new Map(committed)
      for (const [k, v] of batch) next.set(k, v)
      committed.clear()
      for (const [k, v] of next) committed.set(k, v)
      return new Map(next)
    },

    sizes() {
      return committed
    },

    committedCount() {
      return committed.size
    },

    pendingCount() {
      return staged ? staged.size : 0
    },

    discard() {
      staged = null
    },
  }
}
