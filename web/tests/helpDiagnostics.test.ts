import assert from 'node:assert/strict'
import { test } from 'node:test'
import { invalidateGetCache, systemApi } from '../src/api/client.ts'
import { navigationLinks, searchNavigation } from '../src/lib/navSearch.ts'
import { activePageTab, pageTabs } from '../src/stores/pageTabs.ts'
import { diagnosticSummary, readDiagnostics } from '../src/views/settings/diagnostics.ts'
import zh from '../src/locales/zh-CN/settings.ts'
import en from '../src/locales/en/settings.ts'
import zhModes from '../src/locales/zh-CN/proxies.ts'
import enModes from '../src/locales/en/proxies.ts'

const privateText = 'D:\\local\\data https://user:pass@example.org/ 127.0.0.1 token=private'
const snapshot = {
  generated_at: '2026-03-20T10:15:00',
  identity: {
    app_version: '0.4.2', strategy: 'direct_only', pool_available_exits: 0,
    network_hijacked: false, clash_running: false, system_proxy: privateText, data_dir: privateText,
  },
  cycles: { last: null }, job_runs: { items: [{ account: privateText }] },
  write_ledger: { samples: [{ message: privateText }] }, backlog: { missing_pending: false },
  signals: [],
}

test('settings tab, search and section links all reach Help', () => {
  const key = 'settings.tab.help'
  const link = navigationLinks('/settings', 'nav.me', pageTabs['/settings']).find(item => item.key === key)!
  const items = [{ to: link.to, titles: [zh[key], en[key]!], terms: '' }]
  for (const query of ['帮助', '诊断', 'Help', 'diagnostics']) {
    assert.equal(searchNavigation(items, query)[0]?.to, '/settings?s=help')
  }
  for (const section of ['help', 'diagnostics', 'faq']) assert.equal(activePageTab('/settings', section), 'help')
})

test('opening Help reuses shell diagnostics, explicit refresh and network changes invalidate them', async (ctx) => {
  let calls = 0
  ctx.mock.method(globalThis, 'fetch', async (path: string) => {
    assert.equal(path, '/api/v1/system/diagnostics')
    return Response.json({ generated_at: String(++calls) })
  })
  ctx.after(() => invalidateGetCache('/system/diagnostics'))
  const open = () => systemApi.diagnostics({ reuseRecent: true })
  const [shell, first] = await Promise.all([systemApi.diagnostics(), open()])
  assert.equal(first, shell)
  assert.equal(await open(), shell)
  assert.equal(calls, 1)
  assert.equal((await systemApi.diagnostics({ reuseRecent: false })).generated_at, '2')
  assert.equal((await open()).generated_at, '2')
  assert.equal((await systemApi.diagnostics()).generated_at, '3')
  const later = Date.now() + 60_000
  ctx.mock.method(Date, 'now', () => later)
  assert.equal((await open()).generated_at, '4')
})

test('an empty history is distinct from failed checks and changes language without another request', () => {
  const result = readDiagnostics(snapshot)
  assert.deepEqual(result, readDiagnostics({ ...snapshot, identity: { ...snapshot.identity, data_dir: undefined } }))
  assert.equal(result.time, '2026-03-20 10:15:00')
  assert.deepEqual(result.notices, [])
  for (const dict of [{ ...zh, ...zhModes }, { ...en, ...enModes }]) {
    const { text } = diagnosticSummary(result, key => dict[key]!)
    assert.equal(text, [
      'Holdexar',
      dict['settings.help.version'] + ' · 0.4.2',
      dict['settings.help.network'] + ' · ' + dict['proxies.strategy.directOnly.label'],
      dict['settings.help.exits'] + ' · 0',
      dict['settings.help.cycle'] + ' · ' + dict['settings.help.noCycle'],
      dict['settings.help.clear'],
    ].join('\n'))
  }
})

test('only fixed advice and known local destinations are selected by diagnostic signals', () => {
  const signals = ['last_cycle_failed', 'write_lock_wait_high', 'job_runs_failed', 'missing_backlog',
    'proxy_pool_unavailable', 'network_hijacked', privateText, 'constructor'].map(code => ({ code, severity: privateText, text: privateText }))
  const result = readDiagnostics({ ...snapshot, cycles: { last: { status: 'failed' } }, signals })
  assert.deepEqual(result.notices.map(n => n.to), [
    '/crawl#crawl.section.jobs', '/logs', '/proxies#proxies.section.jobruns', '/crawl#crawl.section.start',
    '/proxies#proxies.section.clash', '/proxies#proxies.section.routing', '/logs',
  ])
  assert.equal(result.notices[5].key, 'settings.help.networkDirect')
  const proxy = readDiagnostics({ ...snapshot, identity: { ...snapshot.identity, strategy: 'proxy_first' }, signals })
  assert.equal(proxy.notices[5].key, 'settings.help.networkPaused')
  assert.ok(!JSON.stringify(result).includes('private'))
  assert.doesNotMatch(diagnosticSummary(result, key => key).text, /private|https?|example|constructor|127\.0|\/crawl|\/proxies/)
})

test('errors, malformed fields, addresses and oversized identifiers cannot escape through clipboard values', () => {
  for (const version of [privateText, '127.0.0.1', '1.2.3\n' + privateText, '0.4.2-username', ['1.2.3']]) {
    const result = readDiagnostics({
      ...snapshot, generated_at: privateText, cycles: { error: privateText },
      identity: { ...snapshot.identity, app_version: version, strategy: '__proto__', pool_available_exits: 76561198000000000 },
      job_runs: { error: privateText },
    })
    assert.equal(result.time, '')
    assert.equal(result.notices[0].key, 'settings.help.incomplete')
    const { fields, text } = diagnosticSummary(result, key => key)
    assert.ok(fields.every(([, value]) => value === 'settings.help.unknown'))
    assert.doesNotMatch(text, /private|7656119|127\.0|username|__proto__|settings\.help\.clear/)
  }
})
