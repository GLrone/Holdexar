<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import { storeToRefs } from 'pinia'

import {
  invalidateGetCache,
  poolHealthApi,
  proxiesApi,
  proxypoolApi,
  type ClashNodeTestItem,
  type ClashStatus,
  type PoolHealthRunsPayload,
  type ProxyItem,
  type ProxyJobRunsPayload,
  type ProxyRunExitRow,
  type ProxyStrategy,
  type ProxySubscriptionItem,
} from '@/api/client'
import { HlButton, HlDialog, HlIcon, HlSegmented, HlSpinner, HlSwitch, message } from '@/components/ui'
import StructuredRenderer from '@/components/structured/StructuredRenderer.vue'
import type { StatusBoardData, StatusBoardItem, StructuredBlock } from '@/components/structured/types'
import { useI18n, type MessageKey } from '@/locales'
import { errorText } from '@/lib/errorText'
import { useProxyTasksStore } from '@/stores/proxyTasks'
import { useSettingsStore } from '@/stores/settings'
import { useTourStore } from '@/stores/tour'

/**
 * 代理 IP 池管理 —— 页内分四区：策略卡片网格 / 分区区块 / 节点表格 / 走线控制台。
 * 订阅链接（Clash 机场订阅 / 明文商业代理订阅）长期保存在本地库，按方式区分，可存多条。
 */
const { t } = useI18n()
const proxyTasks = useProxyTasksStore()
const {
  clashTest: clashTestSnap,
  kernelDownloading,
  kernelProgress,
  kernelPhase,
  kernelVia,
  kernelSource,
  syncAll,
} = storeToRefs(proxyTasks)
const items = ref<ProxyItem[]>([])
const subscriptions = ref<ProxySubscriptionItem[]>([])
// 空串 = 尚未拉到策略：不预置任何模式，避免首屏假高亮（load 后由后端值决定）
const strategy = ref<ProxyStrategy>({ strategy: '', clashPort: null, clashPortMode: 'auto' })
const events = ref<Awaited<ReturnType<typeof proxiesApi.events>>>([])
const clash = ref<ClashStatus | null>(null)
const loading = ref(true)
// 运行态文案：入口未就绪（进程活着但混合端口没在听）时如实降级展示，
// 不让「运行中 · 端口 N」伪装成可用
const clashRunningText = computed(() => {
  if (!clash.value?.running) return t('proxies.clash.stopped')
  const { port, entryReady } = clash.value
  return t(entryReady === false ? 'proxies.clash.entryNotReady' : 'proxies.clash.running', { port: port ?? '—' })
})
const portModeOptions = computed(() => [
  { value: 'auto', label: t('proxies.port.mode.auto') },
  { value: 'fixed', label: t('proxies.port.mode.fixed') },
])
const testingAll = ref(false)
const testingId = ref<number | null>(null)

const batchInput = ref('')
const singleInput = ref('')
const addingNodes = ref(false)
const installing = ref(false)
const starting = ref(false)
const strategySaving = ref(false)
const stopping = ref(false)
const togglingId = ref<number | null>(null)

// 内核下载进度弹窗（保存订阅缺内核自动下载 / 手动安装共用）：
// 进度数据与轮询在 proxyTasks store（跨页存活、顶部状态胶囊同步展示），弹窗是本页 UI
const kernelDialog = ref(false)

/** 发起下载监控：进度与轮询在 store，弹窗是本页 UI，一并打开 */
function beginKernelWatchDialog() {
  kernelDialog.value = true
  proxyTasks.beginKernelWatch()
}

// 下载收场（成功/失败）后弹窗稍候自关：给终态帧留一点可读时间
watch(kernelDownloading, (on, was) => {
  if (was && !on) {
    window.setTimeout(() => {
      if (!kernelDownloading.value) kernelDialog.value = false
    }, 600)
  }
})

// 订阅管理（双方式）
const selectedClashSubId = ref<number | null>(null)
const switchingSub = ref(false)
/** 内核当前跑的订阅 id：radio 重复选它时免打扰，切换失败时回弹锚点。
 *  用后端登记的 selectedSubscriptionId，不比 URL——列表里的链接已是掩码。 */
const runningSubId = computed(() => clash.value?.selectedSubscriptionId ?? null)

/** 选中即切换：内核在跑 → 热重载切到所选订阅（气泡提示，内核进程不动）；
 *  内核没跑 → 点选落库（跨页面与重启保留），「启动」会直接用它。 */
async function onClashSubChange(sub: ProxySubscriptionItem) {
  if (switchingSub.value) return
  const previous = runningSubId.value
  switchingSub.value = true
  const name = sub.label || sub.url
  const stopLoading = message.loading(t('proxies.clash.switching', { name }))
  try {
    if (!clash.value?.running) {
      const result = await proxiesApi.clashSelect(sub.id)
      if (clash.value) clash.value.selectedSubscriptionId = result.selected
      selectedClashSubId.value = result.selected
      message.success(t('proxies.clash.switched', { name }))
      return
    }
    const res = await proxiesApi.clashSwitch(sub.id)
    if (!res.switched) {
      selectedClashSubId.value = previous
      message.warning(t('proxies.sub.switchFailed'))
      return
    }
    message.success(t('proxies.clash.switched', { name: sub.label || sub.url }))
    clash.value = await proxiesApi.clashStatus()
    // 接上切换首检的进度轮询（结果面板自动亮起）
    const snap = await proxiesApi.clashTestProgress()
    if (snap && (snap.phase === 'queued' || snap.phase === 'running')) {
      proxyTasks.adoptTest(snap)
      clashTestExpanded.value = true
    }
  } catch (e) {
    message.error(errorText(e))
    selectedClashSubId.value = previous
  } finally {
    stopLoading()
    switchingSub.value = false
  }
}
const newClashSubUrl = ref('')
const showClashSubUrl = ref(false)
const newPlainSubUrl = ref('')
const addingClashSub = ref(false)
const addingPlainSub = ref(false)
const importingPlainId = ref<number | null>(null)
const syncingSubs = ref(new Map<number, 'traffic' | 'sync'>())

// 保存订阅失败弹窗（错误详情 + 建议开代理 + 一键重试）
const subFailDialog = ref(false)
const subFailError = ref('')
const subFailKind = ref<'clash' | 'plain'>('clash')

// 编辑订阅弹窗（名称 + 链接两个参数一起改；链接变更即自动重拉）
const editDialog = ref(false)
const editSub = ref<ProxySubscriptionItem | null>(null)
const editLabel = ref('')
const editUrl = ref('')
const editAutoRefresh = ref(true)
const editingSub = ref(false)

// Clash 节点检测（后台会话：出口 IP 去重 → 存活 N/M）。会话快照、进度轮询与
// 结果消息都在 proxyTasks store（跨页存活、顶部状态胶囊同步展示）；本组件承载面板
// 渲染与展开态
const clashTest = clashTestSnap
const clashTestExpanded = ref(true)
const testingClash = computed(
  () => clashTest.value?.phase === 'queued' || clashTest.value?.phase === 'running',
)
const clashTestPct = computed(() => {
  const s = clashTest.value
  if (!s || !s.toProbe) return 0
  return Math.min(100, Math.round((s.probed / s.toProbe) * 100))
})
const clashTestSkipped = computed(() => clashTest.value?.cooldownSkipped ?? 0)
/** 本次检测归属的订阅（内核启动时选中的那条）——结果面板明示，避免「测的哪条」歧义 */
const clashTestSubLabel = computed(() => {
  const id = clashTest.value?.subscriptionId
  if (id == null) return ''
  const sub = clashSubs.value.find((s) => s.id === id)
  return sub?.label || sub?.url || ''
})

/** 同出口收敛：该出口 IP 的节点折叠到代表行下（展开才显示）。
 *  代表行择优 = 本次检测存活优先 → 未冷却（非账本沿用）优先 → 本次延迟低者
 *  优先，都不可用保持出现序——出口 IP 与 Steam 存活是两个独立探测，「拿到
 *  IP 但 Steam 判死」的节点不得凭出现序占住展示位。 */
interface GroupedTestRow { key: string; primary: ClashNodeTestItem; children: ClashNodeTestItem[] }
function repRank(n: ClashNodeTestItem): [number, number, number] {
  return [n.alive ? 0 : 1, n.cooling ? 1 : 0, n.ms ?? Number.MAX_SAFE_INTEGER]
}
function repRankLess(a: [number, number, number], b: [number, number, number]): boolean {
  return a[0] !== b[0] ? a[0] < b[0] : a[1] !== b[1] ? a[1] < b[1] : a[2] < b[2]
}
const expandedExits = ref(new Set<string>())
const groupedTestNodes = computed<GroupedTestRow[]>(() => {
  const rows: GroupedTestRow[] = []
  const byIp = new Map<string, GroupedTestRow>()
  for (const n of clashTest.value?.nodes ?? []) {
    if (!n.exitIp) {
      rows.push({ key: `solo-${rows.length}`, primary: n, children: [] })
      continue
    }
    const g = byIp.get(n.exitIp)
    if (!g) {
      const fresh = { key: n.exitIp, primary: n, children: [] }
      byIp.set(n.exitIp, fresh)
      rows.push(fresh)
    } else if (repRankLess(repRank(n), repRank(g.primary))) {
      g.children.unshift(g.primary) // 被换下的原代表行排在子行最前
      g.primary = n
    } else {
      g.children.push(n)
    }
  }
  return rows
})
function toggleExitGroup(ip: string) {
  const next = new Set(expandedExits.value)
  if (next.has(ip)) next.delete(ip)
  else next.add(ip)
  expandedExits.value = next
}

const clashSubs = computed(() => subscriptions.value.filter((s) => s.kind === 'clash'))
const plainSubs = computed(() => subscriptions.value.filter((s) => s.kind === 'plain'))

/* 卡片文案走词条 key（模块级常量存译文会把语言冻在加载那一刻） */
interface StrategyCard {
  value: string
  labelKey: MessageKey
  descKey: MessageKey
  icon: string
}
const strategyCards: StrategyCard[] = [
  { value: 'proxy_first', labelKey: 'proxies.strategy.proxyFirst.label', descKey: 'proxies.strategy.proxyFirst.desc', icon: 'zap' },
  { value: 'direct_only', labelKey: 'proxies.strategy.directOnly.label', descKey: 'proxies.strategy.directOnly.desc', icon: 'home' },
  { value: 'direct_first', labelKey: 'proxies.strategy.directFirst.label', descKey: 'proxies.strategy.directFirst.desc', icon: 'home' },
  { value: 'proxy_only', labelKey: 'proxies.strategy.proxyOnly.label', descKey: 'proxies.strategy.proxyOnly.desc', icon: 'globe' },
]

/* subscription-userinfo 头 → 人类可读流量摘要（"upload=x; download=y; total=z"）
   调用点在模板渲染与事件回调里，故 t() 取词条不会冻语言 */
function shortTraffic(raw: string): string {
  const get = (k: string) => Number(raw.match(new RegExp(`${k}=(\\d+)`))?.[1] ?? 0)
  const gb = (n: number) => (n / 1024 ** 3).toFixed(n / 1024 ** 3 >= 10 ? 0 : 1)
  const used = get('upload') + get('download')
  const total = get('total')
  if (!total) return t('proxies.sub.trafficUsed', { size: gb(used) })
  return `${gb(used)} / ${total >= 1024 ** 4 ? gb(total / 1024) + ' TB' : gb(total) + ' GB'}`
}

