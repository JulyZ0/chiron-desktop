<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { Button, Checkbox, Empty, Input, Tag, message } from 'ant-design-vue'
import type { TableColumnsType } from 'ant-design-vue'
import { ReloadOutlined, StopOutlined, LinkOutlined, EyeOutlined } from '@ant-design/icons-vue'
import { useI18n } from 'vue-i18n'
import {
  listAdminShares,
  revokeAdminShare,
  revokeAdminShares,
  type AdminShareItem,
} from '@/api/admin'
import AdminPage from '@/components/admin/AdminPage.vue'
import AdminTable from '@/components/admin/AdminTable.vue'
import AdminErrorState from '@/components/admin/AdminErrorState.vue'
import { serverErrorMessage } from '../../utils/apiError'
import { copyTextOrThrow } from '../../utils/clipboard'
import { formatDateTime } from '../../utils/datetime'
import { resolveShareUrl, isLoopbackUrl, ShareLinkUnavailableError } from '../../utils/shareLink'

const { t } = useI18n()

const loading = ref(false)
const loadError = ref('')
const revokingId = ref('')
const items = ref<AdminShareItem[]>([])
const keyword = ref('')

const selectedKeys = ref<string[]>([])
const bulkConfirming = ref(false)
const bulkRunning = ref(false)

const detail = ref<AdminShareItem | null>(null)

const filtered = computed(() => {
  const kw = keyword.value.trim().toLowerCase()
  if (!kw) return items.value
  return items.value.filter(it =>
    [it.title, it.user_email, it.user_id, it.session_id, it.share_id]
      .some(field => (field ?? '').toLowerCase().includes(kw)))
})

const emptyText = computed(() =>
  filtered.value.length === 0 && keyword.value.trim()
    ? t('admin.share_no_results')
    : t('admin.share_empty'))

const selectedVisible = computed(() => {
  const alive = new Set(items.value.map(it => it.share_id))
  return selectedKeys.value.filter(id => alive.has(id))
})

const rowSelection = computed(() => ({
  selectedRowKeys: selectedVisible.value,
  onChange: (keys: (string | number)[]) => {
    selectedKeys.value = keys.map(String)
  },
}))

function shareUrl(item: AdminShareItem): string {
  return resolveShareUrl(item.url, window.location.origin, item.share_id)
}

function formatTime(value: string | null | undefined): string {
  if (!value) return '—'
  return formatDateTime(value, '—')
}

function sparkPoints(values: number[], width = 160, height = 36, pad = 3): string {
  if (!values.length) return ''
  const max = Math.max(1, ...values)
  const step = values.length > 1 ? (width - pad * 2) / (values.length - 1) : 0
  return values
    .map((v, i) => {
      const x = pad + step * i
      const y = height - pad - ((height - pad * 2) * v) / max
      return `${x.toFixed(1)},${y.toFixed(1)}`
    })
    .join(' ')
}

const detailDaily = computed(() => detail.value?.daily ?? [])

const columns = computed<TableColumnsType>(() => [
  { title: t('admin.share_col_title'), dataIndex: 'title', key: 'title', ellipsis: true },
  { title: t('admin.share_col_owner'), dataIndex: 'user_email', key: 'user_email', width: 200, ellipsis: true },
  { title: t('admin.share_col_messages'), dataIndex: 'message_count', key: 'message_count', width: 90 },
  { title: t('admin.share_col_views_24h'), dataIndex: 'views_24h', key: 'views_24h', width: 110 },
  { title: t('admin.share_col_views_total'), dataIndex: 'views_total', key: 'views_total', width: 100 },
  { title: t('admin.share_col_last_viewed'), dataIndex: 'last_viewed_at', key: 'last_viewed_at', width: 180 },
  { title: t('admin.share_col_created'), dataIndex: 'created_at', key: 'created_at', width: 180 },
  { title: t('admin.share_col_expires'), dataIndex: 'expires_at', key: 'expires_at', width: 180 },
  { title: t('admin.share_col_actions'), key: 'actions', width: 240, fixed: 'right' },
])

async function load() {
  loading.value = true
  loadError.value = ''
  try {
    items.value = await listAdminShares()
    selectedKeys.value = selectedVisible.value
  } catch (err) {
    loadError.value = serverErrorMessage(err, t('admin.share_load_failed'))
    message.error(loadError.value)
  } finally {
    loading.value = false
  }
}

function asShare(record: Record<string, unknown>): AdminShareItem {
  return record as unknown as AdminShareItem
}

async function copyLink(record: Record<string, unknown>) {
  const item = asShare(record)
  try {
    const url = shareUrl(item)
    await copyTextOrThrow(url)
    if (isLoopbackUrl(url)) message.warning(t('common.share_link_local_only_copied'))
    else message.success(t('common.share_link_copied'))
  } catch (e) {
    if (e instanceof ShareLinkUnavailableError) {
      message.error(t('errors.share_link_unavailable_please_configure_public_base_url'))
      return
    }
    message.warning(t('errors.copy_failed_please_copy_manually'))
  }
}

