import type { Ref } from 'vue'

export const TOPBAR_SLOTS = Symbol('chiron:topbar-slots')

export interface TopbarSlots {
  left: Ref<HTMLElement | null>
  right: Ref<HTMLElement | null>
}
