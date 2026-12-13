<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { message } from 'ant-design-vue'
import { useI18n } from 'vue-i18n'
import AdminPage from '@/components/admin/AdminPage.vue'
import {
  bindRuntimes,
  deleteRuntime,
  getRuntimeJob,
  installRuntime,
  listEnvironments,
  listRuntimeComponents,
  listRuntimes,
  pruneRuntimes,
  recheckAllRuntimes,
  recheckRuntime,
  snapshotEnvironment,
  type RuntimeBinding,
  type RuntimeCatalogItem,
  type RuntimeComponent,
  type RuntimeEnvironmentItem,
} from '../../api/runtime'
import { serverErrorMessage } from '../../utils/apiError'
import { formatAgo, formatBytes } from '../../utils/shadowUsage'

const { t } = useI18n()

const catalog = ref<RuntimeCatalogItem[]>([])
const environments = ref<RuntimeEnvironmentItem[]>([])
const loading = ref(false)
const error = ref('')

const installing = ref(false)
const installKind = ref('python')
const installVersion = ref('')
const installJobError = ref('')
const recheckingAll = ref(false)

const scopeKind = ref('workspace')
const scopeID = ref('')
const bindingKind = ref('')
const bindingVersion = ref('')
const bindings = ref<RuntimeBinding[]>([])
const savingBindings = ref(false)

const componentOpen = ref(false)
const componentLoading = ref(false)
const componentItems = ref<RuntimeComponent[]>([])
const componentTitle = ref('')

const installed = computed(() => catalog.value.filter(item => Boolean(item.id)))
const available = computed(() => catalog.value.filter(item => item.status === 'available'))
const installVersions = computed(() => available.value.filter(item => item.kind === installKind.value))
const totalBytes = computed(() => installed.value.reduce((sum, item) => sum + (item.size_on_disk_bytes ?? 0), 0))
const bindingCandidates = computed(() => installed.value.filter(item => item.kind === bindingKind.value))

const kindOptions = computed(() =>
  Array.from(new Set(available.value.map(item => item.kind))).map(value => ({ label: value, value })),
)
const installVersionOptions = computed(() =>
  installVersions.value.map(item => ({ label: item.version, value: item.version })),
)
const bindingKindOptions = computed(() =>
  Array.from(new Set(installed.value.map(item => item.kind))).map(value => ({ label: value, value })),
)
const bindingVersionOptions = computed(() =>
  bindingCandidates.value.map(item => ({ label: item.version, value: item.version })),
)
const scopeKindOptions = computed(() => [
  { label: t('admin.runtime.scope_workspace'), value: 'workspace' },
  { label: t('admin.runtime.scope_project_root'), value: 'project-root' },
  { label: t('admin.runtime.scope_global'), value: 'global' },
])

const installedColumns = computed(() => [
  { title: t('admin.runtime.col_kind'), dataIndex: 'kind', key: 'kind' },
  { title: t('admin.runtime.col_version'), dataIndex: 'version', key: 'version' },
  { title: t('admin.runtime.col_backend'), key: 'backend', width: 100 },
  { title: t('admin.runtime.col_platform'), dataIndex: 'platform', key: 'platform' },
  { title: t('admin.runtime.col_status'), key: 'status', width: 140 },
  { title: t('admin.runtime.col_reason'), key: 'reason' },
  { title: t('admin.runtime.col_size'), key: 'size', width: 110 },
  { title: t('admin.runtime.col_last_used'), key: 'last_used', width: 150 },
  { title: t('admin.runtime.col_actions'), key: 'actions', width: 280 },
])

const bindingColumns = computed(() => [
  { title: t('admin.runtime.binding_kind'), dataIndex: 'kind', key: 'kind' },
  { title: t('admin.runtime.binding_version'), dataIndex: 'version', key: 'version' },
  { title: t('admin.runtime.col_backend'), key: 'backend', width: 100 },
  { title: t('admin.runtime.col_actions'), key: 'actions', width: 100 },
])

