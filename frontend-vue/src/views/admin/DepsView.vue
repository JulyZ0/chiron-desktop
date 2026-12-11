<template>
  <AdminPage
    :title="$t('admin.deps_title')"
    :description="$t('admin.deps_desc')"
  >
    <template #actions>
      <Button
        :loading="loading"
        @click="reload"
      >
        <template #icon>
          <ReloadOutlined />
        </template>
        {{ $t('common.refresh') }}
      </Button>
    </template>

    <Alert
      v-if="listError"
      class="block"
      type="error"
      show-icon
      :message="listError"
    />

    <Alert
      v-if="restartRequired"
      class="block restart-banner"
      type="warning"
      show-icon
      :message="$t('admin.deps_restart_banner')"
    >
      <template #description>
        <p class="restart-desc">
          {{ $t('admin.deps_restart_banner_desc') }}
        </p>
        <Button
          size="small"
          @click="acknowledgeRestart"
        >
          {{ $t('admin.deps_restart_banner_ack') }}
        </Button>
      </template>
    </Alert>

    <Alert
      v-if="conflictText"
      class="block conflict-banner"
      type="error"
      show-icon
      :message="$t('admin.deps_conflict_title')"
    >
      <template #description>
        <pre class="conflict-log">{{ conflictText }}</pre>
      </template>
    </Alert>

    <div
      v-if="list"
      class="engine-meta"
    >
      <span>{{ $t('admin.deps_python_version', { version: list.python }) }}</span>
      <span
        v-if="list.tool"
        class="engine-tool"
      >{{ $t('admin.deps_tool', { tool: list.tool }) }}</span>
      <code class="engine-path">{{ list.executable }}</code>
    </div>

    <Alert
      v-if="list?.degraded"
      class="block"
      type="warning"
      show-icon
      :message="$t('admin.deps_tool_metadata_hint')"
      :description="list.tool_reason"
    />

    <Card
      v-if="job"
      class="block"
      size="small"
      :title="$t('admin.deps_job_title')"
    >
      <div class="job-head">
        <Tag :color="jobColor">
          {{ $t(`admin.deps_job_${job.status}`) }}
        </Tag>
        <span class="job-target">{{ jobCommand }}</span>
      </div>
      <Progress
        :percent="job.progress"
        :status="jobProgressStatus"
        :show-info="false"
      />
      <p
        v-if="job.message"
        class="job-message"
      >
        {{ job.message }}
      </p>
      <pre
        v-if="job.output"
        class="job-log"
      >{{ job.output }}</pre>
    </Card>

    <Card
      class="block"
      size="small"
      :title="$t('admin.deps_snapshot_title')"
    >
      <template #extra>
        <Button
          type="primary"
          :disabled="busy || restoring || snapshotCreating"
          @click="openSnapshotModal"
        >
          {{ $t('admin.deps_snapshot_create') }}
        </Button>
      </template>
      <p class="card-desc">
        {{ $t('admin.deps_snapshot_desc', { retention: snapshotRetention }) }}
      </p>
      <Alert
        v-if="snapshotStorage === 'file'"
        class="block-tight"
        type="info"
        show-icon
        :message="$t('admin.deps_snapshot_storage_file')"
      />
      <Alert
        v-if="snapshotError"
        class="block-tight"
        type="error"
        show-icon
        :message="snapshotError"
      />
      <Spin :spinning="snapshotLoading">
        <AdminTable
          :columns="snapshotColumns"
          :data-source="snapshots"
          :pagination="{ pageSize: 5, showSizeChanger: false, hideOnSinglePage: true }"
          :empty-text="$t('admin.deps_snapshot_empty')"
          row-key="id"
        >
          <template #bodyCell="{ column, record }">
            <template v-if="column.dataIndex === 'created_at'">
              <span class="pkg-version">{{ formatSnapshotTime((record as DepSnapshot).created_at) }}</span>
            </template>
            <template v-else-if="column.dataIndex === 'trigger'">
              <span class="snapshot-trigger">{{ (record as DepSnapshot).trigger }}</span>
              <div
                v-if="(record as DepSnapshot).label"
                class="snapshot-label"
              >
                {{ (record as DepSnapshot).label }}
              </div>
            </template>
            <template v-else-if="column.dataIndex === 'package_count'">
              <span class="pkg-version">{{ (record as DepSnapshot).package_count }}</span>
            </template>
            <template v-else-if="column.dataIndex === 'actions'">
              <Button
                size="small"
                :loading="restoreTarget?.id === (record as DepSnapshot).id && (restorePreviewing || restoring)"
                :disabled="busy || restoring || snapshotCreating"
                @click="openRestore(record as DepSnapshot)"
              >
                {{ $t('admin.deps_restore') }}
              </Button>
            </template>
          </template>
        </AdminTable>
      </Spin>
    </Card>

    <Card
      class="block"
      size="small"
      :title="$t('admin.deps_installed_title')"
    >
      <template #extra>
        <Input
          v-model:value="filter"
          class="filter-input"
          allow-clear
          :placeholder="$t('admin.deps_filter_placeholder')"
        />
      </template>
      <Spin :spinning="loading">
        <AdminTable
          :columns="columns"
          :data-source="filteredPackages"
          :pagination="{ pageSize: 15, showSizeChanger: false, hideOnSinglePage: true }"
          :empty-text="$t('admin.deps_installed_empty')"
          row-key="name"
        >
          <template #bodyCell="{ column, record }">
            <template v-if="column.dataIndex === 'name'">
              <span class="pkg-name">{{ (record as DepPackage).name }}</span>
            </template>
            <template v-else-if="column.dataIndex === 'version'">
              <span class="pkg-version">{{ (record as DepPackage).version }}</span>
            </template>
            <template v-else-if="column.dataIndex === 'status'">
              <Tag
                v-if="latestFor((record as DepPackage).name)"
                color="warning"
              >
                {{ $t('admin.deps_status_outdated', { version: latestFor((record as DepPackage).name) }) }}
              </Tag>
              <Tag
                v-else
                color="success"
              >
                {{ $t('admin.deps_status_installed') }}
              </Tag>
            </template>
            <template v-else-if="column.dataIndex === 'actions'">
              <Popconfirm
                :title="$t('admin.deps_uninstall_confirm', { name: (record as DepPackage).name })"
                :ok-text="$t('common.confirm')"
                :cancel-text="$t('common.cancel')"
                @confirm="uninstall((record as DepPackage).name)"
              >
                <Button
                  size="small"
                  danger
                  :loading="uninstalling === (record as DepPackage).name"
                  :disabled="busy || uninstalling !== ''"
                >
                  {{ $t('admin.deps_uninstall') }}
                </Button>
              </Popconfirm>
            </template>
          </template>
        </AdminTable>
      </Spin>
    </Card>

    <Card
      class="block"
      size="small"
      :title="$t('admin.deps_search_title')"
    >
      <p class="card-desc">
        {{ $t('admin.deps_search_desc') }}
      </p>
      <div class="search-row">
        <Input
          v-model:value="query"
          :placeholder="$t('admin.deps_search_placeholder')"
          allow-clear
          @press-enter="doSearch"
        />
        <Button
          type="primary"
          :loading="searching"
          :disabled="!query.trim()"
          @click="doSearch"
        >
          {{ $t('common.search') }}
        </Button>
      </div>

      <Alert
        v-if="searchError"
        class="block-tight"
        type="error"
        show-icon
        :message="searchError"
      />
      <Empty
        v-else-if="searchResult && !searchResult.results.length"
        :description="$t('admin.deps_search_not_found')"
      />
      <div
        v-for="item in searchResult?.results ?? []"
        :key="item.name"
        class="pypi-row"
      >
        <div class="pypi-main">
          <div class="pypi-head">
            <span class="pkg-name">{{ item.name }}</span>
            <span class="pkg-version">{{ item.version }}</span>
            <Tag
              v-if="installedVersion(item.name)"
              :color="isNewerVersion(item.version, installedVersion(item.name) ?? '') ? 'warning' : 'success'"
            >
              {{ isNewerVersion(item.version, installedVersion(item.name) ?? '')
                ? $t('admin.deps_status_upgradable')
                : $t('admin.deps_status_installed') }}
            </Tag>
          </div>
          <div class="pypi-summary">
            {{ item.summary || $t('admin.deps_no_summary') }}
          </div>
        </div>
        <Button
          type="primary"
          size="small"
          :disabled="busy || !isNewerVersion(item.version, installedVersion(item.name) ?? item.version)"
          @click="installFromSearch(item)"
        >
          {{ $t('admin.deps_install') }}
        </Button>
      </div>
    </Card>

    <Card
      class="block"
      size="small"
      :title="$t('admin.deps_cmd_title')"
    >
      <p class="card-desc">
        {{ $t('admin.deps_cmd_desc') }}
      </p>
      <div class="cmd-row">
        <span class="cmd-prefix">pip install</span>
        <Input
          v-model:value="manualSpec"
          class="cmd-input"
          :placeholder="$t('admin.deps_cmd_placeholder')"
          :status="specError ? 'error' : ''"
          @press-enter="submitManual"
        />
        <Button
          type="primary"
          :disabled="!!specError || busy"
          @click="submitManual"
        >
          {{ $t('admin.deps_install') }}
        </Button>
      </div>
      <p
        v-if="specError"
        class="cmd-error"
      >
        {{ $t(`admin.deps_error_${specError}`) }}
      </p>
      <p
        v-else
        class="cmd-hint"
      >
        {{ $t('admin.deps_cmd_hint') }}
      </p>
    </Card>

    <Modal
      v-model:open="installModalOpen"
      :title="$t('admin.deps_install_confirm_title')"
      :ok-text="$t('admin.deps_install_confirm_ok')"
      :cancel-text="$t('common.cancel')"
      :confirm-loading="installSubmitting"
      class="install-confirm"
      @ok="confirmInstall"
    >
      <p class="modal-line">
        {{ $t('admin.deps_install_confirm_spec') }}
      </p>
      <pre class="modal-spec">{{ pendingSpec }}</pre>
      <Alert
        class="block-tight"
        type="warning"
        show-icon
        :message="$t('admin.deps_install_confirm_warning')"
      />
      <p class="modal-hint">
        {{ $t('admin.deps_install_confirm_snapshot') }}
      </p>
    </Modal>

    <Modal
      v-model:open="snapshotModalOpen"
      :title="$t('admin.deps_snapshot_create_title')"
      :ok-text="$t('admin.deps_snapshot_create')"
      :cancel-text="$t('common.cancel')"
      :confirm-loading="snapshotCreating"
      class="snapshot-create"
      @ok="submitSnapshot"
    >
      <p class="modal-line">
        {{ $t('admin.deps_snapshot_label_desc') }}
      </p>
      <Input
        v-model:value="snapshotLabel"
        :placeholder="$t('admin.deps_snapshot_label_placeholder')"
        :maxlength="120"
        @press-enter="submitSnapshot"
      />
    </Modal>

    <Modal
      v-model:open="restoreModalOpen"
      :title="$t('admin.deps_restore_title', { id: restoreTarget?.id ?? '' })"
      :ok-text="$t('admin.deps_restore_confirm')"
      :cancel-text="$t('common.cancel')"
      :ok-button-props="{ danger: true, disabled: !restoreDiff || restoreDiff.exceeds_limit }"
      :confirm-loading="restoring"
      class="restore-confirm"
      @ok="confirmRestore"
    >
      <Spin :spinning="restorePreviewing">
        <Alert
          v-if="restoreError"
          class="block-tight"
          type="error"
          show-icon
          :message="restoreError"
        />
        <template v-if="restoreDiff">
          <p class="modal-line">
            {{ $t('admin.deps_restore_summary', {
              install: restoreDiff.install_count,
              uninstall: restoreDiff.uninstall_count,
              changed: restoreDiff.changed.length,
            }) }}
          </p>
          <Alert
            v-if="restoreDiff.exceeds_limit"
            class="block-tight"
            type="error"
            show-icon
            :message="$t('admin.deps_restore_too_many', { limit: restoreDiff.limit, count: restoreDiff.install_count })"
          />
          <Alert
            v-else-if="restoreDiff.total_changes === 0"
            class="block-tight"
            type="info"
            show-icon
            :message="$t('admin.deps_restore_noop')"
          />
          <Alert
            v-else
            class="block-tight"
            type="warning"
            show-icon
            :message="$t('admin.deps_restore_warning')"
          />

          <div
            v-if="restoreDiff.extra.length"
            class="diff-block"
          >
            <div class="diff-title">
              {{ $t('admin.deps_restore_extra', { count: restoreDiff.extra.length }) }}
            </div>
            <div class="diff-items">
              <Tag
                v-for="pkg in restoreDiff.extra.slice(0, 12)"
                :key="`extra-${pkg.name}`"
                color="error"
              >
                {{ pkg.name }} {{ pkg.version }}
              </Tag>
              <span
                v-if="restoreDiff.extra.length > 12"
                class="diff-more"
              >{{ $t('admin.deps_snapshot_more', { count: restoreDiff.extra.length - 12 }) }}</span>
            </div>
          </div>
          <div
            v-if="restoreDiff.missing.length"
            class="diff-block"
          >
            <div class="diff-title">
              {{ $t('admin.deps_restore_missing', { count: restoreDiff.missing.length }) }}
            </div>
            <div class="diff-items">
              <Tag
                v-for="pkg in restoreDiff.missing.slice(0, 12)"
                :key="`missing-${pkg.name}`"
                color="processing"
              >
                {{ pkg.name }}=={{ pkg.version }}
              </Tag>
              <span
                v-if="restoreDiff.missing.length > 12"
                class="diff-more"
              >{{ $t('admin.deps_snapshot_more', { count: restoreDiff.missing.length - 12 }) }}</span>
            </div>
          </div>
          <div
            v-if="restoreDiff.changed.length"
            class="diff-block"
          >
            <div class="diff-title">
              {{ $t('admin.deps_restore_changed', { count: restoreDiff.changed.length }) }}
            </div>
            <div class="diff-items">
              <Tag
                v-for="item in restoreDiff.changed.slice(0, 12)"
                :key="`changed-${item.name}`"
                color="warning"
              >
                {{ item.name }} {{ item.from }} → {{ item.to }}
              </Tag>
              <span
                v-if="restoreDiff.changed.length > 12"
                class="diff-more"
              >{{ $t('admin.deps_snapshot_more', { count: restoreDiff.changed.length - 12 }) }}</span>
            </div>
          </div>
        </template>
      </Spin>
    </Modal>
  </AdminPage>
