import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { parse } from '@vue/compiler-sfc'
import { computed, effectScope, nextTick, ref, watch } from 'vue'
import ts from 'typescript'

test('Game Pass 三类清单按时刻分组，自动和手动刷新保留所选分类且旧响应不会覆盖新资料', async t => {
  const source = readFileSync(new URL('../src/components/business/LocalGameData.vue', import.meta.url), 'utf8')
  const setup = parse(source).descriptor.scriptSetup!.content.replace(/^import .*$/gm, '')
  const js = ts.transpileModule(setup, { compilerOptions: { target: ts.ScriptTarget.ESNext } }).outputText
  const clock = ref(0)
  const first = Promise.withResolvers<unknown>()
  const announcement = { leavesOn: '2030-01-01', sourceUrl: 'https://news.xbox.com/en-us/', mode: 'online' }
  const game = { name: '示例', nameEn: 'Example', appid: 42, headerImage: 'cover', ...announcement }
  const catalog = { ...game, sourceUrl: 'https://www.xbox.com/en-US/xbox-game-pass/games' }
  const arrival = { ...catalog, hasLocal: true, startsAt: '2030-01-02T16:00:00Z' }
  const later = { ...arrival, appid: 43, hasLocal: false, startsAt: '2030-01-03T18:30:00Z' }
  let reads = 0
  let refresh: Record<string, number | string> = { matched: 1, listed: 2, mode: 'online' }
  let updateState: string | undefined
  let empty = false
  const successes: string[] = []
  const bindings = {
    ref, computed, watch, useNow: () => clock, useI18n: () => ({ t: (k: string) => k }),
    useSettingsStore: () => ({ showNewBadges: true, appVersion: '0.4.3' }),
    hasNewFeature: () => false,
    newFeatureHintKey: () => '',
    useNewFeatureSeen: () => ({ show: ref(false), dismiss() {} }),
    beijingShort: (d: number) => new Intl.DateTimeFormat('sv-SE', { timeZone: 'Asia/Shanghai', dateStyle: 'short', timeStyle: 'short' }).format(new Date(d)),
    message: { progress: () => ({ close() {} }), success(m: string) { successes.push(m) } }, refreshPersonalGames() {},
    async request(method: string, path: string, _: unknown, opts: { noCache?: boolean }) {
      if (method === 'POST') {
        assert.equal(path, '/metadata/xgp/departures/refresh')
        return refresh
      }
      assert.equal(path, '/metadata/xgp/departures')
      assert.equal(opts.noCache, true)
      if (++reads === 1) return first.promise
      if (reads === 3) throw new Error('offline')
      if (reads === 4) return { items: null }
      if (empty) return { items: [], recent: [], upcoming: [], updateState }
      if (reads > 4) return {
        items: [game], updateState,
        recent: [arrival, later, { ...arrival, appid: 0, name: 'Other' }],
        upcoming: [{ ...arrival, startsAt: '' }, later, arrival, { ...later, startsAt: 'unknown' }],
      }
      return { items: [game, { ...announcement, appid: 0, name: 'Other' },
        { ...game, mode: 'local', appid: 43 }, { ...game, leavesOn: '2030-01-02', appid: 44 },
        { ...catalog, appid: 45, expiresAt: '2030-01-02T10:00:00Z' },
        { ...catalog, appid: 46, expiresAt: '2030-01-02T11:30:00Z' },
        { ...catalog, appid: 47 }, { ...catalog, appid: 48, expiresAt: 'unknown' }] }
    },
  }
  const scope = effectScope()
  t.after(() => scope.stop())
  const view = scope.run(() => new Function(...Object.keys(bindings),
    js + '\nreturn { groups, selected, active, readFailed, refreshPass, passResult, passFailed }')(...Object.values(bindings)))
  await view.refreshPass()
  await nextTick()
  first.resolve({ items: [] })
  await nextTick()
  await nextTick()
  assert.equal(view.active.value.key, 'items')
  const departures = view.groups.value.items
  assert.deepEqual(departures.map(g => g.games.map(game => game.appid)), [[42, 0], [43], [44], [45], [46], [47, 48]])
  assert.deepEqual(departures.filter(g => g.catalog).map(g => g.expiry), ['2030-01-02 18:00', '2030-01-02 19:30', ''])
  assert.equal(departures[0].games[0].headerImage, 'cover')
  clock.value++
  await nextTick()
  assert.equal(view.readFailed.value, true)
  assert.equal(view.groups.value.items, departures)
  clock.value++
  await nextTick()
  assert.equal(view.readFailed.value, false)
  assert.deepEqual(view.groups.value.items, [])
  clock.value++
  await nextTick()
  assert.equal(view.active.value.key, 'recent')
  assert.deepEqual(view.groups.value.recent.map(g => g.time), ['2030-01-04 02:30', '2030-01-03 00:00'])
  assert.deepEqual(view.groups.value.recent[1].games.map(g => g.appid), [42, 0])
  assert.equal(view.groups.value.recent[1].games[0].headerImage, 'cover')
  assert.equal(view.groups.value.recent[0].games[0].hasLocal, false)
  assert.deepEqual(view.groups.value.upcoming.map(g => g.time), ['2030-01-03 00:00', '2030-01-04 02:30', ''])
  view.selected.value = 'upcoming'
  assert.equal(view.active.value.key, 'upcoming')
  assert.equal(reads, 5)
  empty = true
  for (const [state, expected] of [['pending', 'localData.passPending'], ['running', 'localData.passLoading'], ['failed', 'localData.passError'], ['ok', '']]) {
    updateState = state
    clock.value++
    await nextTick()
    assert.equal(view.passResult.value, expected)
    assert.equal(view.passFailed.value, state === 'failed')
    assert.equal(view.active.value.key, 'upcoming')
  }
  empty = false
  for (const [field, expected] of [['arrivalsError', 'localData.passArrivalsError'], ['departureError', 'localData.passDepartureError']]) {
    updateState = field
    clock.value++
    await nextTick()
    assert.equal(view.passResult.value, expected)
    assert.equal(view.groups.value.upcoming.length, 3)
    refresh = { ...refresh, recent: 3, upcoming: 4, [field]: 'offline' }
    const manual = view.refreshPass()
    assert.equal(view.passResult.value, '')
    await manual
    await nextTick()
    assert.equal(view.active.value.key, 'upcoming')
    assert.equal(view.passResult.value, expected)
    assert.equal(view.passFailed.value, true)
    delete refresh[field]
  }
  updateState = 'ok'
  clock.value++
  await nextTick()
  assert.equal(view.passResult.value, '')
  assert.deepEqual(successes, ['localData.passOnline'])
  await view.refreshPass()
  await nextTick()
  assert.equal(view.passResult.value, '')
  assert.equal(successes.at(-1), 'localData.passUpdated')
})
