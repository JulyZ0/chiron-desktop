<script setup lang="ts">
import { ref, onMounted, computed, markRaw } from 'vue'
import { useRouter } from 'vue-router'
import {
  Alert, Button, Modal, Input, Radio, Switch, Tag, Popconfirm, message,
} from 'ant-design-vue'
import { BookOutlined, PlusOutlined, DeleteOutlined, SearchOutlined, EditOutlined, FileTextOutlined, DatabaseOutlined, TeamOutlined, LockOutlined } from '@ant-design/icons-vue'
import { api, listAgents, setKBVisibility } from '../api'
import { getKnowledgeSettings, getKnowledgeStats, setKnowledgeBaseEnabled, type KbStats } from '../api/knowledge'
import PageSkeleton from '../components/common/PageSkeleton.vue'
import EmptyState from '../components/common/EmptyState.vue'
import { collectKbUsage, kbUsageOf, type KbUsage } from '../utils/kbUsage'

import { useI18n } from 'vue-i18n'
import { serverErrorDetail, errorStatus } from '../utils/apiError'

const { t } = useI18n()
interface KnowledgeBase {
  id: string
  name: string
  description: string
  provider: 'selfhosted' | 'cloud'
  visibility: 'public' | 'private' | 'tenant'
  status: 'disabled' | 'indexing' | 'ready' | 'error'
  enabled?: boolean
  error_message?: string
  document_count: number
  total_size_bytes: number
  credits_consumed: number
  created_at: string
  updated_at: string
}

const router = useRouter()
const loading = ref(true)
const knowledgeBases = ref<KnowledgeBase[]>([])
const searchQuery = ref('')

const showCreateModal = ref(false)
const createForm = ref({
  name: '', description: '', visibility: 'private' as 'public' | 'private',
})
const creating = ref(false)

const showEditModal = ref(false)
const editingKb = ref<KnowledgeBase | null>(null)
const editForm = ref({ name: '', description: '', visibility: 'private' as 'public' | 'private' })
const saving = ref(false)
const visibilityTogglingId = ref('')

const kbUsage = ref<Map<string, KbUsage>>(new Map())

async function loadKbUsage() {
  try {
    kbUsage.value = collectKbUsage(await listAgents())
  } catch {
    kbUsage.value = new Map()
  }
}

function usageLabel(kbId: string): string {
  const { agents } = kbUsageOf(kbUsage.value, kbId)
  return agents.length ? t('agent.n_agents', { n: agents.length }) : ''
}

function usageTitle(kbId: string): string {
  const { agents } = kbUsageOf(kbUsage.value, kbId)
  return agents.length ? `Agent：${agents.join('、')}` : ''
}

onMounted(() => {
  void loadKnowledgeBases()
  void loadKbUsage()
  void loadProviderState()
})

const providerReady = ref(true)

async function loadProviderState() {
  try {
    const settings = await getKnowledgeSettings()
    providerReady.value = Boolean(settings.provider)
  } catch {
    providerReady.value = true
  }
}

function goKnowledgeSettings() {
  void router.push('/knowledge/settings')
}

const filtered = computed(() => {
  const q = searchQuery.value.trim().toLowerCase()
  if (!q) return knowledgeBases.value
  return knowledgeBases.value.filter(kb =>
    (kb.name || '').toLowerCase().includes(q) || (kb.description || '').toLowerCase().includes(q))
})

const privateKbs = computed(() => filtered.value.filter(kb => kb.visibility !== 'public'))
const publicKbs = computed(() => filtered.value.filter(kb => kb.visibility === 'public'))

async function loadKnowledgeBases() {
  loading.value = true
  try {
    const res = await api.get('/v1/kb')
    knowledgeBases.value = ((res.data?.data?.knowledge_bases || []) as KnowledgeBase[]).map(kb => ({ ...kb, visibility: kb.visibility || 'private' }))
  } catch {
    message.error(t('errors.failed_to_load_knowledge_base'))
  } finally {
    loading.value = false
  }
  void loadKbStats(knowledgeBases.value)
}

