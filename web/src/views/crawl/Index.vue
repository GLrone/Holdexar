<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'

import {
  crawlApi,
  watchPoolApi,
  type CrawlJob,
  type RedeemResultItem,
  type TrackedAccount,
} from '@/api/client'
import { bundlesApi } from '@/api/client'
import { friendCodeOrRaw } from '@/utils/steamId'
import { useCrawlStatusStore } from '@/stores/crawlStatus'
import { useSettingsStore } from '@/stores/settings'
import { useHistoryTasksStore } from '@/stores/historyTasks'
import { regionSelectOptions } from '@/api/selectOptions'
import { useRegionsStore } from '@/stores/regions'
import { useI18n } from '@/locales'
import { useLocaleFormat } from '@/locales/format'
import { parseAppRefs, parseFavoritesRefs } from '@/lib/appidRefs'
import { errorText } from '@/lib/errorText'
import { HlAvatar, HlButton, HlDialog, HlIcon, HlInput, HlProgress, HlSegmented, HlSpinner, HlSwitch, message } from '@/components/ui'
import HlTable, { type HlTableColumn } from '@/components/ui/HlTable.vue'
import HlQueueFlow from '@/components/business/HlQueueFlow.vue'
import DiscoveryCleanCard from '@/components/business/DiscoveryCleanCard.vue'
import { useGameImport } from '@/composables/usePasteAdd'
import { useCrawlLabels } from '@/composables/useCrawlLabels'
import HistoryAutomatic from '@/components/business/HistoryAutomatic.vue'
import LocalGameData from '@/components/business/LocalGameData.vue'

const { t } = useI18n()
const { kindLabel, statusLabel } = useCrawlLabels()
const fmt = useLocaleFormat()
const crawl = useCrawlStatusStore()
const regionsStore = useRegionsStore()
const historyTasksStore = useHistoryTasksStore()
const settingsStore = useSettingsStore()

const jobs = ref<CrawlJob[]>([])
const loading = ref(false)
const manualAppids = ref('')
const scope = ref<'all' | 'appids' | 'wishlist'>('all')
const scopeOptions = computed(() => [
  { value: 'all', label: t('crawl.start.scopeAll') },
  { value: 'wishlist', label: t('crawl.start.scopeWishlist') },
  { value: 'appids', label: t('crawl.start.scopeAppids') },
])
const regionFlags = computed(() => new Map(regionSelectOptions().map((o) => [o.value, o.flag ?? ''])))
const jobColumns = computed<HlTableColumn[]>(() => [
  { key: 'id', label: '#', width: '56px', numeric: true },
  { key: 'kind', label: t('crawl.jobs.kind') },
  { key: 'status', label: t('crawl.jobs.status'), width: '90px' },
  { key: 'regions', label: t('crawl.jobs.regions') },
  { key: 'stats', label: t('crawl.jobs.stats') },
  { key: 'startedAt', label: t('crawl.jobs.startedAt'), width: '160px' },
])

/** 历史采集任务表（持久化账本投影；computed 使列标签随语言切换） */
const historyTaskColumns = computed<HlTableColumn[]>(() => [
  { key: 'id', label: t('crawl.history.col.task') },
  { key: 'source', label: t('historyTasks.source') },
  { key: 'state', label: t('crawl.history.col.state') },
  { key: 'appCount', label: t('crawl.history.col.games') },
  { key: 'rowsStored', label: t('crawl.history.col.rows') },
  { key: 'updatedAt', label: t('crawl.history.col.updated') },
])
const showAllHistory = ref(false)
const historyTaskRows = computed(() =>
  historyTasksStore.tasks.slice(0, showAllHistory.value ? 50 : 5).map((task) => ({
    id: task.id,
    appid: task.appid,
    region: task.region,
    source: t(task.automatic ? 'historyTasks.auto' : 'historyTasks.manual'),
    state: historyTasksStore.stateText(task),
    reason: historyTasksStore.reason(task),
    retries: task.retries,
    appCount: task.appCount,
    rowsStored: historyTasksStore.recordText(task),
    updatedAt: task.updatedAt,
  })),
)

/** 区服列表（服务端下发，含 enabled 状态）；null = 全部启用。
    作用：已购游戏抓取地区的全选/清空备选集与「跟随监控地区」计数
    （监控地区的圈定在监控池页，本页不写 enabled 集）。 */
const availableRegions = computed(() => regionsStore.list)
/** 启用集现值（只读）：跟随态的已购抓取区数展示用 */
const selectedCount = computed(() => regionsStore.enabledCodes.length)

// ── 已购游戏抓取地区（独立于监控地区的子集配置）──────────────
// null = 跟随监控地区（默认，行为与历史一致）；列表 = 已购专属区
const ownedFollow = ref(true) // true = 跟随；false = 自定义
const ownedSelected = ref<string[]>([])
const savingOwned = ref(false)

const ownedCount = computed(() =>
  ownedFollow.value ? selectedCount.value : ownedSelected.value.length,
)

function toggleOwnedRegion(code: string) {
  const set = new Set(ownedSelected.value)
  if (set.has(code)) {
    set.delete(code)
  } else {
    set.add(code)
  }
  ownedSelected.value = [...set]
}

