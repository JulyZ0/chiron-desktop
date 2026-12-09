<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Modal } from 'ant-design-vue'
import {
  applyCheckpointIndex,
  downloadCheckpointIndexPatch,
  getCheckpointSettings,
  listProjectCheckpoints,
  getCheckpointHealth,
  preflightCheckpoint,
  previewCheckpointDiff,
  restoreCheckpoint,
  runCheckpointGc,
  saveCheckpointSettings,
  type CheckpointDiffPreview,
  type CheckpointGcResult,
  type CheckpointHealth,
  type CheckpointLane,
  type CheckpointSettings,
  type CheckpointStats,
  type CheckpointTransition,
  type ProjectCheckpoint,
  type RestoreResult,
} from '../../api/checkpoints'
import { getProjectVcs, initProjectVcs, type ProjectVCS } from '../../api/projectVcs'
import { formatSmart } from '../../utils/datetime'
import { describeApiError, serverErrorDetail } from '../../utils/apiError'
import { notify } from '../../utils/notify'
import {
  resolveGcPlanDigest,
  verifyGcPlan,
  type GcPlanBinding,
} from '../../utils/checkpointGcPlan'

const { t: tr } = useI18n()

const props = withDefaults(
  defineProps<{
    projectId?: string
    canAdmin?: boolean
  }>(),
  { projectId: '', canAdmin: false },
)

const emit = defineEmits<{
  (e: 'restored', result: RestoreResult): void
}>()

const loading = ref(false)
const error = ref('')
const items = ref<ProjectCheckpoint[]>([])
const restoring = ref('')
const lastResult = ref<RestoreResult | null>(null)
const lastRestoreForce = ref(false)
const lastCheckpoint = ref<ProjectCheckpoint | null>(null)
const indexApplying = ref('')
const lastIndexPatch = ref('')
const lastIndexPatchSha = ref('')
const settings = ref<CheckpointSettings | null>(null)
const settingsSaving = ref(false)
const extraBlacklistText = ref('')
const hasMore = ref(false)
const nextCursor = ref('')
const loadingMore = ref(false)

const stats = ref<CheckpointStats | null>(null)
const lanes = ref<CheckpointLane[]>([])
const transitions = ref<CheckpointTransition[]>([])
const health = ref<CheckpointHealth | null>(null)
const previewing = ref('')
const preview = ref<{ checkpoint: ProjectCheckpoint; result: CheckpointDiffPreview } | null>(null)
const previewError = ref('')
const gcLoading = ref(false)
const gcResult = ref<CheckpointGcResult | null>(null)

const hasProject = computed(() => !!props.projectId)

const vcs = ref<ProjectVCS | null>(null)
const enabling = ref(false)

const needsVcs = computed(() => !!vcs.value && !vcs.value.repo && !vcs.value.git_missing)

let generation = 0

async function load() {
  if (!props.projectId || loading.value) return
  const gen = generation
  loading.value = true
  error.value = ''
  const vcsPromise = getProjectVcs(props.projectId).catch(() => null)
  const healthPromise = getCheckpointHealth(props.projectId).catch(() => null)
  const settingsPromise = getCheckpointSettings(props.projectId).catch(() => null)
  try {
    const list = await listProjectCheckpoints(props.projectId)
    if (gen !== generation) return
    items.value = list.checkpoints
    lanes.value = list.lanes || []
    transitions.value = list.transitions || []
    hasMore.value = list.has_more
    nextCursor.value = list.next_cursor
    stats.value = list.stats
  } catch (e) {
    if (gen !== generation) return
    error.value = describeApiError(e)
  } finally {
    if (gen === generation) loading.value = false
  }
  const pref = await settingsPromise
  if (gen === generation) {
    settings.value = pref
    extraBlacklistText.value = pref ? pref.extra_blacklist.join('\n') : ''
  }
  const hstate = await healthPromise
  if (gen === generation) health.value = hstate
  const state = await vcsPromise
  if (gen === generation) vcs.value = state
}

async function loadMore() {
  if (!props.projectId || loadingMore.value || !hasMore.value || !nextCursor.value) return
  const gen = generation
  loadingMore.value = true
  try {
    const list = await listProjectCheckpoints(props.projectId, { cursor: nextCursor.value })
    if (gen !== generation) return
    const seen = new Set(items.value.map(c => c.id))
    items.value = [...items.value, ...list.checkpoints.filter(c => !seen.has(c.id))]
    if (list.lanes?.length) lanes.value = list.lanes
    if (list.transitions?.length) transitions.value = list.transitions
    hasMore.value = list.has_more
    nextCursor.value = list.next_cursor
  } catch (e) {
    notify.error(describeApiError(e))
  } finally {
    loadingMore.value = false
  }
}

watch(
  () => props.projectId,
  () => {
    generation += 1
    items.value = []
    lastResult.value = null
    lastCheckpoint.value = null
    lastIndexPatch.value = ''
    lastIndexPatchSha.value = ''
    preview.value = null
    previewError.value = ''
    previewing.value = ''
    stats.value = null
    gcResult.value = null
    hasMore.value = false
    nextCursor.value = ''
    loadingMore.value = false
    vcs.value = null
    enabling.value = false
    settings.value = null
    extraBlacklistText.value = ''
    settingsSaving.value = false
    error.value = ''
    loading.value = false
    void load()
  },
  { immediate: true },
)

function when(iso: string): string {
  return iso ? formatSmart(iso, iso) : ''
}

function kindLabel(kind: string): string {
  if (kind === 'pre_turn') return tr('chat.checkpoint_kind_pre')
  if (kind === 'post_turn') return tr('chat.checkpoint_kind_post')
  if (kind === 'pre_restore') return tr('chat.checkpoint_kind_pre_restore')
  return kind
}

function branchText(c: ProjectCheckpoint): string {
  if (c.branch_name) return c.branch_name
  if (c.backend === 'plain') return tr('chat.checkpoint_branch_plain')
  if (c.head_sha) return `@${c.head_sha.slice(0, 7)}`
  return tr('chat.checkpoint_branch_unknown')
}

