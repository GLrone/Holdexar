import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { stripTypeScriptTypes } from 'node:module'
import { test } from 'node:test'
import { createPinia, setActivePinia } from 'pinia'

import {
  NEW_FEATURES,
  NEW_FEATURES_VERSION,
  NEW_PAGES,
  NEW_ROUTE_FEATURES,
  hasNewFeature,
  hasNewNavBadge,
  hasNewTab,
  isCurrentVersionMatch,
  isNewPage,
  isNewPageSeen,
  isNewSeen,
  markNewFeatureSeen,
  markNewNavSeen,
  markNewPageSeen,
  markNewTabSeen,
  newFeatureHintKey,
  newNavHintKey,
  newPageHintKey,
  normalizeAppVersion,
  pageTabNewMeta,
} from '../src/lib/newFeatures.ts'

function mockStorage(): Map<string, string> {
  const storage = new Map<string, string>()
  Object.defineProperty(globalThis, 'localStorage', {
    configurable: true,
    value: {
      getItem: (k: string) => storage.get(k) ?? null,
      setItem: (k: string, v: string) => { storage.set(k, v) },
      removeItem: (k: string) => { storage.delete(k) },
    },
  })
  return storage
}

test('版本匹配正确归一化 v 前缀与预发布尾段，并自动淘汰非当前版本', () => {
  assert.equal(NEW_FEATURES_VERSION, '0.4.3')
  assert.equal(normalizeAppVersion('v0.4.3-beta.1'), '0.4.3')
  assert.equal(isCurrentVersionMatch('0.4.3'), true)
  assert.equal(isCurrentVersionMatch('v0.4.3'), true)
  assert.equal(isCurrentVersionMatch('0.4.3-beta.1'), true)
  assert.equal(isCurrentVersionMatch('dev'), true)
  assert.equal(isCurrentVersionMatch(''), true)
  assert.equal(isCurrentVersionMatch('0.4.4'), false)
  assert.equal(isCurrentVersionMatch('0.5.0'), false)
  assert.equal(isCurrentVersionMatch('0.4.2'), false)
})

test('enabled=false 时所有 NEW 角标隐藏', () => {
  mockStorage()
  assert.equal(isNewPage('/library/boards', false, '0.4.3'), false)
  assert.equal(hasNewNavBadge('/support', false, '0.4.3'), false)
  assert.equal(hasNewNavBadge('/bundles', false, '0.4.3'), false)
  assert.equal(hasNewTab('/gamelib', 'wishlist', false, '0.4.3'), false)
  assert.equal(hasNewFeature('bundles.market', false, '0.4.3'), false)
  assert.equal(hasNewFeature('settings.beta', false, '0.4.3'), false)
  assert.equal(hasNewFeature('about.qqGroup', false, '0.4.3'), false)
})

test('NEW 注册表：整页页面、既有页面内含新内容、页签与模块提示键完整', () => {
  mockStorage()
  for (const p of Object.keys(NEW_PAGES)) {
    assert.equal(isNewPage(p, true, '0.4.3-beta.1'), true)
    assert.equal(hasNewNavBadge(p, true, '0.4.3-beta.1'), true)
    assert.ok(newPageHintKey(p))
    assert.equal(newNavHintKey(p), newPageHintKey(p))
    assert.equal(isNewPage(p, true, '0.4.4'), false)
  }
  for (const p of Object.keys(NEW_ROUTE_FEATURES)) {
    assert.equal(isNewPage(p, true, '0.4.3'), false, `${p} 不是整页新增`)
    assert.equal(hasNewNavBadge(p, true, '0.4.3'), true, `${p} 侧栏应显示 NEW`)
    assert.ok(newNavHintKey(p))
    assert.equal(hasNewNavBadge(p, true, '0.4.4'), false)
  }
  assert.equal(NEW_ROUTE_FEATURES['/dashboard' as keyof typeof NEW_ROUTE_FEATURES], undefined)
  assert.equal(hasNewNavBadge('/proxies', true, '0.4.3'), false)

  assert.deepEqual(pageTabNewMeta('/gamelib', 'wishlist'), { kind: 'new', feature: 'gamelib.wishlist' })
  assert.deepEqual(pageTabNewMeta('/bills', 'ledger'), { kind: 'contains', feature: 'bills.insights' })
  assert.equal(hasNewTab('/gamelib', 'wishlist', true, '0.4.3'), true)
  assert.equal(hasNewTab('/gamelib', 'owned', true, '0.4.3'), false)

  for (const key of Object.keys(NEW_FEATURES) as Array<keyof typeof NEW_FEATURES>) {
    assert.equal(hasNewFeature(key, true, '0.4.3'), true)
    assert.ok(newFeatureHintKey(key))
    assert.equal(hasNewFeature(key, true, '0.4.4'), false)
  }
  assert.equal(hasNewFeature('unknown.feature', true, '0.4.3'), false)
})