async function revoke(record: Record<string, unknown>) {
  const item = asShare(record)
  revokingId.value = item.share_id
  try {
    await revokeAdminShare(item.share_id)
    message.success(t('common.sharing_canceled'))
    items.value = items.value.filter(it => it.share_id !== item.share_id)
    selectedKeys.value = selectedVisible.value
    if (detail.value?.share_id === item.share_id) detail.value = null
  } catch (err) {
    message.error(serverErrorMessage(err, t('admin.share_revoke_failed')))
  } finally {
    revokingId.value = ''
  }
}

function openDetail(record: Record<string, unknown>) {
  detail.value = asShare(record)
}

function closeDetail() {
  detail.value = null
}

function askBulkRevoke() {
  if (!selectedVisible.value.length || bulkRunning.value) return
  bulkConfirming.value = true
}

function cancelBulkRevoke() {
  bulkConfirming.value = false
}

async function confirmBulkRevoke() {
  const ids = [...selectedVisible.value]
  if (!ids.length || bulkRunning.value) {
    bulkConfirming.value = false
    return
  }
  bulkRunning.value = true
  try {
    const res = await revokeAdminShares(ids)
    const revoked = new Set(res.revoked_ids ?? [])
    items.value = items.value.filter(it => !revoked.has(it.share_id))
    selectedKeys.value = []
    bulkConfirming.value = false
    if (res.failed?.length) {
      message.warning(t('admin.share_bulk_partial', { n: res.failed.length }))
    } else {
      message.success(t('admin.share_bulk_done', { n: res.revoked }))
    }
  } catch (err) {
    message.error(serverErrorMessage(err, t('admin.share_bulk_failed')))
  } finally {
    bulkRunning.value = false
  }
}

onMounted(load)
</script>

<template>
  <AdminPage
    :title="$t('admin.share_management')"
    :description="$t('admin.share_management_desc')"
  >
    <template #actions>
      <div class="share-tools">
        <Input
          v-model:value="keyword"
          class="share-search"
          allow-clear
          :placeholder="$t('admin.share_search_placeholder')"
        />
        <Button :loading="loading" @click="load">
          <template #icon><ReloadOutlined /></template>
          {{ $t('common.refresh') }}
        </Button>
      </div>
    </template>

      <div
        v-if="selectedVisible.length"
        class="share-bulk"
      >
        <span class="share-bulk-count">{{ $t('admin.share_bulk_selected', { n: selectedVisible.length }) }}</span>
        <template v-if="!bulkConfirming">
          <Button
            danger
            size="small"
            class="share-bulk-ask"
            @click="askBulkRevoke"
          >
            <template #icon><StopOutlined /></template>
            {{ $t('admin.share_bulk_revoke') }}
          </Button>
        </template>
        <template v-else>
          <span class="share-bulk-confirm-text">
            {{ $t('admin.share_bulk_confirm_text', { n: selectedVisible.length }) }}
          </span>
          <Button
            danger
            size="small"
            class="share-bulk-confirm"
            :loading="bulkRunning"
            @click="confirmBulkRevoke"
          >
            {{ $t('admin.share_bulk_confirm_ok') }}
          </Button>
          <Button
            size="small"
            class="share-bulk-cancel"
            :disabled="bulkRunning"
            @click="cancelBulkRevoke"
          >
            {{ $t('admin.share_bulk_cancel') }}
          </Button>
        </template>
      </div>

      <AdminErrorState
        v-if="loadError"
        :message="loadError"
        :retrying="loading"
        @retry="load"
      />

      <AdminTable
        v-else
        :columns="columns"
        :data-source="filtered"
        :loading="loading"
        :pagination="{ pageSize: 20, showSizeChanger: false }"
        :row-selection="rowSelection"
        row-key="share_id"
        :scroll="{ x: 1500 }"
      >
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'title'">
            <span class="share-name">{{ record.title || $t('admin.share_untitled') }}</span>
            <Tag class="share-tag">{{ record.share_id }}</Tag>
          </template>
          <template v-else-if="column.key === 'user_email'">
            {{ record.user_email || record.user_id || '—' }}
          </template>
          <template v-else-if="column.key === 'views_24h'">
            <span :class="{ 'share-views-hot': (record.views_24h ?? 0) > 0 }">
              {{ record.views_24h ?? 0 }}
            </span>
          </template>
          <template v-else-if="column.key === 'views_total'">
            {{ record.views_total ?? 0 }}
          </template>
          <template v-else-if="column.key === 'last_viewed_at'">
            {{ formatTime(record.last_viewed_at) }}
          </template>
          <template v-else-if="column.key === 'created_at'">
            {{ formatTime(record.created_at) }}
          </template>
          <template v-else-if="column.key === 'expires_at'">
            {{ formatTime(record.expires_at) }}
          </template>
          <template v-else-if="column.key === 'actions'">
            <div class="share-actions">
              <Button type="link" size="small" class="share-detail-btn" @click="openDetail(record)">
                <template #icon><EyeOutlined /></template>
                {{ $t('admin.share_detail') }}
              </Button>
              <Button type="link" size="small" @click="copyLink(record)">
                <template #icon><LinkOutlined /></template>
                {{ $t('common.copy_link') }}
              </Button>
              <Button
                type="link"
                size="small"
                danger
                :loading="revokingId === record.share_id"
                @click="revoke(record)"
              >
                <template #icon><StopOutlined /></template>
                {{ $t('admin.share_revoke') }}
              </Button>
            </div>
          </template>
        </template>
        <template #emptyText>
          <Empty :description="emptyText" />
        </template>
      </AdminTable>

    <div
      v-if="detail"
      class="share-detail-mask"
      @click.self="closeDetail"
    >
      <aside
        class="share-detail"
        role="dialog"
        aria-modal="true"
      >
        <header class="share-detail-head">
          <h3 class="share-detail-title">
            {{ $t('admin.share_detail_title') }}
          </h3>
          <Button size="small" class="share-detail-close" @click="closeDetail">
            {{ $t('admin.share_detail_close') }}
          </Button>
        </header>

        <dl class="share-detail-list">
          <dt>{{ $t('admin.share_col_title') }}</dt>
          <dd>{{ detail.title || $t('admin.share_untitled') }}</dd>
          <dt>{{ $t('admin.share_col_owner') }}</dt>
          <dd>{{ detail.user_email || detail.user_id || '—' }}</dd>
          <dt>{{ $t('admin.share_col_views_24h') }}</dt>
          <dd>{{ detail.views_24h ?? 0 }}</dd>
          <dt>{{ $t('admin.share_col_views_total') }}</dt>
          <dd>{{ detail.views_total ?? 0 }}</dd>
          <dt>{{ $t('admin.share_col_last_viewed') }}</dt>
          <dd>{{ detail.last_viewed_at ? formatTime(detail.last_viewed_at) : $t('admin.share_never_viewed') }}</dd>
        </dl>

        <section class="share-trend">
          <div class="share-trend-head">{{ $t('admin.share_trend_7d') }}</div>
          <svg
            class="share-spark"
            viewBox="0 0 160 36"
            preserveAspectRatio="none"
            role="img"
            :aria-label="$t('admin.share_trend_7d')"
          >
            <polyline
              class="share-spark-line"
              fill="none"
              stroke="currentColor"
              stroke-width="2"
              stroke-linejoin="round"
              stroke-linecap="round"
              :points="sparkPoints(detailDaily.map(d => d.count))"
            />
          </svg>
          <div class="share-trend-days">
            <span
              v-for="d in detailDaily"
              :key="d.date"
              class="share-trend-day"
              :title="`${d.date}: ${d.count}`"
            >{{ d.count }}</span>
          </div>
        </section>
      </aside>
    </div>
  </AdminPage>
