import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import ts from 'typescript'
import { metadataApi, ownershipApi, type HbStoreGame } from '../src/api/client.ts'
import { filterOffers, bestTier, costFen, keyFen, suggestPicks, valueOfGames, type OfferTier, type PriceFacts } from '../src/lib/bundleValue.ts'
import type { MarketQuote } from '../src/api/market.ts'

const game = (appid: number): HbStoreGame => ({ appid, title: String(appid), image: '', platform: 'steam' })
const quote = (appid: number, steamFen: number | null, stock: number | null = null) => ({
  appid, price: 1.35, steamFen, lowFen: 60, stock, status: 'listed', stale: false,
}) as MarketQuote
const facts: PriceFacts = {
  excludeFamily: true,
  quotes: { 1: quote(1, 500), 2: quote(2, 800, 1), 3: quote(3, 900, 0), 4: quote(4, 0), 5: quote(5, null) },
  ownership: { 1: { type: 'owned', owners: [] }, 2: { type: 'wishlist', owners: [] }, 3: { type: 'family', owners: [], wishlisted: true } },
}
const set = { ...game(88), collection: true, members: [game(1), game(2), game(3)] }
const tier: OfferTier = {
  price: 1, currency: 'USD', prices: { JPY: 1500, EUR: 1.5 },
  games: [game(1), game(2), set, game(4), game(5)],
}

test('合辑占一个名额，重复和已拥有只扣一次，不把合辑编号当单款', () => {
  const result = valueOfGames([set, game(2), game(3), game(4), { ...game(0), platform: 'extra' }], facts)
  assert.deepEqual(result, { ids: [2, 4], total: 135, priced: 2, excluded: 2, unknown: 0, wished: 1, duplicates: 2, complete: true })
  assert.equal(valueOfGames([set], { ...facts, excludeFamily: false }).total, 1035)
  assert.equal(valueOfGames([set], { ...facts, excludeFamily: false }).wished, 2)
  assert.equal(valueOfGames([{ ...set, members: [] }], facts).complete, false)
  assert.equal(valueOfGames([game(5)], facts).complete, false)
  assert.deepEqual(suggestPicks({ ...tier, pick: 2 }, { ...facts, excludeFamily: false }), [2, 3])
})
test('汇率按货币单位换算后再舍入为分，缺价不作省钱判断', () => {
  assert.equal(costFen(tier, 'JPY', { JPY: 0.041506 }), 6226)
  assert.equal(costFen(tier, 'EUR', { EUR: 7.2 }), 1080)
  assert.equal(costFen(tier, 'USD', {}), null)
  const gain = { ...tier, price: 0.1, games: [game(2)] }
  assert.equal(bestTier([gain, { ...gain, price: 1 }], facts, 'USD', { USD: 6.6 }), 0)
  assert.equal(bestTier([gain, tier], facts, 'USD', { USD: 6.6 }), -1)
  assert.equal(bestTier([gain], facts, 'USD', {}), -1)
})
test('过期、无货、未确认库存不压低单买价格，历史低价仅展示', () => {
  for (const q of [quote(2, 500), quote(2, 500, 0), { ...quote(2, 500, 2), stale: true }]) {
    assert.equal(valueOfGames([game(2)], { ...facts, quotes: { 2: q } }).total, 500)
  }
  assert.equal(keyFen(quote(2, 500, 0)), null)
  assert.equal(keyFen(quote(2, 500)), 135)
  assert.equal(valueOfGames([game(2)], { ...facts, quotes: { 2: quote(2, 0, 1) } }).total, 0)
})
test('商店路径与已读相互独立，家庭和愿望单用主账号范围', async t => {
  const calls: string[] = []
  t.mock.method(globalThis, 'fetch', async (url: string, init: RequestInit) => {
    calls.push(init.method + ' ' + url.split('/api/v1/')[1])
    return Response.json({ items: [], busy: false })
  })
  await metadataApi.hbBundles('fanatical')
  await metadataApi.hbRefreshBundles('test', 'gmg')
  await metadataApi.hbSeen('test', 'fanatical')
  await ownershipApi.batch([7, 8], 'primary')
  assert.deepEqual(calls, [
    'GET metadata/fanatical/bundles', 'POST metadata/gmg/bundles/test/refresh',
    'POST metadata/fanatical/bundles/test/seen', 'GET ownership?appids=7%2C8&scope=primary',
  ])
})

