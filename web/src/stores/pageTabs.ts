import type { MessageKey } from '@/locales'

export interface PageTabEntry {
  /** 页签 key（与该页 ?s= 查询参数值一致，作为子项跳转参数） */
  key: string
  /** 词条 key，渲染期翻译（不存译文，切语言随侧栏重渲染） */
  labelKey: MessageKey
}

// 侧栏、功能搜索和页面共用页签顺序，首项是默认页签。
const pages = {
  '/bundles': [
    { key: 'steam', labelKey: 'hbChoice.tab.steam' },
    { key: 'humble', labelKey: 'hbChoice.tab.humble' },
    { key: 'choice', labelKey: 'hbChoice.tab.choice' },
    { key: 'fanatical', labelKey: 'hbChoice.tab.fanatical' },
    { key: 'gmg', labelKey: 'hbChoice.tab.gmg' },
    { key: 'market', labelKey: 'hbChoice.tab.market' },
  ],
  '/gamelib': [
    { key: 'owned', labelKey: 'gamelib.tab.owned' },
    { key: 'wishlist', labelKey: 'wishes.tab' },
    { key: 'insights', labelKey: 'gamelib.tab.insights' },
    { key: 'family', labelKey: 'gamelib.tab.family' },
    { key: 'play', labelKey: 'gamelib.tab.play' },
  ],
  '/family': [
    { key: 'contrib', labelKey: 'family.tab.contrib' },
    { key: 'heat', labelKey: 'family.tab.heat' },
    { key: 'buy', labelKey: 'family.tab.buy' },
    { key: 'wish', labelKey: 'family.tab.wish' },
  ],
  '/bills': [
    { key: 'ledger', labelKey: 'bills.tab.ledger' },
    { key: 'topup', labelKey: 'bills.tab.topup' },
    { key: 'cdk', labelKey: 'bills.tab.cdk' },
  ],
  '/settings': [
    { key: 'general', labelKey: 'settings.tab.general' },
    { key: 'notification', labelKey: 'settings.tab.notification' },
    { key: 'data', labelKey: 'settings.tab.data' },
    { key: 'access', labelKey: 'settings.tab.access' },
    { key: 'help', labelKey: 'settings.tab.help' },
  ],
  '/alerts': [
    { key: 'overview', labelKey: 'alerts.center.overview' },
    { key: 'types', labelKey: 'alerts.center.types' },
    { key: 'rules', labelKey: 'alerts.center.rules' },
    { key: 'history', labelKey: 'alerts.center.history' },
  ],
  '/toolbox': [
    { key: 'cdk', labelKey: 'toolbox.tab.cdk' },
    { key: 'poster', labelKey: 'share.tab.poster' },
    { key: 'html', labelKey: 'share.tab.html' },
    { key: 'xlsx', labelKey: 'share.tab.xlsx' },
  ],
} satisfies Record<string, PageTabEntry[]>

export type TabbedPage = keyof typeof pages
export const pageTabs: Partial<Record<string, PageTabEntry[]>> = pages

export const settingsSections: Record<string, string> = {
  backup: 'data', security: 'data', export: 'data', tour: 'general', sidebar: 'general', lan: 'access',
  accent: 'general', diagnostics: 'help', faq: 'help',
}

export function mobileLibraryTab(path: string, query: { s?: unknown; tab?: unknown }) {
  if (path === '/gamelib') return query.s === 'wishlist' ? 'wishlist' : 'owned'
  if (path === '/bundles') return 'bundles'
  if (path === '/library') return query.tab === 'owned' || query.tab === 'bundles' ? query.tab : 'all'
}

export function activePageTab(path: string, section: unknown) {
  const tabs = pageTabs[path]
  if (!tabs) return
  const key = path === '/settings' && typeof section === 'string' ? settingsSections[section] ?? section : section
  return tabs.find(tab => tab.key === key)?.key ?? tabs[0].key
}
