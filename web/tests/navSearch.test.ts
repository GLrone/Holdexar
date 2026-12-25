import assert from 'node:assert/strict'
import { test } from 'node:test'
import { isSearchablePage, navigationLinks, searchNavigation } from '../src/lib/navSearch.ts'
import { activePageTab, mobileLibraryTab, pageTabs } from '../src/stores/pageTabs.ts'
import zhShell from '../src/locales/zh-CN/shell.ts'
import enShell from '../src/locales/en/shell.ts'
import zhPool from '../src/locales/zh-CN/pool.ts'
import enPool from '../src/locales/en/pool.ts'
import zhCrawl from '../src/locales/zh-CN/crawl.ts'
import enCrawl from '../src/locales/en/crawl.ts'
import zhIsland from '../src/locales/zh-CN/island.ts'
import enIsland from '../src/locales/en/island.ts'

const zh: Record<string, string> = { ...zhShell, ...zhPool, ...zhCrawl, ...zhIsland }
const en: Record<string, string | undefined> = { ...enShell, ...enPool, ...enCrawl, ...enIsland }
const names = (key: string) => [zh[key], en[key] ?? zh[key]]
test('只收录无需对象参数的桌面页面', () => {
  for (const path of ['/unlock', '/game/:appid', '/m/status', '/:pathMatch(.*)*']) assert.equal(isSearchablePage(path), false)
  for (const path of ['/library/boards', '/price-events']) assert.equal(isSearchablePage(path), true)
})

const items = [
  ...navigationLinks('/pool', 'nav.pool'),
  ...navigationLinks('/crawl', 'nav.crawl'),
].map(link => ({ to: link.to, titles: names(link.key), terms: link.keywords.flatMap(names).join(' ') }))

test('中英文历史价格查询直接定位任务分节，不触发操作', () => {
  for (const query of ['历史价格', '价格走势', '关闭历史采集', '关闭历史价格采集', '自动采集历史价格', '关自动采集', ' PRICE History ', 'price trend']) {
    assert.equal(searchNavigation(items, query)[0]?.to, '/crawl#crawl.section.historyTasks', query)
  }
})

test('自动发现优先打开规则，清理和添加关注进入不同位置', () => {
  for (const [query, to] of [
    ['添加关注', '/pool?add=1'],
    ['follow game', '/pool?add=1'],
    ['自动发现', '/pool?rules=1'],
    ['Discovery rules', '/pool?rules=1'],
    ['清理未发行', '/crawl#crawl.section.discovery'],
    ['我的关注', '/pool'],
  ]) assert.equal(searchNavigation(items, query)[0]?.to, to, query)
  assert.deepEqual(searchNavigation(items, '    '), items)
  assert.deepEqual(searchNavigation(items, '价格走势 无关项'), [])
})

test('全部页签从首次打开起即可定位，侧栏和页面保留同一默认项', () => {
  for (const [path, tabs] of Object.entries(pageTabs)) {
    const links = navigationLinks(path, 'nav.dashboard', tabs)
    assert.equal(activePageTab(path, undefined), tabs![0].key)
    assert.equal(activePageTab(path, 'invalid'), tabs![0].key)
    for (const tab of tabs!) {
      const link = links.find(link => link.key === tab.labelKey)!
      const url = new URL(link.to, 'https://localhost/')
      assert.equal(url.pathname, path)
      assert.equal(url.searchParams.get('s'), tab.key)
      assert.equal(activePageTab(path, tab.key), tab.key)
      if (path === '/bills') assert.equal(url.hash, '#bills.section.ledger')
      if (path === '/family') assert.equal(url.hash, '#family.section.activity')
    }
  }
  assert.equal(activePageTab('/settings', 'backup'), 'data')
  assert.equal(activePageTab('/settings', 'lan'), 'access')
  assert.equal(activePageTab('/settings', 'tour'), 'general')
  assert.equal(activePageTab('/crawl', 'backup'), undefined)
})

test('mobile library preserves wishlist and store destinations without replacing a hidden tab', () => {
  assert.equal(mobileLibraryTab('/gamelib', { s: 'wishlist' }), 'wishlist')
  assert.equal(mobileLibraryTab('/gamelib', {}), 'owned')
  assert.equal(mobileLibraryTab('/library', {}), 'all')
  assert.equal(mobileLibraryTab('/library', { tab: 'bundles' }), 'bundles')
  assert.equal(mobileLibraryTab('/library', { tab: 'owned' }), 'owned')
  for (const { key } of pageTabs['/bundles']!) {
    assert.equal(mobileLibraryTab('/bundles', { s: key }), 'bundles')
    assert.equal(activePageTab('/bundles', key), key)
  }
  assert.equal(mobileLibraryTab('/game/620', { s: 'wishlist' }), undefined)
})
