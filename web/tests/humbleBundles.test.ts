import assert from 'node:assert/strict'
import { test } from 'node:test'
import { readFileSync } from 'node:fs'
import { ref, computed } from 'vue'
import { parse } from 'vue/compiler-sfc'
import ts from 'typescript'
import { metadataApi } from '../src/api/client.ts'

test('在售包与月包分别更新，已读和单包刷新后立即重读最新内容', async t => {
  const calls: string[] = []
  t.mock.method(globalThis, 'fetch', async (url: string, options: RequestInit) => {
    calls.push(options.method + ' ' + url.replace('/api/v1/metadata/hb/', ''))
    return Response.json({ items: [], months: [], busy: false })
  })
  await metadataApi.hbBundles()
  await metadataApi.hbSeen('arc')
  await metadataApi.hbRefreshBundles('arc')
  await metadataApi.hbBundles()
  await metadataApi.hbRefreshBundles()
  await metadataApi.hbHistory(24)
  await metadataApi.hbHistory(6, true)
  await metadataApi.hbHistory(24)
  assert.deepEqual(calls, [
    'GET bundles', 'POST bundles/arc/seen', 'POST bundles/arc/refresh',
    'GET bundles', 'POST bundles/refresh', 'GET history?months=24',
    'POST history/refresh?months=6', 'GET history?months=24',
  ])
})

test('切换月份丢弃过期结果，补齐部分失败后回读已有月份', async () => {
  const text = readFileSync(new URL('../src/views/bundles/ChoiceArchive.vue', import.meta.url), 'utf8')
  const source = parse(text).descriptor.scriptSetup!.content
  const script = source.slice(source.indexOf('const windowMonths'), source.indexOf('watch(windowMonths'))
  const js = ts.transpileModule(script, { compilerOptions: { target: ts.ScriptTarget.ESNext } }).outputText
  const old = Promise.withResolvers<unknown>()
  const responses = [old.promise, { running: false, months: [{ period: '2025-02' }] }, null,
    { running: false, months: [{ period: '2025-01' }] }]
  const api = { hbHistory: async () => {
    const data = responses.shift()
    if (!data) throw Error('offline')
    return data
  } }
  const noop = () => {}
  const warnings: unknown[] = []
  const message = { warning: (key: string) => warnings.push(key), success: noop, error: noop }
  const args = { message, ref, computed, window: { clearTimeout }, metadataApi: api, beginTask: noop, endTask: noop, t: (key: string) => key }
  const view = new Function(...Object.keys(args), js + '\nreturn {load, current, error, refreshing}')(...Object.values(args))
  const pending = view.load()
  await view.load()
  old.resolve({ months: [{ period: '2023-12' }] })
  await pending
  assert.equal(view.current.value.period, '2025-02')
  await view.load(true)
  assert.equal(view.current.value.period, '2025-01')
  assert.deepEqual(warnings, ['hbChoice.historyFailed'])
  assert.equal(view.error.value, true)
  assert.equal(view.refreshing.value, false)
})