test('NEW 只在第一次显示：标记已看后持久化隐藏，不同位置互不串用且按版本隔离', () => {
  const storage = mockStorage()
  // 侧栏导航：点击后隐藏并持久化，重启（重读 localStorage）仍隐藏
  assert.equal(hasNewNavBadge('/library', true, '0.4.3-beta.1'), true)
  markNewNavSeen('/library', '0.4.3-beta.1')
  assert.equal(hasNewNavBadge('/library', true, '0.4.3-beta.1'), false)
  assert.ok((storage.get('holdexar_new_seen') ?? '').includes('nav:/library'))

  // 整页标题：消费页记录后隐藏，不影响侧栏导航记录
  assert.equal(isNewPageSeen('/support', '0.4.3'), false)
  markNewPageSeen('/support', '0.4.3')
  assert.equal(isNewPageSeen('/support', '0.4.3'), true)
  assert.equal(hasNewNavBadge('/support', true, '0.4.3'), true)

  // 子页签：独立于同 key 的页内功能记录
  assert.equal(hasNewTab('/bills', 'ledger', true, '0.4.3'), true)
  assert.equal(hasNewFeature('bills.insights', true, '0.4.3'), true)
  markNewTabSeen('/bills', 'ledger', '0.4.3')
  assert.equal(hasNewTab('/bills', 'ledger', true, '0.4.3'), false)
  assert.equal(hasNewFeature('bills.insights', true, '0.4.3'), true)

  // 页内模块：看过即隐藏
  assert.equal(hasNewFeature('about.qqGroup', true, '0.4.3'), true)
  markNewFeatureSeen('about.qqGroup', '0.4.3')
  assert.equal(hasNewFeature('about.qqGroup', true, '0.4.3'), false)

  // 不同版本已看记录隔离：0.4.4 不被 0.4.3 的记录影响
  assert.equal(isNewSeen('feature', 'about.qqGroup', '0.4.4'), false)
  assert.equal(isNewSeen('nav', '/library', '0.4.4'), false)
})

test('settings store：showNewBadges 正确水合、持久化并在失败时回滚', async () => {
  const storage = new Map<string, string>()
  Object.defineProperty(globalThis, 'localStorage', {
    configurable: true,
    value: {
      getItem: (k: string) => storage.get(k) ?? null,
      setItem: (k: string, v: string) => { storage.set(k, v) },
    },
  })
  const calls: Array<Record<string, unknown>> = []
  let shouldFail = false
  let serverVal = false
  ;(globalThis as Record<string, unknown>).__newBadgesSettingsApi = {
    get: async () => ({
      account: null,
      onboarding_done: true,
      auto_price: true,
      backup_auto: true,
      update_skipped: '',
      update_notify: true,
      update_auto: false,
      update_beta: false,
      direct_notice_seen: true,
      sidebar_expand_all: false,
      show_new_badges: serverVal,
    }),
    update: async (payload: Record<string, unknown>) => {
      calls.push(payload)
      if (shouldFail) throw new Error('network error')
      if (typeof payload.show_new_badges === 'boolean') serverVal = payload.show_new_badges
      return { show_new_badges: serverVal }
    },
  }
  const settingsSrc = stripTypeScriptTypes(readFileSync(new URL('../src/stores/settings.ts', import.meta.url), 'utf8'))
    .replace("from 'vue'", `from '${import.meta.resolve('vue')}'`)
    .replace("from 'pinia'", `from '${import.meta.resolve('pinia')}'`)
    .replace(/import .* from '@\/api\/client'/, 'const settingsApi = globalThis.__newBadgesSettingsApi; const invalidateGetCache = () => {}')
    .replace(/import .* from '@\/stores\/theme'/, 'const useThemeStore = () => ({ prepareHydration: () => () => {} })')
  const { useSettingsStore } = await import(`data:text/javascript,${encodeURIComponent(settingsSrc)}`)

  setActivePinia(createPinia())
  const store = useSettingsStore()
  assert.equal(store.showNewBadges, true)
  await store.load()
  assert.equal(store.showNewBadges, false)
  assert.equal(storage.get('hl_show_new_badges'), '0')

  assert.equal(await store.setShowNewBadges(true), true)
  assert.equal(store.showNewBadges, true)
  assert.equal(storage.get('hl_show_new_badges'), '1')
  assert.deepEqual(calls.at(-1), { show_new_badges: true })

  shouldFail = true
  assert.equal(await store.setShowNewBadges(false), false)
  assert.equal(store.showNewBadges, true)
  assert.equal(storage.get('hl_show_new_badges'), '1')
})
