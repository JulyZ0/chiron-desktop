<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { message, Modal } from 'ant-design-vue'
import { useI18n } from 'vue-i18n'
import {
  applyShadow,
  abortShadowMigration,
  discardShadow,
  getShadowDiff,
  getShadowStatus,
  materializeShadow,
  migrateShadowCommits,
  rebuildShadow,
  syncShadow,
  type ShadowChange,
  type ShadowStatus,
} from '../../api'
import { serverErrorMessage } from '../../utils/apiError'

const props = defineProps<{ projectId: string }>()
const emit = defineEmits<{ status: [status: ShadowStatus | null] }>()
const { t } = useI18n()

const loading = ref(false)
const busy = ref(false)
const status = ref<ShadowStatus | null>(null)
const expanded = ref(false)
const allowDelete = ref(false)
const selected = ref<ShadowChange | null>(null)
const diffText = ref('')
const diffLoading = ref(false)

const visible = computed(() => {
  const value = status.value
  if (!value) return false
  if (value.state === 'creating') return true
  return value.workspace_mode === 'shadow' || value.state !== 'missing'
})
const count = computed(() => {
  const changes = status.value?.changes
  if (!changes) return 0
  return changes.added + changes.modified + changes.deleted
})
const stateLabel = computed(() => {
  const value = status.value
  if (!value) return ''
  if (value.state === 'missing') return t('settings.shadow_missing')
  if (value.state === 'creating') {
    const progress = value.progress || {}
    const total = Number(progress.total || 0)
    const done = Number(progress.done || 0)
    return total > 0
      ? t('settings.shadow_creating', { percent: Math.round((done / total) * 100) })
      : t('settings.shadow_creating_plain')
  }
  if (value.state === 'dirty') return t('settings.shadow_dirty', { n: count.value })
  return t('settings.shadow_ready')
})
const usedBytes = computed(() => {
  const value = status.value
  return Number(value?.disk_bytes ?? value?.size_bytes ?? 0)
})
const sizeLabel = computed(() => {
  const used = usedBytes.value
  if (!used) return ''
  const mb = used / 1024 / 1024
  const size = mb >= 1024 ? `${(mb / 1024).toFixed(1)} GB` : `${Math.round(mb)} MB`
  const quota = Number(status.value?.quota_bytes || 0)
  return quota
    ? t('settings.shadow_size_of_quota', { size, quota: Math.round(quota / 1024 / 1024) })
    : t('settings.shadow_size', { size })
})
const nearQuota = computed(() => {
  const quota = Number(status.value?.quota_bytes || 0)
  const used = usedBytes.value
  if (!quota || !used) return false
  return used / quota >= 0.8
})
const hasMigratable = computed(() => Number(status.value?.unmigrated_commits || 0) > 0)
const isLazy = computed(() => status.value?.mode === 'lazy')
const skipped = computed(() => status.value?.skipped ?? null)
const skippedTotal = computed(() => Number(skipped.value?.total || 0))
const skippedItems = computed(() => skipped.value?.items ?? [])
const skippedMore = computed(() =>
  Math.max(0, skippedTotal.value - skippedItems.value.length),
)
function skippedReason(reason: string): string {
  const key = `settings.shadow_skipped_reason_${reason}`
  const text = t(key)
  return text === key ? reason : text
}

async function materialize() {
  if (busy.value || !props.projectId) return
  busy.value = true
  try {
    const result = await materializeShadow(props.projectId)
    if (!result.ok) {
      message.error(result.error === 'shadow_busy'
        ? t('settings.shadow_busy')
        : t('settings.shadow_materialize_failed'))
    } else {
      message.success(t('settings.shadow_materialized', { n: result.materialized ?? 0 }))
    }
    await load()
  } catch (err) {
    message.error(serverErrorMessage(err, t('settings.shadow_materialize_failed')))
  } finally {
    busy.value = false
  }
}
const volumeWarnings = computed(() => {
  const info = status.value?.volume
  if (!info) return [] as string[]
  const out: string[] = []
  if (info.config_error) out.push(t('settings.shadow_volume_config_error', { reason: info.config_error }))
  if (info.quota_exceeds_free) out.push(t('settings.shadow_volume_quota'))
  else if (info.tight_free) out.push(t('settings.shadow_volume_tight'))
  return out
})
const drift = computed(() => status.value?.repo_drift ?? {})
const hasDrift = computed(() => Object.keys(drift.value).length > 0)
const driftDetail = computed(() => Object.values(drift.value).join(' · '))