function branchHint(c: ProjectCheckpoint): string {
  if (c.branch_name) return tr('chat.checkpoint_branch', { branch: c.branch_name })
  if (c.backend === 'plain') return tr('chat.checkpoint_branch_plain_hint')
  if (c.head_sha) return tr('chat.checkpoint_branch_detached', { sha: c.head_sha.slice(0, 7) })
  return tr('chat.checkpoint_branch_unknown_hint')
}

interface LaneSection {
  id: string
  name: string
  detached: boolean
  items: ProjectCheckpoint[]
  incoming?: CheckpointTransition
}

const laneSections = computed<LaneSection[]>(() => {
  const groups = new Map<string, ProjectCheckpoint[]>()
  for (const c of items.value) {
    const key = c.lane_id || `__legacy__:${c.branch_name || ''}:${c.backend || ''}`
    const list = groups.get(key)
    if (list) list.push(c)
    else groups.set(key, [c])
  }
  const laneByID = new Map(lanes.value.map(l => [l.id, l]))
  const sections: LaneSection[] = []
  for (const [id, list] of groups) {
    const lane = laneByID.get(id)
    const first = list[0]
    const name = lane
      ? (lane.branch_name || (lane.detached_sha ? `detached @${lane.detached_sha.slice(0, 7)}` : tr('chat.checkpoint_branch_unknown')))
      : (first?.branch_name || tr('chat.checkpoint_branch_unknown'))
    const ids = new Set(list.map(c => c.id))
    const incoming = transitions.value.find(t => ids.has(t.to_node_id))
    sections.push({
      id,
      name,
      detached: !!lane?.detached_sha || (!first?.branch_name && !!first?.head_sha),
      items: list,
      incoming,
    })
  }
  sections.sort((a, b) => {
    const at = a.items[0]?.created_at || ''
    const bt = b.items[0]?.created_at || ''
    return bt.localeCompare(at)
  })
  return sections
})

function canRestore(c: ProjectCheckpoint): boolean {
  return c.state === 'ok' && !restoring.value
}

function fmtBytes(n: number): string {
  if (!Number.isFinite(n) || n <= 0) return '0 B'
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let value = n
  let i = 0
  while (value >= 1024 && i < units.length - 1) {
    value /= 1024
    i += 1
  }
  return `${value >= 10 || i === 0 ? Math.round(value) : value.toFixed(1)} ${units[i]}`
}

const PREVIEW_PATH_LIMIT = 200

const metadataDegraded = computed<{ tier: number; missing: string } | null>(() => {
  const tier = settings.value?.metadata_tier
  if (!tier || tier >= 3) return null
  if (tier <= 1) {
    return { tier, missing: tr('chat.checkpoint_metadata_missing_basic') }
  }
  return { tier, missing: tr('chat.checkpoint_metadata_missing_extended') }
})

interface PreviewSection {
  key: string
  label: string
  paths: string[]
  tone: 'info' | 'warn'
}

function previewSections(p: CheckpointDiffPreview): PreviewSection[] {
  const sections: PreviewSection[] = [
    { key: 'restored', label: tr('chat.checkpoint_preview_restored'), paths: p.restored, tone: 'info' },
    { key: 'added', label: tr('chat.checkpoint_preview_added'), paths: p.added, tone: 'info' },
    { key: 'removed', label: tr('chat.checkpoint_preview_removed'), paths: p.removed, tone: 'warn' },
    { key: 'protected', label: tr('chat.checkpoint_preview_protected'), paths: p.protected_removed, tone: 'warn' },
    { key: 'sparse', label: tr('chat.checkpoint_preview_sparse'), paths: p.sparse_skipped ?? [], tone: 'warn' },
    { key: 'unsupported', label: tr('chat.checkpoint_preview_unsupported'), paths: p.unsupported, tone: 'info' },
  ]
  return sections.filter(s => s.paths.length > 0)
}

async function doPreview(c: ProjectCheckpoint) {
  if (!canRestore(c) || previewing.value) return
  previewing.value = c.id
  previewError.value = ''
  preview.value = null
  try {
    const result = await previewCheckpointDiff(c.id)
    preview.value = { checkpoint: c, result }
    stats.value = stats.value ? { ...stats.value, ...result.stats } : result.stats
  } catch (e) {
    previewError.value = describeApiError(e)
  } finally {
    previewing.value = ''
  }
}

function requestGc() {
  if (!props.canAdmin || gcLoading.value) return
  void previewGc()
}

async function previewGc() {
  if (!props.canAdmin || gcLoading.value) return
  const workspaceId = props.projectId
  if (!workspaceId) return
  const gen = generation
  let binding: GcPlanBinding | null = null
  gcLoading.value = true
  gcResult.value = null
  try {
    const plan = await runCheckpointGc({ workspaceId, dryRun: true })
    if (workspaceId !== props.projectId || gen !== generation) {
      notify.error(tr('chat.checkpoint_gc_target_changed'))
      return
    }
    binding = {
      workspaceId,
      generation: gen,
      digest: resolveGcPlanDigest(plan, workspaceId),
      result: plan,
    }
    gcResult.value = plan
  } catch (e) {
    notify.error(describeApiError(e))
  } finally {
    gcLoading.value = false
  }
  if (!binding) return
  const plan = binding
  Modal.confirm({
    title: tr('chat.checkpoint_gc_confirm_title'),
    content: tr('chat.checkpoint_gc_confirm', {
      n: plan.result.deleted,
      size: fmtBytes(plan.result.freed_bytes),
      kept: plan.result.referenced,
    }),
    okText: tr('chat.checkpoint_gc_ok'),
    okButtonProps: { danger: true },
    cancelText: tr('common.cancel'),
    onOk: () => executeGc(plan),
  })
}

