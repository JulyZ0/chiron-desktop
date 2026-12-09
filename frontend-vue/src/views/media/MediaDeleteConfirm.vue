<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { Checkbox, Modal } from 'ant-design-vue'
import { useI18n } from 'vue-i18n'

import { buildDeleteConfirm, type DeleteScopeDetail } from './dialogs'

const props = defineProps<{
  open: boolean
  scope: DeleteScopeDetail
  loading?: boolean
}>()

const emit = defineEmits<{
  (e: 'update:open', value: boolean): void
  (e: 'confirm'): void
}>()

const { t } = useI18n()

const acknowledged = ref(false)
const text = computed(() => buildDeleteConfirm(props.scope))

watch(
  () => props.open,
  (open) => {
    if (open) acknowledged.value = false
  },
)

const canConfirm = computed(
  () => !props.loading && (!text.value.requireAcknowledge || acknowledged.value),
)

const okText = computed(() => {
  const n = props.scope.selectedCount
  return n > 1 ? t('media.delete_confirm_ok_many', { n }) : t('media.delete_confirm_ok')
})

function close(): void {
  if (props.loading) return
  emit('update:open', false)
}

function confirm(): void {
  if (!canConfirm.value) return
  emit('confirm')
}
</script>

<template>
  <Modal
    :open="props.open"
    :title="t(text.titleKey)"
    :ok-text="okText"
    :cancel-text="t('common.cancel')"
    :ok-button-props="{ danger: text.danger === 'strong', disabled: !canConfirm }"
    :confirm-loading="props.loading"
    :mask-closable="!props.loading"
    @ok="confirm"
    @cancel="close"
  >
    <p class="delete-message">
      {{ t(text.messageKey, text.params) }}
    </p>

    <Checkbox
      v-if="text.requireAcknowledge"
      v-model:checked="acknowledged"
      class="delete-ack"
    >
      {{ t('media.delete_confirm_ack') }}
    </Checkbox>
  </Modal>
</template>

<style scoped>
.delete-message {
  margin: 0;
  color: var(--text-secondary);
  line-height: 1.6;
}

.delete-ack {
  margin-block-start: 12px;
  color: var(--text-primary);
  line-height: 1.5;
}
</style>
