<script setup lang="ts">
withDefaults(
  defineProps<{
    label?: string
  }>(),
  { label: 'Chiron' },
)
</script>

<template>
  <svg
    class="brand-mark"
    viewBox="0 0 32 32"
    role="img"
    :aria-label="label"
    xmlns="http://www.w3.org/2000/svg"
    focusable="false"
  >
    <rect
      x="1.25"
      y="1.25"
      width="29.5"
      height="29.5"
      rx="8.5"
      fill="none"
      stroke="currentColor"
      stroke-width="1.5"
      opacity="0.35"
    />
    <path
      d="M21.6 11.1a7.3 7.3 0 1 0 0 9.8"
      fill="none"
      stroke="currentColor"
      stroke-width="2.6"
      stroke-linecap="round"
    />
    <circle
      cx="22.7"
      cy="16"
      r="1.75"
      fill="currentColor"
    />
  </svg>
</template>

<style scoped>
.brand-mark {
  display: block;
  width: 24px;
  height: 24px;
  flex-shrink: 0;
  color: var(--text-primary);
}
</style>
