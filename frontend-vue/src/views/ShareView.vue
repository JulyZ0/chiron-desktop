<script setup lang="ts">
import { copyTextOrThrow } from '../utils/clipboard'
import { ref, computed, onMounted, watch } from 'vue'
import { useRoute } from 'vue-router'
import MarkdownIt from 'markdown-it'
import type { Token } from 'markdown-it'
import DOMPurify from 'dompurify'
import { getPublicShare } from '../api'
import type { PublicShare } from '../api'
import { splitThinking, stripUserInputTag } from '../components/chat/chat-types'
import PageSkeleton from '../components/common/PageSkeleton.vue'
import EmptyState from '../components/common/EmptyState.vue'
import { useI18n } from 'vue-i18n'

import { errorStatus, errorCode } from '../utils/apiError'
const { t } = useI18n()

const route = useRoute()

const share = ref<PublicShare | null>(null)
const loading = ref(true)
const error = ref('')
const canRetry = ref(false)
const passwordRequired = ref(false)
const password = ref('')
const passwordError = ref('')
const passwordSubmitting = ref(false)

type ShareTheme = 'auto' | 'light' | 'dark'
type ShareWidth = 'narrow' | 'wide'
type ShareFont = 'small' | 'medium' | 'large'

const DISPLAY_STORAGE_KEY = 'chiron.share.display'
const display = ref<{ theme: ShareTheme; width: ShareWidth; font: ShareFont }>({
  theme: 'auto',
  width: 'narrow',
  font: 'medium',
})

try {
  const raw = localStorage.getItem(DISPLAY_STORAGE_KEY)
  if (raw) {
    const saved = JSON.parse(raw) as Partial<typeof display.value>
    if (saved.theme === 'auto' || saved.theme === 'light' || saved.theme === 'dark') display.value.theme = saved.theme
    if (saved.width === 'narrow' || saved.width === 'wide') display.value.width = saved.width
    if (saved.font === 'small' || saved.font === 'medium' || saved.font === 'large') display.value.font = saved.font
  }
} catch {
}

watch(display, value => {
  try {
    localStorage.setItem(DISPLAY_STORAGE_KEY, JSON.stringify(value))
  } catch {
  }
}, { deep: true })

const themeChoices = [
  { value: 'auto', label: 'common.share_display_auto' },
  { value: 'light', label: 'common.share_display_light' },
  { value: 'dark', label: 'common.share_display_dark' },
] as const
const widthChoices = [
  { value: 'narrow', label: 'common.share_display_narrow' },
  { value: 'wide', label: 'common.share_display_wide' },
] as const
const fontChoices = [
  { value: 'small', label: 'common.share_display_small' },
  { value: 'medium', label: 'common.share_display_medium' },
  { value: 'large', label: 'common.share_display_large' },
] as const

const SHARE_DEADLINE_MS = 10_000

let loadSeq = 0

const md = new MarkdownIt({ html: false, linkify: true, breaks: true })
md.renderer.rules.fence = (tokens: Token[], idx: number) => {
  const token = tokens[idx]
  const lang = md.utils.escapeHtml((token.info || '').trim().toLowerCase() || 'code')
  const code = md.utils.escapeHtml(token.content)
  const encoded = encodeURIComponent(token.content)
  return `<div class="code-block"><div class="code-block-head"><span class="code-lang">${lang}</span><button type="button" class="code-copy" data-code="${encoded}">${t('common.copy')}</button></div><pre><code>${code}</code></pre></div>`
}

