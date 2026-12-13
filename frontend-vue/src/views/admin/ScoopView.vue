<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { Modal, message } from 'ant-design-vue'
import { useI18n } from 'vue-i18n'
import AdminPage from '@/components/admin/AdminPage.vue'
import {
  bootstrapScoop,
  getScoopJob,
  getScoopStatus,
  installScoop,
  listScoopApps,
  listScoopBuckets,
  previewScoopInstall,
  pruneScoopCache,
  recheckScoopApp,
  rescanScoop,
  searchScoop,
  uninstallScoop,
  updateScoopApp,
  updateScoopBucket,
  type ScoopApp,
  type ScoopBucket,
  type ScoopJob,
  type ScoopPreview,
  type ScoopStatus,
} from '../../api/scoop'
import { serverErrorMessage } from '../../utils/apiError'
import { formatBytes } from '../../utils/shadowUsage'

const { t } = useI18n()

const status = ref<ScoopStatus | null>(null)
const apps = ref<ScoopApp[]>([])
const appsNotes = ref<string[]>([])
const buckets = ref<ScoopBucket[]>([])
const loading = ref(false)
const error = ref('')
const bootstrapping = ref(false)
const rescanning = ref(false)
const recheckingID = ref('')

const searchQuery = ref('')
const searchResults = ref<ScoopApp[]>([])
const searchNotes = ref<string[]>([])
const searching = ref(false)

const preview = ref<ScoopPreview | null>(null)
const previewOpen = ref(false)
const previewLoading = ref(false)
const confirmedScript = ref(false)

const jobOpen = ref(false)
const job = ref<ScoopJob | null>(null)
let jobTimer: number | undefined

const newBucketName = ref('')
const newBucketURL = ref('')
const savingBucket = ref(false)

const installedColumns = computed(() => [
  { title: t('admin.scoop.col_app'), dataIndex: 'name', key: 'name' },
  { title: t('admin.scoop.col_version'), dataIndex: 'version', key: 'version' },
  { title: t('admin.scoop.col_bucket'), dataIndex: 'bucket', key: 'bucket' },
  { title: t('admin.scoop.col_size'), key: 'size', width: 110 },
  { title: t('admin.scoop.col_commands'), key: 'commands' },
  { title: t('admin.scoop.col_status'), key: 'status', width: 140 },
  { title: t('admin.scoop.col_actions'), key: 'actions', width: 220 },
])

const searchColumns = computed(() => [
  { title: t('admin.scoop.col_app'), dataIndex: 'name', key: 'name' },
  { title: t('admin.scoop.col_version'), dataIndex: 'version', key: 'version' },
  { title: t('admin.scoop.col_bucket'), dataIndex: 'bucket', key: 'bucket' },
  { title: t('admin.scoop.col_actions'), key: 'actions', width: 140 },
])

const bucketColumns = computed(() => [
  { title: t('admin.scoop.bucket_name'), dataIndex: 'name', key: 'name' },
  { title: t('admin.scoop.bucket_url'), dataIndex: 'url', key: 'url' },
  { title: t('admin.scoop.bucket_commit'), dataIndex: 'commit_sha', key: 'commit_sha' },
  { title: t('admin.scoop.bucket_pinned'), key: 'pinned', width: 100 },
  { title: t('admin.scoop.col_actions'), key: 'actions', width: 240 },
])

const cacheUsage = computed(() => {
  if (!status.value) return ''
  return `${formatBytes(status.value.cache_bytes)} / ${formatBytes(status.value.cache_limit_bytes)}`
})

/** 状态色：installed/verified/ready 绿；broken 红；只有磁盘目录（未登记）橙。 */
function appStatusColor(value: string): string {
  if (value === 'installed' || value === 'verified' || value === 'ready') return 'green'
  if (value === 'broken') return 'red'
  if (value === 'disk') return 'orange'
  if (value === 'available') return 'default'
  return 'default'
}

/** 执行档位是事实：low_il 表示真的隔离了，medium 表示降级（含原因）。 */
const execution = computed(() => status.value?.execution ?? null)

// 档位说明由前端按语言渲染，只读结构化字段（不做文案前缀匹配）。
const executionNotice = computed(() => {
  const tier = execution.value
  if (!tier) return ''
  if (tier.actual === 'low_il') return ''
  const reason = (tier.degraded ?? []).join('；')
  return t('admin.scoop.execution_medium', { reason: reason || t('admin.scoop.execution_unknown_reason') })
})

