export const TALLY_TTL_MS = 10 * 60 * 1000

export const TALLY_DELAY_MS = 1500

type Settled<T> = { at: number; value: T }
type InFlight<T> = { flight: Promise<T> }
type Entry<T> = Settled<T> | InFlight<T>

export interface TallyReadOptions {
  force?: boolean
  ttl?: number
  now?: () => number
}

export interface TallyPeekOptions {
  ttl?: number
  now?: () => number
}

export interface TallyCache {
  load: <T>(key: string, fetcher: () => Promise<T>, options?: TallyReadOptions) => Promise<T>
  peek: <T>(key: string, options?: TallyPeekOptions) => T | undefined
  inFlight: (key: string) => boolean
  invalidate: (key?: string) => void
}

export function createTallyCache(defaultTtl: number = TALLY_TTL_MS): TallyCache {
  const entries = new Map<string, Entry<unknown>>()

  async function load<T>(
    key: string,
    fetcher: () => Promise<T>,
    options: TallyReadOptions = {},
  ): Promise<T> {
    const now = options.now ?? Date.now
    const ttl = options.ttl ?? defaultTtl

    if (options.force) entries.delete(key)

    const held = entries.get(key) as Entry<T> | undefined
    if (held && 'flight' in held) return held.flight
    if (held && now() - held.at < ttl) return held.value

    const flight: Promise<T> = (async () => fetcher())()
    const entry: InFlight<T> = { flight }
    entries.set(key, entry)

    try {
      const value = await flight
      if (entries.get(key) === entry) entries.set(key, { at: now(), value })
      return value
    } catch (error) {
      if (entries.get(key) === entry) entries.delete(key)
      throw error
    }
  }

  function peek<T>(key: string, options: TallyPeekOptions = {}): T | undefined {
    const held = entries.get(key) as Entry<T> | undefined
    if (!held || 'flight' in held) return undefined
    const now = options.now ?? Date.now
    return now() - held.at < (options.ttl ?? defaultTtl) ? held.value : undefined
  }

  function inFlight(key: string): boolean {
    const held = entries.get(key)
    return held !== undefined && 'flight' in held
  }

  function invalidate(key?: string): void {
    if (key === undefined) entries.clear()
    else entries.delete(key)
  }

  return { load, peek, inFlight, invalidate }
}

export const tallyCache: TallyCache = createTallyCache()

export interface TallyScheduleOptions {
  delayMs?: number
  onStart?: () => void
  onError?: (error: unknown) => void
  now?: () => number
}

export function scheduleTally<T>(
  cache: TallyCache,
  key: string,
  fetcher: () => Promise<T>,
  onValue: (value: T) => void,
  options: TallyScheduleOptions = {},
): () => void {
  const known = cache.peek<T>(key, { now: options.now })
  if (known !== undefined) {
    onValue(known)
    return () => {}
  }
  options.onStart?.()

  const handle = setTimeout(() => {
    cache.load(key, fetcher, { now: options.now }).then(
      (value) => { onValue(value) },
      (error) => { options.onError?.(error) },
    )
  }, options.delayMs ?? TALLY_DELAY_MS)

  return () => { clearTimeout(handle) }
}
