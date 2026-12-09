<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { Select, message } from 'ant-design-vue'
import { listTools } from '../../api'
import type { ToolInfo } from '../../utils/toolList'

import { useI18n } from 'vue-i18n'
const { t: tr } = useI18n()
const props = defineProps<{ modelValue: string }>()
const emit = defineEmits<{ (e: 'update:modelValue', value: string): void }>()

const tools = ref<ToolInfo[]>([])
const loading = ref(true)
const picked = ref<string[]>([])

type ToolEntry = string | { name?: unknown }

function configuredNames(): Set<string> {
  try {
    const parsed: unknown = JSON.parse(props.modelValue || '[]')
    if (!Array.isArray(parsed)) return new Set()
    const names = (parsed as ToolEntry[])
      .map(item => (typeof item === 'string' ? item : item?.name))
      .filter((name): name is string => typeof name === 'string' && name.length > 0)
    return new Set(names)
  } catch {
    return new Set()
  }
}

onMounted(async () => {
  try {
    tools.value = await listTools()
  } catch {
    tools.value = []
  } finally {
    loading.value = false
  }
  const configured = configuredNames()
  picked.value = tools.value.filter(t => configured.has(t.name)).map(t => t.name)
})

const options = computed(() => tools.value.map(t => ({
  value: t.name,
  label: t.description ? `${t.name} — ${t.description}` : t.name,
})))

function onChange(value: unknown) {
  const names = (Array.isArray(value) ? value : value == null ? [] : [value]).map(item => String(item))
  picked.value = names

  let handwritten: ToolEntry[] = []
  let parseFailed = false
  try {
    const parsed = JSON.parse(props.modelValue || '[]')
    if (Array.isArray(parsed)) handwritten = parsed as ToolEntry[]
    else if (props.modelValue.trim()) parseFailed = true
  } catch {
    parseFailed = !!props.modelValue.trim()
  }
  if (parseFailed) {
    message.warning(tr('agent.existing_tool_config_was_not_valid_json_and_has_been_rewritten_per_this_selection'))
  }

  const known = new Set(tools.value.map(t => t.name))
  const keep = handwritten.filter(item => {
    const name = typeof item === 'string' ? item : item?.name
    return typeof name === 'string' && name && !known.has(name)
  })

  const chosen = tools.value
    .filter(t => names.includes(t.name))
    .map(t => (t.parameters === undefined
      ? { name: t.name, description: t.description }
      : { name: t.name, description: t.description, parameters: t.parameters }))

  emit('update:modelValue', JSON.stringify([...keep, ...chosen]))
}
</script>

<template>
  <div class="tool-picker">
    <Select
      mode="multiple"
      :value="picked"
      :options="options"
      :loading="loading"
      :placeholder="$t('agent.pick_from_the_engine_s_available_tools_including_plugin_provided_ones')"
      allow-clear
      show-search
      option-filter-prop="label"
      class="tool-picker-select"
      @update:value="onChange"
    />
    <p class="tool-picker-hint">
      {{ $t('agent.checkboxes_write_to_the_config_above_hand_written_entries_are_kept_after_installing_a_plugin_its_tools_also_appear_here') }}
    </p>
  </div>
</template>

<style scoped>
.tool-picker {
  margin-top: var(--space-2);
}

.tool-picker-select {
  width: 100%;
}

.tool-picker-hint {
  margin: var(--space-2) 0 0;
  font-size: var(--fs-sm);
  color: var(--text-secondary);
}
</style>