function renderMarkdown(src: string): string {
  try {
    return DOMPurify.sanitize(md.render(src), {
      ALLOWED_TAGS: ['p', 'br', 'strong', 'em', 'code', 'pre', 'ul', 'ol', 'li', 'a', 'blockquote', 'h1', 'h2', 'h3', 'h4', 'h5', 'h6', 'span', 'div', 'table', 'thead', 'tbody', 'tr', 'th', 'td', 'hr', 'del', 'sup', 'sub', 'button'],
      ALLOWED_ATTR: ['href', 'target', 'rel', 'class', 'data-code', 'type'],
      ALLOW_DATA_ATTR: true,
      FORBID_TAGS: ['style', 'script', 'iframe', 'object', 'embed', 'form', 'input', 'textarea', 'select', 'marquee', 'link', 'meta'],
      FORBID_ATTR: ['style', 'onerror', 'onload', 'onclick', 'onmouseover', 'onfocus', 'onblur', 'onchange', 'onsubmit', 'onreset', 'onkeydown', 'onkeyup', 'onkeypress'],
    })
  } catch {
    return md.utils.escapeHtml(src)
  }
}

const messages = computed(() =>
  (share.value?.messages ?? []).map(m => {
    const { reasoning, body } = splitThinking(
      stripUserInputTag(String(m.content ?? '')),
      { loose: true },
    )
    return { ...m, reasoning, body }
  }),
)

function handleClick(e: MouseEvent) {
  const btn = (e.target as HTMLElement).closest('.code-copy') as HTMLElement | null
  if (!btn) return
  const code = decodeURIComponent(btn.dataset.code || '')
  if (!code) return
  copyTextOrThrow(code).then(() => {
    btn.textContent = t('common.copiedExcl')
    setTimeout(() => { btn.textContent = t('common.copy') }, 2000)
  }).catch(() => { })
}

function withDeadline<T>(promise: Promise<T>, ms: number): Promise<T> {
  return new Promise<T>((resolve, reject) => {
    const timer = setTimeout(() => {
      reject(new Error('share: deadline exceeded'))
    }, ms)
    promise.then(
      (value) => { clearTimeout(timer); resolve(value) },
      (err) => { clearTimeout(timer); reject(err) },
    )
  })
}

async function loadShare() {
  const seq = ++loadSeq
  const id = String(route.params.token || route.params.id || '')

  loading.value = true
  error.value = ''
  canRetry.value = false
  passwordError.value = ''
  share.value = null

  try {
    if (!id) throw new Error('share: missing token')
    const request = password.value ? getPublicShare(id, password.value) : getPublicShare(id)
    const data = await withDeadline(request, SHARE_DEADLINE_MS)
    if (!data || !Array.isArray(data.messages)) throw new Error('share: malformed payload')
    if (seq === loadSeq) {
      share.value = data
      passwordRequired.value = false
    }
  } catch (e) {
    if (seq !== loadSeq) return
    const status = errorStatus(e)
    const code = errorCode(e)
    if (code === 'share_locked') {
      passwordRequired.value = true
      passwordError.value = t('errors.share_locked')
    } else if (code === 'share_password_required') {
      passwordRequired.value = true
      if (password.value) passwordError.value = t('errors.share_password_wrong')
    } else if (code === 'share_revoked') {
      error.value = t('common.this_share_was_deleted_by_its_creator')
    } else if (code === 'share_view_limit') {
      error.value = t('errors.share_view_limit_reached')
    } else if (status === 410 || status === 404) {
      error.value = t('errors.share_does_not_exist_or_has_expired')
    } else {
      error.value = t('errors.load_failed_please_retry_later')
      canRetry.value = true
    }
  } finally {
    if (seq === loadSeq) loading.value = false
  }
}

async function submitPassword() {
  if (passwordSubmitting.value) return
  const value = password.value.trim()
  if (!value) {
    passwordError.value = t('errors.share_password_empty')
    return
  }
  password.value = value
  passwordSubmitting.value = true
  try {
    await loadShare()
  } finally {
    passwordSubmitting.value = false
  }
}

onMounted(loadShare)

function formatDate(iso: string): string {
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return ''
  return t('common.year_month_day_hh_mm', {
    year: d.getFullYear(), month: d.getMonth() + 1, day: d.getDate(),
    hh: String(d.getHours()).padStart(2, '0'), mm: String(d.getMinutes()).padStart(2, '0'),
  })
}
</script>

