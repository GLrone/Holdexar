import assert from 'node:assert/strict'
import { registerHooks } from 'node:module'
import { test } from 'node:test'

const hook = registerHooks({
  resolve: (id, context, next) => next(id === './client' ? './client.ts' : id, context),
})
const { gameResources, getBuyingInfo } = await import('../src/api/gameBuyingInfo.ts')
const { getGameReviews } = await import('../src/api/gameReviews.ts')
hook.deregister()

test('购前资料和评测为商店重试留出时间，离开时仍立即取消', async t => {
  const timeout = t.mock.method(AbortSignal, 'timeout')
  const signals: AbortSignal[] = []
  t.mock.method(globalThis, 'fetch', (_url: string, options: RequestInit) => {
    const signal = options.signal!
    signals.push(signal)
    return new Promise<Response>((_, reject) =>
      signal.addEventListener('abort', () => reject(signal.reason), { once: true }))
  })
  const controller = new AbortController()
  const buying = getBuyingInfo(620, 'cn', controller.signal)
  const reviews = getGameReviews(620, { language: 'schinese', sentiment: 'all', minHours: 0 }, '', controller.signal)
  assert.deepEqual(timeout.mock.calls.map(call => call.arguments[0]), [90_000, 45_000])
  assert.deepEqual(signals.map(s => s.aborted), [false, false])
  controller.abort()
  assert.deepEqual(signals.map(s => s.aborted), [true, true])
  await Promise.all([assert.rejects(buying), assert.rejects(reviews)])
})

test('资料与工坊链接只使用当前游戏编号，不发请求', t => {
  const fetch = t.mock.method(globalThis, 'fetch', async () => Response.json({}))
  assert.deepEqual(gameResources(1091500), {
    guides: 'https://steamcommunity.com/app/1091500/guides/',
    workshop: 'https://steamcommunity.com/app/1091500/workshop/',
    wiki: 'https://pcgamingwiki.com/api/appid.php?appid=1091500',
    proton: 'https://www.protondb.com/app/1091500',
  })
  assert.equal(fetch.mock.callCount(), 0)
})

test('分批读取主账号，家庭共享与愿望单按单卖价计入，已拥有、缺价、未知归属不计', async t => {
  const batches: string[][] = []
  t.mock.method(globalThis, 'fetch', async (url: string, options: RequestInit) => {
    assert.equal(options.method, 'GET')
    const path = new URL(url, 'http://localhost')
    if (path.pathname === '/api/v1/games/620/buying-info') {
      assert.equal(path.searchParams.get('region'), 'us')
      return Response.json({
        appid: 620, partial: false,
        dlc: Array.from({ length: 201 }, (_, i) => ({ appid: i + 1, priceMinor: i === 3 ? null : i + 100 })),
      })
    }
    assert.equal(path.pathname, '/api/v1/ownership')
    assert.equal(path.searchParams.get('scope'), 'primary')
    const ids = path.searchParams.get('appids')!.split(',')
    batches.push(ids)
    return Response.json({ primaryBound: true, ownerships: ids.length === 1
      ? { 201: { type: 'wishlist' } }
      : { 1: { type: 'owned' }, 2: { type: 'family' }, 4: { type: 'wishlist' } },
    })
  })
  const result = await getBuyingInfo(620, 'us', new AbortController().signal)
  assert.deepEqual(batches.map(b => b.length), [200, 1])
  assert.equal(result.partial, false)
  assert.equal(result.bound, true)
  assert.equal(result.subtotal, 401)
  assert.equal(result.count, 2)
  assert.deepEqual(result.dlc?.filter(row => row.include).map(row => row.appid), [2, 201])
})

test('主账号未绑定或查询失败时保留清单，不能把全部 DLC 当作缺少', async t => {
  t.mock.method(globalThis, 'fetch', async (url: string) => {
    const path = new URL(url, 'http://localhost')
    if (path.pathname.includes('/games/')) {
      return Response.json({ partial: false, dlc: [{ appid: path.pathname.includes('/70/') ? 666 : 667, priceMinor: 500 }] })
    }
    if (path.searchParams.get('appids') === '667') return new Response('', { status: 503 })
    return Response.json({ primaryBound: false, ownerships: {} })
  })
  for (const id of [70, 71]) {
    const info = await getBuyingInfo(id, 'cn', new AbortController().signal)
    assert.equal(info.dlc?.length, 1)
    assert.equal(info.partial, id === 71)
    assert.equal(info.bound, false)
    assert.equal(info.count, 0)
  }
})
