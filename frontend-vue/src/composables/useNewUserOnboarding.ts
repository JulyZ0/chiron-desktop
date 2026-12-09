import { ref } from 'vue'
import {
  completeOnboardingStep,
  getOnboarding,
  type OnboardingStatus,
  type OnboardingStep,
} from '../api/onboarding'

export function shouldShowGuide(status: OnboardingStatus | null | undefined): boolean {
  if (!status) return false
  return status.eligible && !status.finished
}

export function currentStepOf(status: OnboardingStatus | null | undefined): OnboardingStep | null {
  if (!status) return null
  const pending = status.steps.find((s) => s.status === 'pending')
  return pending?.step ?? null
}

export function stepStatusOf(
  status: OnboardingStatus | null | undefined,
  step: OnboardingStep,
): 'pending' | 'completed' | 'skipped' {
  return status?.steps.find((s) => s.step === step)?.status ?? 'pending'
}

export function useNewUserOnboarding() {
  const status = ref<OnboardingStatus | null>(null)
  const open = ref(false)

  async function load(): Promise<void> {
    try {
      status.value = await getOnboarding()
    } catch {
      status.value = null
      return
    }
    open.value = shouldShowGuide(status.value)
  }

  async function maybeOpen(): Promise<boolean> {
    if (open.value) return true
    await load()
    return open.value
  }

  async function mark(step: OnboardingStep, skipped = false): Promise<void> {
    try {
      status.value = await completeOnboardingStep(step, skipped)
    } catch {
      return
    }
    if (status.value?.finished) open.value = false
  }

  async function skipAll(): Promise<void> {
    const rest = status.value?.steps.filter((s) => s.status === 'pending') ?? []
    for (const s of rest) {
      await mark(s.step, true)
    }
    open.value = false
  }

  function close(): void {
    open.value = false
  }

  return { status, open, load, maybeOpen, mark, skipAll, close }
}

export async function markFirstMessageDone(): Promise<void> {
  try {
    await completeOnboardingStep('first_message')
  } catch {
  }
}
