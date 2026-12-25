<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import {
  gamesApi,
  type GameDetail,
  type GameVersionPrices,
  type HistoryPayload,
  type RegionLinkInfo,
} from '@/api/client'
import { formatCnyFen } from '@/api/regions'
import { errorText } from '@/lib/errorText'
import { logicalEditionLabel } from '@/lib/versions'
import { alertEditionQuery } from '@/lib/notificationForms'
import { useFollowsStore } from '@/stores/follows'
import { useRegionsStore } from '@/stores/regions'
import { useI18n, type MessageKey } from '@/locales'
import { HlButton, HlEmpty, HlIcon, HlImg, HlSkeleton, message } from '@/components/ui'
import RegionFlag from '@/components/RegionFlag.vue'
import PriceTrendChart from '@/components/business/PriceTrendChart.vue'
import DiscountPattern from '@/components/business/DiscountPattern.vue'
import GameAliases from '@/components/business/GameAliases.vue'
import GameReviews from '@/components/business/GameReviews.vue'
import GameBuyingInfo from '@/components/business/GameBuyingInfo.vue'
import GameNote from '@/components/business/GameNote.vue'
import HistoryCollect from '@/components/business/HistoryCollect.vue'
import { historyRegionParam } from '@/lib/priceRefresh'

defineOptions({ name: 'MobileGameDetailView' })

const route = useRoute()
const router = useRouter()
const { t } = useI18n()
const follows = useFollowsStore()
const regionsStore = useRegionsStore()

const RECENT_KEY = 'holdexar-mobile-recent-appids'

const appid = computed(() => Number(route.params.appid))
const historyRegion = computed(() => historyRegionParam(route.query.region) || 'cn')
const detail = ref<GameDetail | null>(null)
const versions = ref<GameVersionPrices[]>([])
const selectedEdition = ref('standard')
const history = ref<HistoryPayload | null>(null)
const lowestPrice = computed(() => {
  const low = history.value?.lowest
  if (!low) return ''
  const cny = formatCnyFen(low.cnyFen)
  const currency = history.value?.points.find(point => point.cnyFen === low.cnyFen && point.timestamp === low.timestamp)?.currency
  return low.formattedPrice && currency && currency !== 'CNY' ? `${cny} / ${low.formattedPrice} ${currency}` : cny
})
const windowDays = ref(30)
const loading = ref(true)

const isFollowed = computed(() => follows.has(appid.value))

function recordRecent(id: number) {
  if (!id || id <= 0) return
  try {
    const raw = localStorage.getItem(RECENT_KEY)
    const list: number[] = raw ? JSON.parse(raw) : []
    const next = [id, ...list.filter((x) => x !== id)].slice(0, 20)
    localStorage.setItem(RECENT_KEY, JSON.stringify(next))
  } catch {
    /* ignore */
  }
}

interface MobileRegionRow {
  code: string
  nativePrice: string
  cnyFen: number
  discount: number
  subId: number | null
  updatedAt: string | null
  consistency: RegionLinkInfo['consistency']
}

const editionOptions = computed(() =>
  versions.value.map((v) => ({
    key: v.editionKey || `sub:${v.subId}`,
    label: logicalEditionLabel(v, t),
  })),
)

const activeEdition = computed(() => versions.value.find(v => (v.editionKey || `sub:${v.subId}`) === selectedEdition.value))
const heroPrice = computed(() => {
  if (selectedEdition.value === 'standard') return detail.value
  const regions = activeEdition.value?.regions ?? {}
  const prices = Object.values(regions).flatMap(cell => cell.cnyFen == null ? [] : [cell.cnyFen])
  return {
    cnCnyFen: regions.CN?.cnyFen ?? null,
    cnDiscount: regions.CN?.discount ?? 0,
    lowestPriceFen: prices.length ? Math.min(...prices) : null,
  }
})

function goAlert(region = historyRegion.value) {
  router.push({ path: '/m/alert-rules', query: { appid: String(appid.value), name: detail.value?.name ?? '', ...alertEditionQuery(region, activeEdition.value) } })
}

