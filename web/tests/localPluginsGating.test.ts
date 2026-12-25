import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import { setImmediate as flush } from 'node:timers/promises'
import { compileScript, parse } from '@vue/compiler-sfc'
import { createPinia, setActivePinia } from 'pinia'
import * as pinia from 'pinia'
import ts from 'typescript'
import * as vue from 'vue'
import { watchPoolApi } from '../src/api/client.ts'
import { GAME_SORT_OPTIONS } from '../src/api/regions.ts'
import { wishesApi } from '../src/api/wishes.ts'
import * as island from '../src/components/ui/island.ts'
import * as wishes from '../src/lib/wishes.ts'
import type { LocalPlugin, LocalPluginsResponse } from '../src/api/plugins.ts'

function loadLocalPluginsStore(listPlugins: () => Promise<LocalPluginsResponse>, win?: unknown) {
  const src = readFileSync(new URL('../src/stores/localPlugins.ts', import.meta.url), 'utf8')
  const code = ts.transpileModule(src, {
    compilerOptions: { target: ts.ScriptTarget.ESNext, module: ts.ModuleKind.CommonJS, esModuleInterop: false },
  }).outputText
  const mod = {} as {
    LOCAL_PLUGINS_CHANGED_EVENT: string
    isPluginActiveForCapability: (p: LocalPlugin, cap: string) => boolean
    useLocalPluginsStore: () => {
      plugins: LocalPlugin[]
      loaded: boolean
      loading: boolean
      wishlistPlugins: LocalPlugin[]
      hasWishlistPlugin: boolean
      hasHistoryPlugin: boolean
      ensureLoaded: () => Promise<void>
      refresh: () => Promise<void>
    }
  }
  const deps: Record<string, unknown> = { vue, pinia, '@/api/plugins': { listPlugins } }
  new Function('require', 'exports', 'window', code)((key: string) => deps[key], mod, win)
  return mod
}

function makePlugin(overrides: Partial<LocalPlugin> = {}): LocalPlugin {
  return {
    id: 'community-sample',
    name: 'Community Wishlist',
    version: '1.0.0',
    description: 'wishlist plugin',
    capabilities: ['wishlist'],
    enabled: true,
    source: 'manifest',
    executable_exists: true,
    ...overrides,
  }
}

test('isPluginActiveForCapability requires enabled, executable_exists, and matching capability', () => {
  const { isPluginActiveForCapability } = loadLocalPluginsStore(async () => ({ plugin_dir: '', plugins: [] }))
  assert.equal(isPluginActiveForCapability(makePlugin(), 'wishlist'), true)
  assert.equal(isPluginActiveForCapability(makePlugin(), 'history'), false)
  assert.equal(isPluginActiveForCapability(makePlugin({ enabled: false }), 'wishlist'), false)
  assert.equal(isPluginActiveForCapability(makePlugin({ executable_exists: false }), 'wishlist'), false)
  assert.equal(isPluginActiveForCapability(makePlugin({ capabilities: ['history'] }), 'wishlist'), false)
  assert.equal(isPluginActiveForCapability(makePlugin({ capabilities: ['history'] }), 'history'), true)
})

