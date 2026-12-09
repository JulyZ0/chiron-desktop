<script setup lang="ts">
import { ref, onMounted } from 'vue'
import { listPublicSsoProviders, ssoLoginURL, type SsoPublicProvider } from '../api/auth'

import { useI18n } from 'vue-i18n'
const { t } = useI18n()
const props = defineProps<{ mode?: 'login' | 'bind' }>()

const providers = ref<SsoPublicProvider[]>([])
const loading = ref(false)

function brandOf(p: SsoPublicProvider) {
  const brandMap: Record<string, { color: string; label: string; badge: string }> = {
    github: { color: '#24292F', label: 'GitHub', badge: 'G' },
    wechat: { color: '#07C160', label: t('chat.wechat'), badge: t('common.subtle') },
    dingtalk: { color: '#0089FF', label: t('common.dingtalk_2'), badge: t('common.dingtalk') },
    feishu: { color: '#3370FF', label: t('common.feishu_2'), badge: t('common.feishu') },
    qq: { color: '#12B7F5', label: 'QQ', badge: 'Q' },
    google: { color: '#4285F4', label: 'Google', badge: 'G' },
    custom: { color: '#722ed1', label: 'SSO', badge: 'S' },
  }
  return brandMap[p.provider_type] || brandMap.custom
}

function displayName(p: SsoPublicProvider) {
  return p.display_name || brandOf(p).label
}

onMounted(async () => {
  loading.value = true
  try {
    providers.value = await listPublicSsoProviders()
  } catch {
    providers.value = []
  } finally {
    loading.value = false
  }
})

function startSso(p: SsoPublicProvider) {
  window.location.href = ssoLoginURL(p.id, props.mode === 'bind' ? 'bind' : undefined)
}
</script>

<template>
  <div
    v-if="providers.length"
    class="sso-group"
  >
    <div class="sso-divider">
      <span>{{ mode === 'bind' ? $t('auth.bind_third_party_account') : $t('auth.third_party_login') }}</span>
    </div>
    <div class="sso-buttons">
      <button
        v-for="p in providers"
        :key="p.id"
        type="button"
        class="sso-btn"
        :title="displayName(p)"
        @click="startSso(p)"
      >
        <span
          class="sso-badge"
          :style="{ background: brandOf(p).color }"
        >{{ brandOf(p).badge }}</span>
        <span class="sso-label">{{ displayName(p) }}</span>
      </button>
    </div>
  </div>
</template>

<style scoped>
.sso-group {
  margin-top: 4px;
}

.sso-divider {
  display: flex;
  align-items: center;
  gap: 12px;
  margin: 16px 0;
  color: var(--text-tertiary, var(--bg-overlay));
  font-size: var(--fs-sm);
}

.sso-divider::before,
.sso-divider::after {
  content: '';
  flex: 1;
  height: 1px;
  background: var(--border-card, #f0f0f0);
}

.sso-buttons {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}

.sso-btn {
  flex: 1 1 calc(50% - 8px);
  min-width: 0;
  min-height: 40px;
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 8px;
  padding: 9px 12px;
  border: var(--hairline-width) solid var(--border-card, #d9d9d9);
  border-radius: var(--radius-lg);
  background: var(--bg-card, var(--on-solid));
  color: var(--text-primary, rgba(0, 0, 0, 0.88));
  font-size: var(--fs-base);
  cursor: pointer;
  transition: border-color var(--dur-normal), box-shadow var(--dur-normal);
}

.sso-btn:hover {
  border-color: var(--primary, #1677ff);
  box-shadow: 0 1px 4px var(--shadow-brand);
}

.sso-btn:focus-visible {
  outline: 2px solid var(--primary, #1677ff);
  outline-offset: 2px;
}

@media (max-width: 576px) {
  .sso-btn { flex: 1 1 100%; }
}

.sso-badge {
  width: 20px;
  height: 20px;
  border-radius: 5px;
  color: var(--on-solid);
  font-size: var(--fs-xs);
  font-weight: var(--fw-semibold);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
}

.sso-label {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
</style>