</template>

<script setup lang="ts">
// 已不再挂路由：`/admin/deps` 现在重定向到 `/admin/runtimes`（影子模式运行时管理，
// 见 RuntimeManagerView.vue）。
//
// 这个文件**故意保留**：它是 Python 包级管理（pip 依赖列表、安装任务、快照回滚）
// 的完整实现，而新的运行时管理只覆盖"语言版本"这一层。两者是不同粒度——
// 版本层（装哪个 Python）已经迁到新页面，包层（这个 Python 里装哪些库）还没迁。
// 后续把这里的内容并进新页面的 Python tab 时，别重新发明一遍。
import { computed, onMounted, onUnmounted, ref } from 'vue'
import {
  Alert,
  Button,
  Card,
  Empty,
  Input,
  Modal,
  Popconfirm,
  Progress,
  Spin,
  Tag,
  message,
} from 'ant-design-vue'
import { ReloadOutlined } from '@ant-design/icons-vue'
import { useI18n } from 'vue-i18n'
import {
  createDepSnapshot,
  depConflictOf,
  depRunningJobOf,
  getDepJob,
  installDep,
  listDepJobs,
  isNewerVersion,
  isTerminalJob,
  listDepSnapshots,
  listDeps,
  previewDepRestore,
  restoreDepSnapshot,
  searchPypi,
  uninstallDep,
  validatePipSpec,
  type DepJob,
  type DepListResult,
  type DepPackage,
  type DepRestoreDiff,
  type DepSearchResult,
  type DepSnapshot,
  type PypiResult,
} from '../../api/deps'
import { serverErrorDetail } from '../../utils/apiError'
import AdminPage from '@/components/admin/AdminPage.vue'
import AdminTable from '@/components/admin/AdminTable.vue'