async function saveOwnedRegions() {
  if (ownedFollow.value) {
    try {
      savingOwned.value = true
      await regionsStore.setOwned(null)
      message.success(t('crawl.owned.savedFollow'))
    } catch (e) {
      message.error(errorText(e))
    } finally {
      savingOwned.value = false
    }
    return
  }
  if (!ownedSelected.value.length) {
    message.warning(t('crawl.owned.emptyWarn'))
    return
  }
  try {
    savingOwned.value = true
    await regionsStore.setOwned(ownedSelected.value)
    message.success(t('crawl.owned.savedCustom', { n: ownedSelected.value.length }))
  } catch (e) {
    message.error(errorText(e))
  } finally {
    savingOwned.value = false
  }
}

// ── 捆绑包导入（Steam 链接识别入库，包内 appid 自动进爬取队列）──
const importText = ref('')
const importing = ref(false)
const importMsg = ref('')

async function doImportBundle() {
  const text = importText.value.trim()
  if (importing.value) return
  if (!text) {
    importMsg.value = t('crawl.import.needBundle')
    message.warning(importMsg.value)
    return
  }
  importing.value = true
  importMsg.value = ''
  const finish = message.loading(t('crawl.import.importing'))
  try {
    const r = await bundlesApi.importBundle(text)
    const name = r.name || `#${r.bundleId}`
    importMsg.value = t(r.existed ? 'crawl.bundle.refreshed' : 'crawl.bundle.imported', { name })
    message.success(importMsg.value, { to: '/crawl' })
    importText.value = ''
    await loadJobs()
  } catch (e) {
    importMsg.value = errorText(e)
    message.error(importMsg.value, { to: '/crawl' })
  } finally {
    finish()
    importing.value = false
  }
}

const importGames = useGameImport()
const importingApps = ref(false)
const importAppsMsg = ref('')
const importAppsResults = ref<RedeemResultItem[]>([])
const importAppsDone = ref(false)
const importAppsText = ref('')

// ── 收藏列表导入（FAVORITES 粘贴口）────────────────────────
// 源头形态：控制台 copy(JSON.stringify(e.detail.favorites)) 产物——
// 纯数字数组 / 对象数组（appid|appId|id 键）/ 裸 JSON 里夹杂链接文本，
// 统一提取 AppID；与批量导入同走「只入库不进池」语义（导入不产生关注）。
const favText = ref('')
const importingFav = ref(false)
const importFavMsg = ref('')

const favPreview = computed(() => parseFavoritesRefs(favText.value))

async function doImportFavorites() {
  const text = favText.value.trim()
  if (importingFav.value) return
  if (!text) {
    importFavMsg.value = t('crawl.import.needFavorites')
    message.warning(importFavMsg.value)
    return
  }
  const { appids, invalid } = parseFavoritesRefs(text)
  if (!appids.length) {
    const list = invalid.slice(0, 5).join(', ')
    importFavMsg.value = t(
      invalid.length > 5 ? 'crawl.import.noValidAppidMore' : 'crawl.import.noValidAppid',
      { list },
    )
    return
  }
  importingFav.value = true
  importFavMsg.value = ''
  try {
    const result = await importGames(appids, 'fav_import', invalid.length)
    importFavMsg.value = result.text
    if (result.started) {
      favText.value = ''
      await loadJobs()
    }
  } finally {
    importingFav.value = false
  }
}

const parsedPreview = computed(() => parseAppRefs(importAppsText.value))

async function doImportApps() {
  const text = importAppsText.value.trim()
  if (importingApps.value) return
  if (!text) {
    importAppsMsg.value = t('crawl.import.needGames')
    message.warning(importAppsMsg.value)
    return
  }
  const { appids, invalid } = parseAppRefs(text)
  if (!appids.length) {
    const list = invalid.slice(0, 5).join(', ')
    importAppsMsg.value = t(
      invalid.length > 5 ? 'crawl.import.noValidItemsMore' : 'crawl.import.noValidItems',
      { list },
    )
    return
  }
  importingApps.value = true
  importAppsMsg.value = ''
  importAppsResults.value = []
  importAppsDone.value = false
  try {
    const result = await importGames(appids, 'import', invalid.length)
    importAppsMsg.value = result.text
    importAppsResults.value = result.items
    importAppsDone.value = result.items.length > 0
    if (result.started) {
      importAppsText.value = ''
      await loadJobs()
    }
  } finally {
    importingApps.value = false
  }
}

/* 进度按轮累计（roundProgress）：价格主轮是多段串行（监控池 → 未关注目录 →
   特惠榜），段级计数会让「总队列」看不到——轮激活时分母分子都用轮账本，
   手动/修复等独立任务（无轮次归属）退回当前任务段的计数口径 */
const progressPercent = computed(() => {
  const rp = crawl.roundProgress
  if (rp) {
    return rp.total === 0 ? 0 : Math.round((rp.done / rp.total) * 100)
  }
  const total = crawl.total || crawl.done + crawl.qsize
  if (!crawl.running || total === 0) return 0
  return Math.round((crawl.done / total) * 100)
})

const progressCounts = computed(() => {
  const rp = crawl.roundProgress
  if (rp) return { done: rp.done, total: rp.total }
  return { done: crawl.done, total: crawl.total }
})

/** 进度行整句：预计结束时刻挂在末尾（算不出速度时整段省略） */
const progressMeta = computed(() => {
  const counts = t('crawl.progress.meta', {
    done: progressCounts.value.done,
    total: progressCounts.value.total,
    ok: crawl.ok,
    fail: crawl.fail,
    qsize: crawl.qsize,
    speed: (crawl.speed * 60).toFixed(1),
  })
  const eta = crawl.etaSeconds
  if (eta == null) return counts
  return `${counts} · ${t('crawl.progress.eta', { time: fmt.time(Date.now() + eta * 1000) })}`
})

