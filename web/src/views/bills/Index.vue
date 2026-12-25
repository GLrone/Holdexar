<script setup lang="ts">
/* 完整账单 —— Steam 消费档案（卷宗风）。
   数据由后端常驻任务用 Cookie 在线拉取（history 全量 deep-form 翻页 +
   licenses 分页全量），服务端按交易当日汇率（fx_rate_history 档案）折算
   CNY。三个视图：消费明细 / 充值流水 / 许可证（零售 CDK / 礼物 / 免费，
   家庭页「入库许可证 · CDK 花费台账」模块已并入许可证页签）。 */
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import type { EChartsOption } from 'echarts'
import { use } from 'echarts/core'
import { CanvasRenderer } from 'echarts/renderers'
import { BarChart, LineChart } from 'echarts/charts'
import { GridComponent, TooltipComponent, LegendComponent } from 'echarts/components'
import VChart from 'vue-echarts'

import {
  HlButton,
  HlEmpty,
  HlIcon,
  HlNewBadge,
  HlPopconfirm,
  HlSegmented,
  HlSkeleton,
  HlTabs,
  message,
} from '@/components/ui'
import { newFeatureHintKey, useNewFeatureSeen } from '@/lib/newFeatures'
import { useSettingsStore } from '@/stores/settings'
const settingsStore = useSettingsStore()
const { show: showInsightsNew, dismiss: dismissInsightsNew } = useNewFeatureSeen(
  'bills.insights',
  settingsStore,
)
import { billsApi, type BillImportItem, type BillOverview } from '@/api/client'
import { normalizeAvatarUrl } from '@/api/avatar'
import { axisPointerStyle, revealChart, useChartPalette, useTipPalette } from '@/api/chartTheme'
import { useI18n, useLocaleFormat } from '@/locales'
import { errorText } from '@/lib/errorText'
import { useAccountStore } from '@/stores/account'
import { useBillsSyncStore } from '@/stores/billsSync'
import { usePageTabs } from '@/composables/usePageTabs'
import LedgerTab from './LedgerTab.vue'
import TopupTab from './TopupTab.vue'
import CdkTab from './CdkTab.vue'
import './bills.css'

use([CanvasRenderer, BarChart, LineChart, GridComponent, TooltipComponent, LegendComponent])

const { t } = useI18n()
const fmt = useLocaleFormat()

const router = useRouter()
const { activeTab, tabItems } = usePageTabs('/bills')

/** tooltip 主题化配色（悬停提示窗规范：echarts 默认白底脱离双主题，禁止） */
const tipPalette = useTipPalette()

/** 画布配色（图例 / 轴 / 轴文字 / 涨跌柱色 / 累计线），与另两图同出口 */
const palette = useChartPalette()

/* ── 账单（多账户）选择 ── */
const imports = ref<BillImportItem[]>([])
const activeId = ref<number | null>(null)
const overview = ref<BillOverview | null>(null)
const loading = ref(false)
const loadError = ref('')
const accountStore = useAccountStore()

/** 按账号归属取头像，未归属的历史账单使用导入快照。 */
const heroAvatar = computed(() => {
  const o = overview.value
  if (!o) return ''
  const acc = accountStore.accounts.find((a) => a.steam_id === o.steamId)
  return normalizeAvatarUrl(acc?.avatar_url) || o.avatar || ''
})

let overviewSeq = 0
async function loadOverview(refreshList = false, preferredId?: number) {
  const seq = ++overviewSeq
  loadError.value = ''
  loading.value = true
  try {
    if (refreshList) {
      const res = await billsApi.listImports()
      if (seq !== overviewSeq) return
      imports.value = res.imports
      activeId.value = res.imports.find(i => i.id === preferredId)?.id
        ?? res.imports.find(i => i.steamId === accountStore.active?.steam_id)?.id
        ?? res.imports[0]?.id ?? null
    }
    const result = activeId.value == null ? null : await billsApi.overview(activeId.value)
    if (seq === overviewSeq) overview.value = result
  } catch (e) {
    if (seq !== overviewSeq) return
    loadError.value = errorText(e)
    message.error(loadError.value)
    overview.value = null
  } finally {
    if (seq === overviewSeq) loading.value = false
  }
}

