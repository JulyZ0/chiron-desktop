import { computed, ref } from 'vue'
import { t } from '../i18n'
import { privateKey } from '../utils/privateStorage'

export const TOUR_ANCHORS = {
  input: 'chat-input',
  modelPicker: 'chat-model-picker',
  modelsAdd: 'models-add',
} as const

export type TourReason = 'no-model' | 'provider-auth'

export const TOUR_SEEN_KEY = 'chiron:chat-setup-tour'

export function anchorSelector(name: keyof typeof TOUR_ANCHORS): string {
  return `[data-tour="${TOUR_ANCHORS[name]}"]`
}

export function hasSeenTour(userId?: string | null): boolean {
  try {
    return localStorage.getItem(privateKey(TOUR_SEEN_KEY, userId)) === '1'
  } catch {
    return false
  }
}

export function markTourSeen(userId?: string | null): void {
  try {
    localStorage.setItem(privateKey(TOUR_SEEN_KEY, userId), '1')
  } catch {
  }
}

export function shouldOfferTour(opts: { reason: TourReason; hasModel: boolean }): boolean {
  return !(opts.reason === 'no-model' && opts.hasModel)
}

export function tourStepCount(seen: boolean): 1 | 3 {
  return seen ? 1 : 3
}

function prefersReducedMotion(): boolean {
  try {
    return window.matchMedia('(prefers-reduced-motion: reduce)').matches
  } catch {
    return false
  }
}

export interface TourStepLike {
  target: () => HTMLElement | null
  title: string
  description: string
  placement: 'top' | 'bottom' | 'left' | 'right'
  nextButtonProps?: { children: () => string }
}

export function buildTourSteps(opts: {
  reason: TourReason
  isAdmin: boolean
  seen: boolean
}): TourStepLike[] {
  const byAnchor = (name: keyof typeof TOUR_ANCHORS) => () =>
    document.querySelector<HTMLElement>(anchorSelector(name))

  if (opts.reason === 'provider-auth') {
    return [
      {
        target: byAnchor('modelPicker'),
        title: t('chat.tour_provider_auth_title'),
        description: t('chat.tour_provider_auth_desc'),
        placement: 'top',
        nextButtonProps: { children: () => (opts.isAdmin ? t('chat.tour_go_configure') : t('common.got_it')) },
      },
    ]
  }

  const first: TourStepLike = {
    target: byAnchor('input'),
    title: t('chat.tour_no_model_title'),
    description: t('chat.tour_no_model_desc'),
    placement: 'top',
  }
  if (tourStepCount(opts.seen) === 1) {
    return [
      {
        ...first,
        nextButtonProps: { children: () => (opts.isAdmin ? t('chat.tour_go_configure') : t('common.got_it')) },
      },
    ]
  }
  return [
    first,
    {
      target: byAnchor('modelPicker'),
      title: t('chat.tour_pick_model_title'),
      description: t('chat.tour_pick_model_desc'),
      placement: 'top',
    },
    {
      target: byAnchor('modelsAdd'),
      title: t('chat.tour_configure_model_title'),
      description: opts.isAdmin ? t('chat.tour_configure_model_desc') : t('chat.tour_ask_admin_desc'),
      placement: 'bottom',
      nextButtonProps: { children: () => (opts.isAdmin ? t('chat.tour_go_configure') : t('common.got_it')) },
    },
  ]
}

export function useOnboardingTour(opts: { userId?: () => string | null | undefined; isAdmin: () => boolean }) {
  const open = ref(false)
  const current = ref(0)
  const seen = ref(false)
  const reason = ref<TourReason>('no-model')
  const count = ref<1 | 3>(3)

  const steps = computed<TourStepLike[]>(() =>
    open.value ? buildTourSteps({ reason: reason.value, isAdmin: opts.isAdmin(), seen: seen.value }) : [],
  )

  function offer(r: TourReason, hasModel: boolean): boolean {
    if (!shouldOfferTour({ reason: r, hasModel })) return false
    const already = hasSeenTour(opts.userId?.())
    reason.value = r
    seen.value = already
    count.value = r === 'provider-auth' ? 1 : tourStepCount(already)
    current.value = 0
    open.value = true
    return true
  }

  function finish(): void {
    markTourSeen(opts.userId?.())
    open.value = false
  }

  return {
    open,
    current,
    count,
    reason,
    steps,
    offer,
    finish,
    animated: computed(() => !prefersReducedMotion()),
  }
}