const environmentColumns = computed(() => [
  { title: t('admin.runtime.snapshot_scope'), key: 'scope' },
  { title: t('admin.runtime.snapshot_changed'), key: 'changed', width: 130 },
  { title: t('admin.runtime.col_status'), key: 'hash' },
])

watch(installKind, () => {
  installVersion.value = ''
})

watch(bindingKind, () => {
  bindingVersion.value = ''
})

function statusColor(status: string): string {
  if (status === 'verified' || status === 'ready') return 'green'
  if (status === 'installed') return 'cyan'
  if (status === 'broken') return 'red'
  if (status === 'installing') return 'blue'
  if (status === 'available') return 'default'
  return 'orange'
}

function rowKey(row: RuntimeCatalogItem): string {
  return row.id ?? `${row.kind}@${row.version}`
}

function bindingBackend(row: RuntimeBinding): string {
  const item = installed.value.find(entry => entry.kind === row.kind && entry.version === row.version)
  return item?.backend || 'managed'
}

async function load() {
  loading.value = true
  error.value = ''
  try {
    const [list, envs] = await Promise.all([listRuntimes(), listEnvironments()])
    catalog.value = list.items ?? []
    environments.value = envs.items ?? []
  } catch (err) {
    error.value = serverErrorMessage(err, t('admin.runtime.load_failed'))
  } finally {
    loading.value = false
  }
}

async function install() {
  if (!installKind.value || !installVersion.value) return
  installing.value = true
  installJobError.value = ''
  try {
    const result = await installRuntime(installKind.value, installVersion.value)
    message.success(t('admin.runtime.install_started'))
    await trackInstallJob(result.job_id)
  } catch (err) {
    message.error(serverErrorMessage(err, t('admin.runtime.action_failed')))
  } finally {
    installing.value = false
  }
}

/** 安装是异步任务：必须把最终状态与失败原因带回来，否则用户只看到 broken。 */
async function trackInstallJob(jobID: string) {
  const tick = async () => {
    try {
      const job = await getRuntimeJob(jobID)
      if (job.status === 'installing') {
        window.setTimeout(() => {
          void tick()
        }, 1200)
        return
      }
      await load()
      if (job.status === 'failed') {
        installJobError.value = job.error || t('admin.runtime.install_failed')
        message.error(installJobError.value)
        return
      }
      message.success(t('admin.runtime.install_done'))
    } catch (err) {
      message.error(serverErrorMessage(err, t('admin.runtime.action_failed')))
    }
  }
  await tick()
}

async function remove(item: RuntimeCatalogItem) {
  if (!item.id) return
  try {
    await deleteRuntime(item.id)
    message.success(t('admin.runtime.action_done'))
    await load()
  } catch (err) {
    message.error(serverErrorMessage(err, t('admin.runtime.action_failed')))
  }
}

/** 重新校验/修复：幂等，broken 能修回 verified，原因逐条回显。 */
async function recheck(item: RuntimeCatalogItem) {
  if (!item.id) return
  try {
    const result = await recheckRuntime(item.id)
    if (result.verdict.status === 'ready') {
      message.success(t('admin.runtime.recheck_ready'))
    } else {
      message.error(t('admin.runtime.recheck_broken', { reason: result.verdict.reason || '—' }))
    }
    await load()
  } catch (err) {
    message.error(serverErrorMessage(err, t('admin.runtime.action_failed')))
  }
}

async function recheckAll() {
  recheckingAll.value = true
  try {
    const result = await recheckAllRuntimes()
    message.info(t('admin.runtime.recheck_all_done', { ready: result.ready, broken: result.broken }))
    await load()
  } catch (err) {
    message.error(serverErrorMessage(err, t('admin.runtime.action_failed')))
  } finally {
    recheckingAll.value = false
  }
}

