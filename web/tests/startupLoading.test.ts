import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { parse } from '@vue/compiler-sfc'
import { nextTick, reactive, ref, watch } from 'vue'
import { ensureSessionOnce, request } from '../src/api/client.ts'

const source = readFileSync(new URL('../src/App.vue', import.meta.url), 'utf8')
const script = parse(source).descriptor.scriptSetup!.content

test('root startup does not prefetch the achievements page', () => {
  assert.doesNotMatch(script, /import\(['"]\.\/views\/achievements\/Index.vue['"]\)/)
})

test('first tour follows readiness and settings without a timer or a second opening', async () => {
  const start = script.indexOf('watch(', script.indexOf('const tour = useTourStore()'))
  const install = new Function('watch', 'tour', 'settingsStore', 'isBareRoute', 'isMobileShell', 'isLocalOnboardingDismissed',
    'return ' + script.slice(start, script.indexOf('\n)', start) + 2))
  let opens = 0
  let dismissed = false
  const tour = reactive({ startupReady: false, show() { opens++ } })
  const settings = reactive({ onboardingDone: false })
  const bare = ref(true), mobile = ref(true)
  const stop = install(watch, tour, settings, bare, mobile, () => dismissed)
  try {
    tour.startupReady = true
    await nextTick()
    bare.value = false
    await nextTick()
    settings.onboardingDone = true
    mobile.value = false
    await nextTick()
    assert.equal(opens, 0)
    settings.onboardingDone = false
    await nextTick()
    assert.equal(opens, 1)
    dismissed = true
    mobile.value = true
    await nextTick()
    mobile.value = false
    await nextTick()
    assert.equal(opens, 1)
  } finally {
    stop()
  }
})

test('first page requests wait for the shared session before sending in parallel', async () => {
  const original = globalThis.fetch
  const calls: string[] = []
  const ready = Promise.withResolvers<Response>()
  globalThis.fetch = async url => {
    calls.push(String(url))
    if (String(url).endsWith('/settings')) return new Response(null, { status: 401 })
    if (String(url).endsWith('/session/dev')) return ready.promise
    return Response.json({ ok: true })
  }
  try {
    const startup = ensureSessionOnce()
    const page = Promise.all([request('GET', '/account'), request('GET', '/inbox')])
    await Promise.resolve()
    assert.deepEqual(calls, ['/api/v1/settings', '/api/v1/session/dev'])
    ready.resolve(Response.json({ ok: true }))
    await startup
    assert.deepEqual(await page, [{ ok: true }, { ok: true }])
    assert.deepEqual(calls.slice(2), ['/api/v1/account', '/api/v1/inbox'])
  } finally {
    globalThis.fetch = original
  }
})

test('expired sessions preserve the selected page section on return', async () => {
  const { window, fetch } = globalThis
  const target = '/crawl#crawl.section.historyTasks'
  const redirects: string[] = []
  const location = { pathname: '/crawl', search: '', hash: '#crawl.section.historyTasks', assign: (url: string) => redirects.push(url) }
  globalThis.window = { location } as unknown as typeof window
  globalThis.fetch = async () => new Response(null, { status: 401 })
  try {
    await assert.rejects(request('GET', '/history/tasks', undefined, { noCache: true }))
    assert.deepEqual(redirects, [`/unlock?next=${encodeURIComponent(target)}`])
  } finally {
    globalThis.window = window
    globalThis.fetch = fetch
  }
})