async function executeGc(plan: GcPlanBinding) {
  const check = verifyGcPlan(plan, props.projectId, generation)
  if (!check.ok) {
    notify.error(
      check.reason === 'target_changed'
        ? tr('chat.checkpoint_gc_target_changed')
        : tr('chat.checkpoint_gc_plan_mismatch'),
    )
    return
  }
  if (gcLoading.value) return
  gcLoading.value = true
  try {
    const out = await runCheckpointGc({
      workspaceId: plan.workspaceId,
      dryRun: false,
      planDigest: plan.digest,
    })
    gcResult.value = out
    if (out.dry_run) {
      notify.error(tr('chat.checkpoint_gc_not_executed'))
      return
    }
    notify.success(tr('chat.checkpoint_gc_done', { n: out.deleted, size: fmtBytes(out.freed_bytes) }))
  } catch (e) {
    notify.error(describeApiError(e))
  } finally {
    gcLoading.value = false
  }
}

function checkpointErrorText(e: unknown): string {
  const raw = serverErrorDetail(e, '') || describeApiError(e)
  const match = raw.match(/\{"detail"\s*:\s*"((?:[^"\\]|\\.)*)"/)
  if (match) {
    try {
      return JSON.parse(`"${match[1]}"`) as string
    } catch {
      return match[1]
    }
  }
  return raw
}

function requestEnableVcs() {
  if (!props.projectId || enabling.value) return
  Modal.confirm({
    title: tr('chat.checkpoint_enable_vcs_title'),
    content: tr('chat.checkpoint_enable_vcs_confirm'),
    okText: tr('chat.checkpoint_enable_vcs_ok'),
    cancelText: tr('common.cancel'),
    onOk: () => doEnableVcs(),
  })
}

async function doEnableVcs() {
  if (!props.projectId || enabling.value) return
  enabling.value = true
  try {
    const state = await initProjectVcs(props.projectId)
    vcs.value = state
    if (state.repo) {
      notify.success(tr('chat.checkpoint_enable_vcs_done'))
      void load()
    } else {
      notify.error(tr('chat.checkpoint_enable_vcs_failed'))
    }
  } catch (e) {
    notify.error(checkpointErrorText(e))
  } finally {
    enabling.value = false
  }
}

async function requestRestore(c: ProjectCheckpoint) {
  if (!canRestore(c)) return
  let pre: Awaited<ReturnType<typeof preflightCheckpoint>> | null = null
  try {
    pre = await preflightCheckpoint(c.id)
  } catch {
    pre = null
  }
  if (pre && !pre.same_lane) {
    if (pre.action_required === 'unsupported') {
      notify.error(tr('chat.checkpoint_switch_unsupported'))
      return
    }
    Modal.confirm({
      title: tr('chat.checkpoint_switch_title'),
      content: tr('chat.checkpoint_switch_body', {
        target: pre.checkpoint_branch || (pre.checkpoint_head || '').slice(0, 7) || '—',
        current: pre.current_branch || (pre.current_head || '').slice(0, 7) || '—',
        stash: pre.clean ? '' : tr('chat.checkpoint_switch_stash_note'),
      }),
      okText: tr('chat.checkpoint_switch_ok'),
      cancelText: tr('common.cancel'),
      onOk: () => doRestore(c, false, { mode: 'switch', stashDirty: true }),
    })
    return
  }
  Modal.confirm({
    title: tr('chat.checkpoint_restore_title'),
    content: tr('chat.checkpoint_restore_confirm', {
      seq: c.seq,
      kind: kindLabel(c.kind),
      files: c.file_count,
    }),
    okText: tr('chat.checkpoint_restore_ok'),
    cancelText: tr('common.cancel'),
    onOk: () => doRestore(c),
  })
}

async function doRestore(
  c: ProjectCheckpoint,
  force = false,
  options: { mode?: 'direct' | 'switch' | 'force'; stashDirty?: boolean } = {},
) {
  if (restoring.value) return
  restoring.value = c.id
  lastRestoreForce.value = force
  lastResult.value = null
  lastCheckpoint.value = null
  lastIndexPatch.value = ''
  lastIndexPatchSha.value = ''
  try {
    const result = await restoreCheckpoint(c.id, {
      ...(force ? { force: true } : {}),
      ...(options.mode ? { mode: options.mode } : {}),
      ...(options.stashDirty ? { stashDirty: true } : {}),
    })
    lastResult.value = result
    lastCheckpoint.value = c
    if (result.ok) {
      notify.success(tr('chat.checkpoint_restored', { n: result.written.length + result.added.length }))
      emit('restored', result)
      void load()
      const pref = settings.value?.index_mode
      if ((pref === 'stage' || pref === 'reset') && result.index_stale?.length) {
        void doIndexAction(pref)
      }
    } else {
      notify.error(tr('chat.checkpoint_restore_partial', { n: result.failed.length }))
      emit('restored', result)
    }
  } catch (e) {
    const mismatch = branchMismatch(e)
    if (mismatch) {
      restoring.value = ''
      requestBranchOverride(c, mismatch)
      return
    }
    const msg = checkpointErrorText(e)
    lastResult.value = {
      ok: false,
      written: [], added: [], deleted: [], pruned_dirs: [],
      failed: [{ path: '', error: msg }],
      skipped_removed: [], protected_removed: [], unsupported: [],
    }
    notify.error(msg)
  } finally {
    restoring.value = ''
  }
}

function branchMismatch(e: unknown): { checkpoint: string; current: string } | null {
  const data = (e as { response?: { data?: { code?: unknown; params?: unknown } } } | null)?.response?.data
  if (!data || data.code !== 'checkpoint_branch_mismatch') return null
  const params = (data.params ?? {}) as Record<string, unknown>
  const checkpoint = typeof params.checkpoint_branch === 'string' ? params.checkpoint_branch : ''
  const current = typeof params.current_branch === 'string' ? params.current_branch : ''
  if (!checkpoint || !current) return null
  return { checkpoint, current }
}

function requestBranchOverride(c: ProjectCheckpoint, mismatch: { checkpoint: string; current: string }) {
  Modal.confirm({
    title: tr('chat.checkpoint_branch_mismatch_title'),
    content: tr('chat.checkpoint_branch_mismatch_body', {
      checkpoint: mismatch.checkpoint,
      current: mismatch.current,
    }),
    okText: tr('chat.checkpoint_branch_mismatch_force'),
    okButtonProps: { danger: true },
    cancelText: tr('common.cancel'),
    onOk: () => doRestore(c, true),
  })
}

