import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { createPinia, defineStore, setActivePinia } from 'pinia'
import { computed, nextTick, reactive, ref, watch } from 'vue'
import ts from 'typescript'
import { parse } from '@vue/compiler-sfc'

function store(file: 'ownedLib' | 'familyLib', api: object) {
  setActivePinia(createPinia())
  const account = reactive({ accounts: [{ steam_id: 'A', bound_at: 'first', game_count: 1, wishlist_count: 0 }],
    active: { steam_id: 'A' } })
  const source = readFileSync(new URL(`../src/stores/${file}.ts`, import.meta.url), 'utf8')
  const ast = ts.createSourceFile('store.ts', source, ts.ScriptTarget.Latest, true)
  const code = ast.statements.filter(s => !ts.isImportDeclaration(s)).map(s => s.getText(ast))
    .join('\n').replace(/^export /gm, '')
  const js = ts.transpileModule(code, { compilerOptions: { target: ts.ScriptTarget.ESNext } }).outputText
  const bindings = { defineStore, ref, computed, watch, normalizeAvatarUrl: (v: string) => v,
    useAccountStore: () => account, useI18n: () => ({ t: (k: string) => k }),
    watchPoolApi: api, familyApi: api, message: {} }
  const result = new Function(...Object.keys(bindings), `${js}\nreturn ${file === 'ownedLib' ? 'useOwnedLibStore' : 'useFamilyStore'}()`)(...Object.values(bindings))
  return { account, result }
}

test('后台取数更新账号计数后，已经打开的游戏库自动读取新结果', async () => {
  let reads = 0
  const { account, result } = store('ownedLib', { async ownedLibrary() {
    reads++
    return { accounts: [], games: [{ appid: reads }] }
  } })
  await result.load()
  account.accounts[0]!.game_count = 2
  await nextTick()
  await nextTick()
  assert.equal(reads, 2)
  assert.equal(result.games[0].appid, 2)
})

test('游戏库读取过程中收到多次价格更新，合并成一次最新快照请求', async () => {
  let reads = 0
  let resolveOld!: (value: object) => void
  const { result } = store('ownedLib', { async ownedLibrary() {
    if (++reads === 1) return new Promise(resolve => { resolveOld = resolve })
    return { accounts: [], games: [{ appid: 1, cnPriceFen: 300 }] }
  } })
  const loading = result.load()
  void result.load(true)
  void result.load(true)
  resolveOld({ accounts: [], games: [{ appid: 1, cnPriceFen: null }] })
  await loading
  assert.equal(reads, 2)
  assert.equal(result.games[0].cnPriceFen, 300)
})

test('国区补价只提交当前账号与筛选下跨页的可补游戏，失败后可再次提交', async () => {
  const source = readFileSync(new URL('../src/views/gamelib/tabs/GlOwned.vue', import.meta.url), 'utf8')
  const ast = ts.createSourceFile('owned.ts', parse(source).descriptor.scriptSetup!.content, ts.ScriptTarget.Latest, true)
  const code = ast.statements.filter(s => !ts.isImportDeclaration(s)).map(s => s.getText(ast)).join('\n')
  const js = ts.transpileModule(code, { compilerOptions: { target: ts.ScriptTarget.ESNext } }).outputText
  const games = reactive(Array.from({ length: 51 }, (_, i) => ({
    appid: i + 1, name: i === 49 ? 'Other' : 'Test', needsCnPrice: i === 0 || i >= 48,
    owners: [{ steamid: i === 50 ? 'B' : 'A' }],
  })))
  const requests: unknown[][] = []
  const notices: string[] = []
  const bindings = {
    computed, ref, watch, onMounted() {}, useI18n: () => ({ t: (k: string) => k }), useLocaleFormat() {},
    useOwnedLibStore: () => ({ games }), useCrawlStatusStore: () => ({ running: false }),
    useGameMatches: () => ref(new Set<number>()),
    message: { error: (s: string) => notices.push(s), info: (s: string) => notices.push(s) },
    errorText: (e: Error) => e.message,
    crawlApi: { async run(...args: unknown[]) {
      requests.push(args)
      if (requests.length === 1) throw new Error('busy')
      return { id: 4, count: 2 }
    } },
  }
  const view = new Function(...Object.keys(bindings), `${js}\nreturn { selected, search, fillPrices, page, pageRows }`)(...Object.values(bindings))
  view.selected.value = 'A'
  view.search.value = 'Test'
  await view.fillPrices()
  await view.fillPrices()
  view.page.value = 2
  assert.equal(view.pageRows.value[0].appid, 49)
  games.splice(48)
  await nextTick()
  assert.equal(view.page.value, 1)
  assert.equal(view.pageRows.value.length, 48)
  view.search.value = 'No match'
  await view.fillPrices()
  const expected = ['appids', [1, 49], 'manual', undefined, ['CN']]
  assert.deepEqual(requests, [expected, expected])
  assert.deepEqual(notices, ['busy', 'gamelib.owned.priceStarted'])
})

