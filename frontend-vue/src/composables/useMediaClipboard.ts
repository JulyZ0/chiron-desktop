import { computed, ref } from 'vue'

import {
  clipboardStorageKey,
  EMPTY_CLIPBOARD,
  parseClipboard,
  pruneClipboard,
  serializeClipboard,
  type ClipboardPayload,
} from '../views/media/clipboard'

function makeKey(tenantId: string, userId: string): string {
  return clipboardStorageKey(tenantId, userId)
}

export function useMediaClipboard() {
  const payload = ref<ClipboardPayload>(EMPTY_CLIPBOARD)
  let currentKey = ''

  function syncKey(tenantId: string, userId: string): void {
    const key = makeKey(tenantId, userId)
    if (key === currentKey) return
    currentKey = key
    try {
      payload.value = parseClipboard(sessionStorage.getItem(key))
    } catch {
      payload.value = EMPTY_CLIPBOARD
    }
  }

  function write(next: ClipboardPayload): void {
    payload.value = next
    if (!currentKey) return
    try {
      if (next.ids.length === 0) sessionStorage.removeItem(currentKey)
      else sessionStorage.setItem(currentKey, serializeClipboard(next))
    } catch {
    }
  }

  function clear(): void {
    write(EMPTY_CLIPBOARD)
  }

  function prune(aliveIds: ReadonlySet<string>): ClipboardPayload {
    const pruned = pruneClipboard(payload.value, aliveIds)
    if (pruned !== payload.value) write(pruned)
    return pruned
  }

  const hasContent = computed(() => payload.value.ids.length > 0)

  const isCutting = computed(() => payload.value.mode === 'cut' && payload.value.ids.length > 0)

  return { payload, hasContent, isCutting, syncKey, write, clear, prune }
}
