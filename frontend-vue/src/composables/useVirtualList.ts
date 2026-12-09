import { ref, computed, type Ref } from 'vue'

interface VirtualListOptions<T = unknown> {
  items: Ref<T[]> | T[]
  itemHeight: number
  containerHeight?: number
  overscan?: number
}

interface VirtualListItem<T = unknown> {
  item: T
  index: number
  key: string | number
}

export function useVirtualList<T = unknown>(options: VirtualListOptions<T>) {
  const {
    items,
    itemHeight,
    containerHeight = 400,
    overscan = 5,
  } = options

  const list = computed(() => {
    return isArray(items) ? items : items.value
  })

  const scrollTop = ref(0)
  const containerRef = ref<HTMLElement | null>(null)

  const startIndex = computed(() => {
    const idx = Math.floor(scrollTop.value / itemHeight)
    return Math.max(0, idx - overscan)
  })

  const endIndex = computed(() => {
    const visibleCount = Math.ceil(containerHeight / itemHeight)
    const idx = Math.floor(scrollTop.value / itemHeight) + visibleCount
    return Math.min(list.value.length, idx + overscan)
  })

  const visibleItems = computed<VirtualListItem<T>[]>(() => {
    const result: VirtualListItem<T>[] = []
    for (let i = startIndex.value; i < endIndex.value; i++) {
      const item = list.value[i]
      if (item) {
        result.push({
          item,
          index: i,
          key: (item as { id?: string | number }).id ?? i,
        })
      }
    }
    return result
  })

  const containerStyle = computed(() => ({
    height: `${containerHeight}px`,
    overflow: 'auto',
    position: 'relative',
  }))

  const wrapperStyle = computed(() => ({
    transform: `translateY(${startIndex.value * itemHeight}px)`,
    position: 'absolute',
    top: 0,
    left: 0,
    width: '100%',
  }))

  const totalHeightStyle = computed(() => ({
    height: `${list.value.length * itemHeight}px`,
  }))

  const onScroll = (e: Event) => {
    const target = e.target as HTMLElement
    scrollTop.value = target.scrollTop
  }

  const scrollTo = (index: number) => {
    if (containerRef.value) {
      containerRef.value.scrollTop = index * itemHeight
      scrollTop.value = index * itemHeight
    }
  }

  return {
    containerStyle,
    wrapperStyle,
    totalHeightStyle,
    visibleItems,
    onScroll,
    scrollTo,
    containerRef,
    scrollTop,
  }
}

function isArray<T>(value: Ref<T[]> | T[]): value is T[] {
  return Array.isArray(value)
}