<script setup lang="ts">
/**
 * 工作区隔离设置。
 *
 * 三个独立属性，而不是旧的四挡“执行隔离”：
 *   · 工作区：无 / 影子（设备级；影子按项目自动创建）；
 *   · 网络：默认 / 禁外网；
 *   · 凭证：标准 / 隔离（项目密钥脱敏，需要影子）。
 *
 * 说明必须写清“挡得住什么、挡不住什么”：影子保护项目文件，不是整机沙箱。
 */
import { computed, onMounted, ref } from 'vue'
import { message } from 'ant-design-vue'
import { useI18n } from 'vue-i18n'
import {
  getWorkspaceIsolation,
  setWorkspaceIsolation,
  type CredentialPolicy,
  type NetworkPolicy,
  type WorkspaceMode,
} from '../../api'
import { useAuthStore } from '../../stores/auth'
import { serverErrorMessage } from '../../utils/apiError'

const { t } = useI18n()
const authStore = useAuthStore()

const loading = ref(false)
const saving = ref(false)
const loadError = ref('')
const workspaceMode = ref<WorkspaceMode>('none')
const networkPolicy = ref<NetworkPolicy>('default')
const credentialPolicy = ref<CredentialPolicy>('standard')

const credentialDisabled = computed(() => workspaceMode.value !== 'shadow')

function apply(data: { workspace_mode: WorkspaceMode; network_policy: NetworkPolicy; credential_policy: CredentialPolicy }) {
  workspaceMode.value = data.workspace_mode
  networkPolicy.value = data.network_policy
  credentialPolicy.value = data.credential_policy
}

async function withLocalAuth<T>(fn: () => Promise<T>): Promise<T> {
  try {
    return await fn()
  } catch (err) {
    const is401 = (err as { response?: { status?: number } })?.response?.status === 401
    if (!is401) throw err
    const ready = await authStore.ensureLocalSession(true)
    if (!ready) throw err
    return await fn()
  }
}

async function load() {
  loading.value = true
  loadError.value = ''
  try {
    apply(await withLocalAuth(() => getWorkspaceIsolation()))
  } catch (err) {
    loadError.value = serverErrorMessage(err, t('settings.workspace_load_failed'))
  } finally {
    loading.value = false
  }
}

async function save() {
  if (saving.value) return
  if (workspaceMode.value !== 'shadow' && credentialPolicy.value === 'isolated') {
    credentialPolicy.value = 'standard'
  }
  saving.value = true
  try {
    const next = await withLocalAuth(() =>
      setWorkspaceIsolation({
        workspace_mode: workspaceMode.value,
        network_policy: networkPolicy.value,
        credential_policy: credentialPolicy.value,
      }),
    )
    apply(next)
    message.success(t('settings.workspace_saved'))
  } catch (err) {
    message.error(serverErrorMessage(err, t('settings.workspace_save_failed')))
  } finally {
    saving.value = false
  }
}

onMounted(load)
</script>

<template>
  <div class="workspace-isolation">
    <a-spin :spinning="loading">
      <a-alert
        v-if="loadError"
        type="error"
        show-icon
        :message="loadError"
        class="block"
      />

      <section class="block">
        <h3>{{ t('settings.workspace_mode_title') }}</h3>
        <p class="hint">{{ t('settings.workspace_mode_hint') }}</p>
        <a-radio-group v-model:value="workspaceMode" class="options">
          <a-radio value="none">
            <strong>{{ t('settings.workspace_mode_none') }}</strong>
            <span class="desc">{{ t('settings.workspace_mode_none_desc') }}</span>
          </a-radio>
          <a-radio value="shadow">
            <strong>{{ t('settings.workspace_mode_shadow') }}</strong>
            <span class="desc">{{ t('settings.workspace_mode_shadow_desc') }}</span>
          </a-radio>
        </a-radio-group>
      </section>

      <section class="block">
        <h3>{{ t('settings.network_policy_title') }}</h3>
        <p class="hint">{{ t('settings.network_policy_hint') }}</p>
        <a-radio-group v-model:value="networkPolicy" class="options">
          <a-radio value="default">
            <strong>{{ t('settings.network_policy_default') }}</strong>
            <span class="desc">{{ t('settings.network_policy_default_desc') }}</span>
          </a-radio>
          <a-radio value="offline">
            <strong>{{ t('settings.network_policy_offline') }}</strong>
            <span class="desc">{{ t('settings.network_policy_offline_desc') }}</span>
          </a-radio>
        </a-radio-group>
      </section>

      <section class="block">
        <h3>{{ t('settings.credential_policy_title') }}</h3>
        <p class="hint">{{ t('settings.credential_policy_hint') }}</p>
        <a-radio-group v-model:value="credentialPolicy" class="options">
          <a-radio value="standard">
            <strong>{{ t('settings.credential_policy_standard') }}</strong>
            <span class="desc">{{ t('settings.credential_policy_standard_desc') }}</span>
          </a-radio>
          <a-radio value="isolated" :disabled="credentialDisabled">
            <strong>{{ t('settings.credential_policy_isolated') }}</strong>
            <span class="desc">{{ t('settings.credential_policy_isolated_desc') }}</span>
          </a-radio>
        </a-radio-group>
        <p v-if="credentialDisabled" class="hint warn">
          {{ t('settings.credential_requires_shadow') }}
        </p>
      </section>

      <div class="actions">
        <a-button type="primary" :loading="saving" @click="save">
          {{ t('settings.workspace_save') }}
        </a-button>
      </div>

      <p class="hint scope">{{ t('settings.workspace_scope_note') }}</p>
    </a-spin>
  </div>
</template>

<style scoped>
.workspace-isolation {
  max-width: 760px;
}
.block {
  margin-bottom: 22px;
}
h3 {
  margin: 0 0 6px;
  font-size: var(--fs-md);
}
.hint {
  margin: 0 0 10px;
  color: var(--text-secondary, #6b7280);
  font-size: var(--fs-sm);
  line-height: 1.6;
}
.hint.warn {
  color: var(--color-warning, #b45309);
}
.options {
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.desc {
  display: block;
  margin-top: 2px;
  color: var(--text-secondary, #6b7280);
  font-size: var(--fs-xs);
  line-height: 1.5;
}
.actions {
  margin: 18px 0;
}
.scope {
  border-top: 1px solid var(--border-color, #e5e7eb);
  padding-top: 12px;
}
</style>
