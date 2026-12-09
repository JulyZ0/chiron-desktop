<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  getProjectTimeline,
  type ProjectCommit,
  type ProjectTimeline,
  type ProjectTimelineEntry,
} from '../../api/projectChanges'
import { describeApiError } from '../../utils/apiError'
import { formatSmart } from '../../utils/datetime'

const props = defineProps<{ projectId: string }>()

const emit = defineEmits<{
  (e: 'open-commit', commit: ProjectCommit): void
  (e: 'open-checkpoints'): void
}>()

const { t } = useI18n()

const loading = ref(false)
const error = ref('')
const data = ref<ProjectTimeline | null>(null)

const RENDER_LIMIT = 200

const entries = computed(() => (data.value?.entries ?? []).slice(0, RENDER_LIMIT))

const windowLabel = computed(() => {
  const value = data.value
  if (!value) return ''
  return t('chat.workbench_timeline_window', {
    commits: value.commit_count,
    checkpoints: value.checkpoint_count,
  })
})

let generation = 0

async function load() {
  if (!props.projectId) {
    data.value = null
    return
  }
  const gen = generation
  loading.value = true
  error.value = ''
  try {
    const result = await getProjectTimeline(props.projectId)
    if (gen !== generation) return
    data.value = result
  } catch (err) {
    if (gen !== generation) return
    data.value = null
    error.value = describeApiError(err)
  } finally {
    if (gen === generation) loading.value = false
  }
}

watch(
  () => props.projectId,
  () => {
    generation += 1
    data.value = null
    error.value = ''
    loading.value = false
    void load()
  },
  { immediate: true },
)

defineExpose({ reload: load })

function when(iso: string): string {
  return iso ? formatSmart(iso, iso) : '—'
}

function kindLabel(kind: string): string {
  if (kind === 'pre_turn') return t('chat.checkpoint_kind_pre')
  if (kind === 'post_turn') return t('chat.checkpoint_kind_post')
  if (kind === 'pre_restore') return t('chat.checkpoint_kind_pre_restore')
  return kind
}

function openEntry(entry: ProjectTimelineEntry) {
  if (entry.kind === 'commit' && entry.commit) {
    emit('open-commit', entry.commit)
    return
  }
  emit('open-checkpoints')
}
</script>

<template>
  <div class="tl">
    <div v-if="loading && !data" class="tl-hint">{{ t('common.loading') }}</div>
    <div v-else-if="error" class="tl-error">
      {{ error }}
      <button type="button" class="tl-btn" @click="load">{{ t('common.retry') }}</button>
    </div>
    <template v-else-if="data">
      <div class="tl-head">
        <span class="tl-window">{{ windowLabel }}</span>
        <button type="button" class="tl-btn" :disabled="loading" @click="load">
          {{ loading ? t('common.loading') : t('common.refresh') }}
        </button>
      </div>
      <p v-if="data.git_missing" class="tl-hint tl-warn">{{ t('chat.workbench_timeline_no_git') }}</p>
      <div v-if="!entries.length" class="tl-hint">{{ t('chat.workbench_timeline_empty') }}</div>
      <ul v-else class="tl-list">
        <li v-for="(entry, i) in entries" :key="`${entry.kind}-${entry.at}-${i}`">
          <button
            type="button"
            class="tl-row"
            :class="`tl-row-${entry.kind}`"
            @click="openEntry(entry)"
          >
            <span class="tl-dot" aria-hidden />
            <span class="tl-kind">
              {{ entry.kind === 'commit'
                ? t('chat.workbench_timeline_kind_commit')
                : t('chat.workbench_timeline_kind_checkpoint') }}
            </span>
            <template v-if="entry.kind === 'commit' && entry.commit">
              <span class="tl-sha">{{ entry.commit.short }}</span>
              <span class="tl-subject">{{ entry.commit.subject }}</span>
              <span class="tl-author">{{ entry.commit.author }}</span>
            </template>
            <template v-else-if="entry.checkpoint">
              <span class="tl-seq">#{{ entry.checkpoint.seq }}</span>
              <span class="tl-subject">{{ kindLabel(entry.checkpoint.kind) }}</span>
              <span
                v-if="entry.checkpoint.file_count"
                class="tl-meta"
              >{{ t('chat.checkpoint_files', { n: entry.checkpoint.file_count }) }}</span>
            </template>
            <span class="tl-time">{{ when(entry.at) }}</span>
          </button>
        </li>
      </ul>
      <p v-if="entries.length" class="tl-foot">
        {{ t('chat.workbench_timeline_open_checkpoints') }}
      </p>
    </template>
  </div>
