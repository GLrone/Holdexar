import assert from 'node:assert/strict'
import { test } from 'node:test'

import {
  QUEUE_SEGMENT_SPECS,
  resolveQueueChain,
  resolveQueueSegments,
  resolveVisibleQueueSegments,
} from '../src/lib/queueFlow.ts'

test('queue segments：组成里出现的段亮、缺失的段灰，段定义顺序固定', () => {
  const segments = resolveQueueSegments(['missing', 'pool', 'catalog', 'specials'])
  assert.deepEqual(
    segments.map((s) => [s.key, s.on]),
    [
      ['missing', true],
      ['pool', true],
      ['catalog', true],
      ['specials', true],
      ['discounts', false],
    ],
  )
})

test('visible queue segments：目录层开时只显特惠榜新面孔，关时只显折扣榜单子开关', () => {
  const catalogOn = resolveVisibleQueueSegments(['missing', 'pool', 'catalog', 'specials'])
  assert.deepEqual(
    catalogOn.map((s) => [s.key, s.on, Boolean(s.sub)]),
    [
      ['missing', true, false],
      ['pool', true, false],
      ['catalog', true, false],
      ['specials', true, true],
    ],
  )
  const catalogOff = resolveVisibleQueueSegments(['missing', 'pool', 'discounts'])
  assert.deepEqual(
    catalogOff.map((s) => [s.key, s.on, Boolean(s.sub)]),
    [
      ['missing', true, false],
      ['pool', true, false],
      ['catalog', false, false],
      ['discounts', true, true],
    ],
  )
  const bothOff = resolveVisibleQueueSegments(['missing', 'pool'])
  assert.deepEqual(
    bothOff.map((s) => [s.key, s.on, Boolean(s.sub)]),
    [
      ['missing', true, false],
      ['pool', true, false],
      ['catalog', false, false],
      ['discounts', false, true],
    ],
  )
})

test('queue chain：总队列链按返回顺序原样投影（真实组队顺序）', () => {
  const chain = resolveQueueChain(['pool', 'missing', 'discounts'])
  assert.deepEqual(chain.map((s) => s.key), ['pool', 'missing', 'discounts'])
  assert.ok(chain.every((s) => s.on))
})

test('queue chain：未知段名忽略（后端新增段时前端不炸）', () => {
  const chain = resolveQueueChain(['missing', 'future_scope'])
  assert.deepEqual(chain.map((s) => s.key), ['missing'])
})

test('queue segments：特惠榜尾段无独立开关（跟随目录层），其余四段带设置字段', () => {
  const byKey = new Map(QUEUE_SEGMENT_SPECS.map((s) => [s.key, s]))
  assert.equal(byKey.get('specials')?.setting, null)
  assert.equal(byKey.get('missing')?.setting, 'queue_missing')
  assert.equal(byKey.get('pool')?.setting, 'queue_pool')
  assert.equal(byKey.get('discounts')?.setting, 'queue_discounts')
  assert.equal(byKey.get('catalog')?.setting, 'catalog_refresh')
})
