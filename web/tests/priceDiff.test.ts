import assert from 'node:assert/strict'
import { test } from 'node:test'

import { calcPriceDiffRatio, calcPricePremiumPct } from '../src/lib/priceDiff.ts'

test('计算便宜地区的折数与折价百分比', () => {
  const r = calcPriceDiffRatio(10000, 6520)
  assert.deepEqual(r, {
    savePctExact: '34.8',
    savePct: 35,
    fold: '6.5',
  })
})

test('极端比例钳位在 0.1~9.9 折与 1%~99%', () => {
  const tiny = calcPriceDiffRatio(10000, 9980)
  assert.equal(tiny?.fold, '9.9')
  assert.equal(tiny?.savePct, 1)

  const huge = calcPriceDiffRatio(10000, 10)
  assert.equal(huge?.fold, '0.1')
  assert.equal(huge?.savePct, 99)
})

test('免费、锁区、无价或不低于国区时返回 null', () => {
  assert.equal(calcPriceDiffRatio(0, 500), null)
  assert.equal(calcPriceDiffRatio(1000, 0), null)
  assert.equal(calcPriceDiffRatio(1000, -1), null)
  assert.equal(calcPriceDiffRatio(1000, 1000), null)
  assert.equal(calcPriceDiffRatio(1000, 1200), null)
})

test('溢价百分比仅在高于国区且四舍五入后至少 1% 时返回', () => {
  assert.equal(calcPricePremiumPct(10000, 11200), 12)
  assert.equal(calcPricePremiumPct(10000, 10020), null)
  assert.equal(calcPricePremiumPct(10000, 9000), null)
  assert.equal(calcPricePremiumPct(0, 1000), null)
})
