<script setup lang="ts">
import { copyTextOrThrow } from '../../utils/clipboard'
import { computed } from 'vue'
import { Button, Tooltip, message, type TooltipProps } from 'ant-design-vue'
import { useI18n } from 'vue-i18n'

import { formatDateTime } from '../../utils/datetime'
import { buildPropertyRows, PROPERTY_ACTIONS, type PropertySource } from './properties'
import { entryOf, type MenuAction, type MenuModel } from './menuModel'
import { LABEL_KEYS } from './menuModel'

const props = defineProps<{
  source: PropertySource
  model: MenuModel
}>()

const emit = defineEmits<{
  (e: 'action', action: MenuAction): void
}>()

const { t } = useI18n()

const rows = computed(() =>
  buildPropertyRows(props.source, (value) => formatDateTime(value, '—')),
)

const actions = computed(() =>
  PROPERTY_ACTIONS.map((action) => {
    const entry = entryOf(props.model, action)
    return {
      action,
      label: t(LABEL_KEYS[action]),
      disabled: !entry || entry.disabledReason !== '',
      reason: entry?.disabledReason ? t(entry.disabledReason) : '',
    }
  }),
)

async function copyValue(value: string): Promise<void> {
  try {
    await copyTextOrThrow(value)
    message.success(t('media.property_copied'))
  } catch {
    message.warning(t('media.property_copy_failed'))
  }
}

function tooltipOf(reason: string): TooltipProps['title'] {
  return reason || undefined
}
</script>

<template>
  <div class="props">
    <dl class="props-list">
      <div
        v-for="row in rows"
        :key="row.key"
        class="props-row"
      >
        <dt class="props-label">
          {{ t(row.labelKey) }}
        </dt>
        <dd class="props-value">
          <span
            class="props-text"
            :class="{ 'is-truncated': row.truncate }"
            :title="row.truncate ? row.value : undefined"
          >{{ row.value }}</span>
          <Tooltip
            v-if="row.copyable"
            :title="t('media.property_copy')"
            placement="top"
          >
            <Button
              type="text"
              size="small"
              class="props-copy"
              :aria-label="t('media.property_copy')"
              @click="copyValue(row.value)"
            >
              ⧉
            </Button>
          </Tooltip>
        </dd>
      </div>
    </dl>

    <div class="props-actions">
      <Tooltip
        v-for="item in actions"
        :key="item.action"
        :title="tooltipOf(item.reason)"
        placement="top"
      >
        <Button
          size="small"
          :disabled="item.disabled"
          @click="emit('action', item.action)"
        >
          {{ item.label }}
        </Button>
      </Tooltip>
    </div>
  </div>
</template>

<style scoped>
.props {
  display: flex;
  flex-direction: column;
  gap: 16px;
}

.props-list {
  margin: 0;
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.props-row {
  display: grid;
  grid-template-columns: minmax(80px, auto) 1fr;
  gap: 12px;
  align-items: baseline;
}

.props-label {
  margin: 0;
  color: var(--text-tertiary);
  font-size: var(--fs-xs);
  white-space: nowrap;
}

.props-value {
  margin: 0;
  display: flex;
  align-items: center;
  gap: 4px;
  min-width: 0;
}

.props-text {
  flex: 1;
  min-width: 0;
  color: var(--text-primary);
  word-break: break-word;
}

.props-text.is-truncated {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.props-copy {
  flex: none;
  color: var(--text-tertiary);
}

.props-copy:hover {
  color: var(--primary);
}

.props-actions {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  padding-block-start: 12px;
  border-block-start: var(--hairline-width) solid var(--border-subtle);
}
</style>
