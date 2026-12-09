<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { Alert, Button, Card, Input, Radio, Spin, Tag, message } from 'ant-design-vue'
import { ReloadOutlined, ThunderboltOutlined } from '@ant-design/icons-vue'
import { useI18n } from 'vue-i18n'
import {
  getKnowledgeInfo,
  saveKnowledgeInfo,
  testKnowledgeService,
  type AdminKnowledgeInfo,
} from '@/api/admin'
import AdminPage from '@/components/admin/AdminPage.vue'
import { serverErrorMessage } from '../../utils/apiError'

const { t } = useI18n()

type Mode = 'local' | 'remote'

const loading = ref(false)
const saving = ref(false)
const testing = ref(false)
const info = ref<AdminKnowledgeInfo | null>(null)

const draft = ref<{ mode: Mode; service_url: string }>({ mode: 'local', service_url: '' })

const testResult = ref<{ ok: boolean; detail: string; engine_available: boolean } | null>(null)

const savedMode = computed<Mode>(() =>
  info.value?.saved?.mode === 'remote' ? 'remote' : 'local',
)
const savedURL = computed(() => String(info.value?.saved?.service_url || ''))

const runtime = computed(() => info.value?.runtime ?? null)

const dirty = computed(() => {
  if (!info.value) return false
  const urlChanged = draft.value.mode === 'remote'
    && draft.value.service_url.trim() !== savedURL.value
  return draft.value.mode !== savedMode.value || urlChanged
})

const diverged = computed(() => info.value?.pending_restart === true)

function adopt(next: AdminKnowledgeInfo) {
  info.value = next
  const mode: Mode = next.saved?.mode === 'remote' ? 'remote' : 'local'
  draft.value = { mode, service_url: String(next.saved?.service_url || '') }
  testResult.value = null
}

async function load() {
  loading.value = true
  try {
    adopt(await getKnowledgeInfo())
  } catch (err) {
    message.error(serverErrorMessage(err, t('admin.knowledge.load_failed')))
  } finally {
    loading.value = false
  }
}

async function save() {
  saving.value = true
  try {
    const payload: { mode?: Mode; service_url?: string } = {}
    if (draft.value.mode !== savedMode.value) payload.mode = draft.value.mode
    if (draft.value.mode === 'remote' && draft.value.service_url.trim() !== savedURL.value) {
      payload.service_url = draft.value.service_url.trim()
    }
    if (Object.keys(payload).length === 0) return

    const next = await saveKnowledgeInfo(payload)
    adopt(next)
    if (next.pending_restart) message.warning(t('admin.knowledge.saved_pending'))
    else message.success(t('admin.knowledge.saved'))
  } catch (err) {
    message.error(serverErrorMessage(err, t('admin.knowledge.save_failed')))
  } finally {
    saving.value = false
  }
}

async function test() {
  testing.value = true
  try {
    const target = draft.value.mode === 'remote' ? draft.value.service_url.trim() : ''
    const res = await testKnowledgeService(target)
    testResult.value = {
      ok: res.ok,
      detail: res.detail || '',
      engine_available: res.engine_available,
    }
    if (res.ok) message.success(t('admin.knowledge.test_ok'))
    else if (!res.engine_available) message.error(t('admin.knowledge.engine_unavailable'))
    else message.warning(t('admin.knowledge.test_failed'))
  } catch (err) {
    message.error(serverErrorMessage(err, t('admin.knowledge.test_failed')))
  } finally {
    testing.value = false
  }
}

onMounted(load)
</script>

