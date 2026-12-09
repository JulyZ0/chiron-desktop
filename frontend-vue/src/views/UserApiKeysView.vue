<script setup lang="ts">
import { copyTextOrThrow } from '../utils/clipboard'
import { ref, computed, onMounted } from 'vue'
import { Table, Button, Input, Modal, Tag, message, Popconfirm, Alert, Spin } from 'ant-design-vue'
import { KeyOutlined, PlusOutlined, CopyOutlined } from '@ant-design/icons-vue'
import dayjs from 'dayjs'
import EmptyState from '../components/common/EmptyState.vue'
import {
  listUserApiKeys,
  createUserApiKey,
  revokeUserApiKey,
  type UserAPIKey,
} from '../api/userApiKeys'
import { useI18n } from 'vue-i18n'
import { errorMessageText } from '../utils/apiError'
import { API_URL } from '../api'

const { t } = useI18n()

const usageBaseUrl = computed(() => {
  const base = String(API_URL || '').trim().replace(/\/+$/, '')
  return base || 'http://127.0.0.1:<port>'
})

const usageModelsCmd = computed(
  () => `curl -H "X-API-Key: <your key>" \\\n  ${usageBaseUrl.value}/v1/models`,
)

const usageChatCmd = computed(
  () =>
    `curl ${usageBaseUrl.value}/v1/chat/completions \\\n` +
    `  -H "Authorization: Bearer <your key>" \\\n` +
    `  -H "Content-Type: application/json" \\\n` +
    `  -d '{"model":"<model name>","messages":[{"role":"user","content":"ping"}]}'`,
)

const keys = ref<UserAPIKey[]>([])
const loading = ref(false)

const createOpen = ref(false)
const createName = ref('')
const creating = ref(false)
const createdPlain = ref('')
const copied = ref(false)

const nameValid = computed(() => createName.value.trim().length > 0)

function openCreate() {
  createName.value = ''
  createdPlain.value = ''
  copied.value = false
  createOpen.value = true
}

function closeCreate() {
  if (createdPlain.value && !copied.value) {
    Modal.confirm({
      title: t('settings.user_api_key_close_unconfirmed_title'),
      content: t('settings.user_api_key_close_unconfirmed_body'),
      okText: t('settings.user_api_key_close_anyway'),
      cancelText: t('common.cancel'),
      onOk: () => { createOpen.value = false },
    })
    return
  }
  createOpen.value = false
}

async function submitCreate() {
  if (!nameValid.value || creating.value) return
  creating.value = true
  try {
    const created = await createUserApiKey(createName.value.trim())
    createdPlain.value = created.key
    copied.value = false
    message.success(t('settings.user_api_key_created'))
    await loadKeys()
  } catch (e) {
    message.error(errorMessageText(e, t('settings.user_api_key_create_failed')))
  } finally {
    creating.value = false
  }
}

async function copyPlain() {
  try {
    await copyTextOrThrow(createdPlain.value)
    copied.value = true
    message.success(t('settings.user_api_key_copied'))
  } catch {
    message.warning(t('settings.user_api_key_copy_failed'))
  }
}


async function loadKeys() {
  loading.value = true
  try {
    keys.value = await listUserApiKeys()
  } catch (e) {
    message.error(errorMessageText(e, t('settings.user_api_key_load_failed')))
  } finally {
    loading.value = false
  }
}

async function revoke(id: string) {
  try {
    await revokeUserApiKey(id)
    message.success(t('settings.user_api_key_revoked_msg'))
    await loadKeys()
  } catch (e) {
    message.error(errorMessageText(e, t('settings.user_api_key_revoke_failed')))
  }
}

function formatTime(v?: string): string {
  return v ? dayjs(v).format('YYYY-MM-DD HH:mm') : ''
}

const columns = computed(() => [
  { title: t('settings.user_api_key_col_name'), dataIndex: 'name', key: 'name' },
  { title: t('settings.user_api_key_col_created'), dataIndex: 'created_at', key: 'created_at', width: 180 },
  { title: t('settings.user_api_key_col_last_used'), dataIndex: 'last_used_at', key: 'last_used_at', width: 180 },
  { title: t('settings.user_api_key_col_status'), dataIndex: 'revoked', key: 'revoked', width: 110 },
  { title: t('settings.user_api_key_col_action'), key: 'action', width: 110 },
])

