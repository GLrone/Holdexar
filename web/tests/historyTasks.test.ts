import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { afterEach, beforeEach, test } from 'node:test'
import { createPinia, defineStore, setActivePinia } from 'pinia'
import { ref } from 'vue'
import ts from 'typescript'

import type { HistoryTaskItem } from '../src/api/client.ts'
import { activityManager } from '../src/components/ui/activity/activityManager.ts'
import { beginTask, endTask, updateTask } from '../src/components/ui/island.ts'

function taskItem(over: Partial<HistoryTaskItem> & { id: number; state: string }): HistoryTaskItem {
  return {
    kind: 'history',
    automatic: true,
    priority: 0,
    appCount: 10,
    rowsStored: 0,
    retries: 0,
    lastError: '',
    createdAt: '2026-11-24T00:00:00Z',
    updatedAt: '2026-11-24T00:00:00Z',
    finishedAt: '',
    ...over,
  }
}

function createStore(itemsQueue: Array<HistoryTaskItem[] | Error | Promise<HistoryTaskItem[]>>) {
  setActivePinia(createPinia())
  const source = readFileSync(new URL('../src/stores/historyTasks.ts', import.meta.url), 'utf8')
  const ast = ts.createSourceFile('historyTasks.ts', source, ts.ScriptTarget.Latest, true)
  const code = ast.statements
    .filter((s) => !ts.isImportDeclaration(s))
    .map((s) => s.getText(ast))
    .join('\n')
    .replace(/^export /gm, '')
  const js = ts.transpileModule(code, { compilerOptions: { target: ts.ScriptTarget.ESNext } }).outputText

  const toasts: Array<{ kind: 'success' | 'error' | 'info'; text: string }> = []
  const updateCalls: Array<{ key: string; text: string; percent?: number | null }> = []
  let idx = 0
  let automaticEnabled = true

  const bindings = {
    defineStore,
    ref,
    invalidateGetCache: () => {},
    errorText: String,
    gamesApi: {
      async setHistoryAutomatic(enabled: boolean) {
        automaticEnabled = enabled
        return { automaticEnabled }
      },
      async historyTasks() {
        const next = await itemsQueue[Math.min(idx++, itemsQueue.length - 1)]
        if (next instanceof Error) throw next
        return { items: next ?? [], automaticEnabled, providerAvailable: true }
      },
    },
    activityManager,
    beginTask,
    endTask,
    updateTask(key: string, text: string, percent?: number | null) {
      updateCalls.push({ key, text, percent })
      updateTask(key, text, percent)
    },
    message: {
      info: (text: string) => toasts.push({ kind: 'info', text }),
      success: (text: string) => toasts.push({ kind: 'success', text }),
      error: (text: string) => toasts.push({ kind: 'error', text }),
    },
    useI18n: () => ({
      t: (key: string, params?: Record<string, string | number>) =>
        params ? `${key}:${JSON.stringify(params)}` : key,
    }),
  }

  const store = new Function(...Object.keys(bindings), `${js}\nreturn useHistoryTasksStore()`)(
    ...Object.values(bindings),
  ) as {
    tasks: HistoryTaskItem[]
    automatic: boolean
    loadFailed: boolean
    setAutomatic: (on: boolean) => Promise<void>
    stateText: (task: HistoryTaskItem) => string
    reason: (task: HistoryTaskItem) => string
    poll: () => Promise<void>
    start: () => void
    stop: () => void
    seenDone: Set<number>
  }

  return { store, toasts, updateCalls, reads: () => idx }
}

beforeEach(() => activityManager.clear())
afterEach(() => activityManager.clear())

test('慢读取跨过多个定时刷新仍然生效，下一次定时读取正常启动', async () => {
  const reply = Promise.withResolvers<HistoryTaskItem[]>()
  const { store, reads } = createStore([reply.promise, []])
  const original = globalThis.window
  let tick!: () => void
  globalThis.window = { setInterval(fn: () => void) { tick = fn; return 1 } } as unknown as Window & typeof globalThis
  try {
    store.start()
    tick()
    tick()
    assert.equal(reads(), 1)
    reply.resolve([taskItem({ id: 9, state: 'running' })])
    await new Promise(resolve => setImmediate(resolve))
    assert.equal(store.tasks[0].id, 9)
    tick()
    assert.equal(reads(), 2)
    await new Promise(resolve => setImmediate(resolve))
    assert.equal(store.tasks.length, 0)
  } finally {
    store.stop()
    globalThis.window = original
  }
})

