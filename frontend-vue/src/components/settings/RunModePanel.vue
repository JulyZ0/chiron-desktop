<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { message } from 'ant-design-vue'
import { useI18n } from 'vue-i18n'
import { useDeviceStore } from '../../stores/device'
import type { MountDepName, MountDepsStatus } from '../../stores/device'
import { useAuthStore } from '../../stores/auth'
import { api, API_URL } from '../../api'
import {
  fetchBrowserRuntimeStatus,
  isComponentUp,
  type BrowserRuntimeStatus,
  type ComponentsHealth,
} from '../../api/systemHealth'
import { serverErrorMessage } from '../../utils/apiError'

const { t } = useI18n()
const device = useDeviceStore()
const auth = useAuthStore()

const CONFIRM_WORD = 'DELETE'

const modalOpen = ref(false)
const confirmText = ref('')
const acknowledged = ref(false)
const busy = ref(false)
const helloAvailable = ref(true)
const password = ref('')
const passwordRequired = computed(() => !helloAvailable.value)
const wipeDataDir = ref('')

const confirmOk = computed(
  () =>
    acknowledged.value &&
    confirmText.value.trim() === CONFIRM_WORD &&
    (!passwordRequired.value || password.value.length > 0) &&
    !busy.value,
)

function openWipe() {
  confirmText.value = ''
  acknowledged.value = false
  password.value = ''
  modalOpen.value = true
  void device.checkHelloAvailability().then(ok => { helloAvailable.value = ok })
}

function closeWipe() {
  if (busy.value) return
  modalOpen.value = false
}

async function openConnection() {
  const ok = await device.openConnectionSetup()
  if (!ok) message.warning(t('settings.run_mode_setup_unsupported'))
}

const serverAddress = computed(() => String(device.settings?.apiUrl || ''))
const testing = ref(false)

async function testConnection() {
  if (testing.value) return
  const url = serverAddress.value.trim()
  if (!url) {
    message.warning(t('settings.run_mode_no_address'))
    return
  }
  testing.value = true
  try {
    await device.testServerUrl(url)
    message.success(t('settings.run_mode_test_ok'))
  } catch (err) {
    const detail = err instanceof Error && err.message ? err.message : String(err)
    message.error(t('settings.run_mode_test_failed', { error: detail }))
  } finally {
    testing.value = false
  }
}

type StatusKind = 'idle' | 'checking' | 'ok' | 'fail'

const isRemote = computed(() => device.mode === 'cloud')
const statusKind = ref<StatusKind>('idle')
const statusLatencyMs = ref<number | null>(null)
const statusError = ref('')
const statusCheckedAt = ref<Date | null>(null)
const components = ref<ComponentsHealth | null>(null)
const browserStatus = ref<BrowserRuntimeStatus | null>(null)

const browserSourceLabel = computed(() => {
  const source = browserStatus.value?.source || ''
  switch (source) {
    case 'bundled': return t('settings.browser_source_bundled')
    case 'cdp': return t('settings.browser_source_cdp')
    default: return t('settings.browser_source_unavailable')
  }
})

async function loadBrowserStatus() {
  browserStatus.value = await fetchBrowserRuntimeStatus()
}
const modelCount = ref<number | null>(null)

const depsStatus = ref<MountDepsStatus | null>(null)
const depsBusy = ref<MountDepName | ''>('')

async function loadMountDeps() {
  depsStatus.value = await device.getMountDepsStatus()
}

let depsPoll: ReturnType<typeof setInterval> | null = null
function stopDepsPoll() {
  if (depsPoll) {
    clearInterval(depsPoll)
    depsPoll = null
  }
}
function pollWinfspInstalled(timeoutMs = 180000) {
  stopDepsPoll()
  const started = Date.now()
  depsPoll = setInterval(async () => {
    await loadMountDeps()
    if (depsStatus.value?.winfsp.installed || Date.now() - started >= timeoutMs) stopDepsPoll()
  }, 3000)
}

function refreshDepsOnFocus() {
  if (device.isDesktop) void loadMountDeps()
}

async function installMountDep(name: MountDepName) {
  if (depsBusy.value) return
  depsBusy.value = name
  try {
    const res = await device.installMountDep(name)
    if (!res.ok) {
      message.error(res.message || t('settings.mount_deps_failed'))
      return
    }
    if (res.launched) {
      message.info(t('settings.mount_deps_winfsp_launched'))
      pollWinfspInstalled()
    } else {
      message.success(t('settings.mount_deps_done'))
    }
    await loadMountDeps()
  } finally {
    depsBusy.value = ''
  }
}

