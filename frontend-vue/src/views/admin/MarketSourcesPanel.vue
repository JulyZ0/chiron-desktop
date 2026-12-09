<script setup lang="ts">
import { computed, inject, onBeforeUnmount, onMounted, ref } from 'vue'
import { Alert, Button, Input, Modal, Spin, Switch, Tag, message } from 'ant-design-vue'
import { DeleteOutlined } from '@ant-design/icons-vue'
import { onBeforeRouteLeave, routerKey } from 'vue-router'
import { useI18n } from 'vue-i18n'
import AdminPage from '@/components/admin/AdminPage.vue'
import {
  emptyMarketSettings,
  getMarketSettings,
  saveMarketSettings,
  type MarketSettingsConfig,
} from '../../api/admin'

const { t } = useI18n()

const loading = ref(false)
const saving = ref(false)
const loadError = ref('')

const saved = ref<MarketSettingsConfig>(emptyMarketSettings())
const draft = ref<MarketSettingsConfig>(emptyMarketSettings())

const newSource = ref('')

function saveErrorText(err: unknown): string {
  return err instanceof Error && err.message ? err.message : t('errors.unknown_error')
}

function isHttps(url: string): boolean {
  return /^https:\/\/[^\s/]+/i.test(url.trim())
}

const atLimit = computed(() => draft.value.catalog_sources.length >= draft.value.max_sources)

const invalidCount = computed(
  () => draft.value.catalog_sources.filter(u => !isHttps(u)).length,
)

const newSourceError = computed(() => {
  const value = newSource.value.trim()
  if (!value) return ''
  if (!isHttps(value)) return t('admin.market.source_https_required')
  if (draft.value.catalog_sources.includes(value)) return t('admin.market.source_duplicate')
  return ''
})

const fieldsDisabled = computed(() => !draft.value.remote_enabled)

const canAdd = computed(() => !fieldsDisabled.value && !atLimit.value && !newSourceError.value)

function fingerprint(c: MarketSettingsConfig): string {
  return JSON.stringify({
    remote_enabled: c.remote_enabled,
    catalog_sources: c.catalog_sources,
    allow_user_sources: c.allow_user_sources,
    allow_remote_mcp: c.allow_remote_mcp,
  })
}
const dirty = computed(() => fingerprint(draft.value) !== fingerprint(saved.value))

const canSave = computed(
  () => dirty.value && invalidCount.value === 0 && !saving.value && !loading.value,
)

function addSource() {
  if (!canAdd.value) return
  const value = newSource.value.trim()
  if (!value || draft.value.catalog_sources.includes(value)) return
  draft.value.catalog_sources = [...draft.value.catalog_sources, value]
  newSource.value = ''
}

function removeSource(index: number) {
  if (fieldsDisabled.value) return
  draft.value.catalog_sources = draft.value.catalog_sources.filter((_, i) => i !== index)
}

function resetDraft() {
  draft.value = {
    ...saved.value,
    catalog_sources: [...saved.value.catalog_sources],
  }
  newSource.value = ''
}

async function load() {
  loading.value = true
  loadError.value = ''
  try {
    const config = await getMarketSettings()
    saved.value = config
    draft.value = { ...config, catalog_sources: [...config.catalog_sources] }
  } catch (err) {
    loadError.value = saveErrorText(err)
  } finally {
    loading.value = false
  }
}

async function save() {
  if (!canSave.value) return
  saving.value = true
  try {
    await saveMarketSettings(draft.value)
    saved.value = { ...draft.value, catalog_sources: [...draft.value.catalog_sources] }
    message.success(t('admin.market.saved'))
  } catch (err) {
    message.error(t('errors.save_failed_error', { error: saveErrorText(err) }))
  } finally {
    saving.value = false
  }
}


function onBeforeUnload(e: BeforeUnloadEvent) {
  if (!dirty.value) return
  e.preventDefault()
  e.returnValue = ''
}

const router = inject(routerKey, null)
if (router) {
  onBeforeRouteLeave(() => {
    if (!dirty.value) return true
    return new Promise<boolean>((resolve) => {
      Modal.confirm({
        title: t('admin.market.unsaved_leave_title'),
        content: t('admin.market.unsaved_leave_body'),
        okText: t('admin.market.leave_confirm'),
        cancelText: t('common.cancel'),
        onOk: () => resolve(true),
        onCancel: () => resolve(false),
      })
    })
  })
}