test('syncIsland：活跃任务同步到状态胶囊且进度传 null，无活跃任务时清理', async () => {
  const { store, toasts, updateCalls } = createStore([
    [
      taskItem({ id: 1, state: 'running', rowsStored: 12 }),
      taskItem({ id: 2, state: 'retry_pending', rowsStored: 8 }),
    ],
    [],
  ])

  await store.poll()
  const activity = activityManager.get('task:history-collection')
  assert.ok(activity, '应注册状态胶囊任务')
  assert.equal(activity!.status, 'running')
  assert.equal(activity!.progress, null)
  assert.equal(activity!.title, 'historyTasks.islandRunning:{"count":1}')
  assert.equal(activity!.to, '/crawl#crawl.section.historyTasks')
  assert.equal(updateCalls.length, 1)
  assert.equal(updateCalls[0]!.percent, null)
  assert.deepEqual(toasts, [])

  await store.poll()
  assert.equal(activityManager.get('task:history-collection'), undefined)
})

test('首次轮询预填 seenDone 抑制历史完成/失败弹窗，后续转终态时正常弹窗且不重复', async () => {
  const { store, toasts } = createStore([
    [
      taskItem({ id: 1, state: 'completed', rowsStored: 50 }),
      taskItem({ id: 2, state: 'failed', lastError: 'old error' }),
      taskItem({ id: 3, state: 'running', rowsStored: 5 }),
    ],
    [
      taskItem({ id: 1, state: 'completed', rowsStored: 50 }),
      taskItem({ id: 2, state: 'failed', lastError: 'old error' }),
      taskItem({ id: 3, state: 'completed', rowsStored: 88 }),
      taskItem({ id: 4, state: 'failed', lastError: 'timeout' }),
      taskItem({ id: 5, state: 'completed', rowsStored: 0 }),
    ],
    [
      taskItem({ id: 3, state: 'completed', rowsStored: 88 }),
      taskItem({ id: 4, state: 'failed', lastError: 'timeout' }),
    ],
  ])

  await store.poll()
  assert.deepEqual(toasts, [], '首次加载不得重放历史任务弹窗')
  assert.ok(store.seenDone.has(1))
  assert.ok(store.seenDone.has(2))
  assert.ok(!store.seenDone.has(3))
  assert.ok(activityManager.get('task:history-collection'), '首次加载仍应恢复进行中任务岛面状态')

  await store.poll()
  assert.deepEqual(toasts, [
    { kind: 'success', text: 'historyTasks.done:{"rows":88}' },
    { kind: 'error', text: 'historyTasks.failed' },
    { kind: 'info', text: 'historyTasks.noNew' },
  ])
  assert.equal(activityManager.get('task:history-collection'), undefined)

  await store.poll()
  assert.equal(toasts.length, 3, '同一终态任务不得重复弹窗')
})

test('pausing from the island leaves explicit collection available and does not resume after a read', async () => {
  const auto = taskItem({ id: 7, state: 'running' })
  const manual = taskItem({ id: 8, state: 'pending', automatic: false, appid: 10 })
  const { store } = createStore([[auto], [auto, manual], [auto], [auto]])
  await store.poll()
  activityManager.get('task:history-collection')!.cancel!()
  await new Promise(resolve => setImmediate(resolve))
  assert.equal(store.automatic, false)
  assert.equal(store.stateText(auto), 'historyTasks.paused')
  assert.equal(activityManager.get('task:history-collection')?.title, 'historyTasks.waiting')
  assert.equal(activityManager.get('task:history-collection')?.cancel, null)
  await store.poll()
  assert.equal(activityManager.get('task:history-collection'), undefined)
  await store.setAutomatic(true)
  assert.equal(store.automatic, true)
  assert.ok(activityManager.get('task:history-collection'))
  store.stop()
})

test('history results distinguish additions, unchanged data, retry and network errors', async () => {
  const retry = taskItem({ id: 1, state: 'retry_pending', lastError: 'PARTIAL:network' })
  const same = taskItem({ id: 1, state: 'completed', rowsStored: 98, rowsAdded: 0 })
  const added = taskItem({ id: 2, state: 'completed', rowsStored: 300, rowsAdded: 4 })
  const { store, toasts } = createStore([[retry], new Error('offline'), [same, added]])
  await store.poll()
  assert.equal(store.stateText(retry), 'crawl.history.state.partial')
  assert.equal(store.reason({ ...retry, lastError: 'FAILED:http403' }), 'historyTasks.forbidden')
  await store.poll()
  assert.equal(store.loadFailed, true)
  await store.poll()
  assert.equal(store.loadFailed, false)
  assert.equal(store.stateText(same), 'historyTasks.empty')
  assert.deepEqual(toasts, [
    { kind: 'info', text: 'historyTasks.noNew' },
    { kind: 'success', text: 'historyTasks.added:{"rows":4}' },
  ])
  store.stop()
})