onMounted(loadKeys)
</script>

<template>
  <div class="keys-container">
    <div class="keys-header">
      <KeyOutlined style="font-size: var(--fs-3xl); color: var(--primary)" />
      <h1>{{ $t('settings.user_api_key_title') }}</h1>
    </div>

    <Alert
      type="info"
      :message="$t('settings.user_api_key_desc')"
      show-icon
      style="margin-bottom: 16px"
    />

    <div class="usage-block">
      <div class="usage-title">
        {{ $t('settings.user_api_key_usage_title') }}
      </div>
      <p class="usage-hint">
        {{ $t('settings.user_api_key_usage_hint') }}
      </p>

      <div class="usage-subtitle">
        {{ $t('settings.user_api_key_usage_models_title') }}
      </div>
      <pre class="usage-code"><code>{{ usageModelsCmd }}</code></pre>

      <div class="usage-subtitle">
        {{ $t('settings.user_api_key_usage_chat_title') }}
      </div>
      <pre class="usage-code"><code>{{ usageChatCmd }}</code></pre>

      <p class="usage-note">
        {{ $t('settings.user_api_key_usage_note') }}
      </p>
    </div>

    <div class="keys-toolbar">
      <Button
        type="primary"
        data-test="user-key-create"
        @click="openCreate"
      >
        <template #icon>
          <PlusOutlined />
        </template>
        {{ $t('settings.user_api_key_create') }}
      </Button>
    </div>

    <div
      v-if="loading && keys.length === 0"
      class="keys-loading"
    >
      <Spin />
    </div>

    <Table
      v-else-if="keys.length > 0"
      :columns="columns"
      :data-source="keys"
      row-key="id"
      :pagination="false"
      size="middle"
    >
      <template #bodyCell="{ column, record }">
        <template v-if="column.key === 'name'">
          <code class="key-name">{{ record.name }}</code>
        </template>
        <template v-else-if="column.key === 'created_at'">
          <span class="key-time">{{ formatTime(record.created_at) || '—' }}</span>
        </template>
        <template v-else-if="column.key === 'last_used_at'">
          <span class="key-time">
            {{ formatTime(record.last_used_at) || $t('settings.user_api_key_never_used') }}
          </span>
        </template>
        <template v-else-if="column.key === 'revoked'">
          <Tag :color="record.revoked ? 'default' : 'success'">
            {{ record.revoked ? $t('settings.user_api_key_status_revoked') : $t('settings.user_api_key_status_active') }}
          </Tag>
        </template>
        <template v-else-if="column.key === 'action'">
          <Popconfirm
            v-if="!record.revoked"
            :title="$t('settings.user_api_key_revoke_confirm')"
            :ok-text="$t('common.confirm')"
            :cancel-text="$t('common.cancel')"
            @confirm="revoke(record.id)"
          >
            <Button
              type="link"
              danger
              size="small"
              :data-test="`user-key-revoke-${record.id}`"
            >
              {{ $t('settings.user_api_key_revoke') }}
            </Button>
          </Popconfirm>
          <span
            v-else
            class="key-time"
          >—</span>
        </template>
      </template>
    </Table>

    <EmptyState
      v-else
      :description="$t('settings.user_api_key_empty')"
      :hint="$t('settings.user_api_key_empty_hint')"
    />

    <Modal
      v-model:open="createOpen"
      :title="createdPlain ? $t('settings.user_api_key_created') : $t('settings.user_api_key_create')"
      :footer="null"
      :mask-closable="false"
      @cancel="closeCreate"
    >
      <template v-if="!createdPlain">
        <div class="create-field">
          <label class="create-label">{{ $t('settings.user_api_key_name') }}</label>
          <Input
            v-model:value="createName"
            :placeholder="$t('settings.user_api_key_name_placeholder')"
            :maxlength="128"
            data-test="user-key-name"
            @press-enter="submitCreate"
          />
        </div>
        <div class="create-actions">
          <Button @click="closeCreate">
            {{ $t('common.cancel') }}
          </Button>
          <Button
            type="primary"
            :loading="creating"
            :disabled="!nameValid"
            data-test="user-key-submit"
            @click="submitCreate"
          >
            {{ $t('settings.user_api_key_create') }}
          </Button>
        </div>
      </template>

      <template v-else>
        <Alert
          type="warning"
          :message="$t('settings.user_api_key_created_hint')"
          show-icon
          style="margin-bottom: 12px"
        />
        <div class="plain-key">
          <code data-test="user-key-plain">{{ createdPlain }}</code>
          <Button
            size="small"
            data-test="user-key-copy"
            @click="copyPlain"
          >
            <template #icon>
              <CopyOutlined />
            </template>
            {{ copied ? $t('settings.user_api_key_copied') : $t('settings.user_api_key_copy') }}
          </Button>
        </div>
        <div class="create-actions">
          <Button
            type="primary"
            data-test="user-key-done"
            @click="closeCreate"
          >
            {{ $t('settings.user_api_key_done') }}
          </Button>
        </div>
      </template>
    </Modal>
  </div>
