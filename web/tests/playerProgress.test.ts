import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { createPinia, defineStore, setActivePinia } from 'pinia'
import { computed, ref } from 'vue'
import ts from 'typescript'

function setup(name: 'achievements' | 'billsSync', api: object) {
  setActivePinia(createPinia())
  const source = readFileSync(new URL(`../src/stores/${name}.ts`, import.meta.url), 'utf8')
  const ast = ts.createSourceFile('store.ts', source, ts.ScriptTarget.Latest, true)
  const code = ast.statements.filter(s => !ts.isImportDeclaration(s))
    .map(s => s.getText(ast)).join('\n').replace(/^export /gm, '')
  const js = ts.transpileModule(code, { compilerOptions: { target: ts.ScriptTarget.ESNext } }).outputText
  const notices: string[] = []
  const tasks = new Map<string, (number | null | undefined)>()
  const timers = new Map<number, () => void>()
  let slot = 0
  const clock = {
    setTimeout(cb: () => void) { timers.set(++slot, cb); return slot },
    clearTimeout(id: number) { timers.delete(id) },
  }
  const tick = async () => {
    assert.equal(timers.size, 1)
    const cb = [...timers.values()][0]!
    timers.clear()
    cb()
    await new Promise(setImmediate)
  }
  const note = (msg: string) => notices.push(msg)
  const bindings = {
    defineStore, ref, computed, ...clock, window: clock,
    achievementsApi: api, billsApi: api, ApiError: Error, errorText: String,
    useGameMatches: () => ref(new Set()), readSnapshot: () => null, writeSnapshot() {},
    invalidateGetCache() {}, useI18n: () => ({ t: (key: string) => key }),
    message: { success: note, info: note, warning: note, error: note },
    beginTask: (key: string) => tasks.set(key, null),
    updateTask: (key: string, _: string, percent?: number) => tasks.set(key, percent),
    endTask: (key: string) => tasks.delete(key),
  }
  const factory = name === 'achievements' ? 'useAchievementsStore' : 'useBillsSyncStore'
  const store = new Function(...Object.keys(bindings), `${js}\nreturn ${factory}()`)(...Object.values(bindings))
  return { store, notices, tasks, timers, tick }
}

test('成就同步切换账号后仍按原任务收场，当前页面不显示其他账号的进度', async () => {
  let reads = 0
  const { store, notices, tasks, timers, tick } = setup('achievements', {
    sync: async () => ({ running: true, steamid: 'A', total: 4, done: 1 }),
    syncStatus: async () => {
      if (!reads++) throw new Error('offline')
      return { running: false, steamid: 'A', ok: true }
    },
    summary: async () => ({ steamid: 'B' }), games: async () => ({ games: [] }),
  })
  await store.startSync()
  assert.equal(tasks.get('achievements-sync'), 25)
  await store.setAccount('B')
  assert.equal(store.activeSync, null)
  await tick()
  assert.equal(tasks.size, 1)
  await tick()
  assert.equal(store.summary.steamid, 'B')
  assert.deepEqual(notices, ['achievements.sync.completed'])
  assert.equal(tasks.size + timers.size, 0)
})

test('成就启动冲突时只接入正在运行的同步，不重放上一轮成功', async () => {
  for (const running of [false, true]) {
    const { store, notices, tasks, timers } = setup('achievements', {
      sync: async () => { throw Object.assign(new Error('conflict'), { status: 409 }) },
      syncStatus: async () => ({ running, ok: !running }),
    })
    await store.startSync()
    assert.deepEqual(notices, running ? [] : ['achievements.sync.failed'])
    assert.equal(tasks.size, Number(running))
    assert.equal(timers.size, Number(running))
  }
})

test('成就首次读取失败后能重试，旧异常不覆盖后续结果', async () => {
  let reads = 0
  const { store } = setup('achievements', {
    summary: async () => {
      if (!reads++) throw new Error('offline')
      return { steamid: 'A' }
    },
    games: async () => ({ games: [] }),
  })
  await store.load()
  assert.match(store.error, /offline/)
  assert.equal(store.loading, false)
  await store.load(true)
  assert.equal(store.error, '')
  assert.equal(store.summary.steamid, 'A')
  const view = readFileSync(new URL('../src/views/achievements/Index.vue', import.meta.url), 'utf8')
  const retry = view.indexOf('@click="store.load(true)"')
  assert.ok(retry > 0 && retry < view.indexOf('v-else-if="store.summary"'))
})

test('账单收到忙碌响应后继续跟进，不把已受理或失败当成完成', async () => {
  let reads = 0
  const { store, notices, tasks, timers, tick } = setup('billsSync', {
    syncBills: async () => ({ status: 'busy' }),
    syncStatus: async () => reads++ ? { running: false, error: 'offline' } : { running: true, stage: 'history' },
  })
  await store.syncNow()
  assert.equal(tasks.size, 1)
  assert.deepEqual(notices, [])
  await tick()
  assert.deepEqual(notices, ['offline'])
  assert.equal(tasks.size + timers.size, 0)
})

test('账单同步历史快照不重复弹出，重新接入进行中的任务可看到结果', async () => {
  const snapshots = [{ running: false, ok: true }, { running: true }, { running: false, ok: true }]
  const { store, notices, tasks, tick } = setup('billsSync', { syncStatus: async () => snapshots.shift() })
  await store.attach()
  assert.equal(notices.length, 0)
  await store.attach()
  assert.equal(tasks.size, 1)
  await tick()
  assert.deepEqual(notices, ['bills.sync.finished'])
  assert.equal(tasks.size, 0)
})
