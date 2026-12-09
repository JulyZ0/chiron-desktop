<script setup lang="ts">
import { type Component } from 'vue'

import { Tabs, TabPane } from 'ant-design-vue'
import { useTabbedQuery } from '@/composables/useTabbedQuery'
export interface AdminTabDef {
  key: string
  label: string
  comp: Component
}

const props = defineProps<{
  routePath: string
  defaultTab: string
  tabs: AdminTabDef[]
}>()

const {
  activeTab,
  visited: mountedTabs,
  select: onTabChange,
} = useTabbedQuery({
  routePath: props.routePath,
  defaultTab: props.defaultTab,
  tabKeys: props.tabs.map(t => t.key),
})</script>

<template>
  <div class="tabbed-admin-page">
    <Tabs
      :active-key="activeTab"
      @change="onTabChange"
    >
      <TabPane
        v-for="t in tabs"
        :key="t.key"
        :tab="t.label"
      >
        <component
          :is="t.comp"
          v-if="mountedTabs.has(t.key)"
        />
      </TabPane>
    </Tabs>
  </div>
</template>

<style scoped>
.tabbed-admin-page { width: 100%; }
</style>