// ── 自动价格链启停（只想手动抓的用户关这里：定时爬价 + 失败修复停转）──
const autoPriceToggling = ref(false)

const autoPriceOn = computed(() => settingsStore.autoPrice !== false) // null（未拉到）按开处理

async function toggleAutoPrice(on: boolean) {
  if (autoPriceToggling.value) return
  autoPriceToggling.value = true
  try {
    const ok = await settingsStore.setAutoPrice(on)
    message[ok ? 'success' : 'error'](
      ok
        ? on
          ? t('crawl.autoPrice.on')
          : t('crawl.autoPrice.off')
        : t('crawl.autoPrice.failed'),
    )
  } finally {
    autoPriceToggling.value = false
  }
}

async function loadJobs(manual = false) {
  loading.value = true
  try {
    const [, , rows] = await Promise.all([loadActive(), regionsStore.load(true), crawlApi.jobs(30)])
    ownedFollow.value = regionsStore.ownedRegions === null
    ownedSelected.value = ownedFollow.value
      ? []
      : [...(regionsStore.ownedRegions ?? [])]
    jobs.value = rows
    if (manual) message.success(t('crawl.jobs.updated', { n: rows.length }))
  } catch (e) {
    message.error(errorText(e))
  } finally {
    loading.value = false
  }
}

/** 体检/重建进行中（store 投影）与状态行文案：与岛任务同口径——有总数时
    按 L2 层（节点连通检测）出 n/total，总数未下发保持累计计数兜底，L1 阶段
    （出口身份核对）不给会误导的节点计数 */
const maintenanceActive = computed(() => crawl.maintenance !== null)
const maintenanceLabel = computed(() => {
  const m = crawl.maintenance
  if (!m) return ''
  if (m.kind === 'rebuild') return t('crawl.sys.rebuild')
  const totalL1 = m.totalL1 ?? 0
  const totalL2 = m.totalL2 ?? 0
  const l2Underway = m.probedL2 > 0 || (totalL1 > 0 && m.probedL1 >= totalL1)
  if (l2Underway && totalL2 > 0) {
    return `${t('crawl.sys.maintenance')} · ${t('crawl.sys.probed', { n: m.probedL2, total: totalL2 })}`
  }
  if (totalL1 === 0 && totalL2 === 0) {
    const n = m.probedL1 + m.probedL2
    return n > 0
      ? `${t('crawl.sys.maintenance')} · ${t('crawl.sys.probedCount', { n })}`
      : t('crawl.sys.maintenance')
  }
  return `${t('crawl.sys.maintenance')} · ${t('crawl.sys.exitCheck')}`
})

async function loadActive() {
  try {
    const active = await crawlApi.active()
    crawl.applyActive(active)
  } catch {
    /* 读不到就保持上一次的显示，不打断页面 */
  }
}

/* 启动请求进行中：POST /crawl/run 在后端要解析对象、排出口、落任务行，
   慢时数秒——这段真空期按键必须转圈，否则用户不知道点没点上 */
const starting = ref(false)

async function start() {
  if (starting.value) return
  starting.value = true
  const finish = message.loading(t('crawl.start.preparing'))
  try {
    if (scope.value === 'all') {
      const res = await crawlApi.runAll()
      message.success(t('crawl.start.startedQueue', { n: res.total }))
      await loadJobs()
      return
    }
    let appids: number[] | undefined
    if (scope.value === 'appids') {
      appids = manualAppids.value
        .split(/[,，\s]+/)
        .map((s) => s.trim())
        .filter((s) => /^\d+$/.test(s))
        .map(Number)
      if (!appids.length) {
        message.warning(t('crawl.start.invalidAppids'))
        return
      }
    }
    const res = await crawlApi.run(scope.value, appids)
    if (res.id != null) message.success(t('crawl.start.started', { id: res.id, count: res.count }))
    else message.info(t('gameDetail.header.liveEmpty'))
    await loadJobs()
  } catch (e) {
    message.error(errorText(e))
  } finally {
    finish()
    starting.value = false
  }
}

async function repairNow() {
  if (starting.value) return
  starting.value = true
  const finish = message.loading(t('crawl.start.preparing'))
  try {
    const res = await crawlApi.run('appids', undefined, 'repair', 0)
    if (res.id == null) message.info(t('crawl.start.repairEmpty'))
    else message.success(t('crawl.start.repairStarted', { id: res.id, count: res.count }))
    await loadJobs()
  } catch (e) {
    message.error(errorText(e))
  } finally {
    finish()
    starting.value = false
  }
}

const statusTag = (status: string) =>
  ({
    done: 'tag--success',
    running: 'tag--accent',
    failed: 'tag--danger',
    stopped: '',
  })[status] ?? ''

const activePlanLabel = computed(() =>
  crawl.activePlan ? kindLabel(crawl.activePlan) : '',
)

// ── 账户设置弹窗：按账户开关已购同步（库太大的账户可关，只盯愿望单）──
const showAcctSet = ref(false)
const acctRows = ref<TrackedAccount[]>([])
const acctLoading = ref(false)
const acctToggling = ref('')

function acctName(a: TrackedAccount): string {
  return a.personaName || a.label || a.friendCode || friendCodeOrRaw(a.steamid)
}

function acctCode(a: TrackedAccount): string {
  return a.friendCode || friendCodeOrRaw(a.steamid)
}