function requestDeleteNew() {
  const c = lastCheckpoint.value
  const paths = lastResult.value?.skipped_removed ?? []
  if (!c || !paths.length || restoring.value) return
  const preview = paths.slice(0, 10).join('\n') + (paths.length > 10 ? '\n…' : '')
  Modal.confirm({
    title: tr('chat.checkpoint_delete_new_title'),
    content: `${tr('chat.checkpoint_delete_new_confirm', { n: paths.length })}\n\n${preview}`,
    okText: tr('chat.checkpoint_delete_new_ok'),
    okButtonProps: { danger: true },
    cancelText: tr('common.cancel'),
    onOk: () => doDeleteNew(),
  })
}

async function doDeleteNew() {
  const c = lastCheckpoint.value
  const paths = lastResult.value?.skipped_removed ?? []
  if (!c || !paths.length || restoring.value) return
  restoring.value = c.id
  try {
    const out = await restoreCheckpoint(c.id, {
      allowDelete: true,
      paths,
      force: lastRestoreForce.value,
    })
    lastResult.value = out
    if (out.ok) {
      notify.success(tr('chat.checkpoint_deleted_new', { n: out.deleted.length }))
      emit('restored', out)
      void load()
    } else {
      notify.error(tr('chat.checkpoint_restore_partial', { n: out.failed.length }))
    }
  } catch (e) {
    notify.error(checkpointErrorText(e))
  } finally {
    restoring.value = ''
  }
}
function requestIndexAction(mode: 'stage' | 'reset') {
  const c = lastCheckpoint.value
  const paths = lastResult.value?.index_stale ?? []
  if (!c || !paths.length || indexApplying.value) return
  Modal.confirm({
    title: tr(mode === 'stage' ? 'chat.checkpoint_index_stage_title' : 'chat.checkpoint_index_reset_title'),
    content: tr(mode === 'stage' ? 'chat.checkpoint_index_stage_body' : 'chat.checkpoint_index_reset_body', {
      n: paths.length,
    }),
    okText: tr(mode === 'stage' ? 'chat.checkpoint_index_stage_ok' : 'chat.checkpoint_index_reset_ok'),
    okButtonProps: { danger: mode === 'reset' },
    cancelText: tr('common.cancel'),
    onOk: () => doIndexAction(mode),
  })
}

async function doIndexAction(mode: 'stage' | 'reset') {
  const c = lastCheckpoint.value
  const paths = lastResult.value?.index_stale ?? []
  if (!c || !paths.length || indexApplying.value) return
  indexApplying.value = mode
  try {
    const out = await applyCheckpointIndex(c.id, mode, paths)
    if (out.patch_text) lastIndexPatch.value = out.patch_text
    if (out.patch_sha) lastIndexPatchSha.value = out.patch_sha
    if (out.ok) {
      notify.success(
        tr(mode === 'stage' ? 'chat.checkpoint_index_staged' : 'chat.checkpoint_index_reset_done', {
          n: out.done.length,
        }),
      )
      if (lastResult.value) lastResult.value = { ...lastResult.value, index_stale: [] }
    } else {
      notify.error(tr('chat.checkpoint_restore_partial', { n: out.failed.length }))
    }
  } catch (e) {
    notify.error(checkpointErrorText(e))
  } finally {
    indexApplying.value = ''
  }
}

function parseBlacklist(text: string): string[] {
  return text
    .split(/\r?\n/)
    .map(line => line.trim())
    .filter(Boolean)
}

async function saveSettings() {
  const current = settings.value
  const projectId = props.projectId
  if (!current || !projectId || settingsSaving.value) return
  settingsSaving.value = true
  try {
    const next = await saveCheckpointSettings(projectId, {
      ...current,
      extra_blacklist: parseBlacklist(extraBlacklistText.value),
    })
    settings.value = next
    extraBlacklistText.value = next.extra_blacklist.join('\n')
    notify.success(tr('chat.checkpoint_settings_saved'))
  } catch (e) {
    notify.error(describeApiError(e))
  } finally {
    settingsSaving.value = false
  }
}

async function downloadIndexPatch() {
  const c = lastCheckpoint.value
  let text = lastIndexPatch.value
  if (!text && c && lastIndexPatchSha.value) {
    try {
      text = await downloadCheckpointIndexPatch(c.id, lastIndexPatchSha.value)
    } catch (e) {
      notify.error(describeApiError(e))
      return
    }
  }
  if (!text) return
  const blob = new Blob([text], { type: 'text/x-patch' })
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = 'chiron-index-backup.patch'
  a.click()
  URL.revokeObjectURL(url)
}
</script>