const MAX_STATS_KBS = 30
const STATS_CONCURRENCY = 3
const kbStats = ref<Record<string, KbStats | null>>({})

async function loadKbStats(list: KnowledgeBase[]) {
  const queue = list.slice(0, MAX_STATS_KBS)
  if (!queue.length) { kbStats.value = {}; return }
  const out: Record<string, KbStats | null> = {}
  const worker = async () => {
    for (;;) {
      const kb = queue.shift()
      if (!kb) return
      try {
        out[kb.id] = await getKnowledgeStats(kb.id)
      } catch {
        out[kb.id] = null
      }
    }
  }
  await Promise.all(Array.from({ length: Math.min(STATS_CONCURRENCY, queue.length) }, worker))
  kbStats.value = out
}

function statsOf(kbId: string): KbStats | null {
  return kbStats.value[kbId] ?? null
}

function hitRateLabel(kbId: string): string {
  const stats = statsOf(kbId)
  if (!stats || stats.available === false) return ''
  const win = stats.window_hours_24
  if (!win || !win.queries) return ''
  const rate = Math.round((Number(win.hits) || 0) / win.queries * 100)
  return t('knowledge.card_hit_rate', { rate, hits: win.hits, queries: win.queries })
}

function zeroHitLabel(kbId: string): string {
  const stats = statsOf(kbId)
  if (!stats || stats.available === false) return ''
  const win = stats.window_hours_24
  if (!win || !win.queries || win.hits > 0) return ''
  return t('knowledge.card_zero_hit_tag')
}

async function createKnowledgeBase() {
  if (!createForm.value.name.trim()) { message.warning(t('knowledge.please_enter_knowledge_base_name')); return }
  creating.value = true
  try {
    await api.post('/v1/kb', createForm.value)
    message.success(t('knowledge.knowledge_base_created_successfully'))
    showCreateModal.value = false
    createForm.value = { name: '', description: '', visibility: 'private' }
    await loadKnowledgeBases()
  } catch (e) {
    message.error(serverErrorDetail(e, t('errors.creation_failed')))
  } finally {
    creating.value = false
  }
}

function openEdit(kb: KnowledgeBase) {
  editingKb.value = kb
  editForm.value = { name: kb.name, description: kb.description, visibility: kb.visibility === 'tenant' ? 'private' : kb.visibility }
  showEditModal.value = true
}

async function saveEdit() {
  if (!editingKb.value || !editForm.value.name.trim()) { message.warning(t('common.please_enter_a_name')); return }
  saving.value = true
  try {
    await api.put(`/v1/kb/${editingKb.value.id}`, editForm.value)
    message.success(t('common.saved'))
    showEditModal.value = false
    await loadKnowledgeBases()
  } catch (e) {
    message.error(serverErrorDetail(e, t('errors.save_failed')))
  } finally {
    saving.value = false
  }
}

async function deleteKnowledgeBase(id: string) {
  try {
    await api.delete(`/v1/kb/${id}`)
    message.success(t('common.deleted'))
    await loadKnowledgeBases()
  } catch (e) {
    message.error(serverErrorDetail(e, t('errors.delete_failed')))
  }
}

async function toggleVisibility(kb: KnowledgeBase) {
  const next = kb.visibility === 'tenant' ? 'private' : 'tenant'
  visibilityTogglingId.value = kb.id
  try {
    await setKBVisibility(kb.id, next)
    message.success(next === 'tenant' ? t('common.shared_with_team') : t('common.set_to_private'))
    await loadKnowledgeBases()
  } catch (e) {
    const msg = serverErrorDetail(e, '')
    if (errorStatus(e) === 403) {
      message.error(t('knowledge.can_only_operate_knowledge_bases_you_created') + (msg ? `：${msg}` : ''))
    } else {
      message.error(t('errors.operation_failed') + (msg ? `：${msg}` : ''))
    }
  } finally {
    visibilityTogglingId.value = ''
  }
}

const enabledTogglingId = ref('')