async function openAcctSet() {
  showAcctSet.value = true
  acctLoading.value = true
  try {
    const all = await watchPoolApi.accounts()
    const rows = all.filter((a) => !a.platform || a.platform === 'steam')
    rows.sort((a, b) => acctName(a).localeCompare(acctName(b), 'zh'))
    acctRows.value = rows
  } catch (e) {
    message.error(errorText(e))
  } finally {
    acctLoading.value = false
  }
}

async function toggleAcctOwned(a: TrackedAccount, owned: boolean) {
  acctToggling.value = a.steamid
  try {
    await watchPoolApi.updateKinds(a.steamid, { owned })
    a.kinds.owned = owned
    message.success(
      owned
        ? t('crawl.acct.ownedOn', { name: acctName(a) })
        : t('crawl.acct.ownedOff', { name: acctName(a) }),
    )
  } catch (e) {
    message.error(errorText(e))
  } finally {
    acctToggling.value = ''
  }
}

// ── 收藏列表导入教程（浏览器脚本 + 控制台导出代码）────────────────
//
// 这条通道的数据来自油猴脚本：脚本把收藏存进本地，控制台**主动**查询
// FAVORITES_RESPONSE 才能拿到 JSON（页面加载事件 STEAM_DATA_INIT 只发一次，
// 事后再挂监听收不到）。教程窗把脚本原文与查询代码一并给出，用户不必
// 再到别处翻——脚本随前端产物分发（public/userscript/），打包态由 SPA
// 回退路由按文件路径直出。

/** 油猴脚本静态资源（dev 与打包态同路径；下载链接与文本预览共用） */
const SCRIPT_URL = '/userscript/steamhl-helper.user.js'
/** 下载文件名（固定使用 ASCII 字符） */
const SCRIPT_FILENAME = 'Steam-Helper.user.js'
/** 控制台导出命令（脚本代码，非用户文案——不进词典，中英同文） */
const FAV_CONSOLE_CODE = `window.addEventListener('FAVORITES_RESPONSE', (e) => copy(JSON.stringify(e.detail.favorites)), { once: true })
window.dispatchEvent(new CustomEvent('FAVORITES_QUERY'))`

const favTutOpen = ref(false)
const favScript = ref('')
const favScriptLoading = ref(false)
const favTutSteps = computed(() => [
  t('crawl.fav.tut.step1'),
  t('crawl.fav.tut.step2'),
  t('crawl.fav.tut.step3'),
  t('crawl.fav.tut.step4'),
])

async function openFavTutorial() {
  favTutOpen.value = true
  if (favScript.value || favScriptLoading.value) return
  favScriptLoading.value = true
  try {
    const resp = await fetch(SCRIPT_URL)
    favScript.value = resp.ok ? await resp.text() : ''
  } catch {
    favScript.value = ''
  } finally {
    favScriptLoading.value = false
  }
}

async function copyTutText(text: string) {
  if (!text) return
  try {
    await navigator.clipboard.writeText(text)
    message.success(t('crawl.fav.tut.copied'))
  } catch (e) {
    message.error(errorText(e))
  }
}

let activeTicker: number | undefined

onMounted(() => {
  void loadJobs()
  void settingsStore.load()
  // 体检/排队是分钟级过程：任务页开着时低频对账「系统在干嘛」
  activeTicker = window.setInterval(() => void loadActive(), 10_000)
})

onBeforeUnmount(() => {
  if (activeTicker !== undefined) window.clearInterval(activeTicker)
})
</script>