const activeEndpoint = computed(() => {
  const remote = serverAddress.value.trim()
  if (isRemote.value) return remote
  return API_URL || remote
})

const identity = computed(
  () => auth.user?.email || auth.user?.nickname || auth.user?.name || '—',
)

const dataDir = computed(() => String(device.settings?.local?.dataDir || ''))

const componentRows = computed(() => {
  const c = components.value
  const state = (key: 'gateway' | 'engine' | 'postgres' | 'redis') => {
    if (!c) return 'unknown' as const
    return isComponentUp(c[key]) ? ('up' as const) : ('down' as const)
  }
  return [
    { key: 'gateway', label: t('settings.run_status_component_gateway'), state: state('gateway') },
    { key: 'engine', label: t('settings.run_status_component_engine'), state: state('engine') },
    { key: 'postgres', label: t('settings.run_status_component_postgres'), state: state('postgres') },
    { key: 'redis', label: t('settings.run_status_component_redis'), state: state('redis') },
  ]
})

const execRows = computed(() => [
  {
    label: t('settings.run_status_agent_loop'),
    value: isRemote.value
      ? t('settings.run_status_on_server_engine')
      : t('settings.run_status_on_local_engine'),
  },
  {
    label: t('settings.run_status_tool_calls'),
    value: isRemote.value
      ? t('settings.run_status_server_sandbox')
      : t('settings.run_status_local_sandbox'),
  },
  {
    label: t('settings.run_status_file_access'),
    value: isRemote.value
      ? t('settings.run_status_server_files')
      : t('settings.run_status_local_files'),
  },
  {
    label: t('settings.run_status_desktop_role'),
    value: t('settings.run_status_desktop_ui_only'),
  },
])

const statusTag = computed(() => {
  if (statusKind.value === 'checking') {
    return { color: 'processing', text: t('settings.run_status_checking') }
  }
  if (statusKind.value === 'ok') return { color: 'green', text: t('settings.run_status_connected') }
  if (statusKind.value === 'fail') return { color: 'red', text: t('settings.run_status_failed') }
  return { color: 'default', text: t('settings.run_status_unknown') }
})

const checkedAtLabel = computed(() =>
  statusCheckedAt.value ? statusCheckedAt.value.toLocaleTimeString() : '',
)

async function refreshStatus() {
  if (statusKind.value === 'checking') return
  statusKind.value = 'checking'
  statusError.value = ''
  const started = performance.now()
  try {
    const res = await api.get('/v1/system/components', { timeout: 8000 })
    const data = res?.data?.data ?? res?.data
    components.value = data && typeof data === 'object' ? (data as ComponentsHealth) : null
    statusKind.value = 'ok'
    statusLatencyMs.value = Math.round(performance.now() - started)
    void loadModelCount()
  } catch (err) {
    components.value = null
    statusLatencyMs.value = null
    statusKind.value = 'fail'
    const fallback = (err as Error)?.message || String(err)
    statusError.value = serverErrorMessage(err, fallback)
  } finally {
    statusCheckedAt.value = new Date()
  }
}

async function loadModelCount() {
  try {
    const { data } = await api.get('/v1/models', { timeout: 6000 })
    const list = Array.isArray(data?.data?.models) ? data.data.models : []
    modelCount.value = list.length
  } catch {
    modelCount.value = null
  }
}


async function submit() {
  if (!confirmOk.value) return
  busy.value = true
  try {
    const result = await device.wipeLocalData(password.value)
    if (result.ok) {
      modalOpen.value = false
      message.success(t('settings.run_mode_wipe_done'))
      return
    }
    if (result.reason === 'needs-password') {
      helloAvailable.value = false
      message.info(t('settings.run_mode_wipe_need_password'))
    } else if (result.reason === 'bad-credential') {
      password.value = ''
      message.error(t('settings.run_mode_wipe_bad_password'))
    } else if (result.reason === 'account-issue') {
      message.error(result.message || t('settings.run_mode_wipe_account_issue'))
    } else if (result.reason === 'verification-unavailable') {
      wipeDataDir.value = result.dataDir || ''
      message.warning(t('settings.run_mode_wipe_verify_unavailable'))
    } else if (result.reason === 'denied') {
      message.warning(t('settings.run_mode_wipe_hello_failed'))
    } else if (result.reason === 'unsupported') {
      message.warning(t('settings.run_mode_wipe_unsupported'))
    } else {
      message.error(t('settings.run_mode_wipe_failed'))
    }
  } catch {
    message.error(t('settings.run_mode_wipe_failed'))
  } finally {
    busy.value = false
  }
}

