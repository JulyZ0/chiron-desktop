<script setup lang="ts">
// 影子模式运行时管理：按语言分 tab，管理应用私有的运行时副本。
//
// 为什么叫"影子"：所有运行时都装在应用数据目录下的 local/runtimes/ 里（按语言与
// 版本分目录），不进系统 PATH、不改注册表、不碰机器上已有的解释器。工作区再各自
// 持有 env 目录，所以这里的安装/卸载只影响本应用，不影响本机其他运行环境。
//
// 为什么按语言分 tab 而不是一屏大表：四个运行时（Python / Node / JDK / uv）的
// 版本节奏、体积、用途完全不同，混在一张表里没法读；分开之后每个 tab 只关心
// "这个语言装了哪些版本、哪些还能装"。
//
// 注意：注释放在 <script setup> **内部**。SFC 顶层（script/template/style 之外）
// 的文本里只要出现尖括号，Vue 的解析器就会当标签解析——写成 "<userData>/..."
// 会直接报 "Element is missing end tag"，而且不给行号，很难查。
import { computed, onMounted, ref } from 'vue'
import { Alert, Button, Card, Empty, Popconfirm, Space, TabPane, Table, Tabs, Tag, message } from 'ant-design-vue'
import { CheckCircleOutlined, DeleteOutlined, DownloadOutlined, ReloadOutlined } from '@ant-design/icons-vue'
import { useI18n } from 'vue-i18n'
import AdminPage from '@/components/admin/AdminPage.vue'
import { serverErrorMessage } from '../../utils/apiError'
import {
  getRuntimeDiskUsage,
  installRuntime,
  listRuntimes,
  removeRuntime,
  verifyRuntime,
  type RuntimeEntry,
  type RuntimeKind,
} from '../../api/runtimes'

const { t } = useI18n()

const loading = ref(false)
const loadError = ref('')
const entries = ref<RuntimeEntry[]>([])
const disk = ref<Record<string, number>>({})

/** tab 顺序固定：Python 最常用，uv 是 python 的配套工具，放最后。 */
const KINDS: { kind: RuntimeKind; label: string }[] = [
  { kind: 'python', label: 'Python' },
  { kind: 'node', label: 'Node.js' },
  { kind: 'jdk', label: 'JDK' },
  { kind: 'uv', label: 'uv' },
]

const activeKind = ref<RuntimeKind>('python')

/** 正在操作的条目（kind|version），用于禁用按钮并显示 loading。 */
const busy = ref<Record<string, string>>({})

function keyOf(entry: RuntimeEntry): string {
  return `${entry.kind}|${entry.version}`
}

function rowsFor(kind: RuntimeKind): RuntimeEntry[] {
  return entries.value.filter((entry) => entry.kind === kind)
}

function installedCount(kind: RuntimeKind): number {
  return rowsFor(kind).filter((entry) => entry.installed).length
}

/** 磁盘占用按 kind 汇总（后端按 kind+version 返回）。 */
const diskByKind = computed<Record<string, number>>(() => {
  const out: Record<string, number> = {}
  for (const [key, bytes] of Object.entries(disk.value)) {
    const kind = key.split('|')[0]
    out[kind] = (out[kind] ?? 0) + bytes
  }
  return out
})

const totalDisk = computed(() => Object.values(disk.value).reduce((sum, v) => sum + v, 0))

/** tab 标题形如 "Python (2)"：括号里是已安装数量。 */
function tabLabel(item: { kind: RuntimeKind; label: string }): string {
  return `${item.label} (${installedCount(item.kind)})`
}

function formatBytes(bytes?: number): string {
  if (!bytes || bytes <= 0) return '—'
  const units = ['B', 'KB', 'MB', 'GB']
  let value = bytes
  let unit = 0
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024
    unit += 1
  }
  return `${value.toFixed(unit === 0 ? 0 : 1)} ${units[unit]}`
}

function stateColor(entry: RuntimeEntry): string {
  if (!entry.installed) return 'default'
  if (entry.state === 'broken') return 'red'
  if (entry.blocked) return 'orange'
  return 'green'
}

function stateLabel(entry: RuntimeEntry): string {
  if (!entry.installed) return t('admin.shadow_state_available')
  if (entry.state === 'broken') return t('admin.shadow_state_broken')
  if (entry.state === 'installing') return t('admin.shadow_state_installing')
  return t('admin.shadow_state_ready')
}

async function load(): Promise<void> {
  loading.value = true
  loadError.value = ''
  try {
    const list = await listRuntimes()
    entries.value = list.entries ?? []
    try {
      const usage = await getRuntimeDiskUsage()
      const map: Record<string, number> = {}
      for (const item of usage) {
        map[`${item.kind}|${item.version}`] = item.bytes
      }
      disk.value = map
    } catch {
      // 磁盘统计失败不影响主列表：它只是展示信息
      disk.value = {}
    }
  } catch (err) {
    loadError.value = serverErrorMessage(err, t('admin.shadow_load_failed'))
  } finally {
    loading.value = false
  }
}

async function run(entry: RuntimeEntry, action: () => Promise<void>, successKey: string): Promise<void> {
  const key = keyOf(entry)
  busy.value = { ...busy.value, [key]: successKey }
  try {
    await action()
    message.success(t(successKey))
    await load()
  } catch (err) {
    message.error(serverErrorMessage(err, t('admin.shadow_action_failed')))
  } finally {
    const next = { ...busy.value }
    delete next[key]
    busy.value = next
  }
}

function onInstall(entry: RuntimeEntry): void {
  void run(entry, () => installRuntime(entry.kind, entry.version), 'admin.shadow_installed')
}

