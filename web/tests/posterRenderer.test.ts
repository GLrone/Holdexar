import assert from 'node:assert/strict'
import { test } from 'node:test'

import type { GameListItem } from '../src/api/client.ts'
import { defaultPosterFilters, posterCount, posterQuery, posterPresets } from '../src/lib/posterFilters.ts'
import {
  buildManualPosterRows,
  buildPosterRows,
  formatLowestCell,
  isLowestBadgeHighlighted,
  isVrEditionName,
  movePosterRow,
  paginatePosterRows,
  posterAppids,
  restorePosterRows,
  posterFileName,
  pinPosterRowsByAppids,
  removePosterRowsByAppids,
  resolvePromoTier,
  uniquePosterGames,
} from '../src/lib/posterRenderer.ts'

test('总数和每页条数支持自填，单张模式只接受明确的零', () => {
  assert.equal(posterCount('17', 1, 2000), 17)
  assert.equal(posterCount('2000', 1, 2000), 2000)
  assert.equal(posterCount('0', 0, 500), 0)
  for (const s of ['0', '23.1', '-1', '', '2001']) assert.equal(posterCount(s, 1, 2000), null)
  assert.equal(posterCount('501', 0, 500), null)
})

test('榜单门槛允许任意整数和精确到分的预算，不截到预设档位', () => {
  const filter = { ...defaultPosterFilters, minReviews: '4321', maxReviews: '8765', minRating: '91',
    minDiscount: '65', maxPrice: '19.99', minSavings: '23', onlyLowest: true, onlyTradingCards: true }
  const { params } = posterQuery(filter, 'ua', [19, 492], 'all')
  assert.equal(params?.minReviews, 4321)
  assert.equal(params?.maxReviews, 8765)
  assert.equal(params?.minRating, 91)
  assert.equal(params?.minDiscount, 65)
  assert.equal(params?.maxTargetPrice, 1999)
  assert.equal(params?.diffType, 'percent')
  assert.equal(params?.diffMin, 23)
  assert.equal(params?.toleranceFen, 0)
  assert.equal(params?.onlyTradingCards, true)
  assert.deepEqual(params?.tag, [19, 492])
  assert.equal(params?.tagMode, 'all')
})

test('榜单模板可继续调整，清空条件恢复商店智能排序和促销范围', () => {
  for (const preset of posterPresets) {
    const filter = { ...defaultPosterFilters, ...preset.values }
    assert.ok(posterQuery(filter, '', [], 'any').params)
  }
  const { params } = posterQuery(defaultPosterFilters, 'ua', [], 'any')
  assert.equal(params?.minReviews, undefined)
  assert.equal(params?.onlyDiscounted, true)
  assert.equal(params?.sort, 'smart')
  assert.equal(params?.filterMode, 'cheaper')
  assert.equal(params?.tag, undefined)
  for (const fields of [{ minReviews: '2.5' }, { minReviews: '-1' }, { maxReviews: '100', minReviews: '101' },
    { minRating: '101' }, { minSavings: 'abc' }, { minDiscount: '-1' }, { maxPrice: '3.004' }]) {
    assert.ok(posterQuery({ ...defaultPosterFilters, ...fields }, '', [], 'any').error)
  }
})

function makeGame(over: Partial<GameListItem>): GameListItem {
  return {
    appid: 413150,
    name: '星露谷物语',
    nameEn: 'Stardew Valley',
    headerImage: '',
    basePriceFen: 4800,
    lowestPriceFen: 2400,
    discount: 20,
    hlFlag: 1,
    ppFlag: 0,
    positiveRate: 98,
    reviewCount: 600000,
    familySharing: true,
    tradingCards: true,
    isEpic: false,
    isHb: false,
    xgpTier: null,
    priceMatrix: {
      CN: ['¥48.00', 4800, 4800, 20, false],
      UA: ['140 ₴', 2400, 14000, 20, false],
      KZ: ['2100 ₸', 3100, 210000, 20, false],
    },
    ...over,
  } as GameListItem
}