async function load() {
  if (!props.projectId) {
    status.value = null
    emit('status', null)
    return
  }
  loading.value = true
  try {
    status.value = await getShadowStatus(props.projectId)
    emit('status', status.value)
  } catch {
    status.value = null
    emit('status', null)
  } finally {
    loading.value = false
  }
}

function confirm(title: string, content: string): Promise<boolean> {
  return new Promise((resolve) => {
    Modal.confirm({
      title,
      content,
      okText: t('common.confirm'),
      cancelText: t('common.cancel'),
      onOk: () => resolve(true),
      onCancel: () => resolve(false),
    })
  })
}

async function apply(force = false, skipCheckpoint = false) {
  if (busy.value || !props.projectId) return
  if (!force && !(await confirm(t('settings.shadow_apply'), t('settings.shadow_confirm_apply')))) return
  busy.value = true
  try {
    const result = await applyShadow(props.projectId, {
      allow_delete: allowDelete.value,
      force,
      skip_checkpoint: skipCheckpoint,
    })
    if (!result.ok) {
      if (result.error === 'shadow_stale') {
        message.error(t('settings.shadow_stale'))
        if (await confirm(t('settings.shadow_stale_rebuild_title'), t('settings.shadow_stale_rebuild_body'))) {
          busy.value = false
          await rebuild()
          return
        }
      } else if (result.error === 'checkpoint_unavailable') {
        message.error(t('settings.shadow_no_checkpoint'))
        if (await confirm(t('settings.shadow_no_checkpoint_title'), t('settings.shadow_no_checkpoint_body'))) {
          busy.value = false
          await apply(force, true)
          return
        }
      } else if (result.error === 'shadow_repo_drift') {
        message.error(t('settings.shadow_drift'))
        if (await confirm(t('settings.shadow_drift_force_title'), t('settings.shadow_drift_force_body'))) {
          busy.value = false
          await apply(true)
          return
        }
      } else {
        const detail = result.error === 'shadow_busy'
          ? t('settings.shadow_busy')
          : result.conflicts?.length
            ? t('settings.shadow_conflicts', { n: result.conflicts.length })
            : result.errors?.[0] || t('settings.shadow_apply_failed')
        message.error(detail)
        if (result.rollback_backup_dir) {
          message.warning(
            t('settings.shadow_rollback_backup', { path: result.rollback_backup_dir }),
          )
        }
      }
    } else {
      message.success(t('settings.shadow_applied', { n: result.applied?.length ?? 0 }))
      if (result.pre_apply) {
        message.info(t('settings.shadow_pre_apply', { seq: result.pre_apply.seq }), 8)
      }
      if (result.shadow_commits) {
        message.info(
          t('settings.shadow_commits_exported', {
            n: result.shadow_commits,
            dir: result.patch_dir || '',
          }),
          8,
        )
      }
      if (result.skipped_delete?.length || result.skipped_sensitive?.length) {
        message.warning(
          t('settings.shadow_skipped', {
            deleted: result.skipped_delete?.length ?? 0,
            sensitive: result.skipped_sensitive?.length ?? 0,
          }),
        )
      }
    }
    await load()
  } catch (err) {
    message.error(serverErrorMessage(err, t('settings.shadow_apply_failed')))
  } finally {
    busy.value = false
  }
}

async function migrate() {
  if (busy.value || !props.projectId) return
  if (!(await confirm(t('settings.shadow_migrate'), t('settings.shadow_confirm_migrate')))) return
  busy.value = true
  try {
    const result = await migrateShadowCommits(props.projectId)
    if (result.ok) {
      message.success(t('settings.shadow_migrated', { n: result.commits ?? 0 }))
    } else if (result.error === 'cherry_pick_conflict') {
      message.error(t('settings.shadow_migrate_conflict', { n: result.conflicts?.length ?? 0 }))
      if (await confirm(t('settings.shadow_migrate_abort_title'), t('settings.shadow_migrate_abort_body'))) {
        await abortShadowMigration(props.projectId)
        message.success(t('settings.shadow_migrate_aborted'))
      }
    } else {
      const detail = result.hint
        || (result.error === 'already_applied'
          ? t('settings.shadow_migrate_already_applied')
          : result.error) || t('settings.shadow_migrate_failed')
      message.error(detail)
    }
    await load()
  } catch (err) {
    message.error(serverErrorMessage(err, t('settings.shadow_migrate_failed')))
  } finally {
    busy.value = false
  }
}