const otherNotes = computed(() => status.value?.notes ?? [])

/** 后端明确"未实现"的能力：直接展示原因，避免出现点了没反应的按钮。 */
const capabilityLabels: Record<string, string> = {
  hold_version: t('admin.scoop.capability_hold_version'),
  cleanup_old_versions: t('admin.scoop.capability_cleanup_old_versions'),
  install_log_stream: t('admin.scoop.capability_install_log_stream'),
  remote_search: t('admin.scoop.capability_remote_search'),
}

const unsupported = computed(() =>
  Object.entries(status.value?.capabilities ?? {})
    .filter(([, capability]) => !capability.supported)
    .map(([key, capability]) => ({
      key,
      label: capabilityLabels[key] ?? key,
      reason: capability.reason ?? '',
    })),
)

async function load() {
  loading.value = true
  error.value = ''
  try {
    const [state, appList, bucketList] = await Promise.all([
      getScoopStatus(),
      listScoopApps(),
      listScoopBuckets(),
    ])
    status.value = state
    apps.value = appList.items ?? []
    appsNotes.value = appList.notes ?? []
    buckets.value = bucketList.items ?? []
  } catch (err) {
    error.value = serverErrorMessage(err, t('admin.scoop.load_failed'))
  } finally {
    loading.value = false
  }
}

async function bootstrap() {
  bootstrapping.value = true
  try {
    const result = await bootstrapScoop()
    message.success(t('admin.scoop.bootstrap_started'))
    trackJob(result.job_id)
  } catch (err) {
    message.error(serverErrorMessage(err, t('admin.scoop.action_failed')))
  } finally {
    bootstrapping.value = false
  }
}

async function rescanApps() {
  rescanning.value = true
  try {
    const result = await rescanScoop()
    const synced = (result.items ?? []).filter((item) => item.status === 'synced').length
    message.success(t('admin.scoop.scan_register_done', { count: synced }))
    jobOpen.value = false
    await load()
  } catch (err) {
    message.error(serverErrorMessage(err, t('admin.scoop.action_failed')))
  } finally {
    rescanning.value = false
  }
}

async function trackJob(jobID: string) {
  jobOpen.value = true
  if (jobTimer) window.clearTimeout(jobTimer)
  const tick = async () => {
    try {
      const current = await getScoopJob(jobID)
      job.value = current
      if (current.status === 'running') {
        jobTimer = window.setTimeout(tick, 1200)
        return
      }
      await load()
      if (current.status === 'failed') {
        message.error(current.error || t('admin.scoop.job_failed'))
      } else {
        message.success(t('admin.scoop.job_succeeded'))
      }
    } catch (err) {
      message.error(serverErrorMessage(err, t('admin.scoop.action_failed')))
    }
  }
  await tick()
}

async function runSearch() {
  searching.value = true
  searchNotes.value = []
  try {
    const result = await searchScoop(searchQuery.value.trim())
    searchResults.value = result.items ?? []
    searchNotes.value = result.notes ?? []
  } catch (err) {
    message.error(serverErrorMessage(err, t('admin.scoop.action_failed')))
  } finally {
    searching.value = false
  }
}

/**
 * 重新校验一条应用的登记状态（走 runtime 的 recheck 端点）。
 *
 * 用于"装好了却显示 broken"或磁盘被外部改动之后的自愈。
 */
async function recheckApp(app: ScoopApp) {
  if (!app.id) {
    message.warning(t('admin.scoop.recheck_unregistered'))
    return
  }
  recheckingID.value = app.id
  try {
    const result = await recheckScoopApp(app.id)
    if (result.verdict.status === 'ready') {
      message.success(t('admin.scoop.recheck_ready'))
    } else {
      message.error(t('admin.scoop.recheck_broken', { reason: result.verdict.reason || '—' }))
    }
    await load()
  } catch (err) {
    message.error(serverErrorMessage(err, t('admin.scoop.action_failed')))
  } finally {
    recheckingID.value = ''
  }
}

async function openPreview(app: ScoopApp) {
  previewLoading.value = true
  try {
    preview.value = await previewScoopInstall(app.name, app.version, app.bucket)
    confirmedScript.value = false
    previewOpen.value = true
  } catch (err) {
    message.error(serverErrorMessage(err, t('admin.scoop.action_failed')))
  } finally {
    previewLoading.value = false
  }
}

