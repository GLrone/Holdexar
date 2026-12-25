import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import { setImmediate as flush } from 'node:timers/promises'
import { compileScript, parse } from '@vue/compiler-sfc'
import ts from 'typescript'
import * as vue from 'vue'
import { watchPoolApi } from '../src/api/client.ts'
import { GAME_SORT_OPTIONS } from '../src/api/regions.ts'
import { wishesApi } from '../src/api/wishes.ts'
import * as island from '../src/components/ui/island.ts'
import { activityManager } from '../src/components/ui/activity/activityManager.ts'
import * as wishes from '../src/lib/wishes.ts'

const notices: string[] = []
const notify = (text: string) => notices.push(text)
const controls = {
  HlButton: 'button', HlProgress: 'progress', HlSelect: 'select', HlInput: 'input', HlSwitch: 'switch',
  HlNewBadge: 'span', HlPagination: 'pagination', HlEmpty: 'empty', message: { success: notify, error: notify, warning: notify },
  HlDialog: (props: { modelValue: boolean }, { slots }: vue.SetupContext) => props.modelValue ? vue.h('dialog', slots.footer!()) : null,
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
  '@/stores/crawlStatus': { useCrawlStatusStore: () => ({}) }, '@/stores/ownedLib': { useOwnedLibStore: () => ({}) },
  '@/stores/localPlugins': { useLocalPluginsStore: () => ({ hasWishlistPlugin: true, ensureLoaded: () => Promise.resolve() }) },
  '@/composables/useGameMatches': { useGameMatches: () => vue.ref(new Set()) },
}
function component(name: string) {
  const file = new URL(`../src/views/gamelib/tabs/${name}.vue`, import.meta.url)
  const { content } = compileScript(parse(readFileSync(file, 'utf8')).descriptor, { id: name, inlineTemplate: true })
  const code = ts.transpileModule(content, {
    compilerOptions: { target: ts.ScriptTarget.ESNext, module: ts.ModuleKind.CommonJS, esModuleInterop: false },
  }).outputText
  const result = {} as { default: vue.Component }
  new Function('require', 'exports', 'window', code)((key: string) => imports[key], result, globalThis)
  return result
}
imports['./GlWishCompare.vue'] = component('GlWishCompare')
const page = component('GlWishlist').default
type Node = Record<string, unknown> & { tag: string; text?: string; parent?: Node }
function mount() {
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
  const app = renderer.createApp(page).component('router-link', () => null)
  app.mount(root)
  const visible = (el: Node): boolean => el === root || !!el.parent && visible(el.parent)
  const find = (tag: string, text?: string) => nodes.filter(el => visible(el) && el.tag === tag && (!text || el.text === text))
  const click = (label: string) => {
    const button = find('text', 'wishes.' + label).at(-1)?.parent
    assert.ok(button && !button.disabled, label)
    return (button.onClick as () => unknown)()
  }
  const select = (from: string, to: string) => {
    const picker = find('select').find(el => el.modelValue === from)
    assert.ok(picker && !picker.disabled)
    const update = picker['onUpdate:modelValue'] as (id: string) => void
    update(to)
  }
  return { find, click, select, close: () => app.unmount() }
}

test('one confirmation survives navigation and retry without importing another account or fetching follows again', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] })
  const appids = Array.from({ length: 103 }, (_, i) => i + 1)
  const source = 'ext:123'
  const path = '/api/v1/accounts/a/wishlist/import'
  const resume = path + '/resume?jobId=first%2F%2B%3F'
  const stop = path + '/cancel?jobId=first%2F%2B%3F'
  const writes: string[] = []
  let jobId = 'first/+?'
  let status = ''
  let done = 0
  let follows = 0
  let accountReads = 0
  t.mock.method(globalThis, 'fetch', (url: string, opts: RequestInit) => {
    if (url === '/api/v1/accounts') {
      accountReads++
      return Response.json(['a', 'b', source].map(steamid => ({
        steamid, platform: steamid === source ? 'community' : 'steam', kinds: { wishlist: true },
      })))
    }
    if (url.endsWith('/following')) {
      follows++
      return Response.json({ appids })
    }
    if (url.includes('/wishlist-ranking?')) return Response.json({ items: [] })
    if (url.endsWith('/wishlist')) return Response.json({ steamid: url.split('/')[4], syncedAt: '2026-01-01', items: [] })
    if (url.endsWith('/b/wishlist/import') && opts.method === 'GET') return Response.json(null)
    assert.ok(url.startsWith(path), url)
    if (opts.method === 'POST') {
      writes.push(url)
      const target = new URL(url, 'http://localhost')
      if (url !== path && target.searchParams.get('jobId') !== jobId) {
        return Response.json({ detail: 'stale job' }, { status: 400 })
      }
      status = target.pathname.endsWith('cancel') ? 'cancelled' : 'running'
      if (url === path) {
        assert.deepEqual(JSON.parse(String(opts.body)), { source, appids })
        throw new Error('response lost')
      }
    }
    return Response.json(status ? { jobId, status, source, total: appids.length, batchSize: 50,
      added: appids.slice(0, done), skipped: [], pending: appids.slice(done), saved: true, verified: true } : null)
  })
  let view = mount()
  t.after(() => view.close())
  await flush()
  view.click('compare')
  await flush()
  view.select('', source)
  await flush()
  view.click('add')
  await flush()
  assert.equal(view.find('dialog').length, 1)
  await view.click('add')
  await flush()
  assert.equal(view.find('dialog').length, 0)
  assert.deepEqual(writes, [path])
  assert.equal(notices.pop(), 'Error: response lost')
  t.mock.timers.tick(1000)
  await flush()
  assert.equal(view.find('progress')[0]?.value, 0)
  view.close()
  assert.equal(activityManager.count, 0)
  status = 'waiting'
  done = 50
  view = mount()
  await flush()
  assert.equal(view.find('progress')[0]?.value, 48)
  assert.equal(activityManager.activities[0]?.progress, 48)
  assert.equal(accountReads, 2)
  view.select('a', 'b')
  await flush()
  assert.equal(view.find('text', 'wishes.retryNow').length, 0)
  view.click('viewTarget')
  await flush()
  await view.click('retryNow')
  status = 'paused'
  t.mock.timers.tick(2000)
  await flush()
  assert.equal(activityManager.count, 0)
  await view.click('resume')
  await view.click('stop')
  await view.click('resume')
  jobId = 'second'
  status = 'waiting'
  done = 0
  await view.click('stop')
  assert.match(notices.pop() ?? '', /stale job/)
  t.mock.timers.tick(1000)
  await flush()
  assert.equal(view.find('progress')[0]?.value, 0)
  assert.deepEqual(writes, [path, resume, resume, stop, resume, stop])
  await view.click('retryNow')
  status = 'completed'
  done = 103
  t.mock.timers.tick(2000)
  await flush()
  assert.equal(view.find('progress')[0]?.value, 100)
  assert.equal(activityManager.count, 0)
  assert.deepEqual(writes, [path, resume, resume, stop, resume, stop, path + '/resume?jobId=second'])
  assert.equal(follows, 1)
  assert.deepEqual(notices, ['…a · wishes.result'])
})
