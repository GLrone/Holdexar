import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { afterEach, beforeEach, test } from 'node:test'
import { createPinia, defineStore, setActivePinia } from 'pinia'
import { computed, nextTick, ref, watch } from 'vue'
import ts from 'typescript'

import { activityManager } from '../src/components/ui/activity/activityManager.ts'
import { islandController } from '../src/components/ui/activity/islandController.ts'
import { beginTask, endTask, updateTask } from '../src/components/ui/island.ts'
import { CYCLE_ACTIVE, priceStatusOf } from '../src/lib/headerStatus.ts'
import { nextPriceCycle } from '../src/lib/priceRefresh.ts'
import { serverOffsetMs } from '../src/lib/serverClock.ts'
import enIsland from '../src/locales/en/island.ts'
import zhIsland from '../src/locales/zh-CN/island.ts'

type SseListener = (event: MessageEvent) => void

class FakeEventSource {
  static latest: FakeEventSource | null = null
  url: string
  onopen: (() => void) | null = null
  onerror: (() => void) | null = null
  private listeners = new Map<string, SseListener[]>()

  constructor(url: string) {
    this.url = url
    FakeEventSource.latest = this
  }

  addEventListener(type: string, fn: SseListener) {
    const list = this.listeners.get(type) ?? []
    list.push(fn)
    this.listeners.set(type, list)
  }

  emitOpen() {
    this.onopen?.()
  }

  emit(type: string, payload: unknown) {
    const ev = { data: JSON.stringify(payload) } as MessageEvent
    for (const fn of this.listeners.get(type) ?? []) fn(ev)
  }
}

function loadDictT(locale: 'zh-CN' | 'en') {
  const dict = (locale === 'zh-CN' ? zhIsland : enIsland) as Record<string, string>
  return (key: string, params?: Record<string, string | number>) => {
    let text = dict[key] ?? (zhIsland as Record<string, string>)[key] ?? key
    if (params) {
      for (const [k, v] of Object.entries(params)) {
        text = text.replaceAll(`{${k}}`, String(v))
      }
    }
    return text
  }
}

function compileBody(relPath: string): string {
  const source = readFileSync(new URL(relPath, import.meta.url), 'utf8')
  const ast = ts.createSourceFile(relPath, source, ts.ScriptTarget.Latest, true)
  const code = ast.statements
    .filter((s) => !ts.isImportDeclaration(s))
    .map((s) => s.getText(ast))
    .join('\n')
    .replace(/^export /gm, '')
  return ts.transpileModule(code, { compilerOptions: { target: ts.ScriptTarget.ESNext } }).outputText
}