async function selectImport(id: number) {
  if (activeId.value === id) return
  activeId.value = id
  await loadOverview()
}

/* ── 同步（后端用 Cookie 在线拉全量，不再走文件导入）──
   生命周期在 billsSync store：进度轮询、顶部状态胶囊任务位、结果消息都在那里，
   切页不中断；本组件只在收场后刷新账册数据（已卸载时 Vue 写死引用无害）。 */
const billsSync = useBillsSyncStore()
const syncing = computed(() => billsSync.syncing)
const syncSnapshot = computed(() => billsSync.snapshot)

watch(() => accountStore.accounts.map(a => [a.steam_id, a.bills_synced_at].join(':')).join('|'), () => loadOverview(true))
watch(() => syncSnapshot.value?.running, (running, wasRunning) => {
  if (wasRunning && !running && !syncing.value && syncSnapshot.value?.importId) void loadOverview(true)
})

async function syncNow() {
  const res = await billsSync.syncNow(overview.value?.steamId || accountStore.active?.steam_id)
  if (res) await loadOverview(true, res.importId)
}

async function removeImport(item: BillImportItem) {
  try {
    await billsApi.removeImport(item.id)
    message.success(t('bills.delete.success', { nickname: item.nickname }))
    await loadOverview(true)
  } catch (e) {
    message.error(errorText(e))
  }
}

/* ── 金额格式化 ──
   原为写死 `toLocaleString('zh-CN')`，改走 useLocaleFormat()。zh-CN 与 en-US 的
   数字输出逐字相同（分组符与小数点同形，见 locales/format.ts 的说明），故显示
   与原实现完全一致，换掉的是「将来加入分组规则不同的语言不必再回头改这里」。
   `¥` 符号留在组件侧（同 yAxis 的 `¥{value}`），不进词条；金额本身也不以已格式
   化的数字串形式塞进词条——词条里只有 {amount} 占位符。 */
const fmtFen = (fen: number | null | undefined) => (fen == null ? '—' : `¥${fmt.money(fen / 100)}`)
const fmtNum = (n: number) => fmt.group(n)

/* ── 统计卡 ── */
const refundRate = computed(() => {
  const s = overview.value?.summary
  if (!s || !s.spendFen) return null
  return `${((s.refundFen / s.spendFen) * 100).toFixed(1)}%`
})

const stats = computed(() => {
  const s = overview.value?.summary
  if (!s) return []
  return [
    { key: 'net', label: t('bills.stats.net.label'), value: fmtFen(s.netFen), sub: t('bills.stats.net.sub'), tone: 'accent', big: true, tip: '' },
    { key: 'spend', label: t('bills.stats.spend.label'), value: fmtFen(s.spendFen), sub: t('bills.stats.spend.sub', { count: fmtNum(s.orders) }), tone: '', big: false, tip: '' },
    { key: 'refund', label: t('bills.stats.refund.label'), value: fmtFen(s.refundFen), sub: refundRate.value ? t('bills.stats.refund.sub', { rate: refundRate.value }) : '', tone: 'danger', big: false, tip: '' },
    { key: 'quota', label: t('bills.stats.quota.label'), value: fmtFen(s.quotaFen), sub: t('bills.stats.quota.sub'), tone: 'success', big: false, tip: t('bills.stats.quota.tip', { self: fmtFen(s.selfNetFen), gift: fmtFen(s.giftNetFen) }) },
    { key: 'topup', label: t('bills.stats.topup.label'), value: fmtFen(s.topupNetFen), sub: t('bills.stats.topup.sub', { count: fmtNum(overview.value?.counts.topupTxs ?? 0) }), tone: 'violet', big: false, tip: '' },
  ]
})

