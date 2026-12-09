<script setup lang="ts">
import { ref, computed, onMounted } from 'vue'
import dayjs from 'dayjs'
import { Card, Spin, Radio, Table, Button, InputNumber, Modal, Tag, message } from 'ant-design-vue'
import { useRouter } from 'vue-router'
import EmptyState from '../components/common/EmptyState.vue'
import PageSkeleton from '../components/common/PageSkeleton.vue'
import { errorMessageText } from '../utils/apiError'
import {
  CreditCardOutlined, ThunderboltOutlined, BarChartOutlined, MoneyCollectOutlined,
} from '@ant-design/icons-vue'
import { api } from '../api'
import { getRoutingSuggestions, type RoutingSuggestions } from '../api/usage'

import { useI18n } from 'vue-i18n'

const { t } = useI18n()
const router = useRouter()


interface DailyUsage {
  day: string
  tx_count: number
  credits_spent: number
  credits_added: number
  input_tokens?: number
  output_tokens?: number
  cached_tokens?: number
  zero_token_events?: number
  unpriced_calls?: number
  price_missing?: boolean
}

interface BreakdownRow {
  bucket: string
  provider?: string
  provider_missing?: boolean
  event_count: number
  input_tokens: number
  output_tokens: number
  cached_tokens: number
  cost_cents: number
  priced_calls?: number
  unpriced_calls?: number
  price_missing?: boolean
}

interface BreakdownDisplayRow extends BreakdownRow {
  label: string
  provider_display: string
  cost_display: string
  cost_tooltip?: string
}

interface UsageData {
  daily: DailyUsage[]
  total_spent?: number
  period_days: number
  group_by?: UsageGroup
  breakdown?: BreakdownRow[]
  total_input?: number
  total_output?: number
  total_cached?: number
  total_cost?: number
  total_calls?: number
  zero_token_events?: number
  total_unpriced_calls?: number
  total_priced_calls?: number
  price_missing?: boolean
  truncated?: boolean
  total_buckets?: number
  limit?: number
  provider_missing_models?: number
  provider_missing_model_list?: string[]
  provider_backfill_url?: string
  zero_token_breakdown?: ZeroTokenBreakdown
}

interface ZeroTokenBreakdown {
  total: number
  failed: number
  aborted: number
  upstream_no_usage: number
  unknown: number
  basis?: string
}

interface ProviderBackfillPreview {
  dry_run: boolean
  period_days: number
  candidates: { model: string; provider: string; rows: number }[]
  unresolved: { model: string; rows: number }[]
  would_update_rows?: number
  updated_rows?: number
  updated_models?: number
  truncated?: boolean
}

interface PriceCoverageUnpriced {
  model: string
  provider?: string
  calls: number
  token_calls: number
  input_tokens: number
  output_tokens: number
  last_seen: string
}

interface PriceCoverage {
  period_days: number
  total_models: number
  priced_models: number
  unpriced_models: number
  coverage: number
  unpriced: PriceCoverageUnpriced[]
  prices_entry_url?: string
}

interface PriceSourceStatus {
  source: string
  parser: string
  provider: string
  url_host: string
  status: string
  rows: number
  duration_ms: number
  error: string
  checked_at: string
  age_seconds: number
  stale: boolean
}

interface PriceSourceReport {
  sources: PriceSourceStatus[]
  summary: {
    total: number
    ok: number
    empty: number
    failed: number
    stale: boolean
    stale_count: number
    rows_total: number
    last_run_at: string
  }
}

type UsageGroup = 'day' | 'model' | 'session'
type UsageRange = '7d' | '30d' | '90d'


const usage = ref<UsageData | null>(null)

const usageGroup = ref<UsageGroup>('day')
const usageRange = ref<UsageRange>('30d')
const usageLoading = ref(false)
const breakdownPage = ref(1)
const BREAKDOWN_PAGE_SIZE = 10

const GROUP_OPTIONS = computed<{ label: string; value: UsageGroup }[]>(() => [
  { label: t('billing.usage_group_day'), value: 'day' },
  { label: t('billing.usage_group_model'), value: 'model' },
  { label: t('billing.usage_group_session'), value: 'session' },
])

const RANGE_OPTIONS: { label: string; value: UsageRange; days: number }[] = [
  { label: t('billing.usage_range_days', { n: 7 }), value: '7d', days: 7 },
  { label: t('billing.usage_range_days', { n: 30 }), value: '30d', days: 30 },
  { label: t('billing.usage_range_days', { n: 90 }), value: '90d', days: 90 },
]

const rangeDays = computed(() =>
  usage.value?.period_days
  ?? RANGE_OPTIONS.find(o => o.value === usageRange.value)?.days
  ?? 30,
)

const loading = ref(true)
const routing = ref<RoutingSuggestions | null>(null)

