/* ════════════════════════════════════════════════════════════════════
   usePriceStatus.ts — 价格更新状态（顶部状态胶囊空闲态与展开面的数据源）
   一个结论只表达一件事：正在更新 / 价格已更新 / 更新未完成 / 等待更新 /
   价格未更新。

   结论由两条独立事实合成：轮次状态（最近一轮的终态，回答这轮收敛没有）+
   数据年龄（全库最近一次成功价格观察——活表观察章，自动轮/手动/补抓/回填
   的成功写入都推进，不再只看挂 Cycle 的轮次收尾）。store 只补运行中的
   实时计数。轮次与批次的计数口径都不是游戏数，故对外不给任何数量。

   空闲结论只在数据已旧（stale）时占岛：距上次成功写入未超出静默窗口就保持
   静默，岛体让位给消息与任务；从未写入过视同已旧。
   ════════════════════════════════════════════════════════════════════ */
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'

import { crawlApi, type PriceCycleItem } from '@/api/client'
import { CYCLE_ACTIVE, priceStatusOf } from '@/lib/headerStatus'
import { serverOffsetMs } from '@/lib/serverClock'
import { useI18n } from '@/locales'
import { useCrawlStatusStore } from '@/stores/crawlStatus'

/** 数据静默窗口：距上次成功写入不超过该时长即视为新鲜，空闲结论不占岛 */
const FRESH_WINDOW_MS = 6 * 60 * 60 * 1000

/** 相对时长的重算间隔：分钟档要跟着走，不能让「N 小时前」停在旧值 */
const AGO_TICK_MS = 60_000

/** 轮次快照的重拉间隔：收尾有事件驱动重读，这里兜的是 SSE 断线丢事件的底 */
const CYCLE_RESYNC_MS = 5 * 60_000