async function cancelCreate() {
  if (busy.value || !props.projectId) return
  busy.value = true
  try {
    await discardShadow(props.projectId)
    message.info(t('settings.shadow_cancelling'))
    await load()
  } catch (err) {
    message.error(serverErrorMessage(err, t('settings.shadow_cancel_failed')))
  } finally {
    busy.value = false
  }
}

async function discard() {
  if (busy.value || !props.projectId) return
  if (!(await confirm(t('settings.shadow_discard'), t('settings.shadow_confirm_discard')))) return
  busy.value = true
  try {
    const result = await discardShadow(props.projectId)
    if (!result.ok) {
      message.error(result.error === 'shadow_busy' ? t('settings.shadow_busy') : t('settings.shadow_discard_failed'))
      return
    }
    message.success(t('settings.shadow_discarded'))
    selected.value = null
    diffText.value = ''
    await load()
  } catch (err) {
    message.error(serverErrorMessage(err, t('settings.shadow_discard_failed')))
  } finally {
    busy.value = false
  }
}

async function sync() {
  if (busy.value || !props.projectId) return
  if (!(await confirm(
    t('settings.shadow_sync'),
    t('settings.shadow_sync_confirm', { detail: driftDetail.value || '—' }),
  ))) return
  busy.value = true
  try {
    const result = await syncShadow(props.projectId, { mode: 'rebase' })
    if (!result.ok) {
      if (result.error === 'shadow_sync_conflict') {
        const paths = (result.conflicts ?? []).join('\n')
        Modal.error({
          title: t('settings.shadow_sync_conflict_title'),
          content: t('settings.shadow_sync_conflict_body', { paths: paths || '—' }),
        })
      } else if (result.error === 'repo_dirty') {
        message.error(t('settings.shadow_sync_repo_dirty'))
      } else if (result.error === 'shadow_lazy_requires_materialize') {
        message.error(t('settings.shadow_sync_lazy'))
      } else if (result.error === 'shadow_has_changes') {
        message.error(t('settings.shadow_sync_has_changes'))
      } else if (result.error === 'shadow_history_diverged') {
        message.error(t('settings.shadow_sync_diverged'))
      } else {
        message.error(result.hint || result.detail || result.error || t('settings.shadow_sync_failed'))
      }
    } else if (result.noop) {
      message.info(t('settings.shadow_sync_noop'))
    } else {
      message.success(t('settings.shadow_sync_done', { n: result.replayed_commits ?? 0 }))
    }
    await load()
  } catch (err) {
    message.error(serverErrorMessage(err, t('settings.shadow_sync_failed')))
  } finally {
    busy.value = false
  }
}

async function rebuild() {
  if (busy.value || !props.projectId) return
  busy.value = true
  try {
    await rebuildShadow(props.projectId)
    message.success(t('settings.shadow_rebuilt'))
    await load()
  } catch (err) {
    message.error(serverErrorMessage(err, t('settings.shadow_apply_failed')))
  } finally {
    busy.value = false
  }
}

function fmtBytes(bytes?: number): string {
  const value = Number(bytes || 0)
  if (value >= 1024 * 1024) return `${(value / 1024 / 1024).toFixed(1)} MB`
  if (value >= 1024) return `${Math.round(value / 1024)} KB`
  return `${value} B`
}

async function showDiff(change: ShadowChange) {
  if (!props.projectId) return
  selected.value = change
  diffLoading.value = true
  diffText.value = ''
  try {
    const result = await getShadowDiff(props.projectId, change.path)
    if (result.too_large) {
      diffText.value = t('settings.shadow_diff_too_large', {
        size: fmtBytes(result.size),
        limit: fmtBytes(result.limit),
      })
    } else if (result.binary) {
      diffText.value = t('settings.shadow_binary')
    } else if (result.diff) {
      diffText.value = result.diff
    } else {
      diffText.value = t('settings.shadow_empty_diff')
    }
  } catch (err) {
    diffText.value = serverErrorMessage(err, t('settings.shadow_diff_failed'))
  } finally {
    diffLoading.value = false
  }
}

