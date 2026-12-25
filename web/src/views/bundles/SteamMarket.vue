<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { ApiError } from '@/api/client'
import { marketApi, type MarketBoardId, type MarketPage } from '@/api/market'
import { HlButton, HlChip, HlEmpty, HlInput, HlSelect, HlSkeleton, message } from '@/components/ui'
import { useI18n, useLocaleFormat, type MessageKey } from '@/locales'
import MarketCover from './MarketCover.vue'

const { t } = useI18n()
const fmt = useLocaleFormat()
const current = ref<MarketPage>()
const busy = ref(false)
const error = ref<MessageKey>()
const retry = ref(1)
const board = ref<MarketBoardId>('py_hot')
const boards = computed(() => [
  { value: 'py_hot', label: t('market.board.pyHot') },
  { value: 'py_top', label: t('market.board.pyTop') },
  { value: 'cici_recommend', label: t('market.board.ciciRecommend') },
  { value: 'cici_hot', label: t('market.board.ciciHot') },
  { value: 'cici_weekly', label: t('market.board.ciciWeekly') },
  { value: 'cici_newest', label: t('market.board.ciciNewest') },
  { value: 'cici_price_asc', label: t('market.board.ciciPriceAsc') },
  { value: 'cici_price_desc', label: t('market.board.ciciPriceDesc') },
  { value: 'cici_range', label: t('market.board.ciciRange') },
])
const minInput = ref('')
const maxInput = ref('')
const appliedMin = ref('')
const appliedMax = ref('')
const search = ref('')
const stockOnly = ref(false)
const underLow = ref(false)
const sort = ref('popular')
const sorts = computed(() => [
  { value: 'popular', label: t('market.popular') },
  { value: 'cheapest', label: t('market.cheapest') },
  { value: 'most', label: t('market.most') },
])
const source = computed(() => board.value.startsWith('cici') ? 'cici' : 'steampy')
const hasStock = computed(() => board.value === 'py_hot')
const priceKey = computed<MessageKey>(() => board.value === 'py_top' ? 'market.price.pyTop' : source.value === 'cici' ? 'market.price.cici' : 'market.price')
const noteKey = computed<MessageKey>(() => board.value === 'py_top' ? 'market.note.pyTop' : source.value === 'cici' ? 'market.note.cici' : 'market.note')
const updatingKey = computed<MessageKey>(() => board.value === 'py_hot' ? 'market.updating' : 'market.updatingBoard')
const when = computed(() => current.value ? fmt.dateTime(current.value.updatedAt) : '')

const rows = computed(() => {
  const key = search.value.trim().toLowerCase()
  const result = (current.value?.items ?? []).filter(item =>
    (!key || item.title.toLowerCase().includes(key) || String(item.appid).includes(key))
    && (!stockOnly.value || (item.stock ?? 0) > 0)
    && (!underLow.value || (item.price != null && item.lowest != null && item.price < item.lowest)),
  )
  if (sort.value === 'cheapest') result.sort((a, b) => (a.price ?? Infinity) - (b.price ?? Infinity))
  if (sort.value === 'most') result.sort((a, b) => (b.stock ?? -1) - (a.stock ?? -1))
  return result
})

function amount(value: number | null) {
  return value == null ? '—' : fmt.currency(value, 'CNY')
}

let disposed = false
let seq = 0

async function load(page = 1, refresh = false) {
  const id = ++seq
  busy.value = true
  error.value = undefined
  retry.value = page
  const to = '/bundles?s=market'
  const show = () => message.loading(t(updatingKey.value))
  let close = refresh || current.value ? show() : undefined
  const timer = close ? undefined : setTimeout(() => { if (!disposed && id === seq) close = show() }, 500)
  try {
    const data = board.value === 'py_hot'
      ? await marketApi.list(page, refresh)
      : await marketApi.boards(board.value, page, refresh, appliedMin.value, appliedMax.value)
    if (disposed || id !== seq) return
    current.value = data
    if (close) {
      if (data.stale) message.warning(t('market.stale'), { to })
      else message.success(t('market.loaded', { page: data.page, count: data.items.length }), { to })
    }
  } catch (e) {
    if (disposed || id !== seq) return
    error.value = e instanceof ApiError && e.status === 422 && board.value === 'py_hot' ? 'market.limited' : 'market.failed'
    if (close) message.error(t(error.value), { to })
  } finally {
    clearTimeout(timer)
    if (!disposed && id === seq) busy.value = false
    if (id === seq) close?.()
  }
}

function applyRange() {
  appliedMin.value = minInput.value.trim()
  appliedMax.value = maxInput.value.trim()
  if (!appliedMin.value && !appliedMax.value) {
    message.warning(t('market.needRange'))
    return
  }
  void load(1)
}

watch(board, () => {
  stockOnly.value = false
  underLow.value = false
  sort.value = 'popular'
  minInput.value = ''
  maxInput.value = ''
  appliedMin.value = ''
  appliedMax.value = ''
  current.value = undefined
  error.value = undefined
  if (board.value !== 'cici_range') void load(1)
})

onMounted(() => void load())
onBeforeUnmount(() => { disposed = true })
</script>

