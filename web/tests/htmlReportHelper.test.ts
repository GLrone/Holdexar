import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import { runInNewContext } from 'node:vm'

const script = readFileSync(new URL('../public/userscript/steamhl-helper.user.js', import.meta.url), 'utf8')

class StubDOMParser {
  parseFromString(html: string) {
    return {
      getElementById(id: string) {
        const re = new RegExp(`id="${id}"[^>]*`, 'i')
        const tag = html.match(re)?.[0]
        if (!tag) return null
        return {
          getAttribute(name: string) {
            const m = tag.match(new RegExp(`${name}="([^"]*)"`, 'i'))
            return m ? m[1].replace(/&quot;/g, '"').replace(/&amp;/g, '&') : null
          },
        }
      },
    }
  }
}

function setup(report = true, options: { values?: Record<string, unknown>; cookies?: Record<string, string>; respond?: (url: string) => any } = {}) {
  const win = new EventTarget()
  const requests: string[] = []
  const key = '1'.repeat(32)
  const values = new Map<string, unknown>([['steam_api_key', key], ['exchange_rates_ts', Date.now()]])
  for (const [k, v] of Object.entries(options.values || {})) values.set(k, v)
  let ready = false
  win.addEventListener('STEAM_HELPER_READY', () => { ready = true })
  let init: any
  let familyUpdate: any
  win.addEventListener('STEAM_DATA_INIT', (e) => { init = (e as CustomEvent).detail })
  win.addEventListener('STEAM_FAMILY_GROUP_UPDATED', (e) => { familyUpdate = (e as CustomEvent).detail })
  let listenerSeq = 0
  runInNewContext(script, {
    window: win, CustomEvent, URL, atob, BigInt, DOMParser: StubDOMParser,
    crypto: { randomUUID: () => 'test-uuid-1' },
    console: { log() {}, error() {}, warn() {} },
    document: { getElementById: () => report, readyState: 'complete' },
    location: { protocol: 'file:', hostname: '' },
    setInterval() {}, setTimeout: (fn: () => void, ms?: number) => { if (!ms || ms < 1000) fn(); return 1 }, clearTimeout() {},
    GM_registerMenuCommand() {},
    GM_addValueChangeListener: () => ++listenerSeq,
    GM_removeValueChangeListener() {},
    GM_getValue: (k: string, d: unknown) => values.get(k) ?? d,
    GM_setValue: (k: string, v: unknown) => values.set(k, v),
    GM_cookie: options.cookies ? {
      list: (details: { url?: string; name?: string }, cb: (cookies: any[], err?: any) => void) => {
        const val = options.cookies?.[details.url || '']
        cb(val ? [{ name: details.name, value: val }] : [], null)
      },
    } : undefined,
    GM_xmlhttpRequest: (req: any) => {
      requests.push(req.url)
      const custom = options.respond?.(req.url)
      if (custom !== undefined) {
        const body = typeof custom.body === 'string' ? custom.body : JSON.stringify(custom.body ?? {})
        req.onload({ status: custom.status ?? 200, responseText: body })
        return
      }
      const data = req.url.includes('/search/results') ? { items: [{ logo: '/apps/42/image' }, { logo: '/apps/7/image' }] } : {}
      req.onload({ status: req.url.includes('/addtocart') ? 503 : 200, responseText: JSON.stringify(data) })
    },
  })
  win.dispatchEvent(new Event('load'))
  function send(request: string, response: string, detail = {}) {
    let result: any
    win.addEventListener(response, (e) => { result = (e as CustomEvent).detail }, { once: true })
    win.dispatchEvent(new CustomEvent(request, { detail }))
    return result
  }
  return { ready, init, get familyUpdate() { return familyUpdate }, key, requests, send, values }
}

test('only a report receives Steam state and the API key stays inside the helper', () => {
  const { init, key } = setup()
  assert.equal(init?.hasApiKey, true)
  assert.ok(!JSON.stringify(init).includes(key))
  assert.equal(setup(false).init, undefined)
})

test('report requests preserve Steam rank and cart failure without accepting malformed IDs', () => {
  const { requests, send } = setup()
  assert.deepEqual(Array.from(send('STEAM_FETCH_TOP100', 'STEAM_TOP100_RESPONSE').appIds), [42, 7])
  const add = (subids: string) => send('STEAM_ADD_TO_CART_REQUEST', 'STEAM_ADD_TO_CART_RESPONSE', { subids })
  assert.equal(add('2,3').success, false)
  const count = requests.length
  add('7&other=1')
  assert.equal(requests.length, count)
})