const regionRows = computed<MobileRegionRow[]>(() => {
  if (!detail.value) return []
  const linkage = detail.value.regionLinkage ?? {}
  const activeEd = activeEdition.value
  if (selectedEdition.value !== 'standard' && activeEd) {
    return Object.entries(activeEd.regions)
      .map(([code, cell]) => ({
        code,
        nativePrice: cell.formatted,
        cnyFen: cell.cnyFen ?? 0,
        discount: cell.discount ?? 0,
        subId: cell.subId ?? linkage[code]?.subId ?? null,
        updatedAt: linkage[code]?.updatedAt ?? null,
        consistency: cell.regionVariant
          ? ('region_variant' as const)
          : linkage[code]?.consistency ?? 'unverified',
      }))
      .sort((a, b) => a.cnyFen - b.cnyFen)
  }
  return Object.entries(detail.value.priceMatrix)
    .map(([code, cell]) => {
      const link = linkage[code]
      return {
        code,
        nativePrice: String(cell[0] ?? ''),
        cnyFen: Number(cell[1] ?? 0),
        discount: Number(cell[3] ?? 0),
        subId: link?.subId ?? null,
        updatedAt: link?.updatedAt ?? null,
        consistency: link?.consistency ?? 'unverified',
      }
    })
    .sort((a, b) => a.cnyFen - b.cnyFen)
})

function consistencyBadge(c: RegionLinkInfo['consistency']): { cls: string; text: string } {
  const keyMap: Record<RegionLinkInfo['consistency'], MessageKey> = {
    same_sub: 'mobile.detail.consistency.same_sub',
    same_edition: 'mobile.detail.consistency.same_edition',
    region_variant: 'mobile.detail.consistency.region_variant',
    unverified: 'mobile.detail.consistency.unverified',
  }
  const clsMap: Record<RegionLinkInfo['consistency'], string> = {
    same_sub: 'm-badge--success',
    same_edition: 'm-badge--accent',
    region_variant: 'm-badge--warning',
    unverified: 'm-badge--muted',
  }
  return { cls: clsMap[c], text: t(keyMap[c]) }
}

const rangeChips = computed(() => [
  { days: 30, label: t('mobile.detail.range.30d') },
  { days: 90, label: t('mobile.detail.range.90d') },
  { days: 365, label: t('mobile.detail.range.1y') },
  { days: 0, label: t('mobile.detail.range.all') },
])

let pageSeq = 0
let historySeq = 0
async function loadAll() {
  if (!appid.value || Number.isNaN(appid.value)) return
  const seq = ++pageSeq
  ++historySeq
  loading.value = true
  detail.value = null
  versions.value = []
  history.value = null
  selectedEdition.value = 'standard'
  recordRecent(appid.value)
  try {
    await regionsStore.load()
    if (seq !== pageSeq) return
    const initialRegion = historyRegion.value
    const [d, v, h] = await Promise.allSettled([
      gamesApi.detail(appid.value),
      gamesApi.versions(appid.value),
      gamesApi.history(appid.value, initialRegion, 0),
    ])
    if (seq !== pageSeq) return
    if (d.status === 'fulfilled') detail.value = d.value
    if (v.status === 'fulfilled') {
      versions.value = v.value.versions
      selectedEdition.value = editionOptions.value.find(ed => ed.key === 'standard')?.key ?? editionOptions.value[0]?.key ?? 'standard'
    }
    if (initialRegion !== historyRegion.value || selectedEdition.value !== 'standard') await reloadHistory()
    else if (h.status === 'fulfilled') history.value = h.value
  } catch (err) {
    if (seq === pageSeq) message.error(errorText(err))
  } finally {
    if (seq === pageSeq) loading.value = false
  }
}

async function toggleFollow() {
  try {
    await follows.toggle(appid.value)
  } catch (err) {
    message.error(errorText(err))
  }
}

async function reloadHistory() {
  const seq = ++historySeq
  const id = appid.value
  const region = historyRegion.value
  const sub = selectedEdition.value === 'standard' ? undefined : activeEdition.value?.regions[region.toUpperCase()]?.subId
  history.value = null
  if (selectedEdition.value !== 'standard' && !sub) return
  try {
    const result = await gamesApi.history(id, region, 0, sub)
    if (seq === historySeq && id === appid.value) history.value = result
  } catch (err) {
    if (seq === historySeq) message.error(errorText(err))
  }
}