<template>
  <AdminPage
    :title="$t('admin.knowledge.page_title')"
    :description="$t('admin.knowledge.page_desc')"
  >
    <template #actions>
      <div class="header-actions">
        <Button
          :loading="loading"
          @click="load"
        >
          <template #icon>
            <ReloadOutlined />
          </template>
          {{ $t('admin.knowledge.refresh') }}
        </Button>
        <Button
          data-test="knowledge-test"
          :loading="testing"
          @click="test"
        >
          <template #icon>
            <ThunderboltOutlined />
          </template>
          {{ $t('admin.knowledge.test_connection') }}
        </Button>
        <Button
          type="primary"
          data-test="knowledge-save"
          :loading="saving"
          :disabled="!dirty"
          @click="save"
        >
          {{ $t('common.save') }}
        </Button>
      </div>
    </template>

    <Spin :spinning="loading">
      <Alert
        v-if="diverged"
        class="knowledge-alert"
        data-test="knowledge-diverged"
        type="warning"
        show-icon
        :message="$t('admin.knowledge.diverged')"
      />

      <Alert
        v-if="info && !info.engine_available"
        class="knowledge-alert"
        data-test="knowledge-engine-unavailable"
        type="info"
        show-icon
        :message="$t('admin.knowledge.engine_unavailable_hint')"
      />

      <Alert
        v-if="testResult"
        class="knowledge-alert"
        data-test="knowledge-test-result"
        :type="testResult.ok ? 'success' : 'error'"
        show-icon
        :message="testResult.ok
          ? $t('admin.knowledge.probe_ok')
          : $t('admin.knowledge.probe_failed')"
        :description="testResult.detail || undefined"
      />

      <Card
        :bordered="false"
        class="knowledge-card"
      >
        <section class="knowledge-section">
          <h3 class="section-title">
            {{ $t('admin.knowledge.mode_title') }}
          </h3>

          <Radio.Group
            v-model:value="draft.mode"
            class="mode-group"
          >
            <Radio
              value="local"
              class="mode-option"
              :class="{ 'mode-option--active': draft.mode === 'local' }"
              data-test="mode-local"
            >
              <span class="mode-text">
                <span class="mode-label">{{ $t('admin.knowledge.mode_local') }}</span>
                <span class="mode-desc">{{ $t('admin.knowledge.mode_local_desc') }}</span>
              </span>
            </Radio>
            <Radio
              value="remote"
              class="mode-option"
              :class="{ 'mode-option--active': draft.mode === 'remote' }"
              data-test="mode-remote"
            >
              <span class="mode-text">
                <span class="mode-label">{{ $t('admin.knowledge.mode_remote') }}</span>
                <span class="mode-desc">{{ $t('admin.knowledge.mode_remote_desc') }}</span>
              </span>
            </Radio>
          </Radio.Group>

          <div class="field">
            <label class="field-label">{{ $t('admin.knowledge.service_url') }}</label>
            <Input
              v-model:value="draft.service_url"
              data-test="knowledge-service-url"
              class="field-input"
              :disabled="draft.mode === 'local'"
              placeholder="http://127.0.0.1:8100"
            />
            <p class="field-hint">
              {{ draft.mode === 'local'
                ? $t('admin.knowledge.service_url_local_hint')
                : $t('admin.knowledge.service_url_hint') }}
            </p>
          </div>
        </section>

        <section class="knowledge-section">
          <h3 class="section-title">
            {{ $t('admin.knowledge.runtime_title') }}
          </h3>

          <template v-if="runtime">
            <div class="field">
              <label class="field-label">{{ $t('admin.knowledge.runtime_mode') }}</label>
              <Tag data-test="runtime-mode">
                {{ runtime.mode === 'remote'
                  ? $t('admin.knowledge.mode_remote')
                  : $t('admin.knowledge.mode_local') }}
              </Tag>
            </div>
            <div class="field">
              <label class="field-label">{{ $t('admin.knowledge.runtime_url') }}</label>
              <code
                class="mono"
                data-test="runtime-url"
              >{{ runtime.service_url || '—' }}</code>
            </div>
            <div class="field">
              <label class="field-label">{{ $t('admin.knowledge.bootstrap_url') }}</label>
              <code class="mono">{{ runtime.bootstrap_url || '—' }}</code>
              <p class="field-hint">
                {{ $t('admin.knowledge.bootstrap_url_hint') }}
              </p>
            </div>
          </template>
          <p
            v-else
            class="field-hint"
          >
            {{ $t('admin.knowledge.runtime_unavailable') }}
          </p>
        </section>

        <section class="knowledge-section">
          <h3 class="section-title">
            {{ $t('admin.knowledge.saved_title') }}
          </h3>
          <div class="field">
            <label class="field-label">{{ $t('admin.knowledge.saved_mode') }}</label>
            <Tag>
              {{ savedMode === 'remote'
                ? $t('admin.knowledge.mode_remote')
                : $t('admin.knowledge.mode_local') }}
            </Tag>
          </div>
          <div
            v-if="savedMode === 'remote'"
            class="field"
          >
            <label class="field-label">{{ $t('admin.knowledge.saved_url') }}</label>
            <code class="mono">{{ savedURL || '—' }}</code>
          </div>
        </section>
      </Card>
    </Spin>
  </AdminPage>
</template>

<style scoped>
.knowledge-config-view { width: 100%; }
.header-actions { display: flex; gap: 8px; }
.knowledge-alert { margin-bottom: 12px; }
.knowledge-card { border-radius: var(--radius-lg); }
.knowledge-section + .knowledge-section {
  margin-top: 24px;
  padding-top: 20px;
  border-top: var(--hairline-width) solid var(--border-card);
}
.section-title {
  margin: 0 0 12px;
  font-size: var(--fs-md);
  font-weight: var(--fw-semibold);
  color: var(--text-primary);
}
.mode-group { display: flex; flex-direction: column; gap: 10px; margin-bottom: 16px; }
.mode-option {
  display: flex;
  align-items: flex-start;
  gap: 10px;
  padding: 12px 14px;
  border: var(--hairline-width) solid var(--border-card);
  border-radius: var(--radius-md);
  cursor: pointer;
}
.mode-option--active { border-color: var(--primary); }
.mode-text { display: flex; flex-direction: column; gap: 2px; }
.mode-label { color: var(--text-primary); font-weight: var(--fw-medium, 500); }
.mode-desc { color: var(--text-secondary); font-size: var(--fs-sm); }
.field { margin-bottom: 16px; }
.field:last-child { margin-bottom: 0; }
.field-label {
  display: block;
  margin-bottom: 6px;
  color: var(--text-secondary);
  font-size: var(--fs-sm);
}
.field-input { max-width: 420px; }
.field-hint { margin: 6px 0 0; color: var(--text-tertiary); font-size: var(--fs-xs); }
.mono { font-family: var(--font-mono, monospace); color: var(--text-primary); }
</style>
