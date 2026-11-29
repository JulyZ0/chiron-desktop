<script setup lang="ts">
/**
 * IM 机器人设置（N15）。
 *
 * 单用户语义：一个连接绑定一个 Chiron 用户，再用一次性绑定码绑定远端 owner。
 * 凭据只在这里提交一次；列表只显示 has_secret，绝不回显。
 */
import { computed, onMounted, onUnmounted, reactive, ref } from 'vue'
import { Button, Form, Input, Modal, Select, Spin, Switch, Tag, message } from 'ant-design-vue'
import { useI18n } from 'vue-i18n'
import QRCode from 'qrcode'
import {
  createIMConnection,
  deleteIMConnection,
  issueBindCode,
  listIMConnections,
  rotateIMSecret,
  testIMConnection,
  unbindIMOwner,
  updateIMConnection,
  type IMConnection,
  type IMDomain,
  pollWeixinLogin,
  startWeixinLogin,
  type IMProvider,
} from '../../api/imBots'
import { listModels } from '../../api'
import { listProjects } from '../../views/sessionmap/projectsApi'
import { serverErrorMessage } from '../../utils/apiError'

const { t } = useI18n()
const loading = ref(false)
const saving = ref(false)
const connections = ref<IMConnection[]>([])
const projectOptions = ref<{ label: string; value: string }[]>([])
const modelOptions = ref<{ label: string; value: string }[]>([])
const modalOpen = ref(false)
const bindOpen = ref(false)
const weixinOpen = ref(false)
const weixinQR = ref('')
const weixinQRCode = ref('')
const weixinSession = ref('')
let weixinTimer: ReturnType<typeof setInterval> | null = null
const rotateOpen = ref(false)
const editing = ref<IMConnection | null>(null)
const bindCode = ref('')
const bindExpires = ref('')
const rotateSecret = ref('')

const form = reactive({
  provider: 'feishu' as IMProvider,
  label: '',
  domain: 'feishu' as IMDomain,
  app_id: '',
  app_secret: '',
  project_id: '',
  model_ref: '',
  tools_mode: 'ask',
})

const providerOptions = computed(() => [
  { value: 'feishu', label: t('settings.im_bots_provider_feishu') },
  { value: 'dingtalk', label: t('settings.im_bots_provider_dingtalk') },
  { value: 'qq', label: t('settings.im_bots_provider_qq') },
  { value: 'weixin', label: t('settings.im_bots_provider_weixin') },
])
const domainOptions = computed(() => [
  { value: 'feishu', label: t('settings.im_bots_domain_feishu') },
  { value: 'lark', label: t('settings.im_bots_domain_lark') },
])
const toolsOptions = computed(() => [
  { value: 'ask', label: t('settings.im_bots_tools_ask') },
  { value: 'auto', label: t('settings.im_bots_tools_auto') },
  { value: 'yolo', label: t('settings.im_bots_tools_yolo') },
])

function platformLabel(c: IMConnection): string {
  if (c.provider === 'dingtalk') return t('settings.im_bots_provider_dingtalk')
  if (c.provider === 'qq') return t('settings.im_bots_provider_qq')
  if (c.provider === 'weixin') return t('settings.im_bots_provider_weixin')
  return c.domain === 'lark' ? t('settings.im_bots_domain_lark') : t('settings.im_bots_domain_feishu')
}

function statusColor(status: string): string {
  if (status === 'connected') return 'green'
  if (status === 'connecting') return 'blue'
  if (status === 'error' || status === 'start_failed' || status === 'secret_unavailable') return 'red'
  return 'default'
}

async function load() {
  loading.value = true
  try {
    const [list, projects, models] = await Promise.all([listIMConnections(), listProjects(), listModels()])
    connections.value = list
    projectOptions.value = projects.map(p => ({ label: p.name || p.id, value: p.id }))
    modelOptions.value = models.map(m => ({ label: m.display_name || m.name, value: `${m.provider}/${m.name}` }))
  } catch (e) {
    message.error(serverErrorMessage(e, t('settings.im_bots_load_failed')))
  } finally {
    loading.value = false
  }
}

function openCreate() {
  editing.value = null
  Object.assign(form, { provider: 'feishu', label: '', domain: 'feishu', app_id: '', app_secret: '', project_id: '', model_ref: '', tools_mode: 'ask' })
  modalOpen.value = true
}

