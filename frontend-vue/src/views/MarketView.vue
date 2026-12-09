<script setup lang="ts">
import { computed, onMounted, onUnmounted, reactive, ref } from 'vue'
import {
  Alert, Button, Drawer, Input, Modal, Pagination, Segmented, Select, TabPane, Tabs, Tag, message,
} from 'ant-design-vue'
import {
  ShopOutlined, ReloadOutlined, SearchOutlined,
} from '@ant-design/icons-vue'
import PageSkeleton from '../components/common/PageSkeleton.vue'
import EmptyState from '../components/common/EmptyState.vue'
import {
  BUILTIN_SOURCE_ID,
  MARKET_KINDS,
  describeMarketError,
  disableMarketItem,
  enableMarketItem,
  getMarketItem,
  installMarketItem,
  listInstalledMarketItems,
  listMarketCatalog,
  marketItemKey,
  marketWarningKey,
  sortSourcesWithBuiltinFirst,
  uninstallMarketItem,
  type MarketInstalledItem,
  type MarketItem,
  type MarketKind,
  type MarketSource,
  type MarketWarning,
} from '../api/market'
import { hasMessage } from '../i18n'

import { useI18n } from 'vue-i18n'
const { t: tr } = useI18n()


const loading = ref(true)
const loadFailed = ref(false)

const sources = ref<MarketSource[]>([])
const items = ref<MarketItem[]>([])
const warnings = ref<MarketWarning[]>([])
const total = ref(0)
const page = ref(1)
const pageSize = ref(12)

const activeSource = ref<string>(BUILTIN_SOURCE_ID)
const activeKind = ref<MarketKind | 'all'>('all')
const searchQuery = ref('')
const tagFilter = ref<string | undefined>(undefined)
const tagOptions = ref<string[]>([])

const installedMap = ref<Map<string, MarketInstalledItem>>(new Map())

const dismissedWarnings = ref<Set<string>>(new Set())

const installingKey = ref('')

const togglingKey = ref('')


const detailOpen = ref(false)
const detailLoading = ref(false)
const detailItem = ref<MarketItem | null>(null)
const detailEnv = reactive<Record<string, string>>({})


const sourceTabs = computed(() =>
  sources.value.map(s => ({
    key: s.id,
    tab: s.id === BUILTIN_SOURCE_ID ? tr('market.source.builtin') : (s.name || s.id),
  })),
)

const kindOptions = computed(() => [
  { label: tr('market.kind.all'), value: 'all' },
  ...MARKET_KINDS.map(k => ({ label: tr(`market.kind.${k}`), value: k })),
])

const tagSelectOptions = computed(() =>
  tagOptions.value.map(tag => ({ label: tag, value: tag })),
)

const activeSourceInfo = computed<MarketSource | undefined>(() =>
  sources.value.find(s => s.id === activeSource.value),
)

const visibleWarnings = computed(() =>
  warnings.value.filter(w => !dismissedWarnings.value.has(marketWarningKey(w))),
)

const isEmpty = computed(() => !loading.value && !loadFailed.value && items.value.length === 0)


async function loadCatalog() {
  loading.value = true
  loadFailed.value = false
  try {
    const res = await listMarketCatalog({
      source: activeSource.value || undefined,
      kind: activeKind.value === 'all' ? undefined : activeKind.value,
      q: searchQuery.value.trim() || undefined,
      tag: tagFilter.value || undefined,
      page: page.value,
      page_size: pageSize.value,
    })
    sources.value = sortSourcesWithBuiltinFirst(res.sources)
    items.value = res.items
    total.value = res.total
    warnings.value = res.warnings

    if (sources.value.length && !sources.value.some(s => s.id === activeSource.value)) {
      activeSource.value = sources.value[0].id
    }

    const nextTags = new Set<string>()
    for (const it of res.items) for (const tag of it.tags ?? []) nextTags.add(tag)
    if (tagFilter.value) nextTags.add(tagFilter.value)
    tagOptions.value = [...nextTags].sort((a, b) => a.localeCompare(b))
  } catch (e) {
    loadFailed.value = true
    items.value = []
    total.value = 0
    message.error(describeMarketError(e, 'catalog'))
  } finally {
    loading.value = false
  }
}