</template>

<style scoped>
.keys-container {
  padding: 24px;
  max-width: 1080px;
  margin: 0 auto;
}

.keys-header {
  display: flex;
  align-items: center;
  gap: 12px;
  margin-bottom: 20px;
}

.keys-header h1 {
  margin: 0;
  font-size: var(--fs-3xl);
  font-weight: var(--fw-semibold);
  color: var(--text-primary);
}

.keys-toolbar {
  display: flex;
  justify-content: flex-end;
  margin-bottom: 12px;
}

.usage-block {
  margin-bottom: 16px;
  padding: 12px 14px;
  border: var(--hairline-width) solid var(--border-default);
  border-radius: var(--radius-md);
  background: var(--bg-secondary);
}

.usage-title {
  font-size: var(--fs-sm);
  font-weight: var(--fw-medium);
  color: var(--text-primary);
  margin-bottom: 6px;
}

.usage-hint,
.usage-note {
  margin: 0 0 8px;
  font-size: var(--fs-sm);
  color: var(--text-secondary);
  line-height: 1.6;
}

.usage-subtitle {
  margin: 10px 0 6px;
  font-size: var(--fs-sm);
  font-weight: var(--fw-medium);
  color: var(--text-primary);
}

.usage-note {
  margin: 8px 0 0;
  color: var(--text-tertiary);
}

.usage-code {
  margin: 0;
  padding: 8px 10px;
  overflow-x: auto;
  border-radius: var(--radius-sm);
  background: var(--bg-base);
  color: var(--text-primary);
  font-family: var(--font-mono);
  font-size: var(--fs-sm);
  line-height: 1.5;
}

.usage-code code {
  font-family: inherit;
  white-space: pre;
}

.keys-loading {
  display: flex;
  justify-content: center;
  padding: 48px 0;
}

.key-name {
  font-family: var(--font-mono, monospace);
  font-size: var(--fs-sm);
}

.key-time {
  font-size: var(--fs-sm);
  color: var(--text-secondary);
  font-variant-numeric: tabular-nums;
}

.create-field {
  margin-bottom: 16px;
}

.create-label {
  display: block;
  margin-bottom: 6px;
  font-size: var(--fs-sm);
  color: var(--text-secondary);
}

.create-actions {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
  margin-top: 16px;
}

.plain-key {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 10px 12px;
  border-radius: 6px;
  background: var(--bg-secondary, rgba(0, 0, 0, 0.04));
  word-break: break-all;
}

.plain-key code {
  flex: 1;
  font-family: var(--font-mono, monospace);
  font-size: var(--fs-sm);
}

@media (max-width: 640px) {
  .keys-container { padding: 16px 12px; }
  .keys-header h1 { font-size: var(--fs-2xl); }
  .plain-key { flex-direction: column; align-items: flex-start; }
}
</style>