test('搜索跨页和榜单合并按 AppID 去重，同名不同款仍能独立添加', () => {
  const first = makeGame({ appid: 1 })
  const second = makeGame({ appid: 2 })
  const again = makeGame({ appid: 1, name: '重复结果' })
  const found = uniquePosterGames([first, second, again])
  assert.deepEqual(found, [first, second])
  const manual = buildManualPosterRows(found, 'ua', String)
  const automatic = buildPosterRows([again, makeGame({ appid: 3 })], 'ua', String)
  const merged = uniquePosterGames([...manual, ...automatic])
  assert.deepEqual(merged.map(r => r.appid), [1, 2, 3])
  assert.equal(merged[0]?.manual, first)
  assert.deepEqual(paginatePosterRows(merged, 2).map(p => p.length), [2, 1])
})

test('保存榜单只记录完整顺序，再次加载使用现价并恢复曾缺价的游戏', () => {
  const ids = [30, 20, 10, 40]
  const games = [makeGame({ appid: 10 }), makeGame({ appid: 20, priceMatrix: {} }), makeGame({ appid: 30 })]
  const { rows, hidden } = restorePosterRows(ids, games, 'ua', String)
  assert.deepEqual(rows.map(r => r.appid), [30, 10])
  assert.deepEqual(hidden.map(r => r.appid), [20, 40])
  assert.deepEqual(posterAppids(rows, hidden), ids)
  const latest = ids.map(appid => makeGame({ appid, priceMatrix: { UA: ['50', 1200, 5000, 0] } }))
  const restored = restorePosterRows(ids, latest.reverse(), 'ua', String)
  assert.equal(restored.hidden.length, 0)
  assert.deepEqual(restored.rows.map(r => r.appid), ids)
  assert.equal(restored.rows[0]?.targetFen, 1200)
})

test('手动选品可绕过评测门槛，切换地区仍须有真实低价', () => {
  const game = makeGame({ reviewCount: 1, discount: 0 })
  const invalid = makeGame({ appid: 2, priceMatrix: {} })
  const rows = buildManualPosterRows([game, invalid], 'ua', String)
  assert.equal(rows.length, 1)
  assert.equal(rows[0]?.targetFen, 2400)
  assert.equal(buildManualPosterRows([rows[0]!.manual!], 'kz', String)[0]?.targetFen, 3100)
  assert.deepEqual(buildManualPosterRows([game], 'tr', String), [])
})