test('useLocalPluginsStore computes capabilities and refreshes on local-plugins-changed event', async () => {
  setActivePinia(createPinia())
  const listeners = new Map<string, Set<() => void>>()
  const fakeWindow = {
    addEventListener(type: string, fn: () => void) {
      if (!listeners.has(type)) listeners.set(type, new Set())
      listeners.get(type)!.add(fn)
    },
    removeEventListener(type: string, fn: () => void) {
      listeners.get(type)?.delete(fn)
    },
    dispatchEvent(ev: { type: string }) {
      for (const fn of listeners.get(ev.type) ?? []) fn()
      return true
    },
  }

  let currentPlugins: LocalPlugin[] = [
    makePlugin({ enabled: false }),
    makePlugin({ id: 'hist', name: 'History', capabilities: ['history'], enabled: true, executable_exists: true }),
  ]
  let fetchCount = 0
  const { LOCAL_PLUGINS_CHANGED_EVENT, useLocalPluginsStore } = loadLocalPluginsStore(async () => {
    fetchCount++
    return { plugin_dir: '/plugins', plugins: currentPlugins }
  }, fakeWindow)

  const store = useLocalPluginsStore()
  assert.equal(store.hasWishlistPlugin, false)
  assert.equal(store.hasHistoryPlugin, false)

  await store.ensureLoaded()
  assert.equal(fetchCount, 1)
  assert.equal(store.hasWishlistPlugin, false)
  assert.equal(store.wishlistPlugins.length, 0)
  assert.equal(store.hasHistoryPlugin, true)

  // ensureLoaded is a no-op once loaded
  await store.ensureLoaded()
  assert.equal(fetchCount, 1)

  // Enabling the wishlist plugin and dispatching the global event refreshes live
  currentPlugins = [
    makePlugin({ enabled: true, executable_exists: true }),
  ]
  fakeWindow.dispatchEvent({ type: LOCAL_PLUGINS_CHANGED_EVENT })
  await flush()

  assert.equal(fetchCount, 2)
  assert.equal(store.hasWishlistPlugin, true)
  assert.equal(store.wishlistPlugins.length, 1)
  assert.equal(store.wishlistPlugins[0].name, 'Community Wishlist')
  assert.equal(store.hasHistoryPlugin, false)
})

