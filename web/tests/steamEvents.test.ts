import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { registerHooks } from 'node:module'
import { test } from 'node:test'
import { createPinia } from 'pinia'
import { parse } from 'vue/compiler-sfc'
import ts from 'typescript'

import type { SteamEventItem } from '../src/api/client.ts'
import { beginTask, endTask } from '../src/components/ui/island.ts'
import { activityManager } from '../src/components/ui/activity/activityManager.ts'
import * as calendar from '../src/lib/steamEvents.ts'

const start = Date.parse('2026-12-19T02:00:00+08:00')
const end = Date.parse('2026-12-26T02:00:00+08:00')
const sale: SteamEventItem = {
  key: 'winter', category: 'seasonal_sale', nameEn: 'Winter', nameZh: null,
  start: '2026-12-18', end: '2026-12-25', startTs: start / 1000, endTs: end / 1000,
  preciseStartTs: null, preciseEndTs: null, storeUrl: null,
}
const next = { ...sale, key: 'fest', startTs: sale.endTs + 60, endTs: sale.endTs + 3600 }

test('日历同步去重，重读结果替换首页共享的数据，旧请求不能回写', async t => {
  const alias = registerHooks({
    resolve: (id, ctx, resolve) => resolve(id === '@/api/client' ? new URL('../src/api/client.ts', import.meta.url).href : id, ctx),
  })
  t.after(() => alias.deregister())
  const { useSteamEventsStore } = await import('../src/stores/steamEvents.ts')
  const store = useSteamEventsStore(createPinia())
  const calls: string[] = []
  const old = Promise.withResolvers<Response>()
  const results = [
    old.promise,
    Response.json({ count: 1, backfilled: 3, fetchedAt: 'now' }),
    Response.json({ events: [next], fetchedAt: 'now', stale: false }),
    Response.json({ count: 1, backfilled: 0, fetchedAt: 'later' }),
    new Response(null, { status: 503 }),
    Response.json({ detail: 'offline' }, { status: 502 }),
  ]
  t.mock.method(globalThis, 'fetch', (url: string, opts: RequestInit) => {
    calls.push(`${opts.method} ${url}`)
    return results.shift()
  })
  const stale = store.load()
  const first = store.sync()
  assert.equal(store.syncing, true)
  await store.sync()
  assert.equal((await first)?.loaded, true)
  old.resolve(Response.json({ events: [sale], stale: true }))
  await stale
  assert.deepEqual(calls, ['GET /api/v1/steam-events', 'POST /api/v1/steam-events/sync', 'GET /api/v1/steam-events'])
  assert.equal((await store.sync())?.loaded, false)
  await assert.rejects(store.sync(), /offline/)
  assert.equal(store.syncing, false)
  assert.equal(store.payload?.events[0]?.key, 'fest')
  assert.equal(store.state, 'ok')
})

test('日历页同步时提供进度和返回入口，区分同步失败与重新读取失败', async () => {
  const view = readFileSync(new URL('../src/views/events/Index.vue', import.meta.url), 'utf8')
  const ast = ts.createSourceFile('events.ts', parse(view).descriptor.scriptSetup!.content, ts.ScriptTarget.Latest, true)
  const action = ast.statements.find(s => ts.isFunctionDeclaration(s) && s.name?.text === 'syncCalendar')
  assert.ok(action)
  const js = ts.transpileModule(action.getText(ast), { compilerOptions: { target: ts.ScriptTarget.ESNext } }).outputText
  const notices: string[] = []
  const record = (key: string, options?: { detail?: string }) => notices.push(key, options?.detail ?? '')
  const results = [{ loaded: true, count: 1, backfilled: 4 }, { loaded: false, count: 1, backfilled: 0 }]
  const store = { syncing: false, sync: async () => {
    const result = results.shift()
    if (!result) throw new Error('offline')
    return result
  } }
  const bindings = { store, beginTask, endTask, t: (key: string) => key, errorText: String,
    message: { success: record, warning: record, error: record } }
  const sync = new Function(...Object.keys(bindings), js + '\nreturn syncCalendar')(...Object.values(bindings))
  const request = sync()
  assert.equal(activityManager.activities[0]?.to, '/events')
  await request
  await sync()
  await sync()
  assert.deepEqual(notices, ['steamEvents.synced', 'steamEvents.backfilled',
    'steamEvents.reloadFailed', '', 'steamEvents.syncFailed', 'Error: offline'])
  assert.equal(activityManager.count, 0)
})

