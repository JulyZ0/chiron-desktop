<script setup lang="ts">
import type { ApprovalEditState } from '../../composables/useApprovalEdit'
import type { ScopedApproval, ScopedQuestion } from './interactionScope'
import ApprovalCard from './ApprovalCard.vue'
import AskCard from './AskCard.vue'

const props = defineProps<{
  approvals: readonly ScopedApproval[]
  questions: readonly ScopedQuestion[]
  remainingOf: (approval: ScopedApproval) => number
  editOf: (approval: ScopedApproval) => ApprovalEditState | undefined
}>()

const emit = defineEmits<{
  (e: 'approve', approval: ScopedApproval): void
  (e: 'reject', approval: ScopedApproval): void
  (e: 'toggle-edit', approval: ScopedApproval): void
  (e: 'edit-input', approval: ScopedApproval, value: string): void
  (e: 'submit-edit', approval: ScopedApproval): void
  (e: 'answer', question: ScopedQuestion, value: string): void
  (e: 'decline', question: ScopedQuestion): void
  (e: 'drafting', question: ScopedQuestion, active: boolean): void
}>()
</script>

<template>
  <div
    v-if="approvals.length || questions.length"
    class="attention-tray"
  >
    <div
      v-if="approvals.length"
      class="attention-zone"
    >
      <ApprovalCard
        v-for="a in approvals"
        :key="a.id"
        :approval="a"
        :remaining="remainingOf(a)"
        :edit="editOf(a)"
        @approve="emit('approve', a)"
        @reject="emit('reject', a)"
        @toggle-edit="emit('toggle-edit', a)"
        @edit-input="emit('edit-input', a, $event)"
        @submit-edit="emit('submit-edit', a)"
      />
    </div>
    <div
      v-if="questions.length"
      class="attention-zone"
    >
      <AskCard
        v-for="q in questions"
        :key="q.id"
        :question="q.question"
        :options="q.options"
        :allow-free-text="q.allowFreeText"
        :expired="!!q.expired"
        @answer="(value: string) => emit('answer', q, value)"
        @decline="emit('decline', q)"
        @drafting="(active: boolean) => emit('drafting', q, active)"
      />
    </div>
  </div>
</template>

<style scoped>
.attention-tray {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 0 20px 8px;
}
.attention-zone {
  display: flex;
  flex-direction: column;
  gap: 8px;
}
@media (max-width: 768px) {
  .attention-tray { padding: 0 12px 8px; }
}
</style>