const coverage = ref<PriceCoverage | null>(null)

const priceSources = ref<PriceSourceReport | null>(null)

function priceSourceLabel(status: string): string {
  if (status === 'ok') return t('billing.price_sources_status_ok')
  if (status === 'empty') return t('billing.price_sources_status_empty')
  return t('billing.price_sources_status_failed')
}

function priceSourceColor(status: string): string {
  if (status === 'ok') return 'green'
  if (status === 'empty') return 'orange'
  return 'red'
}

const coveragePercent = computed(() => {
  if (!coverage.value || coverage.value.total_models <= 0) return ''
  return `${Math.round((coverage.value.coverage ?? 0) * 100)}%`
})

const priceDialogOpen = ref(false)
const priceModel = ref('')
const priceInput = ref<number>(0)
const priceOutput = ref<number>(0)
const priceSaving = ref(false)

function openPriceDialog(model: string) {
  priceModel.value = model
  priceInput.value = 0
  priceOutput.value = 0
  priceDialogOpen.value = true
}

async function savePrice() {
  const model = priceModel.value
  if (!model || priceSaving.value) return
  const input = Number(priceInput.value ?? 0)
  const output = Number(priceOutput.value ?? 0)
  if (!(input > 0) && !(output > 0)) {
    message.error(t('billing.price_dialog_zero'))
    return
  }
  priceSaving.value = true
  try {
    await api.put(`/v1/admin/model-prices/${encodeURIComponent(model)}`, {
      input_per_1k: input,
      output_per_1k: output,
      currency: 'USD',
    })
    message.success(t('billing.price_dialog_saved', { model }))
    priceDialogOpen.value = false
    await Promise.all([loadCoverage(), loadUsage()])
  } catch (error) {
    message.error(errorMessageText(error, t('errors.failed_to_load')))
  } finally {
    priceSaving.value = false
  }
}


const todaySpent = computed(() => {
  if (!usage.value?.daily?.length) return 0
  const today = dayjs().format('YYYY-MM-DD')
  return usage.value.daily.find(d => d.day === today)?.credits_spent ?? 0
})

const chartData = computed(() => {
  const daily = [...(usage.value?.daily ?? [])].reverse()
  return daily.map(d => ({
    day: d.day,
    label: dayjs(d.day).format('MM-DD'),
    spent: d.credits_spent,
  }))
})

const chartMax = computed(() => Math.max(1, ...chartData.value.map(d => d.spent)))

const isDayGroup = computed(() => usageGroup.value === 'day')

const hasLegacyZeroTokenRows = computed(() =>
  (usage.value?.zero_token_events ?? 0) > 0
  && !usage.value?.zero_token_breakdown,
)

const totalTokens = computed(() =>
  (usage.value?.total_input ?? 0) + (usage.value?.total_output ?? 0),
)

const hasUnpricedCalls = computed(() => (usage.value?.total_unpriced_calls ?? 0) > 0)

const zeroTokenRows = computed(() => {
  const breakdown = usage.value?.zero_token_breakdown
  if (!breakdown || breakdown.total <= 0) return []
  const rows = [
    {
      key: 'failed',
      count: breakdown.failed ?? 0,
      label: t('billing.zero_token_failed', { n: breakdown.failed ?? 0 }),
      desc: t('billing.zero_token_failed_desc'),
    },
    {
      key: 'aborted',
      count: breakdown.aborted ?? 0,
      label: t('billing.zero_token_aborted', { n: breakdown.aborted ?? 0 }),
      desc: t('billing.zero_token_aborted_desc'),
    },
    {
      key: 'upstream_no_usage',
      count: breakdown.upstream_no_usage ?? 0,
      label: t('billing.zero_token_upstream_no_usage', { n: breakdown.upstream_no_usage ?? 0 }),
      desc: t('billing.zero_token_upstream_no_usage_desc'),
    },
    {
      key: 'unknown',
      count: breakdown.unknown ?? 0,
      label: t('billing.zero_token_unknown', { n: breakdown.unknown ?? 0 }),
      desc: t('billing.zero_token_unknown_desc'),
    },
  ]
  return rows.filter(row => row.count > 0)
})

const providerMissingList = computed(() => usage.value?.provider_missing_model_list ?? [])

const providerBackfillUrl = computed(
  () => usage.value?.provider_backfill_url || '/v1/billing/backfill-provider',
)

function costCell(row: BreakdownRow): { cost_display: string; cost_tooltip?: string } {
  const unpriced = Number(row.unpriced_calls ?? 0)
  const priced = Number(
    row.priced_calls ?? (unpriced > 0 ? 0 : row.event_count ?? 0),
  )
  if (unpriced > 0 && priced === 0) {
    return { cost_display: '—', cost_tooltip: t('billing.usage_price_missing_tooltip') }
  }
  if (unpriced > 0) {
    return {
      cost_display: String(row.cost_cents ?? 0),
      cost_tooltip: t('billing.usage_price_partial_tooltip', {
        n: unpriced,
        cost: row.cost_cents ?? 0,
      }),
    }
  }
  return { cost_display: String(row.cost_cents ?? 0) }
}

