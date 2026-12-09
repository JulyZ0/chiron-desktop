<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { message } from 'ant-design-vue'
import { SafetyCertificateOutlined } from '@ant-design/icons-vue'
import { useI18n } from 'vue-i18n'
import {
  getSessionIsolation,
  setSessionIsolation,
  type CredentialPolicy,
  type GitNetworkPolicy,
  type NetworkPolicy,
  type SessionIsolation,
} from '../../api'
import { serverErrorMessage } from '../../utils/apiError'

const props = defineProps<{
  sessionId: string
  projectId?: string | null
}>()

const { t } = useI18n()
const open = ref(false)
const saving = ref(false)
const status = ref<SessionIsolation | null>(null)
const network = ref<'' | NetworkPolicy>('')
const gitNetwork = ref<'' | GitNetworkPolicy>('')
const credential = ref<'' | CredentialPolicy>('')

const effective = computed(() => status.value?.effective)
const shadowActive = computed(() => effective.value?.workspace_mode === 'shadow')
const label = computed(() => {
  if (!effective.value) return t('settings.isolation_session_title')
  const net = effective.value.network_policy === 'offline'
    ? t('settings.network_policy_offline')
    : t('settings.network_policy_default')
  const cred = effective.value.credential_policy === 'isolated'
    ? t('settings.credential_policy_isolated')
    : t('settings.credential_policy_standard')
  const base = `${net} · ${cred}`
  return effective.value.git_network === 'deny'
    ? `${base} · ${t('settings.git_network_deny')}`
    : base
})

function sync(data: SessionIsolation) {
  status.value = data
  network.value = (data.network_policy || '') as '' | NetworkPolicy
  gitNetwork.value = (data.git_network || '') as '' | GitNetworkPolicy
  credential.value = (data.credential_policy || '') as '' | CredentialPolicy
}

async function load() {
  if (!props.sessionId) return
  try {
    sync(await getSessionIsolation(props.sessionId))
  } catch {
    status.value = null
  }
}

async function persist() {
  if (!props.sessionId || saving.value) return
  saving.value = true
  try {
    const next = await setSessionIsolation(props.sessionId, {
      network_policy: network.value || null,
      git_network: gitNetwork.value || null,
      credential_policy: credential.value || null,
    })
    sync(next)
    message.success(t('settings.isolation_session_saved'))
  } catch (err) {
    message.error(serverErrorMessage(err, t('settings.isolation_session_failed')))
  } finally {
    saving.value = false
  }
}

onMounted(load)
watch(() => props.sessionId, load)
</script>

<template>
  <a-popover
    v-model:open="open"
    trigger="click"
    placement="bottomRight"
    :disabled="!sessionId"
  >
    <template #content>
      <div class="iso-menu">
        <div class="iso-row">
          <span class="iso-label">{{ t('settings.network_policy_title') }}</span>
          <a-select
            v-model:value="network"
            size="small"
            style="width: 150px"
            @change="persist"
          >
            <a-select-option value="">
              {{ t('settings.isolation_session_inherit') }}
            </a-select-option>
            <a-select-option value="default">
              {{ t('settings.network_policy_default') }}
            </a-select-option>
            <a-select-option value="offline">
              {{ t('settings.network_policy_offline') }}
            </a-select-option>
          </a-select>
        </div>
        <div class="iso-row">
          <span class="iso-label">{{ t('settings.git_network_title') }}</span>
          <a-select
            v-model:value="gitNetwork"
            size="small"
            style="width: 150px"
            @change="persist"
          >
            <a-select-option value="">
              {{ t('settings.isolation_session_inherit') }}
            </a-select-option>
            <a-select-option value="allow">
              {{ t('settings.git_network_allow') }}
            </a-select-option>
            <a-select-option value="deny">
              {{ t('settings.git_network_deny') }}
            </a-select-option>
          </a-select>
        </div>
        <div class="iso-row">
          <span class="iso-label">{{ t('settings.credential_policy_title') }}</span>
          <a-select
            v-model:value="credential"
            size="small"
            style="width: 150px"
            @change="persist"
          >
            <a-select-option value="">
              {{ t('settings.isolation_session_inherit') }}
            </a-select-option>
            <a-select-option value="standard">
              {{ t('settings.credential_policy_standard') }}
            </a-select-option>
            <a-select-option value="isolated" :disabled="!shadowActive">
              {{ t('settings.credential_policy_isolated') }}
            </a-select-option>
          </a-select>
        </div>
        <p class="iso-hint">
          {{ shadowActive ? t('settings.isolation_session_hint') : t('settings.credential_requires_shadow') }}
        </p>
        <p v-if="effective" class="iso-effective">
          {{ t('settings.isolation_session_effective', {
            network: effective.network_policy,
            credentials: effective.credential_policy,
          }) }}
        </p>
      </div>
    </template>
    <button
      type="button"
      class="toolbar-btn iso-trigger"
      :title="`${t('settings.isolation_session_title')} · ${label}`"
      :aria-label="`${t('settings.isolation_session_title')} · ${label}`"
    >
      <SafetyCertificateOutlined />
    </button>
  </a-popover>
</template>

<style scoped>
.iso-menu {
  width: 270px;
}
.iso-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  margin-bottom: 10px;
}
.iso-label {
  font-size: var(--fs-sm);
  color: var(--text-secondary);
}
.iso-hint,
.iso-effective {
  margin: 6px 0 0;
  font-size: var(--fs-xs);
  line-height: 1.5;
  color: var(--text-tertiary);
}
.iso-trigger {
  display: inline-flex;
  align-items: center;
  justify-content: center;
}
</style>
