<script setup lang="ts">
// 能力与依赖面板。
//
// 一次性覆盖 #4/#7/#8/#9：pageindex-service、Chromium、cua-driver 缺什么、
// 为什么缺、怎么补，都在这里说清楚；引导页复用同一组件，避免两处逻辑分叉。
import { onMounted, onUnmounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { message } from 'ant-design-vue'

import {
  capabilityProgress,
  cancelCapability,
  importCapability,
  installCapability,
  listCapabilities,
  phaseLabel,
  type CapabilityProgress,
  type CapabilityState,
} from '@/api/capabilities'

const { t } = useI18n()

const items = ref<CapabilityState[]>([])
const progress = ref<Record<string, CapabilityProgress>>({})
const busy = ref<Record<string, boolean>>({})
const loading = ref(false)
const loadError = ref('')
let pollTimer: ReturnType<typeof setInterval> | null = null

function installing(name: string): boolean {
  const phase = progress.value[name]?.phase
  return phase === 'resolve' || phase === 'download' || phase === 'verify' || phase === 'extract'
}

function percentOf(name: string): number {
  const p = progress.value[name]
  if (!p || !p.total) return 0
  return Math.min(100, Math.round((p.bytes / p.total) * 100))
}

async function refresh(): Promise<void> {
  loading.value = true
  loadError.value = ''
  try {
    items.value = await listCapabilities()
  } catch (err) {
    loadError.value = (err as Error)?.message || String(err)
  } finally {
    loading.value = false
  }
}

async function pollOnce(): Promise<void> {
  const names = items.value.filter(i => installing(i.name)).map(i => i.name)
  if (!names.length) {
    stopPolling()
    return
  }
  let finished = false
  for (const name of names) {
    try {
      const next = await capabilityProgress(name)
      if (next) progress.value[name] = next
      if (next && (next.phase === 'done' || next.phase === 'failed')) {
        finished = true
        if (next.phase === 'failed') {
          message.error(next.error || t('settings.capabilities_phase_failed'))
        }
      }
    } catch {
      // 单次轮询失败不打断；下一次继续。
    }
  }
  if (finished) {
    await refresh()
    stopPolling()
  }
}

// 轮询按需启动：没有安装任务时不留定时器（空闲期不该每 800ms 唤醒一次）。
function stopPolling(): void {
  if (pollTimer) {
    clearInterval(pollTimer)
    pollTimer = null
  }
}

function ensurePolling(): void {
  if (pollTimer) return
  pollTimer = setInterval(() => { void pollOnce() }, 800)
}

async function startInstall(name: string): Promise<void> {
  busy.value[name] = true
  try {
    await installCapability(name)
    progress.value[name] = { name, phase: 'resolve', bytes: 0, total: 0 }
    ensurePolling()
  } catch (err) {
    message.error((err as Error)?.message || String(err))
  } finally {
    busy.value[name] = false
  }
}

async function stopInstall(name: string): Promise<void> {
  try {
    await cancelCapability(name)
  } catch (err) {
    message.error((err as Error)?.message || String(err))
  }
}

async function doImport(name: string): Promise<void> {
  const path = window.prompt(t('settings.capabilities_import_prompt'))
  if (!path) return
  busy.value[name] = true
  try {
    const result = await importCapability(name, path)
    if (result.ok) {
      message.success(t('settings.capabilities_import_ok'))
      await refresh()
    } else {
      message.error(result.message || t('settings.capabilities_phase_failed'))
    }
  } catch (err) {
    message.error((err as Error)?.message || String(err))
  } finally {
    busy.value[name] = false
  }
}

onMounted(async () => {
  await refresh()
})
onUnmounted(() => {
  stopPolling()
})
</script>

<template>
  <div class="cap-panel">
    <div class="cap-head">
      <span class="cap-title">{{ t('settings.capabilities_title') }}</span>
      <button
        type="button"
        class="cap-btn"
        :disabled="loading"
        @click="refresh"
      >{{ t('settings.capabilities_refresh') }}</button>
    </div>

    <p
      v-if="loadError"
      class="cap-error"
    >{{ loadError }}</p>

    <ul class="cap-list">
      <li
        v-for="item in items"
        :key="item.name"
        class="cap-row"
      >
        <div class="cap-row__main">
          <code class="cap-name">{{ item.name }}</code>
          <span
            class="cap-badge"
            :class="{
              'cap-badge--ok': item.installed || item.bundled,
              'cap-badge--warn': !item.installed && !item.bundled,
            }"
          >
            {{ item.bundled
              ? t('settings.capabilities_bundled')
              : item.installed ? t('settings.capabilities_installed') : t('settings.capabilities_missing') }}
          </span>
          <span class="cap-version">{{ item.version }}</span>
        </div>

        <p
          v-if="item.hint"
          class="cap-hint"
        >{{ item.hint }}</p>

        <div class="cap-progress">
          <div
            v-if="installing(item.name)"
            class="cap-bar"
          >
            <div
              class="cap-bar__fill"
              :style="{ width: `${percentOf(item.name)}%` }"
            />
          </div>
          <span
            v-if="progress[item.name]"
            class="cap-phase"
          >{{ phaseLabel(progress[item.name].phase, t) }}</span>
          <span
            v-if="progress[item.name]?.error"
            class="cap-error"
          >{{ progress[item.name].error }}</span>
        </div>

        <div
          v-if="!item.bundled && !item.installed"
          class="cap-actions"
        >
          <button
            v-if="!installing(item.name)"
            type="button"
            class="cap-btn"
            :disabled="busy[item.name] || !item.installable"
            :title="item.installable ? '' : t('settings.capabilities_no_source')"
            @click="startInstall(item.name)"
          >{{ t('settings.capabilities_install') }}</button>
          <button
            v-else
            type="button"
            class="cap-btn"
            @click="stopInstall(item.name)"
          >{{ t('settings.capabilities_cancel') }}</button>
          <button
            type="button"
            class="cap-btn"
            :disabled="busy[item.name]"
            @click="doImport(item.name)"
          >{{ t('settings.capabilities_import') }}</button>
        </div>
      </li>
    </ul>
  </div>