const breakdownRows = computed<BreakdownDisplayRow[]>(() =>
  (usage.value?.breakdown ?? []).map(row => ({
    ...row,
    label: row.bucket === 'unknown'
      ? t('billing.usage_unknown_bucket')
      : row.bucket,
    provider_display: row.provider && row.provider !== ''
      ? row.provider
      : (row.provider_missing ? '—' : ''),
    ...costCell(row),
  })),
)

const breakdownColumns = computed(() => {
  const first = {
    day: { title: t('billing.usage_col_day'), key: 'label', dataIndex: 'label', width: 160 },
    model: { title: t('billing.usage_col_model'), key: 'label', dataIndex: 'label', width: 240 },
    session: { title: t('billing.usage_col_session'), key: 'label', dataIndex: 'label', width: 240 },
  }[usageGroup.value]
  const providerColumn = usageGroup.value === 'model'
    ? [{
        title: t('billing.usage_col_provider'),
        key: 'provider',
        dataIndex: 'provider_display',
        width: 140,
        customCell: (record: BreakdownDisplayRow) => (
          record.provider_missing ? { title: t('billing.usage_provider_missing_tooltip') } : {}
        ),
      }]
    : []
  return [
    first,
    ...providerColumn,
    { title: t('billing.usage_col_events'), key: 'event_count', dataIndex: 'event_count', width: 100, align: 'right' as const },
    { title: t('billing.usage_col_input_tokens'), key: 'input_tokens', dataIndex: 'input_tokens', width: 130, align: 'right' as const },
    { title: t('billing.usage_col_output_tokens'), key: 'output_tokens', dataIndex: 'output_tokens', width: 130, align: 'right' as const },
    { title: t('billing.usage_col_cached_tokens'), key: 'cached_tokens', dataIndex: 'cached_tokens', width: 130, align: 'right' as const },
    {
      title: t('billing.usage_col_cost'),
      key: 'cost_cents',
      dataIndex: 'cost_display',
      width: 130,
      align: 'right' as const,
      customCell: (record: BreakdownDisplayRow) => (
        record.cost_tooltip ? { title: record.cost_tooltip } : {}
      ),
    },
  ]
})


onMounted(async () => {
  await Promise.all([loadUsage(true), loadCoverage(), loadRouting()])
})

function usageParams(): Record<string, string> {
  return { groupBy: usageGroup.value, range: usageRange.value }
}

async function loadUsage(initial = false) {
  try {
    if (initial) loading.value = true
    else usageLoading.value = true
    const resp = await api.get('/v1/billing/usage', { params: usageParams() })
    usage.value = (resp.data?.data as UsageData | undefined) ?? null
    breakdownPage.value = 1
  } catch (error) {
    message.error(errorMessageText(error, t('errors.failed_to_load')))
  } finally {
    loading.value = false
    usageLoading.value = false
  }
}

function onUsageQueryChange() {
  void loadUsage()
  void loadRouting()
}

async function loadRouting() {
  try {
    routing.value = await getRoutingSuggestions(usageRange.value)
  } catch {
    routing.value = null
  }
}

async function loadCoverage() {
  try {
    const resp = await api.get('/v1/admin/billing/price-coverage')
    const data = resp.data?.data as PriceCoverage | undefined
    coverage.value = data && typeof data.total_models === 'number' ? data : null
  } catch {
    coverage.value = null
  }
  await loadPriceSources()
}

async function loadPriceSources() {
  try {
    const resp = await api.get('/v1/admin/billing/price-sources')
    const data = resp.data?.data as PriceSourceReport | undefined
    priceSources.value = data && Array.isArray(data.sources) && data.summary ? data : null
  } catch {
    priceSources.value = null
  }
}


const exporting = ref(false)

async function exportUsageCSV() {
  if (exporting.value) return
  exporting.value = true
  try {
    const resp = await api.get('/v1/billing/usage/export.csv', {
      params: { days: String(rangeDays.value), group: usageGroup.value },
      responseType: 'blob',
    })
    const blob = resp.data instanceof Blob
      ? resp.data
      : new Blob([resp.data as string], { type: 'text/csv;charset=utf-8' })
    const url = URL.createObjectURL(blob)
    const anchor = document.createElement('a')
    anchor.href = url
    anchor.download = `chiron-usage-${usageGroup.value}-${rangeDays.value}d-${dayjs().format('YYYYMMDD')}.csv`
    document.body.appendChild(anchor)
    anchor.click()
    document.body.removeChild(anchor)
    URL.revokeObjectURL(url)
    message.success(t('billing.usage_export_started', { days: rangeDays.value }))
  } catch (error) {
    message.error(errorMessageText(error, t('billing.usage_export_failed')))
  } finally {
    exporting.value = false
  }
}