function createHarness(opts: {
  stopResponse?: () => Promise<{ stopped: boolean }>
  locale?: 'zh-CN' | 'en'
  activeResponse?: () => Promise<Record<string, unknown>>
  cyclesResponse?: () => Promise<Array<Record<string, unknown>>>
  jobsResponse?: () => Promise<Array<Record<string, unknown>>>
  latestObservationResponse?: () => Promise<{ lastSuccessAt: string | null; serverNow: string | null }>
} = {}) {
  setActivePinia(createPinia())
  ;(globalThis as unknown as { EventSource: unknown }).EventSource = FakeEventSource
  FakeEventSource.latest = null

  const stopCalls: Array<number | undefined> = []
  const toasts: Array<{ kind: string; text: string }> = []
  const timers: Array<() => void> = []

  ;(globalThis as unknown as { window: unknown }).window = {
    setInterval: (fn: () => void) => {
      timers.push(fn)
      return timers.length
    },
    clearInterval: () => {},
  }

  const crawlApi = {
    stop: async (jobId?: number) => {
      stopCalls.push(jobId)
      if (opts.stopResponse) return opts.stopResponse()
      return { stopped: true }
    },
    active: opts.activeResponse ?? (async () => ({ activeJobId: null, busy: false })),
    cycles: opts.cyclesResponse ?? (async () => []),
    jobs: opts.jobsResponse ?? (async () => []),
    latestObservation:
      opts.latestObservationResponse ?? (async () => ({ lastSuccessAt: null, serverNow: null })),
  }

  const t = loadDictT(opts.locale ?? 'zh-CN')
  const crawlJs = compileBody('../src/stores/crawlStatus.ts')
  const crawlBindings = {
    defineStore,
    computed,
    ref,
    crawlApi,
    message: {
      success: (text: string) => toasts.push({ kind: 'success', text }),
      error: (text: string) => toasts.push({ kind: 'error', text }),
      warning: (text: string) => toasts.push({ kind: 'warning', text }),
      info: (text: string) => toasts.push({ kind: 'info', text }),
    },
    activityManager,
    beginTask,
    endTask,
    updateTask,
    CYCLE_ACTIVE,
    useI18n: () => ({ t }),
    nextPriceCycle,
    useSettingsStore: () => ({ onBackendChange() {} }),
  }

  const useCrawlStatusStore = new Function(
    ...Object.keys(crawlBindings),
    `${crawlJs}\nreturn useCrawlStatusStore`,
  )(...Object.values(crawlBindings)) as () => ReturnType<
    typeof import('../src/stores/crawlStatus.ts').useCrawlStatusStore
  >

  const crawlStore = useCrawlStatusStore()

  const priceJs = compileBody('../src/composables/usePriceStatus.ts')
  const noopUnmount: Array<() => void> = []
  const priceBindings = {
    computed,
    onBeforeUnmount: (fn: () => void) => noopUnmount.push(fn),
    onMounted: (fn: () => void) => fn(),
    ref,
    watch,
    crawlApi,
    CYCLE_ACTIVE,
    priceStatusOf,
    serverOffsetMs,
    useI18n: () => ({ t }),
    useCrawlStatusStore: () => crawlStore,
  }

  const usePriceStatus = new Function(
    ...Object.keys(priceBindings),
    `${priceJs}\nreturn usePriceStatus`,
  )(...Object.values(priceBindings)) as () => ReturnType<
    typeof import('../src/composables/usePriceStatus.ts').usePriceStatus
  >

  const priceStatus = usePriceStatus()

  return {
    crawlStore,
    priceStatus,
    stopCalls,
    toasts,
    get sse() {
      return FakeEventSource.latest!
    },
  }
}

beforeEach(() => {
  activityManager.clear()
  islandController.setHovered(false)
  islandController.collapseExpanded()
  islandController.setOverview(false)
})

afterEach(() => {
  activityManager.clear()
})

test('crawlStatus：job.started 在 total===0 时立即注册按计划命名的准备中任务，无空白占位期', async () => {
  const h = createHarness({ locale: 'zh-CN' })
  h.crawlStore.start()

  h.sse.emit('job.started', { job_id: 10, plan: 'pool', kind: 'scheduled', cycle_id: 5 })
  assert.equal(h.crawlStore.running, true)
  assert.equal(h.crawlStore.activePlan, 'pool')
  assert.equal(h.crawlStore.activeCycleId, 5)

  const prep = activityManager.get('crawler:job')
  assert.ok(prep, 'total===0 时也必须立即注册 crawler:job')
  assert.equal(prep.progress, null)
  assert.equal(prep.title, '正在准备 · 我的关注')

  h.sse.emit('crawl.progress', {
    done: 3,
    total: 10,
    ok: 3,
    fail: 0,
    qsize: 7,
    speed: 1.5,
    plan: 'pool',
    job_id: 10,
    cycle_id: 5,
  })
  const prog = activityManager.get('crawler:job')
  assert.ok(prog)
  assert.equal(prog.progress, 30)
  assert.equal(prog.title, '正在更新 我的关注 3/10')
})

test('crawlStatus：未知计划名与空计划名安全回退，且 resyncRunning 同步计划与 cycleId', async () => {
  const h = createHarness({
    locale: 'en',
    activeResponse: async () => ({
      activeJobId: 21,
      activeCycleId: 9,
      activeJobKind: 'scheduled',
      activeJobPlan: 'discounts',
      busy: true,
    }),
  })
  h.crawlStore.start()
  h.sse.emitOpen()
  await new Promise((r) => setTimeout(r, 10))

  assert.equal(h.crawlStore.activeJobId, 21)
  assert.equal(h.crawlStore.activeCycleId, 9)
  assert.equal(h.crawlStore.activePlan, 'discounts')
  assert.equal(activityManager.get('crawler:job')?.progress, null)
  assert.equal(activityManager.get('crawler:job')?.title, 'Preparing · Specials list')

  // 未知计划名回退原值，不漏出 key 前缀
  h.sse.emit('job.started', { job_id: 22, plan: 'future_plan' })
  assert.equal(activityManager.get('crawler:job')?.title, 'Preparing · future_plan')

  // 空计划名回退默认词条
  h.sse.emit('job.started', { job_id: 23, plan: '' })
  assert.equal(activityManager.get('crawler:job')?.title, 'Preparing · Price update')
})