/** 订阅链接只显示前半段：机场链接动辄上百字符，整条铺开会把流量/存活
    挤出可视区（后半段是 token，对人不携带信息），故硬截断到前 26 字符。 */
function shortUrl(url: string): string {
  return url.length > 26 ? `${url.slice(0, 26)}…` : url
}

const enabledCount = computed(() => items.value.filter((p) => p.enabled).length)

const proxyStatusBlock = computed<StructuredBlock<StatusBoardData>>(() => {
  const isRunning = Boolean(clash.value?.running)
  const entryReady = clash.value?.entryReady !== false
  const clashStatus = isRunning ? (entryReady ? 'healthy' : 'critical') : 'inactive'

  const testAlive = clashTest.value?.alive ?? 0
  const testTotal = clashTest.value?.nodes?.length ?? 0
  const probeStatus = testTotal > 0 ? (testAlive > 0 ? 'healthy' : 'warning') : 'unknown'

  const poolActive = enabledCount.value > 0
  const poolStatus = poolActive ? 'healthy' : 'inactive'

  const boardItems: StatusBoardItem[] = [
    {
      id: 'clash-kernel',
      name: t('proxies.section.clash'),
      status: clashStatus,
      statusText: isRunning
        ? (entryReady ? t('structured.statusBoard.healthy') : t('proxies.clash.entryNotReady', { port: clash.value?.port ?? 7890 }))
        : t('proxies.clash.stopped'),
      metrics: [
        { label: t('proxies.port.fixedLabel'), value: clash.value?.port ?? 7890 },
      ],
    },
    {
      id: 'exit-nodes',
      name: t('proxies.clash.testNodes'),
      status: probeStatus,
      statusText: testTotal > 0 ? `${testAlive}/${testTotal}` : t('structured.statusBoard.unknown'),
      metrics: [
        { label: t('structured.coverageMatrix.status.ok'), value: testAlive },
      ],
    },
    {
      id: 'proxy-pool',
      name: t('proxies.hero.title'),
      status: poolStatus,
      statusText: poolActive ? `${enabledCount.value}/${items.value.length}` : t('structured.statusBoard.inactive'),
      metrics: [
        { label: t('proxies.node.enabled'), value: enabledCount.value },
      ],
    },
  ]

  return {
    id: 'proxies-status-board',
    componentId: 'status-board',
    version: '1.0',
    density: 'compact',
    status: 'ready',
    data: {
      groups: [{
        id: 'proxy-overview',
        title: t('structured.statusBoard.title'),
        items: boardItems,
      }],
    },
  }
})

async function load() {
  loading.value = true
  try {
    const [data, evs, clashSt] = await Promise.all([
      proxiesApi.list(),
      proxiesApi.events(80),
      proxiesApi.clashStatus(),
    ])
    items.value = data.items
    strategy.value = data.strategy
    subscriptions.value = data.subscriptions
    events.value = evs
    clash.value = clashSt
    // 选中态回显链：内核在跑的订阅 → 落库的最近显式选中 → 列表最近一条
    // （与后端启动缺省同源）；已删订阅不算数
    if (selectedClashSubId.value === null && clashSubs.value.length > 0) {
      const remembered = clash.value?.selectedSubscriptionId
      const known = remembered != null && clashSubs.value.some((s) => s.id === remembered)
      selectedClashSubId.value =
        runningSubId.value ?? (known ? remembered! : clashSubs.value[clashSubs.value.length - 1]!.id)
    }
  } catch (e) {
    message.error(errorText(e))
  } finally {
    loading.value = false
  }
}

// ─── 订阅（双方式）───

async function addSubscription(kind: 'clash' | 'plain') {
  const url = (kind === 'clash' ? newClashSubUrl.value : newPlainSubUrl.value).trim()
  if (!url) {
    message.warning(t('proxies.sub.urlInvalid'))
    return
  }
  const busy = kind === 'clash' ? addingClashSub : addingPlainSub
  busy.value = true
  // Clash 订阅：内核缺失时后端自动下载（进度弹窗轮询 /clash/install/progress）
  const needKernelWatch =
    kind === 'clash' && !clash.value?.kernel.found && !kernelDownloading.value
  if (needKernelWatch) beginKernelWatchDialog()
  const stopLoading = needKernelWatch ? null : message.loading(t('proxies.sub.saving'))
  try {
    const sub = await proxiesApi.addSubscription(kind, url)
    if (kind === 'clash') {
      newClashSubUrl.value = ''
      selectedClashSubId.value = sub.id
      // 新订阅即用户的最新显式选择，落库与回显/启动缺省同源
      try {
        await proxiesApi.clashSelect(sub.id)
      } catch {
        selectedClashSubId.value = runningSubId.value
        message.warning(t('proxies.sub.switchFailed'))
      }
      const bits = [
        sub.nodes != null
          ? t('proxies.sub.savedNodes', { nodes: sub.nodes })
          : t('proxies.sub.saved'),
      ]
      if (sub.kernelInstalled) {
        bits.push(
          sub.kernelVersion
            ? t('proxies.sub.kernelInstalledVersion', { version: sub.kernelVersion })
            : t('proxies.sub.kernelInstalled'),
        )
      }
      if (sub.warning) {
        // 保存成功但下载验证失败：弹窗给重试入口，同时在顶部状态胶囊给出警告反馈
        subFailKind.value = kind
        subFailError.value = sub.warning
        subFailDialog.value = true
        message.warning(sub.warning, { to: '/proxies' })
      } else {
        if (sub.strategySwitched) bits.push(t('proxies.sub.autoSwitched'))
        message.success(bits.join(' · '), { to: '/proxies' })
      }
    } else {
      newPlainSubUrl.value = ''
      message.success(t('proxies.sub.savedPlain'), { to: '/proxies' })
    }
    await load()
    if (kind === 'clash') {
      await proxyTasks.attach()
      if (testingClash.value) clashTestExpanded.value = true
    }
  } catch (e) {
    // 保存失败：弹窗呈现失败原因 + 建议开启代理重试，同时在顶部状态胶囊给出错误反馈
    subFailKind.value = kind
    subFailError.value = e instanceof Error ? e.message : String(e)
    subFailDialog.value = true
    message.error(errorText(e), { to: '/proxies' })
  } finally {
    stopLoading?.()
    if (needKernelWatch) proxyTasks.stopKernelWatch()
    kernelDialog.value = false
    busy.value = false
  }
}

/** 失败弹窗「重试」：直接再走一次保存（输入框未清空，开好代理后点重试即可） */
function retryAddSubscription() {
  subFailDialog.value = false
  addSubscription(subFailKind.value)
}

const confirmOpen = ref(false)
const confirmTitle = ref('')
const confirmText = ref('')
let confirmResolve: ((ok: boolean) => void) | null = null

watch(confirmOpen, (open) => {
  if (!open && confirmResolve) {
    const resolve = confirmResolve
    confirmResolve = null
    resolve(false)
  }
})

function askConfirm(text: string, title = t('proxies.dialog.confirm')): Promise<boolean> {
  if (confirmResolve) confirmResolve(false)
  confirmTitle.value = title
  confirmText.value = text
  confirmOpen.value = true
  return new Promise<boolean>((resolve) => { confirmResolve = resolve })
}

function finishConfirm(ok: boolean) {
  const resolve = confirmResolve
  confirmResolve = null
  confirmOpen.value = false
  resolve?.(ok)
}

async function removeSubscription(sub: ProxySubscriptionItem) {
  const accepted = sub.deprecated
    ? await askConfirm(
        t('proxies.sub.confirmDeleteDeprecated', { reason: sub.deprecatedReason ?? t('proxies.sub.deprecatedReason') }),
        t('proxies.sub.deleteDeprecatedTitle'),
      )
    : await askConfirm(t('proxies.sub.confirmDelete'))
  if (!accepted) return
  try {
    await proxiesApi.removeSubscription(sub.id)
    if (selectedClashSubId.value === sub.id) selectedClashSubId.value = null
    message.success(t('proxies.sub.deleted', { name: sub.label || sub.url }))
    await load()
  } catch (e) {
    message.error(errorText(e))
  }
}

/** 打开编辑弹窗：名称与链接一起呈现，改名换链一次完成。
 *  列表里的链接是掩码（token 不外泄），编辑时才向服务端显式取一次完整链接。 */
async function openEditSubscription(sub: ProxySubscriptionItem) {
  editSub.value = sub
  editLabel.value = sub.label ?? ''
  editUrl.value = ''
  editAutoRefresh.value = sub.autoRefresh !== false
  editDialog.value = true
  try {
    const res = await proxiesApi.revealSubscriptionUrl(sub.id)
    if (editSub.value?.id === sub.id && !editUrl.value) editUrl.value = res.url
  } catch {
    // 取不到（密钥不可用 / 订阅已删）：留空让用户重填，不阻塞弹窗
    message.warning(t('proxies.sub.urlUnavailable'))
  }
}

/** 保存编辑：链接变更的 Clash 订阅由后端自动重拉（直连优先，失败借道已保存代理） */
async function saveEditSubscription() {
  const sub = editSub.value
  if (!sub) return
  const url = editUrl.value.trim()
  if (!/^https?:\/\//i.test(url)) {
    message.warning(t('proxies.sub.urlInvalid'))
    return
  }
  editingSub.value = true
  const finish = message.loading(t('proxies.sub.saving'))
  try {
    const res = await proxiesApi.updateSubscription(sub.id, {
      label: editLabel.value,
      url,
      autoRefresh: editAutoRefresh.value,
    })
    editDialog.value = false
    if (res.synced) {
      const parts = [t('proxies.sub.nodesCount', { n: res.nodes ?? 0 })]
      if (res.traffic) parts.push(shortTraffic(res.traffic))
      message.success(t('proxies.sub.editedSynced', { parts: parts.join(' · ') }))
    } else if (res.warning) {
      message.warning(res.warning)
    } else {
      message.success(t('proxies.sub.edited'))
    }
    await load()
  } catch (e) {
    message.error(errorText(e))
  } finally {
    finish()
    editingSub.value = false
  }
}

/** 重新拉取订阅：下载新配置 + 账本收敛，配置有变化自动重启内核生效 */
async function syncSubscription(sub: ProxySubscriptionItem, trafficOnly = false) {
  if (syncingSubs.value.has(sub.id) || syncAllRunning.value) return
  syncingSubs.value.set(sub.id, trafficOnly ? 'traffic' : 'sync')
  const finish = message.loading(t(trafficOnly ? 'proxies.sub.refreshingTraffic' : 'proxies.sub.syncing'))
  try {
    if (trafficOnly) {
      const { traffic } = await proxiesApi.refreshSubscriptionTraffic(sub.id)
      const current = subscriptions.value.find(item => item.id === sub.id)
      if (current) current.lastStats = { ...current.lastStats, traffic }
      message.success(t('proxies.sub.trafficResult', { usage: shortTraffic(traffic) }))
      return
    }
    const res = await proxiesApi.syncSubscription(sub.id)
    const parts = [t('proxies.sub.nodesCount', { n: res.nodes ?? 0 })]
    if (res.traffic) parts.push(shortTraffic(res.traffic))
    const summary = { parts: parts.join(' · ') }
    message.success(
      [
        res.restarted
          ? t('proxies.sub.syncedRestarted', summary)
          : t('proxies.sub.synced', summary),
        res.strategySwitched ? t('proxies.sub.autoSwitched') : '',
      ]
        .filter(Boolean)
        .join(' · '),
    )
    await load()
  } catch (e) {
    message.error(errorText(e))
  } finally {
    finish()
    syncingSubs.value.delete(sub.id)
  }
}

