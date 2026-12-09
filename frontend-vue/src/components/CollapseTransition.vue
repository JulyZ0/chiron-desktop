<!-- CollapseTransition - 折叠展开动画组件 -->
<template>
  <transition name="collapse">
    <slot />
  </transition>
</template>

<script setup lang="ts">
</script>

<style>
.collapse-enter-active,
.collapse-leave-active {
  transition: all var(--dur-normal) ease;
  overflow: hidden;
  transform-origin: top;
}

.collapse-enter-from,
.collapse-leave-to {
  opacity: 0;
  transform: scaleY(0);
}

.collapse-enter-to,
.collapse-leave-from {
  opacity: 1;
  transform: scaleY(1);
}

@media (prefers-reduced-motion: reduce) {
  .collapse-enter-active,
  .collapse-leave-active {
    transition: none;
  }
}
</style>