test('Steam sync correlates requests and isolates package lists by account', () => {
  const { send } = setup()
  const steamId = '76561197960265729'
  send('SAVE_PACKAGE_DATA', 'unused', { steamId, data: [77] })
  const load = (id: string) => Array.from(send('LOAD_PACKAGE_DATA', 'PACKAGE_DATA_LOADED', { steamId: id }).data)
  assert.deepEqual(load(steamId), [77])
  assert.deepEqual(load('76561197960265730'), [])
  const r = send('AUTO_SYNC_USERDATA_REQUEST', 'AUTO_SYNC_USERDATA_RESPONSE', { reqId: 'sync_1' })
  assert.equal(r.reqId, 'sync_1')
  const summary = send('STEAM_API_FETCH', 'STEAM_API_RESPONSE', {
    steamIds: steamId + ',76561197960265730', type: 'summary', reqId: 'summary_3',
  })
  assert.equal(summary.reqId, 'summary_3')
})

test('logged-in Steam family group is read via ajaxgetasyncconfig + GetPlayerLinkDetails and auto-fills once', async () => {
  const mainId = '76561198000000001'
  const familyId = '76561198000000002'
  const jwtPayload = Buffer.from(JSON.stringify({ sub: mainId })).toString('base64url')
  const jwtToken = `eyJhbGciOiJFZERTQSJ9.${jwtPayload}.sig`
  const shaAvatar = 'a1b2c3d4e5f60718293a4b5c6d7e8f9012345678'
  const shaAvatarB64 = Buffer.from(shaAvatar, 'hex').toString('base64')
  const respond = (url: string) => {
    if (url.includes('/account/familymanagement')) {
      return { body: `<div id="application_config" data-userinfo="{&quot;steamid&quot;:&quot;${mainId}&quot;,&quot;country_code&quot;:&quot;CN&quot;}"></div>` }
    }
    if (url.includes('/chat/clientjstoken')) return { body: { logged_in: true, steamid: mainId, accountid: 1, account_name: 'Me' } }
    if (url.includes('/pointssummary/ajaxgetasyncconfig')) return { body: { success: 1, data: { webapi_token: jwtToken } } }
    if (url.includes('GetFamilyGroupForUser')) {
      return { body: { response: { family_groupid: 'g1', family_group: { name: 'Our Family', members: [{ steamid: mainId, role: 1 }, { steamid: familyId, role: 2 }] } } } }
    }
    if (url.includes('GetPlayerLinkDetails')) {
      return {
        body: {
          response: {
            accounts: [
              { public_data: { steamid: mainId, persona_name: 'Me', avatar: 'https://avatars.akamai.steamstatic.com/me_medium.jpg' } },
              { public_data: { steamid: familyId, persona_name: 'Wife', sha_digest_avatar: shaAvatarB64 } },
            ],
          },
        },
      }
    }
    return undefined
  }
  const first = setup(true, { values: { steam_api_key: '' }, respond })
  assert.equal(first.ready, true)
  assert.equal(first.init?.familyGroup, null)
  await new Promise(resolve => setImmediate(resolve))
  const fresh = first.familyUpdate?.familyGroup
  assert.equal(fresh?.groupid, 'g1')
  assert.equal(fresh.loggedInSteamId, mainId)
  assert.equal(fresh.members.length, 2)
  assert.equal(fresh.members[0].avatar, 'https://avatars.fastly.steamstatic.com/me_full.jpg')
  assert.equal(fresh.members[1].avatar, `https://avatars.fastly.steamstatic.com/${shaAvatar}_full.jpg`)
  assert.deepEqual(Array.from(fresh.fill, (m: any) => [m.steamid, m.name]), [[mainId, 'Me'], [familyId, 'Wife']])
  assert.equal(first.requests.some((u) => u.includes('GetPlayerLinkDetails') && u.includes('access_token=')), true)
  assert.equal(first.requests.some((u) => u.includes('GetPlayerSummaries')), false)

  // Compatibility: steam_friend_codes is auto-filled for both Holdexar & legacy HTML reports
  const storedCodes = first.values.get('steam_friend_codes') as any[]
  assert.deepEqual(Array.from(storedCodes, (f) => f.id), [mainId, familyId])

  const cache = first.values.get('steam_family_group')
  const seen = first.values.get('steam_family_seen')
  assert.deepEqual(Array.from((seen as Record<string, string[]>)[mainId]).sort(), [mainId, familyId].sort())

  // Second open: already seen, does not re-fill deleted members automatically
  const second = setup(true, {
    values: { steam_api_key: '', steam_family_group: cache, steam_family_seen: seen, steam_friend_codes: [storedCodes[0]] },
    cookies: { 'https://store.steampowered.com/': `${mainId}%7C%7C${jwtToken}` },
    respond,
  })
  assert.equal(second.init?.familyGroup?.groupid, 'g1')
  assert.deepEqual(Array.from(second.init.familyGroup.fill), [])
  assert.equal(second.init.familyGroup.members.length, 2)

  // Manual refresh request forces re-fill of missing family members
  const manual = second.send('STEAM_FAMILY_REFRESH_REQUEST', 'STEAM_FAMILY_GROUP_UPDATED', { force: true })
  await new Promise(resolve => setImmediate(resolve))
  const manualResult = manual ?? second.familyUpdate
  assert.equal(manualResult.manual, true)
  assert.equal(manualResult.force, true)
  assert.equal(manualResult.familyGroup.members.length, 2)
  assert.deepEqual(Array.from(second.values.get('steam_friend_codes') as any[], (f) => f.id), [mainId, familyId])

  // If store ajaxgetasyncconfig fails, community /my/edit/info data-loyalty_webapi_token fallback succeeds
  const fallback = setup(true, {
    values: { steam_api_key: '' },
    respond: (url: string) => {
      if (url.includes('steamcommunity.com/my/edit/info')) {
        return { body: `<div id="application_config" data-loyalty_webapi_token="&quot;${jwtToken}&quot;"></div>` }
      }
      if (url.includes('store.steampowered.com/')) return { status: 502, body: '' }
      return respond(url)
    },
  })
  await new Promise(resolve => setImmediate(resolve))
  assert.equal(fallback.familyUpdate?.familyGroup?.groupid, 'g1')
  assert.equal(fallback.requests.some((u) => u.includes('steamcommunity.com/my/edit/info')), true)

  // GM_cookie fast path works even when store.steampowered.com & steamcommunity.com pages are completely unreachable
  const byCookie = setup(true, {
    values: { steam_api_key: '' },
    cookies: { 'https://store.steampowered.com/': `${mainId}%7C%7C${jwtToken}` },
    respond: (url: string) => {
      if (url.includes('store.steampowered.com/') || url.includes('steamcommunity.com/my/edit/info')) {
        return { status: 502, body: '' }
      }
      return respond(url)
    },
  })
  await new Promise(resolve => setImmediate(resolve))
  assert.equal(byCookie.familyUpdate?.familyGroup?.groupid, 'g1')
  assert.equal(byCookie.requests.some((u) => u.includes('store.steampowered.com')), false)
})