/** 全部更新：顺序重拉每条订阅；进度在 proxyTasks store（切页不丢），
 * 顶部状态胶囊任务位全程展示，完成后回到本页自动刷新列表 */
const syncAllRunning = computed(() => syncAll.value !== null)

async function syncAllSubscriptions() {
  if (syncAllRunning.value) return
  if (!clashSubs.value.length) {
    message.info(t('proxies.sub.emptyClash'))
    return
  }
  await proxyTasks.startSyncAll(
    clashSubs.value.map((s) => ({ id: s.id, label: s.label })),
  )
  await load()
}

async function importPlainSubscription(sub: ProxySubscriptionItem) {
  importingPlainId.value = sub.id
  const finish = message.loading(t('proxies.plain.importToast'))
  try {
    const stats = await proxiesApi.importSubscription(sub.id)
    const counts = { added: stats.added, skipped: stats.skipped }
    const importedText =
      stats.checked !== undefined
        ? t('proxies.plain.importedChecked', {
            ...counts,
            alive: stats.alive ?? 0,
            checked: stats.checked,
          })
        : t('proxies.plain.imported', counts)
    message.success(
      stats.strategySwitched
        ? `${importedText} · ${t('proxies.sub.autoSwitched')}`
        : importedText,
    )
    await load()
  } catch (e) {
    message.error(errorText(e))
  } finally {
    finish()
    importingPlainId.value = null
  }
}

// ─── 策略 / 节点池 ───

async function saveRouting(change: Pick<ProxyStrategy, 'strategy'> | { followTun: boolean }) {
  if (strategySaving.value) return
  if ('strategy' in change && !strategy.value.followTun && strategy.value.strategy === change.strategy) return
  strategySaving.value = true
  try {
    strategy.value = await proxiesApi.setStrategy(change)
    invalidateGetCache('/proxies')
    message.success(t('proxies.strategy.updated'))
  } catch (e) {
    message.error(errorText(e))
  } finally {
    strategySaving.value = false
  }
}

/* ── 直连模式加速器建议弹窗 ──
   直连的成败系于本机网络环境，首次使用（点选直连卡，或进页时已处于直连）
   自动弹一次，卡右上角 i 随时可重看。武装 = 直连态 × 未看过标志，两条件
   任意先后到达都成立（settings 拉取与本页 load 无时序保证）。
   避让新手导览：导览开着或尚未决出（onboarding 未拉到/首启待弹）时不弹，
   等导览关闭再延时浮出——两条蒙层永不叠现。
   打开即落 ui.direct_notice_seen 标志（幂等，ProductTour 同款兜底）。 */
const settingsStore = useSettingsStore()
const tourStore = useTourStore()
const directInfoOpen = ref(false)
const directNoticeArmed = ref(false)
let directNoticeTimer: number | undefined

watch(
  [() => settingsStore.directNoticeSeen, () => strategy.value.strategy, () => strategy.value.followTun],
  ([seen, mode, follow]) => {
    directNoticeArmed.value = seen === false && mode === 'direct_only' && !follow
  },
  { immediate: true },
)

watch(directInfoOpen, (open) => {
  if (open) void settingsStore.markDirectNoticeSeen()
})

watch(
  [directNoticeArmed, () => tourStore.open, () => settingsStore.onboardingDone],
  ([armed, tourOpen, onboarded]) => {
    if (!armed || tourOpen || onboarded === false || onboarded === null) {
      window.clearTimeout(directNoticeTimer)
      return
    }
    window.clearTimeout(directNoticeTimer)
    directNoticeTimer = window.setTimeout(() => {
      if (
        directNoticeArmed.value &&
        !tourStore.open &&
        strategy.value.strategy === 'direct_only' &&
        settingsStore.directNoticeSeen === false
      ) {
        directInfoOpen.value = true
      }
    }, 600)
  },
  { immediate: true },
)

onUnmounted(() => window.clearTimeout(directNoticeTimer))

/* 后端侧策略变更（订阅导入自动切换 / 另一端）：SSE 通知 → 本页即时重读，
   卡片高亮不再停在旧值等刷新（写请求不清 GET 缓存，重读前先失效） */
watch(
  () => settingsStore.backendChangeTick,
  () => {
    if (settingsStore.backendChangeKeys.includes('proxy.strategy') && !strategySaving.value) {
      invalidateGetCache('/proxies')
      void load()
    }
  },
)

const portInput = ref<HTMLInputElement>()
const choosingPort = ref(false)
const fixedMode = computed(() => choosingPort.value || strategy.value.clashPortMode === 'fixed')
const savingPort = ref(false)

async function saveClashPortMode(mode: string | number, input?: HTMLInputElement) {
  if (savingPort.value) return
  const fixed = mode === 'fixed'
  const port = Number(input ? input.value : strategy.value.clashPort || clash.value?.port)
  if (fixed && (!Number.isInteger(port) || port < 1024 || port > 65535)) {
    choosingPort.value = true
    if (input) message.warning(t('proxies.port.invalid'))
    await nextTick()
    portInput.value?.focus()
    return
  }
  choosingPort.value = false
  if (!fixed && strategy.value.clashPortMode === 'auto') return
  savingPort.value = true
  const close = message.loading(t('proxies.port.saving'))
  try {
    strategy.value = await proxiesApi.setStrategy(fixed
      ? { clashPortMode: 'fixed', clashPort: port }
      : { clashPortMode: 'auto' })
    message.success(t('proxies.port.updated'))
  } catch (e) {
    if (input) input.value = String(strategy.value.clashPort ?? '')
    message.error(errorText(e))
  } finally {
    close()
    savingPort.value = false
  }
}

/* ── 自动维护开关（内核自启 / 自动节点体检）──
   随 GET /proxies 的 strategy 一并下发；undefined（未拉到）按开处理，
   与后端默认值一致。手动「检测节点」走 force 路径，不受体检开关影响。 */
const switchesSaving = ref(false)

async function toggleProxySwitch(field: 'autostart' | 'healthAuto', on: boolean) {
  if (switchesSaving.value) return
  switchesSaving.value = true
  const prev = strategy.value[field]
  strategy.value[field] = on
  try {
    strategy.value = await proxiesApi.setStrategy({ [field]: on } as Partial<ProxyStrategy>)
  } catch {
    strategy.value[field] = prev
    message.error(t('proxies.auto.failed'))
  } finally {
    switchesSaving.value = false
  }
}

async function addNodes(batch: boolean) {
  if (addingNodes.value) return
  const input = batch ? batchInput : singleInput
  const raw = input.value.trim()
  if (!raw) {
    message.warning(t('proxies.node.enterAddress'))
    return
  }
  addingNodes.value = true
  const finish = message.loading(t('proxies.node.adding'))
  try {
    const res = await proxiesApi.add(raw)
    message.success(batch ? t('proxies.node.addedCount', { n: res.added }) : t('proxies.node.added'))
    if (input.value.trim() === raw) input.value = ''
    await load()
  } catch (e) {
    message.error(errorText(e))
  } finally {
    finish()
    addingNodes.value = false
  }
}

async function toggle(item: ProxyItem) {
  if (togglingId.value === item.id) return
  togglingId.value = item.id
  try {
    await proxiesApi.update(item.id, { enabled: !item.enabled })
    message.success(t(item.enabled ? 'proxies.node.disabled' : 'proxies.node.enabled'))
    await load()
  } catch (e) {
    message.error(errorText(e))
  } finally {
    togglingId.value = null
  }
}

async function remove(item: ProxyItem) {
  if (!(await askConfirm(t('proxies.node.confirmDelete', { url: item.url })))) return
  try {
    await proxiesApi.remove(item.id)
    message.success(t('proxies.node.deleted'))
    await load()
  } catch (e) {
    message.error(errorText(e))
  }
}

async function clearAll() {
  const ids = items.value.map(item => item.id)
  if (!(await askConfirm(t('proxies.node.confirmClear', { n: ids.length })))) return
  const finish = message.loading(t('proxies.node.removing', { n: ids.length }))
  try {
    const result = await proxiesApi.removeBatch(ids)
    message.success(t('proxies.node.cleared', { n: result.removed }))
    await load()
  } catch (e) {
    message.error(errorText(e))
  } finally {
    finish()
  }
}

async function test(item: ProxyItem) {
  testingId.value = item.id
  const finish = message.loading(t('proxies.node.checking'))
  try {
    const res = await proxiesApi.test(item.id)
    if (res.status === 'ok') message.success(t('proxies.node.testOk', { ms: res.latencyMs ?? '—' }))
    else {
      message.error(
        t('proxies.node.testFailed', {
          error: res.testError ?? t('proxies.node.unknownError'),
        }),
      )
    }
    await load()
  } catch (e) {
    message.error(errorText(e))
  } finally {
    finish()
    testingId.value = null
  }
}

async function testAll() {
  testingAll.value = true
  const stopLoading = message.loading(t('proxies.node.checking'))
  try {
    const { items: checked } = await proxiesApi.testAll()
    const ok = checked.filter(item => item.status === 'ok').length
    const result = t('proxies.node.testAllDone', { ok, total: checked.length })
    if (!checked.length) message.warning(t('proxies.node.noneChecked'))
    else if (!ok) message.error(result)
    else if (ok < checked.length) message.warning(result)
    else message.success(result)
    await load()
  } catch (e) {
    message.error(errorText(e))
  } finally {
    stopLoading()
    testingAll.value = false
  }
}

// ─── Clash ───

async function installKernel() {
  installing.value = true
  beginKernelWatchDialog()
  try {
    const res = await proxiesApi.clashInstall()
    proxyTasks.stopKernelWatch()
    if (res.ok) {
      kernelProgress.value = 100
      message.success(t('proxies.kernel.installOk', { version: res.version ?? '' }))
      setTimeout(() => (kernelDialog.value = false), 600)
    } else {
      message.error(res.error ? errorText(res.error) : t('proxies.kernel.installFailed'))
      kernelDialog.value = false
    }
    clash.value = await proxiesApi.clashStatus()
  } catch (e) {
    proxyTasks.stopKernelWatch()
    kernelDialog.value = false
    message.error(errorText(e))
  } finally {
    installing.value = false
  }
}