const backfillOpen = ref(false)
const backfillLoading = ref(false)
const backfillApplying = ref(false)
const backfillPreview = ref<ProviderBackfillPreview | null>(null)

async function startProviderBackfill() {
  if (backfillLoading.value) return
  backfillLoading.value = true
  try {
    const resp = await api.post(providerBackfillUrl.value, {
      dry_run: true,
      days: rangeDays.value,
    })
    backfillPreview.value = (resp.data?.data as ProviderBackfillPreview | undefined) ?? null
    backfillOpen.value = true
  } catch (error) {
    message.error(errorMessageText(error, t('billing.provider_backfill_failed')))
  } finally {
    backfillLoading.value = false
  }
}

async function confirmProviderBackfill() {
  if (backfillApplying.value) return
  backfillApplying.value = true
  try {
    const resp = await api.post(providerBackfillUrl.value, {
      dry_run: false,
      days: rangeDays.value,
    })
    const result = (resp.data?.data as ProviderBackfillPreview | undefined) ?? null
    message.success(t('billing.provider_backfill_done', {
      rows: result?.updated_rows ?? 0,
      models: result?.updated_models ?? 0,
    }))
    backfillOpen.value = false
    await loadUsage()
  } catch (error) {
    message.error(errorMessageText(error, t('billing.provider_backfill_failed')))
  } finally {
    backfillApplying.value = false
  }
}
</script>

