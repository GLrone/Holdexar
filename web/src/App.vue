<script setup lang="ts">
import { computed, defineAsyncComponent, onMounted, onUnmounted, ref, watch, watchEffect } from 'vue'
import { useRoute, useRouter } from 'vue-router'

import { useAccountStore } from '@/stores/account'
import { useCrawlStatusStore } from '@/stores/crawlStatus'
import { useFactNoticesStore } from '@/stores/factNotices'
import { useHistoryTasksStore } from '@/stores/historyTasks'
import { useLocaleStore } from '@/stores/locale'
import { isLocalOnboardingDismissed, useSettingsStore } from '@/stores/settings'
import { useThemeStore } from '@/stores/theme'
import { useTourStore } from '@/stores/tour'
import { useUpdaterStore } from '@/stores/updater'
import { useMobileShell } from '@/composables/useMobileShell'
import { useI18n, type MessageKey } from '@/locales'
import { ensureSessionOnce, ratesApi, systemApi, type SteamAccountItem, type WalletSnapshot } from '@/api/client'
import { buildRateMap, formatWalletCny, walletToCny, type RateMap } from '@/lib/walletCny'
import { errorText } from '@/lib/errorText'
import { walletSyncOk, walletSyncedAt } from '@/lib/walletSync'
import { APP_NAME } from '@/appInfo'
const MobileShell = defineAsyncComponent(() => import('@/mobile/MobileShell.vue'))
import ProductTour from '@/components/ProductTour.vue'
import HlBacktop from '@/components/business/HlBacktop.vue'
import HlInboxPopover from '@/components/business/HlInboxPopover.vue'
import UpdateDialog from '@/components/business/UpdateDialog.vue'
import { activityManager } from '@/components/ui/activity/activityManager'
import {
  HlIcon,
  HlImg,
  HlIsland,
  HlLangToggle,
  HlNewBadge,
  HlSectionRail,
  HlSideNav,
  HlThemeToggle,
  HlTopbarAvatar,
  message,
  type HlSideNavGroup,
  type SidebarUpdateState,
} from '@/components/ui'
import {
  isNewPage,
  isNewPageSeen,
  markNewNavSeen,
  markNewPageSeen,
  newPageHintKey,
} from '@/lib/newFeatures'

const route = useRoute()
const router = useRouter()
const { isMobileShell } = useMobileShell()
// 解锁页裸渲染（脱离主壳）：壳内各 store 的启动调用在未解锁时会成片 401；
// 路由懒加载未就绪前同步检查 pathname，避免主壳与状态胶囊提前挂载。
const isBareRoute = computed(
  () =>
    route.path === '/unlock' ||
    (!route.matched.length && typeof window !== 'undefined' && window.location.pathname === '/unlock'),
)
const isUnlockPath = () =>
  isBareRoute.value || (typeof window !== 'undefined' && window.location.pathname === '/unlock')

/* 关窗幕布开关：桌面壳通过 window.__hlxCloseCurtain(bool) 驱动（后台线程派发，
   由桌面宿主触发）。挂载点由 App 提供，壳里拿不到页面时静默放弃。 */
const closeCurtain = ref(false)
declare global {
  interface Window {
    __hlxCloseCurtain?: (on: boolean) => void
  }
}

const crawl = useCrawlStatusStore()
const historyTasksStore = useHistoryTasksStore()
const factNotices = useFactNoticesStore()
const settingsStore = useSettingsStore()
const themeStore = useThemeStore()
const localeStore = useLocaleStore()
const accountStore = useAccountStore()
const updaterStore = useUpdaterStore()
const { t } = useI18n()

const NETWORK_ACTIVITY_ID = 'network:status'
type NetworkNoticeMode = 'hijacked' | 'proxy_unavailable' | null
const networkNoticeMode = ref<NetworkNoticeMode>(null)

function publishNetworkNotice(mode: NetworkNoticeMode) {
  if (!mode) {
    activityManager.remove(NETWORK_ACTIVITY_ID)
    return
  }
  activityManager.register({
    id: NETWORK_ACTIVITY_ID,
    source: 'network',
    kind: 'system',
    status: 'attention',
    tone: 'warning',
    icon: 'warning',
    title: mode === 'hijacked' ? t('shell.network.hijackedTitle') : t('shell.network.proxyUnavailableTitle'),
    detail: mode === 'hijacked' ? t('shell.network.hijackedBody') : t('shell.network.proxyUnavailableBody'),
    priority: 30,
    to: '/proxies',
    toLabel: t('shell.network.openProxies'),
  })
}