test('buildPosterRows 准确提取折价比例、折数与是否最低价区', () => {
  const items = [
    makeGame({ appid: 1, name: 'A' }),
    makeGame({
      appid: 2,
      name: 'B',
      basePriceFen: 5000,
      priceMatrix: { CN: ['¥50', 5000, 5000, 0, false], UA: ['300 ₴', 5200, 30000, 0, false] },
    }),
  ]
  const uaRows = buildPosterRows(items, 'ua', (c) => c.toUpperCase())
  assert.equal(uaRows.length, 1)
  assert.equal(uaRows[0]?.appid, 1)
  assert.equal(uaRows[0]?.savePctText, '-50.0%')
  assert.equal(uaRows[0]?.fold, '5.0')
  assert.equal(uaRows[0]?.diffYuan, 24)
  assert.equal(uaRows[0]?.targetNativePrice, '140 ₴')
  assert.equal(uaRows[0]?.familySharing, true)
  assert.equal(uaRows[0]?.tradingCards, true)
  assert.equal(uaRows[0]?.positiveRate, 98)
  assert.equal(uaRows[0]?.reviewCount, 600000)
  assert.equal(uaRows[0]?.isLowestRegion, true)
  // 国区 4800 > 乌区 2400 × 1.15 (= 2760)，不可按乌区低价送国区
  assert.equal(uaRows[0]?.canGiftCnLow, false)

  const kzRows = buildPosterRows(items, 'kz', (c) => c.toUpperCase())
  assert.equal(kzRows.length, 1)
  assert.equal(kzRows[0]?.isLowestRegion, false)
  assert.equal(kzRows[0]?.globalLowestCode, 'UA')
  assert.equal(kzRows[0]?.canGiftCnLow, false)

  // 国区 11500 ≤ 乌区 10000 × 1.15 (= 11500)，刚好满足低价赠礼边界
  const giftable = buildPosterRows(
    [
      makeGame({
        appid: 3,
        name: 'C',
        basePriceFen: 11500,
        priceMatrix: { CN: ['¥115', 11500, 11500, 0, false], UA: ['100 ₴', 10000, 10000, 0, false] },
      }),
    ],
    'ua',
    (c) => c.toUpperCase(),
  )
  assert.equal(giftable.length, 1)
  assert.equal(giftable[0]?.canGiftCnLow, true)

  // 指定高亮地区时，非该地区的最低价徽章置灰
  assert.equal(isLowestBadgeHighlighted(uaRows[0]!, ''), true)
  assert.equal(isLowestBadgeHighlighted(uaRows[0]!, 'ua'), true)
  assert.equal(isLowestBadgeHighlighted(uaRows[0]!, 'kz'), false)

  // 目标区比全区最低贵 0.50 元也不再当作最低价区：徽章应显示最低区名 + 换算价
  const nearLowest = buildPosterRows(
    [
      makeGame({
        appid: 4,
        name: 'D',
        basePriceFen: 5000,
        priceMatrix: {
          CN: ['¥50', 5000, 5000, 0, false],
          UA: ['304 ₴', 3040, 30400, 0, false],
          ID: ['Rp 120000', 3000, 120000, 0, false],
        },
      }),
    ],
    'ua',
    (c) => c.toUpperCase(),
  )
  assert.equal(nearLowest.length, 1)
  assert.equal(nearLowest[0]?.isLowestRegion, false)
  assert.equal(nearLowest[0]?.globalLowestCode, 'ID')
  assert.equal(formatLowestCell(nearLowest[0]!, '印尼'), '印尼 · ¥30.00')
  // 目标区与最低区同价（并列）仍算最低价区，徽章只显示地区简写
  const tied = buildPosterRows(
    [
      makeGame({
        appid: 5,
        name: 'E',
        basePriceFen: 5000,
        priceMatrix: {
          CN: ['¥50', 5000, 5000, 0, false],
          UA: ['300 ₴', 3000, 30000, 0, false],
          ID: ['Rp 120000', 3000, 120000, 0, false],
        },
      }),
    ],
    'ua',
    (c) => c.toUpperCase(),
  )
  assert.equal(tied[0]?.isLowestRegion, true)
  assert.equal(formatLowestCell(tied[0]!, '乌克兰'), '乌克兰')
})

test('促销标签按商店折扣徽章分四档（新史低/平史低/非史低/史低态缺失）', () => {
  assert.equal(resolvePromoTier(0, 1, 'recorded_low'), 0)
  assert.equal(resolvePromoTier(20, 1, 'recorded_low'), 1)
  assert.equal(resolvePromoTier(20, 1, 'confirmed_low'), 1)
  assert.equal(resolvePromoTier(20, 2, 'not_low'), 2)
  assert.equal(resolvePromoTier(20, 3, 'not_low'), 3)
  // 史低态缺失（unknown/未重算）走第四档：同平史低配色、不带状态文字
  assert.equal(resolvePromoTier(20, 1, 'unknown'), 4)
  assert.equal(resolvePromoTier(20, 1, null), 4)
  assert.equal(resolvePromoTier(20, 1, undefined), 4)

  const rows = buildPosterRows(
    [
      makeGame({ appid: 1, name: 'NewLow', hlFlag: 1, historyLowState: 'recorded_low' }),
      makeGame({ appid: 2, name: 'FlatLow', hlFlag: 2, historyLowState: 'confirmed_low' }),
      makeGame({ appid: 3, name: 'SaleOnly', hlFlag: 3, historyLowState: 'not_low' }),
      makeGame({ appid: 4, name: 'UnknownLow', hlFlag: 1, historyLowState: 'unknown' }),
    ],
    'ua',
    (c) => c.toUpperCase(),
  )
  assert.deepEqual(rows.map((r) => r.promoTier), [1, 2, 3, 4])
})

