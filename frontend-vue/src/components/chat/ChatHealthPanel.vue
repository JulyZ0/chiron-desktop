<script setup lang="ts">
import { computed, ref } from 'vue'
import { message } from 'ant-design-vue'
import { useI18n } from 'vue-i18n'
import { isComponentUp, type ComponentsHealth } from '@/api/systemHealth'
import { useDeviceStore } from '@/stores/device'

const { t } = useI18n()
const device = useDeviceStore()

const props = defineProps<{
  components?: ComponentsHealth | null
}>()

const restarting = ref('')

function canRestart(key: string): boolean {
  if (!device.isDesktop) return false
  if (restarting.value) return false
  return key === 'engine' || key === 'gateway'
}

async function restart(key: string): Promise<void> {
  if (!canRestart(key)) return
  restarting.value = key
  try {
    const result = await device.restartComponent(key)
    if (result.ok) {
      message.success(t('common.component_restart_ok', { name: key }))
    } else if (result.reason === 'unsupported') {
      message.warning(t('common.component_restart_unsupported'))
    } else {
      message.error(
        t('common.component_restart_failed', {
          detail: result.message || result.reason || 'unknown',
        }),
      )
    }
  } finally {
    restarting.value = ''
  }
}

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

  const en = mk('engine', 'python-engine')
  en.details.push(`RSS: ${bytesOf('engine', 'rss_bytes')}`)

  const gw = mk('gateway', 'gateway')
  const gwh = c.gateway as Record<string, unknown> | undefined
  gw.up = true
  gw.details.push(`heap: ${bytesOf('gateway', 'heap_bytes')}`)
  gw.details.push(`sys: ${bytesOf('gateway', 'sys_bytes')}`)
  if (typeof gwh?.goroutines === 'number') gw.details.push(`goroutines: ${gwh.goroutines}`)
  if (typeof gwh?.uptime_seconds === 'number') gw.details.push(`uptime: ${Math.round(gwh.uptime_seconds)}s`)

  return [pg, rd, en, gw]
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
        <button
          v-if="canRestart(row.key)"
          type="button"
          class="chp-btn"
          :disabled="Boolean(restarting)"
          :aria-busy="restarting === row.key"
          @click="restart(row.key)"
        >
          {{ restarting === row.key ? $t('common.component_restarting') : $t('common.component_restart') }}
        </button>
        <span
          v-if="row.error"
          class="chp-err"
          :title="row.error"
        >{{ row.error }}</span>
      </li>
    </ul>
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
</style>