<template>
  <section class="crawl-page">
    <!-- 启动控制 -->
    <div class="card section-card" data-section="crawl.section.start">
      <div class="section-card__header">
        <div>
          <div class="section-title">{{ t('crawl.section.start') }}</div>
          <div class="section-desc">
            {{ t('crawl.start.desc') }}
          </div>
        </div>
        <div style="display: flex; align-items: center; gap: 8px">
          <span class="tag" :class="autoPriceOn ? 'tag--success' : ''">
            {{ autoPriceOn ? t('crawl.autoPrice.badgeOn') : t('crawl.autoPrice.badgeOff') }}
          </span>
          <HlSwitch
            :model-value="autoPriceOn"
            :label="t('crawl.autoPrice.label')"
            accent
            :disabled="autoPriceToggling"
            :title="t('crawl.autoPrice.tip')"
            @update:model-value="toggleAutoPrice"
          />
        </div>
      </div>

      <div class="start-row">
        <HlSegmented v-model="scope" :options="scopeOptions" />
        <HlInput
          v-if="scope === 'appids'"
          v-model="manualAppids"
          :placeholder="t('crawl.start.appidsPlaceholder')"
          class="start-row__appids"
        />
      </div>

      <div class="start-row">
        <!-- 艺术按键方案二（outline）：启动 = 暖橙 / 停止 = 深色，见 component-framework.html -->
        <HlButton
          art="outline"
          size="sm"
          :disabled="crawl.running || starting"
          :loading="crawl.running || starting"
          @click="start"
        >
          <HlIcon v-if="!(crawl.running || starting)" name="play" />
          {{ crawl.running ? t('crawl.start.running') : t('crawl.start.button') }}
        </HlButton>
        <HlButton art="outline" tone="dark" size="sm" :disabled="!crawl.running || crawl.stopRequested || crawl.stopping" :loading="crawl.stopping" @click="crawl.stopCurrent">
          <HlIcon name="pause" />
          {{ t('crawl.stop.button') }}
        </HlButton>
        <HlButton
          art="outline"
          size="sm"
          :disabled="crawl.running || starting"
          :title="t('crawl.start.repairTip')"
          @click="repairNow"
        >
          <HlIcon name="download" />
          {{ t('crawl.start.repair') }}
        </HlButton>
        <HlButton variant="default" :title="t('crawl.jobs.refresh')" :loading="loading" @click="loadJobs(true)">
          <HlIcon name="refresh" />
        </HlButton>
        <router-link data-jump to="/fetch">
          <HlIcon name="download" :size="14" />
          {{ t('nav.fetch') }}
        </router-link>
        <router-link data-jump to="/logs">
          <HlIcon name="terminal" :size="14" />
          {{ t('nav.logs') }}
        </router-link>
      </div>

      <!-- 系统侧活动：体检不是任务，排队中的请求还没开始产出进度，
           启动请求在后端登记任务的真空期也要有交代 -->
      <div v-if="maintenanceActive || (starting && !crawl.running) || crawl.throttled > 0" class="sys-status">
        <span v-if="starting && !crawl.running" class="sys-status__item">
          <HlIcon name="refresh" />
          {{ t('crawl.sys.starting') }}
        </span>
        <span v-if="maintenanceActive" class="sys-status__item">
          <HlIcon name="refresh" />
          {{ maintenanceLabel }}
        </span>
        <span v-if="crawl.throttled > 0" class="sys-status__item">
          {{ t('crawl.sys.throttled', { n: crawl.throttled }) }}
        </span>
      </div>

      <!-- 实时进度（SSE）-->
      <div v-if="crawl.running" class="progress-box">
        <div v-if="activePlanLabel" class="progress-box__head">
          <span class="tag tag--accent">{{ activePlanLabel }}</span>
        </div>
        <HlProgress :value="progressPercent" :show-text="false" />
        <div class="progress-box__meta">{{ progressMeta }}</div>
      </div>
    </div>

    <!-- 队列组成（来源 → 流线 → 本轮任务队列，逐段开关） -->
    <HlQueueFlow />

    <!-- 自动发现与队列清洗 -->
    <DiscoveryCleanCard @cleaned="loadJobs" />

    <!-- 历史采集任务（持久化账本投影：批次/状态/入库行数） -->
    <div class="card section-card" data-section="crawl.section.historyTasks">
      <div class="section-card__header">
        <div class="section-title">{{ t('crawl.section.historyTasks') }}</div>
        <HistoryAutomatic />
      </div>
      <div class="section-desc">{{ t('crawl.section.historyTasksDesc') }}</div>
      <p v-if="historyTasksStore.providerAvailable === false" role="status">
        {{ t('historyTasks.unavailable') }} · {{ t('historyTasks.unavailableHelp') }}
      </p>
      <div v-if="!historyTaskRows.length && historyTasksStore.automatic !== null && !historyTasksStore.loadFailed" class="section-desc">
        {{ t('crawl.section.historyTasksEmpty') }}
      </div>
      <div v-if="historyTaskRows.length" class="history-rows">
        <HlTable :columns="historyTaskColumns" :rows="historyTaskRows">
          <template #id="{ row }">
            <router-link data-jump v-if="row.appid" :to="{ path: `/game/${row.appid}`, query: { region: row.region || undefined }, hash: '#gameDetail.section.trend' }">#{{ row.id }} · {{ row.appid }} {{ row.region }}</router-link>
            <span v-else>#{{ row.id }}</span>
          </template>
          <template #state="{ row }">
            {{ row.state }}
            <div v-if="row.reason" class="job-error">{{ row.reason }}</div>
            <div v-if="row.retries" class="job-stats">{{ t('historyTasks.retries', { n: Number(row.retries) }) }}</div>
          </template>
        </HlTable>
        <HlButton v-if="historyTasksStore.tasks.length > 5" size="sm" variant="text" :aria-expanded="showAllHistory" @click="showAllHistory = !showAllHistory">
          {{ t(showAllHistory ? 'island.collapse' : 'historyTasks.recent') }}
        </HlButton>
      </div>
    </div>

    <!-- 捆绑包导入 -->
    <div class="card section-card" data-section="crawl.section.bundleImport">
      <div class="section-title">{{ t('crawl.section.bundleImport') }}</div>
      <div class="section-desc">
        {{ t('crawl.bundle.desc') }}
      </div>
      <div class="start-row">
        <HlInput
          v-model="importText"
          class="bundle-import__input"
          placeholder="https://store.steampowered.com/bundle/…"
          @keydown.enter="doImportBundle"
        />
        <HlButton art="outline" size="sm" :disabled="importing" :loading="importing" @click="doImportBundle">
          <HlIcon v-if="!importing" name="download" />
          {{ importing ? t('crawl.import.importing') : t('crawl.bundle.import') }}
        </HlButton>
      </div>
      <div v-if="importMsg" class="bundle-import__msg">{{ importMsg }}</div>
    </div>

    <LocalGameData />

    <!-- 批量导入监控池 -->
    <div class="card section-card" data-section="crawl.section.bulkImport">
      <div class="section-title">{{ t('crawl.section.bulkImport') }}</div>
      <div class="section-desc">
        {{ t('crawl.bulk.desc') }}
      </div>
      <div class="start-row" style="align-items: stretch">
        <textarea
          v-model="importAppsText"
          class="hl-textarea batch-import__input"
          rows="4"
          placeholder="https://store.steampowered.com/app/620&#10;https://steamdb.info/app/570/&#10;105600"
          :disabled="importingApps"
        />
        <div class="batch-import__side">
          <HlButton art="outline" size="sm" :disabled="importingApps" :loading="importingApps" @click="doImportApps">
            <HlIcon v-if="!importingApps" name="download" />
            {{ importingApps ? t('crawl.import.importing') : t('crawl.bulk.import') }}
          </HlButton>
          <HlButton
            v-if="importAppsText"
            variant="text"
            size="sm"
            :disabled="importingApps"
            @click="importAppsText = ''"
          >
            {{ t('crawl.action.clear') }}
          </HlButton>
        </div>
      </div>
      <div v-if="parsedPreview.appids.length || parsedPreview.invalid.length" class="batch-import__preview">
        {{ t('crawl.import.detected', { n: parsedPreview.appids.length }) }}<span v-if="parsedPreview.invalid.length">
          · {{ t('crawl.import.detectedInvalid', { n: parsedPreview.invalid.length }) }}</span>
      </div>
      <div v-if="importAppsMsg" class="bundle-import__msg">{{ importAppsMsg }}</div>
      <!-- 结果明细（摘要封顶 10 行约定：超出折叠为计数提示） -->
      <div v-if="importAppsDone && importAppsResults.length" class="batch-import__results">
        <div
          v-for="it in importAppsResults.slice(0, 10)"
          :key="`${it.appid}-${it.status}-${it.detail}`"
          class="batch-import__result"
          :class="`is-${it.status}`"
        >
          <span class="batch-import__appid">{{ it.appid }}</span>
          <span>{{ it.detail }}</span>
        </div>
        <div v-if="importAppsResults.length > 10" class="batch-import__more">
          {{ t('crawl.bulk.moreHidden', { n: importAppsResults.length - 10 }) }}
        </div>
      </div>
    </div>

    <!-- 收藏列表导入（FAVORITES 通道；导入即入池 + 首爬） -->
    <div class="card section-card" data-section="crawl.section.favImport">
      <div class="section-card__header">
        <div>
          <div class="section-title">{{ t('crawl.section.favImport') }}</div>
          <!-- 整句一条词条，两枚 <code> 由词条自带、v-html 渲染（见 zh-CN/crawl.ts 的说明：
           切成三段会把两个代码标识符钉死在固定位置，英文只能拼出 "A → B" 这种
           读成转换关系的写法，而原意是嵌套）。词条是应用自有静态文案（非用户输入），
           v-html 无注入面；本处无 code 样式，<code> 走浏览器默认。
           vue/no-v-html 未启用（flat/essential 不含），与 HlBanner / bundles 同款写法。 -->
          <div class="section-desc" v-html="t('crawl.fav.desc')"></div>
        </div>
        <HlButton data-jump size="sm" @click="openFavTutorial">
          <HlIcon name="info" :size="14" />
          {{ t('crawl.fav.tutorial') }}
        </HlButton>
      </div>
      <div class="start-row" style="align-items: stretch">
        <textarea
          v-model="favText"
          class="hl-textarea batch-import__input"
          rows="4"
          :placeholder="t('crawl.fav.placeholder')"
          :disabled="importingFav"
        />
        <div class="batch-import__side">
          <HlButton art="outline" size="sm" :disabled="importingFav" :loading="importingFav" @click="doImportFavorites">
            <HlIcon v-if="!importingFav" name="download" />
            {{ importingFav ? t('crawl.import.importing') : t('crawl.fav.import') }}
          </HlButton>
          <HlButton
            v-if="favText"
            variant="text"
            size="sm"
            :disabled="importingFav"
            @click="favText = ''"
          >
            {{ t('crawl.action.clear') }}
          </HlButton>
        </div>
      </div>
      <div v-if="favPreview.appids.length || favPreview.invalid.length" class="batch-import__preview">
        {{ t('crawl.import.detected', { n: favPreview.appids.length }) }}<span v-if="favPreview.invalid.length">
          · {{ t('crawl.import.detectedInvalid', { n: favPreview.invalid.length }) }}</span>
      </div>
      <div v-if="importFavMsg" class="bundle-import__msg">{{ importFavMsg }}</div>
    </div>

    <!-- 收藏导入教程：数据来源（浏览器脚本）+ 导出代码，脚本随产物分发 -->
    <HlDialog v-model="favTutOpen" :title="t('crawl.fav.tutTitle')" :width="640">
      <ol class="fav-tut__steps">
        <li v-for="step in favTutSteps" :key="step">{{ step }}</li>
      </ol>

      <div class="fav-tut__label">
        {{ t('crawl.fav.tut.console') }}
        <HlButton variant="text" size="sm" @click="copyTutText(FAV_CONSOLE_CODE)">
          {{ t('crawl.fav.tut.copy') }}
        </HlButton>
      </div>
      <pre class="fav-tut__code">{{ FAV_CONSOLE_CODE }}</pre>

      <div class="fav-tut__label">
        {{ t('crawl.fav.tut.script') }}
        <HlButton variant="text" size="sm" :loading="favScriptLoading" @click="copyTutText(favScript)">
          {{ t('crawl.fav.tut.copy') }}
        </HlButton>
        <a data-jump class="fav-tut__link" :href="SCRIPT_URL" :download="SCRIPT_FILENAME">
          {{ t('crawl.fav.tut.download') }}
        </a>
      </div>
      <pre class="fav-tut__code fav-tut__code--long">{{ favScript || t('crawl.fav.tut.scriptEmpty') }}</pre>
    </HlDialog>

    <!-- 已购游戏抓取地区 -->
    <div class="card section-card" data-section="crawl.section.owned">
      <div class="section-card__header">
        <div>
          <div class="section-title">{{ t('crawl.section.owned') }}</div>
          <div class="section-desc">
            {{ t('crawl.owned.desc') }}
          </div>
        </div>
        <div style="display: flex; align-items: center; gap: 8px">
          <span v-if="!ownedFollow" class="tag tag--accent">
            {{ t('crawl.regions.selected', { n: ownedCount, total: availableRegions.length }) }}
          </span>
          <HlButton art="outline" size="sm" :title="t('crawl.owned.acctSetTip')" @click="openAcctSet">
            <HlIcon name="setting" />
            {{ t('crawl.owned.acctSet') }}
          </HlButton>
          <HlButton
            variant="primary"
            size="sm"
            :loading="savingOwned"
            @click="saveOwnedRegions"
          >
            <HlIcon v-if="!savingOwned" name="check" />
            {{ t('crawl.action.save') }}
          </HlButton>
        </div>
      </div>

      <div class="owned-follow-row">
        <HlSwitch v-model="ownedFollow" :label="t('crawl.owned.follow')" accent />
        <span class="owned-follow-row__hint">
          {{ ownedFollow ? t('crawl.owned.hintFollow') : t('crawl.owned.hintCustom') }}
        </span>
      </div>

      <div v-if="!ownedFollow" class="region-grid">
        <button
          v-for="region in availableRegions"
          :key="region.code"
          class="region-item"
          :class="{ 'is-active': ownedSelected.includes(region.code) }"
          @click="toggleOwnedRegion(region.code)"
        >
          <span class="region-item__text" style="flex-direction: row; align-items: center; gap: 8px; display: flex">
            <img
              :src="regionFlags.get(region.code.toLowerCase()) || ''"
              style="width: 18px; height: 13px; border-radius: 2px; flex-shrink: 0"
              :alt="region.code"
              loading="lazy"
              decoding="async"
            >
            <span style="display: flex; flex-direction: column; line-height: 1.35; min-width: 0">
              <span class="region-item__name">{{ region.name }}</span>
              <span class="region-item__meta">{{ region.code.toUpperCase() }} · {{ region.currency }}</span>
            </span>
          </span>
          <span class="region-item__check">
            <HlIcon v-if="ownedSelected.includes(region.code)" name="check" :size="12" />
          </span>
        </button>
      </div>
    </div>

    <!-- 账户设置弹窗：按账户开关已购同步 -->
    <HlDialog v-model="showAcctSet" :title="t('crawl.acct.title')" :width="520">
      <div class="acct-set__hint">
        {{ t('crawl.acct.hint') }}
      </div>
      <div class="acct-set__list">
        <div v-if="acctLoading" class="hl-loading-pane"><HlSpinner /></div>
        <div v-for="a in acctRows" v-else :key="a.steamid" class="acct-set__row">
          <HlAvatar :src="a.avatarUrl || ''" :name="acctName(a)" size="sm" />
          <div class="acct-set__main">
            <div class="acct-set__name">{{ acctName(a) }}</div>
            <div class="acct-set__meta">
              {{ t('crawl.acct.meta', { code: acctCode(a), n: a.ownedCount ?? 0 }) }}
            </div>
          </div>
          <HlSwitch
            :model-value="a.kinds?.owned"
            accent
            :disabled="acctToggling === a.steamid"
            @update:model-value="(v: boolean) => toggleAcctOwned(a, v)"
          />
        </div>
        <div v-if="!acctLoading && !acctRows.length" class="acct-set__empty">
          {{ t('crawl.acct.empty') }}
        </div>
      </div>
    </HlDialog>

    <!-- 任务记录 -->
    <div class="card section-card" data-section="crawl.section.jobs">
      <div class="section-title">{{ t('crawl.section.jobs') }}</div>
      <div v-if="loading && !jobs.length" class="hl-loading-pane"><HlSpinner /></div>
      <HlTable v-else :columns="jobColumns" :rows="jobs as unknown as Record<string, unknown>[]">
        <template #kind="{ row }">{{ kindLabel((row as unknown as CrawlJob).stats?.plan || String(row.kind || '')) }}</template>
        <template #status="{ row }">
          <span class="tag" :class="statusTag(String(row.status))">{{ statusLabel(String(row.status)) }}</span>
        </template>
        <template #regions="{ row }">
          <span v-if="Array.isArray(row.regions)">{{ row.regions.join(', ').toUpperCase() }}</span>
          <span v-else>{{ t('common.all') }}</span>
        </template>
        <template #stats="{ row }">
          <span v-if="(row as unknown as CrawlJob).stats" class="job-stats">
            {{
              t('crawl.jobs.statsText', {
                ok: (row as unknown as CrawlJob).stats?.success ?? 0,
                fail: (row as unknown as CrawlJob).stats?.failed ?? 0,
                skip: (row as unknown as CrawlJob).stats?.skipped_no_discount ?? 0,
                secs: (row as unknown as CrawlJob).stats?.elapsed_seconds ?? 0,
              })
            }}
          </span>
          <span v-else-if="row.error" class="job-error">{{ row.error }}</span>
        </template>
        <template #startedAt="{ row }">
          <span v-if="typeof row.startedAt === 'string' && row.startedAt" class="job-stats">{{ row.startedAt.slice(5, 19).replace('T', ' ') }}</span>
        </template>
      </HlTable>
    </div>
  </section>
