<script setup lang="ts">
import { computed, onBeforeUnmount, onDeactivated, onMounted, ref, watch } from 'vue'
import { metadataApi, type HbOffer, type HbStore, type StoreSource } from '@/api/client'
import { HlButton, HlDrawer, HlEmpty, HlImg, HlInput, HlSkeleton, message } from '@/components/ui'
import { beginTask, endTask } from '@/components/ui/island'
import { useI18n, useLocaleFormat, type MessageKey } from '@/locales'
import OfferValue from './OfferValue.vue'
import { filterOffers } from '@/lib/bundleValue'

const { t } = useI18n()
const fmt = useLocaleFormat()
const props = defineProps<{ source: StoreSource }>()
const tab = props.source === 'hb' ? 'humble' : props.source
const offers = ref<HbOffer[]>([])
const updated = ref('')
const selected = ref('')
const opened = ref(false)
const panelTop = ref(0)
const loading = ref(true)
const refreshing = ref(false)
const busy = ref(false)
const error = ref<MessageKey>()
const incomplete = ref(0)
const refreshFailed = ref(false)
const now = ref(Date.now())
const visible = computed(() => offers.value.filter(b => !b.endsAt || Date.parse(b.endsAt) > now.value))
const query = ref('')
const results = computed(() => filterOffers(visible.value, query.value))
const offer = computed(() => visible.value.find(b => b.slug === selected.value))
const pendingSeen = new Set<string>()
let timer: number | undefined
let clock: number | undefined
let disposed = false

function money(item: HbOffer['tiers'][number]) {
  return fmt.currency(item.price, item.currency)
}

function when(value: string) {
  return fmt.dateTime(value, { dateStyle: 'medium', timeStyle: 'short' })
}

function remaining(value: string) {
  const hours = (Date.parse(value) - now.value) / 3600000
  return hours > 24 ? t('hbChoice.days', { n: Math.ceil(hours / 24) }) : t('hbChoice.hours', { n: Math.ceil(hours) })
}

function apply(data: HbStore) {
  if (disposed) return
  offers.value = data.items
  updated.value = data.updatedAt
  incomplete.value = data.failed?.length ?? 0
  refreshFailed.value = !!data.refreshFailed
  busy.value = data.busy
  window.clearTimeout(timer)
  if (data.busy) timer = window.setTimeout(() => void load(), 3000)
}

async function load(initial = false) {
  try {
    const data = await metadataApi.hbBundles(props.source)
    if (disposed) return
    apply(data)
    if (initial && !data.refreshFailed && data.automatic && !data.busy && !data.items.length && !data.updatedAt) await refresh()
  } catch {
    error.value = 'hbChoice.storeFailed'
    busy.value = false
  } finally {
    loading.value = false
  }
}

async function refresh(slug?: string) {
  if (busy.value || refreshing.value) return
  refreshing.value = true
  error.value = undefined
  const to = '/bundles?s=' + tab
  beginTask(tab + '-store', t('hbChoice.updating'), { to })
  try {
    const result = await metadataApi.hbRefreshBundles(slug, props.source)
    apply(result)
    if (result.failed?.length) message.warning(t('hbChoice.partial', { n: result.failed.length }), { to })
    else message.success(t('hbChoice.storeDone', { n: result.items.length }), { to })
  } catch {
    error.value = 'hbChoice.storeFailed'
    message.error(t('hbChoice.storeFailed'), { to })
    await load()
  } finally {
    refreshing.value = false
    endTask(tab + '-store')
  }
}

async function open(item: HbOffer) {
  selected.value = item.slug
  panelTop.value = Math.ceil(document.querySelector('.app-header')?.getBoundingClientRect().bottom ?? 0)
  opened.value = true
  if (item.seen || pendingSeen.has(item.slug)) return
  if (error.value === 'hbChoice.seenFailed') error.value = undefined
  pendingSeen.add(item.slug)
  try {
    const data = await metadataApi.hbSeen(item.slug, props.source)
    const target = offers.value.find(b => b.slug === item.slug)
    if (target) target.seen = data.items.some(b => b.slug === item.slug && b.seen)
  } catch {
    error.value = 'hbChoice.seenFailed'
  } finally {
    pendingSeen.delete(item.slug)
  }
}

watch(offer, item => { if (!item) opened.value = false })
onMounted(() => {
  void load(true)
  clock = window.setInterval(() => { now.value = Date.now() }, 60_000)
})
onDeactivated(() => { opened.value = false })
onBeforeUnmount(() => {
  disposed = true
  window.clearTimeout(timer)
  window.clearInterval(clock)
})
</script>