test('按包名、合辑内商店名、Steam 名和编号检索，免费入门版及未核版本不套用正价', () => {
  const starter = { ...game(2), title: '入门版', steamTitle: 'Train®: Test & Run', freeStarter: true }
  const pack = { ...game(0), title: 'Collection', collection: true, members: [starter, game(4)] }
  const offers = [{ title: 'Weekly Sale', tiers: [{ ...tier, games: [pack] }] }] as Parameters<typeof filterOffers>[0]
  for (const name of ['weekly', 'COLLECTION', '入门', 'Train Test and Run', '2', '']) {
    assert.deepEqual(filterOffers(offers, name), offers)
  }
  assert.deepEqual(filterOffers(offers, 'Train 2'), [])
  assert.deepEqual(valueOfGames([pack], facts).ids, [4])
  assert.equal(valueOfGames([{ ...game(2), editionUnknown: true }], facts).complete, false)
})

test('币种格式化复用缓存且拦截空值、非法代码与非有限数值', () => {
  const source = readFileSync(new URL('../src/locales/format.ts', import.meta.url), 'utf8')
  const js = ts.transpileModule(source, { compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ESNext } }).outputText
  const mod = {} as { formatCurrency: (tag: string, amount: number, currency?: string | null) => string }
  new Function('exports', 'require', js)(mod, () => ({ useLocaleStore: () => ({ locale: 'zh-CN' }) }))
  assert.match(mod.formatCurrency('en-US', 12.5, 'USD'), /12\.50/)
  assert.match(mod.formatCurrency('en-US', 12.5, 'usd'), /12\.50/)
  for (const bad of ['', null, undefined, 'US', '123', 'EURO', 'ZZZ']) {
    if (bad === 'ZZZ') {
      // 部分 ICU 会将未知三位字母代码按原样输出，至少不得抛错
      assert.equal(typeof mod.formatCurrency('en-US', 12.5, bad), 'string')
    } else {
      assert.equal(mod.formatCurrency('en-US', 12.5, bad), '—')
    }
  }
  assert.equal(mod.formatCurrency('en-US', Number.NaN, 'USD'), '—')
  assert.equal(mod.formatCurrency('en-US', Number.POSITIVE_INFINITY, 'USD'), '—')
})

test('日期格式化拦截空字符串与非法时间值而不抛 RangeError', () => {
  const source = readFileSync(new URL('../src/locales/format.ts', import.meta.url), 'utf8')
  const js = ts.transpileModule(source, { compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ESNext } }).outputText
  const mod = {} as {
    beijingShort: (d: Date | number | string) => string
    useLocaleFormat: () => {
      dateTime: (d: Date | number | string, opts?: Intl.DateTimeFormatOptions) => string
      time: (d: Date | number | string) => string
      yearMonth: (d: Date | number | string) => string
      month: (d: Date | number | string) => string
    }
  }
  new Function('exports', 'require', js)(mod, () => ({ useLocaleStore: () => ({ locale: 'zh-CN' }) }))
  const fmt = mod.useLocaleFormat()
  assert.equal(mod.beijingShort('2026-12-23T00:00:00Z'), '2026-12-23 08:00')
  assert.match(fmt.dateTime('2026-12-23T00:00:00Z'), /2026/)
  for (const bad of ['', 'not-a-date', Number.NaN, new Date('invalid')] as const) {
    assert.equal(mod.beijingShort(bad), '—')
    assert.equal(fmt.dateTime(bad), '—')
    assert.equal(fmt.dateTime(bad, { dateStyle: 'medium', timeStyle: 'short' }), '—')
    assert.equal(fmt.time(bad), '—')
    assert.equal(fmt.yearMonth(bad), '—')
    assert.equal(fmt.month(bad), '—')
  }
})
