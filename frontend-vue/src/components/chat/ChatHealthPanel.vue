<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { isComponentUp, type ComponentsHealth } from '@/api/systemHealth'

const { t } = useI18n()

const props = defineProps<{
  components?: ComponentsHealth | null
}>()

function formatBytes(v: unknown): string {
  if (typeof v !== 'number' || !Number.isFinite(v) || v < 0) return '—'
  if (v < 1024) return `${v} B`
  const units = ['KB', 'MB', 'GB', 'TB']
  let n = v / 1024
  let i = 0
  while (n >= 1024 && i < units.length - 1) {
    n /= 1024
    i++
  }
  return `${n < 10 ? n.toFixed(1) : Math.round(n)} ${units[i]}`
}

function bytesOf(group: string, key: string): string {
  const mem = (props.components as Record<string, unknown> | null | undefined)?.memory as
    | Record<string, Record<string, unknown>>
    | undefined
  return formatBytes(mem?.[group]?.[key])
}

interface Row {
  key: string
  label: string
  up: boolean
  details: string[]
  error: string
}

const rows = computed<Row[]>(() => {
  const c = props.components
  if (!c) return []
  const mk = (key: string, label: string): Row => {
    const h = c[key as keyof ComponentsHealth]
    const details: string[] = []
    return { key, label, up: isComponentUp(h), details, error: (h?.ping_error || h?.error || h?.reason || '') as string }
  }

  const pg = mk('postgres', 'postgres')
  const pgConns = (props.components as Record<string, unknown> | null)?.memory
    ? (props.components as unknown as { memory?: Record<string, Record<string, unknown>> }).memory?.postgres?.connections
    : undefined
  pg.details.push(`DB: ${bytesOf('postgres', 'database_bytes')}`)
  pg.details.push(`connections: ${typeof pgConns === 'number' ? pgConns : '—'}`)

  const rd = mk('redis', 'redis')
  rd.details.push(`used: ${bytesOf('redis', 'used_memory_bytes')}`)

  // 只列真实存在的两个组件：网关自身不是外部依赖，健康页不再给它一席。
  return [pg, rd]
})

// appStats 是**应用自身**的性能占用，跟随真实占用显示。
// 它不参与在线判定（它不是外部依赖），所以单独一块、没有状态点。
const appStats = computed<string[]>(() => {
  const app = (props.components as Record<string, unknown> | null | undefined)?.app as
    | Record<string, unknown>
    | undefined
  if (!app) return []
  const num = (key: string): number | null =>
    typeof app[key] === 'number' ? (app[key] as number) : null
  const parts: string[] = []
  const alloc = num('alloc_bytes')
  if (alloc !== null) parts.push(`heap ${formatBytes(alloc)}`)
  const sys = num('sys_bytes')
  if (sys !== null) parts.push(`sys ${formatBytes(sys)}`)
  const goroutines = num('goroutines')
  if (goroutines !== null) parts.push(`goroutines ${goroutines}`)
  const uptime = num('uptime_seconds')
  if (uptime !== null) parts.push(`uptime ${Math.round(uptime)}s`)
  return parts
})
</script>

<template>
  <div class="chp">
    <div
      v-if="!components"
      class="chp-empty"
    >
      —
    </div>
    <ul
      v-else
      class="chp-list"
    >
      <li
        v-for="row in rows"
        :key="row.key"
        class="chp-row"
      >
        <span
          class="chp-dot"
          :class="{ down: !row.up }"
          aria-hidden
        />
        <span class="chp-name">{{ row.label }}</span>
        <span class="chp-details">{{ row.details.filter(Boolean).join(' · ') }}</span>
        <span
          v-if="row.error"
          class="chp-err"
          :title="row.error"
        >{{ row.error }}</span>
      </li>
    </ul>
    <div
      v-if="components && appStats.length"
      class="chp-app"
    >
      <span class="chp-app__label">{{ t('common.app_performance') }}</span>
      <span class="chp-app__details">{{ appStats.join(' · ') }}</span>
    </div>
  </div>
</template>

<style scoped>
.chp { font-size: var(--fs-sm); color: var(--text-secondary); }
.chp-empty { color: var(--text-muted); text-align: center; padding: 12px 0; }
.chp-list { list-style: none; margin: 0; padding: 0; display: flex; flex-direction: column; gap: 8px; }
.chp-row { display: grid; grid-template-columns: 8px 96px 1fr auto; align-items: center; gap: 8px; }
.chp-dot { width: 8px; height: 8px; border-radius: var(--radius-full); background: var(--success, #22c55e); }
.chp-dot.down { background: var(--danger, #ef4444); }
.chp-name { font-family: var(--font-mono); color: var(--text-primary); }
.chp-details { color: var(--text-tertiary); font-variant-numeric: tabular-nums; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.chp-btn {
  padding: 1px 8px;
  border: var(--hairline-width) solid var(--border-default);
  border-radius: var(--radius-sm);
  background: var(--bg-secondary);
  color: var(--text-secondary);
  font-size: var(--fs-xs);
  cursor: pointer;
  transition: background var(--dur-fast), color var(--dur-fast), border-color var(--dur-fast);
}
.chp-btn:hover:not(:disabled) { background: var(--bg-card); color: var(--primary); border-color: var(--primary); }
.chp-btn:disabled { opacity: 0.5; cursor: not-allowed; }
.chp-btn:focus-visible { outline: 2px solid var(--border-focus); outline-offset: 1px; }
.chp-err { grid-column: 2 / -1; color: var(--warning); font-size: var(--fs-xs); overflow: hidden; text-overflow: ellipsis; }
.chp-app {
  display: flex; align-items: baseline; gap: 8px;
  margin-top: 8px; padding-top: 8px;
  border-top: var(--hairline-width) solid var(--border-default);
}
.chp-app__label { color: var(--text-secondary); flex: none; }
.chp-app__details {
  color: var(--text-tertiary); font-variant-numeric: tabular-nums;
  overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
}
</style>