onMounted(() => {
  window.addEventListener('beforeunload', onBeforeUnload)
  void load()
})

onBeforeUnmount(() => {
  window.removeEventListener('beforeunload', onBeforeUnload)
})
</script>

<template>
  <AdminPage
    :title="$t('admin.market.page_title')"
    :description="$t('admin.market.page_desc')"
  >
    <Spin :spinning="loading">
      <Alert
        v-if="loadError"
        type="warning"
        show-icon
        class="mp-alert"
        data-test="market-load-failed"
        :message="t('admin.market.load_failed')"
        :description="loadError"
      >
        <template #action>
          <Button
            size="small"
            :loading="loading"
            @click="load"
          >
            {{ $t('common.retry') }}
          </Button>
        </template>
      </Alert>

      <section class="mp-section">
        <div class="mp-master">
          <div class="mp-master-text">
            <div class="mp-master-label">
              {{ $t('admin.market.remote_enabled') }}
            </div>
            <p class="mp-master-hint">
              {{ $t('admin.market.remote_enabled_hint') }}
            </p>
          </div>
          <div class="mp-master-ctrl">
            <Tag
              v-if="dirty"
              color="orange"
              class="mp-unsaved"
            >
              {{ $t('common.unsaved') }}
            </Tag>
            <Switch
              v-model:checked="draft.remote_enabled"
              data-test="market-master"
              :aria-label="t('admin.market.remote_enabled')"
            />
          </div>
        </div>
        <Alert
          v-if="!draft.remote_enabled"
          type="info"
          show-icon
          class="mp-alert"
          :message="$t('admin.market.disabled_note')"
        />
      </section>

      <section
        class="mp-section"
        data-test="market-sources-section"
        :class="{ 'mp-section--disabled': fieldsDisabled }"
        :data-disabled="String(fieldsDisabled)"
      >
        <div class="mp-section-head">
          <h3 class="mp-section-title">
            {{ $t('admin.market.sources_list') }}
          </h3>
          <span
            class="mp-count"
            data-test="market-count"
          >
            {{ $t('admin.market.source_count', { n: draft.catalog_sources.length, max: draft.max_sources }) }}
          </span>
        </div>

        <ul class="mp-list">
          <li
            v-for="(url, index) in draft.catalog_sources"
            :key="`${index}-${url}`"
            class="mp-row"
            :class="{ 'mp-row--invalid': !isHttps(url) }"
          >
            <span class="mp-row-url">{{ url }}</span>
            <span
              v-if="!isHttps(url)"
              class="mp-error"
              data-test="market-row-error"
            >
              {{ $t('admin.market.source_https_required') }}
            </span>
            <Button
              class="mp-row-remove"
              size="small"
              type="text"
              danger
              data-test="market-remove"
              :disabled="fieldsDisabled"
              :aria-label="t('admin.market.source_remove')"
              :title="t('admin.market.source_remove')"
              @click="removeSource(index)"
            >
              <template #icon>
                <DeleteOutlined />
              </template>
            </Button>
          </li>
        </ul>
        <p
          v-if="!draft.catalog_sources.length"
          class="mp-empty"
          data-test="market-empty"
        >
          {{ $t('admin.market.sources_empty') }}
        </p>

        <div class="mp-add">
          <Input
            v-model:value="newSource"
            class="mp-add-input"
            data-test="market-add-input"
            :disabled="fieldsDisabled || atLimit"
            :status="newSourceError ? 'error' : undefined"
            :placeholder="t('admin.market.source_placeholder')"
            :aria-label="t('admin.market.source_placeholder')"
            @press-enter="addSource"
          />
          <Button
            type="primary"
            data-test="market-add-btn"
            :disabled="!canAdd"
            @click="addSource"
          >
            {{ $t('admin.market.source_add') }}
          </Button>
        </div>
        <p
          v-if="newSourceError"
          class="mp-error"
          data-test="market-add-error"
        >
          {{ newSourceError }}
        </p>
        <p
          v-else-if="atLimit"
          class="mp-hint"
          data-test="market-limit"
        >
          {{ $t('admin.market.sources_limit_reached', { max: draft.max_sources }) }}
        </p>
      </section>

      <section class="mp-section">
        <div class="mp-switch-row">
          <div class="mp-switch-text">
            <div class="mp-switch-label">
              {{ $t('admin.market.allow_user_sources') }}
            </div>
            <p class="mp-switch-hint">
              {{ $t('admin.market.allow_user_sources_hint') }}
            </p>
          </div>
          <Switch
            v-model:checked="draft.allow_user_sources"
            data-test="market-allow-user"
            :disabled="fieldsDisabled"
            :aria-label="t('admin.market.allow_user_sources')"
          />
        </div>
        <div class="mp-switch-row">
          <div class="mp-switch-text">
            <div class="mp-switch-label">
              {{ $t('admin.market.allow_remote_mcp') }}
            </div>
            <p class="mp-switch-hint">
              {{ $t('admin.market.allow_remote_mcp_hint') }}
            </p>
          </div>
          <Switch
            v-model:checked="draft.allow_remote_mcp"
            data-test="market-allow-mcp"
            :disabled="fieldsDisabled"
            :aria-label="t('admin.market.allow_remote_mcp')"
          />
        </div>
      </section>

      <div class="mp-actions">
        <Button
          type="primary"
          data-test="market-save"
          :loading="saving"
          :disabled="!canSave"
          @click="save"
        >
          {{ $t('common.save') }}
        </Button>
        <Button
          data-test="market-reset"
          :disabled="!dirty || saving"
          @click="resetDraft"
        >
          {{ $t('admin.market.reset') }}
        </Button>
        <span
          v-if="invalidCount"
          class="mp-error"
          data-test="market-invalid-count"
        >
          {{ $t('admin.market.source_invalid_count', { n: invalidCount }) }}
        </span>
      </div>
    </Spin>
  </AdminPage>
