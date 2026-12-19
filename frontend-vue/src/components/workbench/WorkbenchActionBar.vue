<script setup lang="ts">
import { useI18n } from 'vue-i18n'

const props = defineProps<{
  repo: boolean
  stageableCount: number
  stagedCount: number
  indexBusy: boolean
  commitBusy: boolean
  generateBusy: boolean
  subjectTooLong: boolean
  subjectLength: number
  verificationWarn: string
  pushDisabled: boolean
}>()

const message = defineModel<string>({ required: true })

const emit = defineEmits<{
  stageAll: [stage: boolean]
  commit: []
  generate: []
  push: []
}>()

const { t } = useI18n()

// 为什么要有 title：这一排按钮里"全部暂存"与"全部取消暂存"语义相反且相邻，
// 光靠文案区分容易误点；禁用时更要说明**为什么**不能点，否则用户只看到灰按钮。
const stageAllTitle = () => {
  if (props.indexBusy) return t('chat.workbench_index_busy_hint')
  if (!props.stageableCount) return t('chat.workbench_stage_all_empty')
  return t('chat.workbench_stage_all_hint', { n: props.stageableCount })
}

const unstageAllTitle = () => {
  if (props.indexBusy) return t('chat.workbench_index_busy_hint')
  if (!props.stagedCount) return t('chat.workbench_unstage_all_empty')
  return t('chat.workbench_unstage_all_hint', { n: props.stagedCount })
}

const pushTitle = () =>
  (props.pushDisabled ? t('chat.workbench_delivery_busy_hint') : t('chat.workbench_delivery_push'))
</script>

<template>
  <!-- 一条统一的工具栏：暂存组 | 提交组 | 推送组，用分隔线区分语义，
       避免原来两排各自 padding 造成的"零散三个按钮"观感。 -->
  <div
    v-if="repo"
    class="wb-toolbar"
    role="toolbar"
  >
    <div
      v-if="stageableCount"
      class="wb-toolbar__group"
    >
      <button
        type="button"
        class="wb-btn wb-btn-primary"
        :disabled="indexBusy"
        :title="stageAllTitle()"
        :aria-label="stageAllTitle()"
        @click="emit('stageAll', true)"
      >{{ t('chat.workbench_stage_all') }}</button>
      <button
        type="button"
        class="wb-btn"
        :disabled="indexBusy || !stagedCount"
        :title="unstageAllTitle()"
        :aria-label="unstageAllTitle()"
        @click="emit('stageAll', false)"
      >{{ t('chat.workbench_unstage_all') }}</button>
      <!-- busy 文案留在按钮组内、固定占位宽度，避免出现"多一行文字把按钮挤走"。 -->
      <span
        v-if="indexBusy"
        class="wb-toolbar__hint"
      >{{ t('common.loading') }}</span>
    </div>

    <span
      v-if="stageableCount"
      class="wb-toolbar__sep"
      aria-hidden="true"
    />

    <div class="wb-toolbar__group wb-toolbar__group--end">
      <button
        type="button"
        class="wb-btn wb-btn-ghost"
        :disabled="pushDisabled"
        :title="pushTitle()"
        :aria-label="pushTitle()"
        @click="emit('push')"
      >{{ t('chat.workbench_delivery_push') }}</button>
    </div>
  </div>

  <div
    v-if="repo && stagedCount"
    class="wb-commit"
  >
    <textarea
      v-model="message"
      rows="2"
      :placeholder="t('chat.workbench_commit_placeholder')"
      @keydown.ctrl.enter.prevent="emit('commit')"
      @keydown.meta.enter.prevent="emit('commit')"
    />
    <div class="wb-commit-actions">
      <span class="wb-commit-hint">{{ t('chat.workbench_commit_staged', { n: stagedCount }) }}</span>
      <span
        v-if="subjectTooLong"
        class="wb-commit-warn"
      >{{ t('chat.workbench_commit_subject_long', { n: subjectLength }) }}</span>
      <span
        v-if="verificationWarn"
        class="wb-commit-warn"
      >{{ verificationWarn }}</span>
      <button
        type="button"
        class="wb-btn"
        :disabled="generateBusy || commitBusy"
        @click="emit('generate')"
      >{{ generateBusy ? t('common.loading') : t('chat.workbench_commit_message_generate') }}</button>
      <button
        type="button"
        class="wb-btn wb-btn-primary"
        :disabled="!message.trim() || commitBusy"
        @click="emit('commit')"
      >{{ t('chat.workbench_commit_action_n', { n: stagedCount }) }}</button>
    </div>
  </div>
</template>

<!-- 非 scoped：这些类名在 WorkbenchPanel 的 scoped 样式里，子组件拿不到。
     只复制操作栏需要的规则，避免把整份面板样式带进来。 -->
<style>
.wb-toolbar {
  display: flex; align-items: center; gap: 8px; flex-wrap: wrap;
  padding: 8px 0 6px;
}
.wb-toolbar__group { display: flex; align-items: center; gap: 6px; }
.wb-toolbar__group--end { margin-inline-start: auto; }
.wb-toolbar__sep {
  width: var(--hairline-width); align-self: stretch; min-height: 18px;
  background: var(--border-default);
}
.wb-toolbar__hint { font-size: var(--fs-sm); color: var(--text-tertiary); }
.wb-btn-ghost {
  background: transparent;
  border-color: var(--border-default);
  color: var(--text-secondary);
}
.wb-btn-ghost:not(:disabled):hover { color: var(--text-primary); border-color: var(--border-strong, var(--border-default)); }
.wb-commit {
  display: flex; flex-direction: column; gap: 6px; padding: 8px; margin: 4px 0 8px;
  border: var(--hairline-width) solid var(--border-default);
  border-radius: var(--sig-radius-button); background: var(--panel-bg);
}
.wb-commit textarea {
  width: 100%; resize: vertical; min-height: 44px; padding: 6px 8px;
  border: var(--hairline-width) solid var(--border-default);
  border-radius: var(--sig-radius-button); background: var(--bg-page); color: var(--text-primary);
}
.wb-commit-actions { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
.wb-commit-hint { font-size: var(--fs-sm); color: var(--text-secondary); }
.wb-commit-warn { font-size: var(--fs-sm); color: var(--warning); }
.wb-commit-actions .wb-btn-primary { margin-inline-start: auto; }
.wb-commit-actions .wb-btn:disabled,
.wb-toolbar .wb-btn:disabled { opacity: 0.5; cursor: not-allowed; }
</style>