</template>

<style scoped>
.history-rows { overflow-x: auto; }
.crawl-page {
  max-width: 960px;
  margin: 0 auto;
  display: flex;
  flex-direction: column;
  gap: 16px;
}

.section-card {
  padding: 20px 24px;
}

.section-card__header {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
}

.start-row {
  display: flex;
  align-items: center;
  gap: 12px;
  margin-top: 12px;
  flex-wrap: wrap;
}

.start-row__appids {
  width: 260px;
}

.bundle-import__input {
  width: 320px;
}

.batch-import__input {
  flex: 1;
  min-width: 280px;
}

.batch-import__side {
  display: flex;
  flex-direction: column;
  justify-content: center;
  gap: 8px;
}

.batch-import__preview {
  margin-top: 10px;
  font-size: 12px;
  color: var(--text-muted);
}

.batch-import__results {
  margin-top: 10px;
  display: flex;
  flex-direction: column;
  gap: 4px;
  max-height: 220px;
  overflow-y: auto;
}

.batch-import__result {
  display: flex;
  gap: 10px;
  font-size: 12px;
  color: var(--text-secondary);
}

.batch-import__result.is-fail {
  color: var(--danger);
}

.batch-import__result .batch-import__appid {
  min-width: 64px;
  color: var(--text-muted);
  font-variant-numeric: tabular-nums;
}

