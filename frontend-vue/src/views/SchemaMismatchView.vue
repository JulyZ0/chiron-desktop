<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { Button, message } from 'ant-design-vue'
import { DEFAULT_SCHEMA_FIX, probeSchemaMismatch, type SchemaMismatchInfo } from '../api/schemaMismatch'
import { copyText } from '../utils/clipboard'
import { t } from '../i18n'

const route = useRoute()
const router = useRouter()

function fromQuery(): SchemaMismatchInfo {
  const raw = route.query
  const expected = typeof raw.expected === 'string' ? raw.expected : ''
  const actual = typeof raw.actual === 'string' ? raw.actual : ''
  const reason = typeof raw.reason === 'string' && raw.reason ? raw.reason : undefined
  const missingRaw = typeof raw.missing === 'string' && raw.missing ? raw.missing.split(',') : []
  const fix = typeof raw.fix === 'string' && raw.fix ? raw.fix : DEFAULT_SCHEMA_FIX
  return {
    expected,
    actual,
    reason,
    missing: missingRaw.length > 0 ? missingRaw : undefined,
    fix,
  }
}

const info = ref<SchemaMismatchInfo>(fromQuery())
const checking = ref(false)
const statusNote = ref('')

onMounted(async () => {
  if (info.value.expected || info.value.actual) return
  const probed = await probeSchemaMismatch()
  if (probed) info.value = probed
})

async function copyFix(): Promise<void> {
  const ok = await copyText(info.value.fix)
  if (ok) message.success(t('errors.schema_mismatch_copied'))
  else message.error(t('errors.schema_mismatch_copy_failed'))
}

async function retry(): Promise<void> {
  if (checking.value) return
  checking.value = true
  statusNote.value = ''
  try {
    const probed = await probeSchemaMismatch()
    if (probed) {
      info.value = probed
      statusNote.value = t('errors.schema_mismatch_still_mismatched')
      return
    }
    const alive = await probeGatewayAlive()
    if (alive) {
      await router.replace('/')
      return
    }
    statusNote.value = t('errors.schema_mismatch_gateway_unreachable')
  } finally {
    checking.value = false
  }
}

async function probeGatewayAlive(): Promise<boolean> {
  try {
    const res = await fetch(`${gatewayOrigin()}/ready`, { method: 'GET' })
    return res.ok
  } catch {
    return false
  }
}

function gatewayOrigin(): string {
  const raw = String((import.meta.env.VITE_API_URL as string | undefined) || '')
  if (!raw) return ''
  try {
    return new URL(raw, window.location.href).origin
  } catch {
    return ''
  }
}

function reloadApp(): void {
  window.location.reload()
}
</script>

<template>
  <div class="sm-page">
    <div class="sm-card">
      <div class="sm-badge">
        {{ $t('errors.schema_mismatch_badge') }}
      </div>
      <h1 class="sm-title">
        {{ $t('errors.schema_mismatch_title') }}
      </h1>
      <p class="sm-desc">
        {{ $t('errors.schema_mismatch_desc') }}
      </p>

      <dl class="sm-versions">
        <div class="sm-row">
          <dt>{{ $t('errors.schema_mismatch_expected') }}</dt>
          <dd>
            <code data-testid="sm-expected">{{ info.expected || '—' }}</code>
          </dd>
        </div>
        <div class="sm-row">
          <dt>{{ $t('errors.schema_mismatch_actual') }}</dt>
          <dd>
            <code data-testid="sm-actual">{{ info.actual || $t('errors.schema_mismatch_actual_empty') }}</code>
          </dd>
        </div>
        <div
          v-if="info.missing && info.missing.length > 0"
          class="sm-row"
        >
          <dt>{{ $t('errors.schema_mismatch_missing_tables') }}</dt>
          <dd>
            <code data-testid="sm-missing">{{ info.missing.join(', ') }}</code>
          </dd>
        </div>
      </dl>

      <div class="sm-fix">
        <div class="sm-fix-label">
          {{ $t('errors.schema_mismatch_fix_label') }}
        </div>
        <div class="sm-fix-row">
          <code
            class="sm-fix-cmd"
            data-testid="sm-fix"
          >{{ info.fix }}</code>
          <Button
            size="small"
            data-testid="sm-copy"
            @click="copyFix"
          >
            {{ $t('errors.schema_mismatch_copy') }}
          </Button>
        </div>
      </div>

      <p
        v-if="statusNote"
        class="sm-note"
        data-testid="sm-note"
      >
        {{ statusNote }}
      </p>

      <div class="sm-actions">
        <Button
          type="primary"
          :loading="checking"
          data-testid="sm-retry"
          @click="retry"
        >
          {{ $t('errors.schema_mismatch_retry') }}
        </Button>
        <Button
          :disabled="checking"
          data-testid="sm-reload"
          @click="reloadApp"
        >
          {{ $t('errors.schema_mismatch_reload') }}
        </Button>
      </div>
    </div>
  </div>
</template>

<style scoped>
.sm-page {
  min-height: var(--app-height);
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 24px;
  background: var(--bg-page);
}
.sm-card {
  width: min(560px, 100%);
  padding: 28px;
  background: var(--bg-card);
  border: 1px solid var(--border);
  border-radius: var(--radius-lg);
}
.sm-badge {
  display: inline-block;
  padding: 2px 8px;
  margin-bottom: 10px;
  font-size: var(--fs-sm);
  font-weight: var(--fw-medium);
  color: var(--warning);
  background: var(--warning-bg);
  border-radius: var(--radius-sm);
}
.sm-title {
  margin: 0 0 8px;
  font-size: var(--fs-2xl);
  font-weight: var(--fw-semibold);
  color: var(--text-primary);
}
.sm-desc {
  margin: 0 0 20px;
  font-size: var(--fs-base);
  line-height: 1.6;
  color: var(--text-secondary);
}
.sm-versions {
  display: flex;
  flex-direction: column;
  gap: 8px;
  margin: 0 0 20px;
}
.sm-row {
  display: flex;
  gap: 12px;
  align-items: baseline;
}
.sm-row dt {
  flex: 0 0 96px;
  font-size: var(--fs-sm);
  color: var(--text-tertiary);
}
.sm-row dd {
  flex: 1 1 auto;
  margin: 0;
  min-width: 0;
}
.sm-row code,
.sm-fix-cmd {
  display: block;
  padding: 6px 10px;
  font: 12px/1.5 ui-monospace, "Cascadia Code", Consolas, monospace;
  color: var(--text-primary);
  background: var(--bg-page);
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
  white-space: pre-wrap;
  word-break: break-all;
}
.sm-fix {
  margin-bottom: 18px;
}
.sm-fix-label {
  margin-bottom: 6px;
  font-size: var(--fs-sm);
  color: var(--text-tertiary);
}
.sm-fix-row {
  display: flex;
  gap: 8px;
  align-items: flex-start;
}
.sm-fix-cmd {
  flex: 1 1 auto;
  min-width: 0;
}
.sm-note {
  margin: 0 0 16px;
  font-size: var(--fs-sm);
  color: var(--warning);
}
.sm-actions {
  display: flex;
  gap: 10px;
  flex-wrap: wrap;
}
@media (max-width: 576px) {
  .sm-row { flex-direction: column; gap: 4px; }
  .sm-row dt { flex: none; }
  .sm-actions :deep(.ant-btn) { min-height: 40px; }
}
</style>
