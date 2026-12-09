<script setup lang="ts">
import { ref, computed, watch } from 'vue'

export interface AskOption {
  label: string
  value?: string
}

const props = withDefaults(defineProps<{
  question: string
  options?: (string | AskOption)[]
  allowFreeText?: boolean
  expired?: boolean
}>(), {
  options: () => [],
  allowFreeText: true,
  expired: false,
})

const emit = defineEmits<{
  (e: 'answer', value: string): void
  (e: 'decline'): void
  (e: 'drafting', active: boolean): void
}>()

const draft = ref('')

watch(draft, () => emit('drafting', draft.value.trim().length > 0))

const normalized = computed<AskOption[]>(() =>
  (props.options ?? []).map(option => (typeof option === 'string' ? { label: option, value: option } : option)),
)
const hasOptions = computed(() => normalized.value.length > 0)
const showFreeText = computed(() => !hasOptions.value || props.allowFreeText)

function choose(option: AskOption) {
  if (props.expired) return
  emit('answer', option.value ?? option.label)
}

function submitDraft() {
  const text = draft.value.trim()
  if (!text || props.expired) return
  emit('answer', text)
}

function decline() {
  if (props.expired) return
  emit('decline')
}
</script>

<template>
  <div
    class="ask-card"
    :class="{ expired }"
  >
    <div class="ask-head">
      <span class="ask-tag">{{ $t('common.needs_your_answer') }}</span>
      <span
        v-if="expired"
        class="ask-expired"
      >{{ $t('errors.timed_out_you_can_continue_the_conversation') }}</span>
    </div>
    <p class="ask-question">
      {{ question }}
    </p>
    <div
      v-if="hasOptions"
      class="ask-options"
    >
      <button
        v-for="option in normalized"
        :key="option.label"
        class="ask-option btn-lg"
        type="button"
        :disabled="expired"
        @click="choose(option)"
      >
        {{ option.label }}
      </button>
    </div>
    <div
      v-if="showFreeText"
      class="ask-free"
    >
      <input
        v-model="draft"
        class="ask-input"
        type="text"
        :placeholder="hasOptions ? $t('common.you_can_also_type_your_answer_directly') : $t('common.type_your_answer_and_press_enter')"
        :disabled="expired"
        :aria-label="$t('common.answer')"
        @keydown.enter.prevent="submitDraft"
      >
      <button
        class="ask-submit btn-lg"
        type="button"
        :disabled="expired || !draft.trim()"
        @click="submitDraft"
      >
        {{ $t('common.answer') }}
      </button>
      <button
        class="ask-decline"
        type="button"
        :disabled="expired"
        @click="decline"
      >
        {{ $t('common.decline') }}
      </button>
    </div>
  </div>
</template>

<style scoped>
.ask-card {
  padding: 10px 14px;
  border: var(--hairline-width) solid var(--border); border-inline-start: 3px solid var(--accent);
  border-radius: var(--sig-radius-card);
  background: var(--bg-card);
}
.ask-card.expired { opacity: 0.66; }
.ask-head { display: flex; align-items: center; gap: 8px; margin-bottom: 6px; }
.ask-tag { font-size: var(--fs-xs); color: var(--accent); background: var(--accent-bg); padding: 2px 8px; border-radius: var(--sig-radius-card); }
.ask-expired { font-size: var(--fs-xs); color: var(--text-tertiary); }
.ask-question { margin: 0 0 10px; font-size: var(--fs-sm); line-height: 1.6; color: var(--text-primary); }
.ask-options { display: flex; flex-wrap: wrap; gap: 8px; margin-bottom: 8px; }
.ask-option {
  background: var(--bg-surface); color: var(--text-primary);
  box-shadow: inset 0 0 0 var(--hairline-width) var(--border);
  transition: box-shadow var(--dur-fast) ease, color var(--dur-fast) ease, background var(--dur-fast) ease;
}
.ask-option:hover:not(:disabled) { box-shadow: inset 0 0 0 var(--hairline-width) var(--accent); color: var(--accent); }
.ask-option:disabled { opacity: 0.5; cursor: not-allowed; }
.ask-option:active:not(:disabled) { animation: cdsPillDip var(--dur-snap) var(--ease-snap); }
.ask-option { animation: cdsPillPopUp calc(var(--dur-normal) * .4) var(--ease-out), cdsPillPopDown calc(var(--dur-normal) * .6) var(--ease-overshoot) calc(var(--dur-normal) * .4); }
.ask-option:focus-visible { outline: 2px solid var(--accent); outline-offset: 2px; }
.ask-free { display: flex; gap: 8px; }
.ask-input {
  flex: 1; min-width: 0;
  border: var(--hairline-width) solid var(--border); border-radius: var(--sig-radius-button);
  background: var(--bg-input); color: var(--text-primary);
  font-size: var(--fs-sm); line-height: 20px; padding: 5px 10px;
}
.ask-input:focus { outline: none; border-color: var(--accent); }
.ask-input:disabled { opacity: 0.5; }
.ask-submit {
  flex: none;
  border: none;
  background: var(--accent); color: var(--on-solid);
}
.ask-submit:disabled { opacity: 0.4; cursor: not-allowed; }
.ask-submit:focus-visible { outline: var(--focus-ring-width) solid var(--focus-ring-color); outline-offset: var(--focus-ring-offset); }
@media (max-width: 576px) { .ask-options { gap: 6px; } .ask-option { padding: 5px 10px; } }
</style>
