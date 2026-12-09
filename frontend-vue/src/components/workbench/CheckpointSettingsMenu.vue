<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  getCheckpointSettings,
  saveCheckpointSettings,
  type CheckpointSettings,
} from '../../api/checkpoints'
import { describeApiError } from '../../utils/apiError'
import { notify } from '../../utils/notify'

const props = withDefaults(defineProps<{ projectId?: string }>(), { projectId: '' })
const { t: tr } = useI18n()

const open = ref(false)
const loading = ref(false)
const saving = ref(false)
const error = ref('')
const settings = ref<CheckpointSettings | null>(null)
const extraBlacklistText = ref('')

const hasProject = computed(() => !!props.projectId)

let generation = 0

function parseBlacklist(text: string): string[] {
  return text
    .split(/\r?\n/)
    .map(line => line.trim())
    .filter(Boolean)
}

function sync(next: CheckpointSettings) {
  settings.value = next
  extraBlacklistText.value = next.extra_blacklist.join('\n')
}

async function load() {
  const gen = ++generation
  const projectId = props.projectId
  if (!projectId) {
    settings.value = null
    extraBlacklistText.value = ''
    error.value = ''
    loading.value = false
    return
  }
  loading.value = true
  error.value = ''
  try {
    const next = await getCheckpointSettings(projectId)
    if (gen !== generation) return
    sync(next)
  } catch (e) {
    if (gen !== generation) return
    settings.value = null
    error.value = describeApiError(e)
  } finally {
    if (gen === generation) loading.value = false
  }
}

async function save() {
  const current = settings.value
  const projectId = props.projectId
  if (!current || !projectId || saving.value) return
  saving.value = true
  try {
    sync(await saveCheckpointSettings(projectId, {
      ...current,
      extra_blacklist: parseBlacklist(extraBlacklistText.value),
    }))
    notify.success(tr('chat.checkpoint_settings_saved'))
  } catch (e) {
    notify.error(describeApiError(e))
  } finally {
    saving.value = false
  }
}

onMounted(load)
watch(() => props.projectId, load)
</script>

<template>
  <div
    v-if="hasProject"
    class="cp-set-anchor"
  >
    <button
      type="button"
      class="cp-set-trigger"
      :title="tr('chat.checkpoint_settings')"
      :aria-label="tr('chat.checkpoint_settings')"
      :aria-expanded="open"
      @click="open = !open"
    >
      ⚙
    </button>
    <div
      v-if="open"
      class="cp-set-panel"
      role="dialog"
      :aria-label="tr('chat.checkpoint_settings')"
    >
      <div class="cp-set-title">
        {{ tr('chat.checkpoint_settings') }}
      </div>
      <p class="cp-set-hint">
        {{ tr('chat.checkpoint_settings_menu_hint') }}
      </p>
      <div
        v-if="loading"
        class="cp-set-hint"
      >
        {{ tr('common.loading') }}
      </div>
      <div
        v-else-if="error"
        class="cp-set-error"
      >
        {{ tr('chat.checkpoint_settings_load_failed') }}
        <button
          type="button"
          class="cp-set-link"
          @click="load"
        >{{ tr('common.retry') }}</button>
      </div>
      <template v-else-if="settings">
        <label class="cp-set-row">
          <span>{{ tr('chat.checkpoint_settings_index') }}</span>
          <select v-model="settings.index_mode">
            <option value="ask">
              {{ tr('chat.checkpoint_settings_index_ask') }}
            </option>
            <option value="stage">
              {{ tr('chat.checkpoint_settings_index_stage') }}
            </option>
            <option value="reset">
              {{ tr('chat.checkpoint_settings_index_reset') }}
            </option>
          </select>
        </label>
        <label class="cp-set-row cp-set-check">
          <input
            v-model="settings.trust_filters"
            type="checkbox"
          >
          <span>{{ tr('chat.checkpoint_settings_trust') }}</span>
        </label>
        <label class="cp-set-row">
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
        <label class="cp-set-col">
          <span>{{ tr('chat.checkpoint_settings_extra_blacklist') }}</span>
          <textarea
            v-model="extraBlacklistText"
            rows="3"
            :placeholder="tr('chat.checkpoint_settings_extra_blacklist_placeholder')"
          />
        </label>
        <button
          type="button"
          class="cp-set-save"
          :disabled="saving"
          @click="save"
        >
          {{ saving ? tr('chat.checkpoint_settings_saving') : tr('chat.checkpoint_settings_save') }}
        </button>
      </template>
    </div>
  </div>
</template>

<style scoped>
.cp-set-anchor { position: relative; display: inline-flex; }
.cp-set-trigger {
  display: inline-flex; align-items: center; justify-content: center;
  min-width: 22px; height: 22px; padding: 0 4px;
  border: 1px solid transparent; border-radius: 4px;
  background: transparent; color: var(--text-secondary);
  font-size: var(--fs-sm); line-height: 1; cursor: pointer;
}
.cp-set-trigger:hover { color: var(--text-primary); border-color: var(--border); }
.cp-set-trigger:focus-visible { outline: var(--focus-ring-width) solid var(--focus-ring-color); outline-offset: 1px; }
.cp-set-panel {
  position: absolute; top: calc(100% + 6px); right: 0; z-index: var(--z-dropdown);
  width: 320px; max-height: 70vh; overflow-y: auto;
  padding: 10px 12px;
  border: 1px solid var(--border); border-radius: 6px;
  background: var(--bg-card); color: var(--text-secondary);
  box-shadow: var(--shadow-lg);
  font-size: var(--fs-sm);
}
.cp-set-title { margin-bottom: 4px; color: var(--text-primary); font-weight: 500; }
.cp-set-hint { margin: 0 0 8px; font-size: var(--fs-xs); line-height: 1.5; color: var(--text-tertiary); }
.cp-set-error { color: var(--danger); font-size: var(--fs-xs); }
.cp-set-link {
  margin-inline-start: 4px; padding: 0;
  border: 0; background: none; color: var(--primary);
  font-size: inherit; cursor: pointer; text-decoration: underline;
}
.cp-set-row {
  display: flex; align-items: center; justify-content: space-between;
  gap: 8px; margin-block-start: 8px;
}
.cp-set-check { justify-content: flex-start; align-items: flex-start; }
.cp-set-row select { max-width: 60%; }
.cp-set-col { display: flex; flex-direction: column; gap: 4px; margin-block-start: 8px; }
.cp-set-col textarea {
  width: 100%; box-sizing: border-box; resize: vertical;
  padding: 4px 6px;
  border: 1px solid var(--border); border-radius: 4px;
  background: var(--bg-input, var(--bg-card)); color: var(--text-primary);
  font-family: var(--font-mono, monospace); font-size: var(--fs-xs);
}
.cp-set-save {
  margin-block-start: 10px; padding: 4px 10px;
  border: 1px solid var(--border); border-radius: 4px;
  background: var(--bg-card); color: var(--text-primary);
  font-size: var(--fs-sm); cursor: pointer;
}
.cp-set-save:disabled { opacity: 0.6; cursor: default; }
</style>