async function openComponents(item: RuntimeCatalogItem) {
  if (!item.id) return
  componentOpen.value = true
  componentLoading.value = true
  componentTitle.value = `${item.kind}@${item.version}`
  try {
    const result = await listRuntimeComponents(item.id)
    componentItems.value = result.items ?? []
  } catch (err) {
    componentItems.value = []
    message.error(serverErrorMessage(err, t('admin.runtime.action_failed')))
  } finally {
    componentLoading.value = false
  }
}

function addBinding() {
  if (!bindingKind.value || !bindingVersion.value) return
  if (bindings.value.some(item => item.kind === bindingKind.value)) {
    message.warning(t('admin.runtime.binding_duplicate'))
    return
  }
  bindings.value.push({ kind: bindingKind.value, version: bindingVersion.value })
  bindingVersion.value = ''
}

function removeBinding(row: RuntimeBinding) {
  const index = bindings.value.findIndex(item => item.kind === row.kind)
  if (index >= 0) bindings.value.splice(index, 1)
}

async function saveBindings() {
  if (scopeKind.value !== 'global' && !scopeID.value.trim()) {
    message.warning(t('admin.runtime.binding_scope_required'))
    return
  }
  savingBindings.value = true
  try {
    await bindRuntimes(
      scopeKind.value,
      scopeID.value.trim(),
      bindings.value.map((item, index) => ({ ...item, position: index })),
    )
    message.success(t('admin.runtime.binding_saved'))
  } catch (err) {
    message.error(serverErrorMessage(err, t('admin.runtime.action_failed')))
  } finally {
    savingBindings.value = false
  }
}

async function takeSnapshot() {
  if (scopeKind.value !== 'global' && !scopeID.value.trim()) {
    message.warning(t('admin.runtime.binding_scope_required'))
    return
  }
  try {
    await snapshotEnvironment(scopeKind.value, scopeID.value.trim())
    message.success(t('admin.runtime.snapshot_created'))
    await load()
  } catch (err) {
    message.error(serverErrorMessage(err, t('admin.runtime.action_failed')))
  }
}

async function prune() {
  try {
    const result = await pruneRuntimes(false)
    const candidates = Array.isArray(result.candidates) ? result.candidates.length : 0
    message.info(t('admin.runtime.prune_result', { count: candidates }))
  } catch (err) {
    message.error(serverErrorMessage(err, t('admin.runtime.action_failed')))
  }
}

onMounted(load)
</script>