<template>
  <div class="billing-container">
    <div class="billing-header">
      <CreditCardOutlined style="font-size: var(--fs-3xl); color: var(--warning)" />
      <h1>{{ $t('billing.billing_management') }}</h1>
      <Button
        class="billing-header-action"
        size="small"
        @click="router.push('/billing/prices')"
      >
        {{ $t('billing.prices_title') }}
      </Button>
    </div>

    <div
      v-if="loading"
      class="loading-state"
    >
      <PageSkeleton
        variant="cards"
        :columns="1"
      />
    </div>

    <template v-else>
      <Card class="usage-card">
        <template #title>
          <BarChartOutlined />{{ $t('common.used_in_the_last_n_days', { n: rangeDays }) }}
        </template>
        <div class="usage-stats">
          <template v-if="isDayGroup">
            <div class="stat-item">
              <span class="stat-label">{{ $t('common.consumed_today') }}</span>
              <span class="stat-value stat-spent">{{ todaySpent }}</span>
            </div>
            <div class="stat-item">
              <span class="stat-label">{{ $t('common.total_consumed') }}</span>
              <span class="stat-value stat-spent">{{ usage?.total_spent ?? 0 }}</span>
            </div>
            <div class="stat-item">
              <span class="stat-label">{{ $t('billing.usage_col_input_tokens') }}</span>
              <span class="stat-value">{{ usage?.total_input ?? 0 }}</span>
            </div>
            <div class="stat-item">
              <span class="stat-label">{{ $t('billing.usage_col_output_tokens') }}</span>
              <span class="stat-value">{{ usage?.total_output ?? 0 }}</span>
            </div>
            <div class="stat-item">
              <span class="stat-label">{{ $t('billing.usage_col_cached_tokens') }}</span>
              <span class="stat-value">{{ usage?.total_cached ?? 0 }}</span>
            </div>
            <div class="stat-item">
              <span class="stat-label">{{ $t('billing.usage_col_events') }}</span>
              <span class="stat-value">{{ usage?.total_calls ?? 0 }}</span>
            </div>
          </template>
          <template v-else>
            <div class="stat-item">
              <span class="stat-label">{{ $t('billing.usage_col_input_tokens') }}</span>
              <span class="stat-value">{{ usage?.total_input ?? 0 }}</span>
            </div>
            <div class="stat-item">
              <span class="stat-label">{{ $t('billing.usage_col_output_tokens') }}</span>
              <span class="stat-value">{{ usage?.total_output ?? 0 }}</span>
            </div>
            <div class="stat-item">
              <span class="stat-label">{{ $t('billing.usage_col_cached_tokens') }}</span>
              <span class="stat-value">{{ usage?.total_cached ?? 0 }}</span>
            </div>
            <div class="stat-item">
              <span class="stat-label">{{ $t('billing.usage_col_cost') }}</span>
              <span class="stat-value stat-spent">{{ usage?.total_cost ?? 0 }}</span>
            </div>
            <div class="stat-item">
              <span class="stat-label">{{ $t('billing.usage_col_events') }}</span>
              <span class="stat-value">{{ usage?.total_calls ?? 0 }}</span>
            </div>
          </template>
        </div>
        <div class="breakdown-hint">
          {{ $t('billing.usage_count_basis', { rows: usage?.total_calls ?? 0, tokens: totalTokens }) }}
        </div>
        <div
          v-if="hasLegacyZeroTokenRows"
          class="breakdown-hint breakdown-truncated"
        >
          {{ $t('billing.usage_legacy_no_tokens', { n: usage?.zero_token_events ?? 0 }) }}
        </div>
        <div
          v-if="hasUnpricedCalls"
          class="breakdown-hint breakdown-unpriced"
        >
          {{ $t('billing.usage_price_partial', { n: usage?.total_unpriced_calls ?? 0 }) }}
        </div>
        <div
          v-if="zeroTokenRows.length"
          class="zero-token-block"
        >
          <div class="breakdown-hint zero-token-hint">
            {{ $t('billing.zero_token_hint', { n: usage?.zero_token_breakdown?.total ?? 0 }) }}
          </div>
          <ul class="zero-token-list">
            <li
              v-for="row in zeroTokenRows"
              :key="row.key"
              class="zero-token-item"
            >
              <span
                class="zero-token-label"
                :class="`zero-token-${row.key}`"
              >{{ row.label }}</span>
              <span class="zero-token-desc">{{ row.desc }}</span>
            </li>
          </ul>
        </div>
      </Card>

      <Card
        v-if="routing && routing.suggestions.length"
        class="routing-card"
      >
        <template #title>
          <ThunderboltOutlined /> {{ $t('billing.routing_title') }}
        </template>
        <p class="routing-note">
          {{ $t('billing.routing_note', { n: routing.period_days }) }}
        </p>
        <ul class="routing-list">
          <li
            v-for="s in routing.suggestions"
            :key="`${s.model}-${s.suggested_model}`"
            class="routing-item"
          >
            <div class="routing-main">
              <span class="routing-model">{{ s.model }}</span>
              <span class="routing-arrow">→</span>
              <span class="routing-model routing-target">{{ s.suggested_model }}</span>
              <Tag :color="s.confidence === 'high' ? 'green' : (s.confidence === 'medium' ? 'blue' : 'orange')">
                {{ $t(`billing.routing_confidence_${s.confidence}`) }}
              </Tag>
            </div>
            <div class="routing-meta">
              {{ $t('billing.routing_saving', { amount: s.estimated_savings_cents.toFixed(2), pct: s.estimated_saving_pct }) }}
              · {{ $t('billing.routing_output_price', { current: s.current_output_per_1k, suggested: s.suggested_output_per_1k }) }}
            </div>
          </li>
        </ul>
      </Card>

      <Card
        v-if="coverage"
        class="coverage-card"
      >
        <template #title>
          <MoneyCollectOutlined /> {{ $t('billing.coverage_title') }}
        </template>
        <div class="coverage-row">
          <span
            v-if="coveragePercent"
            class="coverage-rate"
          >{{ coveragePercent }}</span>
          <span class="coverage-text">
            {{ coverage.total_models > 0
              ? $t('billing.coverage_hint', {
                days: coverage.period_days,
                models: coverage.total_models,
                priced: coverage.priced_models,
              })
              : $t('billing.coverage_empty', { days: coverage.period_days }) }}
          </span>
          <Button
            size="small"
            class="coverage-action"
            @click="router.push('/billing/prices')"
          >
            {{ $t('billing.coverage_action') }}
          </Button>
        </div>
        <ul
          v-if="coverage.unpriced.length"
          class="coverage-list"
        >
          <li
            v-for="item in coverage.unpriced"
            :key="item.model"
            class="coverage-item"
          >
            <span class="coverage-item-text">
              {{ $t('billing.coverage_unpriced_item', { model: item.model, calls: item.calls }) }}
            </span>
            <Button
              size="small"
              type="link"
              class="coverage-item-action"
              @click="openPriceDialog(item.model)"
            >
              {{ $t('billing.price_set_action') }}
            </Button>
          </li>
        </ul>

        <div
          v-if="priceSources"
          class="price-sources"
        >
          <div class="price-sources-head">
            <span class="price-sources-title">{{ $t('billing.price_sources_title') }}</span>
            <span class="price-sources-summary">
              {{ $t('billing.price_sources_summary', {
                total: priceSources.summary.total,
                ok: priceSources.summary.ok,
                empty: priceSources.summary.empty,
                failed: priceSources.summary.failed,
                rows: priceSources.summary.rows_total,
              }) }}
            </span>
          </div>
          <p
            v-if="priceSources.summary.stale"
            class="price-sources-stale"
          >
            {{ $t('billing.price_sources_stale') }}
          </p>
          <p
            v-if="!priceSources.sources.length"
            class="price-sources-stale"
          >
            {{ $t('billing.price_sources_empty') }}
          </p>
          <ul
            v-else
            class="price-sources-list"
          >
            <li
              v-for="src in priceSources.sources"
              :key="src.source"
              class="price-source-item"
            >
              <Tag
                :color="priceSourceColor(src.status)"
                class="price-source-tag"
              >
                {{ priceSourceLabel(src.status) }}
              </Tag>
              <span class="price-source-name">{{ src.source }}</span>
              <span class="price-source-meta">
                {{ $t('billing.price_sources_meta', { rows: src.rows, ms: src.duration_ms }) }}
              </span>
              <span
                v-if="src.stale"
                class="price-source-stale"
              >{{ $t('billing.price_sources_item_stale') }}</span>
              <span
                v-if="src.error"
                class="price-source-error"
              >{{ src.error }}</span>
            </li>
          </ul>
        </div>
      </Card>

      <Modal
        v-model:open="priceDialogOpen"
        :title="$t('billing.price_dialog_title', { model: priceModel })"
        :confirm-loading="priceSaving"
        :ok-text="$t('billing.price_dialog_save')"
        @ok="savePrice"
      >
        <p class="price-dialog-hint">
          {{ $t('billing.price_dialog_hint') }}
        </p>
        <div class="price-dialog-form">
          <label>{{ $t('billing.price_dialog_input') }}</label>
          <InputNumber
            v-model:value="priceInput"
            class="price-dialog-field"
            :min="0"
            :step="0.01"
            :precision="6"
            addon-after="USD / 1k"
          />
          <label>{{ $t('billing.price_dialog_output') }}</label>
          <InputNumber
            v-model:value="priceOutput"
            class="price-dialog-field"
            :min="0"
            :step="0.01"
            :precision="6"
            addon-after="USD / 1k"
          />
        </div>
      </Modal>

      <Modal
        v-model:open="backfillOpen"
        :title="$t('billing.provider_backfill_title')"
        :confirm-loading="backfillApplying"
        :ok-text="$t('billing.provider_backfill_confirm')"
        @ok="confirmProviderBackfill"
      >
        <p class="provider-backfill-hint">
          {{ $t('billing.provider_backfill_scope_hint') }}
        </p>
        <template v-if="backfillPreview">
          <p
            v-if="(backfillPreview.candidates?.length ?? 0) > 0"
            class="provider-backfill-summary"
          >
            {{ $t('billing.provider_backfill_preview', {
              days: backfillPreview.period_days ?? rangeDays,
              models: backfillPreview.candidates?.length ?? 0,
              rows: backfillPreview.would_update_rows ?? 0,
            }) }}
          </p>
          <p
            v-else
            class="provider-backfill-summary"
          >
            {{ $t('billing.provider_backfill_none') }}
          </p>
          <ul
            v-if="(backfillPreview.candidates?.length ?? 0) > 0"
            class="provider-backfill-list"
          >
            <li
              v-for="item in backfillPreview.candidates"
              :key="item.model"
            >
              {{ $t('billing.provider_backfill_item', { model: item.model, provider: item.provider, rows: item.rows }) }}
            </li>
          </ul>
          <p
            v-if="(backfillPreview.unresolved?.length ?? 0) > 0"
            class="provider-backfill-unresolved"
          >
            {{ $t('billing.provider_backfill_unresolved', { n: backfillPreview.unresolved.length }) }}
          </p>
        </template>
      </Modal>

      <div class="usage-filters">
        <span class="filter-label">{{ $t('billing.usage_group_by') }}</span>
        <Radio.Group
          v-model:value="usageGroup"
          :options="GROUP_OPTIONS"
          option-type="button"
          button-style="solid"
          @change="onUsageQueryChange"
        />
        <Radio.Group
          v-model:value="usageRange"
          :options="RANGE_OPTIONS"
          option-type="button"
          @change="onUsageQueryChange"
        />
        <Button
          class="usage-export-action"
          size="small"
          :loading="exporting"
          @click="exportUsageCSV"
        >
          {{ $t('billing.usage_export_csv') }}
        </Button>
      </div>

      <Card
        v-if="isDayGroup && chartData.length"
        class="chart-card"
        style="margin-top: 16px"
      >
        <template #title>
          <ThunderboltOutlined /> {{ $t('common.daily_consumption_trend') }}
        </template>
        <div class="bar-chart">
          <div
            v-for="d in chartData"
            :key="d.day"
            class="bar-col"
            :title="`${d.day}: ${d.spent} credits`"
          >
            <div class="bar-value">
              {{ d.spent > 0 ? d.spent : '' }}
            </div>
            <div
              class="bar"
              :style="{ height: Math.max(2, Math.round((d.spent / chartMax) * 120)) + 'px' }"
              :class="{ 'bar-zero': d.spent === 0 }"
            />
            <div class="bar-label">
              {{ d.label }}
            </div>
          </div>
        </div>
      </Card>

      <Card
        v-else-if="!isDayGroup"
        class="breakdown-card"
        style="margin-top: 16px"
      >
        <template #title>
          <ThunderboltOutlined /> {{ $t('billing.usage_breakdown_title') }}
        </template>
        <Spin :spinning="usageLoading">
          <Table
            v-if="breakdownRows.length"
            :columns="breakdownColumns"
            :data-source="breakdownRows"
            :row-key="(r: BreakdownRow) => r.bucket"
            size="small"
            :scroll="{ x: 860 }"
            :pagination="{
              current: breakdownPage,
              pageSize: BREAKDOWN_PAGE_SIZE,
              showSizeChanger: false,
              onChange: (p: number) => { breakdownPage = p },
              showTotal: (n: number) => $t('common.total_n', { n }),
            }"
          />
          <EmptyState
            v-else-if="!usageLoading"
            :description="$t('billing.usage_breakdown_empty')"
          />
          <div class="breakdown-hint">
            {{ $t('billing.usage_breakdown_hint') }}
          </div>
          <div
            v-if="usage?.truncated"
            class="breakdown-hint breakdown-truncated"
          >
            {{ $t('billing.usage_breakdown_truncated', {
              shown: breakdownRows.length,
              total: usage.total_buckets ?? breakdownRows.length,
            }) }}
          </div>
          <div
            v-if="(usage?.provider_missing_models ?? 0) > 0 && usageGroup === 'model'"
            class="breakdown-hint provider-missing-row"
          >
            <span class="provider-missing-text">
              {{ $t('billing.usage_provider_missing', { n: usage?.provider_missing_models ?? 0 }) }}
              <template v-if="providerMissingList.length">
                （{{ providerMissingList.join('、') }}）
              </template>
            </span>
            <Button
              size="small"
              class="provider-backfill-action"
              :loading="backfillLoading"
              @click="startProviderBackfill"
            >
              {{ $t('billing.provider_backfill_action') }}
            </Button>
          </div>
        </Spin>
      </Card>
    </template>
  </div>
