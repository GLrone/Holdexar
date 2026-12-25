import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import ts from 'typescript'
import { defineStore, createPinia, setActivePinia } from 'pinia'
import { nextTick, reactive, ref, watch } from 'vue'
import { ownershipApi } from '../src/api/client.ts'

/* ownership store：dataEpoch 纪元推进 → 缓存整批重取（N11 失效通道回归） */

function ownershipStoreWith(api: Record<string, unknown>, dataEpoch: ReturnType<typeof ref<number>>, account: object = { accounts: [] }) {
  ;(globalThis as unknown as { window: unknown }).window = {
    setTimeout: (fn: () => void, ms: number) => setTimeout(fn, ms),
    clearTimeout: (id: number) => clearTimeout(id),
  }
  setActivePinia(createPinia())
  const source = readFileSync(new URL('../src/stores/ownership.ts', import.meta.url), 'utf8')
  const ast = ts.createSourceFile('ownership.ts', source, ts.ScriptTarget.Latest, true)
  const code = ast.statements.filter((s) => !ts.isImportDeclaration(s)).map((s) => s.getText(ast))
    .join('\n').replace(/^export /gm, '')
  const js = ts.transpileModule(code, { compilerOptions: { target: ts.ScriptTarget.Latest } }).outputText
  const factory = new Function(
    'defineStore', 'ref', 'watch', 'ownershipApi', 'useCrawlStatusStore', 'useAccountStore',
    `${js}\nreturn useOwnershipStore()`,
  )
  return factory(defineStore, ref, watch, api, () => reactive({ dataEpoch }), () => account)
}

const infoOf = (type: string) => ({ type, owners: ['S1'] })

async function nextBatch() {
  await nextTick()
  await new Promise(resolve => setTimeout(resolve, 60))
}

test('跨页刷新每批最多 200 款，单批失败不影响其他徽章且能重试', async () => {
  const sizes: number[] = []
  const epoch = ref(0)
  const store = ownershipStoreWith({
    async batch(ids: number[]) {
      sizes.push(ids.length)
      if (epoch.value === 2 && ids[0] === 201) throw new Error('offline')
      return { ownerships: Object.fromEntries(ids.slice(0, 200).map(id => [id, infoOf('owned')])) }
    },
  }, epoch)
  for (let i = 0; i < 3; i++) {
    for (let id = 1; id <= 70; id++) store.ensure(i * 70 + id)
    await nextBatch()
  }
  epoch.value++
  await nextBatch()
  assert.deepEqual(sizes, [70, 70, 70, 200, 10])
  assert.equal(Object.keys(store.map).length, 210)
  epoch.value++
  await nextBatch()
  assert.equal(store.map[200].type, 'owned')
  assert.equal(store.map[210], undefined)
  store.ensure(210)
  await nextBatch()
  assert.equal(store.map[210].type, 'owned')
})

test('数据更新或切换账号时重新读取在途游戏，迟到的响应不能覆盖新归属', async t => {
  const epoch = ref(0)
  const account = reactive({ accounts: [{ steam_id: 'A' }] })
  const store = ownershipStoreWith(ownershipApi, epoch, account)
  const pending: ((value: Response) => void)[] = []
  t.mock.method(globalThis, 'fetch', () => new Promise<Response>(resolve => pending.push(resolve)))
  store.ensure(42)
  await nextBatch()
  epoch.value++
  await nextBatch()
  account.accounts = [{ steam_id: 'B' }]
  await nextBatch()
  assert.equal(pending.length, 3)
  for (const [index, type] of [[2, 'owned'], [1, 'wishlist'], [0, 'family']] as const) {
    pending[index]!(Response.json({ ownerships: { 42: infoOf(type) } }))
    await new Promise(resolve => setImmediate(resolve))
    assert.equal(store.map[42].type, 'owned')
  }
})

test('账号同步后补上原本没有的徽章，账号信息未变时复用结果', async () => {
  const account = reactive({ accounts: [{ steam_id: 'A', game_count: 0 }] })
  let reads = 0
  const store = ownershipStoreWith({
    async batch() {
      reads++
      return { ownerships: account.accounts[0]!.game_count ? { 1: infoOf('owned') } : {} }
    },
  }, ref(0), account)
  store.ensure(1)
  await nextBatch()
  assert.equal(store.map[1], undefined)
  account.accounts = [{ steam_id: 'A', game_count: 0 }]
  await nextBatch()
  assert.equal(reads, 1)
  account.accounts[0]!.game_count++
  await nextBatch()
  assert.equal(store.map[1].type, 'owned')
})

test('ownership.ensure：同帧合并为一次批量拉取', async () => {
  const batches: number[][] = []
  const store = ownershipStoreWith({
    async batch(appids: number[]) {
      batches.push([...appids])
      return { ownerships: Object.fromEntries(appids.map((id) => [id, infoOf('owned')])) }
    },
  }, ref(0))
  store.ensure(1)
  store.ensure(2)
  store.ensure(1)
  await nextBatch()
  assert.deepEqual(batches, [[1, 2]])
  assert.equal(store.map[1]!.type, 'owned')
})

test('ownership.refresh：dataEpoch 推进即清空缓存并按原清单重拉（徽章响应式跟随）', async () => {
  let type = 'wishlist'
  const batches: number[][] = []
  const epoch = ref(0)
  const store = ownershipStoreWith({
    async batch(appids: number[]) {
      batches.push([...appids])
      return { ownerships: Object.fromEntries(appids.map((id) => [id, infoOf(type)])) }
    },
  }, epoch)
  store.ensure(7)
  await nextBatch()
  assert.equal(store.map[7]!.type, 'wishlist')

  type = 'owned' // 账户同步后归属事实变化
  store.ensure(7) // 已缓存：ensure 不再发起
  await nextBatch()
  assert.equal(store.map[7]!.type, 'wishlist', '无失效通道时旧值常驻')

  epoch.value++ // 任务终态推进纪元（job 终态 / 价格轮收尾）
  await nextBatch()
  assert.equal(store.map[7]!.type, 'owned', '纪元推进后徽章拿到新归属')
  assert.deepEqual(batches, [[7], [7]])
})

test('ownership.refresh：空缓存时纪元推进不发起请求', async () => {
  const batches: number[][] = []
  const epoch = ref(0)
  ownershipStoreWith({
    async batch(appids: number[]) {
      batches.push([...appids])
      return { ownerships: {} }
    },
  }, epoch)
  epoch.value++
  await nextBatch()
  assert.deepEqual(batches, [])
})

test('ownership.ensure：超过 500 款时按 LRU 淘汰最老条目，限制单次刷新批次', async () => {
  const epoch = ref(0)
  const sizes: number[] = []
  const store = ownershipStoreWith({
    async batch(ids: number[]) {
      sizes.push(ids.length)
      return { ownerships: Object.fromEntries(ids.map(id => [id, infoOf('owned')])) }
    },
  }, epoch)
  for (let id = 1; id <= 520; id++) store.ensure(id)
  await nextBatch()
  assert.equal(store.map[1], undefined)
  assert.equal(store.map[520].type, 'owned')
  assert.equal(Object.keys(store.map).length, 500)
  sizes.length = 0
  epoch.value++
  await nextBatch()
  assert.deepEqual(sizes, [200, 200, 100])
})
