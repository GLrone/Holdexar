import assert from 'node:assert/strict'
import { test } from 'node:test'
import { readFileSync } from 'node:fs'
import * as vue from 'vue'
import ts from 'typescript'
import { gamesApi } from '../src/api/client.ts'

test('私有别名按游戏整组读写，重复打开时读取最新内容', async t => {
  const calls = t.mock.method(globalThis, 'fetch', async () => Response.json({ aliases: [] }))
  await gamesApi.aliases(42)
  await gamesApi.aliases(42)
  await gamesApi.saveAliases(42, ['黑猴', 'WK99'])
  await gamesApi.saveAliases(42, [])
  assert.deepEqual(calls.mock.calls.map(({ arguments: [url, opts] }) => [url, opts?.method, opts?.body]), [
    ['/api/v1/games/42/aliases', 'GET', undefined],
    ['/api/v1/games/42/aliases', 'GET', undefined],
    ['/api/v1/games/42/aliases', 'PUT', JSON.stringify({ aliases: ['黑猴', 'WK99'] })],
    ['/api/v1/games/42/aliases', 'PUT', JSON.stringify({ aliases: [] })],
  ])
})

test('导航游戏搜索只查本机目录，支持取消已过期的查询', async t => {
  const calls = t.mock.method(globalThis, 'fetch', async () => Response.json({ items: [{ appid: 42, name: '黑神话：悟空' }] }))
  const ctrl = new AbortController()
  assert.equal((await gamesApi.search('黑猴 & hshwk', ctrl.signal)).items[0].appid, 42)
  const [url, opts] = calls.mock.calls[0].arguments
  assert.equal(url, '/api/v1/games/search?' + new URLSearchParams({ q: '黑猴 & hshwk' }))
  ctrl.abort()
  assert.equal(opts?.signal?.aborted, true)
})

test('已选清单按关键词一次取回全部匹配编号，旧请求和清空后的回复不覆盖新结果', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] })
  const source = readFileSync(new URL('../src/composables/useGameMatches.ts', import.meta.url), 'utf8')
  const js = ts.transpileModule(source, { compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ESNext } }).outputText
  const { useGameMatches } = new Function('exports', 'require', js + '\nreturn exports')({}, (id: string) => id === 'vue' ? vue : { gamesApi })
  const pending: Array<(response: Response) => void> = []
  const calls = t.mock.method(globalThis, 'fetch', () => new Promise<Response>(resolve => pending.push(resolve)))
  const scope = vue.effectScope()
  t.after(() => scope.stop())
  const q = vue.ref('')
  const matches = scope.run(() => useGameMatches(q))
  const query = async (text: string, flushDebounce = true) => {
    q.value = text
    await vue.nextTick()
    if (flushDebounce) t.mock.timers.tick(180)
  }
  const finish = async (i: number, appids: number[]) => {
    pending[i](Response.json({ appids }))
    await new Promise(resolve => setImmediate(resolve))
  }
  // 连打合并为一次请求
  await query('hs', false)
  await query('hsh')
  assert.equal(calls.mock.callCount(), 1)
  await query('WK99')
  await finish(1, [42, 43])
  await finish(0, [44])
  assert.deepEqual([...matches.value], [42, 43])
  await query('kdqs')
  await query('')
  await finish(2, [43])
  assert.deepEqual([...matches.value], [])
  assert.equal(calls.mock.callCount(), 3)
  for (const { arguments: [url] } of calls.mock.calls) assert.match(String(url), /^\/api\/v1\/games\/search\?q=\w+&idsOnly=1$/)
})