</template>

<style scoped>
.mp-alert { margin-bottom: 12px; }

.mp-section {
  padding: 12px 14px;
  border: var(--hairline-width) solid var(--border);
  border-radius: var(--radius-lg);
  background: var(--bg-card);
  margin-bottom: 12px;
  transition: opacity var(--dur-fast) ease;
}
.mp-section--disabled { opacity: 0.7; }

.mp-master { display: flex; align-items: flex-start; justify-content: space-between; gap: 12px; }
.mp-master-text { min-width: 0; }
.mp-master-label { font-weight: var(--fw-semibold); color: var(--text-primary); }
.mp-master-hint { margin: 4px 0 0; font-size: var(--fs-sm); line-height: 1.6; color: var(--text-secondary); }
.mp-master-ctrl { display: flex; align-items: center; gap: 8px; flex-shrink: 0; }
.mp-unsaved { margin: 0; }

.mp-section-head { display: flex; align-items: center; justify-content: space-between; gap: 10px; margin-bottom: 8px; }
.mp-section-title { margin: 0; font-size: var(--fs-sm); font-weight: var(--fw-semibold); color: var(--text-primary); }
.mp-count { font-size: var(--fs-sm); color: var(--text-secondary); font-variant-numeric: tabular-nums; }

.mp-list { list-style: none; margin: 0 0 8px; padding: 0; display: flex; flex-direction: column; gap: 6px; }
.mp-row {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 6px 8px;
  border: var(--hairline-width) solid var(--border);
  border-radius: var(--radius-md);
  background: var(--bg-page);
}
.mp-row--invalid { border-color: var(--error); }
.mp-row-url {
  flex: 1 1 auto;
  min-width: 0;
  font-size: var(--fs-sm);
  word-break: break-all;
  color: var(--text-primary);
  text-align: start;
}
.mp-row-remove { flex: 0 0 auto; }

.mp-empty { margin: 0 0 8px; font-size: var(--fs-sm); color: var(--text-tertiary); }

.mp-add { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
.mp-add-input { flex: 1 1 240px; min-width: 0; }

.mp-error { margin: 6px 0 0; font-size: var(--fs-sm); color: var(--error); line-height: 1.5; }
.mp-hint { margin: 6px 0 0; font-size: var(--fs-sm); color: var(--text-secondary); line-height: 1.5; }

.mp-switch-row {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  padding-block: 8px;
  border-block-start: var(--hairline-width) solid var(--border);
}
.mp-switch-row:first-child { padding-block-start: 0; border-block-start: none; }
.mp-switch-text { min-width: 0; }
.mp-switch-label { font-weight: var(--fw-medium); color: var(--text-primary); }
.mp-switch-hint { margin: 4px 0 0; font-size: var(--fs-sm); line-height: 1.6; color: var(--text-secondary); }

.mp-actions { display: flex; align-items: center; gap: 10px; flex-wrap: wrap; }

@media (prefers-reduced-motion: reduce) {
  .mp-section { transition: none; }
}
</style>
