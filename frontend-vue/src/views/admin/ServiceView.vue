<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { Alert, Button, Card, Empty, Input, Radio, Spin, Switch, Tag, message } from 'ant-design-vue'
import { CopyOutlined, ReloadOutlined } from '@ant-design/icons-vue'
import { useI18n } from 'vue-i18n'
import { getServiceInfo, saveServiceInfo, type AdminServiceInfo } from '@/api/admin'
import { serverErrorMessage } from '../../utils/apiError'
import { copyTextOrThrow } from '../../utils/clipboard'
import AdminPage from '@/components/admin/AdminPage.vue'

const { t } = useI18n()

const loading = ref(false)
const saving = ref(false)
const info = ref<AdminServiceInfo | null>(null)

const draft = ref({ bind_host: '', public_base_url: '', service_mode: false })

const BIND_ALL = '0.0.0.0'
const BIND_LOOPBACK = '127.0.0.1'

const scope = computed<'loopback' | 'lan' | null>(() => {
  const h = draft.value.bind_host.trim()
  if (h === BIND_LOOPBACK) return 'loopback'
  if (h === '' || h === BIND_ALL) return 'lan'
  return null
})

const dirty = computed(() => {
  if (!info.value) return false
  return draft.value.bind_host.trim() !== info.value.saved_bind_host
    || draft.value.public_base_url.trim() !== info.value.saved_public_base_url
    || draft.value.service_mode !== info.value.service_mode
})

const needsRestart = computed(() => info.value?.restart_required === true)

const publicUrlIsInsecure = computed(() => {
  const raw = draft.value.public_base_url.trim().toLowerCase()
  if (!raw.startsWith('http://')) return false
  return !/^http:\/\/(localhost|127\.|\[?::1\]?)(:\d+)?(\/|$)/.test(raw)
})

function pickScope(next: 'loopback' | 'lan') {
  draft.value.bind_host = next === 'loopback' ? BIND_LOOPBACK : BIND_ALL
}

function adopt(next: AdminServiceInfo) {
  next.service_mode = next.service_mode === true
  info.value = next
  draft.value = {
    bind_host: next.saved_bind_host,
    public_base_url: next.saved_public_base_url,
    service_mode: next.service_mode,
  }
}

async function load() {
  loading.value = true
  try {
    adopt(await getServiceInfo())
  } catch (err) {
    message.error(serverErrorMessage(err, t('admin.service.load_failed')))
  } finally {
    loading.value = false
  }
}

async function save() {
  saving.value = true
  try {
    const payload: { bind_host?: string; public_base_url?: string; service_mode?: boolean } = {}
    if (!info.value || draft.value.bind_host.trim() !== info.value.saved_bind_host) {
      payload.bind_host = draft.value.bind_host.trim()
    }
    if (!info.value || draft.value.public_base_url.trim() !== info.value.saved_public_base_url) {
      payload.public_base_url = draft.value.public_base_url.trim()
    }
    if (!info.value || draft.value.service_mode !== info.value.service_mode) {
      payload.service_mode = draft.value.service_mode
    }
    if (Object.keys(payload).length === 0) return
    const next = await saveServiceInfo(payload)
    adopt(next)
    if (next.restart_required) message.warning(t('admin.service.saved_need_restart'))
    else message.success(t('admin.service.saved'))
  } catch (err) {
    message.error(serverErrorMessage(err, t('admin.service.save_failed')))
  } finally {
    saving.value = false
  }
}

async function copyAddress(addr: string) {
  try {
    await copyTextOrThrow(addr)
    message.success(t('admin.service.address_copied'))
  } catch {
    message.warning(t('errors.copy_failed_please_copy_manually'))
  }
}

onMounted(load)
</script>

