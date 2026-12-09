import api from './index'

export type OnboardingStep =
  | 'trial_credit'
  | 'default_model'
  | 'first_message'

export type OnboardingStepStatus = 'pending' | 'completed' | 'skipped'

export interface OnboardingStepState {
  step: OnboardingStep
  status: OnboardingStepStatus
  completed_at?: string
  skipped_at?: string
}

export interface OnboardingStatus {
  eligible: boolean
  finished: boolean
  steps: OnboardingStepState[]
  trial: {
    daily_free_limit: number
    already_granted: boolean
    credits?: number
  }
}

export async function getOnboarding(): Promise<OnboardingStatus> {
  const { data } = await api.get('/v1/onboarding')
  return data?.data
}

export async function completeOnboardingStep(
  step: OnboardingStep,
  skipped = false,
): Promise<OnboardingStatus> {
  const { data } = await api.post('/v1/onboarding/step', { step, skipped })
  return data?.data
}