onMounted(() => {
  void device.ensureReady()
  void refreshStatus()
  void loadBrowserStatus()
  if (device.isDesktop) {
    void loadMountDeps()
    window.addEventListener('focus', refreshDepsOnFocus)
  }
})

onUnmounted(() => {
  stopDepsPoll()
  window.removeEventListener('focus', refreshDepsOnFocus)
})
</script>

<template>
  <div class="run-mode-panel">
    <div class="mode-block">
      <div class="mode-block-title">
        {{ $t('settings.run_mode') }}
      </div>
      <div class="mode-row">
        <span class="mode-label">{{ $t('settings.run_mode_current', { mode: device.mode === 'cloud' ? $t('settings.run_mode_cloud') : $t('settings.run_mode_local') }) }}</span>
        <a-tag :color="device.mode === 'cloud' ? 'blue' : 'green'">
          {{ device.mode === 'cloud' ? $t('settings.run_mode_cloud') : $t('settings.run_mode_local') }}
        </a-tag>
        <a-button
          :disabled="!device.isDesktop"
          @click="openConnection"
        >
          {{ $t('settings.run_mode_open_setup') }}
        </a-button>
        <a-button
          v-if="device.mode === 'cloud' && device.isDesktop"
          :loading="testing"
          @click="testConnection"
        >
          {{ $t('settings.run_mode_test_connection') }}
        </a-button>
      </div>
      <div v-if="device.mode === 'cloud'" class="mode-row">
        <span class="mode-hint">{{ $t('settings.run_mode_server_address') }}：</span>
        <code class="mode-address">{{ serverAddress || '—' }}</code>
      </div>
      <p class="mode-hint mode-hint-block">
        {{ device.mode === 'cloud' ? $t('settings.run_mode_cloud_hint') : $t('settings.run_mode_local_hint') }}
      </p>
    </div>

    <div class="mode-block">
      <div class="mode-block-title status-title">
        <span>{{ $t('settings.run_status_title') }}</span>
        <a-button
          size="small"
          :loading="statusKind === 'checking'"
          @click="refreshStatus"
        >
          {{ $t('settings.run_status_refresh') }}
        </a-button>
      </div>

      <div class="mode-row status-row">
        <a-tag :color="statusTag.color">{{ statusTag.text }}</a-tag>
        <span v-if="statusLatencyMs !== null" class="mode-hint">{{ statusLatencyMs }} ms</span>
        <span v-if="checkedAtLabel" class="mode-hint">
          {{ $t('settings.run_status_last_checked', { time: checkedAtLabel }) }}
        </span>
      </div>
      <p v-if="statusKind === 'fail'" class="mode-hint mode-hint-block status-error">
        {{ statusError }}
      </p>

      <div class="status-components">
        <span
          v-for="c in componentRows"
          :key="c.key"
          class="status-component"
          :class="`is-${c.state}`"
        >
          <span class="status-dot" aria-hidden />{{ c.label }}
        </span>
      </div>

      <div
        v-if="browserStatus"
        class="status-components"
      >
        <span
          class="status-component"
          :class="browserStatus.available ? 'is-up' : 'is-down'"
          :title="browserStatus.bundled_path || browserStatus.cdp_url || ''"
        >
          <span class="status-dot" aria-hidden />{{ $t('settings.browser_status_title') }} · {{ browserSourceLabel }}
        </span>
      </div>
      <p
        v-if="browserStatus && !browserStatus.available"
        class="mode-hint mode-hint-block"
      >
        {{ browserStatus.hint || $t('settings.browser_status_unavailable') }}
      </p>

      <dl class="status-list">
        <div v-for="row in execRows" :key="row.label" class="status-item">
          <dt>{{ row.label }}</dt>
          <dd>{{ row.value }}</dd>
        </div>
        <div class="status-item">
          <dt>{{ $t('settings.run_status_endpoint') }}</dt>
          <dd class="status-code">{{ activeEndpoint || '—' }}</dd>
        </div>
        <div class="status-item">
          <dt>{{ $t('settings.run_status_data') }}</dt>
          <dd>
            {{ isRemote ? $t('settings.run_status_data_server') : (dataDir || $t('settings.run_status_data_local')) }}
          </dd>
        </div>
        <div class="status-item">
          <dt>{{ $t('settings.run_status_identity') }}</dt>
          <dd>{{ identity }}</dd>
        </div>
        <div class="status-item">
          <dt>{{ $t('settings.run_status_models') }}</dt>
          <dd>
            {{ modelCount === null ? '—' : $t('settings.run_status_models_count', { count: modelCount }) }}
          </dd>
        </div>
      </dl>

      <p class="mode-hint mode-hint-block">
        {{ $t('settings.run_status_exec_note') }}
      </p>
    </div>

    <div v-if="device.isDesktop && depsStatus" class="mode-block">
      <div class="mode-block-title status-title">
        <span>{{ $t('settings.mount_deps_title') }}</span>
        <a-button size="small" @click="loadMountDeps">
          {{ $t('settings.mount_deps_refresh') }}
        </a-button>
      </div>
      <p class="mode-hint mode-hint-block">
        {{ $t('settings.mount_deps_hint') }}
      </p>
      <div v-if="!depsStatus.supported" class="mode-row">
        <span class="mode-hint">{{ $t('settings.mount_deps_unsupported') }}</span>
      </div>
      <template v-else>
        <div class="mode-row deps-row">
          <span class="deps-name">rclone</span>
          <a-tag :color="depsStatus.rclone.installed ? 'green' : 'default'">
            {{ depsStatus.rclone.installed ? $t('settings.mount_deps_installed') : $t('settings.mount_deps_missing') }}
          </a-tag>
          <span class="mode-hint">{{ depsStatus.rclone.installed ? depsStatus.rclone.path : depsStatus.rclone.version }}</span>
          <a-button
            v-if="!depsStatus.rclone.installed"
            size="small"
            :loading="depsBusy === 'rclone'"
            @click="installMountDep('rclone')"
          >
            {{ depsBusy === 'rclone' ? $t('settings.mount_deps_installing') : $t('settings.mount_deps_install') }}
          </a-button>
        </div>
        <div class="mode-row deps-row">
          <span class="deps-name">WinFsp</span>
          <a-tag :color="depsStatus.winfsp.installed ? 'green' : 'default'">
            {{ depsStatus.winfsp.installed ? $t('settings.mount_deps_installed') : $t('settings.mount_deps_missing') }}
          </a-tag>
          <span class="mode-hint">{{ depsStatus.winfsp.installed ? (depsStatus.winfsp.installedVersion || depsStatus.winfsp.version) : depsStatus.winfsp.version }}</span>
          <a-button
            v-if="!depsStatus.winfsp.installed"
            size="small"
            :loading="depsBusy === 'winfsp'"
            @click="installMountDep('winfsp')"
          >
            {{ depsBusy === 'winfsp' ? $t('settings.mount_deps_installing') : $t('settings.mount_deps_winfsp_install') }}
          </a-button>
        </div>
      </template>
    </div>

    <div class="mode-block mode-danger-block">
      <div class="mode-block-title">
        {{ $t('settings.run_mode_wipe_title') }}
      </div>
      <p class="mode-hint mode-hint-block">
        {{ $t('settings.run_mode_wipe_desc') }}
      </p>
      <div class="mode-row">
        <a-button
          danger
          :disabled="!device.isDesktop || device.wiping"
          :loading="device.wiping"
          @click="openWipe"
        >
          {{ $t('settings.run_mode_wipe_button') }}
        </a-button>
        <span v-if="!device.isDesktop" class="mode-hint">
          {{ $t('settings.run_mode_desktop_only') }}
        </span>
      </div>
    </div>

    <a-modal
      v-model:open="modalOpen"
      :title="$t('settings.run_mode_wipe_modal_title')"
      :ok-text="$t('settings.run_mode_wipe_submit')"
      :cancel-text="$t('common.cancel')"
      :confirm-loading="busy"
      :mask-closable="!busy"
      :closable="!busy"
      :ok-button-props="{ disabled: !confirmOk, danger: true }"
      @ok="submit"
      @cancel="closeWipe"
    >
      <a-alert
        type="error"
        show-icon
        class="mode-wipe-alert"
        :message="$t('settings.run_mode_wipe_warning_title')"
        :description="$t('settings.run_mode_wipe_warning_body')"
      />

      <p class="mode-modal-line">
        {{ $t('settings.run_mode_wipe_will_clear') }}
      </p>
      <ul class="mode-clear-list">
        <li>{{ $t('settings.run_mode_wipe_clear_conversations') }}</li>
        <li>{{ $t('settings.run_mode_wipe_clear_knowledge') }}</li>
        <li>{{ $t('settings.run_mode_wipe_clear_files') }}</li>
        <li>{{ $t('settings.run_mode_wipe_clear_cache') }}</li>
      </ul>

      <a-checkbox v-model:checked="acknowledged" class="mode-ack">
        {{ $t('settings.run_mode_wipe_ack') }}
      </a-checkbox>

      <div class="mode-confirm">
        <div class="mode-confirm-label">
          {{ $t('settings.run_mode_wipe_confirm_hint', { word: CONFIRM_WORD }) }}
        </div>
        <a-input
          v-model:value="confirmText"
          :placeholder="$t('settings.run_mode_confirm_placeholder', { word: CONFIRM_WORD })"
          :disabled="busy"
        />
      </div>

      <div v-if="helloAvailable" class="mode-hello-hint">
        <p class="mode-hint">
          {{ $t('settings.run_mode_wipe_hello_hint') }}
        </p>
      </div>
      <div v-else class="mode-hello-hint">
        <div class="mode-confirm-label">
          {{ $t('settings.run_mode_wipe_password_label') }}
        </div>
        <a-input-password
          v-model:value="password"
          :placeholder="$t('settings.run_mode_wipe_password_placeholder')"
          :disabled="busy"
          autocomplete="current-password"
        />
        <p class="mode-hint mode-hello-hint">
          {{ $t('settings.run_mode_wipe_password_hint') }}
        </p>
        <p class="mode-hint mode-hello-hint">
          {{ $t('settings.run_mode_wipe_offline_hint') }}
        </p>
        <p v-if="wipeDataDir" class="mode-hint mode-data-dir">
          {{ wipeDataDir }}
        </p>
      </div>
    </a-modal>
  </div>