let timer: ReturnType<typeof setInterval> | null = null
onMounted(() => {
  void load()
  timer = setInterval(() => void load(), 8000)
})
onBeforeUnmount(() => {
  if (timer) clearInterval(timer)
})
watch(() => props.projectId, () => {
  expanded.value = false
  selected.value = null
  diffText.value = ''
  void load()
})
</script>

<template>
  <div v-if="visible" class="shadow-bar" :class="{ dirty: status?.state === 'dirty' }">
    <div class="shadow-head">
      <span class="shadow-title">{{ t('settings.shadow_title') }}</span>
      <span class="shadow-state">{{ stateLabel }}</span>
      <span v-if="status?.conflicts?.length" class="shadow-conflicts">
        {{ t('settings.shadow_conflicts', { n: status.conflicts.length }) }}
      </span>
      <span v-if="hasDrift" class="shadow-drift" :title="JSON.stringify(drift)">
        {{ t('settings.shadow_drift_badge') }}
      </span>
      <span v-if="skippedTotal" class="shadow-skipped" :title="t('settings.shadow_skipped_title')">
        {{ t('settings.shadow_skipped_badge', { n: skippedTotal }) }}
      </span>
      <span v-if="sizeLabel" class="shadow-size" :class="{ 'over-quota': nearQuota || status?.over_quota }">
        {{ sizeLabel }}
      </span>
      <span class="spacer" />
      <button
        v-if="status?.state === 'creating'"
        type="button"
        class="danger"
        :disabled="busy"
        @click="cancelCreate"
      >
        {{ t('settings.shadow_cancel') }}
      </button>
      <button
        v-if="status?.state === 'dirty'"
        type="button"
        class="link"
        @click="expanded = !expanded"
      >
        {{ expanded ? t('settings.shadow_hide') : t('settings.shadow_view') }}
      </button>
      <button
        v-if="status?.state === 'missing'"
        type="button"
        class="link"
        :disabled="busy"
        @click="rebuild"
      >
        {{ t('settings.shadow_rebuild') }}
      </button>
      <button
        v-if="hasDrift"
        type="button"
        class="secondary"
        :disabled="busy"
        :title="t('settings.shadow_sync_title')"
        @click="sync"
      >
        {{ t('settings.shadow_sync') }}
      </button>
      <button
        v-if="status?.state === 'dirty'"
        type="button"
        class="primary"
        :disabled="busy"
        @click="apply(false)"
      >
        {{ t('settings.shadow_apply') }}
      </button>
      <button
        v-if="status?.state === 'dirty' && hasMigratable"
        type="button"
        class="secondary"
        :disabled="busy"
        :title="t('settings.shadow_migrate_hint')"
        @click="migrate"
      >
        {{ t('settings.shadow_migrate') }}
      </button>
      <button
        v-if="status?.state === 'dirty'"
        type="button"
        class="danger"
        :disabled="busy"
        @click="discard"
      >
        {{ t('settings.shadow_discard') }}
      </button>
    </div>

    <div v-if="expanded && status" class="shadow-body">
      <div v-if="isLazy" class="lazy-row">
        <span class="hint">{{ t('settings.shadow_lazy_hint') }}</span>
        <a-button size="small" :loading="busy" @click="materialize">
          {{ t('settings.shadow_materialize') }}
        </a-button>
      </div>
      <p v-for="warn in volumeWarnings" :key="warn" class="hint warn">
        {{ warn }}
      </p>
      <div v-if="skippedTotal" class="skipped-block">
        <p class="hint warn">{{ t('settings.shadow_skipped_title') }}</p>
        <p class="hint">{{ t('settings.shadow_skipped_hint') }}</p>
        <ul class="skipped">
          <li v-for="item in skippedItems" :key="item.path" class="skipped-item">
            <span class="path">{{ item.path }}</span>
            <span class="reason">{{ skippedReason(item.reason) }}</span>
          </li>
        </ul>
        <p v-if="skippedMore" class="hint">
          {{ t('settings.shadow_skipped_more', { n: skippedMore }) }}
        </p>
      </div>
      <label v-if="status.changes.deleted" class="allow-delete">
        <input v-model="allowDelete" type="checkbox">
        {{ t('settings.shadow_allow_delete', { n: status.changes.deleted }) }}
      </label>
      <p v-if="status.changes.sensitive" class="hint">
        {{ t('settings.shadow_sensitive', { n: status.changes.sensitive }) }}
      </p>
      <ul v-if="status.change_list.length" class="changes">
        <li v-for="change in status.change_list" :key="change.path">
          <button type="button" class="change" @click="showDiff(change)">
            <span class="kind" :class="change.kind">{{ change.kind }}</span>
            <span class="path">{{ change.path }}</span>
            <span v-if="change.sensitive" class="sensitive">secret</span>
          </button>
        </li>
      </ul>
      <p v-else class="hint">{{ t('settings.shadow_no_changes') }}</p>
      <div v-if="selected" class="diff">
        <div class="diff-head">
          <span>{{ selected.path }}</span>
          <a-spin v-if="diffLoading" size="small" />
        </div>
        <pre>{{ diffText }}</pre>
      </div>
    </div>
  </div>