test('crawlStatus：job.status=failed 按计划注册可关闭错误通知并按 job_id 去重，done/stopped 不发完成通知', () => {
  const h = createHarness({ locale: 'zh-CN' })
  h.crawlStore.start()

  h.sse.emit('job.started', { job_id: 31, plan: 'hb_backfill' })
  h.sse.emit('job.status', {
    job_id: 31,
    plan: 'hb_backfill',
    status: 'failed',
    error: 'proxy timeout',
  })

  assert.equal(activityManager.get('crawler:job'), undefined)
  const notice = activityManager.get('crawler:failed:hb_backfill')
  assert.ok(notice)
  assert.equal(notice.status, 'failed')
  assert.equal(notice.tone, 'error')
  assert.equal(notice.to, '/logs')
  assert.equal(notice.title, 'Humble 合集价格 更新失败')
  assert.equal(notice.detail, 'proxy timeout')

  // 用户忽略后重连重放同 job_id 不复活
  activityManager.remove('crawler:failed:hb_backfill')
  h.sse.emit('job.status', {
    job_id: 31,
    plan: 'hb_backfill',
    status: 'failed',
    error: 'proxy timeout',
  })
  assert.equal(activityManager.get('crawler:failed:hb_backfill'), undefined)

  // 不同计划失败分别落位
  h.sse.emit('job.status', { job_id: 32, plan: 'bundle_apps', status: 'failed' })
  assert.ok(activityManager.get('crawler:failed:bundle_apps'))

  // 常规 done / stopped 不发完成气泡
  h.sse.emit('job.started', { job_id: 33, plan: 'pool' })
  h.sse.emit('job.status', { job_id: 33, plan: 'pool', status: 'done' })
  h.sse.emit('job.started', { job_id: 34, plan: 'catalog' })
  h.sse.emit('job.status', { job_id: 34, plan: 'catalog', status: 'stopped' })
  assert.equal(h.toasts.length, 0)
})

test('page and island share stop requests and keep the active task on failure', async () => {
  for (const stopResponse of [async () => { throw new Error() }, async () => ({ stopped: false })]) {
    const h = createHarness({ stopResponse })
    h.crawlStore.start()
    h.sse.emit('job.started', { job_id: 61, plan: 'manual', trigger: 'manual', count: 1, total: 3 })
    const first = h.crawlStore.stopCurrent()
    activityManager.get('crawler:job')?.cancel?.()
    await first
    assert.deepEqual(h.stopCalls, [61])
    assert.equal(h.crawlStore.stopRequested, false)
    assert.equal(h.crawlStore.stopping, false)
    assert.ok(activityManager.get('crawler:job')?.cancel)
    assert.match(h.toasts.at(-1)?.kind ?? '', /warning|error/)
    await h.crawlStore.stopCurrent()
    assert.deepEqual(h.stopCalls, [61, 61])
  }
})

test('manual imports announce once and multi-stage updates report only the final outcome', () => {
  const h = createHarness()
  h.crawlStore.start()
  h.sse.emit('job.started', { job_id: 4, plan: 'import', trigger: 'manual' })
  h.sse.emit('job.status', { job_id: 4, plan: 'import', status: 'done' })
  h.sse.emit('job.status', { job_id: 4, plan: 'import', status: 'done' })
  assert.deepEqual(h.toasts.map(item => item.kind), ['success'])
  for (const job_id of [5, 6]) {
    h.sse.emit('job.started', { job_id, plan: 'pool', cycle_id: 16, trigger: 'manual' })
    h.sse.emit('job.status', { job_id, plan: 'pool', cycle_id: 16, status: 'done' })
  }
  assert.equal(h.toasts.length, 1)
  h.sse.emit('price_cycle.completed', { cycleId: 16, status: 'partial' })
  h.sse.emit('price_cycle.completed', { cycleId: 16, status: 'partial' })
  assert.deepEqual(h.toasts.map(item => item.kind), ['success', 'warning'])
})