.batch-import__more {
  font-size: 12px;
  color: var(--text-muted);
}

.bundle-import__msg {
  margin-top: 10px;
  font-size: 12px;
  color: var(--text-muted);
  word-break: break-all;
}

.sys-status {
  margin-top: 12px;
  display: flex;
  flex-wrap: wrap;
  gap: 12px;
}

.sys-status__item {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 12px;
  color: var(--text-muted);
}

.progress-box {
  margin-top: 16px;
}

.progress-box__head {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-bottom: 8px;
}

.progress-box__meta {
  margin-top: 6px;
  font-size: 12px;
  color: var(--text-muted);
}

.job-stats {
  font-size: 12px;
  color: var(--text-muted);
}

.job-error {
  font-size: 12px;
  color: var(--danger);
}

.region-grid {
  margin-top: 12px;
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(200px, 1fr));
  gap: 8px;
}

.owned-follow-row {
  margin-top: 12px;
  display: flex;
  align-items: center;
  gap: 12px;
  flex-wrap: wrap;
}

.acct-set__hint {
  font-size: 12px;
  color: var(--text-muted);
  margin-bottom: 12px;
}

.acct-set__list {
  min-height: 80px;
  display: flex;
  flex-direction: column;
  gap: 4px;
  max-height: 50vh;
  overflow-y: auto;
}

