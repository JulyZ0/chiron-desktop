<script setup lang="ts">
import { computed } from 'vue'
import { Tour } from 'ant-design-vue'
import type { TourProps } from 'ant-design-vue'
import { useOnboardingTour, type TourReason } from '../../composables/useOnboardingTour'
import { useAuthStore } from '../../stores/auth'
const emit = defineEmits<{ (e: 'go-configure'): void }>()

const auth = useAuthStore()
const tour = useOnboardingTour({
  userId: () => auth.user?.id,
  isAdmin: () => auth.isAdmin,
})
const { open, current, steps, animated, finish } = tour

function onFinish(): void {
  finish()
  if (auth.isAdmin) emit('go-configure')
}

function onClose(): void {
  finish()
}

const renderedSteps = computed(() => steps.value as unknown as TourProps['steps'])

function offer(reason: TourReason, hasModel: boolean): boolean {
  return tour.offer(reason, hasModel)
}

defineExpose({ offer })
</script>

<template>
  <Tour
    :open="open"
    :current="current"
    :steps="renderedSteps"
    :animated="animated"
    :mask="true"
    @change="current = $event"
    @close="onClose"
    @finish="onFinish"
  />
</template>