</template>

<style scoped>
.billing-container { padding: 24px; max-width: 1080px; margin: 0 auto; }
.billing-header { display: flex; align-items: center; gap: 12px; margin-bottom: 20px; }
.billing-header h1 { margin: 0; font-size: var(--fs-3xl); font-weight: var(--fw-semibold); color: var(--text-primary); }
.billing-header-action { margin-inline-start: auto; }
.loading-state { padding: 0; }

.usage-stats { display: grid; grid-template-columns: repeat(auto-fill, minmax(130px, 1fr)); gap: 12px; }
.stat-item { text-align: center; padding: 14px 8px; background: var(--bg-secondary, rgba(0,0,0,0.02)); border-radius: var(--radius-lg); }
.stat-label { display: block; color: var(--text-tertiary); font-size: var(--fs-sm); margin-bottom: 6px; }
.stat-value { font-size: var(--fs-2xl); font-weight: var(--fw-semibold); color: var(--text-primary); font-variant-numeric: tabular-nums; }
.stat-spent { color: var(--colorError, var(--error)); }

.usage-filters { display: flex; flex-wrap: wrap; align-items: center; gap: 10px; margin-top: 16px; }
.filter-label { font-size: var(--fs-sm); color: var(--text-tertiary); }
.breakdown-hint { margin-top: 10px; font-size: var(--fs-sm); color: var(--text-tertiary); }
.breakdown-unpriced { color: var(--colorWarning, var(--warning)); }

