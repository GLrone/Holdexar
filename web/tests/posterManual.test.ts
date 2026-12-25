import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { parse } from '@vue/compiler-sfc'
import ts from 'typescript'
import { computed, effectScope, nextTick, reactive, ref, shallowRef, watch } from 'vue'
import type { GameListItem } from '../src/api/client.ts'
import * as filters from '../src/lib/posterFilters.ts'
import * as renderer from '../src/lib/posterRenderer.ts'

test('纯手动从空榜开始，迟到的自动选品、切区和清空操作不会串榜', async t => {
  const source = readFileSync(new URL('../src/components/business/PosterWorkbench.vue', import.meta.url), 'utf8')
  const script = parse(source).descriptor.scriptSetup!.content
  const ast = ts.createSourceFile('poster.ts', script, ts.ScriptTarget.Latest, true)
  const body = ast.statements.filter(s => !ts.isImportDeclaration(s)).map(s => s.getText(ast)).join('\n')
  const js = ts.transpileModule(body, { compilerOptions: { target: ts.ScriptTarget.ESNext } }).outputText
  const scope = effectScope()
  t.after(() => scope.stop())
  const game = (appid: number) => ({
    appid, name: String(appid), basePriceFen: 5000, priceMatrix: { UA: ['100', 1500, 100, 0] },
  } as GameListItem)
  let load: (() => Promise<void>) | undefined
  function startLoad() {
    assert.ok(load)
    return load()
  }
  let finish!: (data: unknown) => void
  const storage = new Map<string, string>()
  const replacedGroups: Array<{ id: string; appids: number[] }> = []
  let intervalMs = 0
  let intervalFn: (() => void) | undefined
  const bindings = {
    ...filters, ...renderer, computed, ref, reactive, shallowRef, watch,
    useGameMatches: () => ref(new Set<number>()),
    onMounted: (fn: () => void) => fn(),
    onBeforeUnmount: () => {},
    ApiError: class extends Error { status = 0 },
    useLocaleStore: () => ({ locale: 'zh-CN' }),
    useRoute: () => ({ query: {} }),
    useRouter: () => ({ replace: () => Promise.resolve() }),
    useRegionsStore: () => ({ metas: [], regionName: String }), regionSelectOptions: () => [],
    useI18n: () => ({ t: String }),
    localStorage: {
      getItem: (k: string) => storage.get(k) ?? '',
      setItem: (k: string, v: string) => { storage.set(k, v) },
    },
    message: { success: () => {}, info: () => {}, error: () => {} },
    gamesApi: { list: () => new Promise(resolve => { finish = resolve }), tags: () => Promise.resolve({ items: [] }) },
    ratesApi: { list: () => Promise.resolve({ rates: [] }) },
    watchPoolApi: {
      group: () => Promise.resolve({ id: '1', name: '', kind: 'custom', games: [] }),
      replaceGroupItems: (id: string, appids: number[]) => {
        replacedGroups.push({ id, appids })
        return Promise.resolve({ ok: true })
      },
    },
    posterListsApi: {
      items: () => Promise.resolve({ items: [] }),
      list: () => Promise.resolve({ lists: [] }),
      save: () => Promise.resolve(),
    },
    window: {
      setTimeout: (fn: typeof load) => { load = fn },
      clearTimeout: () => { load = undefined },
      setInterval: (fn: () => void, ms: number) => { intervalFn = fn; intervalMs = ms; return 1 },
      clearInterval: () => {},
      addEventListener: () => {},
      removeEventListener: () => {},
    },
  }
  const setup = new Function(...Object.keys(bindings), js +
    '\nreturn { mode, queue, region, customTitle, loadingQueue, addGames, resetQueue, removeRow, draft, openList, openGroup, linkedGroup, shareDefaultName, savedName, manualDirty, forgetList, autoSavedAt, runAutoSave }')
  const editor = scope.run(() => setup(...Object.values(bindings)))
  const pending = startLoad()
  editor.mode.value = 'manual'
  await nextTick()
  assert.equal(editor.loadingQueue.value, false)
  assert.equal(editor.queue.value.length, 0)
  editor.customTitle.value = 'Series'
  editor.addGames(renderer.buildManualPosterRows([game(42)], 'ua', String), 0)
  finish({ items: [game(1)] })
  await pending
  assert.equal(editor.queue.value[0].appid, 42)
  editor.region.value = 'kz'
  await nextTick()
  assert.equal(load, undefined)
  assert.equal(editor.queue.value.length, 0)
  editor.region.value = 'ua'
  await nextTick()
  assert.equal(editor.queue.value[0].appid, 42)
  assert.equal(load, undefined)
  editor.mode.value = 'auto'
  await nextTick()
  const resumed = startLoad()
  finish({ items: [game(1), game(2)] })
  await resumed
  assert.equal(editor.customTitle.value, '')
  editor.removeRow(0)
  editor.mode.value = 'manual'
  await nextTick()
  assert.equal(editor.customTitle.value, 'Series')
  assert.equal(editor.queue.value.length, 1)
  editor.resetQueue()
  assert.equal(editor.queue.value.length, 0)
  editor.mode.value = 'auto'
  await nextTick()
  assert.equal(load, undefined)
  assert.equal(editor.queue.value.length, 1)
  assert.equal(editor.queue.value[0].appid, 2)
  const list = { appids: [4, 7, 3], title: 'Series', perPage: 2, layout: 'compact', theme: 'dark', region: 'ua', highlightRegion: 'kz' }
  editor.openList('Resident Evil', { ...list, items: [game(3), game(4)] })
  await nextTick()
  assert.equal(editor.mode.value, 'manual')
  assert.equal(editor.savedName.value, 'Resident Evil')
  assert.deepEqual(editor.draft.value, list)
  assert.equal(editor.manualDirty.value, false)
  editor.addGames(renderer.buildManualPosterRows([game(9)], 'ua', String), 0)
  await nextTick()
  assert.deepEqual(editor.draft.value.appids, [9, 4, 7, 3])
  assert.equal(editor.manualDirty.value, true)
  editor.removeRow(0)
  await nextTick()
  assert.deepEqual(editor.draft.value, list)
  assert.equal(editor.manualDirty.value, false)
  editor.mode.value = 'auto'
  await nextTick()
  assert.deepEqual(editor.draft.value.appids, [2])
  editor.forgetList('Resident Evil')
  assert.equal(editor.manualDirty.value, true)
  editor.mode.value = 'manual'
  await nextTick()
  assert.equal(editor.savedName.value, '')
  assert.deepEqual(editor.draft.value, list)
  assert.equal(editor.manualDirty.value, true)
  // 载入关注分组进入手动模式，隐藏未命中价格的游戏仍保留在 draft.appids 与默认分享名称中。
  editor.openGroup({ id: '12', name: '冬促自选组', kind: 'custom' }, [4, 99, 3], [game(3), game(4)])
  await nextTick()
  assert.equal(editor.mode.value, 'manual')
  assert.equal(editor.linkedGroup.value?.id, '12')
  assert.equal(editor.shareDefaultName.value, '冬促自选组')
  assert.deepEqual(editor.draft.value.appids, [4, 99, 3])
  assert.equal(editor.manualDirty.value, false)
  // 自动保存按 10 秒周期注册；改动关联自建分组后，触发自动保存同步写入本地草稿与关注分组
  assert.equal(intervalMs, 10_000)
  assert.equal(typeof intervalFn, 'function')
  editor.addGames(renderer.buildManualPosterRows([game(55)], 'ua', String), 0)
  await nextTick()
  assert.equal(editor.manualDirty.value, true)
  await editor.runAutoSave(true)
  assert.ok(storage.get('holdexar.share.poster.autosave.v1'))
  assert.ok(editor.autoSavedAt.value.length > 0)
  assert.deepEqual(replacedGroups, [{ id: '12', appids: [55, 4, 99, 3] }])
  assert.equal(editor.manualDirty.value, false)
})
