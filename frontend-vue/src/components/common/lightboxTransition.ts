import { nextTick } from 'vue'
import { closeImageViewer, openImageViewerList, type ViewerImage } from './imageViewerState'

export const LIGHTBOX_VT_NAME = 'cds-lightbox'

type ViewTransitionDocument = Document & {
  startViewTransition?: (cb: () => void | Promise<void>) => { finished: Promise<void> }
}

function canAnimate(): boolean {
  return typeof document !== 'undefined'
    && typeof (document as ViewTransitionDocument).startViewTransition === 'function'
}

let lastThumb: HTMLElement | null = null

function setName(el: HTMLElement | null, name: string): void {
  if (el) el.style.viewTransitionName = name
}

async function transition(run: () => void | Promise<void>): Promise<void> {
  if (!canAnimate()) {
    await run()
    return
  }
  try {
    await (document as ViewTransitionDocument).startViewTransition!(run)?.finished
  } catch {
  }
}

export async function openLightboxFromList(
  thumb: HTMLElement | null,
  images: ViewerImage[],
  startIndex = 0,
): Promise<void> {
  lastThumb = thumb
  setName(thumb, LIGHTBOX_VT_NAME)
  await transition(async () => {
    openImageViewerList(images, startIndex)
    setName(thumb, '')
    await nextTick()
  })
}

export async function openLightboxFrom(
  thumb: HTMLElement | null,
  payload: ViewerImage,
): Promise<void> {
  await openLightboxFromList(thumb, [payload], 0)
}

export async function closeLightbox(): Promise<void> {
  const thumb = lastThumb
  await transition(async () => {
    closeImageViewer()
    setName(thumb, LIGHTBOX_VT_NAME)
    await nextTick()
  })
  setName(thumb, '')
  lastThumb = null
}
