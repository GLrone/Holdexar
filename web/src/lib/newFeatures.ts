/**
 * 版本化「NEW」功能角标注册表（单一事实源）。
 *
 * 角标统一显示为 NEW 胶囊，且只在真正第一次看到时出现：
 * - 导航、页签、页内模块：用户点击/首次展示后立即记入本地已看记录，下一次不再显示（跨重启保留）。
 * - 页面主标题：首次进入该页展示一次，离开后或下次启动不再显示。
 * - 运行版本（归一化为 major.minor.patch）与 NEW_FEATURES_VERSION 不一致时自动全部隐藏，
 *   避免忘记更新清单导致过期角标常驻；已看记录按版本隔离，新版本重新计数。
 */

import { onBeforeUnmount, onDeactivated, ref, watch } from 'vue'
import type { MessageKey } from '@/locales'

export const NEW_FEATURES_VERSION = '0.4.3'

/** 相对上一稳定版全新引入的完整路由页面（侧栏 + 主标题显示 NEW） */
export const NEW_PAGES: Readonly<Record<string, MessageKey>> = {
  '/library/boards': 'newBadge.hint.libraryBoards',
  '/price-events': 'newBadge.hint.priceEvents',
  '/support': 'newBadge.hint.support',
}

/** 既有页面中内含新子页签或新模块的侧边栏路由（侧栏显示 NEW，页内由子页签/模块继续标示） */
export const NEW_ROUTE_FEATURES: Readonly<Record<string, MessageKey>> = {
  '/library': 'newBadge.hint.library',
  '/gamelib': 'newBadge.hint.gamelib',
  '/bundles': 'newBadge.hint.bundles',
  '/pool': 'newBadge.hint.pool',
  '/bills': 'newBadge.hint.bills',
  '/alerts': 'newBadge.hint.alerts',
  '/crawl': 'newBadge.hint.crawl',
  '/settings': 'newBadge.hint.settings',
  '/about': 'newBadge.hint.about',
}

export type NewFeatureKey =
  | 'library.import'
  | 'crawl.gamepass'
  | 'gamelib.wishlist'
  | 'gamelib.wishCompare'
  | 'bundles.humble'
  | 'bundles.choice'
  | 'bundles.fanatical'
  | 'bundles.gmg'
  | 'bundles.market'
  | 'pool.shortlist'
  | 'bills.insights'
  | 'alerts.edition'
  | 'gameDetail.buyingInfo'
  | 'gameDetail.discountPattern'
  | 'gameDetail.reviews'
  | 'settings.newBadges'
  | 'settings.diagnostics'
  | 'settings.beta'
  | 'about.qqGroup'

/** 具体功能/模块/控件 → 悬停说明词条键 */
export const NEW_FEATURES: Readonly<Record<NewFeatureKey, MessageKey>> = {
  'library.import': 'newBadge.hint.libraryImport',
  'crawl.gamepass': 'newBadge.hint.crawlGamepass',
  'gamelib.wishlist': 'newBadge.hint.gamelibWishlist',
  'gamelib.wishCompare': 'newBadge.hint.gamelibWishCompare',
  'bundles.humble': 'newBadge.hint.bundlesHumble',
  'bundles.choice': 'newBadge.hint.bundlesChoice',
  'bundles.fanatical': 'newBadge.hint.bundlesFanatical',
  'bundles.gmg': 'newBadge.hint.bundlesGmg',
  'bundles.market': 'newBadge.hint.bundlesMarket',
  'pool.shortlist': 'newBadge.hint.poolShortlist',
  'bills.insights': 'newBadge.hint.billsInsights',
  'alerts.edition': 'newBadge.hint.alertsEdition',
  'gameDetail.buyingInfo': 'newBadge.hint.gameBuyingInfo',
  'gameDetail.discountPattern': 'newBadge.hint.gameDiscountPattern',
  'gameDetail.reviews': 'newBadge.hint.gameReviews',
  'settings.newBadges': 'newBadge.hint.settingsNewBadges',
  'settings.diagnostics': 'newBadge.hint.settingsDiagnostics',
  'settings.beta': 'newBadge.hint.settingsBeta',
  'about.qqGroup': 'newBadge.hint.aboutQqGroup',
}

export interface PageTabNewMeta {
  kind: 'new' | 'contains'
  feature: NewFeatureKey
}

