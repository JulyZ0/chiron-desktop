<script setup lang="ts">
import { computed, onUnmounted, ref, watch } from 'vue'
import { Button, message } from 'ant-design-vue'
import { useI18n } from 'vue-i18n'
import {
  comboLabel,
  eventToCombo,
  useShortcutPreferences,
} from '../../composables/useKeyboardShortcuts'
import {
  SHORTCUT_CATALOG,
  SHORTCUT_GROUP_LABEL_KEY,
  type ShortcutGroup,
  type ShortcutSpec,
} from '../../config/shortcutCatalog'
import { useAuthStore } from '../../stores/auth'

const { t } = useI18n()
const authStore = useAuthStore()

const prefs = useShortcutPreferences({
  specs: SHORTCUT_CATALOG,
  userId: authStore.user?.id ?? null,
})

const isMac = typeof navigator !== 'undefined'
  && /mac|iphone|ipad/i.test(navigator.platform || navigator.userAgent)

const recordingId = ref<string | null>(null)

const GROUPS: readonly ShortcutGroup[] = ['navigation', 'conversation', 'panel']
const grouped = computed(() =>
  GROUPS.map(group => ({
    group,
    titleKey: SHORTCUT_GROUP_LABEL_KEY[group],
    items: SHORTCUT_CATALOG.filter(s => s.group === group),
  })).filter(g => g.items.length > 0))

function keysLabel(spec: ShortcutSpec): string {
  return comboLabel(prefs.keysOf(spec.id), isMac)
}

function defaultLabel(spec: ShortcutSpec): string {
  return comboLabel(spec.defaultKeys, isMac)
}

function isChanged(spec: ShortcutSpec): boolean {
  return prefs.keysOf(spec.id) !== spec.defaultKeys
}

function labelOf(id: string): string {
  const spec = SHORTCUT_CATALOG.find(s => s.id === id)
  return spec ? t(spec.labelKey) : id
}

function startRecording(spec: ShortcutSpec) {
  if (spec.customizable === false) return
  recordingId.value = spec.id
}

function stopRecording() {
  recordingId.value = null
}

function onRecordKeydown(e: KeyboardEvent) {
  const id = recordingId.value
  if (!id) return
  const spec = SHORTCUT_CATALOG.find(s => s.id === id)
  if (!spec) return

  e.preventDefault()
  e.stopPropagation()

  if (e.key === 'Escape') {
    stopRecording()
    return
  }
  if (e.isComposing) return

  const combo = eventToCombo(e, isMac)
  if (!combo) return

  const result = prefs.setKeys(spec.id, combo)
  if (result.ok) {
    recordingId.value = null
    message.success(`${t(spec.labelKey)} → ${comboLabel(combo, isMac)}`)
  } else {
    message.warning(t('settings.shortcut_conflict', { name: labelOf(result.conflictWith) }))
  }
}

watch(recordingId, (id, prev) => {
  if (prev && !id) document.removeEventListener('keydown', onRecordKeydown, true)
  if (id && !prev) document.addEventListener('keydown', onRecordKeydown, true)
})

function resetOne(spec: ShortcutSpec) {
  prefs.resetKeys(spec.id)
}

function resetAll() {
  prefs.resetAll()
  message.success(t('settings.shortcut_reset_all'))
}

onUnmounted(() => {
  document.removeEventListener('keydown', onRecordKeydown, true)
  recordingId.value = null
})
</script>

<template>
  <div class="shortcut-panel">
    <Alert
      class="shortcut-hint"
      type="info"
      :message="$t('settings.shortcuts_hint')"
      show-icon
    />

    <div
      v-for="section in grouped"
      :key="section.group"
      class="shortcut-group"
    >
      <div class="shortcut-group-title">
        {{ $t(section.titleKey) }}
      </div>

      <div
        v-for="spec in section.items"
        :key="spec.id"
        class="shortcut-row"
      >
        <span class="shortcut-name">{{ $t(spec.labelKey) }}</span>

        <span class="shortcut-actions">
          <Button
            v-if="isChanged(spec)"
            size="small"
            type="link"
            @click="resetOne(spec)"
          >
            {{ $t('settings.shortcut_reset') }}
          </Button>

          <Button
            v-if="recordingId === spec.id"
            size="small"
            type="primary"
            class="shortcut-key recording"
            @click="stopRecording"
          >
            {{ $t('settings.shortcut_recording') }}
          </Button>
          <Button
            v-else
            size="small"
            class="shortcut-key"
            :disabled="spec.customizable === false"
            :title="spec.customizable === false ? $t('settings.shortcut_not_customizable') : $t('settings.shortcut_change')"
            @click="startRecording(spec)"
          >
            {{ keysLabel(spec) }}
          </Button>

          <span
            v-if="spec.customizable === false"
            class="shortcut-hint-inline"
          >{{ $t('settings.shortcut_not_customizable') }}</span>
          <span
            v-else-if="isChanged(spec)"
            class="shortcut-hint-inline"
          >{{ $t('settings.shortcut_reset') }}: {{ defaultLabel(spec) }}</span>
        </span>
      </div>
    </div>

    <div class="shortcut-footer">
      <Button
        size="small"
        @click="resetAll"
      >
        {{ $t('settings.shortcut_reset_all') }}
      </Button>
    </div>
  </div>
</template>

<style scoped>
.shortcut-hint { margin-bottom: 16px; }
.shortcut-group { margin-bottom: 20px; }
.shortcut-group-title {
  font-weight: var(--fw-semibold);
  color: var(--text-primary);
  margin-bottom: 8px;
}
.shortcut-row {
  display: flex;
  align-items: center;
  gap: 12px;
  padding-block: 6px;
  border-bottom: var(--hairline-width) dashed var(--border-color, var(--border-card));
}
.shortcut-name { color: var(--text-primary); }
.shortcut-actions {
  margin-inline-start: auto;
  display: flex;
  align-items: center;
  gap: 8px;
}
.shortcut-key {
  min-width: 96px;
  font-family: var(--font-mono, 'JetBrains Mono', 'Cascadia Code', 'Fira Code', monospace);
}
.shortcut-key.recording { min-width: 160px; }
.shortcut-hint-inline { color: var(--text-secondary); font-size: var(--fs-sm); }
.shortcut-footer { margin-top: 8px; }

@media (max-width: 576px) {
  .shortcut-row { flex-wrap: wrap; }
  .shortcut-actions { margin-inline-start: 0; }
}
</style>
