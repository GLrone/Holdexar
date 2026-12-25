import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'

import { ApiError, ensureSessionOnce, invalidateGetCache, request } from '../src/api/client.ts'

test('AccessUnlock cancelRecovery passes recToken and App guards /unlock and cleans timers', () => {
  const unlockSrc = readFileSync(new URL('../src/views/AccessUnlock.vue', import.meta.url), 'utf8')
  assert.match(unlockSrc, /await recoveryCancel\(token\)/)
  assert.doesNotMatch(unlockSrc, /await recoveryCancel\(\)/)

  const appSrc = readFileSync(new URL('../src/App.vue', import.meta.url), 'utf8')
  assert.match(appSrc, /defineAsyncComponent\(\(\) => import\('@\/mobile\/MobileShell\.vue'\)\)/)
  assert.match(appSrc, /if \(shellRuntimeStarted \|\| isUnlockPath\(\)\) return/)
  assert.match(appSrc, /window\.clearInterval\(walletPollTimer\)/)
  assert.match(appSrc, /document\.removeEventListener\('click', onDocClickClose\)/)
  assert.match(
    appSrc,
    /ensureSessionOnce\(\)\s*\.then\(\(\)\s*=>\s*(?:crawl\.start\(\)|\{[^{}]*\bcrawl\.start\(\))/,
  )

  const mainSrc = readFileSync(new URL('../src/main.ts', import.meta.url), 'utf8')
  assert.match(mainSrc, /isUnlockRoute \? Promise\.resolve\(\) : ensureSessionOnce\(\)/)
  assert.ok(mainSrc.indexOf('ensureSessionOnce()') < mainSrc.indexOf("app.mount('#app')"))
  assert.doesNotMatch(mainSrc, /from 'element-plus'/)
})

test('ensureSessionOnce deduplicates concurrent settings probe and warms GET cache', async () => {
  const original = globalThis.fetch
  let settingsCalls = 0
  globalThis.fetch = async (url) => {
    if (String(url) === '/api/v1/settings') {
      settingsCalls++
      return new Response(JSON.stringify({ theme: 'dark', auto_price: true }), {
        status: 200,
        headers: { 'content-type': 'application/json' },
      })
    }
    throw new Error(`unexpected fetch: ${String(url)}`)
  }
  try {
    invalidateGetCache('/settings')
    const [, , cached] = await Promise.all([
      ensureSessionOnce(), ensureSessionOnce(), request<{ theme: string }>('GET', '/settings'),
    ])
    assert.equal(settingsCalls, 1)
    assert.equal(cached.theme, 'dark')
  } finally {
    invalidateGetCache('/settings')
    globalThis.fetch = original
  }
})

test('request passes abort signal and maps TimeoutError to ApiError 408', async () => {
  const original = globalThis.fetch
  let sawSignal = false
  globalThis.fetch = async (_url, init) => {
    sawSignal = init?.signal instanceof AbortSignal
    throw new DOMException('timed out', 'TimeoutError')
  }
  try {
    await assert.rejects(
      () => request('GET', '/rates', undefined, { noCache: true, timeoutMs: 25 }),
      (err: unknown) => err instanceof ApiError && err.status === 408,
    )
    assert.equal(sawSignal, true)
  } finally {
    globalThis.fetch = original
  }
})

test('logs page orders HTTP replay before SSE stream with dedup and proxies load uses Promise.all without mount refresh storm', () => {
  const logsSrc = readFileSync(new URL('../src/views/logs/Index.vue', import.meta.url), 'utf8')
  assert.match(logsSrc, /await load\(\)\s*\r?\n\s*startStream\(\)/)
  assert.match(logsSrc, /armReplayDedup\(\)/)

  const proxiesSrc = readFileSync(new URL('../src/views/proxies/Index.vue', import.meta.url), 'utf8')
  assert.match(proxiesSrc, /Promise\.all\(\[\s*\r?\n\s*proxiesApi\.list\(\),\s*\r?\n\s*proxiesApi\.events\(80\),\s*\r?\n\s*proxiesApi\.clashStatus\(\)/)
  assert.doesNotMatch(proxiesSrc, /refreshTrafficQuiet/)
  assert.doesNotMatch(proxiesSrc, /element-plus/)
})
