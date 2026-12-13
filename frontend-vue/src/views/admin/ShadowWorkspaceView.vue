<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { message } from 'ant-design-vue'
import { useI18n } from 'vue-i18n'
import AdminPage from '@/components/admin/AdminPage.vue'
import {
  getWorkspaceIsolation,
  listShadows,
  sweepShadows,
  type ShadowUsageList,
  type WorkspaceIsolationSettings,
} from '../../api'
import { serverErrorMessage } from '../../utils/apiError'
import { formatAgo, formatBytes, normalizeUsageList } from '../../utils/shadowUsage'

const { t } = useI18n()

const loading = ref(false)
const loadError = ref('')
const settings = ref<WorkspaceIsolationSettings | null>(null)
const usage = ref<ShadowUsageList | null>(null)
const sweeping = ref(false)

const shadowEnabled = computed(() => settings.value?.workspace_mode === 'shadow')
const items = computed(() => usage.value?.items ?? [])

const columns = computed(() => [
  { key: 'project', title: t('settings.shadow_usage_col_project'), dataIndex: 'project_id' },
  { key: 'size', title: t('settings.shadow_usage_col_size'), width: 110 },
  { key: 'changes', title: t('settings.shadow_usage_col_changes'), width: 110 },
  { key: 'age', title: t('settings.shadow_usage_col_age'), width: 110 },
  { key: 'state', title: t('settings.shadow_usage_col_state'), width: 130 },
])

const volumeSummary = computed(() => {
  const info = usage.value?.volume
  if (!info) return ''
  const parts: string[] = []
  if (info.fs) parts.push(info.fs.toUpperCase())
  if (info.free_bytes) {
    parts.push(t('settings.shadow_volume_free', { size: formatBytes(info.free_bytes) }))
  }
  parts.push(
    info.same_volume_as_source
      ? t('settings.shadow_volume_same')
      : t('settings.shadow_volume_cross'),
  )
  if (info.cow && info.cow !== 'none') parts.push(`CoW: ${info.cow}`)
  return parts.join(' · ')
})

const usageSummary = computed(() => {
  const data = usage.value
  if (!data) return '—'
  return t('settings.shadow_usage_total', {
    count: data.items.length,
    used: formatBytes(data.total_bytes),
    quota: formatBytes(data.quota_bytes),
    ttl: Math.round(data.ttl_seconds / 86400),
  })
})

async function load() {
  loading.value = true
  loadError.value = ''
  try {
    const [isolation, shadows] = await Promise.all([
      getWorkspaceIsolation(),
      listShadows(),
    ])
    settings.value = isolation
    usage.value = normalizeUsageList(shadows)
  } catch (err) {
    loadError.value = serverErrorMessage(err, t('admin.shadow_runtime.load_failed'))
  } finally {
    loading.value = false
  }
}

async function sweep() {
  if (sweeping.value) return
  sweeping.value = true
  try {
    const result = await sweepShadows()
    message.success(
      t('settings.shadow_sweep_done', {
        count: Array.isArray(result?.removed) ? result.removed.length : 0,
        size: formatBytes(result?.freed_bytes),
      }),
    )
    await load()
  } catch (err) {
    message.error(serverErrorMessage(err, t('settings.shadow_sweep_failed')))
  } finally {
    sweeping.value = false
  }
}

onMounted(load)
</script>

<template>
  <AdminPage
    :title="t('admin.shadow_runtime.page_title')"
    :description="t('admin.shadow_runtime.page_desc')"
  >
    <template #actions>
      <a-button
        :loading="loading"
        @click="load"
      >
        {{ t('settings.shadow_usage_refresh') }}
      </a-button>
      <a-button
        :loading="sweeping"
        :disabled="!shadowEnabled || !items.length"
        @click="sweep"
      >
        {{ t('settings.shadow_usage_sweep') }}
      </a-button>
    </template>

    <a-spin :spinning="loading">
      <a-alert
        v-if="loadError"
        type="error"
        show-icon
        :message="loadError"
        class="block"
      />

      <template v-else>
        <a-alert
          v-if="!shadowEnabled"
          type="info"
          show-icon
          :message="t('admin.shadow_runtime.disabled_hint')"
          class="block"
        />

        <a-descriptions
          bordered
          size="small"
          :column="2"
          class="block"
        >
          <a-descriptions-item :label="t('settings.workspace_mode_title')">
            {{ shadowEnabled ? t('settings.workspace_mode_shadow') : t('settings.workspace_mode_none') }}
          </a-descriptions-item>
          <a-descriptions-item :label="t('settings.shadow_root_title')">
            {{ usage?.root || settings?.shadow_root || '—' }}
          </a-descriptions-item>
          <a-descriptions-item :label="t('admin.shadow_runtime.volume')">
            {{ volumeSummary || '—' }}
          </a-descriptions-item>
          <a-descriptions-item :label="t('settings.shadow_usage_title')">
            {{ usageSummary }}
          </a-descriptions-item>
        </a-descriptions>

        <p class="hint">
          {{ t('settings.shadow_usage_hint') }}
        </p>

        <a-table
          v-if="items.length"
          size="small"
          :pagination="false"
          :row-key="(row: ShadowUsageList['items'][number]) => row.project_id"
          :columns="columns"
          :data-source="items"
        >
          <template #bodyCell="{ column, record }">
            <template v-if="column.key === 'project'">
              <div class="proj">
                {{ record.project_id }}
              </div>
              <div class="path">
                {{ record.real_root }}
              </div>
            </template>
            <template v-else-if="column.key === 'size'">
              {{ formatBytes(record.size_bytes) }}
            </template>
            <template v-else-if="column.key === 'changes'">
              {{ record.changes < 0 ? '—' : record.changes }}
            </template>
            <template v-else-if="column.key === 'age'">
              {{ formatAgo(record.updated_at) }}
            </template>
            <template v-else-if="column.key === 'state'">
              {{ record.busy ? t('settings.shadow_usage_busy') : record.state }}
            </template>
          </template>
        </a-table>
        <a-empty
          v-else
          :description="t('settings.shadow_usage_empty')"
        />

        <p class="hint">
          {{ t('settings.shadow_usage_sweep_hint') }}
        </p>
      </template>
    </a-spin>
  </AdminPage>
</template>

<style scoped>
.block { margin-bottom: 16px; }
.proj { font-weight: var(--fw-medium); }
.path {
  color: var(--text-muted);
  font-size: var(--fs-xs);
  word-break: break-all;
}
.hint {
  color: var(--text-muted);
  font-size: var(--fs-xs);
  margin: 8px 0 12px;
}
</style>