</template>

<style scoped>
.share-tools { display: flex; align-items: center; gap: 8px; }
.share-search { width: 240px; }
.share-name { color: var(--text-primary); margin-inline-end: 8px; }
.share-tag {
  font-family: var(--font-mono, monospace);
  font-size: var(--fs-xs);
  color: var(--text-tertiary);
}
.share-actions { display: flex; gap: 4px; }
.share-views-hot { color: var(--primary); font-weight: var(--fw-semibold); }

.share-bulk {
  display: flex;
  align-items: center;
  gap: 10px;
  margin-bottom: 12px;
  padding: 8px 12px;
  background: var(--bg-secondary);
  border-radius: var(--radius-md);
  flex-wrap: wrap;
}
.share-bulk-count { font-size: var(--fs-sm); color: var(--text-secondary); }
.share-bulk-confirm-text { font-size: var(--fs-sm); color: var(--text-primary); }

.share-detail-mask {
  position: fixed;
  inset: 0;
  background: var(--bg-overlay);
  display: flex;
  justify-content: flex-end;
  z-index: var(--z-drawer);
}
.share-detail {
  width: min(360px, 92vw);
  height: 100%;
  overflow-y: auto;
  padding: 16px 20px;
  background: var(--bg-card);
  border-inline-start: var(--hairline-width) solid var(--border);
  display: flex;
  flex-direction: column;
  gap: 16px;
}
.share-detail-head { display: flex; align-items: center; justify-content: space-between; gap: 8px; }
.share-detail-title { margin: 0; font-size: var(--fs-md); font-weight: var(--fw-semibold); color: var(--text-primary); }
.share-detail-list { display: grid; grid-template-columns: auto 1fr; gap: 6px 12px; margin: 0; }
.share-detail-list dt { font-size: var(--fs-sm); color: var(--text-tertiary); }
.share-detail-list dd { margin: 0; font-size: var(--fs-sm); color: var(--text-primary); word-break: break-word; }
.share-trend { display: flex; flex-direction: column; gap: 6px; }
.share-trend-head { font-size: var(--fs-sm); color: var(--text-secondary); }
.share-spark { width: 100%; height: 48px; color: var(--primary); }
.share-trend-days { display: flex; justify-content: space-between; font-size: var(--fs-xs); color: var(--text-muted); }
.share-trend-day { min-width: 12px; text-align: center; }
</style>