const { t } = useI18n()

const loading = ref(false)
const listError = ref('')
const list = ref<DepListResult | null>(null)
const filter = ref('')

const query = ref('')
const searching = ref(false)
const searchError = ref('')
const searchResult = ref<DepSearchResult | null>(null)

const manualSpec = ref('')
const uninstalling = ref('')

const job = ref<DepJob | null>(null)
let pollTimer: ReturnType<typeof setTimeout> | null = null
let pollAttempts = 0

const snapshots = ref<DepSnapshot[]>([])
const snapshotRetention = ref(20)
const snapshotStorage = ref<'pg' | 'file'>('pg')
const snapshotLoading = ref(false)
const snapshotError = ref('')
const snapshotCreating = ref(false)
const snapshotLabel = ref('')
const snapshotModalOpen = ref(false)

const conflictText = ref('')

const RESTART_FLAG_KEY = 'chiron:deps:restart-required'

function readRestartFlag(): boolean {
  try {
    return sessionStorage.getItem(RESTART_FLAG_KEY) === '1'
  } catch {
    return false
  }
}

const restartRequired = ref(readRestartFlag())

function markRestartRequired() {
  restartRequired.value = true
  try {
    sessionStorage.setItem(RESTART_FLAG_KEY, '1')
  } catch {
  }
}