</template>

<style scoped>
.mode-block { padding-block: 4px 20px; }
.mode-block + .mode-block { border-top: var(--hairline-width) solid var(--border-card, var(--border)); padding-top: 20px; }
.mode-block-title { font-weight: var(--fw-semibold); color: var(--text-primary); margin-bottom: 12px; }
.mode-row { display: flex; align-items: center; gap: 10px; flex-wrap: wrap; margin-bottom: 12px; }
.mode-label { color: var(--text-primary); }
.mode-hint { color: var(--text-secondary); font-size: var(--fs-sm); }
.mode-hint-block { margin: 0 0 12px; line-height: 1.6; }
.mode-address { font-family: var(--font-mono); font-size: var(--fs-sm); color: var(--text-primary); }
.mode-danger-block .mode-block-title { color: var(--color-error, #cf1322); }
.mode-wipe-alert { margin-bottom: 16px; }
.mode-modal-line { margin: 0 0 10px; color: var(--text-primary); }
.mode-clear-list {
  margin: 0 0 12px;
  padding-inline-start: 20px;
  color: var(--text-secondary);
  font-size: var(--fs-sm);
}
.mode-ack { margin-bottom: 4px; }
.mode-confirm { margin-top: 16px; padding-top: 12px; border-top: var(--hairline-width) solid var(--border-card, var(--border)); }
.mode-confirm-label { margin-bottom: 8px; color: var(--text-secondary); font-size: var(--fs-sm); }
.mode-hello-hint { margin: 12px 0 0; }
.mode-data-dir {
  font-family: var(--font-mono, monospace);
  overflow-wrap: anywhere;
  color: var(--text-primary);
}

.status-title {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}
.status-row { margin-bottom: 8px; }
.status-error { color: var(--color-error, #cf1322); }
.status-components {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  margin-bottom: 12px;
}
.status-component {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 3px 10px;
  border: var(--hairline-width) solid var(--border-card, var(--border));
  border-radius: 999px;
  font-size: var(--fs-sm);
  color: var(--text-secondary);
}
.status-dot {
  width: 7px;
  height: 7px;
  border-radius: 50%;
  background: var(--text-tertiary);
}
.status-component.is-up .status-dot { background: var(--color-success, #2f855a); }
.status-component.is-down .status-dot { background: var(--color-error, #cf1322); }
.status-component.is-up { color: var(--text-primary); }
.status-list {
  display: flex;
  flex-direction: column;
  gap: 8px;
  margin: 0 0 12px;
}
.status-item { display: flex; gap: 12px; align-items: baseline; }
.status-item dt {
  flex: none;
  width: 76px;
  color: var(--text-tertiary);
  font-size: var(--fs-sm);
}
.status-item dd {
  margin: 0;
  min-width: 0;
  color: var(--text-primary);
  font-size: var(--fs-sm);
  line-height: 1.6;
  overflow-wrap: anywhere;
}
.status-code { font-family: var(--font-mono, monospace); direction: ltr; }
.deps-row { margin-bottom: 8px; }
.deps-name { width: 64px; font-weight: var(--fw-medium); }
</style>