function openEdit(c: IMConnection) {
  editing.value = c
  Object.assign(form, {
    provider: c.provider,
    label: c.label,
    domain: c.domain,
    app_id: c.config.app_id || '',
    app_secret: '',
    project_id: c.config.project_id || '',
    model_ref: c.config.provider && c.config.model ? `${c.config.provider}/${c.config.model}` : '',
    tools_mode: c.config.tools_mode || 'ask',
  })
  modalOpen.value = true
}

async function submit() {
  if (saving.value) return
  if (!form.label.trim()) {
    message.warning(t('settings.im_bots_required'))
    return
  }
  if (form.provider !== 'weixin' && !form.app_id.trim()) {
    message.warning(t('settings.im_bots_required'))
    return
  }
  if (form.provider !== 'weixin' && !editing.value && !form.app_secret.trim()) {
    message.warning(t('settings.im_bots_secret_required'))
    return
  }
  const provider = form.provider
  const [mp, model] = form.model_ref ? form.model_ref.split('/', 2) : ['', '']
  const config = {
    app_id: form.app_id.trim(),
    mode: 'websocket',
    project_id: form.project_id,
    model,
    provider: mp,
    tools_mode: form.tools_mode,
    require_mention: true,
  }
  if (provider === 'weixin' && !editing.value) {
    saving.value = true
    try {
      const qr = await startWeixinLogin(form.label.trim(), config)
      weixinSession.value = qr.session_key
      weixinQRCode.value = qr.qrcode
      weixinQR.value = await QRCode.toDataURL(qr.qr_url || qr.qrcode, { width: 240, margin: 1 })
      weixinOpen.value = true
      modalOpen.value = false
      startWeixinPoll()
    } catch (e) {
      message.error(serverErrorMessage(e, t('settings.im_bots_save_failed')))
    } finally {
      saving.value = false
    }
    return
  }
  saving.value = true
  try {
    if (editing.value) {
      await updateIMConnection(editing.value.id, { label: form.label.trim(), config })
      if (form.app_secret.trim()) {
        await rotateIMSecret(editing.value.id, editing.value.provider === 'dingtalk' ? { client_secret: form.app_secret.trim() } : { app_secret: form.app_secret.trim() })
      }
      message.success(t('settings.im_bots_saved'))
    } else {
      const domain = provider === 'dingtalk' ? 'dingtalk' : (provider === 'qq' ? 'qq' : form.domain)
      await createIMConnection({
        provider,
        domain,
        label: form.label.trim(),
        enabled: true,
        config,
        secret: provider === 'dingtalk' ? { client_secret: form.app_secret.trim() } : { app_secret: form.app_secret.trim() },
      })
      message.success(t('settings.im_bots_saved'))
    }
    modalOpen.value = false
    await load()
  } catch (e) {
    message.error(serverErrorMessage(e, t('settings.im_bots_save_failed')))
  } finally {
    saving.value = false
  }
}

async function toggle(c: IMConnection, enabled: boolean) {
  try {
    await updateIMConnection(c.id, { enabled })
    await load()
  } catch (e) {
    message.error(serverErrorMessage(e, t('settings.im_bots_save_failed')))
  }
}

async function showBind(c: IMConnection) {
  try {
    const res = await issueBindCode(c.id)
    bindCode.value = res.code
    bindExpires.value = res.expires_at
    bindOpen.value = true
  } catch (e) {
    message.error(serverErrorMessage(e, t('settings.im_bots_bind_failed')))
  }
}

async function unbind(c: IMConnection) {
  try {
    await unbindIMOwner(c.id)
    message.success(t('settings.im_bots_unbound'))
    await load()
  } catch (e) {
    message.error(serverErrorMessage(e, t('settings.im_bots_unbind_failed')))
  }
}

async function test(c: IMConnection) {
  try {
    await testIMConnection(c.id)
    message.success(t('settings.im_bots_test_sent'))
  } catch (e) {
    message.error(serverErrorMessage(e, t('settings.im_bots_test_failed')))
  }
}

function remove(c: IMConnection) {
  Modal.confirm({
    title: t('settings.im_bots_delete'),
    content: t('settings.im_bots_delete_confirm', { label: c.label }),
    okText: t('common.delete'),
    okType: 'danger',
    cancelText: t('common.cancel'),
    onOk: async () => {
      try {
        await deleteIMConnection(c.id)
        message.success(t('settings.im_bots_deleted'))
        await load()
      } catch (e) {
        message.error(serverErrorMessage(e, t('settings.im_bots_delete_failed')))
      }
    },
  })
}

function openRotate(c: IMConnection) {
  editing.value = c
  rotateSecret.value = ''
  rotateOpen.value = true
}

