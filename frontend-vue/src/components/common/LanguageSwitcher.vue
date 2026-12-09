<script setup lang="ts">
import { computed } from 'vue'
import { Dropdown, Menu } from 'ant-design-vue'
import { GlobalOutlined } from '@ant-design/icons-vue'
import { useI18n } from 'vue-i18n'
import { LANGUAGES } from '../../i18n/languages'
import { setLocale } from '../../i18n'

const props = withDefaults(defineProps<{ compact?: boolean }>(), { compact: false })

const { t, locale } = useI18n()

const options = LANGUAGES.map(l => ({ value: l.code, label: l.nativeName }))
const menuItems = LANGUAGES.map(l => ({ key: l.code, label: l.nativeName }))

const currentNativeName = computed(
  () => LANGUAGES.find(l => l.code === locale.value)?.nativeName ?? LANGUAGES[0].nativeName,
)

function onChange(value: unknown): void {
  setLocale(String(value))
}

function onMenuClick(e: { key: string | number }): void {
  setLocale(String(e.key))
}
</script>

<template>
  <Dropdown
    v-if="props.compact"
    trigger="click"
    placement="topRight"
  >
    <button
      type="button"
      class="lang-compact-btn"
      :title="`${t('common.language')}：${currentNativeName}`"
      :aria-label="`${t('common.language')}：${currentNativeName}`"
    >
      <GlobalOutlined />
    </button>
    <template #overlay>
      <Menu
        :items="menuItems"
        :selected-keys="[String(locale)]"
        @click="onMenuClick"
      />
    </template>
  </Dropdown>
  <a-select
    v-else
    :value="locale"
    :options="options"
    :aria-label="t('common.language')"
    size="small"
    class="language-switcher"
    @change="onChange"
  />
</template>

<style scoped>
.language-switcher {
  min-inline-size: 7.5rem;
}

.lang-compact-btn {
  flex: none;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 22px;
  height: 22px;
  padding: 0;
  border: none;
  border-radius: var(--radius-sm, 4px);
  background: transparent;
  color: var(--text-tertiary);
  cursor: pointer;
  transition: color var(--dur-fast) ease, background-color var(--dur-fast) ease, border-color var(--dur-fast) ease;
}
.lang-compact-btn:hover {
  color: var(--text-primary);
  background: var(--bg-hover);
}
</style>
