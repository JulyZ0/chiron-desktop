export const PRIVATE_KEY_PREFIXES: readonly string[] = [
  'chiron:composer-history',
  'chat_sessions',
  'chiron:chat-setup-tour',
  'chiron:outbox',
  'chiron:ui-sounds',
  'chiron:shortcuts',
  'chunk-upload',
]

export function privateKey(base: string, userId?: string | null): string {
  return `${base}:${userId || 'anonymous'}`
}

export function clearPrivateStorage(): void {
  try {
    const doomed: string[] = []
    for (let i = 0; i < localStorage.length; i++) {
      const key = localStorage.key(i)
      if (!key) continue
      if (PRIVATE_KEY_PREFIXES.some(prefix => key === prefix || key.startsWith(`${prefix}:`))) {
        doomed.push(key)
      }
    }
    for (const key of doomed) localStorage.removeItem(key)
  } catch {
  }
}