async function submitRotate() {
  if (!editing.value || !rotateSecret.value.trim()) return
  try {
    await rotateIMSecret(editing.value.id, editing.value.provider === 'dingtalk' ? { client_secret: rotateSecret.value.trim() } : { app_secret: rotateSecret.value.trim() })
    message.success(t('settings.im_bots_rotated'))
    rotateOpen.value = false
    await load()
  } catch (e) {
    message.error(serverErrorMessage(e, t('settings.im_bots_save_failed')))
  }
}

function stopWeixinPoll() {
  if (weixinTimer) {
    clearInterval(weixinTimer)
    weixinTimer = null
  }
}

function startWeixinPoll() {
  stopWeixinPoll()
  weixinTimer = setInterval(async () => {
    if (!weixinSession.value) return
    try {
      const res = await pollWeixinLogin(weixinSession.value)
      if (res.status === 'confirmed') {
        stopWeixinPoll()
        weixinOpen.value = false
        message.success(t('settings.im_bots_saved'))
        await load()
        return
      }
      if (res.status === 'expired' || res.status === 'error') {
        stopWeixinPoll()
        message.error(t('settings.im_bots_weixin_expired'))
      }
    } catch {
      stopWeixinPoll()
      message.error(t('settings.im_bots_weixin_expired'))
    }
  }, 3000)
}

onMounted(() => { void load() })
onUnmounted(stopWeixinPoll)
</script>

<template>
  <div class="im-panel">
    <div class="im-head">
      <div>
        <div class="im-title">{{ $t('settings.im_bots_title') }}</div>
        <p class="im-hint">{{ $t('settings.im_bots_hint') }}</p>
      </div>
      <Button type="primary" @click="openCreate">{{ $t('settings.im_bots_add') }}</Button>
    </div>

    <Spin :spinning="loading">
      <div v-if="!loading && !connections.length" class="im-empty">{{ $t('settings.im_bots_empty') }}</div>
      <ul class="im-list">
        <li v-for="c in connections" :key="c.id" class="im-row">
          <div class="im-main">
            <div class="im-name">
              {{ c.label }}
              <Tag>{{ platformLabel(c) }}</Tag>
              <Tag :color="statusColor(c.status)">{{ $t(`settings.im_bots_status_${c.status}`) }}</Tag>
            </div>
            <div class="im-meta">{{ c.config.app_id }} · {{ c.config.model || $t('settings.im_bots_model_default') }}</div>
            <div class="im-meta">
              <template v-if="c.owner_bound">{{ $t('settings.im_bots_bound_to', { name: c.owner_display_name || '—' }) }}</template>
              <template v-else>{{ $t('settings.im_bots_not_bound') }}</template>
            </div>
            <div v-if="c.last_error" class="im-error">{{ c.last_error }}</div>
          </div>
          <div class="im-actions">
            <Switch :checked="c.enabled" size="small" @change="(v: unknown) => toggle(c, !!v)" />
            <Button v-if="!c.owner_bound" size="small" type="primary" @click="showBind(c)">{{ $t('settings.im_bots_bind') }}</Button>
            <Button v-else size="small" @click="test(c)">{{ $t('settings.im_bots_test') }}</Button>
            <Button size="small" @click="openEdit(c)">{{ $t('common.edit') }}</Button>
            <Button size="small" @click="openRotate(c)">{{ $t('settings.im_bots_rotate') }}</Button>
            <Button v-if="c.owner_bound" size="small" @click="unbind(c)">{{ $t('settings.im_bots_unbind') }}</Button>
            <Button size="small" danger @click="remove(c)">{{ $t('common.delete') }}</Button>
          </div>
        </li>
      </ul>
    </Spin>

    <Modal
      v-model:open="modalOpen"
      :title="editing ? $t('settings.im_bots_edit') : $t('settings.im_bots_add')"
      :confirm-loading="saving"
      :ok-text="$t('common.save')"
      :cancel-text="$t('common.cancel')"
      @ok="submit"
    >
      <Form layout="vertical">
        <Form.Item :label="$t('settings.im_bots_label')"><Input v-model:value="form.label" /></Form.Item>
        <Form.Item :label="$t('settings.im_bots_provider')">
          <Select v-model:value="form.provider" :options="providerOptions" :disabled="!!editing" />
        </Form.Item>
        <Form.Item v-if="form.provider === 'feishu'" :label="$t('settings.im_bots_domain')">
          <Select v-model:value="form.domain" :options="domainOptions" :disabled="!!editing" />
        </Form.Item>
        <template v-if="form.provider !== 'weixin'">
          <Form.Item :label="$t('settings.im_bots_app_id')"><Input v-model:value="form.app_id" /></Form.Item>
          <Form.Item :label="editing ? $t('settings.im_bots_new_secret_optional') : $t('settings.im_bots_app_secret')">
            <Input.Password v-model:value="form.app_secret" autocomplete="new-password" />
          </Form.Item>
        </template>
        <p v-else class="im-hint">{{ $t('settings.im_bots_weixin_hint') }}</p>
        <Form.Item :label="$t('settings.im_bots_project')">
          <Select v-model:value="form.project_id" allow-clear :options="projectOptions" />
        </Form.Item>
        <Form.Item :label="$t('settings.im_bots_model')">
          <Select v-model:value="form.model_ref" allow-clear show-search :options="modelOptions" />
        </Form.Item>
        <Form.Item :label="$t('settings.im_bots_tools_mode')">
          <Select v-model:value="form.tools_mode" :options="toolsOptions" />
        </Form.Item>
        <p class="im-hint">{{ $t('settings.im_bots_tools_hint') }}</p>
      </Form>
    </Modal>

    <Modal v-model:open="bindOpen" :title="$t('settings.im_bots_bind')" :footer="null">
      <p>{{ $t('settings.im_bots_bind_instruction') }}</p>
      <div class="im-bind-code">/bind {{ bindCode }}</div>
      <p class="im-hint">{{ $t('settings.im_bots_bind_expires', { at: bindExpires }) }}</p>
    </Modal>

    <Modal v-model:open="weixinOpen" :title="$t('settings.im_bots_weixin_login')" :footer="null">
      <p>{{ $t('settings.im_bots_weixin_scan') }}</p>
      <img v-if="weixinQR" :src="weixinQR" alt="WeChat QR" class="im-qr">
      <div v-else class="im-bind-code">{{ weixinQRCode }}</div>
    </Modal>

    <Modal
      v-model:open="rotateOpen"
      :title="$t('settings.im_bots_rotate')"
      :ok-text="$t('common.save')"
      :cancel-text="$t('common.cancel')"
      @ok="submitRotate"
    >
      <Input.Password v-model:value="rotateSecret" :placeholder="$t('settings.im_bots_app_secret')" autocomplete="new-password" />
    </Modal>
  </div>