async function loadInstalled() {
  try {
    const list = await listInstalledMarketItems()
    const next = new Map<string, MarketInstalledItem>()
    for (const it of list) next.set(marketItemKey(it), it)
    installedMap.value = next
  } catch {
    installedMap.value = new Map()
  }
}

function refresh() {
  void loadCatalog()
  void loadInstalled()
}

onMounted(() => {
  void loadCatalog()
  void loadInstalled()
})

let searchTimer: ReturnType<typeof setTimeout> | undefined
function onSearch() {
  if (searchTimer) clearTimeout(searchTimer)
  searchTimer = setTimeout(() => {
    page.value = 1
    void loadCatalog()
  }, 300)
}
onUnmounted(() => {
  if (searchTimer) clearTimeout(searchTimer)
})


function onSourceChange(key: string | number) {
  const next = String(key)
  if (next === activeSource.value) return
  activeSource.value = next
  page.value = 1
  dismissedWarnings.value = new Set()
  void loadCatalog()
}

function onKindChange(value: string | number) {
  const next = String(value) as MarketKind | 'all'
  if (next === activeKind.value) return
  activeKind.value = next
  page.value = 1
  void loadCatalog()
}

function onTagChange() {
  page.value = 1
  void loadCatalog()
}

function onPageChange() {
  void loadCatalog()
}

function dismissWarning(w: MarketWarning) {
  const next = new Set(dismissedWarnings.value)
  next.add(marketWarningKey(w))
  dismissedWarnings.value = next
}


function sourceOf(id: string): MarketSource | undefined {
  return sources.value.find(s => s.id === id)
}

function sourceLabel(id: string): string {
  if (id === BUILTIN_SOURCE_ID) return tr('market.source.builtin')
  return sourceOf(id)?.name || id
}

function sourceTypeLabel(id: string): string {
  const type = sourceOf(id)?.type ?? 'user'
  return tr(`market.source.type_${type}`)
}

function isUnsigned(it: MarketItem): boolean {
  return !it.signed && it.source !== BUILTIN_SOURCE_ID
}

function isInstalled(it: { source: string; kind: MarketKind; id: string }): boolean {
  return installedMap.value.has(marketItemKey(it))
}

function installedEnabled(it: { source: string; kind: MarketKind; id: string }): boolean {
  return installedMap.value.get(marketItemKey(it))?.enabled === true
}

function permissionSummary(it: MarketItem): string {
  const parts: string[] = []
  const envKeys = it.requires?.env ?? []
  if (envKeys.length) parts.push(tr('market.permission.env', { keys: envKeys.join(', ') }))
  if (it.requires?.model) parts.push(tr('market.permission.model'))
  if (it.requires?.approval) parts.push(tr('market.permission.approval'))
  if (it.kind === 'mcp') parts.push(tr('market.permission.command'))
  const fs = it.requires?.fs ?? []
  if (fs.length) parts.push(tr('market.permission.fs', { paths: fs.join(', ') }))
  const net = it.requires?.net ?? []
  if (net.length) parts.push(tr('market.permission.net', { hosts: net.join(', ') }))
  if (it.requires?.shell) parts.push(tr('market.permission.shell'))
  if (!parts.length) {
    return it.kind === 'mcp'
      ? tr('market.permission.undeclared')
      : tr('market.permission.none')
  }
  return parts.join(' · ')
}

const REASONS_NEEDING_N = new Set(['unsigned_items', 'items_truncated'])

function warningText(w: MarketWarning): string {
  const source = sourceLabel(w.source)
  const params: Record<string, unknown> = { source }
  const digits = /(\d+)/.exec(w.detail ?? '')
  if (digits) params.n = digits[1]
  if (REASONS_NEEDING_N.has(w.reason) && params.n === undefined) {
    return tr('market.warn.generic', { source })
  }
  const key = `market.warn.${w.reason}`
  return hasMessage(key) ? tr(key, params) : tr('market.warn.generic', { source })
}


function resetDetailEnv() {
  for (const key of Object.keys(detailEnv)) delete detailEnv[key]
}

interface CollectionDocument {
  name?: string
  url?: string
  file_type?: string
}

