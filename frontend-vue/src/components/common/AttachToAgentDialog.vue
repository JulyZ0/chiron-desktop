<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { Modal, Select, message } from 'ant-design-vue'
import { listAgents, updateAgent } from '../../api'

import { useI18n } from 'vue-i18n'
const { t } = useI18n()
type AttachKind = 'kb' | 'skill' | 'plugin' | 'workflow'

const props = defineProps<{
  open: boolean
  kind: AttachKind
  value: string
  label: string
}>()

const emit = defineEmits<{
  (e: 'update:open', value: boolean): void
  (e: 'attached', agentId: string): void
}>()

const SUBJECT_LABEL = computed<Record<AttachKind, string>>(() => ({
  kb: t('knowledge.knowledge_base'),
  skill: t('agent.skill'),
  plugin: t('common.plugin'),
  workflow: t('workflow.workflow'),
}))

interface AgentOption {
  id: string
  name: string
  kb_id?: string
  skills?: string[]
  plugins?: string[]
  workflows?: string[]
}

const agents = ref<AgentOption[]>([])
const loading = ref(false)
const agentId = ref<string | undefined>(undefined)
const saving = ref(false)

const options = computed(() => agents.value.map(a => ({ value: a.id, label: a.name })))

function boundList(target: AgentOption): string[] {
  if (props.kind === 'kb') return target.kb_id ? [target.kb_id] : []
  if (props.kind === 'skill') return target.skills || []
  if (props.kind === 'workflow') return target.workflows || []
  return target.plugins || []
}

const alreadyBound = computed(() => {
  const target = agents.value.find(a => a.id === agentId.value)
  return target ? boundList(target).includes(props.value) : false
})

watch(() => props.open, async (open) => {
  if (!open) return
  agentId.value = undefined
  if (agents.value.length > 0) return
  loading.value = true
  try {
    agents.value = await listAgents()
  } catch {
    agents.value = []
    message.error(t('errors.failed_to_fetch_agent_list'))
  } finally {
    loading.value = false
  }
})

async function attach() {
  const target = agents.value.find(a => a.id === agentId.value)
  if (!target) {
    message.warning(t('agent.please_select_the_target_agent'))
    return
  }
  saving.value = true
  try {
    if (props.kind === 'kb') {
      await updateAgent(target.id, { kb_id: props.value })
    } else {
      const next = Array.from(new Set([...boundList(target), props.value]))
      const field = props.kind === 'skill'
        ? 'skills'
        : props.kind === 'workflow'
          ? 'workflows'
          : 'plugins'
      await updateAgent(target.id, { [field]: next })
    }
    message.success(t('common.assembled_into_name', { name: target.name }))
    emit('attached', target.id)
    emit('update:open', false)
  } catch (e) {
    const err = e as {
      response?: { data?: { message?: unknown; detail?: unknown; error?: unknown } }
      message?: unknown
    }
    const raw = err.response?.data
    const text = (v: unknown): string => (typeof v === 'string' ? v : '')
    const detail = text(raw?.message) || text(raw?.detail) || text(raw?.error) || text(err.message) || ''
    message.error(t('errors.assembly_failed') + (detail || t('agent.can_only_operate_agents_you_created')))
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <Modal
    :open="open"
    :title="$t('agent.assemble_to_agent')"
    :confirm-loading="saving"
    :ok-button-props="{ disabled: !agentId }"
    :ok-text="$t('common.assemble')"
    :cancel-text="$t('common.cancel')"
    @ok="attach"
    @cancel="emit('update:open', false)"
  >
    <div class="attach-form">
      <p class="attach-subject">
        {{ SUBJECT_LABEL[kind] }}：{{ label }}
      </p>
      <Select
        v-model:value="agentId"
        :options="options"
        :loading="loading"
        :placeholder="$t('agent.select_target_agent')"
        show-search
        option-filter-prop="label"
        class="attach-select"
      />
      <p
        v-if="alreadyBound"
        class="attach-hint"
      >
        {{ $t('agent.this_agent_already_has_this_item_assembled_re_assembling_has_no_effect') }}
      </p>
      <p
        v-else
        class="attach-hint"
      >
        {{ kind === 'kb'
          ? $t('agent.the_knowledge_base_is_single_valued_it_overwrites_the_agent_s_original_default_knowledge_base')
          : $t('agent.subject_will_be_appended_to_the_agent_s_existing_bindings_without_overwriting_others', { subject: SUBJECT_LABEL[kind] }) }}
      </p>
    </div>
  </Modal>
</template>

<style scoped>
.attach-form { display: flex; flex-direction: column; gap: 10px; }
.attach-subject { margin: 0; font-size: var(--fs-sm); font-weight: var(--fw-semibold); color: var(--text-primary); }
.attach-select { width: 100%; }
.attach-hint { margin: 0; font-size: var(--fs-sm); line-height: 1.6; color: var(--text-secondary); }
</style>
