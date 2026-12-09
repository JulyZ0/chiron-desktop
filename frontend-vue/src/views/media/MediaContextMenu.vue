<script setup lang="ts">
import { computed, h } from 'vue'
import { Dropdown, Menu, type MenuProps } from 'ant-design-vue'
import { useI18n } from 'vue-i18n'

import { buildMenuDescriptors, type MenuAction, type MenuModel } from './menuModel'

const props = defineProps<{
  model: MenuModel
  disabled?: boolean
}>()

const emit = defineEmits<{
  (e: 'select', action: MenuAction): void
}>()

const { t } = useI18n()

const menuItems = computed<MenuProps['items']>(() => {
  type Item = NonNullable<MenuProps['items']>[number]

  const items: Item[] = []
  for (const d of buildMenuDescriptors(props.model)) {
    if (d.dividerBefore) items.push({ type: 'divider' } as Item)
    const label = t(d.labelKey)
    items.push({
      key: d.action,
      label: d.shortcut
        ? h('span', { class: 'ctx-label-row' }, [
            h('span', { class: 'ctx-label' }, label),
            h('span', { class: 'ctx-shortcut' }, d.shortcut),
          ])
        : label,
      disabled: d.disabled,
      title: d.disabled && d.reasonKey ? t(d.reasonKey) : undefined,
    } as Item)
  }
  return items
})

function onMenuClick(info: { key: string | number }): void {
  emit('select', String(info.key) as MenuAction)
}
</script>

<template>
  <Dropdown
    :trigger="['contextmenu']"
    :disabled="props.disabled"
    placement="bottomLeft"
  >
    <div class="ctx-trigger">
      <slot />
    </div>
    <template #overlay>
      <Menu
        class="ctx-menu"
        :items="menuItems"
        @click="onMenuClick"
      />
    </template>
  </Dropdown>
</template>

<style scoped>
.ctx-trigger { display: contents; }

.ctx-menu { min-width: 200px; }

.ctx-label-row {
  display: flex;
  align-items: center;
  gap: 24px;
  justify-content: space-between;
}

.ctx-label { flex: 1; }

.ctx-shortcut {
  color: var(--text-tertiary);
  font-size: var(--fs-xs);
  font-variant-numeric: tabular-nums;
}
</style>