/** 子页签级角标：new = 整页签为新增，contains = 既有页签内含新模块；两者统一显示 NEW 胶囊 */
export const NEW_PAGE_TABS: Readonly<Record<string, Readonly<Record<string, PageTabNewMeta>>>> = {
  '/gamelib': {
    wishlist: { kind: 'new', feature: 'gamelib.wishlist' },
  },
  '/bundles': {
    humble: { kind: 'new', feature: 'bundles.humble' },
    choice: { kind: 'new', feature: 'bundles.choice' },
    fanatical: { kind: 'new', feature: 'bundles.fanatical' },
    gmg: { kind: 'new', feature: 'bundles.gmg' },
    market: { kind: 'new', feature: 'bundles.market' },
  },
  '/bills': {
    ledger: { kind: 'contains', feature: 'bills.insights' },
  },
  '/alerts': {
    rules: { kind: 'contains', feature: 'alerts.edition' },
  },
  '/settings': {
    general: { kind: 'contains', feature: 'settings.newBadges' },
    help: { kind: 'contains', feature: 'settings.diagnostics' },
  },
}

/** 归一化版本号为 major.minor.patch（剥离 v 前缀与 -beta.1 等预发布尾段）。 */
export function normalizeAppVersion(appVersion?: string): string {
  const raw = (appVersion ?? '').trim().replace(/^[vV]/, '')
  const match = raw.match(/^(\d+\.\d+\.\d+)/)
  return match ? match[1] : raw
}

/** 当前运行版本是否匹配本清单；未就绪/开发构建视为匹配，不同正式版本返回 false。 */
export function isCurrentVersionMatch(appVersion?: string): boolean {
  const raw = (appVersion ?? '').trim()
  if (!raw || raw === 'dev' || raw === '0.0.0' || raw.startsWith('dev-')) return true
  return normalizeAppVersion(raw) === NEW_FEATURES_VERSION
}