watch([selectedEdition, historyRegion], () => {
  if (!loading.value) void reloadHistory()
})
watch(appid, () => void loadAll())
onMounted(() => void loadAll())
</script>

<template>
  <div class="m-page">
    <HlSkeleton v-if="loading" variant="card" :count="2" />
    <HlEmpty v-else-if="!detail" :text="t('mobile.discover.empty')" />

    <template v-else>
      <section class="m-card md-hero">
        <HlImg class="md-hero__cover" :src="detail.headerImage" :alt="detail.name" />
        <div class="md-hero__info">
          <h2 class="md-hero__title">{{ detail.name }}</h2>
          <p v-if="detail.developers.length || detail.publishers.length" class="md-hero__devs">
            {{ [...detail.developers, ...detail.publishers].slice(0, 2).join(' · ') }}
          </p>
          <div v-if="heroPrice" class="md-hero__price-line">
            <span class="md-hero__price">
              {{ heroPrice.cnCnyFen !== null ? formatCnyFen(heroPrice.cnCnyFen) : '—' }}
            </span>
            <span v-if="heroPrice.cnDiscount > 0" class="m-badge m-badge--success">-{{ heroPrice.cnDiscount }}%</span>
            <span v-if="heroPrice.lowestPriceFen !== null" class="m-badge m-badge--accent">
              {{ t('mobile.card.lowestRef', { price: formatCnyFen(heroPrice.lowestPriceFen) }) }}
            </span>
          </div>
          <div class="md-hero__actions">
            <HlButton size="sm" :variant="isFollowed ? 'primary' : 'default'" @click="toggleFollow">
              <HlIcon name="star" :size="14" />
              {{ isFollowed ? t('mobile.detail.followed') : t('mobile.detail.follow') }}
            </HlButton>
            <HlButton size="sm" @click="goAlert()">
              <HlIcon name="bell" :size="14" />
              {{ t('mobile.detail.setAlert') }}
            </HlButton>
            <a data-jump :href="detail.storeUrl" target="_blank" rel="noopener noreferrer" class="m-chip">
              {{ t('mobile.detail.storePage') }}
            </a>
          </div>
        </div>
      </section>

      <GameAliases :key="appid" :appid="appid" />
      <GameNote :appid="appid" />
      <GameReviews :key="'reviews-' + appid" :appid="appid" />
      <GameBuyingInfo :key="'buying-' + appid" :appid="appid" :region="historyRegion" />

      <section class="m-card md-sec">
        <div class="m-section-head">
          <h3 class="m-section-title">{{ t('mobile.detail.versionsTitle') }}</h3>
        </div>
        <p class="md-note">{{ t('mobile.detail.versionNote') }}</p>

        <div v-if="editionOptions.length > 1" class="m-chip-row">
          <button
            v-for="ed in editionOptions"
            :key="ed.key"
            type="button"
            class="m-chip"
            :class="{ 'is-active': selectedEdition === ed.key }"
            @click="selectedEdition = ed.key"
          >
            {{ ed.label }}
          </button>
        </div>

        <div class="md-region-list">
          <div v-for="row in regionRows" :key="row.code" class="md-region-row">
            <div class="md-region-row__left">
              <RegionFlag :code="row.code" />
              <div class="md-region-row__meta">
                <span class="m-badge" :class="consistencyBadge(row.consistency).cls">
                  {{ consistencyBadge(row.consistency).text }}
                </span>
                <span v-if="row.subId" class="md-sub-tag">{{ t('mobile.detail.subLabel', { id: row.subId }) }}</span>
                <span v-if="row.updatedAt" class="md-sub-tag">{{ t('mobile.detail.updatedLabel', { time: row.updatedAt.slice(0, 10) }) }}</span>
              </div>
            </div>
            <div class="md-region-row__right">
              <span class="md-region-row__cny">{{ formatCnyFen(row.cnyFen) }}</span>
              <span class="md-region-row__native">{{ row.nativePrice }}</span>
            </div>
            <HlButton size="sm" :aria-label="t('mobile.detail.setAlert') + ' ' + row.code" @click="goAlert(row.code.toLowerCase())"><HlIcon name="bell" :size="14" /></HlButton>
          </div>
        </div>
      </section>

      <section class="m-card md-sec">
        <div class="m-section-head">
          <h3 class="m-section-title">{{ t('mobile.detail.trendTitle') }} · {{ historyRegion.toUpperCase() }}</h3>
        </div>
        <HistoryCollect :appid="appid" :region="historyRegion" @settled="reloadHistory" />

        <div class="m-chip-row">
          <button
            v-for="rc in rangeChips"
            :key="rc.days"
            type="button"
            class="m-chip"
            :class="{ 'is-active': windowDays === rc.days }"
            @click="windowDays = rc.days"
          >
            {{ rc.label }}
          </button>
        </div>

        <div class="md-hist-summary">
          <span v-if="history?.lowest" class="m-badge m-badge--success">
            {{ t('mobile.detail.lowestDate', { price: lowestPrice, date: (history.lowest.timestamp || '').slice(0, 10) }) }}
          </span>
          <span class="m-badge" :class="(history?.points.length ?? 0) > 0 ? 'm-badge--muted' : 'm-badge--warning'">
            {{ (history?.points.length ?? 0) > 0 ? t('mobile.detail.historyReady', { count: history?.points.length ?? 0 }) : t('mobile.detail.historyMissing') }}
          </span>
        </div>

        <DiscountPattern v-if="history?.points.length" :pattern="history.discountPattern" />
        <PriceTrendChart
          v-if="(history?.points.length ?? 0) > 0"
          :payload="history"
          :window-days="windowDays"
          :appid="appid"
          height="240px"
          @window-change="(d) => (windowDays = d)"
        />
      </section>

      <section v-if="detail.linkedBundles.length > 0" class="m-card md-sec">
        <h3 class="m-section-title">{{ t('mobile.detail.bundlesTitle') }}</h3>
        <div class="md-bundles">
          <a
            v-for="b in detail.linkedBundles"
            :key="b.bundleId"
            :href="b.url"
            target="_blank"
            rel="noopener noreferrer"
            class="m-list-row" data-jump
          >
            <span class="m-list-row__title">{{ b.name }}</span>
            <span v-if="b.lowestPriceFen" class="m-badge m-badge--accent">{{ formatCnyFen(b.lowestPriceFen) }}</span>
          </a>
        </div>
      </section>
    </template>
  </div>
