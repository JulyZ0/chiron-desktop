<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { message } from 'ant-design-vue'
import { useI18n } from 'vue-i18n'
import {
  getTakeoverSegment,
  interruptAgentRun,
  interruptTakeover,
  listTakeovers,
} from '../../api'

const { t } = useI18n()

const POLL_MS = 5000
const TICK_MS = 1000

interface ActiveSegment {
  sessionId: string
  takeoverId: string
  startedAt: number
  tokensUsed: number
  budget: number
}

const segment = ref<ActiveSegment | null>(null)
const stopping = ref(false)
const nowMs = ref(Date.now())

let pollTimer: ReturnType<typeof setInterval> | null = null
let tickTimer: ReturnType<typeof setInterval> | null = null
let polling = false

const visible = computed(() => segment.value !== null)

const elapsedText = computed(() => {
  if (!segment.value) return ''
  const total = Math.max(0, Math.floor((nowMs.value - segment.value.startedAt) / 1000))
  const h = Math.floor(total / 3600)
  const m = Math.floor((total % 3600) / 60)
  const s = total % 60
  const pad = (n: number) => String(n).padStart(2, '0')
  return h > 0 ? `${h}:${pad(m)}:${pad(s)}` : `${m}:${pad(s)}`
})

const budgetLeft = computed(() => {
  if (!segment.value) return null
  if (!segment.value.budget) return null
  return Math.max(0, segment.value.budget - segment.value.tokensUsed)
})

async function refresh() {
  if (polling) return
  polling = true
  try {
    const items = await listTakeovers()
    const enabled = items.filter((it) => it.enabled)
    if (!enabled.length) {
      segment.value = null
      return
    }

    const snaps = await Promise.all(
      enabled.map((it) =>
        getTakeoverSegment(it.session_id).catch(() => null),
      ),
    )

    for (let i = 0; i < enabled.length; i += 1) {
      const snap = snaps[i]
      if (!snap || snap.known === false) continue
      if (!snap.active) continue
      const started = snap.started_at ? Date.parse(String(snap.started_at)) : Date.now()
      segment.value = {
        sessionId: snap.session_id || enabled[i].session_id,
        takeoverId: snap.takeover_id || enabled[i].id,
        startedAt: Number.isNaN(started) ? Date.now() : started,
        tokensUsed: enabled[i].tokens_used_today || 0,
        budget: enabled[i].daily_token_budget || 0,
      }
      return
    }

    const anyKnown = snaps.some((s) => s !== null && s.known !== false)
    if (!anyKnown && segment.value) return

    segment.value = null
  } catch {
  } finally {
    polling = false
  }
}

async function stopTakeover() {
  if (!segment.value || stopping.value) return
  stopping.value = true
  const { sessionId, takeoverId } = segment.value
  try {
    const [, takeResult] = await Promise.all([
      interruptAgentRun(sessionId),
      interruptTakeover(sessionId, takeoverId).catch(() => null),
    ])
    segment.value = null
    if (takeResult?.disabled) {
      message.success(t('agent.superagent_interrupt_disabled'))
    } else {
      message.success(t('agent.superagent_stopped'))
    }
  } finally {
    stopping.value = false
    void refresh()
  }
}

onMounted(() => {
  void refresh()
  pollTimer = setInterval(() => void refresh(), POLL_MS)
  tickTimer = setInterval(() => {
    nowMs.value = Date.now()
  }, TICK_MS)
})

onUnmounted(() => {
  if (pollTimer) clearInterval(pollTimer)
  if (tickTimer) clearInterval(tickTimer)
  pollTimer = null
  tickTimer = null
})
</script>

