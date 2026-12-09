<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'

const props = withDefaults(defineProps<{
  toolName?: string
  args?: string
  content?: string
  submitting?: boolean
  decision?: string
  error?: string
}>(), {
  toolName: '',
  args: '',
  content: '',
  submitting: false,
  decision: '',
  error: '',
})

const { t } = useI18n()

const emit = defineEmits<{
  (e: 'decide', approved: boolean): void
  (e: 'edit', args: string): void
}>()

const prettyArgs = computed(() => {
  const raw = (props.args || '').trim()
  if (!raw) return ''
  try {
    return JSON.stringify(JSON.parse(raw), null, 2)
  } catch {
    return raw
  }
})

const editing = ref(false)
const editText = ref('')
const editError = ref('')

function validateArgsText(text: string): string {
  let parsed: unknown
  try {
    parsed = JSON.parse(text.trim())
  } catch {
    return t('errors.approval_edit_invalid_json')
  }
  if (parsed === null || typeof parsed !== 'object' || Array.isArray(parsed)) {
    return t('errors.approval_edit_must_be_json_object')
  }
  return ''
}

function toggleEdit() {
  editing.value = !editing.value
  if (editing.value) {
    editText.value = prettyArgs.value || (props.args || '')
    editError.value = validateArgsText(editText.value)
  } else {
    editError.value = ''
  }
}

function onEditInput(value: string) {
  editText.value = value
  editError.value = validateArgsText(value)
}

function submitEdit() {
  const error = validateArgsText(editText.value)
  editError.value = error
  if (error) return
  emit('edit', JSON.stringify(JSON.parse(editText.value.trim())))
}
</script>

<template>
  <div class="approval-card">
    <div class="approval-head">
      <span class="approval-tag">{{ $t('agent.sub_agent_awaiting_confirmation') }}</span>
      <span class="approval-name">{{ toolName || $t('agent.tool_call') }}</span>
      <span class="approval-hint">{{ $t('errors.please_decide_within_300_seconds_timeout_is_treated_as_rejection') }}</span>
    </div>
    <div
      v-if="content"
      class="approval-desc"
    >
      {{ content }}
    </div>
    <pre
      v-if="prettyArgs"
      class="approval-args"
    >{{ prettyArgs }}</pre>
    <div
      v-if="!decision && editing"
      class="approval-edit"
    >
      <textarea
        :value="editText"
        class="approval-edit-text"
        rows="5"
        spellcheck="false"
        :aria-label="$t('agent.edit_arguments')"
        @input="onEditInput(($event.target as HTMLTextAreaElement).value)"
      />
      <div
        v-if="editError"
        class="approval-edit-error"
      >
        {{ editError }}
      </div>
    </div>
    <div class="approval-actions">
      <span
        v-if="decision"
        class="approval-done"
      >
        {{ decision === 'approved' ? $t('common.allowed') : $t('errors.rejected') }}
      </span>
      <template v-else>
        <button
          type="button"
          class="approval-btn allow"
          :disabled="submitting"
          @click="emit('decide', true)"
        >
          {{ $t('common.allow') }}
        </button>
        <button
          type="button"
          class="approval-btn danger"
          :disabled="submitting"
          @click="emit('decide', false)"
        >
          {{ $t('errors.reject') }}
        </button>
        <button
          type="button"
          class="approval-link"
          :disabled="submitting"
          @click="toggleEdit"
        >
          {{ editing ? $t('common.cancel') : $t('agent.edit_arguments') }}
        </button>
        <button
          v-if="editing"
          type="button"
          class="approval-btn allow"
          :disabled="submitting || !!editError"
          @click="submitEdit"
        >
          {{ $t('agent.approve_with_edited_arguments') }}
        </button>
      </template>
    </div>
    <div
      v-if="error"
      class="approval-error"
    >
      {{ error }}
    </div>
  </div>
</template>

<style scoped>
.approval-card {
  background: var(--bg-card); border: var(--hairline-width) solid var(--border);
  border-inline-start: 3px solid var(--primary); border-radius: var(--sig-radius-card); padding: 8px 10px;
}
.approval-head { display: flex; align-items: center; gap: 8px; margin-bottom: 6px; }
.approval-tag {
  flex: none; font-size: var(--fs-xs); color: var(--primary);
  background: var(--primary-bg); padding: 2px 8px; border-radius: var(--sig-radius-button);
}
.approval-name { font-weight: var(--fw-semibold); font-size: var(--fs-sm); color: var(--text-primary); }
.approval-hint { margin-inline-start: auto; font-size: var(--fs-xs); color: var(--warning, var(--warning)); }
.approval-desc { font-size: var(--fs-xs); color: var(--text-secondary, #595959); margin-bottom: 6px; }
.approval-args {
  font-family: var(--font-mono); font-size: var(--fs-xs); color: var(--text-muted);
  background: var(--surface-2, rgba(127, 127, 127, 0.06));
  padding: 6px; border-radius: var(--radius-md); overflow: auto; max-height: 140px; margin: 0 0 8px;
}
.approval-actions { display: flex; align-items: center; gap: 8px; }
.approval-btn {
 border: none; border-radius: var(--radius-lg); padding: 4px 14px; font-size: var(--fs-sm); cursor: pointer;
  transition: color var(--dur-fast) ease, background-color var(--dur-fast) ease, border-color var(--dur-fast) ease;
}
.approval-btn:disabled { opacity: 0.5; cursor: default; }
.approval-btn.allow { background: var(--primary); color: var(--on-solid); }
.approval-btn.allow:hover:not(:disabled) { opacity: 0.9; }
.approval-btn.danger { background: var(--bg-hover); color: var(--text-primary); }
.approval-btn.danger:hover:not(:disabled) {
  background: var(--danger-bg, var(--error-bg)); color: var(--danger, var(--error));
}
.approval-edit { margin-bottom: 8px; }
.approval-edit-text {
  width: 100%; box-sizing: border-box; font-family: var(--font-mono); font-size: var(--fs-xs);
  color: var(--text-primary); background: var(--bg-card);
  border: var(--hairline-width) solid var(--border); border-radius: var(--radius-lg); padding: 6px 8px; resize: vertical;
}
.approval-edit-text:focus { outline: none; border-color: var(--primary); }
.approval-edit-error { margin-top: 4px; font-size: var(--fs-xs); color: var(--danger, var(--error)); }
.approval-link {
  border: none; background: none; color: var(--primary); font-size: var(--fs-sm);
  cursor: pointer; padding: 4px 2px; border-radius: var(--radius-md);
  transition: color var(--dur-fast) ease, background-color var(--dur-fast) ease, border-color var(--dur-fast) ease;
}
.approval-link:disabled { opacity: 0.5; cursor: default; }
.approval-link:hover:not(:disabled) { text-decoration: underline; }
.approval-done { font-size: var(--fs-xs); color: var(--success, #16a34a); }
.approval-error { margin-top: 6px; font-size: var(--fs-xs); color: var(--danger, var(--error)); }
</style>
