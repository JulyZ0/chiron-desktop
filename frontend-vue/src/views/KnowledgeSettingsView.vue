<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { Alert, Button, Input, Radio, Spin, Tag, message } from 'ant-design-vue'
import { ArrowLeftOutlined, CloudServerOutlined, CloudOutlined } from '@ant-design/icons-vue'
import { useI18n } from 'vue-i18n'
import PageSkeleton from '../components/common/PageSkeleton.vue'
import {
  getKnowledgeSettings,
  putKnowledgeSettings,
  verifyKnowledgeSettings,
  type KnowledgeSettings,
  type ProviderName,
} from '../api/knowledge'
import { serverErrorDetail } from '../utils/apiError'

const { t } = useI18n()
const router = useRouter()

const loading = ref(true)
const saving = ref(false)
const verifying = ref(false)
const settings = ref<KnowledgeSettings | null>(null)
const provider = ref<ProviderName>('selfhosted')
const cloudKey = ref('')
const verifyResult = ref<{ ok: boolean; detail: string } | null>(null)

const selfhosted = computed(() => settings.value?.providers?.find(p => p.name === 'selfhosted'))
const cloud = computed(() => settings.value?.providers?.find(p => p.name === 'cloud'))
const cloudConfigured = computed(() => settings.value?.cloud_key_configured ?? false)
const serviceUrl = computed(() => settings.value?.service_url || '')
const providerProblem = computed(() => {
  const active = settings.value?.provider
  if (!active) return ''
  const option = settings.value?.providers?.find(p => p.name === active)
  if (!option || option.available) return ''
  return option.detail || ''
})
const usingDefaultProvider = computed(
  () => Boolean(settings.value?.provider) && settings.value?.provider_selected === false,
)

async function load() {
  loading.value = true
  try {
    const data = await getKnowledgeSettings()
    settings.value = data
    provider.value = (data.provider || 'selfhosted') as ProviderName
  } catch (e) {
    message.error(serverErrorDetail(e, t('errors.failed_to_load')))
  } finally {
    loading.value = false
  }
}

async function save() {
  saving.value = true
  verifyResult.value = null
  try {
    const body: { provider: ProviderName; cloud_api_key?: string } = { provider: provider.value }
    if (provider.value === 'cloud' && cloudKey.value.trim()) body.cloud_api_key = cloudKey.value.trim()
    const saved = await putKnowledgeSettings(body)
    cloudKey.value = ''
    message.success(t('knowledge.settings_saved'))
    settings.value = { ...(settings.value as KnowledgeSettings), provider: saved.provider as ProviderName, status: saved.status, cloud_key_configured: saved.cloud_key_configured }
  } catch (e) {
    message.error(serverErrorDetail(e, t('errors.save_failed')))
  } finally {
    saving.value = false
  }
}

async function verify() {
  verifying.value = true
  verifyResult.value = null
  try {
    const result = await verifyKnowledgeSettings()
    verifyResult.value = { ok: result.ok, detail: result.detail }
  } catch (e) {
    message.error(serverErrorDetail(e, t('errors.operation_failed')))
  } finally {
    verifying.value = false
  }
}

onMounted(load)
</script>