async function confirmInstall() {
  if (!preview.value) return
  if (preview.value.has_script && !confirmedScript.value) {
    message.warning(t('admin.scoop.preview_confirm_required'))
    return
  }
  try {
    const result = await installScoop({
      app: preview.value.app,
      version: preview.value.version,
      bucket: preview.value.bucket,
      confirm_script: true,
    })
    previewOpen.value = false
    message.success(t('admin.scoop.install_started'))
    trackJob(result.job_id)
  } catch (err) {
    message.error(serverErrorMessage(err, t('admin.scoop.action_failed')))
  }
}

function updateApp(app: ScoopApp) {
  Modal.confirm({
    title: t('admin.scoop.update_confirm', { app: app.name }),
    okText: t('common.confirm'),
    cancelText: t('common.cancel'),
    onOk: async () => {
      try {
        const result = await updateScoopApp(app.name)
        message.success(t('admin.scoop.update_started'))
        trackJob(result.job_id)
      } catch (err) {
        message.error(serverErrorMessage(err, t('admin.scoop.action_failed')))
      }
    },
  })
}

function uninstallApp(app: ScoopApp) {
  Modal.confirm({
    title: t('admin.scoop.uninstall_confirm', { app: app.name }),
    okText: t('common.delete'),
    cancelText: t('common.cancel'),
    okButtonProps: { danger: true },
    onOk: async () => {
      try {
        await uninstallScoop(app.name, app.version)
        message.success(t('admin.scoop.action_done'))
        await load()
      } catch (err) {
        message.error(serverErrorMessage(err, t('admin.scoop.action_failed')))
      }
    },
  })
}

async function addBucket() {
  if (!newBucketName.value.trim() || !newBucketURL.value.trim()) return
  savingBucket.value = true
  try {
    const result = await updateScoopBucket({
      action: 'add',
      name: newBucketName.value.trim(),
      url: newBucketURL.value.trim(),
    })
    buckets.value = result.items ?? []
    newBucketName.value = ''
    newBucketURL.value = ''
    message.success(t('admin.scoop.action_done'))
  } catch (err) {
    message.error(serverErrorMessage(err, t('admin.scoop.action_failed')))
  } finally {
    savingBucket.value = false
  }
}

async function togglePin(bucket: ScoopBucket) {
  try {
    const result = await updateScoopBucket({
      action: bucket.pinned ? 'unpin' : 'pin',
      name: bucket.name,
    })
    buckets.value = result.items ?? []
  } catch (err) {
    message.error(serverErrorMessage(err, t('admin.scoop.action_failed')))
  }
}

function updateBucket(bucket: ScoopBucket) {
  Modal.confirm({
    title: t('admin.scoop.bucket_update_confirm', { name: bucket.name }),
    okText: t('common.confirm'),
    cancelText: t('common.cancel'),
    onOk: async () => {
      try {
        const result = await updateScoopBucket({ action: 'update', name: bucket.name, force: true })
        buckets.value = result.items ?? []
        message.success(t('admin.scoop.action_done'))
      } catch (err) {
        message.error(serverErrorMessage(err, t('admin.scoop.action_failed')))
      }
    },
  })
}

function removeBucket(bucket: ScoopBucket) {
  Modal.confirm({
    title: t('admin.scoop.bucket_remove_confirm', { name: bucket.name }),
    okText: t('common.delete'),
    cancelText: t('common.cancel'),
    okButtonProps: { danger: true },
    onOk: async () => {
      try {
        const result = await updateScoopBucket({ action: 'remove', name: bucket.name })
        buckets.value = result.items ?? []
        message.success(t('admin.scoop.action_done'))
      } catch (err) {
        message.error(serverErrorMessage(err, t('admin.scoop.action_failed')))
      }
    },
  })
}

async function pruneCache() {
  try {
    const result = await pruneScoopCache(false)
    if (!result.count) {
      message.info(t('admin.scoop.cache_empty'))
      return
    }
    Modal.confirm({
      title: t('admin.scoop.cache_prune_confirm', { count: result.count }),
      okText: t('common.confirm'),
      cancelText: t('common.cancel'),
      onOk: async () => {
        try {
          await pruneScoopCache(true)
          message.success(t('admin.scoop.cache_prune_done'))
          await load()
        } catch (err) {
          message.error(serverErrorMessage(err, t('admin.scoop.action_failed')))
        }
      },
    })
  } catch (err) {
    message.error(serverErrorMessage(err, t('admin.scoop.action_failed')))
  }
}