<template>
  <div
    v-if="!hasProject"
    class="cp-empty"
  >{{ tr('chat.workbench_no_project') }}</div>
  <div
    v-else-if="error"
    class="cp-error"
  >
    {{ error }}
    <button
      type="button"
      class="cp-btn"
      @click="load"
    >{{ tr('common.retry') }}</button>
  </div>
  <div
    v-else-if="loading && !items.length"
    class="cp-empty"
  >{{ tr('common.loading') }}</div>
  <template v-else>
    <div class="cp-toolbar">
      <button
        type="button"
        class="cp-btn"
        :disabled="loading"
        :aria-busy="loading"
        @click="load"
      >
        {{ loading ? tr('common.loading') : tr('common.refresh') }}
      </button>
    </div>
    <div
      v-if="stats"
      class="cp-stats"
    >
      <span v-if="stats.sample_count">
        {{ tr('chat.checkpoint_stats_avg', {
          files: Math.round(stats.avg_file_count),
          size: fmtBytes(stats.avg_byte_size),
          days: stats.window_days,
        }) }}
      </span>
      <span
        v-else
        class="cp-warn"
      >{{ tr('chat.checkpoint_stats_none') }}</span>
      <span
        v-if="stats.current_files"
      >{{ tr('chat.checkpoint_stats_current', {
        files: stats.current_files,
        size: fmtBytes(stats.current_bytes ?? 0),
      }) }}</span>
      <span
        v-else-if="stats.store_files"
      >{{ tr('chat.checkpoint_stats_store', {
        files: stats.store_files,
        size: fmtBytes(stats.store_bytes ?? 0),
      }) }}</span>
    </div>
    <div
      v-if="needsVcs"
      class="cp-vcs"
    >
      <div class="cp-vcs-text">{{ tr('chat.checkpoint_need_vcs') }}</div>
      <button
        type="button"
        class="cp-btn cp-btn-primary"
        :disabled="enabling"
        @click="requestEnableVcs"
      >
        {{ enabling ? tr('chat.checkpoint_enable_vcs_running') : tr('chat.checkpoint_enable_vcs') }}
      </button>
    </div>
    <div
      v-if="health && health.count > 0"
      class="cp-blocked"
      role="alert"
    >
      <div class="cp-blocked-title">
        {{ tr('chat.checkpoint_blocked_title', { n: health.count }) }}
      </div>
      <div class="cp-blocked-body">
        {{ tr('chat.checkpoint_blocked_body') }}
      </div>
      <ul class="cp-blocked-paths">
        <li
          v-for="p in health.tracked_blacklisted.slice(0, 6)"
          :key="p"
        >{{ p }}</li>
      </ul>
      <div
        v-if="health.tracked_blacklisted.length > 6"
        class="cp-hint"
      >{{ tr('chat.checkpoint_blocked_more', { n: health.tracked_blacklisted.length - 6 }) }}</div>
    </div>
    <details
      v-if="settings"
      class="cp-settings"
    >
      <summary>{{ tr('chat.checkpoint_settings') }}</summary>
      <label class="cp-setting-row">
        <span>{{ tr('chat.checkpoint_settings_index') }}</span>
        <select v-model="settings.index_mode">
          <option value="ask">{{ tr('chat.checkpoint_settings_index_ask') }}</option>
          <option value="stage">{{ tr('chat.checkpoint_settings_index_stage') }}</option>
          <option value="reset">{{ tr('chat.checkpoint_settings_index_reset') }}</option>
        </select>
      </label>
      <label class="cp-setting-row cp-setting-check">
        <input
          v-model="settings.trust_filters"
          type="checkbox"
        >
        <span>{{ tr('chat.checkpoint_settings_trust') }}</span>
      </label>
      <label class="cp-setting-row">
        <span>{{ tr('chat.checkpoint_settings_tier') }}</span>
        <select v-model.number="settings.metadata_tier">
          <option :value="1">
            {{ tr('chat.checkpoint_settings_tier_1') }}
          </option>
          <option :value="2">
            {{ tr('chat.checkpoint_settings_tier_2') }}
          </option>
          <option :value="3">
            {{ tr('chat.checkpoint_settings_tier_3') }}
          </option>
        </select>
      </label>
      <label class="cp-setting-col">
        <span>{{ tr('chat.checkpoint_settings_extra_blacklist') }}</span>
        <textarea
          v-model="extraBlacklistText"
          rows="2"
          :placeholder="tr('chat.checkpoint_settings_extra_blacklist_placeholder')"
        />
      </label>
      <button
        type="button"
        class="cp-btn"
        :disabled="settingsSaving"
        @click="saveSettings"
      >{{ settingsSaving ? tr('chat.checkpoint_settings_saving') : tr('chat.checkpoint_settings_save') }}</button>
    </details>
    <div
      v-if="!items.length"
      class="cp-empty"
    >{{ tr('chat.checkpoint_empty') }}</div>
    <template
      v-for="section in laneSections"
      :key="section.id"
    >
      <div class="cp-lane">
        <div class="cp-lane-head">
          <span class="cp-lane-name">{{ section.name }}</span>
          <span class="cp-lane-count">{{ section.items.length }}</span>
          <span
            v-if="section.detached"
            class="cp-badge"
          >{{ tr('chat.checkpoint_lane_detached') }}</span>
          <span
            v-if="section.incoming"
            class="cp-lane-switch"
            :title="tr('chat.checkpoint_lane_switch_hint', {
              from: section.incoming.from_branch || tr('chat.checkpoint_branch_unknown'),
              to: section.incoming.to_branch || tr('chat.checkpoint_branch_unknown'),
            })"
          >
            {{ tr('chat.checkpoint_lane_switch', {
              from: section.incoming.from_branch || '—',
              by: section.incoming.detected_by === 'tool'
                ? tr('chat.checkpoint_lane_switch_tool')
                : tr('chat.checkpoint_lane_switch_external'),
            }) }}
          </span>
        </div>
        <div
          v-for="c in section.items"
          :key="c.id"
          class="cp-row"
          :class="{ 'cp-row-changed': c.branch_changed }"
        >
      <div class="cp-row-main">
      <div class="cp-head">
        <span class="cp-seq">#{{ c.seq }}</span>
        <span class="cp-kind">{{ kindLabel(c.kind) }}</span>
        <span
          v-if="c.branch_changed"
          class="cp-badge cp-badge-warn"
          :title="tr('chat.checkpoint_branch_changed_hint')"
        >{{ tr('chat.checkpoint_branch_changed') }}</span>
        <span
          class="cp-branch"
          :class="{ 'cp-branch-unknown': !c.branch_name }"
          :title="branchHint(c)"
        >{{ branchText(c) }}</span>
        <span
          v-if="c.session_id"
          class="cp-session"
          :title="tr('chat.checkpoint_session', { id: c.session_id })"
        >{{ c.session_id.slice(0, 8) }}</span>
        <span
          v-if="c.label"
          class="cp-label"
        >{{ c.label }}</span>
        <span
          v-if="c.applied_at"
          class="cp-badge"
          :title="tr('chat.checkpoint_applied_at', { at: when(c.applied_at) })"
        >{{ tr('chat.checkpoint_applied') }}</span>
        <span
          v-if="c.state !== 'ok'"
          class="cp-badge cp-badge-warn"
          :title="tr('chat.checkpoint_not_ok', { state: c.state })"
        >{{ c.state }}</span>
        <span class="cp-time">{{ when(c.created_at) }}</span>
      </div>
      <div class="cp-meta">
        <span>{{ tr('chat.checkpoint_files', { n: c.file_count }) }}</span>
        <span
          v-if="c.skipped_count"
          class="cp-warn"
        >{{ tr('chat.checkpoint_skipped', { n: c.skipped_count }) }}</span>
        <span
          v-if="c.error_code"
          class="cp-warn"
        >{{ c.error_code }}</span>
      </div>
      <div
        v-if="c.error_msg"
        class="cp-reason"
      >{{ tr('chat.checkpoint_error_reason', { reason: c.error_msg }) }}</div>
      </div>
      <div class="cp-actions">
        <button
          type="button"
          class="cp-btn"
          :disabled="!canRestore(c) || !!previewing"
          :aria-busy="previewing === c.id"
          @click="doPreview(c)"
        >
          {{ previewing === c.id ? tr('chat.checkpoint_preview_running') : tr('chat.checkpoint_preview') }}
        </button>
        <button
          type="button"
          class="cp-btn cp-btn-primary"
          :disabled="!canRestore(c)"
          :aria-busy="restoring === c.id"
          :title="c.state === 'ok' ? '' : tr('chat.checkpoint_cannot_restore')"
          @click="requestRestore(c)"
        >
          {{ restoring === c.id ? tr('chat.checkpoint_restoring') : tr('chat.checkpoint_restore') }}
        </button>
      </div>
        </div>
      </div>
    </template>

    <button
      v-if="hasMore"
      type="button"
      class="cp-btn cp-load-more"
      :disabled="loadingMore"
      @click="loadMore"
    >{{ loadingMore ? tr('common.loading') : tr('chat.checkpoint_load_more') }}</button>

    <div
      v-if="previewError"
      class="cp-preview is-bad"
    >
      <div class="cp-preview-head">
        {{ tr('chat.checkpoint_preview_failed') }}
      </div>
      <div class="cp-result-line">
        {{ previewError }}
      </div>
    </div>
    <div
      v-else-if="preview"
      class="cp-preview"
    >
      <div class="cp-preview-head">
        <span>{{ tr('chat.checkpoint_preview_title', {
          seq: preview.checkpoint.seq,
          kind: kindLabel(preview.checkpoint.kind),
        }) }}</span>
        <button
          type="button"
          class="cp-btn"
          :title="tr('common.close')"
          @click="preview = null"
        >
          ×
        </button>
      </div>
      <div class="cp-result-line">
        {{ tr('chat.checkpoint_preview_counts', {
          restored: preview.result.restored.length,
          added: preview.result.added.length,
          removed: preview.result.removed.length,
        }) }}
      </div>
      <div
        v-if="preview.result.untracked_omitted"
        class="cp-result-line cp-result-warn"
      >{{ tr('chat.checkpoint_preview_omitted') }}</div>
      <div
        v-if="!previewSections(preview.result).length"
        class="cp-result-line"
      >{{ tr('chat.checkpoint_preview_empty') }}</div>
      <div
        v-for="section in previewSections(preview.result)"
        :key="section.key"
        class="cp-preview-section"
      >
        <div
          class="cp-preview-label"
          :class="{ 'cp-result-warn': section.tone === 'warn' }"
        >
          {{ section.label }} ({{ section.paths.length }})
        </div>
        <ul class="cp-preview-paths">
          <li
            v-for="p in section.paths.slice(0, PREVIEW_PATH_LIMIT)"
            :key="p"
          >
            {{ p }}
          </li>
        </ul>
        <div
          v-if="section.paths.length > PREVIEW_PATH_LIMIT"
          class="cp-result-line"
        >
          …
        </div>
      </div>
    </div>

    <div
      v-if="lastResult"
      class="cp-result"
      :class="{ 'is-bad': !lastResult.ok }"
    >
      <div class="cp-result-head">
        {{ lastResult.ok ? tr('chat.checkpoint_result_ok') : tr('chat.checkpoint_result_partial') }}
      </div>
      <div
        v-if="lastResult.written.length"
        class="cp-result-line"
      >{{ tr('chat.checkpoint_result_written', { n: lastResult.written.length }) }}</div>
      <div
        v-if="lastResult.added.length"
        class="cp-result-line"
      >{{ tr('chat.checkpoint_result_added', { n: lastResult.added.length }) }}</div>
      <div
        v-if="lastResult.deleted.length"
        class="cp-result-line"
      >{{ tr('chat.checkpoint_result_deleted', { n: lastResult.deleted.length }) }}</div>
      <div
        v-if="lastResult.skipped_removed.length"
        class="cp-result-line cp-result-warn"
      >
        {{ tr('chat.checkpoint_result_skipped', { n: lastResult.skipped_removed.length }) }}
      </div>
      <div
        v-if="lastResult.protected_removed.length"
        class="cp-result-line cp-result-warn"
      >{{ tr('chat.checkpoint_result_protected', { n: lastResult.protected_removed.length }) }}</div>
      <div
        v-if="lastResult.sparse_skipped?.length"
        class="cp-result-line cp-result-warn"
      >{{ tr('chat.checkpoint_result_sparse', { n: lastResult.sparse_skipped.length }) }}</div>
      <div
        v-if="lastResult.filters_neutralized?.length"
        class="cp-result-line"
      >{{ tr('chat.checkpoint_result_filters_neutralized', { n: lastResult.filters_neutralized.length }) }}</div>
      <div
        v-if="lastResult.lfs_fetched?.length"
        class="cp-result-line"
      >{{ tr('chat.checkpoint_result_lfs_fetched', { n: lastResult.lfs_fetched.length }) }}</div>
      <div
        v-if="lastResult.unsupported.length"
        class="cp-result-line"
      >{{ tr('chat.checkpoint_result_unsupported', { n: lastResult.unsupported.length }) }}</div>
      <div
        v-if="lastResult.metadata_failed?.length"
        class="cp-result-line cp-result-warn"
      >{{ tr('chat.checkpoint_result_metadata_failed', { n: lastResult.metadata_failed.length }) }}</div>
      <ul
        v-if="lastResult.metadata_failed?.length"
        class="cp-result-failed cp-result-metadata"
      >
        <li
          v-for="(f, i) in lastResult.metadata_failed"
          :key="i"
        >{{ f.path }}: {{ f.error || '-' }}</li>
      </ul>
      <div
        v-if="metadataDegraded && lastResult.ok"
        class="cp-result-line cp-result-warn"
        data-testid="cp-metadata-degraded"
      >
        {{ tr('chat.checkpoint_result_metadata_degraded', {
          tier: metadataDegraded.tier,
          missing: metadataDegraded.missing,
        }) }}
      </div>
      <div
        v-if="lastResult.index_stale?.length"
        class="cp-result-line cp-result-warn"
      >{{ tr('chat.checkpoint_result_index_stale', { n: lastResult.index_stale.length }) }}</div>
      <div
        v-if="lastResult.index_stale?.length"
        class="cp-result-actions"
      >
        <button
          type="button"
          class="cp-btn"
          :disabled="!!indexApplying"
          @click="requestIndexAction('stage')"
        >{{ indexApplying === 'stage' ? tr('chat.checkpoint_restoring') : tr('chat.checkpoint_index_stage') }}</button>
        <button
          type="button"
          class="cp-btn cp-btn-danger"
          :disabled="!!indexApplying"
          @click="requestIndexAction('reset')"
        >{{ indexApplying === 'reset' ? tr('chat.checkpoint_restoring') : tr('chat.checkpoint_index_reset') }}</button>
      </div>
      <button
        v-if="lastIndexPatch || lastIndexPatchSha"
        type="button"
        class="cp-btn"
        @click="downloadIndexPatch"
      >{{ tr('chat.checkpoint_index_patch_download') }}</button>
      <button
        v-if="lastResult.skipped_removed.length"
        type="button"
        class="cp-btn cp-btn-danger"
        :disabled="!!restoring"
        @click="requestDeleteNew"
      >
        {{ restoring ? tr('chat.checkpoint_restoring') : tr('chat.checkpoint_delete_new', { n: lastResult.skipped_removed.length }) }}
      </button>
      <ul
        v-if="lastResult.failed.length"
        class="cp-result-failed"
      >
        <li
          v-for="(f, i) in lastResult.failed"
          :key="i"
        >{{ f.path || '-' }}: {{ f.error }}</li>
      </ul>
    </div>

    <div
      v-if="canAdmin"
      class="cp-gc"
    >
      <button
        type="button"
        class="cp-btn"
        :disabled="gcLoading"
        :aria-busy="gcLoading"
        @click="requestGc"
      >
        {{ gcLoading ? tr('chat.checkpoint_gc_running') : tr('chat.checkpoint_gc') }}
      </button>
      <div
        v-if="gcResult"
        class="cp-result-line"
      >
        {{ tr('chat.checkpoint_gc_result', {
          n: gcResult.deleted,
          size: fmtBytes(gcResult.freed_bytes),
          kept: gcResult.referenced,
        }) }}
        <span v-if="gcResult.dry_run">{{ tr('chat.checkpoint_gc_dry') }}</span>
      </div>
    </div>
  </template>