watch(() => localeStore.locale, () => {
  if (networkNoticeMode.value && activityManager.get(NETWORK_ACTIVITY_ID)) {
    publishNetworkNotice(networkNoticeMode.value)
  }
})

let walletPollTimer: number | undefined
let shellRuntimeStarted = false

function refreshNetworkNotice() {
  void systemApi.diagnostics().then(({ identity, signals }) => {
    const mode: NetworkNoticeMode =
      identity.network_hijacked && identity.strategy !== 'direct_only'
        ? 'hijacked'
        : signals.some((s) => s.code === 'proxy_pool_unavailable')
          ? 'proxy_unavailable'
          : null
    networkNoticeMode.value = mode
    publishNetworkNotice(mode)
  }).catch(() => {})
}

watch(() => crawl.networkStatusTick, () => {
  if (shellRuntimeStarted && !isBareRoute.value) {
    refreshNetworkNotice()
  }
})

function startShellRuntime() {
  if (shellRuntimeStarted || isUnlockPath()) return
  shellRuntimeStarted = true
  // 与 main.ts 共享同一次会话探活与首屏设置预热，等其回填缓存后再读设置与开 SSE，避免并发重复请求 /settings。
  void ensureSessionOnce().then(() => {
    void settingsStore.load()
    crawl.start()
  })
  // 内容链事实通知（HB 当月包 / Epic 喜加一）：60s 轮询增量上岛
  factNotices.start()
  // 历史采集任务投影：轮询持久化账本同步岛消息层（真实任务状态，刷新恢复）
  historyTasksStore.start()
  void accountStore.load()
  // 钱包快照轮询：后端每分钟轮转刷新，前端只读拉取最新快照（不打 Steam）
  walletPollTimer = window.setInterval(() => accountStore.load(), 60_000)
  // 与后端对齐更新状态：上次会话下载好却没重启的暂存，这次启动要弹「重启完成更新」
  void updaterStore.sync()
  void systemApi.info().then((info) => {
    if (info.version) settingsStore.setAppVersion(info.version)
  }).catch(() => {})
  void ratesApi.list().then((r) => {
    rateMap.value = buildRateMap(r.rates)
  }).catch(() => {})
  refreshNetworkNotice()
}

watch(isBareRoute, (bare) => {
  if (!bare) startShellRuntime()
})

onMounted(() => {
  startShellRuntime()
  document.addEventListener('click', onDocClickClose)
  // 桌面壳的关窗幕布挂载点（页面卸载时撤掉，避免壳里拿到过期引用）
  window.__hlxCloseCurtain = (on: boolean) => {
    closeCurtain.value = on
    // teleport 到 body 的弹层（更新弹窗等）不在 .app-shell 内，跟随挂在 body 上
    document.body.classList.toggle('hlx-curtained', on)
  }
})

onUnmounted(() => {
  if (walletPollTimer !== undefined) {
    window.clearInterval(walletPollTimer)
    walletPollTimer = undefined
  }
  activityManager.remove(NETWORK_ACTIVITY_ID)
  document.removeEventListener('click', onDocClickClose)
  delete window.__hlxCloseCurtain
})

/* ── 后台更新左上角接管态（下载中显示实时进度条，校验完成变为重启升级按钮）── */
const sidebarUpdate = computed<SidebarUpdateState | null>(() => {
  if (updaterStore.pendingTag) {
    const version = updaterStore.pendingTag.startsWith('v')
      ? updaterStore.pendingTag
      : `v${updaterStore.pendingTag}`
    return {
      mode: 'ready',
      percent: 100,
      label: t('shell.sidebarUpdate.ready'),
      sublabel: t('shell.sidebarUpdate.readySub', { version }),
      title: t('shell.sidebarUpdate.readyTitle', { version }),
    }
  }
  if (updaterStore.downloading) {
    const pct = updaterStore.progressPercent
    const phase = updaterStore.progress?.phase
    let label = t('shell.sidebarUpdate.downloading')
    if (phase === 'probe') label = t('shell.sidebarUpdate.probe')
    else if (phase === 'verify') label = t('shell.sidebarUpdate.verify')
    else if (phase === 'extract') label = t('shell.sidebarUpdate.extract')
    return {
      mode: 'downloading',
      percent: pct,
      label,
      title: t('shell.sidebarUpdate.downloadingTitle', { pct }),
    }
  }
  return null
})