test('GlWishlist hides community compare entry when hasWishlistPlugin is false and shows it when true', async t => {
  const hasWishlistPlugin = vue.ref(false)
  const localPluginsMock = vue.reactive({
    hasWishlistPlugin,
    ensureLoaded: () => Promise.resolve(),
  })
  const controls = {
    HlButton: 'button', HlProgress: 'progress', HlSelect: 'select', HlInput: 'input', HlSwitch: 'switch',
    HlNewBadge: 'span', HlPagination: 'pagination', HlEmpty: 'empty',
    message: { success: () => {}, error: () => {}, warning: () => {}, info: () => {} },
    HlDialog: () => null,
  }
  const imports: Record<string, unknown> = {
    vue, '@/api/client': { watchPoolApi }, '@/api/regions': { GAME_SORT_OPTIONS }, '@/api/wishes': { wishesApi },
    '@/components/ui': controls, '@/components/ui/island': island, '@/components/business/GameIdentity.vue': { default: 'span' },
    '@/locales': { useI18n: () => ({ t: String, locale: 'en' }), useLocaleFormat: () => ({}) },
    '@/lib/wishes': wishes, '@/lib/errorText': { errorText: String },
    '@/lib/newFeatures': { hasNewFeature: () => false, newFeatureHintKey: () => '', useNewFeatureSeen: () => ({ show: vue.ref(false), dismiss: () => {} }) },
    '@/stores/settings': { useSettingsStore: () => ({ showNewBadges: true, appVersion: '0.4.3' }) },
    '@/stores/account': { useAccountStore: () => ({ loaded: true, accounts: [{ steam_id: 'a' }] }) },
    '@/stores/gamesFilter': { useFilterStore: () => ({ sortBy: 'default' }) },
    '@/stores/crawlStatus': { useCrawlStatusStore: () => ({}) },
    '@/stores/ownedLib': { useOwnedLibStore: () => ({}) },
    '@/stores/localPlugins': { useLocalPluginsStore: () => localPluginsMock },
    '@/composables/useGameMatches': { useGameMatches: () => vue.ref(new Set()) },
    './GlWishCompare.vue': { default: { props: ['comparing'], render: () => null } },
  }
  const file = new URL('../src/views/gamelib/tabs/GlWishlist.vue', import.meta.url)
  const { content } = compileScript(parse(readFileSync(file, 'utf8')).descriptor, { id: 'GlWishlistGate', inlineTemplate: true })
  const code = ts.transpileModule(content, {
    compilerOptions: { target: ts.ScriptTarget.ESNext, module: ts.ModuleKind.CommonJS, esModuleInterop: false },
  }).outputText
  const mod = {} as { default: vue.Component }
  new Function('require', 'exports', 'window', code)((key: string) => imports[key], mod, globalThis)

  t.mock.method(globalThis, 'fetch', (url: string) => {
    if (url === '/api/v1/accounts') {
      return Response.json([{ steamid: 'a', platform: 'steam', kinds: { wishlist: true } }])
    }
    if (url.includes('/wishlist-ranking?')) return Response.json({ items: [] })
    if (url.endsWith('/wishlist')) return Response.json({ steamid: 'a', syncedAt: '2026-01-01', items: [] })
    return Response.json(null)
  })

  type Node = Record<string, unknown> & { tag: string; text?: string; parent?: Node }
  const root: Node = { tag: 'root' }
  const nodes: Node[] = []
  const renderer = vue.createRenderer<Node, Node>({
    createElement: tag => ({ tag }), createText: text => ({ tag: 'text', text }), createComment: () => ({ tag: '' }),
    insert(el, parent, anchor) { el.parent = parent; nodes.splice(anchor ? nodes.indexOf(anchor) : nodes.length, 0, el) },
    remove(el) { el.parent = undefined; nodes.splice(nodes.indexOf(el), 1) },
    patchProp(el, key, _, value) { el[key] = value }, parentNode: el => el.parent ?? null,
    nextSibling: el => nodes.slice(nodes.indexOf(el) + 1).find(n => n.parent === el.parent) ?? null,
    setText(el, text) { el.text = text }, setElementText(el, text) { el.text = text },
  })
  const app = renderer.createApp(mod.default).component('router-link', () => null)
  app.mount(root)
  t.after(() => app.unmount())
  const visible = (el: Node): boolean => el === root || (!!el.parent && visible(el.parent))
  const findText = (text: string) => nodes.filter(el => visible(el) && el.tag === 'text' && el.text === text)

  await flush()
  // Default: no wishlist plugin -> compare button hidden
  assert.equal(findText('wishes.compare').length, 0)

  // Enable wishlist plugin -> compare button appears
  hasWishlistPlugin.value = true
  await vue.nextTick()
  assert.equal(findText('wishes.compare').length, 1)

  // Enter compare mode, then disable plugin -> exits cleanly and hides button
  const btn = findText('wishes.compare')[0].parent!
  ;(btn.onClick as () => void)()
  await vue.nextTick()
  assert.equal(findText('wishes.back').length, 1)

  hasWishlistPlugin.value = false
  await vue.nextTick()
  assert.equal(findText('wishes.back').length, 0)
  assert.equal(findText('wishes.compare').length, 0)
})

test('pool view gates community platform option and QR bind behind localPlugins.hasWishlistPlugin', () => {
  const poolVue = readFileSync(new URL('../src/views/pool/Index.vue', import.meta.url), 'utf8')
  assert.match(poolVue, /useLocalPluginsStore/)
  assert.match(poolVue, /if\s*\(localPlugins\.hasWishlistPlugin\)\s*\{[\s\S]*value:\s*'community'/)
  assert.match(poolVue, /v-if="platformOptions\.length > 1"/)
  assert.match(poolVue, /v-if="localPlugins\.hasWishlistPlugin && newPlatform === 'community'/)
  assert.match(poolVue, /localPlugins\.hasWishlistPlugin \? 'pool\.account\.desc' : 'pool\.account\.descSteamOnly'/)
  assert.match(poolVue, /localPlugins\.hasWishlistPlugin \? 'pool\.accounts\.empty' : 'pool\.accounts\.emptySteamOnly'/)
})