const collectionDocuments = computed<CollectionDocument[]>(() => {
  const it = detailItem.value
  if (!it || it.kind !== 'knowledge' || it.manifest_url) return []
  const payload = it.payload as { documents?: unknown } | undefined
  const docs = payload?.documents
  if (!Array.isArray(docs)) return []
  return (docs as CollectionDocument[]).filter(d => !!d && (!!d.name || !!d.url))
})

async function openDetail(it: MarketItem) {
  detailItem.value = it
  detailOpen.value = true
  resetDetailEnv()
  for (const key of it.requires?.env ?? []) detailEnv[key] = ''

  detailLoading.value = true
  try {
    const detail = await getMarketItem(it.source, it.id)
    detailItem.value = detail.item
    detailOpen.value = true
    for (const key of detail.item.requires?.env ?? []) {
      if (detailEnv[key] === undefined) detailEnv[key] = ''
    }
  } catch {
  } finally {
    detailLoading.value = false
  }
}

function closeDetail() {
  detailOpen.value = false
  detailItem.value = null
  resetDetailEnv()
}


function askInstall(it: MarketItem) {
  if (it.requires?.env?.length) {
    void openDetail(it)
    return
  }
  confirmInstall(it, {})
}

function confirmInstall(it: MarketItem, env: Record<string, string>) {
  Modal.confirm({
    title: tr('market.install_confirm_title', { name: it.name }),
    content: `${tr('market.install_confirm_hint')}
${tr('market.install_confirm_permissions', { summary: permissionSummary(it) })}`,
    okText: tr('market.install'),
    cancelText: tr('common.cancel'),
    onOk: () => doInstall(it, env),
  })
}

async function doInstall(it: MarketItem, env: Record<string, string>) {
  installingKey.value = marketItemKey(it)
  try {
    const res = await installMarketItem({ source: it.source, kind: it.kind, id: it.id, env })
    await loadInstalled()

    if (res.already_installed) {
      message.info(tr('market.already_installed'))
      return
    }
    message.success(tr('market.install_success', { name: it.name }))
    if (res.enabled === false) message.warning(tr('market.installed_disabled_hint'))
    if (res.requires_approval) message.info(tr('market.detail.requires_approval'))
  } catch (e) {
    message.error(describeMarketError(e, 'install'))
  } finally {
    installingKey.value = ''
  }
}

function askUninstall(it: MarketItem) {
  Modal.confirm({
    title: tr('market.uninstall_confirm_title', { name: it.name }),
    okText: tr('market.uninstall'),
    okButtonProps: { danger: true },
    cancelText: tr('common.cancel'),
    onOk: () => doUninstall(it),
  })
}

async function doUninstall(it: MarketItem) {
  installingKey.value = marketItemKey(it)
  try {
    await uninstallMarketItem(it.source, it.kind, it.id)
    await loadInstalled()
    message.success(tr('market.uninstall_success', { name: it.name }))
  } catch (e) {
    message.error(describeMarketError(e, 'uninstall'))
  } finally {
    installingKey.value = ''
  }
}

function installFromDetail() {
  const it = detailItem.value
  if (!it) return
  confirmInstall(it, { ...detailEnv })
}


function askEnable(it: { source: string; kind: MarketKind; id: string; name: string }) {
  Modal.confirm({
    title: tr('market.enable_confirm_title', { name: it.name }),
    content: tr('market.enable_confirm_hint'),
    okText: tr('market.enable'),
    cancelText: tr('common.cancel'),
    onOk: () => doToggle(it, true),
  })
}

function askDisable(it: { source: string; kind: MarketKind; id: string; name: string }) {
  Modal.confirm({
    title: tr('market.disable_confirm_title', { name: it.name }),
    content: tr('market.disable_confirm_hint'),
    okText: tr('market.disable'),
    okButtonProps: { danger: true },
    cancelText: tr('common.cancel'),
    onOk: () => doToggle(it, false),
  })
}

async function doToggle(
  it: { source: string; kind: MarketKind; id: string; name: string },
  enable: boolean,
) {
  togglingKey.value = marketItemKey(it)
  try {
    if (enable) await enableMarketItem(it.source, it.kind, it.id)
    else await disableMarketItem(it.source, it.kind, it.id)
    await loadInstalled()
    message.success(
      tr(enable ? 'market.enable_success' : 'market.disable_success', { name: it.name }),
    )
  } catch (e) {
    message.error(describeMarketError(e, enable ? 'enable' : 'disable'))
  } finally {
    togglingKey.value = ''
  }
}
</script>