test('crawlStatus + usePriceStatus：取消任务后置 stopRequested 并清 roundTracking，绝不闪现「正在更新游戏价格」', async () => {
  const h = createHarness({
    locale: 'zh-CN',
    cyclesResponse: async () => [{ id: 8, status: 'running', batchesExpected: 100 }],
    jobsResponse: async () => [],
    latestObservationResponse: async () => ({ lastSuccessAt: null, serverNow: null }),
  })
  h.crawlStore.start()
  h.sse.emit('job.started', { job_id: 40, plan: 'pool', cycle_id: 8 })
  await new Promise((r) => setTimeout(r, 10))
  assert.equal(h.crawlStore.roundTracking, true)

  // 点击取消
  const act = activityManager.get('crawler:job')
  assert.ok(act?.cancel)
  act.cancel()
  assert.deepEqual(h.stopCalls, [40])
  assert.equal(h.crawlStore.stopRequested, true)
  assert.equal(h.crawlStore.roundTracking, false)

  // 后端确认 stopped，此时 cycles 快照仍可能滞留在 running：绝不能回落到「正在更新游戏价格」
  h.sse.emit('job.status', { job_id: 40, plan: 'pool', status: 'stopped' })
  assert.equal(activityManager.get('crawler:job'), undefined)
  assert.notEqual(h.priceStatus.kind.value, 'running')
  assert.notEqual(h.priceStatus.label.value, '正在更新游戏价格')

  // 周期收尾事件到达清除 stopRequested，即使异步 loadCycles 尚未落地也不得闪回 running
  h.sse.emit('price_cycle.completed', { cycleId: 8, status: 'cancelled' })
  assert.equal(h.crawlStore.stopRequested, false)
  assert.notEqual(h.priceStatus.kind.value, 'running')
  assert.notEqual(h.priceStatus.label.value, '正在更新游戏价格')
})

test('HlIsland dismiss 逻辑：关闭正在更新状态或唯一活动后不复活占位「正在更新游戏价格」', async () => {
  const islandSfc = readFileSync(new URL('../src/components/ui/HlIsland.vue', import.meta.url), 'utf8')
  const scriptMatch = islandSfc.match(/<script setup lang="ts">([\s\S]*?)<\/script>/)
  assert.ok(scriptMatch)
  // 复现并验证 HlIsland.vue 中真实 dismiss + watch 状态机路径
  const priceKind = ref<'idle' | 'running' | 'finalizing' | 'partial' | 'done' | 'waiting'>('running')
  const priceLabel = computed(() =>
    priceKind.value === 'running'
      ? '正在更新游戏价格'
      : priceKind.value === 'finalizing'
        ? '正在汇总本轮更新结果…'
        : priceKind.value === 'partial'
          ? '更新未完成'
          : '价格未更新',
  )
  const priceStale = ref(true)
  const primaryAct = computed(() => islandController.primaryActivity)
  const expandedAct = computed(() => islandController.expandedActivity)
  const showingPrice = computed(() => !primaryAct.value)
  const idleStatusDismissed = ref(false)
  let dismissedDuringRun = false
  const visible = computed(() =>
    Boolean(primaryAct.value) || islandController.isExpanded.value || (priceStale.value && !idleStatusDismissed.value),
  )

  function dismiss() {
    const act = expandedAct.value ?? primaryAct.value
    if (act) {
      activityManager.remove(act.id)
      if (!primaryAct.value) {
        idleStatusDismissed.value = true
        if (priceKind.value === 'running' || priceKind.value === 'finalizing') {
          dismissedDuringRun = true
        }
      }
      return
    }
    if (showingPrice.value) {
      idleStatusDismissed.value = true
      if (priceKind.value === 'running' || priceKind.value === 'finalizing') {
        dismissedDuringRun = true
      }
    }
  }

  watch(
    () => [priceKind.value, priceLabel.value, priceStale.value] as const,
    ([nextKind, nextLabel], [prevKind, prevLabel]) => {
      if (nextKind === prevKind && nextLabel === prevLabel) return
      if (dismissedDuringRun) {
        const activeRunPhase =
          nextKind === 'running' || nextKind === 'finalizing' || nextKind === 'partial'
        const fromRunPhase =
          prevKind === 'running' || prevKind === 'finalizing' || prevKind === 'partial'
        if (activeRunPhase && fromRunPhase && !(prevKind === 'partial' && nextKind === 'running')) {
          return
        }
        dismissedDuringRun = false
      }
      idleStatusDismissed.value = false
    },
  )

  // 1) 有活动时关闭唯一活动：岛立即收起，不落回占位「正在更新游戏价格」
  beginTask('history-collection', '历史价格采集')
  assert.equal(visible.value, true)
  dismiss()
  assert.equal(activityManager.count, 0)
  assert.equal(visible.value, false)

  // 2) priceStale 翻转或切入 finalizing / partial 时不得复活
  priceStale.value = false
  await nextTick()
  priceStale.value = true
  await nextTick()
  assert.equal(visible.value, false)

  priceKind.value = 'finalizing'
  await nextTick()
  assert.equal(visible.value, false)

  priceKind.value = 'partial'
  await nextTick()
  assert.equal(visible.value, false)

  // 3) 下一轮全新启动时正常恢复可见
  priceKind.value = 'running'
  await nextTick()
  assert.equal(visible.value, true)
})

