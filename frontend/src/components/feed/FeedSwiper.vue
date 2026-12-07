<script setup lang="ts">
import { ref, onMounted, onUnmounted, watch } from 'vue'

const props = defineProps<{
  items: any[]
  activeIndex: number
  disabled?: boolean
}>()

const emit = defineEmits<{
  (e: 'update:activeIndex', val: number): void
  (e: 'reachEnd'): void
}>()

const scrollEl = ref<HTMLElement>()
let slideHeight = 0
let pendingIndex: number | null = null
let scrollFrame: number | null = null
let resizeObserver: ResizeObserver | undefined
const slideTrack = ref<HTMLElement>()
let cleanUpWheelTransition: (() => void) | null = null
let lastWheelAt = -Infinity
let wheelDistance = 0
let wheelDirection = 0
let wheelMoved = false

const wheelGestureGap = 140
const wheelThreshold = 20
const wheelTransitionDuration = 420
const reducedWheelTransitionDuration = 260

const snapToIndex = (index: number) =>
  Math.max(0, Math.min(index, props.items.length - 1))

const cancelWheelTransition = () => {
  const cleanUp = cleanUpWheelTransition
  cleanUpWheelTransition = null
  cleanUp?.()
}

const activateIndex = (index: number) => {
  if (index === props.activeIndex) return
  emit('update:activeIndex', index)
  if (index >= props.items.length - 3) emit('reachEnd')
}

const scrollToIndex = (index: number, behavior: ScrollBehavior = 'instant') => {
  if (!scrollEl.value || !slideHeight || !props.items.length) return
  cancelWheelTransition()
  const target = snapToIndex(index)
  const top = target * slideHeight
  if (Math.abs(top - scrollEl.value.scrollTop) < 1) {
    pendingIndex = null
    activateIndex(target)
    return
  }
  pendingIndex = behavior === 'smooth' ? target : null
  scrollEl.value.scrollTo({ top, behavior })
}

const nearbyIndex = () => snapToIndex(Math.round((scrollEl.value?.scrollTop ?? 0) / slideHeight))

const syncActiveFromScroll = () => {
  scrollFrame = null
  if (!scrollEl.value || !slideHeight || props.disabled || !props.items.length) return
  const index = nearbyIndex()
  if (pendingIndex !== null && Math.abs(scrollEl.value.scrollTop - pendingIndex * slideHeight) < 1) {
    pendingIndex = null
  }
  activateIndex(index)
}

const handleScroll = () => {
  if (scrollFrame === null) scrollFrame = requestAnimationFrame(syncActiveFromScroll)
}

const clearPendingIndex = () => { pendingIndex = null }

const step = (direction: number) => {
  if (props.disabled || !slideHeight) return
  const behavior = matchMedia('(prefers-reduced-motion: reduce)').matches ? 'instant' : 'smooth'
  scrollToIndex((pendingIndex ?? nearbyIndex()) + direction, behavior)
}

const transitionToIndex = (index: number) => {
  const element = scrollEl.value
  const track = slideTrack.value
  if (!element || !track || cleanUpWheelTransition) return
  const target = snapToIndex(index)
  const destination = target * slideHeight
  const distance = destination - element.scrollTop
  const outgoing = track.children[nearbyIndex()]
  const incoming = track.children[target]
  if (!(outgoing instanceof HTMLElement) || !(incoming instanceof HTMLElement) ||
      outgoing === incoming || Math.abs(distance) < 1) return

  pendingIndex = null
  const reducedMotion = matchMedia('(prefers-reduced-motion: reduce)').matches
  const timing: KeyframeAnimationOptions = {
    duration: reducedMotion ? reducedWheelTransitionDuration : wheelTransitionDuration,
    easing: 'cubic-bezier(0.25, 0.65, 0.3, 1)',
    fill: 'both',
  }
  element.style.scrollSnapType = 'none'
  const movement = track.animate([
    { transform: 'translateY(0)' },
    { transform: `translateY(${-distance}px)` },
  ], timing)
  const fadeOut = outgoing.animate([{ opacity: 1 }, { opacity: 0.18 }], timing)
  const fadeIn = incoming.animate([{ opacity: 0.18 }, { opacity: 1 }], timing)
  const playbackHandoff = setTimeout(() => activateIndex(target), Number(timing.duration) * 0.48)

  cleanUpWheelTransition = () => {
    clearTimeout(playbackHandoff)
    movement.onfinish = null
    movement.cancel()
    fadeOut.cancel()
    fadeIn.cancel()
    element.style.removeProperty('scroll-snap-type')
  }
  movement.onfinish = () => {
    // Move the real scroll position to the same point as the animated track
    // before the next paint, then leave touch and keyboard scrolling native.
    cancelWheelTransition()
    element.scrollTo({ top: destination, behavior: 'instant' })
    activateIndex(target)
  }
}

