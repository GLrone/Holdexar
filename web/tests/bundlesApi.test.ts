import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { ref } from 'vue'
import { parse } from 'vue/compiler-sfc'
import ts from 'typescript'

import { bundlesApi } from '../src/api/client.ts'
import { beginTask, endTask } from '../src/components/ui/island.ts'
import { activityManager } from '../src/components/ui/activity/activityManager.ts'

test('捆绑包刷新区分部分成功、无任务、列表读取失败和请求失败，结束后可重试', async t => {
  const view = readFileSync(new URL('../src/views/bundles/Index.vue', import.meta.url), 'utf8')
  const ast = ts.createSourceFile('bundles.ts', parse(view).descriptor.scriptSetup!.content, ts.ScriptTarget.Latest, true)
  const action = ast.statements.find(s => ts.isFunctionDeclaration(s) && s.name?.text === 'refreshBundles')
  assert.ok(action)
  const js = ts.transpileModule(action.getText(ast), { compilerOptions: { target: ts.ScriptTarget.ESNext } }).outputText
  const notices: string[] = []
  const details: string[] = []
  const record = (key: string, options?: { detail?: string }) => {
    notices.push(key)
    if (options?.detail) details.push(options.detail)
  }
  const reads = [true, true, false, true, true]
  const bindings = { bundlesApi, beginTask, endTask, refreshing: ref(false), t: (key: string) => key, errorText: String,
    load: async (silent: boolean) => { assert.equal(silent, true); return reads.shift() },
    message: { success: record, warning: record, error: record, info: record } }
  const refresh = new Function(...Object.keys(bindings), js + '\nreturn refreshBundles')(...Object.values(bindings))
  const results = [
    Response.json({ ok: false, updated: 1, total: 2, failed: [8] }),
    Response.json({ ok: true, updated: 0, total: 0, failed: [] }),
    Response.json({ ok: true, updated: 1, total: 1, failed: [] }),
    new Response(null, { status: 500 }),
    Response.json({ ok: false, updated: 0, total: 2, failed: [3, 4] }),
    Response.json({ ok: true, updated: 2, total: 2, failed: [], appsEnqueued: 3 }),
  ]
  const request = t.mock.method(globalThis, 'fetch', () => results.shift())
  const first = refresh()
  assert.equal(activityManager.activities[0]?.to, '/bundles')
  await refresh()
  await first
  for (let i = 0; i < 5; i++) await refresh()
  assert.equal(request.mock.callCount(), 6)
  for (const { arguments: [url, opts] } of request.mock.calls) {
    assert.equal(url, '/api/v1/bundles/refresh')
    assert.equal(opts?.method, 'POST')
  }
  assert.deepEqual(notices, ['bundles.refresh.partial', 'bundles.refresh.empty', 'bundles.refresh.reloadFailed',
    'bundles.refresh.failed', 'bundles.refresh.failed', 'bundles.refresh.done'])
  assert.equal(details.at(-1), 'bundles.refresh.apps')
  assert.equal(bindings.refreshing.value, false)
  assert.equal(activityManager.activities.length, 0)
  assert.equal(reads.length, 0)
})

test('bundle pages send global filters and retain server totals without a second response cache', async () => {
  const requests: URL[] = []
  const original = globalThis.fetch
  globalThis.fetch = async (url) => {
    requests.push(new URL(String(url), 'http://localhost'))
    return new Response(JSON.stringify({ bundles: [], total: 517, completableCount: 123, offset: 120, limit: 120 }))
  }
  try {
    const query = { offset: 120, limit: 120, region: 'JP', region_mode: 'locked' as const,
      hide_owned: true, hide_family: true, gift_only: true, query: 'sample', diff_min: 25, diff_type: 'percent' as const }
    const first = await bundlesApi.list(query)
    await bundlesApi.list(query)
    assert.equal(first.total, 517)
    assert.equal(first.completableCount, 123)
    assert.equal(requests.length, 2)
    assert.equal(requests[0].pathname, '/api/v1/bundles')
    for (const [key, value] of Object.entries(query)) assert.equal(requests[0].searchParams.get(key), String(value))
  } finally {
    globalThis.fetch = original
  }
})