test('首次轮询请求失败时不提前置位 initialized，恢复后首包历史终态仍被抑制', async () => {
  const { store, toasts } = createStore([
    new Error('network glitch'),
    [
      taskItem({ id: 10, state: 'completed', rowsStored: 30 }),
      taskItem({ id: 11, state: 'failed', lastError: 'old' }),
    ],
    [
      taskItem({ id: 10, state: 'completed', rowsStored: 30 }),
      taskItem({ id: 12, state: 'completed', rowsStored: 15 }),
    ],
  ])

  await store.poll()
  assert.deepEqual(toasts, [])

  await store.poll()
  assert.deepEqual(toasts, [])
  assert.ok(store.seenDone.has(10))
  assert.ok(store.seenDone.has(11))

  await store.poll()
  assert.deepEqual(toasts, [{ kind: 'success', text: 'historyTasks.done:{"rows":15}' }])
})

test('主动关闭历史采集任务后，轮询同一签名不得在岛上复活，直到新任务或状态变化出现', async () => {
  const { store, updateCalls } = createStore([
    [taskItem({ id: 20, state: 'running', rowsStored: 10 })],
    [taskItem({ id: 20, state: 'running', rowsStored: 25 })],
    [taskItem({ id: 20, state: 'retry_pending', rowsStored: 25 })],
    [
      taskItem({ id: 20, state: 'retry_pending', rowsStored: 25 }),
      taskItem({ id: 21, state: 'pending', rowsStored: 0 }),
    ],
    [],
    [taskItem({ id: 22, state: 'running', rowsStored: 0 })],
  ])

  await store.poll()
  assert.ok(activityManager.get('task:history-collection'))
  assert.equal(updateCalls.length, 1)

  // 模拟用户从状态胶囊关闭该任务
  assert.equal(activityManager.remove('task:history-collection'), true)
  assert.equal(activityManager.get('task:history-collection'), undefined)

  // 下一拍同 id/state（仅 rowsStored 增长）不得复活
  await store.poll()
  assert.equal(activityManager.get('task:history-collection'), undefined)
  assert.equal(updateCalls.length, 1)

  // 任务状态切换后恢复呈现
  await store.poll()
  assert.ok(activityManager.get('task:history-collection'))
  assert.equal(updateCalls.length, 2)

  // 再次关闭后，有新任务加入时恢复呈现
  assert.equal(activityManager.remove('task:history-collection'), true)
  await store.poll()
  assert.ok(activityManager.get('task:history-collection'))
  assert.equal(updateCalls.length, 3)

  // 活跃集清空后再来新任务也正常呈现
  assert.equal(activityManager.remove('task:history-collection'), true)
  await store.poll()
  assert.equal(activityManager.get('task:history-collection'), undefined)
  await store.poll()
  assert.ok(activityManager.get('task:history-collection'))
  store.stop()
})

test('空闲期放慢轮询且页面隐藏时暂停轮询，恢复可见后立即补读', async () => {
  const { store, reads } = createStore([[], []])
  const originalWindow = globalThis.window
  const originalDoc = globalThis.document
  let tick!: () => void
  let onVisible!: () => void
  const doc = {
    hidden: false,
    addEventListener(type: string, fn: () => void) {
      if (type === 'visibilitychange') onVisible = fn
    },
    removeEventListener() {},
  }
  globalThis.document = doc as unknown as Document
  globalThis.window = { setInterval(fn: () => void) { tick = fn; return 1 } } as unknown as Window & typeof globalThis
  try {
    store.start()
    await new Promise(resolve => setImmediate(resolve))
    assert.equal(reads(), 1)
    tick()
    assert.equal(reads(), 1, '空闲期内 5s tick 应跳过')
    doc.hidden = true
    onVisible()
    assert.equal(reads(), 1, '隐藏态不触发补读')
    doc.hidden = false
    onVisible()
    await new Promise(resolve => setImmediate(resolve))
    assert.equal(reads(), 1, '空闲未到 60s 恢复可见不重复打请求')
  } finally {
    store.stop()
    globalThis.window = originalWindow
    globalThis.document = originalDoc
  }
})