<template>
  <div class="market-view">
    <div class="page-header">
      <div class="header-text">
        <h2 class="page-title">
          {{ $t('market.title') }}
        </h2>
        <p class="page-subtitle">
          {{ $t('market.subtitle') }}
        </p>
      </div>
      <Button
        :loading="loading"
        @click="refresh"
      >
        <template #icon>
          <ReloadOutlined />
        </template>
        {{ $t('common.refresh') }}
      </Button>
    </div>

    <div
      v-if="visibleWarnings.length"
      class="market-warnings"
    >
      <Alert
        v-for="w in visibleWarnings"
        :key="marketWarningKey(w)"
        type="warning"
        show-icon
        closable
        :message="warningText(w)"
        @close="dismissWarning(w)"
      />
    </div>

    <Tabs
      v-if="sourceTabs.length"
      :active-key="activeSource"
      class="source-tabs"
      @change="onSourceChange(($event as any))"
    >
      <TabPane
        v-for="s in sourceTabs"
        :key="s.key"
        :tab="s.tab"
      />
    </Tabs>

    <div
      v-if="activeSourceInfo"
      class="source-status"
    >
      <Tag
        v-if="!activeSourceInfo.enabled"
        color="default"
      >
        {{ $t('market.source.disabled_source') }}
      </Tag>
      <Tag
        v-if="activeSourceInfo.last_error"
        color="error"
      >
        {{ $t('market.source.error_source') }}
      </Tag>
      <Tag
        v-if="activeSourceInfo.stale"
        color="warning"
      >
        {{ $t('market.source.stale_source') }}
      </Tag>
      <Tag>{{ $t('market.source.count', { n: activeSourceInfo.count }) }}</Tag>
    </div>

    <div class="market-toolbar">
      <Segmented
        :value="activeKind"
        :options="kindOptions"
        @change="onKindChange(($event as any))"
      />
      <div class="toolbar-right">
        <Input
          v-model:value="searchQuery"
          allow-clear
          class="search-input"
          :placeholder="$t('market.search_placeholder')"
          @change="onSearch"
        >
          <template #prefix>
            <SearchOutlined />
          </template>
        </Input>
        <Select
          v-model:value="tagFilter"
          allow-clear
          class="tag-filter"
          :options="tagSelectOptions"
          :placeholder="$t('common.tag')"
          @change="onTagChange"
        />
      </div>
    </div>

    <PageSkeleton
      v-if="loading"
      variant="cards"
      :columns="3"
      :rows="4"
      :header="false"
    />
    <EmptyState
      v-else-if="loadFailed"
      size="page"
      :icon="ShopOutlined"
      :description="$t('market.load_failed')"
      :hint="$t('market.load_failed_hint')"
    >
      <Button
        type="primary"
        @click="refresh"
      >
        {{ $t('common.retry') }}
      </Button>
    </EmptyState>
    <EmptyState
      v-else-if="isEmpty"
      size="page"
      :icon="ShopOutlined"
      :description="$t('market.empty.title')"
      :hint="$t('market.empty.hint')"
    />

    <div
      v-else
      class="market-grid stagger-in"
    >
      <div
        v-for="it in items"
        :key="marketItemKey(it)"
        class="market-card"
        role="button"
        tabindex="0"
        data-testid="market-card"
        @click="openDetail(it)"
        @keydown.enter.prevent="openDetail(it)"
        @keydown.space.prevent="openDetail(it)"
      >
        <div class="card-top">
          <span class="card-name">{{ it.name }}</span>
          <Tag
            v-if="it.version"
            class="version-tag"
          >
            v{{ it.version }}
          </Tag>
        </div>

        <p class="card-desc">
          {{ it.description || $t('market.detail.no_description') }}
        </p>

        <div
          v-if="it.tags?.length"
          class="card-meta"
        >
          <Tag
            v-for="tag in (it.tags || []).slice(0, 3)"
            :key="tag"
          >
            {{ tag }}
          </Tag>
        </div>

        <div class="card-source">
          <Tag color="blue">
            {{ sourceLabel(it.source) }}
          </Tag>
          <Tag>{{ sourceTypeLabel(it.source) }}</Tag>
          <Tag
            v-if="isUnsigned(it)"
            color="warning"
            data-testid="market-unsigned-badge"
          >
            {{ $t('market.unsigned_badge') }}
          </Tag>
          <Tag
            v-if="isInstalled(it)"
            :color="installedEnabled(it) ? 'green' : 'default'"
          >
            {{ installedEnabled(it) ? $t('market.installed_badge') : $t('market.installed_disabled_badge') }}
          </Tag>
        </div>

        <p
          v-if="isUnsigned(it)"
          class="unsigned-hint"
        >
          {{ $t('market.unsigned_hint') }}
        </p>

        <p
          v-if="isInstalled(it) && !installedEnabled(it)"
          class="quarantine-hint"
          data-testid="market-quarantine-hint"
        >
          {{ $t('market.quarantine_hint') }}
        </p>

        <div class="card-actions">
          <Button
            type="text"
            size="small"
            @click.stop="openDetail(it)"
          >
            {{ $t('common.view_details') }}
          </Button>
          <Button
            v-if="!isInstalled(it)"
            type="primary"
            size="small"
            data-testid="market-install"
            :loading="installingKey === marketItemKey(it)"
            @click.stop="askInstall(it)"
          >
            {{ $t('market.install') }}
          </Button>
          <template v-else>
            <Button
              v-if="!installedEnabled(it)"
              type="primary"
              size="small"
              data-testid="market-enable"
              :loading="togglingKey === marketItemKey(it)"
              @click.stop="askEnable(it)"
            >
              {{ $t('market.enable') }}
            </Button>
            <Button
              v-else
              size="small"
              data-testid="market-disable"
              :loading="togglingKey === marketItemKey(it)"
              @click.stop="askDisable(it)"
            >
              {{ $t('market.disable') }}
            </Button>
            <Button
              danger
              size="small"
              data-testid="market-uninstall"
              :loading="installingKey === marketItemKey(it)"
              @click.stop="askUninstall(it)"
            >
              {{ $t('market.uninstall') }}
            </Button>
          </template>
        </div>
      </div>
    </div>

    <div
      v-if="!loading && total > pageSize"
      class="market-pagination"
    >
      <Pagination
        v-model:current="page"
        v-model:page-size="pageSize"
        :total="total"
        :page-size-options="['12', '24', '48']"
        show-size-changer
        @change="onPageChange"
      />
    </div>

    <Drawer
      :open="detailOpen"
      :width="420"
      :title="$t('market.detail.title')"
      @close="closeDetail"
    >
      <div
        v-if="detailItem"
        class="detail-body"
      >
        <div class="detail-head">
          <div class="card-top">
            <span class="detail-name">{{ detailItem.name }}</span>
            <Tag v-if="detailItem.version">
              v{{ detailItem.version }}
            </Tag>
          </div>
          <div class="card-source">
            <Tag color="blue">
              {{ sourceLabel(detailItem.source) }}
            </Tag>
            <Tag>{{ sourceTypeLabel(detailItem.source) }}</Tag>
            <Tag
              v-if="isUnsigned(detailItem)"
              color="warning"
            >
              {{ $t('market.unsigned_badge') }}
            </Tag>
          </div>
          <p
            v-if="isUnsigned(detailItem)"
            class="unsigned-hint"
          >
            {{ $t('market.unsigned_hint') }}
          </p>
          <p class="detail-desc">
            {{ detailItem.description || $t('market.detail.no_description') }}
          </p>
        </div>

        <div class="detail-section">
          <div
            v-if="detailItem.author"
            class="detail-row"
          >
            <span class="detail-label">{{ $t('market.detail.author') }}</span>
            <span class="detail-value">{{ detailItem.author }}</span>
          </div>
          <div
            v-if="detailItem.tags?.length"
            class="detail-row"
          >
            <span class="detail-label">{{ $t('common.tag') }}</span>
            <span class="detail-value">
              <Tag
                v-for="tag in detailItem.tags"
                :key="tag"
                class="detail-tag"
              >
                {{ tag }}
              </Tag>
            </span>
          </div>
          <div
            v-if="detailItem.homepage"
            class="detail-row"
          >
            <span class="detail-label">{{ $t('market.detail.homepage') }}</span>
            <a
              class="detail-value"
              :href="detailItem.homepage"
              target="_blank"
              rel="noopener noreferrer"
            >{{ detailItem.homepage }}</a>
          </div>
          <div
            v-if="detailItem.manifest_url"
            class="detail-row"
          >
            <span class="detail-label">{{ $t('market.detail.manifest_url') }}</span>
            <a
              class="detail-value"
              :href="detailItem.manifest_url"
              target="_blank"
              rel="noopener noreferrer"
            >{{ detailItem.manifest_url }}</a>
          </div>
        </div>

        <div
          v-if="collectionDocuments.length"
          class="detail-section"
        >
          <span class="detail-label">
            {{ $t('market.detail.collection_documents', { n: collectionDocuments.length }) }}
          </span>
          <ol class="collection-list">
            <li
              v-for="(doc, i) in collectionDocuments"
              :key="`${i}-${doc.url}`"
              class="collection-item"
            >
              <span class="collection-name">{{ doc.name || doc.url }}</span>
              <a
                v-if="doc.url"
                class="collection-url"
                :href="doc.url"
                target="_blank"
                rel="noopener noreferrer"
              >{{ doc.url }}</a>
            </li>
          </ol>
          <p class="collection-hint">
            {{ $t('market.detail.collection_hint') }}
          </p>
        </div>


        <div
          v-if="detailItem.requires?.model || detailItem.requires?.approval"
          class="detail-section"
        >
          <Alert
            v-if="detailItem.requires?.model"
            type="info"
            show-icon
            :message="$t('market.detail.requires_model')"
          />
          <Alert
            v-if="detailItem.requires?.approval"
            type="info"
            show-icon
            :message="$t('market.detail.requires_approval')"
          />
        </div>

        <div
          v-if="detailItem.requires?.env?.length"
          class="detail-section"
        >
          <span class="detail-label">{{ $t('market.detail.requires_env') }}</span>
          <div
            v-for="key in detailItem.requires.env"
            :key="key"
            class="env-field"
          >
            <span class="env-key">{{ key }}</span>
            <Input
              v-model:value="detailEnv[key]"
              :placeholder="key"
              autocomplete="off"
            />
          </div>
          <p class="env-hint">
            {{ $t('market.detail.requires_env_hint') }}
          </p>
        </div>

        <div
          class="detail-section"
          data-testid="market-detail-permissions"
        >
          <span class="detail-label">{{ $t('market.detail.permissions_label') }}</span>
          <p class="detail-value">
            {{ sourceLabel(detailItem.source) }} · {{ sourceTypeLabel(detailItem.source) }}
          </p>
          <p class="detail-value">
            {{ permissionSummary(detailItem) }}
          </p>
          <p
            v-if="isInstalled(detailItem)"
            class="detail-value"
          >
            {{ installedEnabled(detailItem) ? $t('market.installed_badge') : $t('market.installed_disabled_hint') }}
          </p>
        </div>

        <div class="detail-actions">
          <Button @click="closeDetail">
            {{ $t('common.close') }}
          </Button>
          <Button
            v-if="!isInstalled(detailItem)"
            type="primary"
            :loading="installingKey === marketItemKey(detailItem)"
            @click="installFromDetail"
          >
            {{ $t('market.install') }}
          </Button>
          <template v-else>
            <Button
              v-if="!installedEnabled(detailItem)"
              type="primary"
              data-testid="market-detail-enable"
              :loading="togglingKey === marketItemKey(detailItem)"
              @click="askEnable(detailItem)"
            >
              {{ $t('market.enable') }}
            </Button>
            <Button
              v-else
              data-testid="market-detail-disable"
              :loading="togglingKey === marketItemKey(detailItem)"
              @click="askDisable(detailItem)"
            >
              {{ $t('market.disable') }}
            </Button>
            <Button
              danger
              :loading="installingKey === marketItemKey(detailItem)"
              @click="askUninstall(detailItem)"
            >
              {{ $t('market.uninstall') }}
            </Button>
          </template>
        </div>
      </div>
      <PageSkeleton
        v-else-if="detailLoading"
        variant="detail"
        :header="false"
      />
    </Drawer>
  </div>