</template>

<style scoped>
.im-panel { display: flex; flex-direction: column; gap: var(--space-4); }
.im-head { display: flex; align-items: flex-start; justify-content: space-between; gap: var(--space-4); flex-wrap: wrap; }
.im-title { font-size: var(--fs-base); font-weight: var(--fw-semibold); color: var(--text-primary); }
.im-hint { margin: 6px 0 0; max-width: 680px; color: var(--text-secondary); font-size: var(--fs-sm); line-height: 1.6; }
.im-empty { padding: var(--space-6) 0; text-align: center; color: var(--text-tertiary); font-size: var(--fs-sm); }
.im-list { display: flex; flex-direction: column; gap: var(--space-2); margin: 0; padding: 0; list-style: none; }
.im-row { display: flex; align-items: center; justify-content: space-between; gap: var(--space-4); padding: var(--space-3) var(--space-4); border: var(--hairline-width) solid var(--border-card, var(--border)); border-radius: var(--sig-radius-card); background: var(--bg-card); }
.im-main { min-width: 0; }
.im-name { display: flex; align-items: center; gap: var(--space-2); flex-wrap: wrap; color: var(--text-primary); font-weight: var(--fw-medium); }
.im-meta { margin-top: 4px; color: var(--text-secondary); font-size: var(--fs-xs); overflow-wrap: anywhere; }
.im-error { margin-top: 4px; color: var(--danger); font-size: var(--fs-xs); overflow-wrap: anywhere; }
.im-actions { display: flex; align-items: center; gap: var(--space-2); flex-wrap: wrap; justify-content: flex-end; }
.im-qr { display: block; width: 220px; height: 220px; margin: var(--space-3) auto; object-fit: contain; }
.im-bind-code { margin: var(--space-3) 0; padding: var(--space-3); border-radius: var(--sig-radius-card); background: var(--bg-subtle); font-family: var(--font-mono, monospace); font-size: var(--fs-lg); text-align: center; user-select: all; }
@media (max-width: 720px) {
  .im-row { align-items: flex-start; flex-direction: column; }
  .im-actions { justify-content: flex-start; }
}
</style>