<template>
  <Teleport to="body">
    <div
      v-if="visible"
      class="tk-overlay"
      role="dialog"
      aria-modal="true"
      :aria-label="$t('agent.superagent_overlay_title')"
    >
      <div class="tk-overlay-card">
        <div class="tk-overlay-pulse" aria-hidden="true">
          <span class="tk-overlay-dot" />
        </div>
        <h2 class="tk-overlay-title">
          {{ $t('agent.superagent_overlay_title') }}
        </h2>
        <p class="tk-overlay-sub">
          {{ $t('agent.superagent_overlay_input_locked') }}
        </p>

        <dl class="tk-overlay-stats">
          <div class="tk-overlay-stat">
            <dt>{{ $t('agent.superagent_overlay_elapsed') }}</dt>
            <dd class="tk-mono">
              {{ elapsedText }}
            </dd>
          </div>
          <div class="tk-overlay-stat">
            <dt>{{ $t('agent.superagent_overlay_spent') }}</dt>
            <dd class="tk-mono">
              {{ segment?.tokensUsed ?? 0 }} tokens
            </dd>
          </div>
          <div class="tk-overlay-stat">
            <dt>{{ $t('agent.superagent_overlay_budget') }}</dt>
            <dd class="tk-mono">
              {{ budgetLeft === null ? $t('agent.superagent_overlay_unlimited') : `${budgetLeft} tokens` }}
            </dd>
          </div>
        </dl>

        <button
          type="button"
          class="tk-overlay-stop"
          :disabled="stopping"
          @click="stopTakeover"
        >
          {{ stopping ? $t('agent.superagent_overlay_stopping') : $t('agent.superagent_stop') }}
        </button>
        <p class="tk-overlay-hint">
          {{ $t('agent.superagent_stop_text') }}
        </p>
      </div>
    </div>
  </Teleport>
</template>

<style scoped>
.tk-overlay {
  position: fixed;
  inset: 0;
  z-index: var(--z-takeover);
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 24px;
  background: var(--takeover-scrim);
  backdrop-filter: blur(6px);
  cursor: not-allowed;
}

.tk-overlay-card {
  width: 100%;
  max-width: 420px;
  padding: 28px 24px 20px;
  border-radius: var(--radius-lg, 12px);
  background: var(--bg-card, #fff);
  box-shadow: var(--takeover-card-shadow);
  text-align: center;
  cursor: default;
}

.tk-overlay-pulse { display: flex; justify-content: center; margin-bottom: 12px; }
.tk-overlay-dot {
  width: 10px;
  height: 10px;
  border-radius: 50%;
  background: var(--primary, #1677ff);
  box-shadow: 0 0 0 0 var(--primary, #1677ff);
  animation: tk-pulse var(--dur-pulse) ease-out infinite;
}
@keyframes tk-pulse {
  0% { box-shadow: 0 0 0 0 var(--takeover-ring); }
  70% { box-shadow: 0 0 0 12px transparent; }
  100% { box-shadow: 0 0 0 0 transparent; }
}

.tk-overlay-title {
  margin: 0 0 6px;
  font-size: var(--fs-xl);
  font-weight: var(--fw-semibold, 600);
  color: var(--text-primary);
}
.tk-overlay-sub {
  margin: 0 0 18px;
  font-size: var(--fs-sm);
  line-height: 1.6;
  color: var(--text-secondary);
}

.tk-overlay-stats {
  display: grid;
  grid-template-columns: repeat(3, 1fr);
  gap: 12px;
  margin: 0 0 20px;
  padding: 12px 0;
  border-top: var(--hairline-width) solid var(--border-card, var(--border));
  border-bottom: var(--hairline-width) solid var(--border-card, var(--border));
}
.tk-overlay-stat { display: flex; flex-direction: column; gap: 4px; }
.tk-overlay-stat dt { font-size: var(--fs-xs); color: var(--text-secondary); }
.tk-overlay-stat dd { margin: 0; font-size: var(--fs-sm); color: var(--text-primary); }
.tk-mono { font-variant-numeric: tabular-nums; }

.tk-overlay-stop {
  width: 100%;
  padding: 10px 16px;
  border: none;
  border-radius: var(--radius-md, 8px);
  background: var(--danger, #d4380d);
  color: var(--takeover-stop-fg);
  font-size: var(--fs-base);
  font-weight: var(--fw-medium, 500);
  cursor: pointer;
  transition: opacity var(--dur-fast);
}
.tk-overlay-stop:hover:not(:disabled) { opacity: 0.88; }
.tk-overlay-stop:disabled { opacity: 0.6; cursor: not-allowed; }
.tk-overlay-stop:focus-visible { outline: 2px solid var(--takeover-stop-fg); outline-offset: 2px; }

.tk-overlay-hint {
  margin: 10px 0 0;
  font-size: var(--fs-xs);
  line-height: 1.5;
  color: var(--text-secondary);
}

@media (prefers-reduced-motion: reduce) {
  .tk-overlay-dot { animation: none; }
}
</style>