async function startClash() {
  const usableSubs = clashSubs.value.filter((s) => !s.deprecated)
  if (clashSubs.value.length === 0) {
    message.warning(t('proxies.clash.needSub'))
    return
  }
  if (usableSubs.length === 0) {
    message.error(t('proxies.clash.allDeprecated'))
    return
  }
  // 选中的订阅若已废弃，回退到最近一条可用订阅
  const selected = clashSubs.value.find((s) => s.id === selectedClashSubId.value)
  if (selected?.deprecated) {
    selectedClashSubId.value = usableSubs[usableSubs.length - 1]!.id
    message.warning(t('proxies.clash.switchedToUsable'))
  }
  starting.value = true
  const finish = message.loading(t('proxies.clash.starting'))
  try {
    const status = await proxiesApi.clashStart(selectedClashSubId.value ?? undefined)
    if (status.fallbackFrom) {
      // 请求的订阅取不到节点配置，后端已自动换其他订阅拉起内核
      message.warning(
        t('proxies.clash.startedFallback', {
          from: status.fallbackFrom.label ?? `#${status.fallbackFrom.id}`,
          to: status.subscription?.label ?? status.subscription?.id ?? '',
          port: status.port ?? '—',
        }),
      )
    } else {
      message.success(t('proxies.clash.started', { port: status.port ?? '—' }))
    }
    clash.value = await proxiesApi.clashStatus()
  } catch (e) {
    message.error(errorText(e))
  } finally {
    finish()
    starting.value = false
  }
}

async function stopClash() {
  if (stopping.value) return
  stopping.value = true
  const finish = message.loading(t('proxies.clash.stopping'))
  try {
    await proxiesApi.clashStop()
    proxyTasks.clearTest()
    message.success(t('proxies.clash.hasStopped'))
    clash.value = await proxiesApi.clashStatus()
  } catch (e) {
    message.error(errorText(e))
  } finally {
    finish()
    stopping.value = false
  }
}

/** 启动检测：后端立即返回会话快照，探测在后台推进；面板展开看逐节点过程 */
async function runClashTest() {
  clashTestExpanded.value = true
  await proxyTasks.startTest()
}

/** 检测收场后的订阅列表刷新：废弃标记是会话快照的派生量，落在页面数据侧 */
watch(
  () => clashTest.value?.phase,
  async (phase, prev) => {
    if (phase === 'done' && prev && prev !== 'done') await load()
  },
)

onMounted(async () => {
  await load()
  void loadJobRuns() // 作业台账：进页即拉（不阻塞首屏渲染）
  void loadHealthRuns() // 体检台账：进页即拉（不阻塞首屏渲染）
  // 进页恢复检测会话：进行中则续上轮询与顶部状态胶囊任务位（离开页面检测照常推进），
  // 最近一次结果直接展示；无会话（idle/请求失败）不显示面板
  void proxyTasks.attach()
  // 内核下载进行中（手动安装 / 保存订阅触发）：续上进度弹窗与任务位
  await proxyTasks.attachKernel()
  if (kernelDownloading.value) kernelDialog.value = true
})

/* ── 作业台账（proxy_job_runs）：每次真实出网作业一行，含捆绑包直调等
   任务记录里没有的行；行点击展开该次的出口 × 端点聚合——排障看失败
   集中在哪条出口 ── */
const jobRuns = ref<ProxyJobRunsPayload | null>(null)
const jobRunsLoading = ref(false)
const expandedRunId = ref<number | null>(null)
const runExits = ref<Record<number, ProxyRunExitRow[]>>({})

/* 状态只渲染不推导：key 存模块常量，译文渲染期取（与后端 STATUS_* 一一对应） */
const JOB_RUN_STATUS_KEYS: Record<string, string> = {
  running: 'proxies.jobruns.status.running',
  success: 'proxies.jobruns.status.success',
  partial: 'proxies.jobruns.status.partial',
  failed: 'proxies.jobruns.status.failed',
  interrupted: 'proxies.jobruns.status.interrupted',
}

function jobRunStatusLabel(status: string): string {
  const key = JOB_RUN_STATUS_KEYS[status]
  return key ? t(key as MessageKey) : status
}

async function loadJobRuns(manual = false) {
  if (jobRunsLoading.value) return
  jobRunsLoading.value = true
  try {
    jobRuns.value = await proxypoolApi.jobRuns(30)
    expandedRunId.value = null
    runExits.value = {}
    if (manual) message.success(t('proxies.jobruns.updated', { n: jobRuns.value.items.length }))
  } catch (e) {
    message.error(errorText(e))
  } finally {
    jobRunsLoading.value = false
  }
}

async function toggleRun(id: number) {
  if (expandedRunId.value === id) {
    expandedRunId.value = null
    return
  }
  expandedRunId.value = id
  if (runExits.value[id]) return
  try {
    const detail = await proxypoolApi.jobRun(id)
    if (expandedRunId.value === id) runExits.value[id] = detail.exits
  } catch (e) {
    if (expandedRunId.value === id) expandedRunId.value = null
    message.error(errorText(e))
  }
}

function jobRunDuration(ms: number | null): string {
  if (ms == null) return '—'
  const s = Math.round(ms / 1000)
  return s < 90 ? `${s}s` : `${Math.floor(s / 60)}m${s % 60}s`
}

/* ── 最近体检（系统侧体检台账）：一次体检一行，周期自动与手动触发同列；
   结论字段都可能缺（该轮还没有结论），缺时显示 —。读不到台账保持空态，
   不拦页面其余部分 ── */
const healthRuns = ref<PoolHealthRunsPayload | null>(null)
const healthRunsLoading = ref(false)

function healthRunSource(channel: string): string {
  return channel === 'manual'
    ? t('proxies.healthruns.sourceManual')
    : t('proxies.healthruns.sourceScheduled')
}

async function loadHealthRuns() {
  healthRunsLoading.value = true
  try {
    healthRuns.value = await poolHealthApi.healthRuns(10)
  } catch {
    /* 读不到体检台账不拦页面其余部分 */
  } finally {
    healthRunsLoading.value = false
  }
}
</script>