</template>

<style scoped>
.cap-panel { display: flex; flex-direction: column; gap: 10px; }
.cap-head { display: flex; align-items: center; justify-content: space-between; gap: 8px; }
.cap-title { font-size: var(--fs-base); font-weight: var(--fw-semibold); color: var(--text-primary); }
.cap-list { list-style: none; margin: 0; padding: 0; display: flex; flex-direction: column; gap: 10px; }
.cap-row {
  display: flex; flex-direction: column; gap: 6px; padding: 10px;
  border: var(--hairline-width) solid var(--border-default);
  border-radius: var(--sig-radius-button);
  background: var(--panel-bg);
}
.cap-row__main { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
.cap-name { font-family: var(--font-mono); color: var(--text-primary); }
.cap-version { font-size: var(--fs-xs); color: var(--text-tertiary); }
.cap-badge {
  font-size: var(--fs-xs); padding: 1px 6px; border-radius: var(--radius-sm);
  border: var(--hairline-width) solid var(--border-default);
}
.cap-badge--ok { color: var(--success, #22c55e); border-color: var(--success, #22c55e); }
.cap-badge--warn { color: var(--warning, #f59e0b); border-color: var(--warning, #f59e0b); }
.cap-hint { margin: 0; font-size: var(--fs-sm); color: var(--text-secondary); }
.cap-progress { display: flex; align-items: center; gap: 8px; }
.cap-bar {
  flex: 1; height: 4px; border-radius: var(--radius-full);
  background: var(--bg-secondary); overflow: hidden;
}
.cap-bar__fill { height: 100%; background: var(--accent);}
.cap-phase { font-size: var(--fs-xs); color: var(--text-tertiary); }
.cap-error { font-size: var(--fs-xs); color: var(--danger, #ef4444); }
.cap-actions { display: flex; gap: 6px; }
.cap-btn {
  padding: 2px 10px;
  border: var(--hairline-width) solid var(--border-default);
  border-radius: var(--radius-sm);
  background: var(--bg-secondary);
  color: var(--text-secondary);
  font-size: var(--fs-xs);
  cursor: pointer;
}
.cap-btn:disabled { opacity: 0.5; cursor: not-allowed; }
</style>