const discountBands = ['full', 'under25', 'from25', 'from50', 'from75', 'unknown'] as const
const discountTotal = computed(() => discountBands.reduce((sum, band) =>
  sum + (overview.value?.purchaseDiscounts?.[band] ?? 0), 0))

/* ── 月度图（柱=当月净支出，线=累计）── */

const chartYear = ref<string>('all')
watch(() => overview.value?.id, () => { chartYear.value = 'all' })
const spendingRows = computed(() => {
  const bill = overview.value
  if (!bill?.summary.ingame || !bill.summary.txCount) return []
  return [{ year: 'all', ...bill.summary }, ...bill.years]
})
const yearOptions = computed(() => [
  { label: t('bills.year.all'), value: 'all' },
  ...(overview.value?.years ?? []).map((y) => ({
    label: t('bills.year.value', { year: y.year }),
    value: y.year,
  })),
])

/**
 * 入场不动画、只有「用户主动切换年份」才做数据过渡。
 *
 * echarts 的入场动画由 rAF 驱动，后台标签页里 rAF 被限流时动画会永停
 * 第一帧——柱高为 0，看起来就是一张空图，动画只允许在用户主动交互的时刻开启。
 * 切年份必须是用户点了 chips 才可能发生，所以那一刻开动画是安全的。
 */
const animateChart = ref(false)
let animResetTimer: number | undefined

watch(chartYear, () => {
  animateChart.value = true
  window.clearTimeout(animResetTimer)
  animResetTimer = window.setTimeout(() => {
    animateChart.value = false
  }, 500)
})
onUnmounted(() => window.clearTimeout(animResetTimer))

const monthRows = computed(() => {
  const all = overview.value?.monthSeries ?? []
  if (chartYear.value === 'all') return all
  return all.filter((m) => m.month.startsWith(chartYear.value))
})

// 左→右描线入场（与走势图 / 汇率图同一实现，见 api/chartTheme 的 revealChart）。
// 挂在 monthRows 上：数据到位即展开，切年份也会重放；空态不播。
const wipe = ref(false)
watch(monthRows, () => {
  if (monthRows.value.length) revealChart(wipe)
})

const chartOption = computed((): EChartsOption => {
  const rows = monthRows.value
  let acc = 0
  const netYuan = rows.map((m) => m.netFen / 100)
  const cum = rows.map((m) => (acc += m.netFen) / 100)
  const c = palette.value
  const tip = tipPalette.value
  return {
    // 入场同步落画（后台标签页 rAF 限流会把入场动画钉在首帧，柱高为 0 = 空图）；
    // 只有用户点年份 chips 触发的数据更新才过渡（见 animateChart）。
    animation: animateChart.value,
    animationDuration: 300,
    animationDurationUpdate: 400,
    animationEasingUpdate: 'cubicOut',
    backgroundColor: 'transparent',
    grid: { left: 56, right: 56, top: 32, bottom: 28 },
    // 悬停时贴在轴上的指示线与轴标签框（走 tooltip 同款底/框）
    axisPointer: axisPointerStyle(c, tip),
    tooltip: {
      trigger: 'axis',
      // 悬停窗走主题 token（echarts 默认白底黑字脱离双主题）
      backgroundColor: tip.bg,
      borderColor: tip.border,
      borderWidth: 1,
      borderRadius: 6,
      padding: [7, 11],
      textStyle: { color: tip.text, fontSize: 12 },
      extraCssText: `box-shadow: ${tip.shadow};`,
      valueFormatter: (v) => typeof v === 'number' ? `¥${v.toFixed(2)}` : '—',
    },
    legend: { textStyle: { color: c.label, fontSize: 11 }, top: 0, right: 0 },
    xAxis: {
      type: 'category',
      data: rows.map((m) => m.month.slice(2)),
      axisLabel: { color: c.label, fontSize: 10 },
      axisLine: { lineStyle: { color: c.axis } },
      axisTick: { show: false },
    },
    yAxis: [
      {
        type: 'value',
        axisLabel: { color: c.label, fontSize: 10, formatter: '¥{value}' },
        splitLine: { lineStyle: { color: c.grid } },
      },
      { type: 'value', show: false },
    ],
    series: [
      {
        // 图例名进词条：本图注册了 LegendComponent，这两个名字真的显示在图例里
        // （PriceTrendChart 不译 series.name 的理由是它没注册 legend，不适用这里）。
        // computed 求值期调 t()，读 locale store 即建立依赖，切语言会重算。
        name: t('bills.chart.legend.net'),
        type: 'bar',
        data: netYuan.map((v) => ({
          value: v,
          // 涨跌取正负语义色。此处曾写死 `#1c6ea4`（浅色 --accent）配 `#e74c3c`
          // （深色 --danger）—— 一根柱子上各取一个主题的常量，两边都不对。
          itemStyle: { color: v >= 0 ? c.positive : c.negative, borderRadius: [3, 3, 0, 0] },
        })),
        barMaxWidth: 14,
      },
      {
        name: t('bills.chart.legend.cum'),
        type: 'line',
        yAxisIndex: 1,
        data: cum,
        symbol: 'none',
        lineStyle: { color: c.success, width: 2 },
        itemStyle: { color: c.success },
        smooth: true,
      },
    ],
  }
})

