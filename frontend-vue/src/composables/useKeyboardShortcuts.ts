import { onMounted, onUnmounted, ref, type Ref } from 'vue'

import { privateKey } from '../utils/privateStorage'

export interface ShortcutDef {
  id: string
  defaultKeys: string
  customizable?: boolean
}

export interface ShortcutBinding extends ShortcutDef {
  handler: (e: KeyboardEvent) => void
  when?: () => boolean
  preventDefault?: boolean
}

interface ParsedCombo {
  key: string
  ctrl: boolean
  meta: boolean
  shift: boolean
  alt: boolean
}

const KEY_ALIASES: Record<string, string> = {
  ' ': 'space',
  arrowup: 'up',
  arrowdown: 'down',
  arrowleft: 'left',
  arrowright: 'right',
  esc: 'escape',
  del: 'delete',
}

function normalizeKey(raw: string): string {
  const lower = raw.toLowerCase()
  return KEY_ALIASES[lower] ?? lower
}

export function parseCombo(combo: string, isMac: boolean): ParsedCombo {
  const parts = combo
    .toLowerCase()
    .split('+')
    .map(s => s.trim())
    .filter(Boolean)
  const key = normalizeKey(parts[parts.length - 1] ?? '')
  const has = (m: string) => parts.slice(0, -1).includes(m)
  return {
    key,
    ctrl: has('ctrl') || (has('mod') && !isMac),
    meta: has('meta') || (has('mod') && isMac),
    shift: has('shift'),
    alt: has('alt'),
  }
}

export function matchesCombo(e: KeyboardEvent, combo: ParsedCombo): boolean {
  return (
    normalizeKey(e.key) === combo.key &&
    e.ctrlKey === combo.ctrl &&
    e.metaKey === combo.meta &&
    e.shiftKey === combo.shift &&
    e.altKey === combo.alt
  )
}

export function eventToCombo(e: KeyboardEvent, isMac: boolean): string {
  const key = normalizeKey(e.key)
  if (['control', 'meta', 'shift', 'alt'].includes(key)) return ''
  const parts: string[] = []
  const isMod = isMac ? e.metaKey : e.ctrlKey
  if (isMod) parts.push('mod')
  if (!isMac && e.metaKey) parts.push('meta')
  if (isMac && e.ctrlKey) parts.push('ctrl')
  if (e.altKey) parts.push('alt')
  if (e.shiftKey) parts.push('shift')
  parts.push(key)
  return parts.join('+')
}

export function comboLabel(combo: string, isMac: boolean): string {
  return combo
    .split('+')
    .map(p => {
      const t = p.trim().toLowerCase()
      if (t === 'mod') return isMac ? '⌘' : 'Ctrl'
      if (t === 'ctrl') return isMac ? '⌃' : 'Ctrl'
      if (t === 'meta') return isMac ? '⌘' : 'Meta'
      if (t === 'alt') return isMac ? '⌥' : 'Alt'
      if (t === 'shift') return isMac ? '⇧' : 'Shift'
      if (t === 'escape') return 'Esc'
      if (t === 'space') return 'Space'
      return t.toUpperCase()
    })
    .join(isMac ? '' : '+')
}

export interface UseKeyboardShortcutsOptions {
  bindings: ShortcutBinding[]
  storageBase?: string
  userId?: string | null
}

export interface KeyboardShortcutsApi {
  keysOf: (id: string) => string
  setKeys: (id: string, keys: string) => { ok: true } | { ok: false; conflictWith: string }
  resetKeys: (id: string) => void
  resetAll: () => void
  conflictOf: (id: string, keys: string) => string | null
  definitions: Ref<ShortcutDef[]>
}

const overrideStores = new Map<string, Ref<Record<string, string>>>()

function overrideStoreOf(storageKey: string): Ref<Record<string, string>> {
  const existing = overrideStores.get(storageKey)
  if (existing) {
    if (readStored(storageKey) === null && Object.keys(existing.value).length > 0) {
      existing.value = {}
    }
    return existing
  }

  const store = ref<Record<string, string>>(readStored(storageKey) ?? {})
  overrideStores.set(storageKey, store)
  return store
}

function readStored(storageKey: string): Record<string, string> | null {
  try {
    const raw = localStorage.getItem(storageKey)
    if (!raw) return null
    const parsed = JSON.parse(raw)
    return parsed && typeof parsed === 'object' ? (parsed as Record<string, string>) : null
  } catch {
    return null
  }
}

export function useShortcutPreferences(opts: {
  specs: readonly ShortcutDef[]
  storageBase?: string
  userId?: string | null
}): KeyboardShortcutsApi {
  const { specs, storageBase = 'chiron:shortcuts', userId = null } = opts
  const store = overrideStoreOf(privateKey(storageBase, userId))

  function persist() {
    try {
      localStorage.setItem(privateKey(storageBase, userId), JSON.stringify(store.value))
    } catch {
    }
  }

  function keysOf(id: string): string {
    const override = store.value[id]
    if (override) return override
    return specs.find(s => s.id === id)?.defaultKeys ?? ''
  }

  function conflictOf(id: string, keys: string): string | null {
    const normalized = keys.toLowerCase()
    for (const s of specs) {
      if (s.id === id) continue
      if (keysOf(s.id).toLowerCase() === normalized) return s.id
    }
    return null
  }

  function setKeys(id: string, keys: string): { ok: true } | { ok: false; conflictWith: string } {
    const conflict = conflictOf(id, keys)
    if (conflict) return { ok: false, conflictWith: conflict }
    store.value = { ...store.value, [id]: keys }
    persist()
    return { ok: true }
  }

  function resetKeys(id: string) {
    const next = { ...store.value }
    delete next[id]
    store.value = next
    persist()
  }

  function resetAll() {
    store.value = {}
    persist()
  }

  const definitions = ref<ShortcutDef[]>(
    specs.map(s => ({ id: s.id, defaultKeys: s.defaultKeys, customizable: s.customizable })),
  )

  return { keysOf, setKeys, resetKeys, resetAll, conflictOf, definitions }
}

export function useKeyboardShortcuts(opts: UseKeyboardShortcutsOptions): KeyboardShortcutsApi {
  const { bindings, storageBase = 'chiron:shortcuts', userId = null } = opts
  const isMac = typeof navigator !== 'undefined' && /mac|iphone|ipad/i.test(navigator.platform || navigator.userAgent)
  const api = useShortcutPreferences({ specs: bindings, storageBase, userId })

  function isTypingTarget(e: KeyboardEvent): boolean {
    const target = e.target as HTMLElement | null
    if (!target) return false
    const tag = target.tagName
    return tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT' || target.isContentEditable
  }

  function onKeydown(e: KeyboardEvent) {
    if (e.isComposing) return
    if (isTypingTarget(e) && !e.ctrlKey && !e.metaKey && !e.altKey && e.key.length === 1) return

    for (const b of bindings) {
      if (b.when && !b.when()) continue
      const combo = parseCombo(api.keysOf(b.id), isMac)
      if (!matchesCombo(e, combo)) continue
      if (b.preventDefault !== false) e.preventDefault()
      b.handler(e)
      return
    }
  }

  onMounted(() => window.addEventListener('keydown', onKeydown))
  onUnmounted(() => window.removeEventListener('keydown', onKeydown))

  return api
}