function cleanPath(path: string): string {
  return path.split(/[?#]/)[0] || ''
}

/* ── 已看记录（localStorage，按版本隔离；用递增信号驱动模板响应式刷新） ── */
export type NewSeenKind = 'nav' | 'page' | 'tab' | 'feature'
const NEW_SEEN_KEY = 'holdexar_new_seen'
const seenTick = ref(0)

function seenVersion(appVersion?: string): string {
  const version = normalizeAppVersion(appVersion)
  return !version || version === 'dev' ? NEW_FEATURES_VERSION : version
}

function readSeenMap(): Record<string, string[]> {
  try {
    if (typeof localStorage === 'undefined') return {}
    const raw: unknown = JSON.parse(localStorage.getItem(NEW_SEEN_KEY) || '{}')
    if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return {}
    return raw as Record<string, string[]>
  } catch {
    return {}
  }
}

/** 指定角标是否已看过（跨重启持久化）。 */
export function isNewSeen(kind: NewSeenKind, id: string, appVersion?: string): boolean {
  const list = seenTick.value >= 0 ? readSeenMap()[seenVersion(appVersion)] : []
  return Array.isArray(list) && list.includes(`${kind}:${id}`)
}

/** 把指定角标记为已看并落本地存储。 */
export function markNewSeen(kind: NewSeenKind, id: string, appVersion?: string): void {
  const key = `${kind}:${id}`
  const version = seenVersion(appVersion)
  const map = readSeenMap()
  const list = Array.isArray(map[version]) ? map[version] : []
  if (list.includes(key)) return
  map[version] = [...list, key]
  try {
    if (typeof localStorage !== 'undefined') localStorage.setItem(NEW_SEEN_KEY, JSON.stringify(map))
  } catch {
    /* 静默 */
  }
  seenTick.value++
}

/** 是否为当前版本的整页新增页面（侧栏/主标题的资格判定）。 */
export function isNewPage(path: string, enabled: boolean, appVersion?: string): boolean {
  if (!enabled || !isCurrentVersionMatch(appVersion)) return false
  return cleanPath(path) in NEW_PAGES
}

/** 获取全新页面的悬停说明词条键。 */
export function newPageHintKey(path: string): MessageKey | undefined {
  return NEW_PAGES[cleanPath(path)]
}

/** 页面主标题角标是否已消费。 */
export function isNewPageSeen(path: string, appVersion?: string): boolean {
  return isNewSeen('page', cleanPath(path), appVersion)
}

/** 标记页面主标题角标已展示。 */
export function markNewPageSeen(path: string, appVersion?: string): void {
  markNewSeen('page', cleanPath(path), appVersion)
}

/** 侧栏导航项是否显示 NEW（整页新增或内含新页签/新模块，且尚未点击过）。 */
export function hasNewNavBadge(path: string, enabled: boolean, appVersion?: string): boolean {
  if (!enabled || !isCurrentVersionMatch(appVersion)) return false
  const p = cleanPath(path)
  if (!(p in NEW_PAGES) && !(p in NEW_ROUTE_FEATURES)) return false
  return !isNewSeen('nav', p, appVersion)
}

/** 获取侧栏导航项 NEW 的悬停说明词条键。 */
export function newNavHintKey(path: string): MessageKey | undefined {
  const p = cleanPath(path)
  return NEW_PAGES[p] ?? NEW_ROUTE_FEATURES[p]
}

/** 点击/进入导航项后消费侧栏 NEW。 */
export function markNewNavSeen(path: string, appVersion?: string): void {
  const p = cleanPath(path)
  if (p in NEW_PAGES || p in NEW_ROUTE_FEATURES) markNewSeen('nav', p, appVersion)
}

/** 判断指定功能/模块是否应展示 NEW（尚未看过才显示）。 */
export function hasNewFeature(key: string, enabled: boolean, appVersion?: string): boolean {
  if (!enabled || !isCurrentVersionMatch(appVersion)) return false
  return key in NEW_FEATURES && !isNewSeen('feature', key, appVersion)
}

/** 获取功能/模块的悬停说明词条键。 */
export function newFeatureHintKey(key: NewFeatureKey): MessageKey {
  return NEW_FEATURES[key]
}

/** 标记指定功能/模块的 NEW 已看。 */
export function markNewFeatureSeen(key: string, appVersion?: string): void {
  if (key in NEW_FEATURES) markNewSeen('feature', key, appVersion)
}

/** 查询子页签的角标元数据（new 新增页签 / contains 内含新模块）。 */
export function pageTabNewMeta(path: string, tabKey: string): PageTabNewMeta | undefined {
  return NEW_PAGE_TABS[cleanPath(path)]?.[tabKey]
}

/** 子页签是否显示 NEW（尚未点击过才显示）。 */
export function hasNewTab(path: string, tabKey: string, enabled: boolean, appVersion?: string): boolean {
  if (!enabled || !isCurrentVersionMatch(appVersion)) return false
  const p = cleanPath(path)
  if (!pageTabNewMeta(p, tabKey)) return false
  return !isNewSeen('tab', `${p}:${tabKey}`, appVersion)
}

/** 点击页签后消费该页签的 NEW。 */
export function markNewTabSeen(path: string, tabKey: string, appVersion?: string): void {
  const p = cleanPath(path)
  if (pageTabNewMeta(p, tabKey)) markNewSeen('tab', `${p}:${tabKey}`, appVersion)
}

export interface NewFeatureSeenSettings {
  showNewBadges: boolean
  appVersion: string
}

/**
 * 页内新功能角标：真正首次可见时展示一次并立即记为已看（跨重启持久化，下次不再显示）。
 * active 用于常驻挂载但按条件才可见的容器（如弹窗）；点击相关控件时调用 dismiss 立即收起。
 */
export function useNewFeatureSeen(
  key: NewFeatureKey,
  settings: NewFeatureSeenSettings,
  active?: () => boolean,
) {
  const show = ref(false)
  let consumed = false
  const stop = watch(
    () => [active ? active() : true, settings.showNewBadges, settings.appVersion] as const,
    ([isActive, enabled, version]) => {
      if (!isActive) {
        show.value = false
        return
      }
      if (consumed) return
      consumed = true
      if (!enabled || !hasNewFeature(key, enabled, version)) {
        show.value = false
        return
      }
      show.value = true
      markNewFeatureSeen(key, version)
    },
    { immediate: true },
  )
  onBeforeUnmount(stop)
  onDeactivated(() => { show.value = false })
  function dismiss() {
    show.value = false
    markNewFeatureSeen(key, settings.appVersion)
  }
  return { show, dismiss }
}