function onVerify(entry: RuntimeEntry): void {
  void run(entry, () => verifyRuntime(entry.kind, entry.version), 'admin.shadow_verified')
}

function onRemove(entry: RuntimeEntry, force = false): void {
  void run(entry, () => removeRuntime(entry.kind, entry.version, force), 'admin.shadow_removed')
}

const columns = computed(() => [
  { title: t('admin.shadow_col_version'), dataIndex: 'version', key: 'version', width: 180 },
  { title: t('admin.shadow_col_platform'), dataIndex: 'platform', key: 'platform', width: 130 },
  { title: t('admin.shadow_col_state'), key: 'state', width: 140 },
  { title: t('admin.shadow_col_size'), key: 'size', width: 110 },
  { title: t('admin.shadow_col_refs'), dataIndex: 'refs', key: 'refs', width: 90 },
  { title: t('admin.shadow_col_actions'), key: 'actions', width: 240 },
])

onMounted(() => {
  void load()
})
</script>

<template>
  <AdminPage
    :title="$t('admin.shadow_title')"
    :description="$t('admin.shadow_desc')"
  >
    <template #actions>
      <Button
        :loading="loading"
        data-test="runtime-refresh"
        @click="load"
      >
        <template #icon>
          <ReloadOutlined />
        </template>
        {{ $t('common.refresh') }}
      </Button>
    </template>

    <Alert
      class="block"
      type="info"
      show-icon
      :message="$t('admin.shadow_isolation_title')"
    >
      <template #description>
        {{ $t('admin.shadow_isolation_desc') }}
      </template>
    </Alert>

    <Alert
      v-if="loadError"
      class="block"
      type="error"
      show-icon
      :message="loadError"
    />

    <Card
      :bordered="false"
      class="block"
    >
      <Space
        size="large"
        wrap
      >
        <span>
          <span class="label">{{ $t('admin.shadow_total_disk') }}</span>
          <strong data-test="runtime-total-disk">{{ formatBytes(totalDisk) }}</strong>
        </span>
        <span
          v-for="item in KINDS"
          :key="item.kind"
        >
          <span class="label">{{ item.label }}</span>
          <strong>{{ formatBytes(diskByKind[item.kind]) }}</strong>
          <span class="label">
            · {{ $t('admin.shadow_installed_n', { n: installedCount(item.kind) }) }}
          </span>
        </span>
      </Space>
    </Card>

    <Tabs
      v-model:active-key="activeKind"
      data-test="runtime-tabs"
    >
      <TabPane
        v-for="item in KINDS"
        :key="item.kind"
        :tab="tabLabel(item)"
      >
        <Table
          :columns="columns"
          :data-source="rowsFor(item.kind)"
          :pagination="false"
          :loading="loading"
          row-key="version"
          size="small"
        >
          <template #bodyCell="{ column, record }">
            <template v-if="column.key === 'version'">
              <code class="mono">{{ (record as RuntimeEntry).version }}</code>
            </template>
            <template v-else-if="column.key === 'platform'">
              {{ (record as RuntimeEntry).platform || '—' }}
            </template>
            <template v-else-if="column.key === 'state'">
              <Tag
                :color="stateColor(record as RuntimeEntry)"
                :title="(record as RuntimeEntry).block_reason || (record as RuntimeEntry).reason || ''"
              >
                {{ stateLabel(record as RuntimeEntry) }}
              </Tag>
            </template>
            <template v-else-if="column.key === 'size'">
              {{ formatBytes((record as RuntimeEntry).size_bytes) }}
            </template>
            <template v-else-if="column.key === 'refs'">
              {{ (record as RuntimeEntry).refs ?? 0 }}
            </template>
            <template v-else-if="column.key === 'actions'">
              <Space>
                <Button
                  v-if="!(record as RuntimeEntry).installed"
                  type="primary"
                  size="small"
                  :disabled="(record as RuntimeEntry).blocked"
                  :loading="!!busy[keyOf(record as RuntimeEntry)]"
                  @click="onInstall(record as RuntimeEntry)"
                >
                  <template #icon>
                    <DownloadOutlined />
                  </template>
                  {{ $t('admin.shadow_install') }}
                </Button>
                <template v-else>
                  <Button
                    size="small"
                    :loading="!!busy[keyOf(record as RuntimeEntry)]"
                    @click="onVerify(record as RuntimeEntry)"
                  >
                    <template #icon>
                      <CheckCircleOutlined />
                    </template>
                    {{ $t('admin.shadow_verify') }}
                  </Button>
                  <Popconfirm
                    :title="$t('admin.shadow_remove_confirm')"
                    :description="$t('admin.shadow_remove_confirm_desc')"
                    :ok-text="$t('common.confirm')"
                    :cancel-text="$t('common.cancel')"
                    @confirm="onRemove(record as RuntimeEntry)"
                  >
                    <Button
                      danger
                      size="small"
                      :disabled="!!(record as RuntimeEntry).refs"
                      :loading="!!busy[keyOf(record as RuntimeEntry)]"
                    >
                      <template #icon>
                        <DeleteOutlined />
                      </template>
                      {{ $t('admin.shadow_remove') }}
                    </Button>
                  </Popconfirm>
                </template>
              </Space>
            </template>
          </template>
          <template #emptyText>
            <Empty :description="$t('admin.shadow_empty')" />
          </template>
        </Table>
      </TabPane>
    </Tabs>
  </AdminPage>
</template>

<style scoped>
.block {
  margin-bottom: 16px;
}
.label {
  color: var(--text-tertiary, #81858c);
  margin-inline-end: 6px;
}
.mono {
  font-family: var(--font-mono, monospace);
}
</style>