onMounted(load)
onBeforeUnmount(() => {
  if (jobTimer) window.clearTimeout(jobTimer)
})
</script>

<template>
  <AdminPage
    :title="t('admin.scoop.page_title')"
    :description="t('admin.scoop.page_desc')"
  >
    <template #actions>
      <a-button
        :loading="loading"
        @click="load"
      >
        {{ t('admin.scoop.refresh') }}
      </a-button>
      <a-button @click="pruneCache">
        {{ t('admin.scoop.cache_prune') }}
      </a-button>
    </template>

    <a-alert
      v-if="error"
      type="error"
      show-icon
      :message="error"
      class="block"
    />

    <a-card
      size="small"
      class="status-card"
    >
      <a-space
        wrap
        size="middle"
      >
        <a-badge
          :status="status?.bootstrapped ? 'success' : 'default'"
          :text="status?.bootstrapped ? t('admin.scoop.bootstrapped') : t('admin.scoop.not_bootstrapped')"
        />
        <span class="meta">
          {{ t('admin.scoop.root') }}: <code>{{ status?.root || '—' }}</code>
        </span>
        <span class="meta">
          {{ t('admin.scoop.cache_usage') }}: {{ cacheUsage || '—' }}
        </span>
        <span class="meta">
          {{ t('admin.scoop.apps_count', { count: status?.apps ?? 0 }) }}
        </span>
        <a-tooltip
          v-if="execution"
          :title="(execution.degraded ?? []).join('；') || t('admin.scoop.execution_ok_tip')"
        >
          <a-tag :color="execution.actual === 'low_il' ? 'green' : 'orange'">
            {{ t('admin.scoop.execution_level', { level: execution.actual }) }}
          </a-tag>
        </a-tooltip>
        <a-button
          size="small"
          type="primary"
          :loading="bootstrapping"
          @click="bootstrap"
        >
          {{ status?.bootstrapped ? t('admin.scoop.rebootstrap') : t('admin.scoop.bootstrap') }}
        </a-button>
      </a-space>
      <a-alert
        v-if="executionNotice"
        type="warning"
        show-icon
        class="block sandbox-warning"
        :message="t('admin.scoop.execution_degraded')"
        :description="executionNotice"
      />
      <ul
        v-if="otherNotes.length"
        class="notes"
      >
        <li
          v-for="note in otherNotes"
          :key="note"
        >
          {{ note }}
        </li>
      </ul>
      <a-alert
        v-if="unsupported.length"
        type="info"
        show-icon
        class="block"
        :message="t('admin.scoop.unsupported_title')"
      >
        <template #description>
          <ul class="notes">
            <li
              v-for="item in unsupported"
              :key="item.key"
            >
              <code>{{ item.label }}</code> — {{ item.reason }}
            </li>
          </ul>
        </template>
      </a-alert>
    </a-card>

    <a-spin :spinning="loading">
      <a-tabs>
        <a-tab-pane
          key="installed"
          :tab="t('admin.scoop.tab_installed')"
        >
          <a-space class="block">
            <a-button
              size="small"
              :loading="rescanning"
              @click="rescanApps"
            >
              {{ t('admin.scoop.scan_register') }}
            </a-button>
          </a-space>
          <a-alert
            v-if="appsNotes.length"
            type="info"
            show-icon
            class="block"
            :message="t('admin.scoop.list_notes_title')"
          >
            <template #description>
              <ul class="notes">
                <li
                  v-for="note in appsNotes"
                  :key="note"
                >
                  {{ note }}
                </li>
              </ul>
            </template>
          </a-alert>
          <a-table
            v-if="apps.length"
            size="small"
            :pagination="false"
            row-key="root_path"
            :columns="installedColumns"
            :data-source="apps"
          >
            <template #bodyCell="{ column, record }">
              <template v-if="column.key === 'size'">
                {{ formatBytes(record.size_bytes ?? 0) }}
              </template>
              <template v-else-if="column.key === 'commands'">
                <code>{{ (record.bin_dirs ?? []).join(', ') || '—' }}</code>
              </template>
              <template v-else-if="column.key === 'status'">
                <a-space>
                  <a-tooltip :title="record.error || record.status">
                    <a-tag :color="appStatusColor(record.status)">
                      {{ record.status }}
                    </a-tag>
                  </a-tooltip>
                  <a-tag
                    v-if="record.bound_scopes"
                    color="blue"
                  >
                    {{ t('admin.scoop.bound_count', { count: record.bound_scopes }) }}
                  </a-tag>
                  <a-tooltip
                    v-if="record.persist_files"
                    :title="t('admin.scoop.persist_shared_warning', {
                      count: record.persist_files,
                      size: formatBytes(record.persist_bytes ?? 0),
                    })"
                  >
                    <a-tag color="orange">
                      persist
                    </a-tag>
                  </a-tooltip>
                </a-space>
              </template>
              <template v-else-if="column.key === 'actions'">
                <a-space>
                  <a-button
                    size="small"
                    :loading="recheckingID === record.id"
                    :disabled="!record.id"
                    :title="record.id ? '' : t('admin.scoop.recheck_unregistered')"
                    @click="recheckApp(record as ScoopApp)"
                  >
                    {{ t('admin.scoop.recheck') }}
                  </a-button>
                  <a-button
                    size="small"
                    @click="updateApp(record as ScoopApp)"
                  >
                    {{ t('admin.scoop.update') }}
                  </a-button>
                  <a-button
                    size="small"
                    danger
                    @click="uninstallApp(record as ScoopApp)"
                  >
                    {{ t('admin.scoop.uninstall') }}
                  </a-button>
                </a-space>
              </template>
            </template>
          </a-table>
          <a-empty
            v-else
            :description="t('admin.scoop.no_apps')"
          />
        </a-tab-pane>

        <a-tab-pane
          key="search"
          :tab="t('admin.scoop.tab_search')"
        >
          <a-space class="block">
            <a-input
              v-model:value="searchQuery"
              :placeholder="t('admin.scoop.search_placeholder')"
              style="width: 320px"
              @press-enter="runSearch"
            />
            <a-button
              type="primary"
              :loading="searching"
              @click="runSearch"
            >
              {{ t('admin.scoop.search_button') }}
            </a-button>
          </a-space>
          <a-alert
            v-if="searchNotes.length"
            type="info"
            show-icon
            class="block"
            :message="t('admin.scoop.search_notes_title')"
          >
            <template #description>
              <ul class="notes">
                <li
                  v-for="note in searchNotes"
                  :key="note"
                >
                  {{ note }}
                </li>
              </ul>
            </template>
          </a-alert>
          <a-table
            v-if="searchResults.length"
            size="small"
            :pagination="false"
            row-key="name"
            :columns="searchColumns"
            :data-source="searchResults"
          >
            <template #bodyCell="{ column, record }">
              <template v-if="column.key === 'actions'">
                <a-button
                  size="small"
                  type="primary"
                  :loading="previewLoading"
                  @click="openPreview(record as ScoopApp)"
                >
                  {{ t('admin.scoop.install') }}
                </a-button>
              </template>
            </template>
          </a-table>
          <a-empty
            v-else
            :description="t('admin.scoop.no_search_results')"
          />
        </a-tab-pane>

        <a-tab-pane
          key="buckets"
          :tab="t('admin.scoop.tab_buckets')"
        >
          <a-space class="block">
            <a-input
              v-model:value="newBucketName"
              :placeholder="t('admin.scoop.bucket_name')"
              style="width: 180px"
            />
            <a-input
              v-model:value="newBucketURL"
              :placeholder="t('admin.scoop.bucket_url')"
              style="width: 320px"
            />
            <a-button
              type="primary"
              :loading="savingBucket"
              :disabled="!newBucketName || !newBucketURL"
              @click="addBucket"
            >
              {{ t('admin.scoop.bucket_add') }}
            </a-button>
          </a-space>
          <a-table
            v-if="buckets.length"
            size="small"
            :pagination="false"
            row-key="name"
            :columns="bucketColumns"
            :data-source="buckets"
          >
            <template #bodyCell="{ column, record }">
              <template v-if="column.key === 'commit_sha'">
                <code>{{ record.commit_sha ? record.commit_sha.slice(0, 12) : '—' }}</code>
              </template>
              <template v-else-if="column.key === 'pinned'">
                <a-switch
                  :checked="record.pinned"
                  size="small"
                  @change="togglePin(record as ScoopBucket)"
                />
              </template>
              <template v-else-if="column.key === 'actions'">
                <a-space>
                  <a-button
                    size="small"
                    @click="updateBucket(record as ScoopBucket)"
                  >
                    {{ t('admin.scoop.bucket_update') }}
                  </a-button>
                  <a-button
                    size="small"
                    danger
                    @click="removeBucket(record as ScoopBucket)"
                  >
                    {{ t('admin.scoop.bucket_remove') }}
                  </a-button>
                </a-space>
              </template>
            </template>
          </a-table>
          <a-empty
            v-else
            :description="t('admin.scoop.bucket_empty')"
          />
        </a-tab-pane>
      </a-tabs>
    </a-spin>

    <a-modal
      v-model:open="previewOpen"
      :title="t('admin.scoop.preview_title')"
      width="720px"
      :ok-text="t('admin.scoop.install')"
      :cancel-text="t('common.cancel')"
      @ok="confirmInstall"
    >
      <template v-if="preview">
        <a-descriptions
          bordered
          size="small"
          :column="1"
        >
          <a-descriptions-item :label="t('admin.scoop.col_app')">
            {{ preview.app }}
          </a-descriptions-item>
          <a-descriptions-item :label="t('admin.scoop.col_version')">
            {{ preview.version }}
          </a-descriptions-item>
          <a-descriptions-item :label="t('admin.scoop.col_bucket')">
            {{ preview.bucket }}
          </a-descriptions-item>
          <a-descriptions-item :label="t('admin.scoop.preview_manifest')">
            <code>{{ preview.manifest_ref }}</code>
          </a-descriptions-item>
          <a-descriptions-item :label="t('admin.scoop.preview_hash')">
            <code>{{ preview.manifest_hash.slice(0, 24) }}</code>
          </a-descriptions-item>
          <a-descriptions-item :label="t('admin.scoop.preview_url')">
            <div
              v-for="url in preview.urls ?? []"
              :key="url"
            >
              <code>{{ url }}</code>
            </div>
          </a-descriptions-item>
          <a-descriptions-item :label="t('admin.scoop.preview_bin')">
            <code>{{ (preview.bin_dirs ?? []).join(', ') || '—' }}</code>
          </a-descriptions-item>
        </a-descriptions>
        <a-alert
          v-if="preview.has_script"
          type="warning"
          show-icon
          class="block preview-warning"
          :message="t('admin.scoop.preview_script_warning')"
        />
        <a-checkbox
          v-if="preview.has_script"
          v-model:checked="confirmedScript"
        >
          {{ t('admin.scoop.preview_confirm') }}
        </a-checkbox>
      </template>
    </a-modal>

    <a-modal
      v-model:open="jobOpen"
      :title="t('admin.scoop.job_title')"
      :footer="null"
    >
      <a-descriptions
        v-if="job"
        bordered
        size="small"
        :column="1"
      >
        <a-descriptions-item :label="t('admin.scoop.job_action')">
          {{ job.action }}
        </a-descriptions-item>
        <a-descriptions-item :label="t('admin.scoop.col_app')">
          {{ job.app || '—' }}
        </a-descriptions-item>
        <a-descriptions-item :label="t('admin.scoop.col_status')">
          <a-tag :color="job.status === 'failed' ? 'red' : job.status === 'succeeded' ? 'green' : 'blue'">
            {{ job.status }}
          </a-tag>
        </a-descriptions-item>
        <a-descriptions-item
          v-if="job.error"
          :label="t('admin.scoop.job_error')"
        >
          {{ job.error }}
        </a-descriptions-item>
      </a-descriptions>
      <a-alert
        v-if="job?.partial"
        type="error"
        show-icon
        class="block"
        :message="t('admin.scoop.job_partial')"
      />
      <a-button
        v-if="job?.partial"
        size="small"
        :loading="rescanning"
        class="block"
        @click="rescanApps"
      >
        {{ t('admin.scoop.scan_register') }}
      </a-button>
      <a-alert
        v-if="job?.notes?.length"
        type="warning"
        show-icon
        class="block"
      >
        <template #message>
          <div
            v-for="note in job.notes"
            :key="note"
          >
            {{ note }}
          </div>
        </template>
      </a-alert>
    </a-modal>
  </AdminPage>
</template>

<style scoped>
.block { margin-bottom: 16px; }
.status-card { margin-bottom: 16px; }
.meta {
  color: var(--text-muted);
  font-size: var(--fs-xs);
}
.notes {
  margin: 8px 0 0;
  padding-inline-start: 18px;
  color: var(--text-muted);
  font-size: var(--fs-xs);
}
.preview-warning { margin-top: 12px; }
</style>