.zero-token-block { margin-top: 10px; }
.zero-token-hint { margin-bottom: 6px; }
.zero-token-list { margin: 0; padding-inline-start: 18px; font-size: var(--fs-sm); color: var(--text-tertiary); }
.zero-token-item { margin-top: 3px; }
.zero-token-label { font-weight: var(--fw-medium, 500); color: var(--text-secondary); }
.zero-token-failed { color: var(--colorWarning, var(--warning)); }
.zero-token-desc { margin-inline-start: 6px; }

.provider-missing-row { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }
.provider-missing-text { flex: 1; min-width: 180px; }
.provider-backfill-action { padding: 0 8px; height: auto; }
.provider-backfill-hint { margin: 0 0 10px; font-size: var(--fs-sm); color: var(--text-tertiary); }
.provider-backfill-summary { margin: 0 0 8px; font-size: var(--fs-sm); color: var(--text-primary); }
.provider-backfill-list { margin: 0 0 8px; padding-inline-start: 18px; font-size: var(--fs-sm); color: var(--text-tertiary); max-height: 220px; overflow-y: auto; }
.provider-backfill-unresolved { margin: 0; font-size: var(--fs-sm); color: var(--colorWarning, var(--warning)); }
.usage-export-action { margin-inline-start: auto; }