<template>
  <section class="proxyx-page">
    <!-- Hero -->
    <div class="proxyx-hero">
      <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5" width="30" height="30">
        <circle cx="12" cy="12" r="10" />
        <line x1="2" y1="12" x2="22" y2="12" />
        <path d="M12 2a15.3 15.3 0 0 1 4 10 15.3 15.3 0 0 1-4 10 15.3 15.3 0 0 1-4-10 15.3 15.3 0 0 1 4-10z" />
      </svg>
      <div>
        <h2>{{ t('proxies.hero.title') }}</h2>
        <p>{{ t('proxies.hero.subtitle') }}</p>
      </div>
    </div>

    <!-- 运行状态总览看板（HSUI 结构化组件复用） -->
    <div class="proxyx-section">
      <StructuredRenderer :block="proxyStatusBlock" />
    </div>

    <!-- 路由策略 -->
    <div class="proxyx-section" data-section="proxies.section.routing">
      <div class="proxyx-section-title">
        <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="16" height="16">
          <path d="M12 22c4-2 8-4 8-10V5l-8-3-8 3v7c0 6 4 8 8 10z" />
        </svg>
        <span>{{ t('proxies.section.routing') }}</span>
      </div>
      <div class="proxyx-follow">
        <HlSwitch
          :model-value="strategy.followTun === true"
          :disabled="strategySaving || !strategy.strategy"
          accent
          :label="t('proxies.strategy.followTun')"
          @update:model-value="(followTun: boolean) => saveRouting({ followTun })"
        />
        <span>{{ t('proxies.strategy.followHint') }}</span>
      </div>
      <div class="proxyx-strategy-grid">
        <div
          v-for="card in strategyCards"
          :key="card.value"
          class="proxyx-strategy-slot"
        >
          <button
            class="proxyx-strategy-card"
            :class="{ active: strategy.strategy === card.value }"
            :disabled="strategySaving"
            @click="saveRouting({ strategy: card.value })"
          >
            <span class="proxyx-strategy-state" :class="strategy.strategy === card.value ? 'is-on' : 'is-off'">
              <svg v-if="strategy.strategy === card.value" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.5" stroke-linecap="round" stroke-linejoin="round" width="14" height="14">
                <path d="M22 11.08V12a10 10 0 1 1-5.93-9.14" />
                <polyline points="22 4 12 14.01 9 11.01" />
              </svg>
              <svg v-else viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.5" stroke-linecap="round" stroke-linejoin="round" width="14" height="14">
                <circle cx="12" cy="12" r="10" />
                <line x1="4.93" y1="4.93" x2="19.07" y2="19.07" />
              </svg>
              {{ t(strategy.strategy === card.value ? 'proxies.strategy.on' : 'proxies.strategy.off') }}
            </span>
            <span class="proxyx-strategy-label">{{ t(card.labelKey) }}</span>
            <span class="proxyx-strategy-desc" v-html="t(card.descKey)" />
          </button>
          <button
            v-if="card.value === 'direct_only'"
            class="proxyx-strategy-info"
            type="button"
            :aria-label="t('proxies.strategy.directOnly.infoTitle')"
            :title="t('proxies.strategy.directOnly.infoTitle')"
            @click="directInfoOpen = true"
          >
            <HlIcon name="info" :size="13" />
          </button>
        </div>
      </div>
    </div>

    <!-- Clash 接入 -->
    <div class="proxyx-section" data-section="proxies.section.clash">
      <div class="proxyx-section-header">
        <div class="proxyx-section-title">
          <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="16" height="16">
            <polygon points="13 2 3 14 12 14 11 22 21 10 12 10 13 2" />
          </svg>
          <span>{{ t('proxies.section.clash') }}</span>
        </div>
        <div class="proxyx-section-actions">
          <HlButton
            v-if="clashTest || clash?.running"
            art="outline"
            tone="blue"
            size="sm"
            :disabled="testingClash || !clash?.running"
            :title="clash?.running ? '' : t('proxies.clash.notRunningTitle')"
            @click="runClashTest"
          >
            <span v-if="clashTest && testingClash" class="pxtest-run">
              <span v-if="clashTest.phase === 'running'" class="pxtest-run__bar">
                <span class="pxtest-run__fill" :style="{ width: clashTestPct + '%' }" />
              </span>
              <span class="pxtest-run__label">{{
                clashTest.phase === 'running'
                  ? t('proxies.clash.testingProgress', { done: clashTest.probed, total: clashTest.toProbe ?? 0 })
                  : t('proxies.clash.queued')
              }}</span>
            </span>
            <template v-else>{{ t('proxies.clash.testNodes') }}</template>
          </HlButton>
        </div>
      </div>

      <div class="proxyx-clash">
        <div class="proxyx-clash-status">
          <span class="tag" :class="clash?.running ? (clash?.entryReady === false ? 'tag--danger' : 'tag--success') : ''">
            {{ clashRunningText }}
          </span>
          <span class="tag" :class="clash?.kernel.found ? 'tag--accent' : 'tag--danger'">
            {{ t(clash?.kernel.found ? 'proxies.kernel.ready' : 'proxies.kernel.missing') }}
          </span>
          <span v-if="clash?.version" class="tag">{{ clash.version.slice(0, 36) }}</span>
          <span class="proxyx-clash-port">
            <span class="proxyx-port-status">
              {{ strategy.clashPortMode === 'auto'
                ? t('proxies.port.autoStatus', { port: clash?.running ? clash.port ?? '—' : t('proxies.port.stopped') })
                : t('proxies.port.fixedStatus', { port: strategy.clashPort ?? t('proxies.port.stopped') }) }}
            </span>
            <details class="proxyx-port-advanced">
              <summary>{{ t('proxies.port.advanced') }}</summary>
              <div class="proxyx-port-advanced__body" :inert="savingPort" :aria-busy="savingPort">
                <HlSegmented
                  :model-value="fixedMode ? 'fixed' : 'auto'"
                  :options="portModeOptions"
                  @update:model-value="saveClashPortMode"
                />
                <label v-if="fixedMode" for="clash-port-input">
                  {{ t('proxies.port.fixedLabel') }}
                </label>
                <input
                  v-if="fixedMode"
                  ref="portInput"
                  id="clash-port-input"
                  :value="strategy.clashPort || ''"
                  class="pxinput pxinput--sm proxyx-clash-port__input"
                  type="number"
                  min="1024"
                  max="65535"
                  :title="t('proxies.port.title')"
                  placeholder="1024–65535"
                  @change="saveClashPortMode('fixed', $event.target as HTMLInputElement)"
                  @keydown.enter="portInput?.blur()"
                />
              </div>
            </details>
          </span>
        </div>

        <!-- 自动维护开关：内核随服务自启 / 定期节点体检（手动检测不受闸） -->
        <div class="proxyx-clash-row proxyx-clash-switches">
          <HlSwitch
            :model-value="strategy.autostart !== false"
            accent
            :disabled="switchesSaving"
            :label="t('proxies.auto.autostartLabel')"
            :title="t('proxies.auto.autostartHint')"
            @update:model-value="(on: boolean) => toggleProxySwitch('autostart', on)"
          />
          <HlSwitch
            :model-value="strategy.healthAuto !== false"
            accent
            :disabled="switchesSaving"
            :label="t('proxies.auto.healthLabel')"
            :title="t('proxies.auto.healthHint')"
            @update:model-value="(on: boolean) => toggleProxySwitch('healthAuto', on)"
          />
        </div>

        <div class="proxyx-clash-row">
          <template v-if="!clash?.kernel.found">
            <HlButton art="outline" tone="green" size="sm" :disabled="installing" :loading="installing" @click="installKernel">
              <HlIcon v-if="!installing" name="download" />
              {{ t(installing ? 'proxies.kernel.downloading' : 'proxies.kernel.autoDownload') }}
            </HlButton>
            <span class="proxyx-hint">{{ t('proxies.kernel.orPlaceManual', { dir: clash?.kernelDir ?? '' }) }}</span>
          </template>
          <template v-else>
            <span v-if="clash.kernel.path" class="proxyx-hint">{{ t('proxies.kernel.pathHint', { path: clash.kernel.path }) }}</span>
          </template>
        </div>

        <!-- Clash 订阅（长期保存，可多条；废弃订阅红标置灰，方便快速定位） -->
        <div class="proxyx-sub-toolbar">
          <HlButton
            art="outline"
            tone="blue"
            size="sm"
            :disabled="syncAllRunning || syncingSubs.size > 0"
            :loading="syncAllRunning"
            @click="syncAllSubscriptions"
          >
            <HlIcon v-if="!syncAllRunning" name="refresh" />
            {{ t(syncAllRunning ? 'proxies.sub.syncAllRunningLabel' : 'proxies.sub.syncAll') }}
          </HlButton>
          <span v-if="syncAll" class="proxyx-hint">
            {{ t('proxies.sub.syncAllRunning', { done: syncAll.done, total: syncAll.total }) }}
          </span>
        </div>
        <p class="proxyx-hint proxyx-sub-pool-hint">{{ t('proxies.sub.poolHint') }}</p>
        <div class="proxyx-sub-list">
          <label
            v-for="sub in clashSubs"
            :key="sub.id"
            class="proxyx-sub-item"
            :class="{ active: selectedClashSubId === sub.id, deprecated: sub.deprecated }"
          >
            <input
              v-model="selectedClashSubId"
              type="radio"
              :value="sub.id"
              name="clash-sub"
              :disabled="sub.deprecated || switchingSub"
              @change="onClashSubChange(sub)"
            />
            <span v-if="sub.deprecated" class="tag tag--danger proxyx-sub-deprecated" :title="sub.deprecatedReason ?? ''">
              {{ t('proxies.sub.deprecated') }}
            </span>
            <span v-if="sub.label" class="tag">{{ sub.label }}</span>
            <span class="proxyx-sub-url mono">{{ shortUrl(sub.url) }}</span>
            <span v-if="sub.lastStats?.traffic" class="proxyx-sub-hint">{{ shortTraffic(sub.lastStats.traffic) }}</span>
            <span v-if="sub.lastStats?.alive !== undefined && sub.lastStats.total !== undefined" class="tag proxyx-sub-alive">
              {{ t('proxies.sub.aliveTag', { alive: sub.lastStats.alive, total: sub.lastStats.total }) }}
            </span>
            <div class="proxyx-sub-actions">
              <button class="pxbtn pxbtn--sm" @click.prevent="openEditSubscription(sub)">{{ t('proxies.sub.edit') }}</button>
              <button class="pxbtn pxbtn--sm" :disabled="syncingSubs.has(sub.id) || syncAllRunning" :aria-busy="syncingSubs.get(sub.id) === 'traffic' || undefined" @click.prevent="syncSubscription(sub, true)">
                <span v-if="syncingSubs.get(sub.id) === 'traffic'" class="hl-spinner hl-spinner--inline" aria-hidden="true" />
                {{ t('proxies.sub.refreshTraffic') }}
              </button>
              <button class="pxbtn pxbtn--sm" :disabled="syncingSubs.has(sub.id) || syncAllRunning" :aria-busy="syncingSubs.get(sub.id) === 'sync' || undefined" @click.prevent="syncSubscription(sub)">
                <span v-if="syncingSubs.get(sub.id) === 'sync'" class="hl-spinner hl-spinner--inline" aria-hidden="true" />
                {{ t(syncingSubs.get(sub.id) === 'sync' ? 'proxies.sub.syncing' : 'proxies.sub.refetch') }}
              </button>
              <button class="pxbtn pxbtn--sm pxbtn--danger" @click.prevent="removeSubscription(sub)">{{ t('proxies.action.delete') }}</button>
            </div>
          </label>
          <div v-if="clashSubs.length === 0" class="proxyx-sub-empty">
            {{ t('proxies.sub.emptyClash') }}
          </div>
          <div v-else-if="clashSubs.every((s) => s.deprecated)" class="proxyx-sub-empty proxyx-sub-empty--danger">
            {{ t('proxies.sub.allDeprecated') }}
          </div>
        </div>
        <div class="proxyx-add-row">
          <input
            v-model="newClashSubUrl"
            :type="showClashSubUrl ? 'text' : 'password'"
            class="pxinput"
            :placeholder="t('proxies.sub.clashPlaceholder')"
            @keyup.enter="addSubscription('clash')"
          />
          <button
            type="button"
            class="pxbtn pxbtn--sm"
            :title="t(showClashSubUrl ? 'proxies.sub.hideUrl' : 'proxies.sub.showUrl')"
            :aria-label="t(showClashSubUrl ? 'proxies.sub.hideUrl' : 'proxies.sub.showUrl')"
            @click="showClashSubUrl = !showClashSubUrl"
          >
            <HlIcon :name="showClashSubUrl ? 'eye-off' : 'eye'" />
          </button>
          <HlButton art="outline" tone="green" size="sm" :disabled="addingClashSub" :loading="addingClashSub" @click="addSubscription('clash')">
            <HlIcon v-if="!addingClashSub" name="plus" />
            {{ t('proxies.sub.save') }}
          </HlButton>
        </div>

        <div class="proxyx-clash-row">
          <HlButton
            art="outline"
            size="sm"
            :disabled="starting || clash?.running || !clash?.kernel.found || clashSubs.length === 0"
            :loading="starting"
            :title="clash?.running ? t('proxies.clash.startRunningTitle') : ''"
            @click="startClash"
          >
            <HlIcon v-if="!starting" name="play" />
            {{ t('proxies.clash.start') }}
          </HlButton>
          <HlButton art="outline" tone="dark" size="sm" :disabled="!clash?.running || stopping" :loading="stopping" @click="stopClash">
            {{ t('proxies.clash.stop') }}
          </HlButton>
          <span class="proxyx-hint">{{
            t(clash?.running ? 'proxies.clash.startHintRunning' : 'proxies.clash.startHint')
          }}</span>
        </div>

        <!-- Clash 节点检测结果（存活=Steam 端点 200；冷却期节点沿用账本状态）。
             收起只折叠展示，后台检测照常推进，再展开继续看逐节点过程 -->
        <div v-if="clashTest && clashTest.phase !== 'idle'" class="proxyx-test-panel">
          <div class="proxyx-test-panel__head">
            <span v-if="clashTestSubLabel" class="tag">
              {{ t('proxies.clash.testSubTag', { name: clashTestSubLabel }) }}
            </span>
            <span v-if="clashTest.phase === 'failed'" class="tag tag--danger">
              {{ t('proxies.clash.testFailed') }}
            </span>
            <span
              v-else-if="clashTest.phase === 'done'"
              class="tag"
              :class="clashTest.alive > 0 ? 'tag--success' : 'tag--danger'"
            >
              {{ t('proxies.clash.aliveTag', { alive: clashTest.alive, total: clashTest.total ?? 0 }) }}
            </span>
            <span v-else class="tag">
              {{ t('proxies.clash.testingProgress', { done: clashTest.probed, total: clashTest.toProbe ?? 0 }) }}
            </span>
            <span v-if="clashTest.phase === 'done' && clashTest.alive < (clashTest.total ?? 0)" class="tag">
              {{ t('proxies.clash.uniqueExits', { n: clashTest.aliveUnique ?? 0 }) }}
            </span>
            <span v-if="clashTestSkipped > 0" class="tag">
              {{ t('proxies.clash.cooldownSkipped', { n: clashTestSkipped }) }}
            </span>
            <span class="proxyx-test-panel__spring" />
            <button class="pxbtn pxbtn--sm" @click="clashTestExpanded = !clashTestExpanded">
              {{ t(clashTestExpanded ? 'proxies.clash.collapse' : 'proxies.clash.expand') }}
            </button>
          </div>
          <div v-if="clashTest.phase === 'failed' && clashTest.error" class="proxyx-hint">{{ clashTest.error }}</div>
          <div v-show="clashTestExpanded" class="proxyx-table-wrap">
          <table class="proxyx-table">
            <thead>
              <tr>
                <th>{{ t('proxies.node.colAddress') }}</th>
                <th style="width: 130px">{{ t('proxies.node.colExitIp') }}</th>
                <th style="width: 90px">Steam</th>
                <th style="width: 110px">{{ t('proxies.node.colStatus') }}</th>
                <th style="width: 90px">{{ t('proxies.node.colDuration') }}</th>
              </tr>
            </thead>
            <tbody>
              <template v-for="g in groupedTestNodes" :key="g.key">
                <tr>
                  <td class="mono">
                    {{ g.primary.name }}
                    <button
                      v-if="g.children.length"
                      class="pxbtn pxbtn--sm proxyx-exit-toggle"
                      @click="toggleExitGroup(g.key)"
                    >
                      {{ t('proxies.clash.sameExitGroup', { n: g.children.length }) }}
                    </button>
                  </td>
                  <td class="mono">{{ g.primary.exitIp ?? '—' }}</td>
                  <td>
                    <span class="tag" :class="g.primary.alive ? 'tag--success' : 'tag--danger'">
                      {{ t(g.primary.alive ? 'proxies.clash.reachable' : 'proxies.clash.unreachable') }}
                    </span>
                  </td>
                  <td>
                    <span v-if="g.primary.cooling" class="tag" :title="t('proxies.clash.coolingTitle')">
                      {{ t('proxies.clash.cooling') }}
                    </span>
                    <span v-else-if="g.primary.alive" class="tag tag--success">{{ t('proxies.clash.healthy') }}</span>
                    <span v-else class="tag tag--danger">{{ t('proxies.clash.unavailable') }}</span>
                  </td>
                  <td class="mono">{{ g.primary.ms !== null ? `${g.primary.ms}ms` : '—' }}</td>
                </tr>
                <tr
                  v-for="c in g.children"
                  v-show="expandedExits.has(g.key)"
                  :key="`${g.key}-${c.name}`"
                  class="proxyx-exit-child"
                >
                  <td class="mono">{{ c.name }}</td>
                  <td class="mono">{{ c.exitIp ?? '—' }}</td>
                  <td>
                    <span class="tag" :class="c.alive ? 'tag--success' : 'tag--danger'">
                      {{ t(c.alive ? 'proxies.clash.reachable' : 'proxies.clash.unreachable') }}
                    </span>
                  </td>
                  <td>
                    <span v-if="c.cooling" class="tag" :title="t('proxies.clash.coolingTitle')">
                      {{ t('proxies.clash.cooling') }}
                    </span>
                    <span v-else-if="c.alive" class="tag tag--success">{{ t('proxies.clash.healthy') }}</span>
                    <span v-else class="tag tag--danger">{{ t('proxies.clash.unavailable') }}</span>
                  </td>
                  <td class="mono">{{ c.ms !== null ? `${c.ms}ms` : '—' }}</td>
                </tr>
              </template>
            </tbody>
          </table>
          </div>
        </div>
      </div>
    </div>

    <!-- 最近体检：系统侧体检台账（周期自动 / 手动触发同列），一次一行 -->
    <div class="proxyx-section" data-section="proxies.section.healthruns">
      <div class="proxyx-section-header">
        <div class="proxyx-section-title">
          <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="16" height="16">
            <path d="M22 11.08V12a10 10 0 1 1-5.93-9.14" />
            <polyline points="22 4 12 14.01 9 11.01" />
          </svg>
          <span>{{ t('proxies.section.healthruns') }}</span>
        </div>
      </div>
      <div class="proxyx-console">
        <div v-for="r in healthRuns?.runs ?? []" :key="r.id" class="proxyx-console-line">
          <span class="t">{{ r.startedAt?.slice(5, 16).replace('T', ' ') ?? '—' }}</span>
          <span class="k">{{ healthRunSource(r.channel) }}</span>
          <span class="m">
            <span v-if="r.finishedAt === null" class="tag">{{ t('proxies.healthruns.running') }}</span>
            <template v-else>
              <span v-if="r.endReason === 'interrupted'" class="tag tag--danger">
                {{ t('proxies.healthruns.interrupted') }}
              </span>
              {{ t('proxies.healthruns.line', { total: r.total ?? '—', ok: r.steamOk ?? '—', fail: r.failed ?? '—' }) }} · {{ jobRunDuration(r.durationMs) }}
            </template>
          </span>
        </div>
        <div v-if="!healthRunsLoading && !(healthRuns?.runs ?? []).length" class="proxyx-console-line">
          {{ t('proxies.healthruns.empty') }}
        </div>
      </div>
    </div>

    <!-- 代理节点列表 -->
    <div class="proxyx-section" data-section="proxies.section.nodes">
      <div class="proxyx-section-header">
        <div class="proxyx-section-title">
          <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="16" height="16">
            <rect x="2" y="3" width="20" height="14" rx="2" ry="2" />
            <line x1="8" y1="21" x2="16" y2="21" />
            <line x1="12" y1="17" x2="12" y2="21" />
          </svg>
          <span>{{ t('proxies.section.nodes') }}</span>
        </div>
        <div class="proxyx-section-actions">
          <span class="tag">{{ t('proxies.node.summary', { total: items.length, enabled: enabledCount }) }}</span>
          <HlButton art="outline" tone="blue" size="sm" :disabled="testingAll || !items.length" :loading="testingAll" @click="testAll">
            <HlIcon v-if="!testingAll" name="refresh" />
            {{ t(testingAll ? 'proxies.node.testingAll' : 'proxies.node.testAll') }}
          </HlButton>
          <HlButton art="outline" tone="dark" size="sm" :disabled="!items.length" @click="clearAll">
            {{ t('proxies.node.clear') }}
          </HlButton>
        </div>
      </div>

      <!-- 明文代理订阅（长期保存，一键导入） -->
      <div class="proxyx-sub-list">
        <div class="proxyx-sub-item proxyx-sub-item--static" v-for="sub in plainSubs" :key="sub.id">
          <span v-if="sub.label" class="tag">{{ sub.label }}</span>
          <span class="proxyx-sub-url mono">{{ shortUrl(sub.url) }}</span>
          <span v-if="sub.lastStats?.added !== undefined" class="tag">
            {{ t('proxies.plain.lastImport', { n: sub.lastStats.added }) }}
          </span>
          <div class="proxyx-sub-actions">
            <button class="pxbtn pxbtn--sm" @click="openEditSubscription(sub)">{{ t('proxies.sub.edit') }}</button>
            <button class="pxbtn pxbtn--sm" :disabled="importingPlainId === sub.id" :aria-busy="importingPlainId === sub.id || undefined" @click="importPlainSubscription(sub)">
              <span v-if="importingPlainId === sub.id" class="hl-spinner hl-spinner--inline" aria-hidden="true" />
              {{ t(importingPlainId === sub.id ? 'proxies.plain.importing' : 'proxies.plain.import') }}
            </button>
            <button class="pxbtn pxbtn--sm pxbtn--danger" @click="removeSubscription(sub)">{{ t('proxies.action.delete') }}</button>
          </div>
        </div>
        <div v-if="plainSubs.length === 0" class="proxyx-sub-empty">
          {{ t('proxies.plain.empty') }}
        </div>
      </div>
      <div class="proxyx-add-row">
        <input
          v-model="newPlainSubUrl"
          class="pxinput"
          :placeholder="t('proxies.plain.placeholder')"
          @keyup.enter="addSubscription('plain')"
        />
        <HlButton art="outline" tone="green" size="sm" :disabled="addingPlainSub" :loading="addingPlainSub" @click="addSubscription('plain')">
          <HlIcon v-if="!addingPlainSub" name="plus" />
          {{ t('proxies.sub.save') }}
        </HlButton>
      </div>

      <div class="proxyx-add-row proxyx-add-row--compact">
        <input
          v-model="singleInput"
          class="pxinput pxinput--sm"
          :placeholder="t('proxies.node.manualPlaceholder')"
          @keyup.enter="addNodes(false)"
        />
        <HlButton art="outline" tone="green" size="sm" :disabled="addingNodes" @click="addNodes(false)">
          <HlIcon name="plus" />
          {{ t('proxies.node.add') }}
        </HlButton>
      </div>
      <div class="proxyx-add-row proxyx-add-row--compact">
        <textarea
          v-model="batchInput"
          class="pxinput pxinput--sm"
          rows="2"
          :placeholder="t('proxies.node.batchPlaceholder')"
        />
        <HlButton art="outline" size="sm" :disabled="addingNodes" @click="addNodes(true)">{{ t('proxies.node.batchImport') }}</HlButton>
      </div>

      <div class="proxyx-table-wrap">
        <div v-if="loading && !items.length" class="hl-loading-pane"><HlSpinner /></div>
        <table v-else-if="items.length" class="proxyx-table">
          <thead>
            <tr>
              <th style="width: 44px">#</th>
              <th>{{ t('proxies.node.colAddress') }}</th>
              <th style="width: 90px">{{ t('proxies.node.colStatus') }}</th>
              <th style="width: 90px">{{ t('proxies.node.colLatency') }}</th>
              <th style="width: 70px">{{ t('proxies.node.colEnabled') }}</th>
              <th style="width: 150px">{{ t('proxies.node.colActions') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="p in items" :key="p.id">
              <td>{{ p.id }}</td>
              <td class="mono">{{ p.label ?? p.url }}</td>
              <td>
                <span class="tag" :class="p.status === 'ok' ? 'tag--success' : p.status === 'failed' ? 'tag--danger' : ''">
                  {{ p.status }}
                </span>
              </td>
              <td class="mono">{{ p.latencyMs !== null ? `${p.latencyMs}ms` : '—' }}</td>
              <td>
                <button class="pxswitch" :class="{ on: p.enabled }" :disabled="togglingId === p.id" @click="toggle(p)">
                  <span />
                </button>
              </td>
              <td>
                <div class="proxyx-actions">
                  <button class="pxbtn pxbtn--sm" :disabled="testingId === p.id" :aria-busy="testingId === p.id || undefined" @click="test(p)">
                    <span v-if="testingId === p.id" class="hl-spinner hl-spinner--inline" aria-hidden="true" />
                    {{ testingId === p.id ? '' : t('proxies.node.test') }}
                  </button>
                  <button class="pxbtn pxbtn--sm pxbtn--danger" @click="remove(p)">{{ t('proxies.action.delete') }}</button>
                </div>
              </td>
            </tr>
          </tbody>
        </table>
        <div v-else class="proxyx-empty">{{ t('proxies.node.empty') }}</div>
      </div>
    </div>

    <!-- 走线控制台 -->
    <div class="proxyx-section" data-section="proxies.section.console">
      <div class="proxyx-section-header">
        <div class="proxyx-section-title">
          <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="16" height="16">
            <polyline points="4 17 10 11 4 5" />
            <line x1="12" y1="19" x2="20" y2="19" />
          </svg>
          <span>{{ t('proxies.section.console') }}</span>
        </div>
        <span class="tag">{{ t('proxies.console.count', { n: events.length }) }}</span>
      </div>
      <div class="proxyx-console">
        <div v-for="e in events" :key="e.id" class="proxyx-console-line" :class="{ err: !!e.error }">
          <span class="t">{{ e.ts?.slice(11, 19) }}</span>
          <span class="k">{{ e.kind }}</span>
          <span class="p">{{ e.proxyLabel }}</span>
          <span class="m">{{ e.error ?? `${e.durationMs ?? '—'}ms` }}</span>
        </div>
        <div v-if="!events.length" class="proxyx-console-line">{{ t('proxies.console.empty') }}</div>
      </div>
    </div>

    <!-- 作业台账：每次真实出网作业一行（含捆绑包直调等任务记录里没有的行），
         行点击展开出口 × 端点聚合——排障看失败集中在哪条出口 -->
    <div class="proxyx-section" data-section="proxies.section.jobruns">
      <div class="proxyx-section-header">
        <div class="proxyx-section-title">
          <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="16" height="16">
            <path d="M3 3v18h18" />
            <path d="M7 15l4-6 4 3 5-8" />
          </svg>
          <span>{{ t('proxies.jobruns.title') }}</span>
        </div>
        <div class="proxyx-section-actions">
          <span v-if="jobRuns" class="tag">{{ t('proxies.jobruns.today', { n: jobRuns.summary.runs }) }}</span>
          <HlButton variant="default" size="sm" :title="t('proxies.jobruns.refresh')" :loading="jobRunsLoading" @click="loadJobRuns(true)">
            <HlIcon name="refresh" />
          </HlButton>
        </div>
      </div>
      <div class="proxyx-console">
        <div v-for="r in jobRuns?.items ?? []" :key="r.id" class="jr-item">
          <HlButton variant="text" class="jr-row" :aria-expanded="expandedRunId === r.id" @click="toggleRun(r.id)">
            <span class="t">{{ r.startedAt?.slice(5, 16).replace('T', ' ') }}</span>
            <span class="k" :class="`is-${r.status}`">{{ jobRunStatusLabel(r.status) }}</span>
            <span class="p">{{ r.kind }} · {{ r.workers ?? '—' }}w</span>
            <span class="m">
              {{ r.taskCount ?? '—' }} {{ t('proxies.jobruns.tasks') }} ·
              {{ t('proxies.jobruns.okShort') }} {{ r.successCount ?? '—' }} ·
              {{ t('proxies.jobruns.errShort') }} {{ r.errorCount ?? '—' }} ·
              {{ jobRunDuration(r.durationMs) }}
            </span>
          </HlButton>
          <div v-if="expandedRunId === r.id" class="jr-exits">
            <div
              v-for="e in runExits[r.id] ?? []"
              :key="e.exitIp + e.endpoint"
              class="proxyx-console-line"
              :class="{ err: e.connectError + e.timeout + e.e429 + e.e4xx + e.e5xx > e.success }"
            >
              <span class="t">{{ e.exitIp }}</span>
              <span class="k">{{ e.endpoint }}</span>
              <span class="m">
                {{ t('proxies.jobruns.exitLine', { ok: e.success, total: e.requests, conn: e.connectError, to: e.timeout }) }}
              </span>
            </div>
            <div v-if="!runExits[r.id]" class="proxyx-console-line">{{ t('common.loading') }}</div>
            <div v-else-if="!runExits[r.id]?.length" class="proxyx-console-line">
              {{ t('proxies.jobruns.noExits') }}
            </div>
          </div>
        </div>
        <div v-if="!jobRunsLoading && !(jobRuns?.items ?? []).length" class="proxyx-console-line">
          {{ t('proxies.jobruns.empty') }}
        </div>
      </div>
    </div>

    <!-- 内核下载进度弹窗（手动安装 / 保存订阅缺内核自动下载共用） -->
    <HlDialog v-model="kernelDialog" :title="t('proxies.kernel.dialogTitle')" :width="420" :mask-closable="false">
      <div class="kdl">
        <div class="kdl__phase">
          {{ kernelPhase || t('proxies.kernel.phasePrepare') }}{{ kernelSource ? ` ${kernelSource}` : '' }}{{ kernelVia }} {{ t('proxies.kernel.sizeHint') }}
        </div>
        <HlProgress :value="kernelProgress" :show-text="true" />
        <div v-if="kernelDownloading" class="kdl__hint">
          {{ t('proxies.kernel.downloadHint') }}
        </div>
      </div>
    </HlDialog>

    <!-- 保存订阅失败弹窗：失败原因 + 建议开启代理 + 一键重试 -->
    <HlDialog v-model="subFailDialog" :title="t('proxies.sub.failTitle')" :width="420">
      <div class="sfd">
        <div class="sfd__err">{{ subFailError }}</div>
        <div class="sfd__tip">
          {{ t('proxies.sub.failTip') }}
        </div>
      </div>
      <template #footer>
        <HlButton size="sm" @click="subFailDialog = false">{{ t('common.close') }}</HlButton>
        <HlButton art="outline" tone="green" size="sm" @click="retryAddSubscription">{{ t('common.retry') }}</HlButton>
      </template>
    </HlDialog>

    <!-- 直连模式建议弹窗：加速器提示（首次使用自动弹，卡右上角 i 可重看） -->
    <HlDialog v-model="directInfoOpen" :title="t('proxies.strategy.directOnly.infoTitle')" :width="420">
      <div class="dnotice">
        <p class="dnotice__p">{{ t('proxies.strategy.directOnly.infoP1') }}</p>
        <p class="dnotice__emph">{{ t('proxies.strategy.directOnly.infoP2') }}</p>
      </div>
      <template #footer>
        <HlButton variant="primary" size="sm" @click="directInfoOpen = false">
          {{ t('proxies.strategy.directOnly.infoOk') }}
        </HlButton>
      </template>
    </HlDialog>

    <!-- 编辑订阅：名称 + 链接（链接变更自动重新拉取） -->
    <HlDialog v-model="editDialog" :title="t('proxies.sub.editTitle')" :width="520">
      <div class="sed">
        <label class="sed__row">
          <span class="sed__label">{{ t('proxies.sub.nameLabel') }}</span>
          <input v-model="editLabel" class="pxinput" :placeholder="t('proxies.sub.namePlaceholder')" />
        </label>
        <label class="sed__row">
          <span class="sed__label">{{ t('proxies.sub.urlLabel') }}</span>
          <input v-model="editUrl" class="pxinput mono" :placeholder="t('proxies.sub.urlPlaceholder')" />
        </label>
        <!-- 自动更新开关：限时订阅（只在窗口内可下载、下载后长期可用）关掉它，
             定时刷新不再每轮撞一次注定失败的抓取；手动重拉照常可用。 -->
        <div class="sed__row">
          <span class="sed__label">{{ t('proxies.sub.autoLabel') }}</span>
          <HlSwitch v-model="editAutoRefresh" accent :label="t('proxies.sub.autoLabel')" />
        </div>
        <p class="sed__tip">{{ t('proxies.sub.autoHint') }}</p>
        <p class="sed__tip">{{ t('proxies.sub.editTip') }}</p>
      </div>
      <template #footer>
        <HlButton size="sm" @click="editDialog = false">{{ t('common.cancel') }}</HlButton>
        <HlButton art="outline" tone="green" size="sm" :disabled="editingSub" :loading="editingSub" @click="saveEditSubscription">
          {{ t('proxies.sub.editSave') }}
        </HlButton>
      </template>
    </HlDialog>

    <HlDialog v-model="confirmOpen" :title="confirmTitle" :width="420">
      <p class="proxyx-confirm-text">{{ confirmText }}</p>
      <template #footer>
        <HlButton size="sm" @click="finishConfirm(false)">{{ t('common.cancel') }}</HlButton>
        <HlButton art="outline" tone="red" size="sm" @click="finishConfirm(true)">
          {{ t('common.confirm') }}
        </HlButton>
      </template>
    </HlDialog>
  </section>
</template>

<style scoped>
.proxyx-page {
  max-width: 980px;
  margin: 0 auto;
  display: flex;
  flex-direction: column;
  gap: 16px;
}

/* Hero */
.proxyx-hero {
  display: flex;
  align-items: center;
  gap: 16px;
  padding: 22px 26px;
  border-radius: var(--radius-lg);
  background: linear-gradient(145deg, rgba(30, 44, 58, 0.9), rgba(20, 30, 40, 0.95));
  border: 1px solid var(--border-soft);
  color: var(--accent);
}

.proxyx-hero h2 {
  font-size: 18px;
  font-weight: 700;
  color: var(--text-primary);
  letter-spacing: -0.3px;
}

.proxyx-hero p {
  font-size: 12.5px;
  color: var(--text-muted);
  margin-top: 2px;
}

/* 分区 */
.proxyx-section {
  background: var(--bg-card);
  border: 1px solid var(--border-soft);
  border-radius: var(--radius-lg);
  box-shadow: var(--shadow-sm);
  padding: 18px 22px;
}

.proxyx-section-title {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 13.5px;
  font-weight: 600;
  color: var(--accent);
  margin-bottom: 14px;
}

.proxyx-section-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
}

.proxyx-section-actions {
  display: flex;
  gap: 8px;
  align-items: center;
  flex-wrap: wrap;
}

.proxyx-follow {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px 16px;
  margin-bottom: 14px;
  font-size: 12px;
  color: var(--text-muted);
}

.proxyx-strategy-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(170px, 1fr));
  gap: 10px;
}

