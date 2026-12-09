<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { Alert, Button, Card, Input, Segmented } from 'ant-design-vue'
import { useI18n } from 'vue-i18n'
import { useAuthStore } from '../stores/auth'
import { useDeviceStore } from '../stores/device'
import { API_URL } from '../api'
import { serverErrorMessage } from '../utils/apiError'

const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const auth = useAuthStore()
const device = useDeviceStore()

const serverUrl = computed(() => API_URL || String(device.settings?.apiUrl || ''))

async function openServerSetup() {
  await device.openConnectionSetup()
}

const mode = ref<'password' | 'apikey'>('password')
const identifier = ref('')
const password = ref('')
const apiKey = ref('')
const error = ref('')
const submitting = ref(false)

const modeOptions = computed(() => [
  { label: t('auth.login_with_password'), value: 'password' },
  { label: t('auth.login_with_api_key'), value: 'apikey' },
])

const redirect = computed(() => {
  const raw = route.query.redirect
  if (typeof raw === 'string' && raw.startsWith('/') && !raw.startsWith('//')) return raw
  return '/'
})

function goNext() {
  router.replace(auth.mustChangePassword ? '/change-password' : redirect.value)
}

async function submit() {
  if (submitting.value) return
  submitting.value = true
  error.value = ''
  try {
    if (mode.value === 'apikey') {
      const key = apiKey.value.trim()
      if (!key) {
        error.value = t('auth.api_key_required')
        return
      }
      await auth.loginWithApiKey(key)
      goNext()
      return
    }
    const ident = identifier.value.trim()
    if (!ident || !password.value) {
      error.value = t('auth.login_missing_fields')
      return
    }
    await auth.login(ident, password.value)
    goNext()
  } catch (err) {
    const status = (err as { response?: { status?: number } })?.response?.status
    if (mode.value === 'apikey') {
      error.value = status === 401 ? t('auth.api_key_invalid') : serverErrorMessage(err, t('auth.login_failed'))
    } else if (status === 401) error.value = t('auth.login_invalid_credentials')
    else if (status === 429) error.value = t('auth.login_locked')
    else error.value = serverErrorMessage(err, t('auth.login_failed'))
  } finally {
    submitting.value = false
  }
}

onMounted(async () => {
  if (await auth.bootstrapSession()) goNext()
})
</script>

<template>
  <div class="login-page">
    <Card
      :bordered="false"
      class="login-card"
    >
      <div class="login-head">
        <h1 class="login-title">
          {{ t('auth.login_title') }}
        </h1>
        <p class="login-subtitle">
          {{ t('auth.login_subtitle') }}
        </p>
      </div>

      <Segmented
        v-model:value="mode"
        :options="modeOptions"
        block
        class="login-mode"
        @change="error = ''"
      />

      <form
        class="login-form"
        @submit.prevent="submit"
      >
        <template v-if="mode === 'password'">
          <label class="login-label">{{ t('auth.login_identifier') }}</label>
          <Input
            v-model:value="identifier"
            size="large"
            autocomplete="username"
            :placeholder="t('auth.login_identifier_placeholder')"
            data-test="login-identifier"
          />

          <label class="login-label">{{ t('auth.password') }}</label>
          <Input.Password
            v-model:value="password"
            size="large"
            autocomplete="current-password"
            data-test="login-password"
            @press-enter="submit"
          />
        </template>

        <template v-else>
          <label class="login-label">{{ t('auth.api_key') }}</label>
          <Input.Password
            v-model:value="apiKey"
            size="large"
            autocomplete="off"
            :placeholder="t('auth.api_key_placeholder')"
            data-test="login-api-key"
            @press-enter="submit"
          />
        </template>

        <Alert
          v-if="error"
          type="error"
          show-icon
          :message="error"
          class="login-error"
        />

        <Button
          type="primary"
          size="large"
          html-type="submit"
          block
          :loading="submitting"
          data-test="login-submit"
        >
          {{ t('auth.login') }}
        </Button>
      </form>

      <p class="login-hint">
        {{ t('auth.login_no_account_hint') }}
      </p>

      <div v-if="device.mode === 'cloud'" class="login-server">
        <span class="login-server-url">{{ t('auth.login_server', { url: serverUrl || '—' }) }}</span>
        <Button
          v-if="device.isDesktop"
          type="link"
          size="small"
          @click="openServerSetup"
        >
          {{ t('auth.login_server_settings') }}
        </Button>
      </div>
    </Card>
  </div>
</template>

<style scoped>
.login-page {
  min-height: 100vh;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 24px;
  background: var(--bg-body);
}

.login-card {
  width: 100%;
  max-width: 400px;
  border-radius: var(--radius-xl);
  box-shadow: var(--shadow-lg);
}

.login-head {
  margin-bottom: 24px;
  text-align: center;
}

.login-title {
  margin: 0 0 8px;
  font-size: var(--fs-3xl);
  color: var(--text-primary);
}

.login-subtitle {
  margin: 0;
  font-size: var(--fs-sm);
  color: var(--text-secondary);
}

.login-form {
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.login-mode {
  margin-bottom: 18px;
}

.login-label {
  font-size: var(--fs-sm);
  font-weight: var(--fw-medium);
  color: var(--text-primary);
}

.login-error {
  margin: 4px 0;
}

.login-hint {
  margin: 16px 0 0;
  text-align: center;
  font-size: var(--fs-sm);
  color: var(--text-tertiary);
}

.login-server {
  margin-top: 12px;
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 2px;
}

.login-server-url {
  font-size: var(--fs-sm);
  color: var(--text-tertiary);
  word-break: break-all;
  text-align: center;
}
</style>
