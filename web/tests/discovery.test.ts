import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { ref, shallowRef } from 'vue'
import { parse } from 'vue/compiler-sfc'
import ts from 'typescript'

import { gamesApi } from '../src/api/client.ts'
import { discoveryFilters } from '../src/lib/discovery.ts'

test('榜单和降价筛选只传本页参数', () => {
  const filters = { board: 'popularnew', region: 'US', onlyDiscounted: '1', flag: 'new', sort: 'discount' }
  assert.deepEqual(discoveryFilters('/library/boards', filters), {
    board: 'popularnew', region: 'us', filterMode: '', onlyDiscounted: true,
  })
  assert.deepEqual(discoveryFilters('/price-events', filters), { flag: 'deals_new', sort: 'discount' })
  assert.deepEqual(discoveryFilters('/price-events', {}), { flag: 'deals', sort: 'updated' })
  assert.equal(discoveryFilters('/library/boards', { board: 'invalid' }).board, 'specials')
})

function page() {
  const view = readFileSync(new URL('../src/views/library/Discover.vue', import.meta.url), 'utf8')
  const script = parse(view).descriptor.scriptSetup!.content
  const source = script.slice(script.indexOf('const games ='), script.indexOf('function goBack'))
  const js = ts.transpileModule(source, { compilerOptions: { target: ts.ScriptTarget.ESNext } }).outputText
  const events: string[] = []
  const message = {
    loading() { events.push('busy'); return () => events.push('closed') },
    success(key: string) { events.push(key) },
    error(key: string) { events.push(key) },
  }
  return new Function('gamesApi', 'ref', 'shallowRef', 'filters', 'events', 'message', 't', 'fmt',
    js + '\nreturn { load, retry, games, failed, events }')(gamesApi, ref, shallowRef, ref({ board: 'topsellers' }),
    events, message, (key: string) => key, { group: String })
}

test('慢筛选显示进度、成功或失败，切换时立即撤去旧提示', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] })
  const old = Promise.withResolvers<Response>()
  const responses = [old.promise, new Response(null, { status: 502 }), Response.json({ items: [], total: 0 })]
  t.mock.method(globalThis, 'fetch', () => responses.shift())
  const view = page()
  const first = view.load()
  t.mock.timers.tick(500)
  assert.deepEqual(view.events, ['busy'])
  const next = view.load()
  assert.deepEqual(view.events, ['busy', 'closed'])
  t.mock.timers.tick(500)
  await next
  old.resolve(Response.json({ items: [], total: 0 }))
  await first
  assert.deepEqual(view.events, ['busy', 'closed', 'busy', 'library.discover.failed', 'closed'])
  const retry = view.retry()
  t.mock.timers.tick(500)
  await retry
  assert.deepEqual(view.events.slice(5), ['busy', 'library.stats', 'closed'])
})

test('刷新与追加失败分别重试原页，不丢列表、不错用下一页游标', async t => {
  const first = (appid: number) => Response.json({ items: [{ appid }], total: 2, nextCursor: 'next' })
  const responses = [first(1), new Response(null, { status: 502 }), first(2),
    new Response(null, { status: 502 }), Response.json({ items: [{ appid: 3 }], total: 2, nextCursor: null })]
  const mock = t.mock.method(globalThis, 'fetch', () => responses.shift())
  const view = page()
  await view.load()
  await view.load()
  assert.equal(view.failed.value, 'refresh')
  assert.deepEqual(view.games.value, [{ appid: 1 }])
  await view.retry()
  assert.deepEqual(view.games.value, [{ appid: 2 }])
  await view.load(true)
  assert.equal(view.failed.value, 'more')
  await view.retry()
  assert.deepEqual(view.games.value, [{ appid: 2 }, { appid: 3 }])
  assert.deepEqual(mock.mock.calls.map(c => c.arguments[0].includes('after=next')), [false, false, false, true, true])
  assert.ok(mock.mock.calls.every(c => c.arguments[1]?.body === undefined))
})

test('已切换榜单时忽略先前请求的晚到响应', async t => {
  const old = Promise.withResolvers<Response>()
  let first = true
  t.mock.method(globalThis, 'fetch', () => {
    if (!first) return Response.json({ items: [{ appid: 2 }], total: 1, nextCursor: null })
    first = false
    return old.promise
  })
  const view = page()
  const pending = view.load()
  await view.load()
  old.resolve(Response.json({ items: [{ appid: 1 }], total: 1, nextCursor: null }))
  await pending
  assert.deepEqual(view.games.value, [{ appid: 2 }])
})
