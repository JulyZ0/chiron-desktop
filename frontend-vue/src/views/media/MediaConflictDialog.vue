<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { Checkbox, Modal, Select } from 'ant-design-vue'
import { useI18n } from 'vue-i18n'

import { uniqueName, type ConflictChoice } from './clipboard'
import { buildConflictDialog } from './dialogs'

const props = defineProps<{
  open: boolean
  conflicts: readonly { id: string; name: string }[]
  existingNames: ReadonlySet<string>
  loading?: boolean
}>()

const emit = defineEmits<{
  (e: 'update:open', value: boolean): void
  (e: 'confirm', choices: Map<string, ConflictChoice>): void
}>()

const { t } = useI18n()

const choices = ref<Map<string, ConflictChoice>>(new Map())
const applyAll = ref(false)

watch(
  () => props.open,
  (open) => {
    if (!open) return
    const fresh = new Map<string, ConflictChoice>()
    for (const c of props.conflicts) fresh.set(c.id, 'skip')
    choices.value = fresh
    applyAll.value = false
  },
  { immediate: true },
)

const dialog = computed(() =>
  buildConflictDialog(props.conflicts, choices.value, props.existingNames, uniqueName),
)

const choiceOptions = computed(() => [
  { value: 'replace', label: t('media.conflict_replace') },
  { value: 'skip', label: t('media.conflict_skip') },
  { value: 'keep-both', label: t('media.conflict_keep_both') },
])

function setChoice(id: string, value: ConflictChoice): void {
  const next = new Map(choices.value)
  if (applyAll.value) {
    for (const key of next.keys()) next.set(key, value)
  } else {
    next.set(id, value)
  }
  choices.value = next
}

function close(): void {
  if (props.loading) return
  emit('update:open', false)
}

function confirm(): void {
  if (props.loading) return
  emit('confirm', new Map(choices.value))
}
</script>

<template>
  <Modal
    :open="props.open"
    :title="t(dialog.titleKey)"
    :ok-text="t('common.confirm')"
    :cancel-text="t('common.cancel')"
    :confirm-loading="props.loading"
    :mask-closable="!props.loading"
    :width="560"
    @ok="confirm"
    @cancel="close"
  >
    <p class="conflict-message">
      {{ t(dialog.messageKey, dialog.params) }}
    </p>

    <ul class="conflict-list">
      <li
        v-for="row in dialog.rows"
        :key="row.id"
        class="conflict-row"
      >
        <span
          class="conflict-name"
          :title="row.name"
        >{{ row.name }}</span>
        <span
          v-if="row.choice === 'keep-both'"
          class="conflict-preview"
        >→ {{ row.previewName }}</span>
        <Select
          :value="row.choice"
          :options="choiceOptions"
          size="small"
          class="conflict-select"
          @change="(v: unknown) => setChoice(row.id, v as ConflictChoice)"
        />
      </li>
    </ul>

    <Checkbox
      v-if="dialog.showApplyAll"
      v-model:checked="applyAll"
      class="conflict-apply-all"
    >
      {{ t('media.conflict_apply_all') }}
    </Checkbox>
  </Modal>
</template>

<style scoped>
.conflict-message {
  margin: 0 0 12px;
  color: var(--text-secondary);
  line-height: 1.6;
}

.conflict-list {
  list-style: none;
  margin: 0;
  padding: 0;
  max-height: 40vh;
  overflow-y: auto;
}

.conflict-row {
  display: flex;
  align-items: center;
  gap: 8px;
  padding-block: 6px;
  border-block-end: var(--hairline-width) solid var(--border-subtle);
}

.conflict-name {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--text-primary);
}

.conflict-preview {
  flex: none;
  font-family: var(--font-mono);
  font-size: var(--fs-xs);
  color: var(--text-tertiary);
}

.conflict-select {
  flex: none;
  width: 120px;
}

.conflict-apply-all {
  margin-block-start: 12px;
}
</style>