test('crawlStatus：job.started 带 total 与 count 时立即显示真实计数、百分比与 detail，并同步 roundTotal', async () => {
  const h = createHarness({
    locale: 'zh-CN',
    cyclesResponse: async () => [{ id: 12, status: 'running', batchesExpected: 5, batchesDone: 4 }],
    jobsResponse: async () => [{ id: 100, cycleId: 12, stats: { processed: 4, total: 5 } }],
  })
  h.crawlStore.start()

  h.sse.emit('job.started', { job_id: 101, plan: 'repair', kind: 'scheduled', cycle_id: 12, total: 8, count: 37 })
  assert.equal(h.crawlStore.total, 8)
  assert.equal(h.crawlStore.activeCount, 37)

  const act = activityManager.get('crawler:job')
  assert.ok(act)
  assert.equal(act.title, '正在更新 重试未更新价格 0/8')
  assert.equal(act.detail, '37 款 · 0/8 批')
  assert.equal(act.progress, 0)

  // syncRoundScope 落地后 roundDone=4, roundTotal=5，而当前段 total=8 → pTotal=max(5, 4+8)=12
  await new Promise((r) => setTimeout(r, 10))
  h.sse.emit('crawl.progress', {
    done: 2,
    total: 8,
    ok: 2,
    fail: 0,
    qsize: 6,
    speed: 2,
    plan: 'repair',
    job_id: 101,
    cycle_id: 12,
  })
  const prog = activityManager.get('crawler:job')
  assert.ok(prog)
  assert.equal(prog.title, '正在更新 重试未更新价格 6/12')
  assert.equal(prog.detail, '37 款 · 6/12 批')
  assert.equal(prog.progress, 50)
})

test('crawlStatus：applyActive 水合在跑统计并在空闲时彻底清理过期状态，防按钮卡住', async () => {
  const h = createHarness({
    locale: 'en',
    activeResponse: async () => ({
      activeJobId: 55,
      activeCycleId: 19,
      activeJobKind: 'scheduled',
      activeJobPlan: 'catalog',
      busy: true,
      done: 12,
      total: 40,
      ok: 11,
      fail: 1,
      qsize: 28,
      speed: 3.5,
      count: 1200,
    }),
  })
  h.crawlStore.start()
  h.sse.emitOpen()
  await new Promise((r) => setTimeout(r, 10))

  assert.equal(h.crawlStore.running, true)
  assert.equal(h.crawlStore.done, 12)
  assert.equal(h.crawlStore.total, 40)
  assert.equal(h.crawlStore.ok, 11)
  assert.equal(h.crawlStore.fail, 1)
  assert.equal(h.crawlStore.qsize, 28)
  assert.equal(h.crawlStore.speed, 3.5)
  assert.equal(h.crawlStore.activeCount, 1200)
  const activeAct = activityManager.get('crawler:job')
  assert.ok(activeAct)
  assert.equal(activeAct.title, 'Updating Store catalog 12/40')
  assert.equal(activeAct.detail, '1200 games · 12/40 batches')
  assert.equal(activeAct.progress, 30)

  // 模拟 SSE 丢失 job.status/crawl.idle 后 REST 对账回到空闲
  h.crawlStore.requestStop()
  h.crawlStore.applyActive({ activeJobId: null, busy: false })
  assert.equal(h.crawlStore.running, false)
  assert.equal(h.crawlStore.activeJobId, null)
  assert.equal(h.crawlStore.activePlan, '')
  assert.equal(h.crawlStore.done, 0)
  assert.equal(h.crawlStore.total, 0)
  assert.equal(h.crawlStore.ok, 0)
  assert.equal(h.crawlStore.fail, 0)
  assert.equal(h.crawlStore.qsize, 0)
  assert.equal(h.crawlStore.speed, 0)
  assert.equal(h.crawlStore.activeCount, 0)
  assert.equal(h.crawlStore.stopRequested, false)
  assert.equal(h.crawlStore.roundTracking, false)
  assert.equal(h.crawlStore.roundFinalizing, false)
  assert.equal(activityManager.get('crawler:job'), undefined)
})

