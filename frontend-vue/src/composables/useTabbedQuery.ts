import { ref, watch, type Ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'

export interface TabbedQueryOptions {
  routePath: string
  defaultTab: string
  tabKeys: readonly string[]
}

export interface TabbedQueryState {
  activeTab: Ref<string>
  visited: Ref<Set<string>>
  select: (key: string | number) => void
}

export function useTabbedQuery(opts: TabbedQueryOptions): TabbedQueryState {
  const route = useRoute()
  const router = useRouter()

  function normalizeTab(v: unknown): string {
    if (typeof v === 'string' && opts.tabKeys.includes(v)) return v
    return opts.defaultTab
  }

  const activeTab = ref<string>(normalizeTab(route.query.tab))
  const visited = ref<Set<string>>(new Set([activeTab.value]))

  watch(activeTab, (t) => {
    visited.value = new Set([...visited.value, t])
  })

  watch(() => route.query.tab, (v) => {
    activeTab.value = normalizeTab(v)
  })

  function select(key: string | number): void {
    const t = normalizeTab(key)
    if (t === activeTab.value) return
    activeTab.value = t
    void router.replace({ path: opts.routePath, query: { tab: t } })
  }

  return { activeTab, visited, select }
}