<template>
  <AdminPage
    :title="$t('admin.service.page_title')"
    :description="$t('admin.service.page_desc')"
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
          {{ $t('admin.service.refresh') }}
        </Button>
        <Button
          type="primary"
          data-test="service-save"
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
        v-if="info && info.warning"
        class="service-alert"
        type="warning"
        show-icon
        :message="info.warning"
      />

      <Alert
        v-if="needsRestart"
        class="service-alert"
        data-test="service-restart"
        type="info"
        show-icon
        :message="$t('admin.service.restart_required')"
      />

      <Card
        :bordered="false"
        class="service-card"
      >
        <section class="service-section">
          <h3 class="section-title">
            {{ $t('admin.service.service_mode_title') }}
          </h3>
          <div class="field">
            <label class="field-label">{{ $t('admin.service.service_mode') }}</label>
            <div class="field-static">
              <Switch
                v-model:checked="draft.service_mode"
                data-test="service-mode"
              />
              <span class="field-hint field-hint--inline">
                {{ $t('admin.service.service_mode_hint') }}
              </span>
            </div>
          </div>
          <p class="field-hint">
            {{ $t('admin.service.service_mode_desc') }}
          </p>
        </section>

        <section class="service-section">
          <h3 class="section-title">
            {{ $t('admin.service.scope_title') }}
          </h3>

          <Radio.Group
            :value="scope ?? undefined"
            class="scope-group"
            @change="(e: any) => pickScope(e.target.value)"
          >
            <Radio
              value="loopback"
              class="scope-option"
              :class="{ 'scope-option--active': scope === 'loopback' }"
              data-test="scope-loopback"
            >
              <span class="scope-text">
                <span class="scope-label">{{ $t('admin.service.scope_loopback') }}</span>
                <span class="scope-desc">{{ $t('admin.service.scope_loopback_desc') }}</span>
              </span>
            </Radio>
            <Radio
              value="lan"
              class="scope-option"
              :class="{ 'scope-option--active': scope === 'lan' }"
              data-test="scope-lan"
            >
              <span class="scope-text">
                <span class="scope-label">{{ $t('admin.service.scope_lan') }}</span>
                <span class="scope-desc">{{ $t('admin.service.scope_lan_desc') }}</span>
              </span>
            </Radio>
          </Radio.Group>

          <div class="field">
            <label class="field-label">{{ $t('admin.service.bind_host') }}</label>
            <Input
              v-model:value="draft.bind_host"
              data-test="service-bind-host"
              class="field-input"
              :placeholder="BIND_ALL"
            />
            <p class="field-hint">
              {{ $t('admin.service.bind_host_hint') }}
            </p>
          </div>

          <div class="field">
            <label class="field-label">{{ $t('admin.service.port') }}</label>
            <div class="field-static">
              <Tag>{{ info?.port || '—' }}</Tag>
              <span class="field-hint field-hint--inline">{{ $t('admin.service.port_hint') }}</span>
            </div>
          </div>

          <div class="field">
            <label class="field-label">{{ $t('admin.service.listen_addr') }}</label>
            <code class="mono">{{ info?.listen_addr || '—' }}</code>
          </div>
        </section>

        <section class="service-section">
          <h3 class="section-title">
            {{ $t('admin.service.public_url_title') }}
          </h3>

          <div class="field">
            <label class="field-label">{{ $t('admin.service.public_base_url') }}</label>
            <Input
              v-model:value="draft.public_base_url"
              data-test="service-public-url"
              class="field-input"
              placeholder="https://chat.example.com"
            />
            <p class="field-hint">
              {{ $t('admin.service.public_base_url_hint') }}
            </p>
            <p
              v-if="publicUrlIsInsecure"
              class="field-hint field-hint--warn"
              data-test="service-public-url-insecure"
            >
              {{ $t('admin.service.public_base_url_insecure') }}
            </p>
          </div>

          <p class="field-hint">
            {{
              $t('admin.service.cookies_secure', {
                state: info?.cookie_secure
                  ? $t('admin.service.cookie_secure_on')
                  : $t('admin.service.cookie_secure_off'),
              })
            }}
          </p>
        </section>

        <section class="service-section">
          <h3 class="section-title">
            {{ $t('admin.service.local_addresses') }}
          </h3>
          <div
            v-if="info?.local_addresses?.length"
            class="addr-list"
          >
            <div
              v-for="addr in info.local_addresses"
              :key="addr"
              class="addr-row"
            >
              <code class="mono">{{ addr }}:{{ info.port }}</code>
              <Button
                type="link"
                size="small"
                @click="copyAddress(`${addr}:${info.port}`)"
              >
                <template #icon>
                  <CopyOutlined />
                </template>
                {{ $t('admin.service.copy_address') }}
              </Button>
            </div>
          </div>
          <Empty
            v-else
            :image="Empty.PRESENTED_IMAGE_SIMPLE"
            :description="$t('admin.service.local_addresses_empty')"
          />
        </section>
      </Card>
    </Spin>
  </AdminPage>
</template>

<style scoped>
.service-view { width: 100%; }
.header-actions { display: flex; gap: 8px; }
.service-alert { margin-bottom: 12px; }
.service-card { border-radius: var(--radius-lg); }
.service-section + .service-section {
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
.scope-group { display: flex; flex-direction: column; gap: 10px; margin-bottom: 16px; }
.scope-option {
  display: flex;
  align-items: flex-start;
  gap: 10px;
  padding: 12px 14px;
  border: var(--hairline-width) solid var(--border-card);
  border-radius: var(--radius-md);
  cursor: pointer;
}
.scope-option--active { border-color: var(--primary); }
.scope-text { display: flex; flex-direction: column; gap: 2px; }
.scope-label { color: var(--text-primary); font-weight: var(--fw-medium, 500); }
.scope-desc { color: var(--text-secondary); font-size: var(--fs-sm); }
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
.field-hint--inline { margin: 0; }
.field-hint--warn { color: var(--warning); }
.field-static { display: flex; align-items: center; gap: 10px; flex-wrap: wrap; }
.mono { font-family: var(--font-mono, monospace); color: var(--text-primary); }
.addr-list { display: flex; flex-direction: column; gap: 4px; }
.addr-row { display: flex; align-items: center; gap: 8px; }
</style>