/* 槽位承载卡片与（直连卡的）右上角 i 角标：button 内不得嵌交互元素，
   i 作为卡片的兄弟节点绝对定位悬浮在同一点位 */
.proxyx-strategy-slot {
  position: relative;
  display: flex;
}

.proxyx-strategy-slot .proxyx-strategy-card {
  flex: 1;
}

.proxyx-strategy-info {
  position: absolute;
  top: 8px;
  right: 8px;
  z-index: 2;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 22px;
  height: 22px;
  border-radius: 999px;
  border: 1px solid var(--border-soft);
  background: var(--bg-soft);
  color: var(--text-muted);
  cursor: pointer;
  transition: all var(--transition);
}

.proxyx-strategy-info:hover {
  color: var(--accent);
  border-color: var(--accent);
}

/* 卡 hover 上浮时角标同步位移，避免同点位两元素脱节 */
.proxyx-strategy-slot:hover .proxyx-strategy-info {
  transform: translateY(-2px);
}

.proxyx-strategy-card {
  position: relative;
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding: 14px;
  background: var(--bg-soft);
  border: 1px solid var(--border-soft);
  border-radius: var(--radius);
  text-align: left;
  cursor: pointer;
  transition: all var(--transition);
  color: var(--text-secondary);
}

.proxyx-strategy-card:hover {
  border-color: var(--border-strong);
  transform: translateY(-2px);
}

