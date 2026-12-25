import { createRouter, createWebHistory } from 'vue-router'
import Dashboard from '@/views/dashboard/Index.vue'

import type { MessageKey } from '@/locales'

/**
 * 路由页标题走**键**而非字面量（`meta.titleKey` → App.vue 的 pageTitle → document.title）。
 *
 * 包一层函数而不是直接写 `meta: { titleKey: 'nav.dashboard' }`：对象字面量里的
 * 字符串会被推断成 `string`，拼错 key 不会报错，只会让浏览器标签页空白一片——
 * 一个没人会立刻发现的 bug。这里的形参类型把它拉回 MessageKey 联合，
 * 拼错即编译期失败。
 */
const titleKey = (key: MessageKey) => ({ titleKey: key })

/** 自管滚动页：keep-alive 常驻，自行在 onActivated/onDeactivated 存还
 *  .view-container 的 scrollTop（LibraryFinder / BundlesView 两页；
 *  AchievementsHall 常驻但不管理容器滚动，不豁免）。
 *  换页回顶对它们豁免——离开时立即清零会把过渡结束后才写入的存档污染成 0。 */
const keepScroll = { keepScroll: true }

const router = createRouter({
  history: createWebHistory(),
  scrollBehavior(to, from) {
    if (to.meta.keepScroll) return
    const reset = () => {
      // 页面滚动容器是 App 层 .view-container（窗口本身不滚），两处都清兜底
      const el = document.querySelector('.view-container')
      if (el) el.scrollTop = 0
      window.scrollTo(0, 0)
    }
    if (from.meta.keepScroll) {
      // 自管页的存档发生在离开过渡（App.vue route-fade :duration=200）结束后，
      // 清零必须排在存档之后，否则往返丢滚动位置
      return new Promise((resolve) => {
        window.setTimeout(() => {
          reset()
          resolve({ left: 0, top: 0 })
        }, 230)
      })
    }
    reset()
    return { left: 0, top: 0 }
  },
  routes: [
    { path: '/', redirect: '/dashboard' },
    {
      path: '/unlock',
      component: () => import('@/views/AccessUnlock.vue'),
      meta: titleKey('access.title'),
    },
    {
      path: '/dashboard',
      component: Dashboard,
      meta: titleKey('nav.dashboard'),
    },
    {
      path: '/library',
      component: () => import('@/views/library/Index.vue'),
      meta: { ...titleKey('nav.library'), ...keepScroll },
    },
    {
      path: '/library/boards',
      component: () => import('@/views/library/Discover.vue'),
      meta: { ...titleKey('library.charts'), ...keepScroll },
    },
    {
      path: '/price-events',
      component: () => import('@/views/library/Discover.vue'),
      meta: { ...titleKey('library.deals'), ...keepScroll },
    },
    {
      path: '/gamelib',
      component: () => import('@/views/gamelib/Index.vue'),
      meta: titleKey('nav.gamelib'),
    },
    {
      path: '/achievements',
      component: () => import('@/views/achievements/Index.vue'),
      meta: titleKey('nav.achievements'),
    },
    {
      path: '/game/:appid',
      component: () => import('@/views/game-detail/Index.vue'),
      meta: titleKey('nav.gameDetail'),
    },
    {
      path: '/pool',
      component: () => import('@/views/pool/Index.vue'),
      meta: titleKey('nav.pool'),
    },
    // 旧愿望单页 URL（书签/外链）重定向到监控池，避免掉进 404 兜底
    { path: '/wishlist', redirect: '/pool' },
    {
      path: '/bundles',
      component: () => import('@/views/bundles/Index.vue'),
      meta: { ...titleKey('nav.bundles'), ...keepScroll },
    },
    {
      path: '/share',
      redirect: (to) => ({
        path: '/toolbox',
        query: { ...to.query, s: to.query.s ?? 'poster' },
      }),
    },
    {
      path: '/crawl',
      component: () => import('@/views/crawl/Index.vue'),
      meta: titleKey('nav.crawl'),
    },
    {
      path: '/fetch',
      component: () => import('@/views/fetch/Index.vue'),
      meta: titleKey('nav.fetch'),
    },
    {
      path: '/proxies',
      component: () => import('@/views/proxies/Index.vue'),
      meta: titleKey('nav.proxies'),
    },
    {
      path: '/alerts',
      component: () => import('@/views/alerts/Index.vue'),
      meta: titleKey('nav.alerts'),
    },
    {
      path: '/rates',
      component: () => import('@/views/rates/Index.vue'),
      meta: titleKey('nav.rates'),
    },
    {
      path: '/logs',
      component: () => import('@/views/logs/Index.vue'),
      meta: titleKey('nav.logs'),
    },
    {
      path: '/toolbox',
      component: () => import('@/views/toolbox/Index.vue'),
      meta: titleKey('nav.toolbox'),
    },
    {
      path: '/family',
      component: () => import('@/views/family/Index.vue'),
      meta: titleKey('nav.family'),
    },
    {
      path: '/bills',
      component: () => import('@/views/bills/Index.vue'),
      meta: titleKey('nav.bills'),
    },
    {
      path: '/events',
      component: () => import('@/views/events/Index.vue'),
      meta: titleKey('nav.events'),
    },
    {
      path: '/account',
      component: () => import('@/views/account/Index.vue'),
      meta: titleKey('nav.steamAccount'),
    },
    {
      path: '/settings',
      component: () => import('@/views/settings/Index.vue'),
      meta: titleKey('nav.me'),
    },
    {
      path: '/about',
      component: () => import('@/views/about/Index.vue'),
      meta: titleKey('nav.about'),
    },
    {
      path: '/support',
      component: () => import('@/views/support/Index.vue'),
      meta: titleKey('nav.support'),
    },
    {
      path: '/m/me',
      component: () => import('@/mobile/views/MobileMeView.vue'),
      meta: titleKey('mobile.me.title'),
    },
    {
      path: '/m/status',
      component: () => import('@/mobile/views/MobileServiceStatusView.vue'),
      meta: titleKey('mobile.status.title'),
    },
    {
      path: '/m/settings',
      component: () => import('@/mobile/views/MobileSettingsView.vue'),
      meta: titleKey('mobile.settings.title'),
    },
    {
      path: '/m/alert-rules',
      component: () => import('@/mobile/views/MobileAlertRulesView.vue'),
      meta: titleKey('mobile.nav.alertRules'),
    },
    { path: '/:pathMatch(.*)*', redirect: '/dashboard' },
  ],
})