<template>
  <div class="sale-head bundle-toolbar">
    <strong>{{ t('hbChoice.active', { n: results.length }) }}</strong>
    <HlInput v-model="query" type="search" class="find" :placeholder="t('offers.search')" :aria-label="t('offers.search')" />
    <span v-if="updated" class="muted">{{ t('hbChoice.updated', { date: when(updated) }) }}</span>
    <HlButton size="sm" :loading="refreshing || busy" :disabled="loading" @click="refresh()">
      {{ refreshing || busy ? t('hbChoice.updating') : t('hbChoice.refresh') }}
    </HlButton>
  </div>
  <p v-if="error" role="alert">{{ t(error) }}</p>
  <p v-else-if="refreshFailed && !busy && !refreshing" role="status">{{ t('hbChoice.storeFailed') }}</p>
  <p v-else-if="incomplete" role="status">{{ t('hbChoice.partial', { n: incomplete }) }}</p>
  <HlSkeleton v-if="loading || (busy && !visible.length)" variant="card" :count="6" />
  <HlEmpty v-else-if="!visible.length && !error && !refreshFailed" icon="" :text="t('hbChoice.noOffers')" />
  <HlEmpty v-else-if="visible.length && !results.length" icon="" :text="t('offers.noResults')" />
  <div v-else-if="results.length" class="sale-grid">
    <button v-for="item in results" :key="item.slug" type="button" class="card offer" @click="open(item)">
      <div class="art">
        <HlImg :src="item.image" alt="" loading="lazy" />
        <span v-if="!item.seen" class="new">{{ t('hbChoice.new') }}</span>
      </div>
      <strong>{{ item.title }}</strong>
      <div class="sale-line">
        <b v-if="item.tiers.length">{{ t('hbChoice.from', { price: money(item.tiers[0]!) }) }}</b>
        <span v-if="item.sold != null">{{ t('hbChoice.sold', { n: fmt.group(item.sold) }) }}</span>
        <span class="muted">{{ t(item.tiers[0]?.pick ? 'offers.pickTiers' : 'hbChoice.tiers', { n: item.tiers.length }) }}</span>
      </div>
      <div v-if="item.endsAt" class="sale-line muted">
        <span :title="when(item.endsAt)">{{ t('hbChoice.until', { date: when(item.endsAt) }) }}</span>
        <span class="time-left">{{ remaining(item.endsAt) }}</span>
      </div>
    </button>
  </div>
  <HlDrawer v-model="opened" :top="panelTop" :title="offer?.title" :resizable="{ key: 'store-offer', width: 720 }">
    <div v-if="offer" class="offer-detail">
      <div class="sale-head">
        <a data-jump :href="offer.url" target="_blank" rel="noopener noreferrer">{{ t('hbChoice.openStore') }}</a>
        <span v-if="offer.sold != null">{{ t('hbChoice.sold', { n: fmt.group(offer.sold) }) }}</span>
        <HlButton size="sm" :loading="refreshing || busy" @click="refresh(offer.slug)">{{ t('hbChoice.updateOne') }}</HlButton>
      </div>
      <p v-if="offer.endsAt" class="muted">
        <template v-if="offer.startsAt">{{ when(offer.startsAt) }} – </template>{{ when(offer.endsAt) }}
      </p>
      <p v-if="error" role="alert">{{ t(error) }}</p>
      <OfferValue v-if="opened && offer.tiers.length" :key="offer.slug + offer.updatedAt" :tiers="offer.tiers" @navigate="opened = false" />
    </div>
  </HlDrawer>
</template>

<style scoped>
.sale-head, .sale-line { display: flex; align-items: center; gap: 10px; }
.sale-head, .sale-line { flex-wrap: wrap; }
.sale-head { margin-bottom: 16px; }
.sale-head strong { font-size: 16px; }
.sale-line { box-sizing: border-box; }
.find { flex: 1 1 230px; max-width: 380px; min-width: 0; }
.sale-head > :last-child, .sale-line > :last-child { margin-left: auto; }
.sale-grid { display: grid; gap: 16px; grid-template-columns: repeat(auto-fill, minmax(min(280px, 100%), 1fr)); }
.offer { min-width: 0; padding: 0 0 14px; text-align: left; cursor: pointer; color: var(--text-primary); display: flex; flex-direction: column; overflow: hidden; }
.offer:is(:hover, :focus-visible) { border-color: var(--accent); box-shadow: var(--shadow-sm); }
.offer:is(:hover, :focus-visible) strong { color: var(--accent); }
.art { width: 100%; aspect-ratio: 16 / 8; position: relative; background: var(--bg-soft); }
.art :deep(img) { position: absolute; width: 100%; height: 100%; object-fit: cover; }
.new { position: absolute; top: 10px; left: 10px; padding: 4px 8px; font-size: 12px; background: var(--accent); color: var(--on-accent); border-radius: var(--radius-sm); }
.offer strong { display: block; padding: 14px; font-size: 15px; line-height: 1.45; flex: 1; }
.sale-line { font-size: 13px; padding: 0 14px; width: 100%; }
.sale-line + .sale-line { margin-top: 12px; padding-top: 10px; border-top: 1px solid var(--border-soft); }
.sale-line b { color: var(--success); font-size: 16px; font-variant-numeric: tabular-nums; }
.muted { color: var(--text-secondary); font-size: 12px; }
.time-left { color: var(--accent); font-weight: 600; }
[role=alert], [role=status] {
  margin: 0 0 14px; padding: 12px 14px; border-radius: var(--radius); border-inline-start: 3px solid var(--warning);
  color: var(--text-primary); background: var(--bg-card); line-height: 1.6;
}
</style>
