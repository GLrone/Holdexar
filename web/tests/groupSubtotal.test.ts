import { equal } from 'node:assert/strict'
import { test } from 'node:test'
import { comparisonLabel } from '../src/views/pool/groupSubtotal.ts'

test('regional comparisons keep current, equal and signed differences distinct', () => {
  equal(comparisonLabel({ reason: '', savingFen: null }), 'pool.buy.compare.current')
  equal(comparisonLabel({ reason: '', savingFen: 0 }), 'pool.buy.compare.same')
  equal(comparisonLabel({ reason: '', savingFen: 32 }), 'pool.buy.compare.cheaper')
  equal(comparisonLabel({ reason: '', savingFen: -1 }), 'pool.buy.compare.costlier')
})

test('incomplete, conflicting or mismatched orders never advertise regional savings', () => {
  for (const reason of ['edition', 'incomplete', 'rate', 'baseline', 'conflict'] as const) {
    equal(comparisonLabel({ reason, savingFen: 100 }), 'pool.buy.compare.' + reason)
  }
})
