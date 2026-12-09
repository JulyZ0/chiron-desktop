import { computed, nextTick, ref, watch } from 'vue'

import { findMatches } from '../components/chat/transcriptSearch'
import type { ChatItem } from '../components/chat/chat-types'

export interface TranscriptSearchDeps {
  items: () => readonly ChatItem[]
  focus: (index: number) => void
}

export function useTranscriptSearch(deps: TranscriptSearchDeps) {
  const { items, focus } = deps

  const searchOpen = ref(false)
  const searchQuery = ref('')
  const searchCursor = ref(0)
  const searchInputRef = ref<HTMLInputElement | null>(null)
  const searchMatches = computed(() => findMatches(items(), searchQuery.value))
  watch(searchQuery, () => {
    searchCursor.value = 0
  })

  function openSearch() {
    searchOpen.value = true
    nextTick(() => searchInputRef.value?.focus())
  }

  function closeSearch() {
    searchOpen.value = false
    searchQuery.value = ''
  }

  function gotoMatch(delta: number) {
    const hits = searchMatches.value
    if (!hits.length) return
    searchCursor.value = (searchCursor.value + delta + hits.length) % hits.length
    focus(hits[searchCursor.value]!)
  }

  return {
    searchOpen,
    searchQuery,
    searchCursor,
    searchInputRef,
    searchMatches,
    openSearch,
    closeSearch,
    gotoMatch,
  }
}
