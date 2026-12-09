export interface GenerationGuard {
  bump: () => number
  current: () => number
  isCurrent: (ticket: number) => boolean
}

export function createGenerationGuard(): GenerationGuard {
  let generation = 0
  return {
    bump() {
      generation += 1
      return generation
    },
    current() {
      return generation
    },
    isCurrent(ticket: number) {
      return ticket === generation
    },
  }
}

export interface KeyedGuard extends GenerationGuard {
  ticket: (key: string) => { generation: number; key: string }
  isValid: (t: { generation: number; key: string } | null | undefined) => boolean
}

export function createKeyedGuard(readKey: () => string): KeyedGuard {
  const base = createGenerationGuard()
  return {
    ...base,
    ticket(key: string) {
      return { generation: base.current(), key: String(key ?? '') }
    },
    isValid(t) {
      if (!t) return false
      if (t.key !== String(readKey() ?? '')) return false
      return base.isCurrent(t.generation)
    },
  }
}