.acct-set__row {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 8px 6px;
  border-radius: var(--radius);
}

.acct-set__row:hover {
  background: var(--bg-soft);
}

.acct-set__main {
  flex: 1;
  min-width: 0;
}

.acct-set__name {
  font-size: 13px;
  font-weight: 600;
  color: var(--text-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.acct-set__meta {
  font-size: 11px;
  color: var(--text-muted);
}

.acct-set__empty {
  font-size: 12px;
  color: var(--text-muted);
  text-align: center;
  padding: 20px 0;
}

.owned-follow-row__hint {
  font-size: 12px;
  color: var(--text-muted);
}

.region-item {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 10px 12px;
  border: 1px solid var(--border-soft);
  border-radius: var(--radius);
  background: var(--bg-soft);
  color: var(--text-muted);
  font-size: 13px;
  text-align: left;
  transition: all var(--transition);
  cursor: pointer;
}

.region-item:hover {
  border-color: var(--border-strong);
  color: var(--text-secondary);
}

.region-item.is-active {
  border-color: var(--success-a50);
  background: var(--success-a08);
  color: var(--success);
}

.region-item__text {
  display: flex;
  flex-direction: column;
  line-height: 1.35;
  min-width: 0;
}

.region-item__name {
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.region-item__meta {
  font-size: 11px;
  opacity: 0.75;
}

.region-item__check {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 18px;
  height: 18px;
  border-radius: 5px;
  border: 1px solid var(--border-strong);
  flex-shrink: 0;
  transition: all var(--transition);
}

.region-item.is-active .region-item__check {
  background: var(--success);
  border-color: var(--success);
  color: var(--ink-on-fill);
}

/* ── 收藏导入教程窗（步骤 + 控制台代码 + 油猴脚本原文）── */
.fav-tut__steps {
  margin: 0 0 4px;
  /* 序号标记画在左 padding 区，且全局 reset 会收走 list-style——
     两处都要显式给回，否则步骤没有编号 */
  padding-left: 20px;
  list-style: decimal;
  font-size: 12.5px;
  line-height: 1.85;
  color: var(--text-secondary);
}

.fav-tut__label {
  display: flex;
  align-items: center;
  gap: 6px;
  margin: 14px 0 6px;
  font-size: 12px;
  color: var(--text-muted);
}

.fav-tut__code {
  margin: 0;
  padding: 10px 12px;
  border: 1px solid var(--line-1);
  border-radius: 8px;
  background: var(--surface-inset);
  font-family: var(--font-mono);
  font-size: 11.5px;
  line-height: 1.65;
  color: var(--text-secondary);
  white-space: pre-wrap;
  word-break: break-all;
  max-height: 170px;
  overflow-y: auto;
}

.fav-tut__code--long {
  max-height: 260px;
}

</style>