</template>

<style scoped>
.market-view {
  display: flex;
  flex-direction: column;
  gap: 14px;
  max-width: 1080px;
  margin: 0 auto;
  padding: 28px 24px 60px;
}

.header-text { min-width: 0; }
.page-subtitle {
  margin: 4px 0 0;
  font-size: var(--fs-xs);
  color: var(--text-tertiary);
  line-height: 1.5;
}

.market-warnings {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.source-status {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}

.market-toolbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
}
.toolbar-right {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}
.search-input { width: 240px; }
.tag-filter { min-width: 140px; }

.market-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(280px, 1fr));
  gap: 12px;
}

.market-card {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 16px;
  border: var(--hairline-width) solid var(--border-card);
  border-radius: var(--radius-lg);
  background: var(--bg-card);
  box-shadow: var(--shadow-md);
  cursor: pointer;
  transition:
    transform var(--dur-normal) ease,
    border-color var(--dur-normal) ease,
    box-shadow var(--dur-normal) ease;
}
.market-card:hover {
  transform: translateY(-2px);
  border-color: var(--primary);
  box-shadow: var(--shadow-lg);
}
.market-card:focus-visible {
  outline: var(--focus-ring-width) solid var(--focus-ring-color);
  outline-offset: var(--focus-ring-offset);
}

