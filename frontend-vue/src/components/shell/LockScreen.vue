<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useAuthStore } from '../../stores/auth'
import { useDeviceStore } from '../../stores/device'

const { t } = useI18n()
const auth = useAuthStore()
const device = useDeviceStore()

const password = ref('')
const secondFactor = ref('')
const submitting = ref(false)
const errorText = ref('')
const needSecondFactor = ref(false)
const inputRef = ref<HTMLInputElement | null>(null)
const secondInputRef = ref<HTMLInputElement | null>(null)
let unsubscribeAutoLock: () => void = () => {}

const account = computed(() => device.osAccount || '')
const canSubmit = computed(() => {
  if (submitting.value) return false
  if (password.value.length === 0) return false
  if (needSecondFactor.value && secondFactor.value.trim().length === 0) return false
  return true
})

function describeFailure(reason: string | undefined, detail: string | undefined): string {
  switch (reason) {
    case 'bad-credential':
      return t('auth.lock_bad_credential')
    case 'account-issue':
      return t('auth.lock_account_issue', { detail: detail || '' })
    case 'verification-unavailable':
      return t('auth.lock_unavailable', { detail: detail || '' })
    case 'unsupported':
      return t('auth.lock_unsupported')
    case 'needs-second-factor':
      return t('auth.lock_second_factor_required')
    case 'replayed':
      return t('auth.lock_second_factor_replayed')
    case 'bad-second-factor':
    case 'mismatch':
    case 'invalid-token':
      return t('auth.lock_second_factor_bad')
    default:
      return detail || t('auth.lock_bad_credential')
  }
}

async function submit() {
  if (!canSubmit.value) return
  submitting.value = true
  errorText.value = ''
  try {
    const result = await auth.unlock(password.value, secondFactor.value.trim())
    if (result.ok) {
      password.value = ''
      secondFactor.value = ''
      needSecondFactor.value = false
      return
    }
    if (result.reason === 'needs-second-factor') {
      needSecondFactor.value = true
      secondFactor.value = ''
      await nextTick()
      secondInputRef.value?.focus()
      return
    }
    errorText.value = describeFailure(result.reason, result.message)
    if (needSecondFactor.value) {
      secondFactor.value = ''
      await nextTick()
      secondInputRef.value?.focus()
      return
    }
    password.value = ''
    await nextTick()
    inputRef.value?.focus()
  } finally {
    submitting.value = false
  }
}

function swallowKeys(event: KeyboardEvent) {
  if (!auth.locked) return
  const target = event.target as Node | null
  for (const el of [inputRef.value, secondInputRef.value]) {
    if (el && target && el.contains(target)) return
  }
  event.stopPropagation()
  event.preventDefault()
}

onMounted(() => {
  window.addEventListener('keydown', swallowKeys, true)
  void device.ensureReady()
  void nextTick(() => inputRef.value?.focus())
  unsubscribeAutoLock = device.subscribeAutoLock(() => auth.lock())
})

onUnmounted(() => {
  window.removeEventListener('keydown', swallowKeys, true)
  unsubscribeAutoLock()
})

watch(
  () => auth.locked,
  (locked) => {
    if (!locked) {
      password.value = ''
      errorText.value = ''
      return
    }
    void nextTick(() => inputRef.value?.focus())
  },
)
</script>

