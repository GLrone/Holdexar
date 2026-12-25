import assert from 'node:assert/strict'
import { test } from 'node:test'
import { readFileSync } from 'node:fs'
import { ref, computed } from 'vue'
import { parse } from 'vue/compiler-sfc'
import ts from 'typescript'
import { chunkIds } from '../src/lib/catalogBatches.ts'

function run(code: string, deps: Record<string, unknown>, expression: string) {
  const js = ts.transpileModule(code, { compilerOptions: { target: ts.ScriptTarget.ESNext } }).outputText
  return new Function(...Object.keys(deps), js + '\nreturn ' + expression)(...Object.values(deps))
}

test('市场比价按所选游戏去重分批，本地模式与主动刷新分别传递', async () => {
  const source = readFileSync(new URL('../src/api/market.ts', import.meta.url), 'utf8')
  const calls: Array<{ appids: number[], localOnly: boolean, refresh: boolean }> = []
  const request = async (method: string, url: string, data: typeof calls[number]) => {
    assert.equal(method, 'POST')
    assert.equal(url, '/games/market/quotes')
    calls.push(data)
    return { items: data.appids }
  }
  const api = run(source.slice(source.indexOf('const marketApi')), { request, chunkIds }, 'marketApi')
  const ids = Array.from({ length: 202 }, (_, i) => 10 + i)
  assert.deepEqual(await api.quotes([...ids, 10], false, true), ids)
  assert.deepEqual(calls.map(c => [c.appids.length, c.localOnly, c.refresh]), [[100, true, false], [100, true, false], [2, true, false]])
  assert.deepEqual(await api.quotes([]), [])
  await api.quotes([42], true)
  assert.deepEqual(calls[3], { appids: [42], localOnly: false, refresh: true })
})

test('在售、低于历史价与编号条件合并，售罄不以零价格排第一', () => {
  const source = parse(readFileSync(new URL('../src/views/bundles/SteamMarket.vue', import.meta.url), 'utf8')).descriptor.scriptSetup!.content
  const data = run(source.slice(source.indexOf('const current'), source.indexOf('function amount')), {
    ref, computed, locale: { locale: 'zh-CN' },
  }, '({current, search, stockOnly, underLow, sort, rows})')
  const items = [
    { appid: 10, title: 'First', stock: 0, price: null, lowest: 45 },
    { appid: 11, title: 'Same', stock: 5, price: 20, lowest: 20 },
    { appid: 12, title: 'Less', stock: 3, price: 10, lowest: 11 },
    { appid: 13, title: 'Missing', stock: 4, price: 8, lowest: null },
  ]
  data.current.value = { items }
  const ids = () => data.rows.value.map((row: typeof items[number]) => row.appid)
  data.sort.value = 'cheapest'
  assert.deepEqual(ids(), [13, 12, 11, 10])
  data.stockOnly.value = true
  data.sort.value = 'most'
  assert.deepEqual(ids(), [11, 13, 12])
  data.underLow.value = true
  assert.deepEqual(ids(), [12])
  data.search.value = '12'
  assert.deepEqual(ids(), [12])
  data.search.value = 'SAME'
  assert.deepEqual(ids(), [])
  data.underLow.value = false
  assert.deepEqual(ids(), [11])
  assert.deepEqual(items.map(item => item.appid), [10, 11, 12, 13])
})

test('show results for slow first loads and explicit refreshes, skip fast first loads', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] })
  const source = parse(readFileSync(new URL('../src/views/bundles/SteamMarket.vue', import.meta.url), 'utf8')).descriptor.scriptSetup!.content
  const events: string[] = []
  const message = {
    loading() { events.push('busy'); return () => events.push('closed') },
    success(k: string) { events.push(k) },
    warning(k: string) { events.push(k) },
    error(k: string) { events.push(k) },
  }
  let state = 'fresh'
  const marketApi = { async list() {
    if (state === 'failed') throw new Error()
    return { page: 1, items: [], stale: state === 'stale' }
  } }
  const current = ref()
  const load = run(source.slice(source.indexOf('async function load('), source.indexOf('function applyRange(')), {
    busy: ref(false), error: ref(), retry: ref(), current, message, ApiError: Error, marketApi, disposed: false,
    seq: 0, updatingKey: ref('market.loading'), board: ref('py_hot'), appliedMin: ref(''), appliedMax: ref(''),
    t: (key: string) => key,
  }, 'load')
  await load()
  t.mock.timers.tick(500)
  assert.deepEqual(events, [])
  current.value = undefined
  const pending = load()
  t.mock.timers.tick(500)
  assert.deepEqual(events, ['busy'])
  await pending
  assert.deepEqual(events.splice(0), ['busy', 'market.loaded', 'closed'])
  for (state of ['fresh', 'stale', 'failed']) await load(1, true)
  assert.deepEqual(events, ['busy', 'market.loaded', 'closed', 'busy', 'market.stale', 'closed', 'busy', 'market.failed', 'closed'])
})

test('选中游戏行情按实际更新数区分全部失败、部分更新和成功', async () => {
  const source = parse(readFileSync(new URL('../src/views/bundles/OfferValue.vue', import.meta.url), 'utf8')).descriptor.scriptSetup!.content
  const events: string[] = []
  const message = {
    loading() { events.push('busy'); return () => events.push('closed') },
    success(k: string) { events.push('success ' + k) },
    warning(k: string) { events.push('warning ' + k) },
    error(k: string) { events.push('error ' + k) },
  }
  const quoteError = ref()
  const listed = { appid: 1, status: 'listed' }
  const stale = { ...listed, stale: true }
  const empty = { appid: 2, status: 'empty' }
  const rows = [[stale, { appid: 2, status: 'unavailable' }], [stale, empty], [listed, empty]]
  const marketApi = { async quotes() {
    if (!rows.length) throw new Error()
    return rows.shift()
  } }
  const update = run(source.slice(source.indexOf('async function updateQuotes('), source.indexOf('async function fillPrices(')), {
    fetching: ref(false), value: ref({ ids: [1, 2] }), tierIndex: ref(0), tier: ref({}), quotes: ref({}),
    quoteError, message, marketApi, disposed: false, t: (key: string) => key,
  }, 'updateQuotes')
  for (const [result, alert] of [
    ['error market.quotesFailed', 'market.quotesFailed'], ['warning market.quotesLoaded', 'offers.quoteError'],
    ['success market.quotesLoaded', undefined], ['error market.quotesFailed', 'market.quotesFailed'],
  ]) {
    await update()
    assert.deepEqual(events.splice(0), ['busy', result, 'closed'])
    assert.equal(quoteError.value, alert)
  }
})