<template>
  <section class="market" :aria-label="t('market.view')" :aria-busy="busy">
    <div class="market-controls bundle-toolbar">
      <span class="market-brand">{{ t('market.view') }}</span>
      <HlSelect v-model="board" :options="boards" :aria-label="t('market.board')" />
      <template v-if="board === 'cici_range'">
        <HlInput v-model="minInput" class="price-box" type="number" min="0" :placeholder="t('market.minPrice')" :aria-label="t('market.minPrice')" />
        <HlInput v-model="maxInput" class="price-box" type="number" min="0" :placeholder="t('market.maxPrice')" :aria-label="t('market.maxPrice')" />
        <HlButton size="sm" :disabled="busy" @click="applyRange">{{ t('market.apply') }}</HlButton>
      </template>
      <HlInput v-model="search" class="search-box" type="search" :placeholder="t('market.filter')" :aria-label="t('market.filter')" />
      <HlChip v-if="hasStock" :on="stockOnly" :aria-pressed="stockOnly" @click="stockOnly = !stockOnly">{{ t('market.stockOnly') }}</HlChip>
      <HlChip v-if="hasStock" :on="underLow" :aria-pressed="underLow" @click="underLow = !underLow">{{ t('market.underLow') }}</HlChip>
      <HlSelect v-model="sort" :options="sorts" :aria-label="t('market.sort')" />
      <HlButton size="sm" :loading="busy" @click="load(current?.page, true)">{{ t('market.refresh') }}</HlButton>
    </div>
    <div class="market-controls">
      <span v-if="current" role="status">{{ t('market.amount', { n: rows.length }) }} · {{ t('market.updated', { time: when }) }}</span>
      <div v-if="current" class="pager">
        <HlButton size="sm" :disabled="busy || current.page <= 1" @click="load(current.page - 1)">{{ t('market.prev') }}</HlButton>
        <strong>{{ t('market.page', { n: current.page }) }}</strong>
        <HlButton size="sm" :disabled="busy || current.page >= current.pages" @click="load(current.page + 1)">{{ t('market.next') }}</HlButton>
      </div>
    </div>
    <div v-if="error" class="warning" role="alert">
      {{ t(error) }}
      <a data-jump v-if="error === 'market.limited'" href="https://steampy.com/" target="_blank" rel="noopener noreferrer">SteamPY</a>
      <HlButton v-else size="sm" @click="load(retry, true)">{{ t('market.retry') }}</HlButton>
    </div>
    <p v-else-if="current?.stale" class="warning" role="status">{{ t('market.stale') }}</p>
    <HlSkeleton v-if="!current && busy" variant="card" :count="4" />
    <HlEmpty v-else-if="(!current && board === 'cici_range') || (current && !rows.length)" icon="" :text="t(!current ? 'market.needRange' : 'market.none')" />
    <ul v-else-if="rows.length" class="market-list">
      <li v-for="item in rows" :key="item.appid + '-' + item.subId + '-' + item.title" class="card">
        <MarketCover :cover="item.cover" :appid="item.appid" />
        <div class="title">
          <a data-jump :href="item.url" :aria-label="t('market.open', { name: item.title })" target="_blank" rel="noopener noreferrer">{{ item.title }}</a>
          <small>AppID {{ item.appid }}</small>
        </div>
        <dl>
          <div><dt>{{ t(priceKey) }}</dt><dd :class="{ 'key-price': item.price != null }">{{ amount(item.price) }}</dd></div>
          <div><dt>{{ t('market.stock') }}</dt><dd>{{ item.stock ?? '—' }}</dd></div>
          <div><dt>{{ t('market.original') }}</dt><dd>{{ amount(item.original) }}</dd></div>
          <div><dt>{{ t('market.current') }}</dt><dd>{{ amount(item.current) }}</dd></div>
          <div><dt>{{ t('market.low') }}</dt><dd>{{ amount(item.lowest) }}</dd></div>
        </dl>
      </li>
    </ul>
    <p class="caption">{{ t(noteKey) }}</p>
  </section>
</template>

<style scoped>
.market-controls, .pager, .warning { display: flex; flex-wrap: wrap; align-items: center; gap: 10px; }
.market-controls { margin-bottom: 14px; color: var(--text-secondary); font-size: 13px; }
.market-brand { display: inline-flex; align-items: center; gap: 6px; font-weight: 600; color: var(--text-primary); }
.market-controls :deep(.hl-select-wrap) { width: min(210px, 100%); }
.market-controls .price-box { width: 96px; }
.pager { margin-left: auto; }
.warning { color: var(--warning); margin-bottom: 12px; }
.market-list { display: grid; gap: 8px; margin: 0; padding: 0; list-style: none; }
.market-list li { display: flex; flex-wrap: wrap; align-items: center; gap: 16px; padding: 14px; }
.market-list li:is(:hover, :focus-within) { border-color: var(--accent); }
.market-list :deep(img) { width: clamp(90px, 10vw, 140px); aspect-ratio: 460/215; object-fit: cover; border-radius: var(--radius-sm); }
.title { flex: 1 1 130px; min-width: 0; overflow-wrap: anywhere; }
.title a { font-size: 14px; text-align: start; }
small { display: block; margin-top: 4px; }
dl { flex: 2 1 500px; display: grid; grid-template-columns: 1.25fr .8fr repeat(3, 1fr); gap: 10px; margin: 0; }
dt, small, .caption { color: var(--text-secondary); font-size: 12px; }
dd { margin: 5px 0 0; font-size: 14px; font-variant-numeric: tabular-nums; }
.key-price { color: var(--success); font-weight: 700; font-size: 17px; }
dl > div:first-child { padding: 8px 10px; border-radius: var(--radius); background: var(--bg-soft); }
dl > div:has(.key-price) { background: var(--success-a08); }
dl > div { align-self: center; min-width: 0; overflow-wrap: anywhere; }
@media (max-width: 920px) {
  dl { flex-basis: 100%; }
}
@media (max-width: 620px) {
  dl { grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 12px 8px; }
  dl > div:first-child { grid-column: span 2; display: flex; flex-wrap: wrap; gap: 4px 10px; align-items: baseline; }
  dl > div:first-child dd { margin: 0; }
  .market-controls > .search-box { flex-basis: 100%; }
  .pager { margin-left: 0; }
}
</style>