<template>
  <div class="kb-settings-page">
    <div class="page-header">
      <Button
        type="text"
        class="back-btn"
        :aria-label="t('common.back')"
        @click="router.push('/knowledge')"
      >
        <ArrowLeftOutlined />
      </Button>
      <div class="page-header-text">
        <h1 class="page-title page-title-sm">{{ t('knowledge.knowledge_settings') }}</h1>
        <p class="page-sub">{{ t('knowledge.knowledge_settings_hint') }}</p>
      </div>
    </div>

    <PageSkeleton v-if="loading" variant="detail" />

    <template v-else>
      <Alert
        v-if="settings?.error_message"
        type="error"
        show-icon
        :message="settings.error_message"
        class="page-alert"
      />

      <Alert
        v-if="providerProblem"
        type="warning"
        show-icon
        :message="providerProblem"
        class="page-alert"
      />
      <Alert
        v-else-if="usingDefaultProvider"
        type="info"
        show-icon
        :message="t('knowledge.default_provider_hint')"
        class="page-alert"
      />

      <div class="provider-grid">
        <label class="provider-card" :class="{ 'is-active': provider === 'selfhosted' }" @click="provider = 'selfhosted'">
          <Radio :checked="provider === 'selfhosted'" />
          <CloudServerOutlined class="provider-icon" />
          <div class="provider-text">
            <div class="provider-title">
              {{ t('knowledge.provider_selfhosted') }}
              <Tag v-if="selfhosted?.available" color="green">{{ t('knowledge.ready') }}</Tag>
              <Tag v-else color="default">{{ t('knowledge.not_configured') }}</Tag>
            </div>
            <p class="provider-desc">{{ t('knowledge.provider_selfhosted_desc') }}</p>
            <p v-if="serviceUrl" class="provider-detail">
              {{ t('knowledge.service_endpoint') }}：{{ serviceUrl }}
            </p>
            <p v-if="selfhosted?.detail" class="provider-detail">{{ selfhosted.detail }}</p>
          </div>
        </label>

        <label class="provider-card" :class="{ 'is-active': provider === 'cloud' }" @click="provider = 'cloud'">
          <Radio :checked="provider === 'cloud'" />
          <CloudOutlined class="provider-icon" />
          <div class="provider-text">
            <div class="provider-title">
              {{ t('knowledge.provider_cloud') }}
              <Tag v-if="cloudConfigured" color="green">{{ t('knowledge.configured') }}</Tag>
              <Tag v-else color="default">{{ t('knowledge.not_configured') }}</Tag>
            </div>
            <p class="provider-desc">{{ t('knowledge.provider_cloud_desc') }}</p>
            <p class="provider-detail">{{ t('knowledge.provider_cloud_note') }}</p>
          </div>
        </label>
      </div>

      <div v-if="provider === 'cloud'" class="key-block">
        <label class="key-label">{{ t('knowledge.cloud_api_key') }}</label>
        <Input.Password
          v-model:value="cloudKey"
          :placeholder="cloudConfigured ? t('knowledge.cloud_api_key_keep_hint') : 'px-...'"
          autocomplete="off"
        />
        <p class="key-hint">{{ t('knowledge.cloud_api_key_hint') }}</p>
      </div>

      <Alert
        v-if="verifyResult"
        class="page-alert"
        :type="verifyResult.ok ? 'success' : 'error'"
        show-icon
        :message="verifyResult.ok ? t('knowledge.connection_ok') : verifyResult.detail"
      />

      <div class="actions">
        <Button type="primary" :loading="saving" @click="save">
          {{ t('common.save') }}
        </Button>
        <Button :loading="verifying" :disabled="!settings?.provider" @click="verify">
          {{ t('knowledge.test_connection') }}
        </Button>
        <Spin v-if="loading" size="small" />
      </div>
    </template>
  </div>
</template>

<style scoped>
.kb-settings-page {
  padding: 24px;
  max-width: 860px;
  margin: 0 auto;
}
.page-sub {
  margin: 4px 0 0;
  color: var(--ant-color-text-secondary, #8c8c8c);
  font-size: var(--fs-sm);
}
.page-alert {
  margin-bottom: 16px;
}
.provider-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(280px, 1fr));
  gap: 12px;
  margin-bottom: 20px;
}
.provider-card {
  display: flex;
  align-items: flex-start;
  gap: 12px;
  padding: 16px;
  border: var(--hairline-width) solid var(--ant-color-border, #d9d9d9);
  border-radius: var(--sig-radius-card);
  cursor: pointer;
  transition: border-color var(--dur-normal), box-shadow var(--dur-normal);
}
.provider-card:hover { border-color: var(--primary); }
.provider-card.is-active {
  border-color: var(--ant-color-primary, #1677ff);
  box-shadow: 0 0 0 2px color-mix(in srgb, var(--primary) 8%, transparent);
}
.provider-icon {
  font-size: var(--fs-2xl);
  margin-top: 2px;
}
.provider-title {
  display: flex;
  align-items: center;
  gap: 8px;
  font-weight: var(--fw-semibold);
}
.provider-desc {
  margin: 6px 0 0;
  font-size: var(--fs-sm);
  color: var(--ant-color-text-secondary, #8c8c8c);
}
.provider-detail {
  margin: 6px 0 0;
  font-size: var(--fs-sm);
  color: var(--ant-color-warning, #d48806);
}
.key-block {
  margin-bottom: 20px;
}
.key-label {
  display: block;
  margin-bottom: 6px;
  font-weight: var(--fw-medium);
}
.key-hint {
  margin: 6px 0 0;
  font-size: var(--fs-sm);
  color: var(--ant-color-text-secondary, #8c8c8c);
}
.actions {
  display: flex;
  gap: 12px;
  align-items: center;
}
</style>
