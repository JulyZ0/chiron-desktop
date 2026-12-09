export interface ViewportHost {
  scrollTop: number
  scrollHeight: number
  clientHeight: number
}

export interface TranscriptViewportOptions {
  leaseMs?: number
  bottomThreshold?: number
  now?: () => number
}

export interface TranscriptViewport {
  noteUserInput(): void
  handleScroll(el: ViewportHost): void
  follow(el: ViewportHost): boolean
  restore(el: ViewportHost, offset: number): void
  toTop(el: ViewportHost): void
  afterStructuralChange(el: ViewportHost, offset: number): void
  isUserOwned(): boolean
  isAtBottom(el: ViewportHost): boolean
  release(): void
}

export function createTranscriptViewport(
  opts: TranscriptViewportOptions = {},
): TranscriptViewport {
  const leaseMs = opts.leaseMs ?? 1200
  const bottomThreshold = opts.bottomThreshold ?? 4
  const now = opts.now ?? (() => Date.now())

  let pendingOffset: number | null = null
  let leaseUntil = 0

  function isUserOwned(): boolean {
    return now() < leaseUntil
  }

  function isAtBottom(el: ViewportHost): boolean {
    return el.scrollHeight - el.scrollTop - el.clientHeight <= bottomThreshold
  }

  function bottomOffset(el: ViewportHost): number {
    return Math.max(0, el.scrollHeight - el.clientHeight)
  }

  function write(el: ViewportHost, offset: number): boolean {
    if (Math.abs(el.scrollTop - offset) <= 1) {
      pendingOffset = null
      return false
    }
    el.scrollTop = offset
    pendingOffset = offset
    return true
  }

  return {
    noteUserInput() {
      leaseUntil = now() + leaseMs
    },

    handleScroll(el: ViewportHost) {
      if (pendingOffset !== null) {
        const expected = pendingOffset
        pendingOffset = null
        if (Math.abs(el.scrollTop - expected) <= 1) return
      }
      leaseUntil = now() + leaseMs
    },

    follow(el: ViewportHost): boolean {
      if (isUserOwned()) return false
      return write(el, bottomOffset(el))
    },

    restore(el: ViewportHost, offset: number) {
      write(el, offset)
    },

    toTop(el: ViewportHost) {
      write(el, 0)
    },

    afterStructuralChange(el: ViewportHost, offset: number) {
      if (write(el, offset)) pendingOffset = el.scrollTop
    },

    isUserOwned,
    isAtBottom,

    release() {
      leaseUntil = 0
      pendingOffset = null
    },
  }
}