.card-top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
  min-width: 0;
}
.card-name {
  font-size: var(--fs-base);
  font-weight: var(--fw-semibold);
  color: var(--text-primary);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
.version-tag { flex: none; }

.card-desc {
  margin: 0;
  font-size: var(--fs-xs);
  color: var(--text-tertiary);
  line-height: 1.5;
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  overflow: hidden;
}

.card-meta,
.card-source {
  display: flex;
  flex-wrap: wrap;
  gap: 4px;
}

.unsigned-hint {
  margin: 0;
  font-size: var(--fs-xs);
  color: var(--warning);
  line-height: 1.5;
}

.quarantine-hint {
  margin: 0;
  font-size: var(--fs-xs);
  color: var(--text-secondary, var(--text-3));
  line-height: 1.5;
}

.card-actions {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 4px;
  margin-top: auto;
  flex-wrap: wrap;
}

.market-pagination {
  display: flex;
  justify-content: flex-end;
}

.detail-body {
  display: flex;
  flex-direction: column;
  gap: 12px;
}
.detail-head {
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.detail-name {
  font-size: var(--fs-md);
  font-weight: var(--fw-semibold);
  color: var(--text-primary);
}
.detail-desc {
  margin: 0;
  font-size: var(--fs-sm);
  color: var(--text-secondary);
  line-height: 1.6;
  white-space: pre-wrap;
}
.detail-section {
  display: flex;
  flex-direction: column;
  gap: 6px;
  border-top: var(--hairline-width) solid var(--border);
  padding-top: 12px;
}
.detail-row {
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.detail-label {
  font-size: var(--fs-xs);
  color: var(--text-tertiary);
  font-weight: var(--fw-medium);
}
.detail-value {
  font-size: var(--fs-sm);
  color: var(--text-primary);
  word-break: break-word;
}
.detail-tag { margin-inline-end: 4px; }

.collection-list {
  margin: 0;
  padding-inline-start: 18px;
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.collection-item {
  font-size: var(--fs-sm);
  color: var(--text-primary);
  word-break: break-word;
}
.collection-name { display: block; }
.collection-url {
  display: block;
  font-size: var(--fs-xs);
  color: var(--text-tertiary);
  word-break: break-all;
}
.collection-hint {
  margin: 0;
  font-size: var(--fs-xs);
  color: var(--text-tertiary);
  line-height: 1.5;
}

.env-field {
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.env-key {
  font-size: var(--fs-xs);
  font-family: var(--font-mono, monospace);
  color: var(--text-secondary);
}
.env-hint {
  margin: 0;
  font-size: var(--fs-xs);
  color: var(--text-tertiary);
  line-height: 1.5;
}

.detail-actions {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
  margin-top: 8px;
}

@media (max-width: 768px) {
  .market-view { padding: 20px 16px 48px; }
  .market-toolbar { flex-direction: column; align-items: stretch; }
  .toolbar-right { width: 100%; }
  .search-input { width: 100%; }
  .tag-filter { min-width: 0; flex: 1; }
}

@media (max-width: 640px) {
  .market-grid { grid-template-columns: 1fr; }
}
</style>
