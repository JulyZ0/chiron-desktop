import { computed, ref } from 'vue'

export interface ViewerImage {
  src: string
  alt?: string
}

const list = ref<ViewerImage[]>([])
const index = ref(0)

const current = computed<ViewerImage | null>(() => list.value[index.value] ?? null)
const hasMultiple = computed(() => list.value.length > 1)
const position = computed(() => ({ index: index.value, total: list.value.length }))

export function openImageViewerList(images: ViewerImage[], startIndex = 0): void {
  const clean = images.filter(img => !!img?.src)
  if (clean.length === 0) return
  list.value = clean
  index.value = Math.min(Math.max(startIndex, 0), clean.length - 1)
}

export function openImageViewer(image: ViewerImage): void {
  openImageViewerList([image], 0)
}

export function closeImageViewer(): void {
  list.value = []
  index.value = 0
}

export function nextImage(): void {
  if (list.value.length < 2) return
  index.value = (index.value + 1) % list.value.length
}

export function prevImage(): void {
  if (list.value.length < 2) return
  index.value = (index.value - 1 + list.value.length) % list.value.length
}

export function useImageViewer() {
  return {
    current,
    list,
    index,
    hasMultiple,
    position,
    openImageViewer,
    openImageViewerList,
    closeImageViewer,
    nextImage,
    prevImage,
  }
}
