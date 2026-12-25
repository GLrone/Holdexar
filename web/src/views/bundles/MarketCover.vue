<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'

const props = defineProps<{ cover?: string | null; appid: number }>()

const proxy = computed(() => {
  const base = `/api/v1/games/cover?appid=${props.appid}`
  return props.cover ? `${base}&src=${encodeURIComponent(props.cover)}` : base
})
const src = ref('')
const broken = ref(false)
const imgRef = ref<HTMLImageElement>()
let timer: ReturnType<typeof setTimeout> | undefined
let observer: IntersectionObserver | undefined
let loaded = false

function clearTimer() {
  if (timer) {
    clearTimeout(timer)
    timer = undefined
  }
}

function useProxy() {
  clearTimer()
  if (src.value === proxy.value) {
    broken.value = true
    return
  }
  src.value = proxy.value
}

function arm() {
  clearTimer()
  if (loaded) return
  timer = setTimeout(() => { if (!loaded) useProxy() }, 4000)
}

function onLoad() {
  loaded = true
  clearTimer()
}

function onError() {
  useProxy()
}

onMounted(() => {
  if (!props.cover) {
    src.value = proxy.value
    return
  }
  src.value = props.cover
  if ('IntersectionObserver' in window && imgRef.value) {
    observer = new IntersectionObserver((entries) => {
      if (!entries.some(entry => entry.isIntersecting)) return
      arm()
      observer?.disconnect()
      observer = undefined
    }, { rootMargin: '200px' })
    observer.observe(imgRef.value)
  } else {
    arm()
  }
})

onBeforeUnmount(() => {
  clearTimer()
  observer?.disconnect()
})
</script>

<template>
  <img
    v-if="src && !broken"
    ref="imgRef"
    class="market-cover"
    :src="src"
    alt=""
    loading="lazy"
    decoding="async"
    @load="onLoad"
    @error="onError"
  />
  <span v-else class="market-cover market-cover--empty" aria-hidden="true"></span>
</template>

<style scoped>
.market-cover { display: block; width: clamp(90px, 10vw, 140px); aspect-ratio: 460/215; object-fit: cover; border-radius: var(--radius-sm); }
.market-cover--empty { background: var(--bg-soft); }
</style>