function acknowledgeRestart() {
  restartRequired.value = false
  try {
    sessionStorage.removeItem(RESTART_FLAG_KEY)
  } catch {
  }
  void reload()
  void loadSnapshots()
}

const ACTIVE_JOB_KEY = 'chiron:deps:active-job'

function readActiveJobID(): string {
  try {
    return sessionStorage.getItem(ACTIVE_JOB_KEY) || ''
  } catch {
    return ''
  }
}

function rememberActiveJob(id: string) {
  try {
    sessionStorage.setItem(ACTIVE_JOB_KEY, id)
  } catch {
  }
}

function forgetActiveJob() {
  try {
    sessionStorage.removeItem(ACTIVE_JOB_KEY)
  } catch {
  }
}

function showConflict(error: unknown): boolean {
  const conflict = depConflictOf(error)
  if (!conflict) return false
  conflictText.value = conflict.conflicts
  return true
}

const restoreTarget = ref<DepSnapshot | null>(null)
const restoreDiff = ref<DepRestoreDiff | null>(null)
const restoreError = ref('')
const restoreModalOpen = ref(false)
const restorePreviewing = ref(false)
const restoring = ref(false)

const pendingSpec = ref('')
const installModalOpen = ref(false)
const installSubmitting = ref(false)

const MAX_POLL_ATTEMPTS = 250
const POLL_INTERVAL_MS = 1200