test('未绑定时不请求家庭库，家庭列表先于账号状态到达时只取一次', async () => {
  const requests: string[] = []
  const { account, result } = store('familyLib', { async library(sid: string) {
    requests.push(sid)
    return { members: [], games: [{ appid: 620 }], memberPlay: {} }
  } })
  account.active = null
  await nextTick()
  await result.load()
  assert.deepEqual(requests, [])
  result.setGroups([{ steamid: 'B', joined: true }])
  account.active = { steam_id: 'B' }
  await nextTick()
  assert.deepEqual(requests, ['B'])
  assert.equal(result.games[0].appid, 620)
  account.active = null
  await nextTick()
  assert.deepEqual(requests, ['B'])
  assert.equal(result.games.length, 0)
})

test('家庭库切号时丢弃旧账号在途响应，并接着读取新账号', async () => {
  const requests: string[] = []
  let resolveOld!: (value: object) => void
  const { result } = store('familyLib', { library(sid: string) {
    requests.push(sid)
    return sid === 'A' ? new Promise(resolve => { resolveOld = resolve })
      : Promise.resolve({ members: [], games: [{ appid: 'B' }], memberPlay: {} })
  } })
  const loading = result.setActiveGroup('A')
  await result.setActiveGroup('B')
  resolveOld({ members: [], games: [{ appid: 'A' }], memberPlay: {} })
  await loading
  assert.deepEqual(requests, ['A', 'B'])
  assert.equal(result.games[0].appid, 'B')
})

test('游戏库、家庭与账单读取不复用旧的请求时间窗缓存', async () => {
  const source = readFileSync(new URL('../src/api/client.ts', import.meta.url), 'utf8')
  const ast = ts.createSourceFile('client.ts', source, ts.ScriptTarget.Latest, true)
  const code = ast.statements.filter(s => !ts.isImportDeclaration(s)).map(s => s.getText(ast))
    .join('\n').replace(/^export /gm, '')
  const js = ts.transpileModule(code, { compilerOptions: { target: ts.ScriptTarget.ESNext } }).outputText
  let revision = 0
  const api = new Function('fetch', `${js}\nreturn { watchPoolApi, familyApi, billsApi }`)(
    async () => Response.json({ revision: ++revision }))
  for (const read of [api.watchPoolApi.ownedLibrary, api.familyApi.library, api.billsApi.listImports]) {
    const first = await read()
    const second = await read()
    assert.notEqual(second.revision, first.revision)
  }
})

test('进入账单页时尚未开始抓取，稍后账号账单落库仍自动刷新页面', async () => {
  const source = readFileSync(new URL('../src/views/bills/Index.vue', import.meta.url), 'utf8')
  const ast = ts.createSourceFile('bills.ts', parse(source).descriptor.scriptSetup!.content, ts.ScriptTarget.Latest, true)
  const statements = ast.statements.filter(s =>
    ts.isVariableStatement(s) && s.declarationList.declarations.some(d => d.name.getText(ast) === 'overviewSeq') ||
    ts.isFunctionDeclaration(s) && s.name?.text === 'loadOverview' ||
    ts.isExpressionStatement(s) && ts.isCallExpression(s.expression) &&
      s.expression.expression.getText(ast) === 'watch' && s.getText(ast).includes('bills_synced_at'))
  assert.equal(statements.length, 3)
  const js = ts.transpileModule(statements.map(s => s.getText(ast)).join('\n'), {
    compilerOptions: { target: ts.ScriptTarget.ESNext },
  }).outputText
  const accountStore = reactive({ accounts: [{ steam_id: 'B', bills_synced_at: null as string | null }],
    active: { steam_id: 'B' } })
  let rows = [{ id: 1, steamId: null as string | null }]
  const overview = ref<{ id: number; steamId: string | null } | null>(null)
  const errors: string[] = []
  let offline = true
  const bindings = { watch, imports: ref([]), activeId: ref<number | null>(null), overview, loading: ref(false), accountStore,
    billsApi: {
      async listImports() {
        if (offline) throw new Error('offline')
        return { imports: rows }
      },
      async overview(id: number) { return rows.find(r => r.id === id) },
    },
    loadError: ref(''), errorText: String, message: { error: (e: string) => errors.push(e) } }
  const actions = new Function(...Object.keys(bindings), `${js}\nreturn {loadOverview}`)(...Object.values(bindings))
  await actions.loadOverview(true)
  assert.match(bindings.loadError.value, /offline/)
  assert.deepEqual(errors, [bindings.loadError.value])
  assert.equal(bindings.loading.value, false)
  offline = false
  await actions.loadOverview(true)
  assert.equal(bindings.loadError.value, '')
  assert.equal(overview.value?.id, 1)
  rows = [{ id: 2, steamId: 'B' }, ...rows]
  accountStore.accounts[0]!.bills_synced_at = 'completed'
  await new Promise(setImmediate)
  assert.equal(overview.value?.id, 2)
  assert.equal(overview.value?.steamId, 'B')
  const stale = actions.loadOverview(true, 2)
  await actions.loadOverview(true, 1)
  await stale
  assert.equal(overview.value?.id, 1)
})
