import assert from 'node:assert/strict'
import test from 'node:test'
import type { AccountWish, WishGame } from '../src/api/wishes.ts'
import { compareWishes, emptyFilters, filterWishes, rankWishes } from '../src/lib/wishes.ts'

const items: AccountWish[] = [20, 10, 30].map((appid, i) => ({
  appid, priority: i + 1, addedAt: i ? '2026-02-01' : null, newAt: i === 1 ? '2026-02-02' : null, owned: false, active: i !== 0,
}))
const games: WishGame[] = [10, 20].map((appid, i) => ({
  appid, name: '游戏' + appid, nameEn: 'Title' + appid, price: i ? null : 1234,
  reviews: i ? null : 998, rating: i ? null : 91.25, discount: i ? null : 60,
  releaseDate: i ? null : '2025-03-12', unreleased: i === 1, diffFen: 0, boardRank: null,
}))
const ids = (rows: AccountWish[]) => rows.map(row => row.appid)

test('wishlist order retains missing and excluded entries, without adding other accounts', () => {
  for (const order of ['store', 'cheap', 'positive', 'recent']) {
    assert.equal(rankWishes(items, games, order)[0].appid, 10)
  }
  assert.deepEqual(ids(rankWishes(items, games, 'steam')), [20, 10, 30])
  assert.deepEqual(ids(rankWishes(items.slice(0, 1), games, 'store')), [20])
})

test('DIY filters intersect and never treat an unknown price or review count as zero', () => {
  const rows = rankWishes(items, games, 'store')
  const apply = (f: Partial<typeof emptyFilters>) => ids(filterWishes(rows, { ...emptyFilters, ...f }, new Set([30])))
  assert.deepEqual(apply({ price: '12.34', discount: '60', reviews: '998', rating: '91.25', fresh: true, release: 'released' }), [10])
  assert.deepEqual(apply({ price: '12.33' }), [])
  assert.deepEqual(apply({ reviews: '0' }), [10])
  assert.deepEqual(apply({ release: 'coming' }), [20])
  assert.deepEqual(apply({ query: 'title20' }), [20, 30])
})

test('one-way comparison separates games that are already owned or wishlisted', () => {
  const groups = compareWishes([...items.slice(0, 1), { ...items[0], appid: 40 }], items, new Set([30]))
  assert.deepEqual(ids(groups.missing), [10])
  assert.deepEqual(ids(groups.shared), [20])
  assert.deepEqual(ids(groups.purchased), [30])
  assert.deepEqual(ids(groups.steamOnly), [40])
})