const handleWheel = (event: WheelEvent) => {
  if (props.disabled || !slideHeight || !props.items.length || !event.cancelable || event.ctrlKey ||
      event.shiftKey || !event.deltaY || Math.abs(event.deltaY) <= Math.abs(event.deltaX)) return
  if (event.target instanceof Element &&
      event.target.closest('.slide-right.open, input, select, textarea, [contenteditable="true"]')) return

  event.preventDefault()
  const direction = Math.sign(event.deltaY)
  const now = performance.now()
  if (now - lastWheelAt >= wheelGestureGap || direction !== wheelDirection) {
    wheelDistance = 0
    wheelMoved = false
    wheelDirection = direction
  }
  lastWheelAt = now
  if (wheelMoved) return

  const scale = event.deltaMode === 1 ? 16 : event.deltaMode === 2 ? slideHeight : 1
  wheelDistance += Math.abs(event.deltaY) * scale
  if (wheelDistance < wheelThreshold) return

  wheelMoved = true
  transitionToIndex(nearbyIndex() + direction)
}

const handleTouchStart = () => {
  clearPendingIndex()
  cancelWheelTransition()
}

onMounted(() => {
  const element = scrollEl.value
  if (!element) return
  const measure = () => {
    const height = element.clientHeight
    if (!height || height === slideHeight) return
    slideHeight = height
    scrollToIndex(props.activeIndex)
  }
  resizeObserver = new ResizeObserver(measure)
  resizeObserver.observe(element)
  measure()
})

watch(() => props.disabled, (disabled) => {
  if (disabled) cancelWheelTransition()
  else scrollToIndex(props.activeIndex)
}, { flush: 'post' })

onUnmounted(() => {
  if (scrollFrame !== null) cancelAnimationFrame(scrollFrame)
  cancelWheelTransition()
  resizeObserver?.disconnect()
})

defineExpose({ scrollToIndex, step })
</script>

<template>
  <div
    ref="scrollEl"
    class="feed-swiper"
    :class="{ 'swiper-locked': disabled }"
    @scroll.passive="handleScroll"
    @wheel="handleWheel"
    @touchstart.passive="handleTouchStart"
    @scrollend="clearPendingIndex"
  >
    <div ref="slideTrack" class="feed-slide-track">
      <div
        v-for="(item, index) in items"
        :key="item?.video_id ?? index"
        class="feed-slide"
      >
        <slot v-if="Math.abs(index - activeIndex) <= 1" :item="item" :active="index === activeIndex" :ahead="index === activeIndex + 1" />
      </div>
    </div>
  </div>
</template>

<style scoped lang="scss">
.feed-swiper {
  overflow-y: scroll;
  scroll-snap-type: y mandatory;
  overscroll-behavior-y: contain;
  scrollbar-width: none;
  height: 100%;
  flex: 1;

  &::-webkit-scrollbar {
    display: none;
  }

  &.swiper-locked {
    overflow: hidden;
    scroll-snap-type: none;
    touch-action: none;
  }
}

.feed-slide-track {
  height: 100%;
}

.feed-slide {
  scroll-snap-align: start;
  scroll-snap-stop: always;
  position: relative;
  isolation: isolate;
  height: 100%;
}
</style>
