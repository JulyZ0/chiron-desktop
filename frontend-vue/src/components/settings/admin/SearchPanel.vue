<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { Button, Col, Form, FormItem, Input, InputNumber, Row, Switch, Tag } from 'ant-design-vue'
import SettingsSection from './SettingsSection.vue'
import type { SearchConfigDraft, SettingsSectionState } from './types'

const { t } = useI18n()

const props = defineProps<{
  state: SettingsSectionState
  provider: 'searxng' | 'duckduckgo'
  testing: boolean
}>()

const model = defineModel<SearchConfigDraft>({ required: true })

defineEmits<{
  save: []
  discard: []
  test: []
}>()

const providerLabel = computed(() =>
  t(props.provider === 'searxng' ? 'admin.search_provider_searxng' : 'admin.search_provider_duckduckgo'),
)
</script>

<template>
  <SettingsSection
    :title="$t('admin.search_config')"
    test-id="search-config"
    :state="state"
    @save="$emit('save')"
    @discard="$emit('discard')"
  >
    <template #actions>
      <Button
        data-test="search-test"
        :loading="testing"
        :disabled="!state.ready || state.saving"
        @click="$emit('test')"
      >
        {{ $t('admin.search_test') }}
      </Button>
    </template>

    <div class="search-status">
      <Tag :color="provider === 'searxng' ? 'green' : 'blue'">
        {{ providerLabel }}
      </Tag>
      <span class="search-hint">{{ $t('admin.search_ddg_hint') }}</span>
    </div>

    <Form
      :model="model"
      layout="vertical"
      :disabled="!state.ready || state.saving"
    >
      <Row :gutter="[16, 0]">
        <Col
          :xs="24"
          :md="16"
        >
          <FormItem
            :label="$t('admin.search_base_url')"
            :extra="$t('admin.search_base_url_hint')"
          >
            <Input
              v-model:value="model.base_url"
              data-test="search-base-url"
              autocomplete="off"
              placeholder="http://127.0.0.1:8080"
            />
          </FormItem>
        </Col>
        <Col
          :xs="12"
          :md="4"
        >
          <FormItem :label="$t('admin.search_timeout')">
            <InputNumber
              v-model:value="model.timeout_seconds"
              :min="1"
              :max="60"
              style="width: 100%"
            />
          </FormItem>
        </Col>
        <Col
          :xs="12"
          :md="4"
        >
          <FormItem
            :label="$t('admin.search_allow_private')"
            :extra="$t('admin.search_allow_private_hint')"
          >
            <Switch
              v-model:checked="model.allow_private"
              data-test="search-allow-private"
            />
          </FormItem>
        </Col>
        <Col
          :xs="24"
          :md="12"
        >
          <FormItem
            :label="$t('admin.search_language')"
            :extra="$t('admin.search_language_hint')"
          >
            <Input
              v-model:value="model.language"
              autocomplete="off"
              placeholder="auto"
            />
          </FormItem>
        </Col>
      </Row>
    </Form>
  </SettingsSection>
</template>

<style scoped>
.search-status {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: var(--space-2);
  margin-block-end: var(--space-4);
}

.search-hint {
  color: var(--text-secondary);
  font-size: var(--fs-sm);
}
</style>
