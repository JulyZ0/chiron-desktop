<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { message } from 'ant-design-vue'
import { ReloadOutlined } from '@ant-design/icons-vue'
import { useI18n } from 'vue-i18n'
import { useDeviceStore } from '../../stores/device'

const { t } = useI18n()
const device = useDeviceStore()
const emit = defineEmits<{
  'dirty-change': [value: boolean]
}>()

const loading = ref(false)
const saving = ref(false)
const restarting = ref(false)
const specs = ref<Array<{ env: string; type: 'boolean'; default: boolean }>>([])
const draft = ref<Record<string, boolean>>({})
const saved = ref<Record<string, boolean>>({})
const unsupported = ref(false)
const needsRestart = ref(false)

const dirty = computed(() => JSON.stringify(draft.value) !== JSON.stringify(saved.value))
watch(dirty, (value) => emit('dirty-change', value), { immediate: true })

function valueOf(spec: { env: string; default: boolean }): boolean {
  const explicit = draft.value[spec.env]
  return explicit === undefined ? spec.default : explicit
}

function isSet(spec: { env: string }): boolean {
  return draft.value[spec.env] !== undefined
}

function labelKey(env: string): string {
  return `settings.engine_env_${env.toLowerCase()}`
}

function toggle(spec: { env: string; default: boolean }, next: boolean): void {
  draft.value = { ...draft.value, [spec.env]: next }
}

function resetToDefault(spec: { env: string }): void {
  const next = { ...draft.value }
  delete next[spec.env]
  draft.value = next
}

async function load(): Promise<void> {
  loading.value = true
  try {
    const result = await device.loadEngineEnvSettings()
    if (!result) {
      unsupported.value = true
      return
    }
    if (!result.ok) {
      message.error(result.message || t('settings.engine_env_load_failed'))
      return
    }
    specs.value = result.toggles ?? []
    draft.value = { ...(result.values ?? {}) }
    saved.value = { ...(result.values ?? {}) }
  } finally {
    loading.value = false
  }
}

async function save(): Promise<void> {
  saving.value = true
  try {
    const result = await device.saveEngineEnvSettings(draft.value)
    if (!result.ok) {
      message.error(
        t('settings.engine_env_save_failed', {
          detail: result.message || result.reason || 'unknown',
        }),
      )
      return
    }
    const written = { ...(result.values ?? {}) }
    draft.value = { ...written }
    saved.value = { ...written }
    needsRestart.value = true
    message.success(t('settings.engine_env_saved'))
  } finally {
    saving.value = false
  }
}

async function restartBackend(): Promise<void> {
  restarting.value = true
  try {
    const result = await device.restartLocalBackend()
    if (!result.ok) {
      const detail = result.code
        ? `${result.code}: ${result.message || result.reason || 'unknown'}`
        : result.message || result.reason || 'unknown'
      message.error(t('settings.engine_env_restart_failed', { detail }))
      return
    }
    needsRestart.value = false
    message.success(t('settings.engine_env_restarted'))
  } finally {
    restarting.value = false
  }
}

onMounted(() => {
  void load()
})
</script>

<template>
  <div class="engine-env-panel">
    <a-alert
      type="info"
      show-icon
      class="engine-env-intro"
      :message="$t('settings.engine_env_title')"
      :description="$t('settings.engine_env_intro')"
    />

    <a-alert
      v-if="unsupported"
      type="warning"
      show-icon
      :message="$t('settings.engine_env_unsupported')"
    />

    <a-spin v-else :spinning="loading">
      <div v-if="needsRestart" class="engine-env-restart">
        <span class="engine-env-restart-text">{{ $t('settings.engine_env_restart_hint') }}</span>
        <a-button
          type="primary"
          :loading="restarting"
          @click="restartBackend"
        >
          {{ restarting ? $t('settings.engine_env_restarting') : $t('settings.engine_env_restart_now') }}
        </a-button>
      </div>

      <div v-for="spec in specs" :key="spec.env" class="engine-env-row">
        <div class="engine-env-main">
          <div class="engine-env-label">{{ $t(labelKey(spec.env)) }}</div>
          <div class="engine-env-desc">{{ $t(`${labelKey(spec.env)}_desc`) }}</div>
          <div class="engine-env-meta">
            <a-tag :color="isSet(spec) ? 'blue' : 'default'">
              {{
                isSet(spec)
                  ? $t('settings.engine_env_explicitly_set')
                  : $t('settings.engine_env_not_set')
              }}
            </a-tag>
            <span class="engine-env-default">
              {{
                spec.default
                  ? $t('settings.engine_env_default_on')
                  : $t('settings.engine_env_default_off')
              }}
            </span>
            <a-button
              v-if="isSet(spec)"
              type="link"
              size="small"
              class="engine-env-reset"
              :title="$t('settings.engine_env_reset_default')"
              :aria-label="$t('settings.engine_env_reset_default')"
              @click="resetToDefault(spec)"
            >
              <ReloadOutlined />
            </a-button>
          </div>
          <code class="engine-env-name">{{ spec.env }}</code>
        </div>
        <a-switch
          :checked="valueOf(spec)"
          @change="(checked: unknown) => toggle(spec, Boolean(checked))"
        />
      </div>

      <div class="engine-env-actions">
        <a-button
          type="primary"
          :disabled="!dirty || saving"
          :loading="saving"
          @click="save"
        >
          {{ $t('settings.engine_env_save') }}
        </a-button>
      </div>
    </a-spin>
  </div>
</template>

<style scoped>
.engine-env-panel {
  display: flex;
  flex-direction: column;
  gap: 16px;
}

.engine-env-intro {
  margin-bottom: 4px;
}

.engine-env-restart {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 10px 14px;
  border-radius: 8px;
  background: var(--chiron-surface-muted, rgba(0, 0, 0, 0.03));
  border: 1px solid var(--chiron-border-color, rgba(0, 0, 0, 0.08));
}

.engine-env-restart-text {
  font-size: var(--fs-sm);
  line-height: 1.5;
  color: var(--chiron-text-secondary, rgba(0, 0, 0, 0.65));
}

.engine-env-row {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 20px;
  padding: 14px 0;
  border-bottom: 1px solid var(--chiron-border-color, rgba(0, 0, 0, 0.06));
}

.engine-env-main {
  display: flex;
  flex-direction: column;
  gap: 4px;
  min-width: 0;
}

.engine-env-label {
  font-size: var(--fs-base);
  font-weight: 500;
}

.engine-env-desc {
  font-size: var(--fs-sm);
  line-height: 1.55;
  color: var(--chiron-text-secondary, rgba(0, 0, 0, 0.65));
}

.engine-env-meta {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-top: 2px;
}

.engine-env-default {
  font-size: var(--fs-sm);
  color: var(--chiron-text-tertiary, rgba(0, 0, 0, 0.45));
}

.engine-env-reset {
  min-width: var(--space-10);
  min-height: var(--space-10);
  padding-inline: var(--space-2);
}

.engine-env-name {
  font-size: var(--fs-sm);
  color: var(--chiron-text-tertiary, rgba(0, 0, 0, 0.45));
  user-select: text;
}

.engine-env-actions {
  display: flex;
  justify-content: flex-end;
  padding-top: 4px;
}
</style>