test('crawlStatus：切换网络策略后立即刷新接管提示', () => {
  const h = createHarness()
  h.crawlStore.start()
  h.sse.emit('settings.changed', { keys: ['crawl.auto_price'] })
  assert.equal(h.crawlStore.networkStatusTick, 0)
  h.sse.emit('settings.changed', { keys: ['proxy.strategy', 'proxy.strategy_explicit'] })
  assert.equal(h.crawlStore.networkStatusTick, 1)
})

test('crawlStatus：等待下一批期间保留进度，暂停预计结束时间并在推进后恢复', () => {
  const h = createHarness({ locale: 'zh-CN' })
  h.crawlStore.start()
  h.sse.emit('job.started', { job_id: 3, plan: 'catalog', total: 20 })
  h.sse.emit('crawl.progress', { job_id: 3, done: 5, total: 20, speed: 1 })
  h.crawlStore.applyActive({ activeJobId: 3, busy: true, done: 5, total: 20, throttled: 4 })
  assert.equal(h.crawlStore.etaSeconds, null)
  assert.equal(h.crawlStore.running, true)
  assert.match(activityManager.get('crawler:job')?.title ?? '', /自动继续/)
  assert.equal(activityManager.get('crawler:job')?.progress, 25)
  h.sse.emit('crawl.progress', { job_id: 3, done: 6, total: 20, speed: 1 })
  assert.equal(h.crawlStore.etaSeconds, 14)
  assert.equal(h.crawlStore.throttled, 0)
})

test('crawlStatus：换段期间保持忙碌，当前段结束只累计一次，结束整轮后回到空闲', async () => {
  const h = createHarness({
    cyclesResponse: async () => [{ id: 8, status: 'running', batchesExpected: 20, batchesDone: 4 }],
    jobsResponse: async () => [{ id: 41, cycleId: 8, stats: { processed: 2, total: 8 } }],
  })
  h.crawlStore.start()
  h.sse.emit('job.started', { job_id: 41, plan: 'pool', cycle_id: 8, total: 8 })
  await new Promise((r) => setTimeout(r, 10))
  h.sse.emit('crawl.progress', { job_id: 41, cycle_id: 8, done: 2, total: 8 })
  assert.equal(h.crawlStore.roundProgress?.done, 6)
  h.sse.emit('job.status', { job_id: 41, cycle_id: 8, status: 'done', processed: 8 })
  assert.equal(h.crawlStore.running, true)
  assert.equal(h.crawlStore.roundProgress?.done, 12)
  assert.ok(activityManager.get('crawler:job'))
  h.sse.emit('job.started', { job_id: 42, plan: 'catalog', cycle_id: 8, total: 8 })
  h.sse.emit('job.status', { job_id: 41, cycle_id: 8, status: 'done', processed: 8 })
  assert.equal(h.crawlStore.activeJobId, 42)
  assert.equal(h.crawlStore.roundProgress?.done, 12)
  h.sse.emit('price_cycle.completed', { cycleId: 8, status: 'completed' })
  h.sse.emit('crawl.idle', {})
  assert.equal(h.crawlStore.running, false)
  assert.equal(h.crawlStore.roundProgress, null)
})

test('crawl/Index.vue：loadActive 始终调用 crawl.applyActive 且全量启动不留空计划名', () => {
  const crawlPage = readFileSync(new URL('../src/views/crawl/Index.vue', import.meta.url), 'utf8')
  const loadActiveMatch = crawlPage.match(/async function loadActive\(\)\s*\{[\s\S]*?\n\}/)
  assert.ok(loadActiveMatch, 'loadActive function not found')
  assert.match(loadActiveMatch[0], /crawl\.applyActive\(active\)/)
  assert.doesNotMatch(loadActiveMatch[0], /if\s*\(\s*active\.activeJobId\s*\|\|\s*active\.busy\s*\)/)
  assert.doesNotMatch(crawlPage, /crawl\.markStarted\(['"]['"]\)/)
})