<template>
  <Teleport to="body">
    <div
      v-if="auth.locked"
      class="lock-overlay"
      role="dialog"
      aria-modal="true"
      :aria-label="t('auth.lock_title')"
      data-test="lock-overlay"
    >
      <form
        class="lock-card"
        @submit.prevent="submit"
      >
        <h2 class="lock-title">
          {{ t('auth.lock_title') }}
        </h2>
        <p class="lock-hint">
          {{ t('auth.lock_hint') }}
        </p>
        <p
          v-if="account"
          class="lock-account"
          data-test="lock-account"
        >
          {{ t('auth.lock_account', { account }) }}
        </p>

        <label
          class="lock-field"
          for="lock-password"
        >
          <span class="lock-label">{{ t('auth.password') }}</span>
          <input
            id="lock-password"
            ref="inputRef"
            v-model="password"
            class="lock-input"
            type="password"
            autocomplete="current-password"
            :disabled="submitting"
            data-test="lock-input"
          >
        </label>

        <template v-if="needSecondFactor">
          <p class="lock-hint lock-hint--second">
            {{ t('auth.lock_second_factor_hint') }}
          </p>
          <label
            class="lock-field"
            for="lock-second-factor"
          >
            <span class="lock-label">{{ t('auth.lock_second_factor_label') }}</span>
            <input
              id="lock-second-factor"
              ref="secondInputRef"
              v-model="secondFactor"
              class="lock-input"
              type="text"
              inputmode="numeric"
              autocomplete="one-time-code"
              spellcheck="false"
              :disabled="submitting"
              data-test="lock-second-factor"
            >
          </label>
        </template>

        <p
          v-if="errorText"
          class="lock-error"
          role="alert"
          data-test="lock-error"
        >
          {{ errorText }}
        </p>

        <button
          type="submit"
          class="lock-submit"
          :disabled="!canSubmit"
          :aria-busy="submitting"
          data-test="lock-submit"
        >
          {{ submitting ? t('auth.lock_unlocking') : t('auth.lock_unlock') }}
        </button>
      </form>
    </div>
  </Teleport>
</template>

<style scoped>
.lock-overlay {
  position: fixed;
  inset: 0;
  z-index: var(--z-takeover);
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 24px;
  background: var(--bg-page);
  cursor: not-allowed;
}

.lock-card {
  width: 100%;
  max-width: 380px;
  padding: 28px 24px 24px;
  border: var(--hairline-width) solid var(--border-default);
  border-radius: var(--radius-lg);
  background: var(--bg-card);
  box-shadow: var(--takeover-card-shadow);
  cursor: default;
}

.lock-title {
  margin: 0 0 8px;
  font-size: var(--fs-xl);
  font-weight: var(--fw-semibold);
  color: var(--text-primary);
}

.lock-hint {
  margin: 0 0 6px;
  font-size: var(--fs-sm);
  line-height: 1.6;
  color: var(--text-secondary);
}

.lock-hint--second {
  margin-block-start: 14px;
  color: var(--text-tertiary);
}

.lock-account {
  margin: 0 0 18px;
  font-family: var(--font-mono);
  font-size: var(--fs-sm);
  color: var(--text-tertiary);
}

.lock-field {
  display: block;
  margin-bottom: 14px;
}

.lock-label {
  display: block;
  margin-bottom: 6px;
  font-size: var(--fs-sm);
  color: var(--text-secondary);
}

.lock-input {
  width: 100%;
  padding: 8px 10px;
  border: var(--hairline-width) solid var(--border-default);
  border-radius: var(--radius-sm);
  background: var(--bg-base);
  color: var(--text-primary);
  font-family: inherit;
  font-size: var(--fs-sm);
}

.lock-input:focus-visible {
  outline: 2px solid var(--border-focus);
  outline-offset: 1px;
}

.lock-input:disabled {
  opacity: 0.6;
}

.lock-error {
  margin: 0 0 12px;
  font-size: var(--fs-sm);
  line-height: 1.5;
  color: var(--warning);
}

.lock-submit {
  width: 100%;
  padding: 9px 16px;
  border: none;
  border-radius: var(--radius-sm);
  background: var(--primary);
  color: var(--on-solid);
  font-size: var(--fs-sm);
  cursor: pointer;
  transition: opacity var(--dur-fast);
}

.lock-submit:hover:not(:disabled) {
  opacity: 0.9;
}

.lock-submit:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

.lock-submit:focus-visible {
  outline: 2px solid var(--border-focus);
  outline-offset: 2px;
}
</style>