.proxyx-strategy-card.active {
  border-color: var(--accent);
  background: var(--accent-soft);
}

/* 状态图标徽标：标题前的启用/关闭状态（✓ 角标的替代，六卡减四卡后状态更直观） */
.proxyx-strategy-state {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  font-size: 10.5px;
  font-weight: 600;
  padding: 2px 8px;
  border-radius: 999px;
  width: max-content;
}

.proxyx-strategy-state.is-on {
  background: var(--success-a15);
  color: var(--success);
}

.proxyx-strategy-state.is-off {
  background: var(--bg-soft);
  border: 1px solid var(--border-soft);
  color: var(--text-muted);
}

.proxyx-strategy-label {
  font-size: 14px;
  font-weight: 700;
  color: var(--text-primary);
}

.proxyx-strategy-card.active .proxyx-strategy-label {
  color: var(--accent);
}

.proxyx-strategy-desc {
  font-size: 11.5px;
  line-height: 1.5;
  color: var(--text-muted);
}

.proxyx-strategy-desc small {
  opacity: 0.8;
}

/* Clash */
.proxyx-clash {
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.proxyx-clash-status {
  display: flex;
  gap: 6px;
  flex-wrap: wrap;
  align-items: center;
}

/* 本地混合端口（纯配置，不属于任何策略）：状态行内联的窄输入 */
.proxyx-clash-port {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  margin-left: auto;
  font-size: 12px;
  color: var(--text-muted);
}

.proxyx-port-advanced {
  position: relative;
}

.proxyx-port-advanced summary {
  cursor: pointer;
  color: var(--text-secondary);
}

.proxyx-port-advanced__body {
  position: absolute;
  width: max-content;
  max-width: min(460px, 75vw);
  flex-wrap: wrap;
  z-index: 12;
  right: 0;
  top: calc(100% + 8px);
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 10px;
  border: 1px solid var(--border-soft);
  border-radius: 10px;
  background: var(--surface-pop);
  box-shadow: var(--shadow-md);
}

/* 自动维护开关行（内核自启 / 定期体检）：两枚开关横向排布 */
.proxyx-clash-switches {
  margin-top: 10px;
  gap: 22px;
}

/* .pxinput 自带 min-width:220/flex:1（表单全宽输入基准，文件更靠后、同 specificity 层叠必胜）
   —— 内联窄框必须用复合选择器提权压回 */
.proxyx-clash-port .proxyx-clash-port__input {
  width: 122px;
  min-width: 122px;
  flex: none;
}

.proxyx-clash-row {
  display: flex;
  gap: 8px;
  align-items: center;
  flex-wrap: wrap;
}

.proxyx-hint {
  font-size: 11.5px;
  color: var(--text-muted);
  word-break: break-all;
}

/* 订阅列表工具行（全部更新按键） */
.proxyx-sub-toolbar {
  display: flex;
  align-items: center;
  gap: 10px;
  justify-content: flex-end;
}

/* 订阅区出口池说明 */
.proxyx-sub-pool-hint {
  margin: 8px 0;
}

/* 订阅列表（双方式共用） */
.proxyx-sub-list {
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.proxyx-sub-item {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 8px 10px;
  border: 1px solid var(--border-soft);
  border-radius: var(--radius);
  background: var(--bg-soft);
  cursor: pointer;
  transition: all var(--transition);
}

.proxyx-sub-item:hover {
  border-color: var(--border-strong);
}

.proxyx-sub-item.active {
  border-color: var(--accent);
  background: var(--accent-soft);
}

.proxyx-sub-item--static {
  cursor: default;
}

/* 废弃订阅：红边置灰——不可用节点 >95%，后端不再选用（用户手动删除） */
.proxyx-sub-item.deprecated {
  border-color: var(--danger);
  background: var(--bg-soft);
  opacity: 0.65;
}

.proxyx-sub-item.deprecated .proxyx-sub-url {
  text-decoration: line-through;
}

.proxyx-sub-deprecated {
  flex-shrink: 0;
  font-weight: 700;
}

.proxyx-sub-empty--danger {
  border-color: var(--danger);
  color: var(--danger);
}

.proxyx-sub-url {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--text-secondary);
  font-size: 12px;
}

/* 流量 / 存活是这行的判读依据：不许被长链接挤出可视区（flex-shrink 归零，
   让压缩只作用在链接上——链接另有 shortUrl 硬截断兜底） */
.proxyx-sub-hint {
  color: var(--text-muted);
  font-size: 11px;
  white-space: nowrap;
  flex-shrink: 0;
}

.proxyx-sub-alive {
  flex-shrink: 0;
}

.proxyx-sub-actions {
  display: flex;
  gap: 6px;
  flex-shrink: 0;
}

.proxyx-sub-empty {
  padding: 10px 12px;
  border: 1px dashed var(--border-soft);
  border-radius: var(--radius);
  color: var(--text-muted);
  font-size: 12px;
  text-align: center;
}

/* 添加行：输入框布满整宽（与 Clash 订阅输入一致） */
.proxyx-add-row {
  display: flex;
  gap: 8px;
  align-items: stretch;
}

.proxyx-add-row + .proxyx-add-row {
  margin-top: 8px;
}

.proxyx-add-row .pxinput {
  flex: 1;
  width: 100%;
  min-width: 0;
}

.proxyx-add-row .pxbtn {
  flex-shrink: 0;
}

/* 紧凑模式：缩小内边距和字号，与订阅行视觉一致 */
.pxinput--sm {
  padding: 6px 10px;
  font-size: 12px;
}

.proxyx-add-row--compact .pxbtn {
  align-self: center;
}

/* 输入/按钮（本地化组件，绕开 el 默认样式）*/
.pxinput {
  flex: 1;
  min-width: 220px;
  background: var(--input-bg);
  border: 1px solid var(--border-soft);
  border-radius: var(--radius);
  color: var(--text-primary);
  padding: 8px 12px;
  font-size: 13px;
  outline: none;
  transition: all var(--transition);
  font-family: inherit;
  resize: vertical;
}

.pxinput:focus {
  border-color: var(--accent);
  box-shadow: 0 0 15px var(--accent-a20);
}

.pxinput::placeholder {
  color: var(--text-muted);
}

.pxbtn {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 7px 14px;
  border: 1px solid var(--border-strong);
  border-radius: var(--radius);
  background: var(--bg-card);
  color: var(--text-primary);
  font-size: 13px;
  font-weight: 500;
  cursor: pointer;
  transition: all var(--transition);
}

.pxbtn:hover:not(:disabled) {
  border-color: var(--accent);
  color: var(--accent);
}

.pxbtn:disabled {
  opacity: 0.45;
  cursor: not-allowed;
}

.pxbtn--danger:hover:not(:disabled) {
  border-color: var(--danger);
  color: var(--danger);
}

.pxbtn--sm {
  padding: 4px 10px;
  font-size: 12px;
}

/* 表格 */
.proxyx-table-wrap {
  margin-top: 12px;
  overflow-x: auto;
}

/* 检测会话面板：状态标签行 + 收起/展开（收起只折叠展示，探测照常推进） */
.proxyx-test-panel {
  margin-top: 12px;
}

.proxyx-test-panel__head {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
}

.proxyx-test-panel__spring {
  flex: 1;
}

/* 检测按钮内进度：细进度条 + 计数（探测是分钟级，只转圈会被当成卡死） */
.pxtest-run {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  min-width: 110px;
}

.pxtest-run__bar {
  flex: 1;
  height: 4px;
  border-radius: 999px;
  background: var(--border-soft);
  overflow: hidden;
}

.pxtest-run__fill {
  display: block;
  height: 100%;
  border-radius: 999px;
  background: var(--accent);
  transition: width calc(var(--duration-2) * var(--motion-scale)) ease;
}

.pxtest-run__label {
  font-size: 12px;
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}

/* 同出口收敛：子行缩进降调，展开开关贴在主行节点名后 */
.proxyx-exit-toggle {
  margin-left: 6px;
}

.proxyx-exit-child td:first-child {
  padding-left: 24px;
  color: var(--text-muted);
}

.proxyx-table {
  width: 100%;
  border-collapse: collapse;
  font-size: 12.5px;
}

.proxyx-table th {
  text-align: left;
  padding: 8px 10px;
  color: var(--text-muted);
  font-weight: 600;
  border-bottom: 1px solid var(--border-soft);
  background: var(--surface-panel);
}

.proxyx-table td {
  padding: 8px 10px;
  border-bottom: 1px solid var(--border-soft);
  color: var(--text-secondary);
}

.proxyx-table tr:hover td {
  background: var(--accent-soft);
}

.mono {
  font-family: var(--font-mono);
  font-size: 12px;
}

.proxyx-actions {
  display: flex;
  gap: 6px;
  justify-content: flex-end;
}

.proxyx-empty {
  padding: 24px;
  text-align: center;
  color: var(--text-muted);
  font-size: 12.5px;
}

/* 开关 */
.pxswitch {
  width: 36px;
  height: 20px;
  border-radius: 999px;
  background: rgba(0, 0, 0, 0.4);
  border: 1px solid var(--border-soft);
  position: relative;
  cursor: pointer;
  transition: all var(--transition);
}

.pxswitch span {
  position: absolute;
  top: 2px;
  left: 2px;
  width: 14px;
  height: 14px;
  border-radius: 50%;
  background: var(--text-muted);
  transition: all var(--transition);
}

.pxswitch.on {
  background: var(--accent);
  border-color: var(--accent);
}

.pxswitch.on span {
  left: 18px;
  background: var(--ink-on-fill);
}

/* 走线控制台 */
.proxyx-console {
  background: rgba(0, 0, 0, 0.35);
  border-radius: var(--radius);
  padding: 10px 12px;
  max-height: 240px;
  overflow-y: auto;
  font-family: var(--font-mono);
  font-size: 11.5px;
}

.proxyx-console-line {
  display: flex;
  gap: 12px;
  padding: 3px 0;
  color: var(--text-secondary);
  white-space: nowrap;
}

.proxyx-console-line.err .m {
  color: var(--danger);
}

/* 作业台账：行可点击展开出口聚合 */
.jr-item {
  border-bottom: 1px solid var(--border-soft);
}

.jr-item:last-child {
  border-bottom: none;
}

.jr-row {
  display: flex;
  gap: 12px;
  width: 100%;
  padding: 3px 0;
  white-space: nowrap;
  text-align: left;
}

.jr-row .k {
  font-weight: 600;
}

.jr-row .k.is-success {
  color: var(--success);
}

.jr-row .k.is-partial,
.jr-row .k.is-interrupted {
  color: var(--warning);
}

.jr-row .k.is-failed {
  color: var(--danger);
}

.jr-row .k.is-running {
  color: var(--accent);
}

.jr-exits {
  padding: 2px 0 6px 10px;
  border-top: 1px dashed var(--border-soft);
}

.proxyx-console-line .t {
  color: var(--text-faint, #5a7080);
}

.proxyx-console-line .k {
  color: var(--accent);
  min-width: 44px;
}

.proxyx-console-line .p {
  color: var(--text-muted);
  min-width: 110px;
}

/* 内核下载进度弹窗 */
.kdl {
  display: grid;
  gap: 12px;
  padding: 4px 2px 8px;
}

.kdl__phase {
  color: var(--text-muted);
  font-size: 13px;
}

.kdl__hint {
  color: var(--text-muted);
  font-size: 12px;
}

/* 保存订阅失败弹窗 */
.sfd {
  display: grid;
  gap: 10px;
  padding: 4px 2px 8px;
}

.sfd__err {
  color: var(--danger);
  font-size: 13px;
  word-break: break-all;
}

.sfd__tip {
  color: var(--text-muted);
  font-size: 12px;
}

/* 直连模式建议弹窗 */
.dnotice {
  display: grid;
  gap: 10px;
  padding: 4px 2px 8px;
}

.dnotice__p {
  color: var(--text-secondary);
  font-size: 13px;
  line-height: 1.6;
}

.dnotice__emph {
  color: var(--accent);
  font-size: 13px;
  font-weight: 600;
  line-height: 1.6;
  background: var(--accent-soft);
  border-radius: var(--radius);
  padding: 10px 12px;
}

/* 编辑订阅弹窗（名称 + 链接两行表单） */
.sed {
  display: grid;
  gap: 12px;
  padding: 4px 2px 8px;
}

.sed__row {
  display: grid;
  gap: 6px;
}

.sed__label {
  font-size: 12px;
  font-weight: 600;
  color: var(--text-secondary);
}

.sed__row .pxinput {
  width: 100%;
  min-width: 0;
}

.sed__tip {
  margin: 0;
  color: var(--text-muted);
  font-size: 11.5px;
  line-height: 1.5;
}
</style>