const columns = computed(() => [
  { title: t('admin.deps_col_name'), dataIndex: 'name', key: 'name' },
  { title: t('admin.deps_col_version'), dataIndex: 'version', key: 'version', width: 160 },
  { title: t('admin.deps_col_status'), dataIndex: 'status', key: 'status', width: 180 },
  { title: t('admin.deps_col_actions'), dataIndex: 'actions', key: 'actions', width: 120 },
])

const snapshotColumns = computed(() => [
  { title: t('admin.deps_snapshot_col_time'), dataIndex: 'created_at', key: 'created_at', width: 170 },
  { title: t('admin.deps_snapshot_col_trigger'), dataIndex: 'trigger', key: 'trigger' },
  { title: t('admin.deps_snapshot_col_count'), dataIndex: 'package_count', key: 'package_count', width: 100 },
  { title: t('admin.deps_col_actions'), dataIndex: 'actions', key: 'actions', width: 110 },
])

const busy = computed(() => !!job.value && !isTerminalJob(job.value.status))

const jobCommand = computed(() => {
  const current = job.value
  if (!current) return ''
  if (current.kind === 'install') return `pip install ${current.target}`
  if (current.kind === 'uninstall') return `pip uninstall ${current.target}`
  return `${t('admin.deps_restore')} ${current.target}`
})

const specError = computed(() => validatePipSpec(manualSpec.value))

const filteredPackages = computed<DepPackage[]>(() => {
  const all = list.value?.packages ?? []
  const needle = filter.value.trim().toLowerCase()
  if (!needle) return all
  return all.filter(p => p.name.toLowerCase().includes(needle))
})

const latestVersions = computed<Record<string, string>>(() => {
  const map: Record<string, string> = {}
  for (const item of searchResult.value?.results ?? []) {
    if (item.name && item.version) map[item.name.toLowerCase()] = item.version
  }
  return map
})

const installedVersions = computed<Record<string, string>>(() => {
  const map: Record<string, string> = {}
  for (const p of list.value?.packages ?? []) {
    map[p.name.toLowerCase()] = p.version
  }
  return map
})

