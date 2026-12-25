import assert from 'node:assert/strict'
import { test } from 'node:test'
import { catalogBatches } from '../src/lib/catalogBatches.ts'

test('目录动作整批并发提交，局部失败后仍保留对应的成功结果', async () => {
  const ids = Array.from({ length: 1001 }, (_, i) => i + 1)
  const starts: number[] = []
  const counts: number[] = []
  const pending = catalogBatches(ids, async batch => {
    starts.push(batch[0]!)
    if (batch[0] === 501) throw new Error()
    return { removed: batch.length }
  }, n => counts.push(n))
  assert.deepEqual(starts, [1, 501, 1001])
  const results = await pending
  assert.deepEqual(counts, [500, 1000, 1001])
  assert.deepEqual(results.map(r => r.status), ['fulfilled', 'rejected', 'fulfilled'])
  assert.deepEqual(results[2], { status: 'fulfilled', value: { batch: [1001], result: { removed: 1 } } })
})
