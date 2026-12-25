<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, ref, watch, type Component } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { inboxApi } from '@/api/client'
import { APP_NAME } from '@/appInfo'
import { useI18n, type MessageKey } from '@/locales'
import { useAccountStore } from '@/stores/account'
import { useCrawlStatusStore } from '@/stores/crawlStatus'
import { useFollowsStore } from '@/stores/follows'
import { useThemeStore } from '@/stores/theme'
import { HlIcon, HlIsland, type IconName } from '@/components/ui'

import MobileDiscoverView from './views/MobileDiscoverView.vue'
import MobileLibraryView from './views/MobileLibraryView.vue'
import MobileWatchlistView from './views/MobileWatchlistView.vue'
import MobileInboxView from './views/MobileInboxView.vue'
import MobileGameDetailView from './views/MobileGameDetailView.vue'

const route = useRoute()
const router = useRouter()
const { t } = useI18n()
const accountStore = useAccountStore()
const crawlStore = useCrawlStatusStore()
const themeStore = useThemeStore()
const followsStore = useFollowsStore()

const online = ref(typeof navigator !== 'undefined' ? navigator.onLine : true)
const unreadCount = ref(0)
const scrollEl = ref<HTMLElement | null>(null)
const scrollPositions = new Map<string, number>()

function onOnline() {
  online.value = true
}
function onOffline() {
  online.value = false
}

async function refreshUnread() {
  try {
    const res = await inboxApi.list('all', 20)
    unreadCount.value = res.unreadCount
  } catch {
    /* ignore */
  }
}

let unreadTimer: ReturnType<typeof setInterval> | null = null

onMounted(() => {
  window.addEventListener('online', onOnline)
  window.addEventListener('offline', onOffline)
  void followsStore.ensure()
  void refreshUnread()
  unreadTimer = setInterval(() => void refreshUnread(), 60_000)
})

onUnmounted(() => {
  window.removeEventListener('online', onOnline)
  window.removeEventListener('offline', onOffline)
  if (unreadTimer !== null) clearInterval(unreadTimer)
})

watch(() => crawlStore.dataEpoch, () => void refreshUnread())
watch(() => route.fullPath, () => {
  if (route.path === '/alerts') void refreshUnread()
})

const tabs = computed<{ path: string; label: string; icon: IconName; badge?: number }[]>(() => [
  { path: '/dashboard', label: t('mobile.nav.discover'), icon: 'search' },
  { path: '/library', label: t('mobile.nav.library'), icon: 'store' },
  { path: '/pool', label: t('mobile.nav.watchlist'), icon: 'star' },
  { path: '/alerts', label: t('mobile.nav.inbox'), icon: 'bell', badge: unreadCount.value },
])

const isPrimaryTab = computed(() =>
  ['/dashboard', '/library', '/gamelib', '/bundles', '/pool', '/alerts'].includes(route.path),
)

const activeTabPath = computed(() => {
  if (route.path === '/gamelib' || route.path === '/bundles') return '/library'
  return route.path
})

const mobileComponent = computed<Component | null>(() => {
  if (route.path === '/dashboard') return MobileDiscoverView
  if (route.path === '/library' || route.path === '/gamelib' || route.path === '/bundles') return MobileLibraryView
  if (route.path === '/pool') return MobileWatchlistView
  if (route.path === '/alerts') return MobileInboxView
  if (route.path.startsWith('/game/')) return MobileGameDetailView
  return null
})

const activeTabView = computed<Component>(() => {
  if (route.path === '/library' || route.path === '/gamelib' || route.path === '/bundles') return MobileLibraryView
  if (route.path === '/pool') return MobileWatchlistView
  if (route.path === '/alerts') return MobileInboxView
  return MobileDiscoverView
})

const isTabView = computed(() =>
  ['/dashboard', '/library', '/gamelib', '/bundles', '/pool', '/alerts'].includes(route.path),
)