async function onSidebarRestartUpdate(): Promise<void> {
  const res = await updaterStore.restartForUpdate()
  if (res.ok) return
  if (res.unsupported) message.info(t('updateDialog.toastRestartUnsupported'))
  else message.error(res.error || t('updateDialog.toastRestartFailed'))
}

/* 弹窗被关掉且暂存还在 = 用户选了「稍后重启」：本次会话不再自动重开 */
watch(
  () => updaterStore.dialogOpen,
  (visible) => {
    if (!visible && updaterStore.pendingTag) updaterStore.dismissPendingDialog()
  },
)

/* ── 换装升级完成：首次启动弹出更新成功窗口 ── */
watch(
  () => updaterStore.justUpdated,
  (info) => {
    if (!info) return
    void updaterStore.openDialog()
  },
  { immediate: true },
)

// 首次导览等路由、设置和换装保护就绪。
const tour = useTourStore()
watch(
  () => tour.startupReady && settingsStore.onboardingDone === false && !isBareRoute.value && !isMobileShell.value,
  (ready) => {
    if (ready && !isLocalOnboardingDismissed()) tour.show()
  },
  { flush: 'post' },
)

/* ── 启动检查更新（顶部状态胶囊提示 / 静默自动更新）──
   settings 拉到之后（拿两个更新开关 + 跳过版本）查一次更新，按用户设置分路：
   · 静默自动更新开 → 有新版静默后台下载校验；桌面壳下次启动消费暂存目录自动换装
     （浏览器态等用户手动重启），下载完成后胶囊转「重启更新」态提示重启。
   · 提示开 → 顶部状态胶囊持续显示「发现新版本」，点击打开更新窗口（跳过此版本后
     不再提示，下一个新版本重新出现）。
   · 两者都关 → 启动不查（省一次网络请求），用户仍可在更新窗口手动检查。 */
function startSilentUpdate(version: string) {
  if (updaterStore.pendingTag || updaterStore.downloading) return
  if (version === updaterStore.skipped) return
  void updaterStore.download()
}

watch(
  () => settingsStore.loaded,
  async (isLoaded) => {
    if (!isLoaded || !settingsStore.selfUpdateAvailable) return
    const notifyOn = settingsStore.updateNotify !== false
    const autoOn = settingsStore.updateAuto === true
    if (!notifyOn && !autoOn) return
    const result = await updaterStore.check()
    const latest = result?.latest
    if (!result?.available || !latest) return
    if (autoOn) startSilentUpdate(latest)
  },
  { immediate: true },
)

const logo = computed(() =>
  themeStore.isDark ? '/assets/logo_dark.ico' : '/assets/logo_light.ico',
)

async function toggleTheme() {
  if (!await themeStore.toggle()) message.error(t('settings.update.switchFailed'))
}

const navGroups = computed<HlSideNavGroup[]>(() => [
  {
    label: t('nav.group.overview'),
    icon: 'layers',
    items: [
      { label: t('nav.dashboard'), to: '/dashboard', icon: 'dashboard' },
    ],
  },
  {
    label: t('nav.group.browse'),
    icon: 'store',
    items: [
      { label: t('nav.library'), to: '/library', icon: 'store' },
      { label: t('nav.bundles'), to: '/bundles', icon: 'package' },
      { label: t('nav.pool'), to: '/pool', icon: 'target' },
      { label: t('nav.alerts'), to: '/alerts', icon: 'bell' },
    ],
  },
  {
    label: t('nav.group.myGames'),
    icon: 'gamepad',
    items: [
      { label: t('nav.gamelib'), to: '/gamelib', icon: 'gamepad' },
      { label: t('nav.family'), to: '/family', icon: 'home' },
      { label: t('nav.achievements'), to: '/achievements', icon: 'trophy' },
      { label: t('nav.bills'), to: '/bills', icon: 'list' },
    ],
  },
  {
    label: t('nav.group.system'),
    icon: 'sliders',
    items: [
      { label: t('nav.toolbox'), to: '/toolbox', icon: 'wrench' },
      { label: t('nav.proxies'), to: '/proxies', icon: 'monitor' },
      { label: t('nav.crawl'), to: '/crawl', icon: 'refresh' },
      { label: t('nav.about'), to: '/about', icon: 'info' },
      { label: t('nav.support'), to: '/support', icon: 'heart' },
    ],
  },
])