</template>

<style scoped>
.md-hero {
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.md-hero__cover {
  width: 100%;
  aspect-ratio: 460 / 215;
  border-radius: var(--radius);
  object-fit: cover;
  background: var(--surface-cover-1);
}

.md-hero__title {
  margin: 0;
  font-size: 18px;
  font-weight: 700;
  color: var(--text-primary);
}

.md-hero__devs {
  margin: 4px 0 0;
  font-size: 12px;
  color: var(--text-muted);
}

.md-hero__price-line {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
  margin-top: 8px;
}

.md-hero__price {
  font-size: 22px;
  font-weight: 700;
  color: var(--accent);
  font-variant-numeric: tabular-nums;
}

.md-hero__actions {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  margin-top: 10px;
}

.md-sec {
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.md-note {
  margin: 0;
  font-size: 12px;
  color: var(--text-muted);
}

.md-region-list {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.md-region-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 8px 10px;
  border-radius: var(--radius);
  background: var(--surface-card-2);
}

.md-region-row__left {
  display: flex;
  flex-direction: column;
  gap: 4px;
  min-width: 0;
}

.md-region-row__meta {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 5px;
}

.md-sub-tag {
  font-size: 11px;
  color: var(--text-muted);
  font-variant-numeric: tabular-nums;
}

.md-region-row__right {
  text-align: right;
  flex-shrink: 0;
}

.md-region-row__cny {
  display: block;
  font-size: 14px;
  font-weight: 700;
  color: var(--text-primary);
  font-variant-numeric: tabular-nums;
}

.md-region-row__native {
  display: block;
  font-size: 11px;
  color: var(--text-muted);
}

.md-hist-summary {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}

.md-bundles {
  display: flex;
  flex-direction: column;
  gap: 8px;
}
</style>