<template>
  <div
    class="share-page"
    :data-theme="display.theme"
    :data-width="display.width"
    :data-font="display.font"
  >
    <header class="share-header">
      <div class="share-brand">
        <span class="share-brand-mark">MC</span>
        <span>{{ $t('chat.chiron_conversation_share') }}</span>
      </div>
      <div class="share-display">
        <div
          class="share-display-group"
          role="group"
          :aria-label="$t('common.share_display_theme')"
        >
          <span class="share-display-label">{{ $t('common.share_display_theme') }}</span>
          <button
            v-for="opt in themeChoices"
            :key="opt.value"
            type="button"
            :class="{ active: display.theme === opt.value }"
            :aria-pressed="display.theme === opt.value"
            @click="display.theme = opt.value"
          >
            {{ $t(opt.label) }}
          </button>
        </div>
        <div
          class="share-display-group"
          role="group"
          :aria-label="$t('common.share_display_width')"
        >
          <span class="share-display-label">{{ $t('common.share_display_width') }}</span>
          <button
            v-for="opt in widthChoices"
            :key="opt.value"
            type="button"
            :class="{ active: display.width === opt.value }"
            :aria-pressed="display.width === opt.value"
            @click="display.width = opt.value"
          >
            {{ $t(opt.label) }}
          </button>
        </div>
        <div
          class="share-display-group"
          role="group"
          :aria-label="$t('common.share_display_font')"
        >
          <span class="share-display-label">{{ $t('common.share_display_font') }}</span>
          <button
            v-for="opt in fontChoices"
            :key="opt.value"
            type="button"
            :class="{ active: display.font === opt.value }"
            :aria-pressed="display.font === opt.value"
            @click="display.font = opt.value"
          >
            {{ $t(opt.label) }}
          </button>
        </div>
      </div>
    </header>

    <main class="share-main">
      <PageSkeleton
        v-if="loading"
        variant="detail"
        :rows="4"
      />
      <form
        v-else-if="passwordRequired"
        class="share-password"
        @submit.prevent="submitPassword"
      >
        <h2 class="share-password-title">
          {{ $t('errors.share_password_required_title') }}
        </h2>
        <p class="share-password-hint">
          {{ $t('errors.share_password_required_hint') }}
        </p>
        <label
          class="share-password-field"
          for="share-password-input"
        >
          <input
            id="share-password-input"
            v-model="password"
            class="share-password-input"
            type="password"
            autocomplete="off"
            :placeholder="$t('errors.share_password_placeholder')"
            :aria-invalid="passwordError ? 'true' : 'false'"
          >
        </label>
        <p
          v-if="passwordError"
          class="share-password-error"
          role="alert"
        >
          {{ passwordError }}
        </p>
        <button
          type="submit"
          class="share-password-submit"
          :disabled="passwordSubmitting"
        >
          {{ $t('errors.share_password_submit') }}
        </button>
      </form>
      <div
        v-else-if="error"
        class="share-error"
      >
        <EmptyState
          size="page"
          :description="error"
        />
        <button
          v-if="canRetry"
          type="button"
          class="share-retry"
          @click="loadShare"
        >
          {{ $t('common.retry') }}
        </button>
      </div>
      <template v-else-if="share">
        <div class="share-head">
          <h1 class="share-title">
            {{ share.title || $t('chat.new_conversation') }}
          </h1>
          <div class="share-meta">
            {{ $t('chat.date_n_messages', { date: formatDate(share.created_at), n: share.messages.length }) }}
          </div>
        </div>

        <div
          class="share-thread"
          data-click-delegate
          @click="handleClick"
        >
          <div
            v-for="(m, i) in messages"
            :key="i"
            class="share-msg"
            :class="m.role"
          >
            <div class="share-msg-bubble">
              <details
                v-if="m.reasoning"
                class="share-msg-reasoning"
              >
                <summary>{{ $t('chat.reasoning_process') }}</summary>
                <div class="share-msg-reasoning-body">
                  {{ m.reasoning }}
                </div>
              </details>
              <div
                v-if="m.role === 'assistant'"
                class="share-msg-text"
                v-html="renderMarkdown(m.body)"
              />
              <div
                v-else
                class="share-msg-text"
              >
                {{ m.body }}
              </div>
            </div>
          </div>
        </div>
      </template>
    </main>

    <footer class="share-footer">
      {{ $t('common.chiron_generated_this_page_is_viewable_by_anyone_with_the_link') }}
    </footer>
  </div>