/** 从侧边栏收拢至相关页面内的低频入口，保留快捷键搜索直达 */
const extraSearchItems = computed<HlSideNavGroup['items']>(() => [
  { label: t('nav.events'), to: '/events', icon: 'calendar' },
  { label: t('nav.rates'), to: '/rates', icon: 'chart' },
  { label: t('nav.steamAccount'), to: '/account', icon: 'user' },
  { label: t('nav.fetch'), to: '/fetch', icon: 'download' },
  { label: t('nav.logs'), to: '/logs', icon: 'terminal' },
])

const settingsNavItem = computed(() => ({
  label: t('nav.me'),
  to: '/settings',
  icon: 'setting' as const,
  dot: updaterStore.hasUpdate && settingsStore.updateNotify !== false,
  dotTitle: t('update.navDot'),
}))

/* 折叠状态持久化 */
const COLLAPSE_KEY = 'holdexar-sidebar-collapsed'
const collapsed = ref(localStorage.getItem(COLLAPSE_KEY) === '1')
watch(collapsed, (v) => {
  localStorage.setItem(COLLAPSE_KEY, v ? '1' : '0')
})

/* 页面标题：路由 meta.titleKey → 词典。`t` 在渲染期读 store.locale，
   故切语言时这个 computed 会重算（不再是启动时定死的中文）。 */
const pageTitle = computed(() => {
  const key = route.meta.titleKey as MessageKey | undefined
  return key ? t(key) : APP_NAME
})

/* 标题 NEW：首次进入整页新增页面时展示一次，并立即记为已看（跨重启持久化，
   离开或下次启动不再显示）；进入路由同时消费侧栏导航 NEW。 */