const jobColor = computed(() => {
  switch (job.value?.status) {
    case 'succeeded': return 'success'
    case 'failed': return 'error'
    case 'running': return 'processing'
    default: return 'default'
  }
})

const jobProgressStatus = computed<'success' | 'exception' | 'active' | 'normal'>(() => {
  switch (job.value?.status) {
    case 'succeeded': return 'success'
    case 'failed': return 'exception'
    case 'running': return 'active'
    default: return 'normal'
  }
})

function installedVersion(name: string): string | null {
  return installedVersions.value[name.toLowerCase()] ?? null
}

function latestFor(name: string): string | null {
  const latest = latestVersions.value[name.toLowerCase()]
  const installed = installedVersion(name)
  if (!latest || !installed) return null
  return isNewerVersion(latest, installed) ? latest : null
}

async function reload() {
  loading.value = true
  listError.value = ''
  try {
    list.value = await listDeps()
  } catch (err) {
    listError.value = serverErrorDetail(err, t('admin.deps_load_failed'))
  } finally {
    loading.value = false
  }
}

async function loadSnapshots() {
  snapshotLoading.value = true
  snapshotError.value = ''
  try {
    const result = await listDepSnapshots()
    snapshots.value = result.snapshots
    snapshotRetention.value = result.retention
    snapshotStorage.value = result.storage ?? 'pg'
  } catch (err) {
    snapshotError.value = serverErrorDetail(err, t('admin.deps_snapshot_load_failed'))
  } finally {
    snapshotLoading.value = false
  }
}

