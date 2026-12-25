<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref } from 'vue'
import { HlButton, HlIcon } from '@/components/ui'
import { backtopTargets, pageSelector, scrollerSelector, scrollToTop } from '@/lib/backtop'
import { useI18n } from '@/locales'

defineProps<{ mobile: boolean }>()
const { t } = useI18n()
const visible = ref(false)
const root = document.getElementById('app')!
let targets: HTMLElement[] = []

function update() {
  targets = backtopTargets(root)
  visible.value = targets.length > 0
}

function onScroll(event: Event) {
  if (event.target instanceof HTMLElement && event.target.matches(scrollerSelector)) update()
}

// 换页或切回网格时，移除内层列表不会触发滚动事件；按帧合并高频 DOM 变化。
let rafId: number | null = null
const observer = new MutationObserver(records => {
  const pageChanged = records.some(({ target }) => target instanceof HTMLElement && target.matches(pageSelector))
  if (!pageChanged && !targets.some(el => !el.isConnected)) return
  if (rafId !== null) return
  rafId = window.requestAnimationFrame(() => {
    rafId = null
    update()
  })
})

onMounted(() => {
  root.addEventListener('scroll', onScroll, { capture: true, passive: true })
  observer.observe(root, { childList: true, subtree: true })
  update()
})
onBeforeUnmount(() => {
  root.removeEventListener('scroll', onScroll, true)
  observer.disconnect()
  if (rafId !== null) {
    window.cancelAnimationFrame(rafId)
    rafId = null
  }
})

function backToTop() {
  scrollToTop(targets, window.matchMedia('(prefers-reduced-motion: reduce)').matches)
}
</script>

<template>
  <HlButton
    v-if="visible"
    class="hl-backtop"
    :class="{ 'is-mobile': mobile }"
    :title="t('shell.backtop')"
    :aria-label="t('shell.backtop')"
    @click="backToTop"
  >
    <HlIcon name="chevron-down" />
  </HlButton>
</template>

<style scoped>
.hl-backtop {
  position: fixed;
  z-index: 20;
  right: 24px;
  bottom: 16px;
  width: 40px;
  height: 40px;
  padding: 0;
  color: var(--accent);
  border-radius: 50%;
  box-shadow: var(--shadow-md);
}
.hl-backtop.is-mobile {
  width: 44px;
  height: 44px;
  right: max(12px, env(safe-area-inset-right));
  bottom: calc(var(--m-tabbar-h) + env(safe-area-inset-bottom) + 12px);
}
.hl-backtop svg {
  width: 24px;
  height: 24px;
  transform: rotate(180deg);
}
.hl-backtop:focus-visible {
  outline: 2px solid var(--accent);
  outline-offset: 2px;
}
body:has([role="dialog"], .hl-drawer, .pt-tour, .hl-close-curtain) .hl-backtop {
  display: none;
}
</style>