</template>

<style scoped>
.tl { display: flex; flex-direction: column; gap: 6px; padding: 8px 10px; min-inline-size: 0; }
.tl-head { display: flex; align-items: center; justify-content: space-between; gap: 8px; }
.tl-window { font-size: var(--fs-xs); color: var(--text-tertiary); font-variant-numeric: tabular-nums; }
.tl-hint { margin: 0; font-size: var(--fs-sm); color: var(--text-secondary); padding: 6px 0; line-height: 1.55; }
.tl-warn { color: var(--warn, var(--danger)); }
.tl-error { font-size: var(--fs-sm); color: var(--danger); padding: 6px 0; }
.tl-foot { margin: 4px 0 0; font-size: var(--fs-xs); color: var(--text-tertiary); }
.tl-list { list-style: none; margin: 0; padding: 0; }
.tl-list li + li { border-top: var(--hairline-width) solid var(--border-subtle); }
.tl-row {
  inline-size: 100%;
  display: flex; align-items: center; gap: 8px;
  border: none; background: none; cursor: pointer; color: inherit;
  padding: 7px 4px; text-align: start;
  border-radius: var(--sig-radius-button);
  position: relative;
  padding-inline-start: 18px;
}
.tl-row::before {
  content: '';
  position: absolute;
  inset-block: 0;
  inset-inline-start: 7px;
  inline-size: var(--hairline-width);
  background: var(--border-subtle);
}
.tl-dot {
  position: absolute;
  inset-inline-start: 4px;
  inline-size: 7px; block-size: 7px; border-radius: 50%;
  background: var(--text-tertiary);
}
.tl-row-commit .tl-dot { background: var(--text-tertiary); }
.tl-row-checkpoint .tl-dot { background: var(--accent); }
.tl-row:hover { background: var(--bg-subtle); }
.tl-kind {
  flex: none;
  font-size: var(--fs-xs);
  color: var(--text-tertiary);
  border: var(--hairline-width) solid var(--border-subtle);
  border-radius: var(--radius-sm);
  padding: 0 4px;
}
.tl-sha { flex: none; font-family: var(--font-mono, monospace); font-size: var(--fs-xs); color: var(--text-secondary); }
.tl-seq { flex: none; font-size: var(--fs-xs); color: var(--text-secondary); font-variant-numeric: tabular-nums; }
.tl-subject {
  flex: 1; min-inline-size: 0;
  font-size: var(--fs-sm);
  overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
}
.tl-author { flex: none; font-size: var(--fs-xs); color: var(--text-tertiary); }
.tl-meta { flex: none; font-size: var(--fs-xs); color: var(--text-tertiary); }
.tl-time { flex: none; font-size: var(--fs-xs); color: var(--text-tertiary); font-variant-numeric: tabular-nums; }
.tl-btn {
  border: var(--hairline-width) solid var(--border-subtle);
  border-radius: var(--sig-radius-button);
  background: var(--bg-card); color: var(--text-secondary);
  padding: 2px 8px; font-size: var(--fs-xs); cursor: pointer;
}
.tl-btn:hover:not(:disabled) { color: var(--text-primary); }
.tl-btn:disabled { opacity: .5; cursor: not-allowed; }
@media (max-width: 640px) {
  .tl-author, .tl-meta { display: none; }
}
</style>