test('manual family lookup distinguishes service failure, missing details and no group', async () => {
  const mainId = '76561198000000001'
  const jwtPayload = Buffer.from(JSON.stringify({ sub: mainId })).toString('base64url')
  const jwtToken = `eyJhbGciOiJFZERTQSJ9.${jwtPayload}.sig`
  for (const [status, response, code] of [
    [503, {}, 'API_HTTP_503'],
    [200, { family_groupid: '12' }, 'API_MEMBERS_MISSING'],
    [200, { family_groupid: '0' }, undefined],
  ] as const) {
    const helper = setup(true, {
      cookies: { 'https://store.steampowered.com/': `${mainId}%7C%7C${jwtToken}` },
      respond(url) {
        if (url.includes('/account/familymanagement')) {
          return { body: `<div id="application_config" data-userinfo="{&quot;steamid&quot;:&quot;${mainId}&quot;,&quot;country_code&quot;:&quot;CN&quot;}"></div>` }
        }
        if (url.includes('ajaxgetasyncconfig')) return { body: { data: { webapi_token: jwtToken } } }
        if (url.includes('GetFamilyGroupForUser')) return { status, body: { response } }
      },
    })
    helper.send('STEAM_FAMILY_REFRESH_REQUEST', 'STEAM_FAMILY_GROUP_UPDATED')
    await new Promise(resolve => setImmediate(resolve))
    if (!code) {
      assert.equal(helper.familyUpdate?.manual, true)
      assert.equal(helper.familyUpdate?.error, undefined)
      assert.equal(helper.familyUpdate.familyGroup.members.length, 0)
    } else {
      assert.ok(helper.values.get('steam_family_request'), `expected fallback bridge request for ${code}`)
    }
  }
})