</template>

<style scoped>
.shadow-bar {
  border-bottom: 1px solid var(--border-color, #e5e7eb);
  padding: 8px 12px;
  font-size: var(--fs-xs);
  background: var(--bg-elevated, #fafafa);
}
.shadow-bar.dirty {
  background: var(--color-warning-bg, #fffbeb);
}
.shadow-head {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}
.shadow-title {
  font-weight: 600;
}
.shadow-state {
  color: var(--text-secondary, #6b7280);
}
.shadow-conflicts {
  color: var(--color-danger, #dc2626);
}
.shadow-drift {
  color: var(--color-warning, #b45309);
}
.shadow-size {
  color: var(--color-text-secondary, #6b7280);
  font-variant-numeric: tabular-nums;
}
.shadow-skipped {
  color: var(--color-warning, #b45309);
}
.skipped-block {
  margin: 6px 0;
}
.skipped {
  list-style: none;
  margin: 4px 0;
  padding: 0;
  max-height: 160px;
  overflow: auto;
}
.skipped-item {
  display: flex;
  gap: 8px;
  padding: 1px 0;
}
.skipped-item .path {
  flex: 1;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-family: var(--font-mono, monospace);
}
.skipped-item .reason {
  color: var(--color-warning, #b45309);
  white-space: nowrap;
}
.shadow-size.over-quota {
  color: var(--color-danger, #dc2626);
}
.spacer {
  flex: 1;
}
.link,
.primary,
.secondary,
.danger {
  border: 0;
  background: transparent;
  cursor: pointer;
  font-size: var(--fs-xs);
  padding: 2px 6px;
}
.primary {
  color: var(--text-inverse);
  background: var(--color-primary, #2563eb);
  border-radius: 4px;
}
.secondary {
  color: var(--color-primary, #2563eb);
  border: 1px solid var(--color-primary, #2563eb);
  border-radius: 4px;
}
.danger {
  color: var(--color-danger, #dc2626);
}
.link {
  color: var(--color-primary, #2563eb);
}
.shadow-body {
  margin-top: 8px;
}
.allow-delete {
  display: flex;
  align-items: center;
  gap: 6px;
  margin: 6px 0;
  color: var(--text-secondary);
}
.hint {
  margin: 4px 0;
  color: var(--text-secondary, #6b7280);
}
.hint.warn {
  color: var(--color-warning, #b45309);
}
.lazy-row {
  display: flex;
  gap: 8px;
  align-items: center;
  justify-content: space-between;
  margin: 4px 0;
}
.changes {
  list-style: none;
  margin: 6px 0;
  padding: 0;
  max-height: 180px;
  overflow: auto;
}
.change {
  display: flex;
  gap: 8px;
  width: 100%;
  border: 0;
  background: transparent;
  text-align: start;
  cursor: pointer;
  padding: 2px 0;
}
.kind {
  width: 64px;
  color: var(--text-secondary, #6b7280);
}
.kind.added { color: var(--color-success, #16a34a); }
.kind.deleted { color: var(--color-danger, #dc2626); }
.path {
  flex: 1;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.sensitive {
  color: var(--color-warning, #b45309);
}
.diff-head {
  display: flex;
  justify-content: space-between;
  margin-top: 8px;
  font-weight: 500;
}
.diff pre {
  max-height: 260px;
  overflow: auto;
  background: var(--bg-code);
  color: var(--text-primary);
  padding: 8px;
  border-radius: 4px;
  white-space: pre-wrap;
  word-break: break-all;
}
</style>