const CHUNK_RELOAD_KEY = 'hlx:chunk-reload'
const CHUNK_ERROR_RE = /Failed to fetch dynamically imported module|Importing a module script failed|Unable to preload CSS|error loading dynamically imported module/i

function reloadForStaleChunk(targetPath: string): void {
  if (typeof window === 'undefined') return
  const target = targetPath || window.location.pathname + window.location.search + window.location.hash
  try {
    if (window.sessionStorage.getItem(CHUNK_RELOAD_KEY) === target) return
    window.sessionStorage.setItem(CHUNK_RELOAD_KEY, target)
  } catch {
    /* 无痕或存储禁用时不阻塞单次重载 */
  }
  window.location.assign(target)
}

router.onError((err, to) => {
  const msg = err instanceof Error ? err.message : String(err ?? '')
  if (CHUNK_ERROR_RE.test(msg)) {
    reloadForStaleChunk(to?.fullPath || '')
  }
})

router.afterEach(() => {
  try {
    window.sessionStorage.removeItem(CHUNK_RELOAD_KEY)
  } catch {
    /* ignore */
  }
})

if (typeof window !== 'undefined') {
  window.addEventListener('vite:preloadError', (event) => {
    event.preventDefault()
    reloadForStaleChunk(router.currentRoute.value.fullPath)
  })
}

export default router