</template>

<style scoped>
.share-page { min-height: var(--app-height); display: flex; flex-direction: column; background: var(--bg-page); color: var(--text-primary); }
.share-page[data-theme="light"] {
  color-scheme: light;
  --bg-page: #ffffff; --bg-card: #ffffff; --bg-secondary: #f6f8fa; --bg-hover: #eef1f4; --bg-code: #f6f8fa;
  --text-primary: #1f2328; --text-secondary: #424a53; --text-tertiary: #6e7781; --text-muted: #6e7781;
  --border: #d0d7de; --bubble-user: #0969da; --bubble-user-text: #ffffff;
}
.share-page[data-theme="dark"] {
  color-scheme: dark;
  --bg-page: #0d1117; --bg-card: #161b22; --bg-secondary: #21262d; --bg-hover: #21262d; --bg-code: #0d1117;
  --text-primary: #e6edf3; --text-secondary: #c9d1d9; --text-tertiary: #8b949e; --text-muted: #8b949e;
  --border: #30363d; --bubble-user: #1f6feb; --bubble-user-text: #ffffff;
}
.share-page[data-width="wide"] .share-main { max-width: 1080px; }
.share-page[data-font="small"] .share-msg-text { font-size: var(--fs-md); line-height: 25px; }
.share-page[data-font="small"] .share-msg.user .share-msg-bubble { font-size: var(--fs-base); line-height: 22px; }
.share-page[data-font="large"] .share-msg-text { font-size: var(--fs-xl); line-height: 31px; }
.share-page[data-font="large"] .share-msg.user .share-msg-bubble { font-size: var(--fs-xl); line-height: 26px; }
.share-header { height: 52px; display: flex; align-items: center; justify-content: space-between; gap: 12px; padding: 0 24px; border-bottom: var(--hairline-width) solid var(--border); background: var(--bg-card); }
.share-display { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; justify-content: flex-end; }
.share-display-group { display: inline-flex; align-items: center; gap: 2px; padding: 2px; border: var(--hairline-width) solid var(--border); border-radius: var(--radius-md); background: var(--bg-page); }
.share-display-label { padding: 0 4px; font-size: var(--fs-sm); color: var(--text-tertiary); }
.share-display button {
  min-height: 28px; padding: 4px 8px; cursor: pointer;
  font-family: inherit; font-size: var(--fs-sm); color: var(--text-secondary);
  background: transparent; border: none; border-radius: calc(var(--radius-md) - 2px);
}
.share-display button:hover { background: var(--bg-hover); }
.share-display button.active { background: var(--primary); color: var(--on-solid); }
.share-display button:focus-visible { outline: 2px solid var(--primary); outline-offset: 1px; }
.share-brand { display: flex; align-items: center; gap: 8px; font-size: var(--fs-base); font-weight: var(--fw-semibold); color: var(--text-primary); }
.share-brand-mark { width: 22px; height: 22px; border-radius: var(--radius-md); background: linear-gradient(135deg, var(--primary), var(--primary-dark)); color: var(--on-solid); font-weight: var(--fw-bold); font-size: var(--fs-xs); display: inline-flex; align-items: center; justify-content: center; }
.share-main { flex: 1; width: 100%; max-width: 748px; margin: 0 auto; padding: 32px 24px 60px; min-width: 0; }
.share-head { margin-bottom: 24px; }
.share-title { font-size: var(--fs-2xl); line-height: 30px; font-weight: var(--fw-bold); margin: 0 0 6px; word-break: break-word; }
.share-meta { font-size: var(--fs-sm); color: var(--text-tertiary); }
.share-thread { display: flex; flex-direction: column; gap: 18px; }
.share-error { display: flex; flex-direction: column; align-items: center; gap: 16px; }
.share-password { max-width: 360px; margin: 48px auto 0; display: flex; flex-direction: column; gap: 10px; }
.share-password-title { margin: 0; font-size: var(--fs-xl); line-height: 26px; font-weight: var(--fw-semibold); color: var(--text-primary); }
.share-password-hint { margin: 0; font-size: var(--fs-sm); line-height: 20px; color: var(--text-secondary); }
.share-password-field { display: block; }
.share-password-input {
  width: 100%; box-sizing: border-box; min-height: 40px; padding: 8px 12px;
  font-family: inherit; font-size: var(--fs-lg); color: var(--text-primary);
  background: var(--bg-card); border: var(--hairline-width) solid var(--border);
  border-radius: var(--radius-md);
}
.share-password-input:focus-visible { outline: 2px solid var(--primary); outline-offset: 1px; border-color: var(--primary); }
.share-password-error { margin: 0; font-size: var(--fs-sm); color: var(--danger, #d4380d); }
.share-password-submit {
  min-height: 40px; padding: 8px 18px; cursor: pointer;
  font-family: inherit; font-size: var(--fs-base); font-weight: var(--fw-semibold); color: var(--on-solid);
  background: var(--primary); border: none; border-radius: var(--radius-md);
}
.share-password-submit:disabled { opacity: 0.6; cursor: default; }
.share-password-submit:focus-visible { outline: 2px solid var(--primary); outline-offset: 2px; }
.share-retry {
  min-height: 36px; padding: 8px 18px; cursor: pointer;
  font-family: inherit; font-size: var(--fs-base); color: var(--text-primary);
  background: var(--bg-card); border: var(--hairline-width) solid var(--border);
  border-radius: var(--radius-md);
  transition: background-color var(--dur-normal), border-color var(--dur-normal);
}
.share-retry:hover { background: var(--bg-hover); border-color: var(--primary); }
.share-retry:focus-visible { outline: 2px solid var(--primary); outline-offset: 2px; }
.share-msg { display: flex; }
.share-msg.user { justify-content: flex-end; }
.share-msg-bubble { min-width: 0; max-width: 100%; }
.share-msg.user .share-msg-bubble {
  max-width: min(525px, 100%);
  padding: 10px 16px;
  background: var(--bubble-user); color: var(--bubble-user-text);
  border-radius: 22px; border-bottom-right-radius: 6px;
  font-size: var(--fs-md); line-height: 24px; white-space: pre-wrap; word-break: break-word;
}
.share-msg-text { font-size: var(--fs-lg); line-height: 28px; color: var(--text-primary); word-break: break-word; }
.share-msg-text :deep(p) { margin: 16px 0; }
.share-msg-text :deep(p:first-child) { margin-top: 0; }
.share-msg-text :deep(h1) { font-size: var(--fs-3xl); line-height: 34px; font-weight: var(--fw-bold); margin: 32px 0 16px; }
.share-msg-text :deep(h2) { font-size: var(--fs-2xl); line-height: 32px; font-weight: var(--fw-bold); margin: 32px 0 16px; }
.share-msg-text :deep(h3) { font-size: var(--fs-2xl); line-height: 30px; font-weight: var(--fw-bold); margin: 32px 0 16px; }
.share-msg-text :deep(ul), .share-msg-text :deep(ol) { padding-inline-start: 24px; margin: 16px 0; }
.share-msg-text :deep(li) { margin: 4px 0; }
.share-msg-text :deep(blockquote) { margin: 16px 0; padding: 6px 12px; border-inline-start: 3px solid var(--primary); background: var(--bg-hover); border-radius: var(--radius-md); }
.share-msg-text :deep(a) { color: var(--primary); text-decoration: none; }
.share-msg-text :deep(a:hover) { text-decoration: underline; }
.share-msg-text :deep(code) { font-family: var(--font-mono); font-size: 0.9em; background: var(--bg-secondary); padding: 2px 6px; border-radius: var(--radius-md); }
.share-msg-text :deep(.code-block) { margin: 16px 0; background: var(--bg-code); border-radius: var(--radius-xl); overflow: hidden; max-width: 100%; }
.share-msg-text :deep(.code-block-head) { display: flex; justify-content: space-between; align-items: center; padding: 8px 14px; background: var(--bg-secondary); }
.share-msg-text :deep(.code-lang) { font-family: var(--font-mono); font-size: var(--fs-sm); color: var(--text-primary); }
.share-msg-text :deep(.code-copy) { background: none; border: none; color: var(--text-tertiary); cursor: pointer; font-family: inherit; font-size: var(--fs-sm); padding: 4px 10px; min-height: 32px; border-radius: var(--radius-md); transition: color var(--dur-normal), background-color var(--dur-normal); }
.share-msg-text :deep(.code-copy:hover) { color: var(--primary); background: var(--bg-hover); }
.share-msg-text :deep(pre) { margin: 0 !important; padding: 16px; overflow-x: auto; white-space: pre; word-break: normal; -webkit-overflow-scrolling: touch; }
.share-msg-text :deep(pre code) { background: none; padding: 0; font-size: 0.9em; color: var(--text-code); }
.share-msg-text :deep(table) { border-collapse: collapse; margin: 16px 0; width: 100%; }
.share-msg-text :deep(th), .share-msg-text :deep(td) { border: var(--hairline-width) solid var(--border); padding: 8px 12px; text-align: start; }
.share-msg-text :deep(th) { background: var(--bg-secondary); font-weight: var(--fw-semibold); }
.share-footer { padding: 18px 24px; text-align: center; font-size: var(--fs-sm); color: var(--text-muted); border-top: var(--hairline-width) solid var(--border); }

@media (max-width: 640px) {
  .share-header { height: auto; min-height: 48px; padding: 8px 16px; flex-wrap: wrap; }
  .share-display { justify-content: flex-start; }
  .share-display-label { display: none; }
  .share-main { padding: 20px 16px 40px; }
  .share-title { font-size: var(--fs-xl); line-height: 26px; }
  .share-msg.user .share-msg-bubble { font-size: var(--fs-base); line-height: 22px; padding: 8px 12px; }
  .share-msg-text { font-size: var(--fs-md); line-height: 26px; }
  .share-msg-text :deep(h1) { font-size: var(--fs-2xl); line-height: 28px; margin: 24px 0 12px; }
  .share-msg-text :deep(h2) { font-size: var(--fs-xl); line-height: 26px; margin: 24px 0 12px; }
  .share-msg-text :deep(h3) { font-size: var(--fs-lg); line-height: 24px; margin: 24px 0 12px; }
  .share-msg-text :deep(pre) { padding: 12px; font-size: var(--fs-sm); }
  .share-msg-text :deep(table) { display: block; overflow-x: auto; -webkit-overflow-scrolling: touch; }
  .share-footer { padding: 14px 16px; font-size: var(--fs-xs); }
}

@media (max-width: 576px) {
  .share-msg-text :deep(.code-copy) { min-height: 40px; padding: 8px 14px; font-size: var(--fs-sm); }
}

@media (prefers-reduced-motion: reduce) {
  .share-page { animation: none; transition: none; }
}
</style>