const titleNewPath = ref('')
watch(
  () => [route.path, settingsStore.showNewBadges, settingsStore.appVersion] as const,
  ([rawPath, enabled, version]) => {
    const path = rawPath.split(/[?#]/)[0] || ''
    markNewNavSeen(path, version)
    if (!enabled || !isNewPage(path, enabled, version)) {
      titleNewPath.value = ''
      return
    }
    if (titleNewPath.value === path) return
    if (isNewPageSeen(path, version)) {
      titleNewPath.value = ''
      return
    }
    titleNewPath.value = path
    markNewPageSeen(path, version)
  },
  { immediate: true },
)
const titleNewHint = computed(() => {
  const key = titleNewPath.value ? newPageHintKey(titleNewPath.value) : undefined
  return key ? t(key) : undefined
})

/* 浏览器标签页标题与页内 h1 **同源**——否则切路由/切语言时页内变了、标签页不动，
   两个「当前页面在哪」的指示互相打架。route 与 locale 都响应式，故 watchEffect
   一次覆盖两种变化。（main.ts 那句 document.title = APP_NAME 是挂载前的首帧
   兜底：此刻 router 还没 ready，读不到 meta。） */
watchEffect(() => {
  document.title = pageTitle.value
})

/* ── Steam 账户（顶栏余额胶囊 + 头像）──
   胶囊默认显示**主账号**余额；点击弹层展示全部绑定账号各自的余额，
   再点击关闭。未绑定时胶囊引导去「我」页。 */
const primaryAccount = computed(() => accountStore.primary)
const wallet = computed(() => primaryAccount.value?.wallet ?? null)
const walletLabel = computed(() => wallet.value?.balance_display ?? '')

/* ── 余额 CNY 换算（顶栏胶囊 + 弹层共用）──
   汇率拉一次内存缓存（fx_rates 表快照，本地接口毫秒级；汇率本身低频变动，
   随钱包 60s 轮询顺带足够）。CNY 原币跳过；无档案币种显示 —。 */
const rateMap = ref<RateMap>(new Map())

/** 换算展示文本：原币 CNY 返回 ''（调用方跳过），缺汇率 '—'，否则 '¥x.xx' */
function walletCnyLabel(w: WalletSnapshot | null): string {
  const info = walletToCny(w, rateMap.value)
  if (info.isCny) return ''
  return formatWalletCny(info.amount)
}

const walletTitle = computed(() => {
  if (!wallet.value) return t('wallet.unboundTip')
  const at = walletSyncedAt(wallet.value)
  const atLabel = at ? t('wallet.titleSynced', { time: at.slice(11, 16) }) : ''
  // 缓存窗内视为同步成功：不把窗外才该呈现的失败错误缀进标题
  const err = walletSyncOk(wallet.value) || !wallet.value.error
    ? ''
    : ` · ${wallet.value.error}`
  const more = accountStore.accounts.length > 1 ? t('wallet.titleMore') : ''
  return t('wallet.titleMain', { balance: wallet.value.balance_display }) + more + atLabel + err
})

/* 余额弹层（点击胶囊展开 / 再点关闭；点外部也关闭） */
const walletPopOpen = ref(false)
const walletPopRef = ref<HTMLElement | null>(null)
const walletPopPos = ref({ top: 0, right: 0 })

async function toggleWalletPop() {
  if (!accountStore.status?.has_cookie) {
    router.push('/account')
    return
  }
  // 再点关闭；打开时锚定胶囊正下方（右对齐）
  if (walletPopOpen.value) {
    walletPopOpen.value = false
    return
  }
  const el = walletPopRef.value?.getBoundingClientRect()
  if (el) {
    walletPopPos.value = { top: el.bottom + 8, right: window.innerWidth - el.right }
  }
  walletPopOpen.value = true
}

function onDocClickClose(e: MouseEvent) {
  const target = e.target as HTMLElement
  if (!walletPopOpen.value) return
  // 宿主内点击（胶囊本身走 toggle）与弹层内点击都不关闭
  if (walletPopRef.value?.contains(target)) return
  if (target.closest('.wallet-balances-pop')) return
  walletPopOpen.value = false
}

const profile = computed(() => accountStore.status?.profile ?? null)
const avatarSrc = computed(() => profile.value?.avatar_url || '/assets/logo_steam.png')
const avatarName = computed(() => profile.value?.persona_name || 'Holdexar')

/** 弹层内手动刷新当前账号余额（60s 轮询静默，这里给气泡反馈） */
async function manualRefreshWallet() {
  if (accountStore.syncing) return
  await accountStore.sync()
  const w = accountStore.status?.wallet
  if (w && walletSyncOk(w)) {
    message.success(t('wallet.toastRefreshed', { balance: w.balance_display }))
  } else if (accountStore.status?.session_expired) {
    // 登录态过期：能自愈的走续期提示，只有用户能解的才要求重新登录
    if (accountStore.status?.session_has_refresh) message.error(t('wallet.toastRenewing'))
    else message.error(t('wallet.toastExpired'))
  } else {
    message.error(accountStore.status?.sync_error || t('wallet.toastFailed'))
  }
}

/* 弹层行快捷切换当前账号：点击行内头像/昵称即生效（切换可逆，无需确认）；
   余额区与行间空白不挂点击，避免误触 */
async function switchWalletAccount(acc: SteamAccountItem) {
  if (acc.is_active || accountStore.switching) return
  try {
    await accountStore.setActive(acc.steam_id)
    message.success(t('wallet.toastSwitched', { name: acc.persona_name || acc.friend_code }))
  } catch (e) {
    message.error(errorText(e))
  }
}
</script>

<template>
  <!-- 局域网解锁页：不套主壳 -->
  <router-view v-if="isBareRoute" />
  <template v-else-if="isMobileShell">
    <MobileShell />
  </template>
  <div v-else class="app-shell" :class="{ 'is-curtained': closeCurtain }">
    <!-- 侧边栏（HlSideNav：分组导航 + 收拢按键；收起态品牌区悬停换
         「侧边栏」图标，点击展开——新手引导入口在「关于」页 logo） -->
    <HlSideNav
      v-model:collapsed="collapsed"
      :groups="navGroups"
      :extra-search-items="extraSearchItems"
      :bottom-item="settingsNavItem"
      :brand-name="APP_NAME"
      :logo-src="logo"
      :always-expand-groups="settingsStore.sidebarExpandAll"
      :sidebar-update="sidebarUpdate"
      @update-click="updaterStore.openDialog()"
      @update-restart="onSidebarRestartUpdate"
    />

    <!-- 主区 -->
    <div class="app-shell__main">
      <header class="app-header">
        <h1 class="app-header__title app-header__title--with-badge">
          <span>{{ pageTitle }}</span>
          <HlNewBadge
            v-if="titleNewPath && titleNewPath === route.path"
            size="md"
            :hint="titleNewHint"
          />
        </h1>

        <div class="app-header__actions">
          <!-- 语言切换（中/EN）：文案显示目标语言，与主题钮同属外观组 -->
          <HlLangToggle :locale="localeStore.locale" @toggle="localeStore.toggle()" />

          <!-- 主题外观切换（纯图标圆钮）—— 与钱包胶囊换位后居前 -->
          <HlThemeToggle :dark="themeStore.isDark" @toggle="toggleTheme" />

          <!-- 站内通知收件箱（铃铛弹层）与新手导览重看入口 -->
          <HlInboxPopover />
          <button
            type="button"
            class="hl-theme-btn"
            :title="t('shell.helpTour')"
            :aria-label="t('shell.helpTour')"
            @click="tour.show()"
          >
            <HlIcon name="help" :size="16" />
          </button>

          <!-- Steam 钱包余额胶囊（主题钮后、头像前）：默认显示主账号余额，点击弹出
               全部账号余额列表，再点关闭；未绑定时显示引导态 -->
          <div v-if="walletLabel" ref="walletPopRef" class="wallet-pop-host">
            <button
              class="header-pill header-pill--wallet"
              :class="{ 'is-open': walletPopOpen }"
              :title="walletTitle"
              :disabled="accountStore.syncing"
              @click="toggleWalletPop"
            >
              <HlIcon name="wallet" />
              <span :class="{ 'wallet-syncing': accountStore.syncing }">
                {{ walletLabel }}
              </span>
              <!-- CNY 换算（原币 CNY 跳过；缺汇率 —） -->
              <span v-if="walletCnyLabel(wallet)" class="header-pill__fx">
                ≈ {{ walletCnyLabel(wallet) }}
              </span>
              <HlIcon name="chevron-down" style="font-size: 10px" />
            </button>
            <Teleport to="body">
              <div
                v-if="walletPopOpen"
                class="wallet-balances-pop"
                :style="{ top: walletPopPos.top + 'px', right: walletPopPos.right + 'px' }"
              >
                <div class="wallet-balances-pop__head">
                  <span>{{ t('wallet.popTitle') }}</span>
                  <button
                    class="wallet-balances-pop__refresh"
                    :title="t('wallet.popRefresh')"
                    :disabled="accountStore.syncing"
                    @click="manualRefreshWallet"
                  >
                    <HlIcon name="refresh" style="font-size: 13px" />
                  </button>
                </div>
                <div
                  v-for="acc in accountStore.accounts"
                  :key="acc.steam_id"
                  class="wallet-balances-row"
                  :class="{ 'is-primary': acc.is_primary, 'is-active': acc.is_active }"
                >
                  <button
                    class="wallet-balances-row__id"
                    :title="acc.is_active ? undefined : t('wallet.popSwitchTip')"
                    :disabled="acc.is_active || accountStore.switching"
                    @click="switchWalletAccount(acc)"
                  >
                    <HlImg class="wallet-balances-row__avatar" :src="acc.avatar_url" alt="">
                      <template #fallback>
                        <span class="wallet-balances-row__avatar wallet-balances-row__avatar--fallback">
                          {{ (acc.persona_name || acc.friend_code || '?').slice(0, 1) }}
                        </span>
                      </template>
                    </HlImg>
                    <span class="wallet-balances-row__name">
                      {{ acc.persona_name || acc.friend_code || t('wallet.noNickname') }}
                      <span v-if="acc.is_primary" class="wallet-balances-row__badge">{{ t('wallet.badgePrimary') }}</span>
                      <span v-if="acc.is_active" class="wallet-balances-row__badge is-cur">{{ t('wallet.badgeCurrent') }}</span>
                    </span>
                  </button>
                  <span class="wallet-balances-row__balance">
                    {{ acc.wallet?.balance_display ?? '—' }}
                    <!-- CNY 换算（原币 CNY 跳过；缺汇率 —） -->
                    <span
                      v-if="acc.wallet && walletCnyLabel(acc.wallet)"
                      class="wallet-balances-row__fx"
                    >
                      ≈ {{ walletCnyLabel(acc.wallet) }}
                    </span>
                  </span>
                </div>
                <div class="wallet-balances-pop__foot">
                  {{ t('wallet.popFoot') }}
                </div>
              </div>
            </Teleport>
          </div>
          <button
            v-else
            class="header-pill header-pill--wallet header-pill--wallet-empty"
            :title="t('wallet.unboundTip')"
            @click="router.push('/account')"
          >
            <HlIcon name="wallet" />
            <span>{{ t('wallet.bind') }}</span>
          </button>

          <!-- Steam 头像（框架 topbar-avatar 标准，最右上角；绑定后显示真实头像/昵称，
              图片加载失败回退首字符；状态点 = Steam 真实在线状态三态） -->
          <HlTopbarAvatar
            :src="avatarSrc"
            :name="avatarName"
            :online="accountStore.status?.is_online ?? false"
            :in-game="accountStore.status?.in_game || ''"
            :title="t('avatar.title', { name: avatarName })"
            @click="router.push('/account')"
          />
        </div>
      </header>

      <main class="app-content">
        <!-- 页内分节定位轨：扫描视图内 [data-section]，无分节页自动隐藏 -->
        <HlSectionRail />
        <div class="view-container">
          <router-view v-slot="{ Component }">
            <!-- :duration 显式定时收尾：过渡被打断（out-in + KeepAlive 高频换装）
                 或 transitionend 丢失时，enter/leave 类靠定时器强制摘除，
                 不然 router-view 会永久停在中间态、新视图挂不进来 -->
            <transition name="route-fade" mode="out-in" :duration="200">
              <!-- include 以逗号切分且不 trim，逗号后不能留空格 -->
              <keep-alive include="AchievementsHall,LibraryFinder,BundlesView,StoreDiscovery">
                <component :is="Component" />
              </keep-alive>
            </transition>
          </router-view>
        </div>
      </main>
    </div>

    <!-- 首次启动产品导览（蒙层+聚光+教练标记气泡；settings KV 判定，自动弹出一次）。
         全局唯一实例：导览要跨路由翻页，挂页面里的实例会被 router.push 卸载 -->
    <ProductTour v-model="tour.open" />

    <!-- 全局更新弹窗（检查/下载/校验/重启全在这里闭环；模糊幕布遮住底层页面）。
         更新模块已从设置页搬出——更新是应用级事务，不该塞在某个页签里。
         常驻提示由顶部状态胶囊的更新活动承担。 -->
    <UpdateDialog />

    <!-- 顶部状态胶囊消息面：顶部悬浮的独立胶囊，状态 / 消息 / 任务 / 详情四态就地切换。
         全局唯一实例——要跨路由存活，挂页面里的实例会被 router.push 卸载 -->
    <HlIsland />

    <!-- 关窗幕布：桌面壳弹出「最小化 / 退出程序」原生弹窗前调用 __hlxCloseCurtain(true)
         拉起，弹窗落定后撤下。
         幕布放页面里而非原生壳另开遮罩窗：后者会让 DWM 整块重新合成，把弹窗
         上屏拖慢 ~600ms；页面侧零延迟，且只盖内容区不盖标题栏。
         模糊由 .is-curtained 给内容加 filter: blur()（毛玻璃），本遮罩只管压暗：
         WebView2 的合成路径下 backdrop-filter 只压暗不模糊。 -->
    <Transition name="hl-curtain-fade">
      <div v-if="closeCurtain" class="hl-close-curtain" />
    </Transition>
  </div>
  <HlBacktop v-if="!isBareRoute" :mobile="isMobileShell" />
</template>

<style scoped>
.app-header__title--with-badge {
  display: inline-flex;
  align-items: center;
  gap: 8px;
}

/* 胶囊宿主：仅定位锚点（弹层 Teleport 到 body，按胶囊 getBoundingClientRect 定位） */
.wallet-pop-host {
  display: inline-flex;
  position: relative;
}

/* 钱包余额胶囊：复用 header-pill 视觉，button 语义可点开/收起 */
.header-pill--wallet {
  cursor: pointer;
  border-color: var(--border-soft);
  color: var(--accent);
  font-weight: 600;
  transition: border-color var(--transition), transform var(--transition);
}

.header-pill--wallet:hover:not(:disabled) {
  border-color: var(--accent);
  transform: translateY(-1px);
}

.header-pill--wallet:disabled {
  cursor: default;
  opacity: 0.7;
}

.header-pill--wallet.is-open {
  border-color: var(--accent);
}

/* 未绑定引导态：虚线描边 + 弱化文字，与真实余额胶囊区分 */
.header-pill--wallet-empty {
  border-style: dashed;
  color: var(--text-muted);
  font-weight: 500;
}

/* 顶栏胶囊内 CNY 换算：弱化小字，绿色 = 换算收益/资产语义 */
.header-pill__fx {
  font-size: 11px;
  font-weight: 500;
  color: var(--success);
  white-space: nowrap;
}

.wallet-syncing {
  animation: wallet-pulse 0.8s ease-in-out infinite alternate;
}

@keyframes wallet-pulse {
  from {
    opacity: 0.55;
  }
  to {
    opacity: 1;
  }
}
</style>

<!-- 全局（非 scoped）：弹层 Teleport 到 body，样式须全局挂载 -->
<style lang="css">
.wallet-balances-pop {
  position: fixed;
  z-index: 1200;
  min-width: 280px;
  max-width: 360px;
  padding: 8px;
  border-radius: 12px;
  border: 1px solid var(--border-soft);
  background: var(--bg-card);
  box-shadow: 0 10px 32px rgba(0, 0, 0, 0.28);
}

.wallet-balances-pop__head {
  font-size: 11.5px;
  color: var(--text-muted);
  padding: 2px 8px 8px;
  border-bottom: 1px solid var(--border-soft);
  margin-bottom: 4px;
  display: flex;
  align-items: center;
  justify-content: space-between;
}

.wallet-balances-pop__refresh {
  width: 22px;
  height: 22px;
  border-radius: 6px;
  border: 1px solid transparent;
  background: transparent;
  color: var(--text-muted);
  cursor: pointer;
  display: grid;
  place-items: center;
  transition: var(--transition);
}

.wallet-balances-pop__refresh:hover:not(:disabled) {
  color: var(--accent);
  border-color: var(--border-soft);
}

.wallet-balances-pop__refresh:disabled {
  cursor: default;
  opacity: 0.5;
  animation: wallet-refresh-pulse 0.8s ease-in-out infinite alternate;
}

@keyframes wallet-refresh-pulse {
  from {
    opacity: 0.55;
  }
  to {
    opacity: 1;
  }
}

.wallet-balances-row {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 7px 8px;
  border-radius: 8px;
}

.wallet-balances-row.is-active {
  background: var(--surface-inset, transparent);
}

.wallet-balances-row__avatar {
  width: 26px;
  height: 26px;
  border-radius: 6px;
  object-fit: cover;
  flex-shrink: 0;
  border: 1px solid var(--border-soft);
}

.wallet-balances-row__avatar--fallback {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  font-size: 12px;
  color: var(--text-muted);
}

/* 行内头像+昵称是切换点击区（可点切换当前账号）；余额区与空白不挂点击 */
.wallet-balances-row__id {
  display: flex;
  align-items: center;
  gap: 10px;
  flex: 1 1 auto;
  min-width: 0;
  padding: 0;
  border: 0;
  background: transparent;
  font: inherit;
  color: inherit;
  text-align: left;
  cursor: pointer;
  border-radius: 6px;
}

.wallet-balances-row__id:disabled {
  cursor: default;
}

.wallet-balances-row__id:hover:not(:disabled) .wallet-balances-row__name {
  color: var(--accent);
}

.wallet-balances-row__name {
  flex: 1 1 auto;
  min-width: 0;
  font-size: 13px;
  color: var(--text-primary);
  display: flex;
  align-items: center;
  gap: 5px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.wallet-balances-row__badge {
  font-size: 10px;
  padding: 0 5px;
  border-radius: 999px;
  color: var(--accent);
  border: 1px solid var(--accent);
  flex-shrink: 0;
}

.wallet-balances-row__badge.is-cur {
  color: var(--success, #27ae60);
  border-color: var(--success, #27ae60);
}

.wallet-balances-row__balance {
  flex-shrink: 0;
  font-size: 13.5px;
  font-weight: 700;
  color: var(--accent);
  font-variant-numeric: tabular-nums;
}

/* 弹层行内 CNY 换算：小字绿色，余额右侧换行对齐 */
.wallet-balances-row__balance .wallet-balances-row__fx {
  display: block;
  margin-top: 1px;
  font-size: 10.5px;
  font-weight: 500;
  color: var(--success);
  text-align: right;
}

.wallet-balances-pop__foot {
  font-size: 10.5px;
  color: var(--text-muted);
  padding: 6px 8px 2px;
  border-top: 1px solid var(--border-soft);
  margin-top: 4px;
}

/* 更新已下载：全局重启提示 */
.update-ready__text {
  margin: 0 0 8px;
  font-size: 13.5px;
  line-height: 1.65;
  color: var(--text-primary);
}
.update-ready__hint {
  margin: 0;
  font-size: 12px;
  line-height: 1.6;
  color: var(--text-muted);
}
</style>

<!-- 系统级「减少动态效果」：钱包同步中的呼吸脉冲是**无限循环**动画，不能靠
     --motion-scale（0s + infinite 会空转），必须显式关掉。此前它漏在
     hl-framework.css 那份降级清单之外——那份清单只管 .hl-* 前缀。 -->
<style scoped>
@media (prefers-reduced-motion: reduce) {
  .wallet-syncing { animation: none; }
}
</style>
