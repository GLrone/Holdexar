import assert from 'node:assert/strict'
import { test } from 'node:test'
import { crawlApi, metadataApi, trackingApi } from '../src/api/client.ts'

test('跟价只改手动来源，重复读取始终取最新状态和覆盖范围', async t => {
  const calls: string[] = []
  t.mock.method(globalThis, 'fetch', async (url: string, options: RequestInit) => {
    calls.push(options.method + ' ' + url.replace('/api/v1/', ''))
    if (options.method === 'POST') {
      assert.deepEqual(JSON.parse(String(options.body)), { target_id: 42, source: 'manual' })
    }
    return Response.json({ ok: true })
  })
  for (const action of ['track', 'exclude', 'include', 'stop'] as const) {
    await trackingApi.change(42, action)
    await trackingApi.snapshot(42)
  }
  await trackingApi.stats()
  await crawlApi.coverage(12)
  await crawlApi.freshness(42)
  assert.deepEqual(calls, [
    ...['track', 'exclude', 'include', 'stop'].flatMap(action =>
      ['POST monitoring/' + action, 'GET monitoring/state?target_id=42']),
    'GET monitoring/stats', 'GET crawl/cycles/12/coverage', 'GET crawl/freshness?appid=42',
  ])
})

test('导入和更新保留业务失败，资料状态不复用旧统计', async t => {
  const calls: string[] = []
  t.mock.method(globalThis, 'fetch', async (url: string, options: RequestInit) => {
    calls.push(options.method + ' ' + url.replace('/api/v1/metadata/', ''))
    return Response.json({ ok: false })
  })
  await metadataApi.status()
  assert.equal((await metadataApi.refreshBundleCounts()).ok, false)
  assert.equal((await metadataApi.importLocal('hb')).ok, false)
  await metadataApi.status()
  assert.deepEqual(calls, ['GET status', 'POST bundles/refresh', 'POST import', 'GET status'])
})