test('午夜不跳过凌晨两点开场的活动，开场和截止在同一份日程上切换', () => {
  const at = (ms: number) => calendar.eventCalendar([sale, next], ms)
  const evening = at(Date.parse('2026-12-18T22:00:00+08:00'))
  assert.equal(evening.hero?.event, sale)
  assert.equal(evening.hero?.ending, false)
  assert.equal(evening.hero?.labelKey, 'steamEvents.countdown.label')
  assert.equal(evening.hero?.hours, '04')
  assert.deepEqual(evening.upcoming, [next])
  assert.equal(at(start - 1).hero?.seconds, '01')
  assert.deepEqual(at(start - 1).live, [])
  const open = at(start)
  assert.equal(open.hero?.event, sale)
  assert.equal(open.hero?.ending, true)
  assert.equal(open.hero?.days, 7)
  assert.equal(open.hero?.labelKey, 'steamEvents.countdown.endLabel')
  assert.deepEqual(open.upcoming, [next])
  assert.equal(at(end - 1).live[0].event, sale)
  assert.equal(at(end - 1).hero?.seconds, '01')
  const closed = at(end)
  assert.equal(closed.hero?.event, next)
  assert.equal(closed.hero?.labelKey, 'steamEvents.countdown.label')
  assert.equal(closed.hero?.minutes, '01')
  assert.deepEqual(closed.live, [])
  assert.deepEqual(closed.recentEnded, [sale])
})

test('列表和大字使用同一份剩余时长，不按跨过的零点数多报一天', () => {
  const current = calendar.eventCalendar([sale], Date.parse('2026-12-20T13:20:00+08:00'))
  assert.equal(current.live[0], current.hero)
  assert.equal(current.live[0].days, 5)
  assert.equal(current.live[0].hours, '12')
})

test('没有后续活动时仍倒数截止，多场同时进行时优先最近截止的一场', () => {
  const short = { ...sale, key: 'short', startTs: sale.startTs + 1, endTs: sale.endTs - 1 }
  const events = [sale, short]
  const open = calendar.eventCalendar(events, start + 1000)
  assert.equal(open.hero?.event, short)
  assert.equal(open.hero?.labelKey, 'steamEvents.countdown.endLabel')
  assert.deepEqual(open.upcoming, [])
  assert.equal(calendar.eventCalendar(events, end - 1000).hero?.event, sale)
  assert.equal(calendar.eventCalendar(events, end).hero, null)
  assert.equal(calendar.eventCalendar([], start).hero, null)
})

test('实际时刻决定日期，今天和明天沿用日历显示时区', () => {
  const event = { ...sale, startTs: Date.parse('2026-12-18T09:30:00Z') / 1000 }
  assert.deepEqual(calendar.displayRangeIso(event, 'zh-CN'), { start: '2026-12-18', end: '2026-12-26' })
  assert.deepEqual(calendar.displayRangeIso(sale, 'en', true), { start: '2026-12-18 10:00', end: '2026-12-25 10:00' })
  assert.equal(calendar.eventDaysUntil(sale.startTs, start - 3600_000, 'zh-CN'), 0)
  assert.equal(calendar.eventDaysUntil(sale.startTs, start - 4 * 3600_000, 'zh-CN'), 1)
  assert.equal(calendar.eventDaysUntil(sale.startTs, start - 4 * 3600_000, 'en'), 0)
})