export function usePriceStatus() {
  const crawl = useCrawlStatusStore()
  const { t } = useI18n()

  /** 最近一轮刷新周期；null = 还没有任何轮次记录 */
  const latestCycle = ref<PriceCycleItem | null>(null)
  /** 全库最近一次成功价格观察时刻（ISO，活表事实）；null = 从未写入过 */
  const lastUpdatedAt = ref<string | null>(null)
  const eventRecoveryPending = ref(false)
  /** 本会话内出现过更新活动：轮次收尾前不得回落成「等待更新」 */
  const sawActivity = ref(false)
  /** 相对时长的计算基准时刻 */
  const now = ref(Date.now())
  /** 服务端钟偏移：每次读到 serverNow 就重锚，数据年龄一律按服务端钟计 */
  const clockOffsetMs = ref(0)
  /** 以服务端钟为本的「此刻」（本机钟漂移不改变「数据有多旧」的结论） */
  const serverNow = computed(() => now.value + clockOffsetMs.value)

  let ticker: number | undefined
  let resyncTicker: number | undefined

  let latestRead = 0
  async function loadCycles() {
    const read = ++latestRead
    try {
      const [cycles, latest] = await Promise.all([
        crawlApi.cycles(1),
        crawlApi.latestObservation(),
      ])
      if (read !== latestRead) return
      latestCycle.value = cycles[0] ?? null
      eventRecoveryPending.value = latest.eventRecoveryPending
      lastUpdatedAt.value = latest.lastSuccessAt
      clockOffsetMs.value = serverOffsetMs(latest.serverNow, Date.now())
    } catch {
      /* 读不到就保持上一次的结论：不把状态改写成比实际更好或更坏 */
    }
  }

  /** 轮次收尾紧随任务结束，故在运行结束这一刻重读一次，不轮询 */
  watch(
    () => crawl.running,
    (running) => {
      if (running) {
        sawActivity.value = true
        return
      }
      void loadCycles()
    },
  )

  /* 终态收敛发生在运行位已让出之后（收尾段内）：数据版本推进即重读，
     「汇总中」不等 5 分钟兜底轮询就切回终态结论 */
  watch(
    () => crawl.dataEpoch,
    () => {
      void loadCycles()
    },
  )

  onMounted(() => {
    void loadCycles()
    ticker = window.setInterval(() => {
      now.value = Date.now()
    }, AGO_TICK_MS)
    resyncTicker = window.setInterval(() => {
      void loadCycles()
    }, CYCLE_RESYNC_MS)
  })

  onBeforeUnmount(() => {
    if (ticker !== undefined) window.clearInterval(ticker)
    if (resyncTicker !== undefined) window.clearInterval(resyncTicker)
  })

  const hasHistory = computed(() => sawActivity.value || lastUpdatedAt.value !== null)

  /** 数据是否已旧：从未写入过，或距上次成功写入已超出静默窗口 */
  const stale = computed(() => {
    const at = lastUpdatedAt.value
    if (!at) return true
    const ms = serverNow.value - new Date(at).getTime()
    return !Number.isFinite(ms) || ms > FRESH_WINDOW_MS
  })

  const kind = computed(() => {
    const rawLast = latestCycle.value?.status ?? null
    let effectiveLast = rawLast
    if (crawl.stopRequested && rawLast !== null && CYCLE_ACTIVE.has(rawLast)) {
      effectiveLast = 'stopped'
    } else if (
      crawl.priceCycle &&
      (!latestCycle.value || crawl.priceCycle.cycleId >= latestCycle.value.id) &&
      rawLast !== null &&
      CYCLE_ACTIVE.has(rawLast)
    ) {
      effectiveLast = crawl.priceCycle.status
    }

    const base = priceStatusOf({
      running: (crawl.running || crawl.roundTracking) && !crawl.stopRequested,
      ok: crawl.ok,
      fail: crawl.fail,
      total: crawl.total,
      lastStatus: effectiveLast,
      eventRecoveryPending: eventRecoveryPending.value,
      hasHistory: hasHistory.value,
    })
    /* 轮收尾段（标记刷新/事件检测/统计，分钟级且无抓取在跑）：如实给
       「汇总中」，不吃「正在更新」——否则岛上停在更新态像卡死 */
    if (
      base === 'running' &&
      !crawl.running &&
      !crawl.stopRequested &&
      (crawl.roundFinalizing || latestCycle.value?.status === 'finalizing')
    ) {
      return 'finalizing'
    }
    return base
  })

  const label = computed(() => {
    switch (kind.value) {
      case 'running':
        return t('island.price.running')
      case 'finalizing':
        return t('island.price.finalizing')
      case 'reminders':
        return t('island.price.reminders')
      case 'partial':
        return stale.value ? t('island.price.stale') : t('island.price.partial')
      case 'done':
      case 'idle':
        return stale.value ? t('island.price.stale') : t('island.price.done')
      default:
        return t('island.price.waiting')
    }
  })

  /** 颜色只表达状态：进行中=强调色，数据已旧/未收敛=待处理色，已更新=正常色，未写入=弱化 */
  const color = computed(() => {
    switch (kind.value) {
      case 'running':
      case 'finalizing':
        return 'var(--accent)'
      case 'reminders':
      case 'partial':
        return 'var(--warning)'
      case 'done':
      case 'idle':
        return stale.value ? 'var(--warning)' : 'var(--success)'
      default:
        return 'var(--text-muted)'
    }
  })

  /** 悬停补充信息：只补结论与出路，不带数量（内部计数是批次口径，非游戏数） */
  const tip = computed(() => {
    switch (kind.value) {
      case 'partial':
        return t('island.price.tip')
      case 'done':
      case 'idle':
        return stale.value ? '' : t('island.price.tipDone')
      default:
        return ''
    }
  })

  /** 数据距今多久：分 / 时 / 天三档，超过一天不再细分 */
  const ago = computed(() => {
    const at = lastUpdatedAt.value
    if (!at) return ''
    const ms = serverNow.value - new Date(at).getTime()
    if (!Number.isFinite(ms) || ms < 0) return ''
    const minutes = Math.floor(ms / 60_000)
    if (minutes < 1) return t('island.ago.justNow')
    if (minutes < 60) return t('island.ago.minutes', { n: minutes })
    const hours = Math.floor(minutes / 60)
    if (hours < 24) return t('island.ago.hours', { n: hours })
    return t('island.ago.days', { n: Math.floor(hours / 24) })
  })

  /** 展开态正文：数据有多旧。给不出写入时刻时留空，岛体随之收短 */
  const detail = computed(() => (ago.value ? t('island.price.updatedAt', { time: ago.value }) : ''))

  return { kind, label, color, tip, detail, stale }
}