onMounted(() => {
  void billsSync.attach()
  void loadOverview(true)
})
</script>

<template>
  <section class="bills-page">
    <!-- ═══ 空态：尚无账单（HlEmpty 居中容器 + 富插槽正文）═══ -->
    <div v-if="loadError" class="card section-card" role="alert">
      {{ loadError }}
      <HlButton size="sm" @click="loadOverview(true, activeId ?? undefined)">{{ t('common.retry') }}</HlButton>
    </div>
    <HlSkeleton v-if="loading && !imports.length" variant="text" :count="1" :rows="6" />
    <div v-else-if="!imports.length && !loadError" class="card section-card">
      <HlEmpty icon="📜">
        <h3>{{ t('bills.empty.title') }}</h3>
        <!-- 整句一条词条、行内 <b> 与 <br /> 写在词条值里，v-html 渲染
             （同 bundles.calc.excludeHint 先例）。按强调边界切三段再拼，
             英文拼不出完整句子。 -->
        <p class="bills-empty__text" v-html="t('bills.empty.desc')"></p>
        <div class="bills-empty__actions">
          <HlButton
            v-if="!accountStore.accounts.length"
            variant="primary"
            @click="router.push('/account')"
          >
            {{ t('bills.empty.goBind') }}
          </HlButton>
          <HlButton
            :variant="accountStore.accounts.length ? 'primary' : 'default'"
            :disabled="syncing || !!syncSnapshot?.running"
            :loading="syncing"
            @click="syncNow"
          >
            <HlIcon v-if="!syncing" name="refresh" /> {{ syncing ? t('bills.sync.inProgress') : t('bills.sync.cta') }}
          </HlButton>
        </div>
      </HlEmpty>
    </div>

    <template v-else-if="imports.length">
      <!-- ═══ 账户卷宗头 ═══ -->
      <div class="card section-card bills-hero" data-section="bills.section.overview">
        <div class="bills-hero__id">
          <img v-if="heroAvatar" :src="heroAvatar" class="bills-hero__avatar" alt="" />
          <span v-else class="bills-hero__avatar bills-hero__avatar--ph">👤</span>
          <div class="bills-hero__who">
            <div class="bills-hero__nick">{{ overview?.nickname ?? '…' }}</div>
            <div class="bills-hero__meta">
              <span v-if="overview?.importedAt">{{ t('bills.hero.syncedAt', { date: overview.importedAt.slice(0, 10) }) }}</span>
              <span class="tag" :title="t('bills.hero.txCountTip')">{{ t('bills.hero.txCount', { count: fmtNum(overview?.summary.txCount ?? 0) }) }}</span>
              <span v-if="(overview?.summary.fxMissing ?? 0) > 0" class="tag tag--warning">
                {{ t('bills.hero.fxMissing', { count: overview?.summary.fxMissing ?? 0 }) }}
              </span>
            </div>
          </div>
        </div>

        <div class="bills-hero__value">
          <div class="bills-hero__value-label">
            {{ t('bills.hero.valueLabel') }} <span class="bills-hero__value-f">{{ t('bills.hero.valueFormula') }}</span>
          </div>
          <div class="bills-hero__value-num">{{ fmtFen(overview?.summary.accountValueFen ?? 0) }}</div>
          <div class="bills-hero__value-c">
            <span>{{ t('bills.hero.selfNet', { amount: fmtFen(overview?.summary.selfNetFen ?? 0) }) }}</span>
            <i>+</i>
            <span>{{ t('bills.hero.cdkTotal', { amount: fmtFen(overview?.summary.cdkTotalFen ?? 0) }) }}</span>
          </div>
        </div>

        <div class="bills-hero__actions">
          <div v-if="syncSnapshot?.running" class="tag tag--warning bills-sync-note">{{ t('bills.sync.autoRunning') }}</div>
          <div
            v-else-if="syncSnapshot?.error"
            class="tag tag--warning bills-sync-note"
            :title="t('bills.sync.errorRetry', { error: syncSnapshot.error })"
          >{{ t('bills.sync.lastFailed') }}</div>
          <HlButton
            variant="primary"
            :disabled="syncing || !!syncSnapshot?.running"
            :loading="syncing"
            @click="syncNow"
          >
            <HlIcon v-if="!syncing" name="refresh" /> {{ syncing ? t('bills.sync.inProgress') : t('bills.sync.ctaShort') }}
          </HlButton>
          <HlButton size="sm" variant="text" @click="router.push('/rates')">
            <HlIcon name="chart" :size="14" />
            {{ t('nav.rates') }}
          </HlButton>
          <HlButton size="sm" variant="text" @click="router.push('/toolbox')">
            <HlIcon name="wrench" :size="14" />
            {{ t('nav.toolbox') }}
          </HlButton>
        </div>
      </div>

      <!-- ═══ 账户切换 chips（每枚 chip 自带删除键：删除动作与账户成组，
           不做集中平铺——集中时删除键与账户对不上号）═══ -->
      <div v-if="imports.length > 1" class="bills-accounts">
        <div v-for="imp in imports" :key="imp.id" class="bills-accounts__item">
          <button
            type="button"
            class="bills-accounts__chip"
            :class="{ 'is-on': imp.id === activeId }"
            @click="selectImport(imp.id)"
          >
            {{ imp.nickname || t('bills.accounts.fallbackName', { id: imp.id }) }}
            <span class="bills-accounts__net">{{ fmtFen(imp.gameNetFen) }}</span>
          </button>
          <HlPopconfirm
            :text="t('bills.accounts.confirmDelete', { nickname: imp.nickname })"
            :confirm-label="t('bills.action.delete')"
            class="bills-accounts__del"
            @confirm="removeImport(imp)"
          >
            <button type="button" class="bills-accounts__delbtn" :title="t('bills.accounts.deleteTip')">
              <HlIcon name="delete" />
            </button>
          </HlPopconfirm>
        </div>
      </div>

      <template v-if="overview">
        <!-- ═══ 统计条 ═══ -->
        <div class="bills-stats" data-section="bills.section.stats">
          <div
            v-for="st in stats"
            :key="st.key"
            class="bills-stat"
            :class="[`bills-stat--${st.tone}`, { 'bills-stat--big': st.big }]"
            :title="st.tip"
          >
            <div class="bills-stat__label">{{ st.label }}</div>
            <div class="bills-stat__num">{{ st.value }}</div>
            <div v-if="st.sub" class="bills-stat__sub">{{ st.sub }}</div>
          </div>
        </div>

        <!-- ═══ 月度走势 ═══ -->
        <div class="card section-card" data-section="bills.section.chart">
          <div class="bills-chart-head">
            <div>
              <div class="section-title">{{ t('bills.chart.title') }}</div>
              <div class="section-desc">{{ t('bills.chart.desc') }}</div>
            </div>
            <HlSegmented v-model="chartYear" :options="yearOptions" />
          </div>
          <VChart
            v-if="monthRows.length"
            class="bills-chart"
            :class="{ 'hl-chart-wipe': wipe }"
            :option="chartOption"
            autoresize
          />
          <HlEmpty v-else icon="📉" :text="t('bills.chart.empty')" />
        </div>

        <section class="card section-card bills-profile" data-section="bills.section.profile" @click.capture="dismissInsightsNew">
          <div class="section-title">
            {{ t('bills.section.profile') }}
            <HlNewBadge
              v-if="showInsightsNew"
              size="sm"
              :hint="t(newFeatureHintKey('bills.insights'))"
              style="margin-left: 6px"
            />
          </div>
          <div class="section-desc">{{ t('bills.profile.note') }}</div>
          <div v-if="spendingRows.length" class="bills-profile__table">
            <table class="bills-market" :aria-label="t('bills.section.profile')">
              <thead>
                <tr>
                  <th scope="col">{{ t('bills.profile.year') }}</th>
                  <th scope="col">{{ t('bills.profile.ingame') }}</th>
                  <th scope="col">{{ t('bills.profile.share') }}</th>
                  <th scope="col">{{ t('bills.stats.spend.label') }}</th>
                  <th scope="col">{{ t('bills.stats.refund.label') }}</th>
                  <th scope="col">{{ t('bills.stats.net.label') }}</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="p in spendingRows" :key="p.year" class="bills-profile__row" :class="{ 'is-on': chartYear === p.year }">
                  <th scope="row">
                    <button type="button" class="bills-chip" :aria-pressed="chartYear === p.year" @click="chartYear = p.year">
                      {{ p.year === 'all' ? t('bills.year.all') : t('bills.year.value', { year: p.year }) }}
                    </button>
                    <small v-if="p.year !== 'all' && p.fxMissing">{{ t('bills.hero.fxMissing', { count: fmtNum(p.fxMissing) }) }}</small>
                  </th>
                  <td :data-label="t('bills.profile.ingame')">
                    <b class="mono">{{ fmtFen(p.ingame.spendFen) }}</b>
                    <small>{{ t('bills.stats.spend.sub', { count: fmtNum(p.ingame.orders) }) }}</small>
                  </td>
                  <td class="bills-profile__share mono" :data-label="t('bills.profile.share')">
                    <template v-if="p.ingame.sharePct != null">
                      {{ p.ingame.sharePct.toFixed(1) }}%
                      <span class="bills-discounts__track" aria-hidden="true">
                        <i :style="{ width: p.ingame.sharePct + '%' }" />
                      </span>
                    </template>
                    <template v-else>—</template>
                  </td>
                  <td :data-label="t('bills.stats.spend.label')">
                    <span class="mono">{{ fmtFen(p.spendFen) }}</span>
                    <small>{{ t('bills.stats.spend.sub', { count: fmtNum(p.orders) }) }}</small>
                  </td>
                  <td class="mono" :data-label="t('bills.stats.refund.label')">{{ fmtFen(p.refundFen) }}</td>
                  <td class="mono" :data-label="t('bills.stats.net.label')">{{ fmtFen(p.netFen) }}</td>
                </tr>
              </tbody>
            </table>
          </div>
          <div v-else class="section-desc">{{ t('bills.profile.empty') }}</div>
          <div v-if="spendingRows.length && overview.summary.fxMissing" class="bills-market-note">
            {{ t('bills.profile.missing', { count: fmtNum(overview.summary.fxMissing), ingame: fmtNum(overview.summary.ingame.missing) }) }}
          </div>
        </section>

        <div class="bills-breakdown">
          <section class="card section-card">
            <div class="section-title">
              {{ t('bills.discount.title') }}
              <span class="tag">{{ t('bills.discount.orders', { count: fmtNum(discountTotal) }) }}</span>
            </div>
            <div class="section-desc">{{ t('bills.discount.note') }}</div>
            <div v-if="discountTotal" class="bills-discounts">
              <div v-for="band in discountBands" :key="band" class="bills-discounts__row">
                <span>{{ t(`bills.discount.${band}`) }}</span>
                <span class="bills-discounts__track" aria-hidden="true">
                  <i :style="{ width: `${100 * overview.purchaseDiscounts[band] / discountTotal}%` }" />
                </span>
                <b class="mono">{{ fmtNum(overview.purchaseDiscounts[band]) }}</b>
              </div>
            </div>
            <div v-else class="section-desc">{{ t('bills.discount.empty') }}</div>
          </section>

          <section class="card section-card">
            <div class="section-title">{{ t('bills.market.title') }}</div>
            <div class="section-desc">{{ t('bills.market.note') }}</div>
            <div v-if="!overview.market" class="bills-market-note">{{ t('bills.market.resync') }}</div>
            <template v-else>
              <table v-if="overview.market.byCurrency.length" class="bills-market" :aria-label="t('bills.market.title')">
                <thead>
                  <tr>
                    <th scope="col">{{ t('bills.ledger.detail.currency') }}</th>
                    <th scope="col">{{ t('bills.market.income') }}</th>
                    <th scope="col">{{ t('bills.market.expense') }}</th>
                    <th scope="col">{{ t('bills.market.net') }}</th>
                  </tr>
                </thead>
                <tbody>
                  <tr v-for="row in overview.market.byCurrency" :key="row.currency" class="mono">
                    <th scope="row">{{ row.currency }}</th>
                    <td>{{ fmt.group(row.income) }}</td>
                    <td>{{ fmt.group(row.expense) }}</td>
                    <td><b>{{ fmt.group(row.net) }}</b></td>
                  </tr>
                </tbody>
              </table>
              <div v-else-if="!overview.market.unclassified" class="section-desc">{{ t('bills.market.empty') }}</div>
              <div v-if="overview.market.unclassified" class="bills-market-note">
                {{ t('bills.market.excluded', { count: fmtNum(overview.market.unclassified) }) }}
              </div>
            </template>
          </section>
        </div>

        <!-- ═══ 三视图 ═══ -->
        <HlTabs v-model="activeTab" :tabs="tabItems" class="bills-tabs" data-section="bills.section.ledger">
          <template #default="{ active }">
            <LedgerTab
              v-if="active === 'ledger'"
              :import-id="overview.id"
              :years="overview.years"
              :warnings="overview.warnings"
            />
            <TopupTab
              v-else-if="active === 'topup'"
              :import-id="overview.id"
              :by-currency="overview.topupByCurrency"
              :summary="overview.summary"
            />
            <CdkTab
              v-else-if="active === 'cdk'"
              :import-id="overview.id"
              :counts="overview.counts"
              @changed="loadOverview()"
            />
          </template>
        </HlTabs>
      </template>
    </template>
  </section>
</template>

<style scoped>
/* 空态富插槽正文：HlEmpty 已居中，这里只补行高与上边距 */
.bills-empty__text {
  max-width: 460px;
  font-size: 12.5px;
  line-height: 1.8;
  margin-top: 6px;
}
</style>