</template>

<style scoped>
.cp-empty { padding: 10px 12px; font-size: var(--fs-sm); color: var(--text-tertiary); }
.cp-vcs {
  margin-block: 8px;
  margin-inline: 12px;
  padding: 8px 10px;
  border-radius: 4px;
  background: var(--bg-card);
  font-size: var(--fs-sm);
}
.cp-vcs-text {
  color: var(--text-secondary);
  line-height: 1.5;
}
.cp-vcs .cp-btn-primary { margin-block-start: 6px; }
.cp-error { padding: 10px 12px; font-size: var(--fs-sm); color: var(--danger); }
.cp-lane { border: var(--hairline-width) solid var(--border-subtle); border-radius: var(--sig-radius-card); margin-bottom: var(--space-3); overflow: hidden; }
.cp-lane-head {
  display: flex; align-items: center; gap: var(--space-2); flex-wrap: wrap;
  padding: 6px 12px; background: var(--bg-subtle);
  border-bottom: var(--hairline-width) solid var(--border-subtle);
  font-size: var(--fs-xs);
}
.cp-lane-name { color: var(--text-primary); font-weight: var(--fw-semibold); }
.cp-lane-count { color: var(--text-tertiary); }
.cp-lane-switch { color: var(--text-secondary); }
.cp-row-changed { border-inline-start: 2px solid var(--warning); }
.cp-row {
  position: relative;
  display: flex;
  align-items: flex-start;
  gap: var(--space-3);
  padding-block: 8px;
  padding-inline: 22px 12px;
  border-bottom: var(--hairline-width) solid var(--border-subtle);
  font-size: var(--fs-sm);
  transition: background var(--dur-fast) ease;
}
.cp-row::before {
  content: '';
  position: absolute;
  inset-block: 0;
  inset-inline-start: 12px;
  inline-size: var(--hairline-width);
  background: var(--border-subtle);
}
.cp-row::after {
  content: '';
  position: absolute;
  inset-block-start: 14px;
  inset-inline-start: 8px;
  inline-size: 7px;
  block-size: 7px;
  border-radius: 50%;
  background: var(--accent);
  box-shadow: 0 0 0 3px var(--bg-card);
}
.cp-row:hover { background: var(--bg-subtle); }
.cp-row:last-child { border-bottom: none; }
.cp-row:has(.cp-badge-warn)::after { background: var(--danger); }
.cp-row-main { flex: 1; min-inline-size: 0; display: flex; flex-direction: column; gap: 2px; }
.cp-head { display: flex; align-items: center; gap: 6px; flex-wrap: wrap; min-inline-size: 0; }
.cp-toolbar { display: flex; justify-content: flex-end; margin-bottom: 6px; }
.cp-blocked {
  margin-bottom: var(--space-3); padding: var(--space-3);
  border: var(--hairline-width) solid var(--danger);
  border-radius: var(--sig-radius-card);
  background: color-mix(in srgb, var(--danger) 8%, transparent);
}
.cp-blocked-title { color: var(--danger); font-weight: var(--fw-semibold); font-size: var(--fs-sm); }
.cp-blocked-body { margin-top: 4px; color: var(--text-secondary); font-size: var(--fs-xs); line-height: 1.5; }
.cp-blocked-paths {
  margin: 6px 0 0; padding-inline-start: 18px;
  color: var(--text-primary); font-family: var(--font-mono, monospace); font-size: var(--fs-xs);
  overflow-wrap: anywhere;
}
.cp-hint { margin-top: 4px; color: var(--text-tertiary); font-size: var(--fs-xs); }
.cp-seq { color: var(--text-secondary); font-variant-numeric: tabular-nums; }
.cp-kind { color: var(--text-primary); }
.cp-branch {
  max-width: 22ch; overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
  padding: 0 5px; border-radius: var(--radius-sm);
  background: var(--bg-subtle); color: var(--text-secondary);
  font-family: var(--font-mono, monospace); font-size: var(--fs-xs);
}
.cp-branch-unknown { color: var(--text-tertiary); font-family: inherit; }
.cp-session { color: var(--text-tertiary); font-family: var(--font-mono, monospace); font-size: var(--fs-xs); }
.cp-label { color: var(--text-secondary); }
.cp-time { margin-inline-start: auto; color: var(--text-tertiary); }
.cp-badge {
  padding: 0 4px; border-radius: 3px; font-size: var(--fs-xs);
  background: var(--bg-card); color: var(--text-secondary);
}
.cp-badge-warn { color: var(--danger); }
.cp-meta {
  display: flex; gap: 8px; margin-top: 2px; color: var(--text-tertiary);
}
.cp-warn { color: var(--warn, var(--danger)); }
.cp-reason {
  margin-block-start: 2px;
  color: var(--warn, var(--danger));
  overflow-wrap: anywhere;
}
.cp-actions {
  flex: none;
  display: flex;
  align-items: center;
  gap: 6px;
  padding-block-start: 1px;
}
.cp-btn {
  border: var(--hairline-width) solid var(--border-subtle);
  border-radius: var(--sig-radius-button);
  background: var(--bg-card);
  cursor: pointer;
  padding: 3px 10px;
  font-size: var(--fs-xs);
  color: var(--text-secondary);
  white-space: nowrap;
  transition: color var(--dur-fast) ease, border-color var(--dur-fast) ease,
    background var(--dur-fast) ease;
}
.cp-btn:hover:not(:disabled) { color: var(--text-primary); border-color: var(--border-default); }
.cp-btn:disabled { opacity: 0.5; cursor: not-allowed; }
.cp-btn-primary {
  color: var(--text-inverse);
  background: var(--accent);
  border-color: var(--accent);
  font-weight: var(--fw-medium);
}
.cp-btn-primary:hover:not(:disabled) {
  color: var(--text-inverse);
  filter: brightness(1.06);
}
.cp-btn-danger {
  color: var(--danger);
  border-color: color-mix(in srgb, var(--danger) 40%, transparent);
  margin-top: 4px;
}
.cp-btn-danger:hover:not(:disabled) { color: var(--danger); filter: brightness(1.05); }
.cp-btn:focus-visible {
  outline: var(--focus-ring-width) solid var(--focus-ring-color);
  outline-offset: var(--focus-ring-offset);
}
@media (max-width: 640px) {
  .cp-row { flex-direction: column; gap: 6px; }
  .cp-actions { padding-inline-start: 2px; }
}
.cp-result {
  margin: 8px 12px; padding: 8px;
  border-radius: 4px; font-size: var(--fs-sm);
  background: var(--bg-card); color: var(--text-secondary);
}
.cp-result.is-bad { color: var(--danger); }
.cp-result-head { font-weight: 500; margin-bottom: 4px; }
.cp-result-line { line-height: 1.6; }
.cp-result-warn { color: var(--warn, var(--danger)); }
.cp-result-actions { display: flex; flex-wrap: wrap; gap: 6px; margin-block: 4px; }
.cp-load-more { margin: 6px 12px; }
.cp-settings {
  margin: 8px 12px; padding: 6px 8px;
  border-radius: 4px; font-size: var(--fs-sm);
  background: var(--bg-card); color: var(--text-secondary);
}
.cp-settings summary { cursor: pointer; }
.cp-setting-row {
  display: flex; align-items: center; justify-content: space-between;
  gap: 8px; margin-block-start: 6px;
}
.cp-setting-check { justify-content: flex-start; }
.cp-setting-row select { max-width: 60%; }
.cp-setting-col { display: flex; flex-direction: column; gap: 4px; margin-block-start: 6px; }
.cp-setting-col textarea {
  width: 100%; box-sizing: border-box; resize: vertical;
  padding: 4px 6px;
  border: 1px solid var(--border); border-radius: 4px;
  background: var(--bg-input, var(--bg-card)); color: var(--text-primary);
  font-family: var(--font-mono, monospace); font-size: var(--fs-xs);
}
.cp-result-failed { margin: 4px 0 0; padding-inline-start: 18px; }
.cp-stats {
  display: flex; flex-wrap: wrap; gap: 8px;
  padding: 6px 12px;
  font-size: var(--fs-xs);
  color: var(--text-tertiary);
  border-bottom: var(--hairline-width) solid var(--border-subtle);
}
.cp-preview {
  margin: 8px 12px; padding: 8px;
  border-radius: 4px; font-size: var(--fs-sm);
  background: var(--bg-card); color: var(--text-secondary);
}
.cp-preview.is-bad { color: var(--danger); }
.cp-preview-head {
  display: flex; align-items: center; justify-content: space-between;
  font-weight: 500; margin-bottom: 4px;
}
.cp-preview-section { margin-top: 6px; }
.cp-preview-label { color: var(--text-secondary); }
.cp-preview-paths {
  margin: 2px 0 0; padding-inline-start: 18px;
  max-height: 180px; overflow-y: auto;
  overflow-wrap: anywhere;
}
.cp-gc {
  padding: 8px 12px;
  border-top: var(--hairline-width) solid var(--border-subtle);
  font-size: var(--fs-sm);
}
</style>