const isDetailView = computed(() => route.path.startsWith('/game/'))

const logoSrc = computed(() => (themeStore.isDark ? '/assets/logo_dark.ico' : '/assets/logo_light.ico'))
const avatarSrc = computed(() => accountStore.status?.profile?.avatar_url || '/assets/logo_steam.png')
const pageTitle = computed(() => {
  const key = route.meta.titleKey as MessageKey | undefined
  if (route.path === '/dashboard') return APP_NAME
  return key ? t(key) : APP_NAME
})

const statusDotClass = computed(() => {
  if (!online.value) return 'm-dot--err'
  if (!crawlStore.sseConnected) return 'm-dot--warn'
  return ''
})

const bannerInfo = computed(() => {
  if (!online.value) return { cls: 'm-banner--err', text: t('mobile.shell.offline') }
  if (!crawlStore.sseConnected) return { cls: 'm-banner--warn', text: t('mobile.shell.reconnecting') }
  if (crawlStore.running) return { cls: 'm-banner--info', text: t('mobile.shell.syncingPrice') }
  return null
})

function goBack() {
  if (window.history.state?.back) router.back()
  else void router.push('/dashboard')
}

watch(
  () => route.fullPath,
  async (_to, from) => {
    if (from && scrollEl.value) {
      scrollPositions.set(from, scrollEl.value.scrollTop)
    }
    await nextTick()
    if (scrollEl.value) {
      scrollEl.value.scrollTop = scrollPositions.get(route.fullPath) ?? 0
    }
  },
)
</script>

<template>
  <div class="m-shell">
    <header class="m-topbar">
      <div class="m-topbar__left">
        <button v-if="!isPrimaryTab" type="button" class="m-icon-btn" :aria-label="t('mobile.shell.back')" @click="goBack">
          <HlIcon name="chevron-left" :size="20" />
        </button>
        <img v-else :src="logoSrc" :alt="APP_NAME" class="m-topbar__logo" />
        <h1 class="m-topbar__title">{{ pageTitle }}</h1>
        <span class="m-topbar__meta">
          <span class="m-dot" :class="statusDotClass" />
          <span v-if="crawlStore.lastEventAt">{{ t('mobile.shell.updatedAt', { time: crawlStore.lastEventAt }) }}</span>
        </span>
      </div>
      <div class="m-topbar__actions">
        <button
          type="button"
          class="m-avatar-btn"
          :aria-label="t('mobile.me.title')"
          @click="router.push('/m/me')"
        >
          <img :src="avatarSrc" :alt="t('mobile.me.title')" class="m-avatar-img" />
        </button>
      </div>
    </header>

    <HlIsland />

    <div v-if="bannerInfo" class="m-banner" :class="bannerInfo.cls">
      <span>{{ bannerInfo.text }}</span>
      <span v-if="crawlStore.running && crawlStore.total > 0">{{ crawlStore.done }}/{{ crawlStore.total }}</span>
    </div>

    <main ref="scrollEl" class="m-scroll">
      <div v-show="isTabView">
        <keep-alive include="MobileDiscoverView,MobileLibraryView,MobileWatchlistView,MobileInboxView">
          <component :is="activeTabView" />
        </keep-alive>
      </div>
      <MobileGameDetailView v-if="isDetailView" />
      <router-view v-if="!mobileComponent" />
    </main>

    <nav class="m-tabbar" :aria-label="APP_NAME">
      <router-link
        v-for="tab in tabs"
        :key="tab.path"
        :to="tab.path"
        class="m-tabbar__item"
        :class="{ 'is-active': activeTabPath === tab.path }"
      >
        <HlIcon :name="tab.icon" :size="20" />
        <span>{{ tab.label }}</span>
        <span v-if="tab.badge && tab.badge > 0" class="m-tabbar__badge">{{ tab.badge > 99 ? '99+' : tab.badge }}</span>
      </router-link>
    </nav>
  </div>
</template>
