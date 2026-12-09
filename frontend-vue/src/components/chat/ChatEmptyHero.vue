<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useAuthStore } from '../../stores/auth'
import { pickDailyQuote } from '../../utils/dailyQuote'

const { t } = useI18n()
const auth = useAuthStore()

const now = ref(new Date())
let timer: ReturnType<typeof setInterval> | undefined
onMounted(() => {
  timer = setInterval(() => {
    now.value = new Date()
  }, 5 * 60_000)
})
onUnmounted(() => {
  if (timer) clearInterval(timer)
})

const displayName = computed(() => {
  const user = auth.user
  return (
    (user?.nickname || '').trim() ||
    (user?.name || '').trim() ||
    (user?.email || '').split('@')[0] ||
    ''
  )
})

function greetingKey(hour: number): string {
  if (hour < 5) return 'chat.greeting_late'
  if (hour < 9) return 'chat.greeting_early'
  if (hour < 12) return 'chat.greeting_morning'
  if (hour < 14) return 'chat.greeting_noon'
  if (hour < 18) return 'chat.greeting_afternoon'
  if (hour < 20) return 'chat.greeting_evening'
  return 'chat.greeting_night'
}

const greeting = computed(() => t(greetingKey(now.value.getHours())))
const greetingLine = computed(() => {
  const name = displayName.value
  return name
    ? t('chat.greeting_with_name', { greeting: greeting.value, name })
    : greeting.value
})

const quotes = computed(() =>
  t('chat.daily_quotes')
    .split('\n')
    .map(item => item.trim())
    .filter(Boolean),
)
const quote = computed(() => pickDailyQuote(quotes.value, now.value))
</script>

<template>
  <div class="hero">
    <div
      class="hero-aurora"
      aria-hidden
    />
    <div class="hero-content">
      <h1 class="hero-greeting">
        <span class="hero-greeting-text">{{ greetingLine }}</span>
      </h1>
      <p
        v-if="quote"
        class="hero-quote"
      >
        <span
          class="hero-quote-mark"
          aria-hidden
        >“</span>
        <span class="hero-quote-text">{{ quote }}</span>
        <span
          class="hero-quote-mark hero-quote-mark--end"
          aria-hidden
        >”</span>
      </p>
    </div>
  </div>
</template>

<style scoped>
.hero {
  position: relative;
  flex: 1;
  display: flex;
  align-items: center;
  justify-content: center;
  overflow: hidden;
}
.hero-aurora {
  position: absolute;
  inset: -30% -10% auto -10%;
  height: 80%;
  background:
    radial-gradient(ellipse 45% 55% at 50% 0%, var(--primary-bg), transparent 70%),
    radial-gradient(ellipse 35% 45% at 72% 18%, var(--accent-bg, var(--primary-bg)), transparent 72%);
  pointer-events: none;
}
.hero-content {
  position: relative;
  z-index: var(--z-content);
  width: 640px;
  max-width: calc(100vw - 48px);
  text-align: center;
  animation: hero-rise var(--dur-slow) var(--ease-out) both;
}

.hero-greeting {
  margin: 0;
  font-family: var(--font-serif);
  font-size: var(--fs-display);
  font-weight: var(--fw-light);
  line-height: 1.25;
  letter-spacing: -0.015em;
}
.hero-greeting-text {
  display: inline-block;
  background-image: linear-gradient(
    115deg,
    var(--text-primary) 0%,
    var(--text-primary) 38%,
    var(--primary) 62%,
    var(--accent) 100%
  );
  background-size: 160% 100%;
  background-position: 0% 50%;
  -webkit-background-clip: text;
  background-clip: text;
  color: transparent;
  transition: background-position var(--dur-slow) var(--ease-out);
}
.hero-greeting:hover .hero-greeting-text {
  background-position: 100% 50%;
}

.hero-quote {
  display: inline-flex;
  align-items: baseline;
  gap: 2px;
  margin: 22px 0 0;
  padding: 8px 16px 9px;
  border-radius: 999px;
  color: var(--text-secondary);
  font-family: var(--font-serif);
  font-size: var(--fs-sm);
  line-height: 1.6;
  letter-spacing: 0.01em;
  background:
    linear-gradient(var(--bg-card), var(--bg-card)) padding-box,
    linear-gradient(120deg, var(--primary-bg), var(--border-card) 45%, var(--accent-bg, var(--primary-bg))) border-box;
  border: var(--hairline-width) solid transparent;
  box-shadow: var(--sig-shadow-card);
  transition: transform var(--dur-normal) var(--ease-out),
    box-shadow var(--dur-normal) var(--ease-out),
    color var(--dur-normal) var(--ease-out);
}
.hero-quote:hover {
  transform: translateY(-1px);
  color: var(--text-primary);
  box-shadow: var(--sig-shadow-hover);
}
.hero-quote-mark {
  flex: none;
  color: var(--primary);
  font-size: 1.1em;
  line-height: 1;
  opacity: 0.85;
}
.hero-quote-mark--end {
  align-self: flex-end;
}
.hero-quote-text {
  padding-inline: 4px;
}

@keyframes hero-rise {
  from {
    opacity: 0;
    transform: translateY(8px);
  }
  to {
    opacity: 1;
    transform: translateY(0);
  }
}

@media (prefers-reduced-motion: reduce) {
  .hero-content,
  .hero-greeting-text,
  .hero-quote {
    animation: none;
    transition: none;
  }
}

@media (max-width: 576px) {
  .hero-content {
    padding: 0 16px;
  }
  .hero-greeting {
    font-size: var(--fs-3xl);
  }
  .hero-quote {
    margin-top: 16px;
    font-size: var(--fs-xs);
    white-space: normal;
  }
}
</style>