.coverage-card { margin-top: 16px; }
.coverage-row { display: flex; flex-wrap: wrap; align-items: center; gap: 12px; }
.coverage-rate { font-size: var(--fs-2xl); font-weight: var(--fw-semibold); color: var(--text-primary); font-variant-numeric: tabular-nums; }
.coverage-text { flex: 1; min-width: 200px; font-size: var(--fs-sm); color: var(--text-secondary); }
.coverage-list { margin: 10px 0 0; padding-inline-start: 18px; font-size: var(--fs-sm); color: var(--text-tertiary); }
.coverage-list li { margin-top: 2px; }
.coverage-item { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }
.coverage-item-text { flex: 1; min-width: 160px; }
.coverage-item-action { padding: 0 4px; height: auto; }
.price-dialog-hint { margin: 0 0 12px; font-size: var(--fs-sm); color: var(--text-tertiary); }

.price-sources { margin-top: 12px; padding-top: 10px; border-top: 1px dashed var(--border-secondary, rgba(0, 0, 0, 0.08)); }
.price-sources-head { display: flex; flex-wrap: wrap; align-items: baseline; gap: 10px; }
.price-sources-title { font-size: var(--fs-sm); font-weight: var(--fw-semibold); color: var(--text-secondary); }
.price-sources-summary { flex: 1; min-width: 200px; font-size: var(--fs-sm); color: var(--text-tertiary); font-variant-numeric: tabular-nums; }
.price-sources-stale { margin: 6px 0 0; font-size: var(--fs-sm); color: var(--colorWarning, var(--warning)); }
.price-sources-list { margin: 6px 0 0; padding: 0; list-style: none; }
.price-source-item { display: flex; flex-wrap: wrap; align-items: baseline; gap: 8px; padding: 2px 0; font-size: var(--fs-sm); }
.price-source-tag { margin-inline-end: 0; }
.price-source-name { color: var(--text-secondary); font-family: var(--font-mono, monospace); }
.price-source-meta { color: var(--text-tertiary); font-variant-numeric: tabular-nums; }
.price-source-stale { color: var(--colorWarning, var(--warning)); }
.price-source-error { flex-basis: 100%; color: var(--colorError, #cf1322); word-break: break-word; }
.price-dialog-form { display: flex; flex-direction: column; gap: 6px; }
.price-dialog-field { width: 100%; }

.bar-chart { display: flex; align-items: flex-end; gap: 6px; height: 170px; overflow-x: auto; padding-top: 8px; -webkit-overflow-scrolling: touch; }
.bar-col { flex: 1; min-width: 26px; display: flex; flex-direction: column; align-items: center; justify-content: flex-end; height: 100%; }
.bar-value { font-size: var(--fs-xs); color: var(--text-tertiary); margin-bottom: 2px; white-space: nowrap; }
.bar { width: 70%; border-radius: 3px 3px 0 0; background: linear-gradient(180deg, var(--colorWarning, var(--warning)), var(--colorWarning-bg, #fbbf24)); }
.bar-zero { background: var(--border-card, #e5e7eb); }
.bar-label { font-size: var(--fs-xs); color: var(--text-tertiary); margin-top: 4px; white-space: nowrap; transform: rotate(-30deg); transform-origin: top left; }

@media (max-width: 576px) {
  .billing-container { padding: 12px; }
  .billing-header h1 { font-size: var(--fs-2xl); }
  .stat-value { font-size: var(--fs-xl); }
  .billing-container :deep(.ant-card-body) { padding: 16px; }
  .billing-container :deep(.ant-input) { font-size: var(--fs-lg); }
}

@media (prefers-reduced-motion: reduce) {
  .bar { transition: none; }
}
.routing-card { margin-top: var(--space-4); }
.routing-note { margin: 0 0 var(--space-3); color: var(--text-secondary); font-size: var(--fs-sm); line-height: 1.6; }
.routing-list { display: flex; flex-direction: column; gap: var(--space-2); margin: 0; padding: 0; list-style: none; }
.routing-item { padding: var(--space-3); border: var(--hairline-width) solid var(--border-card, var(--border)); border-radius: var(--sig-radius-card); background: var(--bg-card); }
.routing-main { display: flex; align-items: center; gap: var(--space-2); flex-wrap: wrap; }
.routing-model { font-family: var(--font-mono, monospace); font-size: var(--fs-sm); color: var(--text-primary); }
.routing-target { color: var(--success); }
.routing-arrow { color: var(--text-tertiary); }
.routing-meta { margin-top: 4px; color: var(--text-secondary); font-size: var(--fs-xs); }
</style>
