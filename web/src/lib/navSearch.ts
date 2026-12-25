import type { MessageKey } from '@/locales'
import type { PageTabEntry } from '@/stores/pageTabs'

const sections: Record<string, MessageKey[]> = {
  '/dashboard': ['priceEvent.cycle.title', 'dashboard.section.epicFree', 'dashboard.section.hbChoice'],
  '/pool': ['pool.section.steamAccount', 'pool.section.regions', 'pool.section.groups', 'pool.section.items'],
  '/account': ['settings.section.steamAccount', 'settings.section.account'],
  '/bills': ['bills.section.overview', 'bills.section.stats', 'bills.section.chart'],
  '/rates': ['rates.section.rates', 'rates.section.history', 'rates.section.convert', 'rates.section.allCurrencies'],
  '/toolbox': ['toolbox.section.cdk'],
  '/achievements': ['achievements.section.overview', 'achievements.section.challenges', 'achievements.section.social'],
  '/crawl': [
    'crawl.section.start', 'crawl.section.queue', 'crawl.section.discovery', 'crawl.section.historyTasks',
    'crawl.section.bundleImport', 'crawl.section.localData', 'crawl.section.bulkImport', 'crawl.section.favImport',
    'crawl.section.owned', 'crawl.section.jobs',
  ],
  '/proxies': [
    'proxies.section.routing', 'proxies.section.clash', 'proxies.section.healthruns',
    'proxies.section.nodes', 'proxies.section.console', 'proxies.section.jobruns',
  ],
}

const extraLinks: Record<string, [MessageKey, string][]> = {
  '/pool': [
    ['pool.items.addTitle', '?add=1'],
    ['pool.discovery.title', '?rules=1'],
  ],
  '/settings': [
    ['settings.section.sidebar', '?s=general#settings.section.sidebar'],
    ['settings.section.tour', '?s=general#settings.section.tour'],
    ['settings.section.backup', '?s=data#settings.section.backup'],
    ['settings.security.modeLabel', '?s=data#settings.section.security'],
    ['plugins.title', '?s=access#plugins.title'],
    ['settings.section.lan', '?s=access#settings.section.lan'],
  ],
}

const keywords: Partial<Record<MessageKey, MessageKey[]>> = {
  'nav.library': ['shell.find.store'],
  'nav.events': ['shell.find.calendar'],
  'nav.pool': ['shell.find.pool'],
  'nav.fetch': ['fetch.epic.label', 'fetch.hb.label', 'fetch.boards.label', 'fetch.interval.label', 'fetch.schedule.time'],
  'nav.about': ['shell.find.about'],
  'pool.items.addTitle': ['shell.find.add'],
  'pool.discovery.title': ['shell.find.auto', 'pool.discovery.open', 'pool.discovery.catalog'],
  'settings.section.steamAccount': ['shell.find.account'],
  'settings.tab.notification': ['shell.find.mail'],
  'settings.section.backup': ['shell.find.backup'],
  'settings.security.modeLabel': ['shell.find.security'],
  'settings.section.lan': ['shell.find.lan'],
  'alerts.center.rules': ['shell.find.alert'],
  'share.tab.poster': ['shell.find.poster'],
  'share.tab.xlsx': ['shell.find.sheet'],
  'toolbox.section.cdk': ['shell.find.key'],
  'proxies.section.clash': ['shell.find.network'],
  'crawl.section.start': ['shell.find.tasks', 'crawl.start.repair', 'crawl.autoPrice.label'],
  'crawl.section.discovery': ['shell.find.clean'],
  'crawl.section.historyTasks': ['shell.find.history', 'historyTasks.autoLabel', 'historyTasks.pause'],
}

export function pageTabHash(path: string) {
  if (path === '/bills') return '#bills.section.ledger'
  if (path === '/family') return '#family.section.activity'
  return ''
}

export function isSearchablePage(path: string) {
  return path !== '/unlock' && !path.startsWith('/m/') && !path.includes(':')
}

export function navigationLinks(path: string, pageKey: MessageKey, tabs: PageTabEntry[] = []) {
  const links: [MessageKey, string][] = [[pageKey, ''], ...(extraLinks[path] ?? [])]
  for (const tab of tabs) links.push([tab.labelKey, `?s=${tab.key}${pageTabHash(path)}`])
  for (const section of sections[path] ?? []) links.push([section, `#${section}`])
  return links.map(([key, suffix]) => ({
    to: path + suffix,
    key,
    keywords: keywords[key] ?? [],
  }))
}

export function searchNavigation<T extends { titles: string[], terms: string }>(items: T[], query: string) {
  const needle = query.trim().toLowerCase()
  if (!needle) return items
  const words = needle.split(/\s+/)
  const matches: T[][] = [[], [], [], []]
  for (const item of items) {
    const names = item.titles.map(name => name.toLowerCase())
    const text = names.join(' ') + ' ' + item.terms.toLowerCase()
    if (!words.every(word => text.includes(word))) continue
    const rank = names.includes(needle) ? 0
      : names.some(name => name.startsWith(needle)) ? 1
        : names.some(name => name.includes(needle)) ? 2 : 3
    matches[rank].push(item)
  }
  return matches.flat()
}