test('VR 版游戏不进榜单，最低价区列显示地区简写与非最低区换算价', () => {
  assert.equal(isVrEditionName('Fruit Ninja VR'), true)
  assert.equal(isVrEditionName('狼と香辛料VR/Spice&WolfVR'), true)
  assert.equal(isVrEditionName('VRChat'), true)
  assert.equal(isVrEditionName('Victor Vran ARPG'), false)
  assert.equal(isVrEditionName('VRacer Hoverbike'), false)

  const items = [
    makeGame({ appid: 1, name: 'The Talos Principle VR' }),
    makeGame({ appid: 2, name: '普通游戏', nameEn: 'Normal Game' }),
    makeGame({
      appid: 3,
      name: '非最低游戏',
      nameEn: 'Higher Target',
      basePriceFen: 5000,
      priceMatrix: {
        CN: ['¥50', 5000, 5000, 0, false],
        UA: ['200 ₴', 3000, 20000, 0, false],
        ID: ['Rp 150000', 2800, 150000, 0, false],
      },
    }),
  ]
  const rows = buildPosterRows(items, 'ua', (c) => c.toUpperCase())
  assert.deepEqual(rows.map((r) => r.appid), [2, 3])
  const lowest = rows[0]!
  const notLowest = rows[1]!
  assert.equal(lowest.isLowestRegion, true)
  assert.equal(formatLowestCell(lowest, '乌克兰'), '乌克兰')
  assert.equal(notLowest.isLowestRegion, false)
  assert.equal(formatLowestCell(notLowest, '印尼'), '印尼 · ¥28.00')
})

test('paginatePosterRows 支持固定每页分页与单张长图模式', () => {
  const arr = [1, 2, 3, 4, 5]
  assert.deepEqual(paginatePosterRows(arr, 2), [[1, 2], [3, 4], [5]])
  assert.deepEqual(paginatePosterRows(arr, 0), [[1, 2, 3, 4, 5]])
  assert.deepEqual(paginatePosterRows([], 25), [])
})

test('movePosterRow 支持上移、下移与置顶且不修改原数组', () => {
  const src = ['a', 'b', 'c']
  assert.deepEqual(movePosterRow(src, 2, 'up'), ['a', 'c', 'b'])
  assert.deepEqual(movePosterRow(src, 0, 'down'), ['b', 'a', 'c'])
  assert.deepEqual(movePosterRow(src, 2, 'top'), ['c', 'a', 'b'])
  assert.deepEqual(src, ['a', 'b', 'c'])
})

test('批量移除与批量置顶保持原相对顺序且不修改原数组', () => {
  const rows = [{ appid: 1 }, { appid: 2 }, { appid: 3 }, { appid: 4 }]
  const sel = new Set([2, 4])
  assert.deepEqual(
    removePosterRowsByAppids(rows, sel).map((r) => r.appid),
    [1, 3],
  )
  assert.deepEqual(
    pinPosterRowsByAppids(rows, sel).map((r) => r.appid),
    [2, 4, 1, 3],
  )
  assert.deepEqual(
    rows.map((r) => r.appid),
    [1, 2, 3, 4],
  )
})

test('榜单 2000 款每页 200 款，单页和整批均按品牌、同一时间和原页号命名', () => {
  const pages = paginatePosterRows(Array.from({ length: 2000 }, (_, i) => i + 1), 200)
  assert.equal(pages.length, 10)
  assert.equal(pages[9]?.[199], 2000)
  const time = new Date(2026, 11, 18, 9, 30, 12, 6)
  assert.equal(posterFileName(time, 1, 10), 'Holdexar-20261218-093012.006-p01.png')
  assert.equal(posterFileName(time, 10, 10), 'Holdexar-20261218-093012.006-p10.png')
  assert.equal(posterFileName(time, 7, 100), 'Holdexar-20261218-093012.006-p007.png')
  assert.equal(posterFileName(time, 1, 1), 'Holdexar-20261218-093012.006-p01.png')
})