async function toggleEnabled(kb: KnowledgeBase, next: boolean) {
  enabledTogglingId.value = kb.id
  try {
    await setKnowledgeBaseEnabled(kb.id, next)
    kb.enabled = next
    message.success(next ? t('knowledge.kb_enabled') : t('knowledge.kb_disabled'))
  } catch (e) {
    const msg = serverErrorDetail(e, '')
    if (errorStatus(e) === 404) {
      message.error(t('knowledge.can_only_operate_knowledge_bases_you_created') + (msg ? `：${msg}` : ''))
    } else {
      message.error(t('errors.operation_failed') + (msg ? `：${msg}` : ''))
    }
  } finally {
    enabledTogglingId.value = ''
  }
}

function openKnowledgeBase(kb: KnowledgeBase) {
  router.push(`/knowledge/${kb.id}`)
}

function formatSize(bytes: number): string {
  if (!bytes) return '0 B'
  const k = 1024
  const sizes = ['B', 'KB', 'MB', 'GB']
  const i = Math.floor(Math.log(bytes) / Math.log(k))
  return parseFloat((bytes / Math.pow(k, i)).toFixed(1)) + ' ' + sizes[i]
}

function formatDate(iso: string): string {
  if (!iso) return ''
  const d = new Date(iso)
  if (isNaN(d.getTime())) return ''
  return d.toLocaleDateString('zh-CN', { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' })
}

function statusColor(status: string): string {
  if (status === 'ready') return 'green'
  if (status === 'indexing') return 'processing'
  if (status === 'error') return 'red'
  return 'default'
}

function statusLabel(status: string): string {
  return t(`knowledge.status_${status || 'disabled'}`)
}
</script>

<template>
  <div class="kb-page">
    <div class="page-header">
      <div class="page-header-text">
        <h1 class="page-title">
          {{ $t('knowledge.knowledge_base') }}
        </h1>
        <p class="page-sub">
          {{ $t('knowledge.centralized_document_management_with_full_text_search_and_rag_q_a') }}
        </p>
      </div>
      <Button
        type="primary"
        @click="showCreateModal = true"
      >
        <template #icon>
          <PlusOutlined />
        </template>
        {{ $t('knowledge.create_knowledge_base') }}
      </Button>
    </div>

    <div class="list-toolbar">
      <Input
        v-model:value="searchQuery"
        :placeholder="$t('knowledge.search_knowledge_base_name_description')"
        allow-clear
        class="search-input"
      >
        <template #prefix>
          <SearchOutlined />
        </template>
      </Input>
    </div>

    <Alert
      v-if="!providerReady"
      type="warning"
      show-icon
      class="kb-provider-hint"
      :message="$t('knowledge.provider_not_configured')"
    >
      <template #action>
        <Button
          size="small"
          @click="goKnowledgeSettings"
        >
          {{ $t('knowledge.go_to_knowledge_settings') }}
        </Button>
      </template>
    </Alert>

    <PageSkeleton
      v-if="loading"
      variant="cards"
      :columns="3"
      :header="false"
    />

    <EmptyState
      v-else-if="knowledgeBases.length === 0"
      size="page"
      :icon="markRaw(BookOutlined)"
      :description="$t('knowledge.no_knowledge_base_yet')"
      :hint="$t('knowledge.create_your_first_knowledge_base_to_start_document_retrieval_and_rag_q_a')"
    >
      <Button
        type="primary"
        @click="showCreateModal = true"
      >
        <template #icon>
          <PlusOutlined />
        </template>
        {{ $t('knowledge.create_knowledge_base') }}
      </Button>
    </EmptyState>

    <div
      v-else
      class="kb-sections"
    >
      <div
        v-if="privateKbs.length > 0"
        class="kb-section"
      >
        <h2 class="section-title">
          {{ $t('knowledge.my_knowledge_base') }}
        </h2>
        <div class="kb-grid stagger-in">
          <div
            v-for="kb in privateKbs"
            :key="kb.id"
            class="kb-card"
            role="button"
            tabindex="0"
            @click="openKnowledgeBase(kb)"
            @keydown.enter.prevent="openKnowledgeBase(kb)"
            @keydown.space.prevent="openKnowledgeBase(kb)"
          >
            <div class="card-top">
              <span class="card-icon-tile"><BookOutlined /></span>
              <div class="card-titles">
                <span class="kb-name">{{ kb.name }}</span>
                <span class="kb-desc">{{ kb.description || $t('common.no_description') }}</span>
              </div>
              <Tag
                :color="kb.provider === 'cloud' ? 'geekblue' : 'cyan'"
                class="type-tag"
              >
                {{ kb.provider === 'cloud' ? 'Cloud' : $t('knowledge.provider_selfhosted_short') }}
              </Tag>
              <Tag
                v-if="kb.visibility === 'tenant'"
                color="green"
                class="type-tag"
              >
                {{ $t('common.team_shared') }}
              </Tag>
            </div>
            <div class="kb-stats">
              <span class="stat"><FileTextOutlined /> {{ $t('knowledge.n_docs', { n: kb.document_count }) }}</span>
              <span class="stat"><DatabaseOutlined /> {{ formatSize(kb.total_size_bytes) }}</span>
              <Tag :color="statusColor(kb.status)">
                {{ statusLabel(kb.status) }}
              </Tag>
              <label
                class="stat kb-enabled-toggle"
                :title="kb.enabled === false ? $t('knowledge.kb_disabled_hint') : $t('knowledge.kb_enabled_hint')"
                @click.stop
              >
                <span>{{ $t('knowledge.enabled') }}</span>
                <Switch
                  :checked="kb.enabled !== false"
                  :loading="enabledTogglingId === kb.id"
                  size="small"
                  @change="(v: any) => toggleEnabled(kb, Boolean(v))"
                  @click.stop
                />
              </label>
              <span
                v-if="hitRateLabel(kb.id)"
                class="stat kb-hit-rate"
                data-testid="kb-hit-rate"
              >{{ hitRateLabel(kb.id) }}</span>
              <Tag
                v-if="zeroHitLabel(kb.id)"
                color="orange"
                data-testid="kb-zero-hit"
                :title="$t('knowledge.card_zero_hit_hint')"
              >
                {{ zeroHitLabel(kb.id) }}
              </Tag>
              <Tag
                v-if="usageLabel(kb.id)"
                color="blue"
                :title="usageTitle(kb.id)"
              >
                {{ $t('common.used_by_label', { label: usageLabel(kb.id) }) }}
              </Tag>
            </div>
            <div class="kb-footer">
              <span class="kb-time">{{ $t('common.updated_on_date', { date: formatDate(kb.updated_at) }) }}</span>
              <div class="footer-actions">
                <Button
                  v-if="kb.visibility !== 'public'"
                  type="text"
                  size="small"
                  :title="kb.visibility === 'tenant' ? $t('common.set_as_private') : $t('common.shared_with_team_2')"
                  :loading="visibilityTogglingId === kb.id"
                  @click.stop="toggleVisibility(kb)"
                >
                  <template #icon>
                    <LockOutlined v-if="kb.visibility === 'tenant'" />
                    <TeamOutlined v-else />
                  </template>
                </Button>
                <Button
                  type="text"
                  size="small"
                  :title="$t('common.edit_2')"
                  @click.stop="openEdit(kb)"
                >
                  <template #icon>
                    <EditOutlined />
                  </template>
                </Button>
                <Popconfirm
                  :title="$t('knowledge.confirm_deleting_this_knowledge_base')"
                  @confirm="deleteKnowledgeBase(kb.id)"
                >
                  <Button
                    type="text"
                    danger
                    size="small"
                    :title="$t('common.delete')"
                    @click.stop
                  >
                    <template #icon>
                      <DeleteOutlined />
                    </template>
                  </Button>
                </Popconfirm>
              </div>
            </div>
          </div>
        </div>
      </div>

      <div
        v-if="publicKbs.length > 0"
        class="kb-section"
      >
        <h2 class="section-title">
          {{ $t('knowledge.public_knowledge_base') }}
        </h2>
        <div class="kb-grid stagger-in">
          <div
            v-for="kb in publicKbs"
            :key="kb.id"
            class="kb-card public"
            role="button"
            tabindex="0"
            @click="openKnowledgeBase(kb)"
            @keydown.enter.prevent="openKnowledgeBase(kb)"
            @keydown.space.prevent="openKnowledgeBase(kb)"
          >
            <div class="card-top">
              <span class="card-icon-tile"><BookOutlined /></span>
              <div class="card-titles">
                <span class="kb-name">{{ kb.name }}</span>
                <span class="kb-desc">{{ kb.description || $t('common.no_description') }}</span>
              </div>
              <Tag color="warning">
                {{ $t('common.public') }}
              </Tag>
            </div>
            <div class="kb-stats">
              <span class="stat"><FileTextOutlined /> {{ $t('knowledge.n_docs', { n: kb.document_count }) }}</span>
              <span class="stat"><DatabaseOutlined /> {{ formatSize(kb.total_size_bytes) }}</span>
              <span
                v-if="hitRateLabel(kb.id)"
                class="stat kb-hit-rate"
                data-testid="kb-hit-rate"
              >{{ hitRateLabel(kb.id) }}</span>
              <Tag
                v-if="zeroHitLabel(kb.id)"
                color="orange"
                data-testid="kb-zero-hit"
                :title="$t('knowledge.card_zero_hit_hint')"
              >
                {{ zeroHitLabel(kb.id) }}
              </Tag>
              <Tag
                v-if="usageLabel(kb.id)"
                color="blue"
                :title="usageTitle(kb.id)"
              >
                {{ $t('common.used_by_label', { label: usageLabel(kb.id) }) }}
              </Tag>
            </div>
            <div class="kb-footer">
              <span class="kb-time">{{ $t('common.updated_on_date', { date: formatDate(kb.updated_at) }) }}</span>
              <div class="footer-actions">
                <Button
                  type="text"
                  size="small"
                  :title="$t('common.edit_2')"
                  @click.stop="openEdit(kb)"
                >
                  <template #icon>
                    <EditOutlined />
                  </template>
                </Button>
                <Popconfirm
                  :title="$t('knowledge.confirm_deleting_this_knowledge_base')"
                  @confirm="deleteKnowledgeBase(kb.id)"
                >
                  <Button
                    type="text"
                    danger
                    size="small"
                    :title="$t('common.delete')"
                    @click.stop
                  >
                    <template #icon>
                      <DeleteOutlined />
                    </template>
                  </Button>
                </Popconfirm>
              </div>
            </div>
          </div>
        </div>
      </div>
    </div>

    <Modal
      :open="showCreateModal"
      :title="$t('knowledge.create_knowledge_base')"
      :confirm-loading="creating"
      :ok-text="$t('common.create')"
      :cancel-text="$t('common.cancel')"
      @ok="createKnowledgeBase"
      @cancel="showCreateModal = false"
    >
      <div class="editor-form">
        <div class="form-row">
          <label class="form-label">{{ $t('common.name_2') }}</label>
          <Input
            v-model:value="createForm.name"
            :placeholder="$t('knowledge.knowledge_base_name_2')"
            :maxlength="60"
          />
        </div>
        <div class="form-row">
          <label class="form-label">{{ $t('common.description') }}</label>
          <Input.TextArea
            v-model:value="createForm.description"
            :rows="2"
            :placeholder="$t('common.describe_the_content_scope_in_one_sentence')"
          />
        </div>
        <div class="form-row">
          <label class="form-label">{{ $t('knowledge.provider') }}</label>
          <span class="form-static">{{ $t('knowledge.provider_follows_settings') }}</span>
        </div>
        <div class="form-row">
          <label class="form-label">{{ $t('common.visibility') }}</label>
          <Radio.Group v-model:value="createForm.visibility">
            <Radio value="private">
              {{ $t('common.private_2') }}
            </Radio>
            <Radio value="public">
              {{ $t('common.public_2') }}
            </Radio>
          </Radio.Group>
        </div>
      </div>
    </Modal>

    <Modal
      :open="showEditModal"
      :title="$t('common.edit_name', { name: editingKb?.name || '' })"
      :confirm-loading="saving"
      :ok-text="$t('common.save')"
      :cancel-text="$t('common.cancel')"
      @ok="saveEdit"
      @cancel="showEditModal = false"
    >
      <div class="editor-form">
        <div class="form-row">
          <label class="form-label">{{ $t('common.name_2') }}</label>
          <Input
            v-model:value="editForm.name"
            :maxlength="60"
          />
        </div>
        <div class="form-row">
          <label class="form-label">{{ $t('common.description') }}</label>
          <Input.TextArea
            v-model:value="editForm.description"
            :rows="2"
          />
        </div>
        <div class="form-row">
          <label class="form-label">{{ $t('common.visibility') }}</label>
          <Radio.Group v-model:value="editForm.visibility">
            <Radio value="private">
              {{ $t('common.private_2') }}
            </Radio>
            <Radio value="public">
              {{ $t('common.public_2') }}
            </Radio>
          </Radio.Group>
        </div>
      </div>
    </Modal>
  </div>
</template>

<style scoped>
.kb-page { max-width: 1080px; margin: 0 auto; padding: 28px 24px 60px; }
.page-sub { margin: 4px 0 0; color: var(--text-tertiary); font-size: var(--fs-sm); }
.list-toolbar { margin-bottom: 16px; }
.page-empty { padding: 60px 0; }
.kb-sections { display: flex; flex-direction: column; gap: 24px; }
.section-title { font-size: var(--fs-md); font-weight: var(--fw-semibold); color: var(--text-secondary); margin: 0 0 10px; }
.kb-grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(320px, 1fr)); gap: 14px; }
.kb-card {
  display: flex; flex-direction: column; gap: 10px;
  padding: 16px;
  border: var(--hairline-width) solid var(--border-card);
  border-radius: var(--radius-lg);
  background: var(--bg-card);
  box-shadow: var(--shadow-md);
  cursor: pointer;
  transition: transform var(--dur-normal) ease, border-color var(--dur-normal) ease, box-shadow var(--dur-normal) ease;
}
.kb-card:hover { transform: translateY(-2px); border-color: var(--primary); box-shadow: var(--shadow-lg); }
.kb-card.public { border-inline-start: 3px solid var(--warning); }
.kb-name { display: block; font-size: var(--fs-base); font-weight: var(--fw-semibold); color: var(--text-primary); }
.kb-desc {
  display: block; margin-top: 3px; font-size: var(--fs-sm); color: var(--text-tertiary);
  line-height: 1.5; overflow: hidden; text-overflow: ellipsis; display: -webkit-box;
  -webkit-line-clamp: 2; -webkit-box-orient: vertical;
}
.type-tag { flex: none; }
.kb-stats { display: flex; align-items: center; gap: 12px; flex-wrap: wrap; }
.kb-hit-rate { color: var(--text-secondary); font-variant-numeric: tabular-nums; }
.stat { font-size: var(--fs-sm); color: var(--text-secondary); display: inline-flex; align-items: center; gap: 4px; font-variant-numeric: tabular-nums; }
.stat :deep(svg) { font-size: var(--fs-sm); color: var(--text-tertiary); }
.kb-enabled-toggle { gap: 6px; cursor: pointer; user-select: none; }
.kb-footer { display: flex; justify-content: space-between; align-items: center; border-top: var(--hairline-width) solid var(--border-card); padding-top: 10px; }
.kb-time { font-size: var(--fs-xs); color: var(--text-tertiary); }
.footer-actions { display: flex; gap: 2px; }
.editor-form { display: flex; flex-direction: column; gap: 12px; }
@media (max-width: 768px) {
  .kb-page { padding: 20px 16px 48px; }
}

@media (max-width: 640px) {
  .kb-grid { grid-template-columns: 1fr; }
}
</style>