<template>
  <AdminPage
    :title="t('admin.runtime.page_title')"
    :description="t('admin.runtime.page_desc')"
  >
    <template #actions>
      <a-button
        :loading="loading"
        @click="load"
      >
        {{ t('admin.runtime.refresh') }}
      </a-button>
      <a-button
        :loading="recheckingAll"
        @click="recheckAll"
      >
        {{ t('admin.runtime.recheck_all') }}
      </a-button>
      <a-button @click="prune">
        {{ t('admin.runtime.prune') }}
      </a-button>
    </template>

    <a-alert
      v-if="error"
      type="error"
      show-icon
      :message="error"
      class="block"
    />

    <a-alert
      v-if="installJobError"
      type="error"
      show-icon
      class="block"
      :message="t('admin.runtime.install_failed')"
      :description="installJobError"
      closable
      @close="installJobError = ''"
    />

    <p class="usage">
      {{ t('admin.runtime.total_usage', { count: installed.length, size: formatBytes(totalBytes) }) }}
    </p>

    <a-spin :spinning="loading">
      <a-tabs>
        <a-tab-pane
          key="installed"
          :tab="t('admin.runtime.tab_installed')"
        >
          <a-table
            v-if="installed.length"
            size="small"
            :pagination="false"
            :row-key="rowKey"
            :columns="installedColumns"
            :data-source="installed"
          >
            <template #bodyCell="{ column, record }">
              <template v-if="column.key === 'backend'">
                <a-tag :color="record.backend === 'scoop' ? 'purple' : 'default'">
                  {{ record.backend === 'scoop' ? t('admin.runtime.backend_scoop') : t('admin.runtime.backend_managed') }}
                </a-tag>
              </template>
              <template v-else-if="column.key === 'status'">
                <a-space>
                  <a-tag :color="statusColor(record.status)">
                    {{ record.status }}
                  </a-tag>
                  <a-tooltip
                    v-if="record.verified_at"
                    :title="t('admin.runtime.verified_at_tip', { time: record.verified_at })"
                  >
                    <span class="meta">✓</span>
                  </a-tooltip>
                </a-space>
              </template>
              <template v-else-if="column.key === 'reason'">
                <span
                  v-if="record.error"
                  class="reason"
                >{{ record.error }}</span>
                <span
                  v-else
                  class="meta"
                >—</span>
              </template>
              <template v-else-if="column.key === 'size'">
                {{ formatBytes(record.size_on_disk_bytes ?? 0) }}
              </template>
              <template v-else-if="column.key === 'last_used'">
                {{ record.last_used_at ? formatAgo(record.last_used_at) : '—' }}
              </template>
              <template v-else-if="column.key === 'actions'">
                <a-space>
                  <a-button
                    size="small"
                    @click="recheck(record as RuntimeCatalogItem)"
                  >
                    {{ t('admin.runtime.recheck') }}
                  </a-button>
                  <a-button
                    size="small"
                    @click="openComponents(record as RuntimeCatalogItem)"
                  >
                    {{ t('admin.runtime.components') }}
                  </a-button>
                  <a-button
                    size="small"
                    danger
                    @click="remove(record as RuntimeCatalogItem)"
                  >
                    {{ t('admin.runtime.delete') }}
                  </a-button>
                </a-space>
              </template>
            </template>
          </a-table>
          <a-empty
            v-else
            :description="t('admin.runtime.no_items')"
          />
        </a-tab-pane>

        <a-tab-pane
          key="install"
          :tab="t('admin.runtime.tab_install')"
        >
          <p class="hint">
            {{ t('admin.runtime.install_hint') }}
          </p>
          <a-space class="block">
            <a-select
              v-model:value="installKind"
              :options="kindOptions"
              style="width: 160px"
              :placeholder="t('admin.runtime.install_kind')"
            />
            <a-select
              v-model:value="installVersion"
              :options="installVersionOptions"
              style="width: 180px"
              :placeholder="t('admin.runtime.install_version')"
            />
            <a-button
              type="primary"
              :loading="installing"
              :disabled="!installVersion"
              @click="install"
            >
              {{ t('admin.runtime.install_button') }}
            </a-button>
          </a-space>
          <a-table
            v-if="available.length"
            size="small"
            :pagination="false"
            :row-key="rowKey"
            :data-source="available"
            :columns="[
              { title: t('admin.runtime.col_kind'), dataIndex: 'kind', key: 'kind' },
              { title: t('admin.runtime.col_version'), dataIndex: 'version', key: 'version' },
              { title: t('admin.runtime.col_platform'), dataIndex: 'platform', key: 'platform' },
              { title: t('admin.runtime.col_status'), dataIndex: 'status', key: 'status' },
            ]"
            class="block"
          />
        </a-tab-pane>

        <a-tab-pane
          key="bindings"
          :tab="t('admin.runtime.tab_bindings')"
        >
          <a-space class="block">
            <a-select
              v-model:value="scopeKind"
              :options="scopeKindOptions"
              style="width: 150px"
            />
            <a-input
              v-model:value="scopeID"
              :placeholder="t('admin.runtime.binding_scope_id')"
              style="width: 280px"
            />
          </a-space>
          <a-space class="block">
            <a-select
              v-model:value="bindingKind"
              :options="bindingKindOptions"
              style="width: 160px"
              :placeholder="t('admin.runtime.binding_kind')"
            />
            <a-select
              v-model:value="bindingVersion"
              :options="bindingVersionOptions"
              style="width: 160px"
              :placeholder="t('admin.runtime.binding_version')"
            />
            <a-button @click="addBinding">
              {{ t('admin.runtime.binding_add') }}
            </a-button>
            <a-button
              type="primary"
              :loading="savingBindings"
              @click="saveBindings"
            >
              {{ t('admin.runtime.binding_save') }}
            </a-button>
          </a-space>
          <a-table
            v-if="bindings.length"
            size="small"
            :pagination="false"
            :columns="bindingColumns"
            :data-source="bindings"
            row-key="kind"
          >
            <template #bodyCell="{ column, record }">
              <template v-if="column.key === 'backend'">
                <a-tag :color="bindingBackend(record as RuntimeBinding) === 'scoop' ? 'purple' : 'default'">
                  {{ bindingBackend(record as RuntimeBinding) === 'scoop' ? t('admin.runtime.backend_scoop') : t('admin.runtime.backend_managed') }}
                </a-tag>
              </template>
              <template v-else-if="column.key === 'actions'">
                <a-button
                  size="small"
                  danger
                  @click="removeBinding(record as RuntimeBinding)"
                >
                  {{ t('admin.runtime.delete') }}
                </a-button>
              </template>
            </template>
          </a-table>
          <a-empty
            v-else
            :description="t('admin.runtime.binding_empty')"
          />
        </a-tab-pane>

        <a-tab-pane
          key="environments"
          :tab="t('admin.runtime.tab_environments')"
        >
          <a-space class="block">
            <a-select
              v-model:value="scopeKind"
              :options="scopeKindOptions"
              style="width: 150px"
            />
            <a-input
              v-model:value="scopeID"
              :placeholder="t('admin.runtime.binding_scope_id')"
              style="width: 280px"
            />
            <a-button
              type="primary"
              @click="takeSnapshot"
            >
              {{ t('admin.runtime.snapshot_create') }}
            </a-button>
          </a-space>
          <a-table
            v-if="environments.length"
            size="small"
            :pagination="false"
            :columns="environmentColumns"
            :data-source="environments"
            row-key="current_hash"
          >
            <template #bodyCell="{ column, record }">
              <template v-if="column.key === 'scope'">
                {{ record.snapshot.scope_kind }}:{{ record.snapshot.scope_id }}
              </template>
              <template v-else-if="column.key === 'changed'">
                <a-tag :color="record.changed ? 'red' : 'green'">
                  {{ record.changed ? t('admin.runtime.snapshot_changed_yes') : t('admin.runtime.snapshot_changed_no') }}
                </a-tag>
              </template>
              <template v-else-if="column.key === 'hash'">
                {{ record.current_hash?.slice(0, 12) }}
              </template>
            </template>
          </a-table>
          <a-empty
            v-else
            :description="t('admin.runtime.snapshot_empty')"
          />
        </a-tab-pane>
      </a-tabs>
    </a-spin>

    <a-drawer
      v-model:open="componentOpen"
      :title="componentTitle"
      width="520"
    >
      <a-spin :spinning="componentLoading">
        <a-table
          v-if="componentItems.length"
          size="small"
          :pagination="false"
          row-key="id"
          :data-source="componentItems"
          :columns="[
            { title: t('admin.runtime.binding_kind'), dataIndex: 'kind', key: 'kind' },
            { title: t('admin.runtime.components'), dataIndex: 'name', key: 'name' },
            { title: t('admin.runtime.col_version'), dataIndex: 'version', key: 'version' },
            { title: t('admin.runtime.col_size'), dataIndex: 'size_bytes', key: 'size_bytes' },
          ]"
        />
        <a-empty
          v-else
          :description="t('admin.runtime.components_empty')"
        />
      </a-spin>
    </a-drawer>
  </AdminPage>
</template>

<style scoped>
.block { margin-bottom: 16px; }
.usage {
  color: var(--text-muted);
  font-size: var(--fs-xs);
  margin: 0 0 12px;
}
.hint {
  color: var(--text-muted);
  font-size: var(--fs-xs);
  margin: 0 0 12px;
}
.reason {
  color: var(--danger-6, #cf1322);
  font-size: var(--fs-xs);
  word-break: break-all;
}
.meta {
  color: var(--text-muted);
  font-size: var(--fs-xs);
}
</style>