function formatSnapshotTime(seconds: number): string {
  if (!seconds) return ''
  const date = new Date(seconds * 1000)
  if (Number.isNaN(date.getTime())) return ''
  const pad = (value: number) => String(value).padStart(2, '0')
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())} `
    + `${pad(date.getHours())}:${pad(date.getMinutes())}:${pad(date.getSeconds())}`
}

function openSnapshotModal() {
  snapshotLabel.value = ''
  snapshotModalOpen.value = true
}

async function submitSnapshot() {
  snapshotCreating.value = true
  try {
    const created = await createDepSnapshot(snapshotLabel.value.trim())
    snapshotModalOpen.value = false
    message.success(t('admin.deps_snapshot_created', { count: created.package_count }))
    await loadSnapshots()
  } catch (err) {
    message.error(serverErrorDetail(err, t('admin.deps_action_failed')))
  } finally {
    snapshotCreating.value = false
  }
}

async function openRestore(snapshot: DepSnapshot) {
  restoreTarget.value = snapshot
  restoreDiff.value = null
  restoreError.value = ''
  conflictText.value = ''
  restoreModalOpen.value = true
  restorePreviewing.value = true
  try {
    const preview = await previewDepRestore(snapshot.id)
    restoreDiff.value = preview.diff
  } catch (err) {
    showConflict(err)
    restoreError.value = serverErrorDetail(err, t('admin.deps_restore_preview_failed'))
  } finally {
    restorePreviewing.value = false
  }
}

async function confirmRestore() {
  const target = restoreTarget.value
  if (!target || restorePreviewing.value) return
  if (!restoreDiff.value || restoreDiff.value.exceeds_limit) return
  if (restoreDiff.value.total_changes === 0) {
    restoreModalOpen.value = false
    message.info(t('admin.deps_restore_noop'))
    return
  }
  restoring.value = true
  conflictText.value = ''
  try {
    const result = await restoreDepSnapshot(target.id)
    restoreModalOpen.value = false
    if (result.job) {
      stopPolling()
      job.value = result.job
      pollAttempts = 0
      schedulePoll()
    } else {
      message.info(t('admin.deps_restore_noop'))
      await reload()
      await loadSnapshots()
    }
  } catch (err) {
    if (!showConflict(err)) {
      message.error(serverErrorDetail(err, t('admin.deps_action_failed')))
    }
  } finally {
    restoring.value = false
  }
}

async function doSearch() {
  const q = query.value.trim()
  if (!q) return
  searching.value = true
  searchError.value = ''
  searchResult.value = null
  try {
    searchResult.value = await searchPypi(q)
  } catch (err) {
    searchError.value = serverErrorDetail(err, t('admin.deps_search_failed'))
  } finally {
    searching.value = false
  }
}

function askInstall(spec: string) {
  const invalid = validatePipSpec(spec)
  if (invalid) {
    message.error(t(`admin.deps_error_${invalid}`))
    return
  }
  pendingSpec.value = spec.trim()
  installModalOpen.value = true
}

function confirmInstall() {
  const spec = pendingSpec.value
  installModalOpen.value = false
  if (!spec) return
  void startInstall(spec)
}

async function startInstall(spec: string) {
  const invalid = validatePipSpec(spec)
  if (invalid) {
    message.error(t(`admin.deps_error_${invalid}`))
    return
  }
  stopPolling()
  installSubmitting.value = true
  conflictText.value = ''
  try {
    job.value = await installDep(spec.trim())
    rememberActiveJob(job.value.id)
    pollAttempts = 0
    schedulePoll()
  } catch (err) {
    const running = depRunningJobOf(err)
    if (running) {
      await attachRunningJob(running.jobId)
      return
    }
    if (!showConflict(err)) {
      message.error(serverErrorDetail(err, t('admin.deps_action_failed')))
    }
  } finally {
    installSubmitting.value = false
  }
}

async function attachRunningJob(id: string) {
  try {
    const running = await getDepJob(id)
    job.value = running
    rememberActiveJob(running.id)
    pollAttempts = 0
    if (isTerminalJob(running.status)) {
      forgetActiveJob()
      return
    }
    schedulePoll()
  } catch {
    forgetActiveJob()
    message.warning(t('admin.deps_job_poll_stopped'))
  }
}

async function restoreActiveJob() {
  const remembered = readActiveJobID()
  if (remembered) {
    try {
      const current = await getDepJob(remembered)
      job.value = current
      if (isTerminalJob(current.status)) {
        forgetActiveJob()
        return
      }
      pollAttempts = 0
      schedulePoll()
      return
    } catch {
      forgetActiveJob()
    }
  }
  try {
    const { jobs } = await listDepJobs(true)
    const active = jobs[0]
    if (!active) return
    job.value = active
    rememberActiveJob(active.id)
    pollAttempts = 0
    schedulePoll()
  } catch {
  }
}

function installFromSearch(item: PypiResult) {
  askInstall(`${item.name}==${item.version}`)
}

function submitManual() {
  if (specError.value) return
  askInstall(manualSpec.value)
}

function schedulePoll() {
  if (!job.value) return
  pollTimer = setTimeout(pollJob, POLL_INTERVAL_MS)
}

async function pollJob() {
  const current = job.value
  if (!current) return
  if (pollAttempts >= MAX_POLL_ATTEMPTS) {
    message.warning(t('admin.deps_job_poll_stopped'))
    return
  }
  pollAttempts += 1
  try {
    const updated = await getDepJob(current.id)
    job.value = updated
    if (isTerminalJob(updated.status)) {
      forgetActiveJob()
      if (updated.status === 'succeeded') {
        message.success(t('admin.deps_job_succeeded_msg', { target: updated.target }))
        if (updated.restart_required) markRestartRequired()
      } else {
        message.error(t('admin.deps_job_failed_msg', { target: updated.target }))
      }
      await reload()
      await loadSnapshots()
      return
    }
  } catch {
    message.warning(t('admin.deps_job_poll_stopped'))
    return
  }
  schedulePoll()
}

function stopPolling() {
  if (pollTimer !== null) {
    clearTimeout(pollTimer)
    pollTimer = null
  }
}

async function uninstall(name: string) {
  uninstalling.value = name
  conflictText.value = ''
  try {
    const result = await uninstallDep(name)
    message.success(t('admin.deps_uninstall_done', { name }))
    if (result.restart_required) markRestartRequired()
    await reload()
    await loadSnapshots()
  } catch (err) {
    message.error(serverErrorDetail(err, t('admin.deps_action_failed')))
  } finally {
    uninstalling.value = ''
  }
}

onMounted(() => {
  void reload()
  void loadSnapshots()
  void restoreActiveJob()
})
onUnmounted(stopPolling)
</script>

<style scoped>
.deps-view { padding: 4px; }
.page-desc { margin: 4px 0 0; font-size: var(--fs-sm); color: var(--text-secondary); }
.block { margin-bottom: 16px; }
.block-tight { margin: 8px 0; }
.card-desc { margin: 0 0 10px; font-size: var(--fs-sm); color: var(--text-secondary); }

.restart-desc { margin: 0 0 8px; font-size: var(--fs-sm); }
.conflict-log {
  margin: 0;
  padding: 8px 10px;
  max-height: 220px;
  overflow: auto;
  border-radius: var(--radius-md);
  background: var(--bg-subtle, transparent);
  font-size: var(--fs-xs);
  line-height: 1.5;
  white-space: pre-wrap;
  word-break: break-word;
}

.engine-meta {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  margin-bottom: 12px;
  font-size: var(--fs-sm);
  color: var(--text-secondary);
}
.engine-path {
  padding: 2px 6px;
  border-radius: var(--radius-md);
  background: var(--bg-subtle, transparent);
  border: var(--hairline-width) solid var(--border);
  font-size: var(--fs-xs);
  word-break: break-all;
}
.engine-tool {
  padding: 2px 6px;
  border-radius: var(--radius-md);
  background: var(--bg-subtle, transparent);
  border: var(--hairline-width) solid var(--border);
  font-size: var(--fs-xs);
  font-variant-numeric: tabular-nums;
}

.job-head { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }
.job-target { font-size: var(--fs-sm); color: var(--text-secondary); word-break: break-all; }
.job-message { margin: 6px 0 0; font-size: var(--fs-sm); color: var(--text-secondary); }
.job-log {
  margin: 8px 0 0;
  padding: 8px 10px;
  max-height: 220px;
  overflow: auto;
  border-radius: var(--radius-lg);
  border: var(--hairline-width) solid var(--border);
  background: var(--bg-subtle, transparent);
  font-size: var(--fs-xs);
  line-height: 1.5;
  white-space: pre-wrap;
  word-break: break-word;
}

.filter-input { width: 220px; }
.pkg-name { font-weight: var(--fw-medium); word-break: break-all; }
.pkg-version { font-size: var(--fs-sm); color: var(--text-secondary); font-variant-numeric: tabular-nums; }

.snapshot-trigger {
  font-size: var(--fs-sm);
  color: var(--text-secondary);
  word-break: break-all;
  font-variant-numeric: tabular-nums;
}
.snapshot-label { margin-top: 2px; font-size: var(--fs-sm); color: var(--text-primary); word-break: break-word; }

.modal-line { margin: 0 0 6px; font-size: var(--fs-sm); color: var(--text-secondary); }
.modal-spec {
  margin: 0 0 10px;
  padding: 6px 10px;
  border-radius: var(--radius-md);
  border: var(--hairline-width) solid var(--border);
  background: var(--bg-subtle, transparent);
  font-size: var(--fs-sm);
  word-break: break-all;
  white-space: pre-wrap;
}
.modal-hint { margin: 8px 0 0; font-size: var(--fs-sm); color: var(--text-tertiary); }
.diff-block { margin-top: 10px; }
.diff-title { margin-bottom: 4px; font-size: var(--fs-sm); font-weight: var(--fw-medium); }
.diff-items { display: flex; flex-wrap: wrap; gap: 4px; align-items: center; }
.diff-more { font-size: var(--fs-sm); color: var(--text-tertiary); }

.search-row, .cmd-row { display: flex; gap: 8px; align-items: center; }
.search-row { margin-bottom: 10px; }
.cmd-prefix {
  flex: 0 0 auto;
  padding: 4px 8px;
  border-radius: var(--radius-md);
  background: var(--bg-subtle, transparent);
  border: var(--hairline-width) solid var(--border);
  font-size: var(--fs-sm);
  color: var(--text-secondary);
}
.cmd-input { flex: 1 1 auto; }
.cmd-hint { margin: 8px 0 0; font-size: var(--fs-sm); color: var(--text-tertiary); }
.cmd-error { margin: 8px 0 0; font-size: var(--fs-sm); color: var(--error); }

.pypi-row {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 8px 10px;
  border: var(--hairline-width) solid var(--border);
  border-radius: var(--radius-lg);
  margin-bottom: 8px;
  background: var(--bg-card);
}
.pypi-main { flex: 1 1 auto; min-width: 0; }
.pypi-head { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }
.pypi-summary {
  margin-top: 2px;
  font-size: var(--fs-sm);
  color: var(--text-secondary);
  word-break: break-word;
}
</style>
