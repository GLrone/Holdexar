<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { crawlApi, ownershipApi, ratesApi, type HbStoreGame, type OwnershipInfo } from '@/api/client'
import { marketApi, type MarketQuote } from '@/api/market'
import { HlButton, HlCheckbox, HlChip, HlImg, HlSelect, message } from '@/components/ui'
import { useI18n, useLocaleFormat } from '@/locales'
import { useCrawlStatusStore } from '@/stores/crawlStatus'
import { bestTier, contents, costFen, keyFen, suggestPicks, tierPrice, valueOfGames, type OfferTier } from '@/lib/bundleValue'
import { chunkIds } from '@/lib/catalogBatches'
import { errorText } from '@/lib/errorText'

const props = defineProps<{ tiers: OfferTier[] }>()
const emit = defineEmits<{ navigate: [] }>()
const { t } = useI18n()
const fmt = useLocaleFormat()
const crawl = useCrawlStatusStore()
const quotes = ref<Record<number, MarketQuote>>({})
const rates = ref<Record<string, number>>({})
const owners = ref<Record<number, OwnershipInfo>>({})
const excludeFamily = ref(true)
const primaryBound = ref(false)
const currency = ref(props.tiers[0]!.currency)
const tierIndex = ref(props.tiers[0]!.pick ? 0 : props.tiers.length - 1)
const chosen = ref<number[] | null>(null)
const loading = ref(true)
const failed = ref(false)
const fetching = ref(false)
const submitting = ref(false)
const quoteError = ref<'market.quotesFailed' | 'offers.quoteError'>()
const currencies = computed(() => [...new Set([props.tiers[0]!.currency, ...Object.keys(props.tiers[0]!.prices ?? {})])]
  .filter(code => props.tiers.every(step => step.currency === code || step.prices?.[code] != null))
  .map(code => ({ value: code, label: code })))
const facts = computed(() => ({ ownership: owners.value, quotes: quotes.value, excludeFamily: excludeFamily.value }))
const tier = computed(() => props.tiers[tierIndex.value]!)
const recommendation = computed(() => chosen.value || props.tiers.length < 2 ? -1 : bestTier(props.tiers, facts.value, currency.value, rates.value))
const picked = computed(() => chosen.value ?? suggestPicks(tier.value, facts.value))
const full = computed(() => !tier.value.pick || picked.value.length === tier.value.pick)
const selected = computed(() => tier.value.pick ? picked.value.map(i => tier.value.games[i]!) : tier.value.games)
const value = computed(() => valueOfGames(selected.value, facts.value))
const cost = computed(() => costFen(tier.value, currency.value, rates.value))
const difference = computed(() => full.value && value.value.complete && value.value.ids.length && cost.value != null
  ? value.value.total - cost.value : null)
const ids = computed(() => [...new Set(props.tiers.flatMap(step => step.games.flatMap(contents))
  .flatMap(g => g.appid && !g.collection && !g.freeStarter && !g.editionUnknown ? [g.appid] : []))])
const missing = computed(() => value.value.ids.filter(id => quotes.value[id]?.steamFen == null))
function cny(fen?: number | null) {
  return fen == null ? '—' : fmt.currency(fen / 100, 'CNY')
}
function price(step: OfferTier) {
  const offer = tierPrice(step, currency.value)
  if (!Number.isFinite(offer.price) || offer.price < 0) return '—'
  return fmt.currency(offer.price, offer.currency)
}
function toggle(i: number) {
  chosen.value = picked.value.includes(i) ? picked.value.filter(n => n !== i) : [...picked.value, i]
}
function badge(id: number) {
  const kind = owners.value[id]?.type
  return t(kind === 'owned' ? 'gameCard.status.owned' : kind === 'family' ? 'gameCard.status.family' : 'gameCard.status.wishlist')
}
function quote(g: HbStoreGame) {
  return g.appid ? quotes.value[g.appid] : undefined
}

let revision = 0
let disposed = false
async function load(manual = false) {
  const current = ++revision
  const close = manual ? message.loading(t('offers.loading')) : undefined
  if (manual) loading.value = true
  const batch = ids.value
  const requests = chunkIds(batch, 200).map(part => ownershipApi.batch(part, 'primary'))
  try {
    const [local, accounts, fx] = await Promise.all([
      marketApi.quotes(batch, false, true), Promise.all(requests),
      currencies.value.some(c => c.value !== 'CNY') ? ratesApi.list().catch(() => null) : null,
    ])
    if (revision !== current) return
    primaryBound.value = accounts.some(a => a.primaryBound)
    owners.value = Object.assign({}, ...accounts.map(a => a.ownerships))
    rates.value = Object.fromEntries((fx?.rates ?? []).map(row => [row.currency, row.rateToCny]))
    quotes.value = Object.fromEntries(local.map(q => [q.appid, q]))
    failed.value = false
    if (manual) message.success(t('offers.loaded'))
  } catch {
    if (revision === current) {
      failed.value = true
      if (manual) message.error(t('offers.failed'))
    }
  } finally {
    close?.()
    if (revision === current) loading.value = false
  }
}

async function updateQuotes() {
  if (fetching.value) return
  fetching.value = true
  quoteError.value = undefined
  const batch = value.value.ids
  const active = tierIndex.value
  if (tier.value.pick) chosen.value = [...picked.value]
  const close = message.loading(t('market.updating'))
  function fail() {
    if (disposed) return
    if (active === tierIndex.value) quoteError.value = 'market.quotesFailed'
    message.error(t('market.quotesFailed'))
  }
  try {
    const latest = await marketApi.quotes(batch, true)
    if (disposed) return
    for (const row of latest) quotes.value[row.appid] = row
    const received = new Set(latest.filter(q => !q.stale && (q.status === 'listed' || q.status === 'empty' || q.status === 'unknown')).map(q => q.appid))
    const count = batch.filter(id => received.has(id)).length
    if (!count) return fail()
    if (active === tierIndex.value && count < batch.length) quoteError.value = 'offers.quoteError'
    message[count < batch.length ? 'warning' : 'success'](t('market.quotesLoaded', { count, total: batch.length }))
  } catch {
    if (disposed) return
    for (const id of batch) {
      const row = quotes.value[id]
      if (row) row.stale = true
    }
    fail()
  } finally {
    if (!disposed) fetching.value = false
    close()
  }
}
async function fillPrices() {
  if (crawl.running || submitting.value || !missing.value.length) return
  submitting.value = true
  if (tier.value.pick) chosen.value = [...picked.value]
  try {
    const job = await crawlApi.run('appids', missing.value, 'manual', undefined, ['CN'])
    if (job.id) message.info(t('gamelib.owned.priceStarted', { n: job.count }), { to: '/crawl' })
    else message.info(t('gamelib.owned.noMissingPrice'))
  } catch (e) {
    message.error(errorText(e), { to: '/crawl' })
  } finally {
    submitting.value = false
  }
}
watch(tierIndex, () => { chosen.value = null; quoteError.value = undefined }, { flush: 'sync' })
watch(() => crawl.dataEpoch, () => void load(), { immediate: true })
onBeforeUnmount(() => { disposed = true; revision++ })
</script>

<template>
  <div class="valuation">
    <div class="line tier-row">
      <HlSelect v-if="currencies.length > 1" v-model="currency" :options="currencies" class="currencies" />
      <HlChip v-for="(step, i) in tiers" :key="i" :on="tierIndex === i" :aria-pressed="tierIndex === i" @click="tierIndex = i">
        {{ price(step) }} · {{ step.pick ? t('offers.pick', { n: step.pick }) : t('hbChoice.items', { n: step.games.length }) }}
        <span v-if="!loading && !failed && tiers.length > 1 && recommendation === i"> · {{ t('offers.best') }}</span>
      </HlChip>
    </div>
    <div v-if="loading" role="status">{{ t('offers.loading') }}</div>
    <div v-else-if="failed" role="alert">
      {{ t('offers.failed') }}
      <HlButton size="sm" @click="load(true)">{{ t('common.retry') }}</HlButton>
    </div>
    <section v-else class="estimate">
      <div class="line spread">
        <strong>{{ t('offers.cost') }} {{ cny(cost) }}</strong>
        <HlCheckbox v-if="primaryBound" v-model="excludeFamily" :label="t('offers.family')" />
      </div>
      <p v-if="cost == null" class="hint">{{ t('offers.noRate') }} <HlButton size="sm" @click="load(true)">{{ t('common.retry') }}</HlButton></p>
      <div class="line">
        <span v-if="primaryBound">{{ t('offers.newCount', { n: value.ids.length, owned: value.excluded, same: value.duplicates }) }}</span>
        <span v-else>{{ t('offers.unbound', { n: value.ids.length }) }}</span>
        <span v-if="value.wished">{{ t('offers.wanted', { n: value.wished }) }}</span>
      </div>
      <div v-if="!full" class="hint">{{ t('offers.left', { n: (tier.pick ?? 0) - picked.length }) }}</div>
      <template v-else>
        <b v-if="!value.ids.length && !value.unknown">{{ t('offers.noNew') }}</b>
        <div v-else class="line">
          <span>{{ t('offers.separate', { n: value.priced, amount: value.priced ? cny(value.total) : '—' }) }}</span>
          <strong v-if="difference !== null" :class="difference > 0 ? 'saving' : 'hint'">
            {{ difference === 0 ? t('offers.equal') : t(difference > 0 ? 'offers.save' : 'offers.more', { amount: cny(Math.abs(difference)) }) }}
          </strong>
          <span v-if="cost != null && value.ids.length && !value.unknown">{{ t('offers.average', { amount: cny(cost / value.ids.length) }) }}</span>
        </div>
        <div v-if="!value.complete" class="hint">{{ t('offers.incomplete', { n: value.unknown + value.ids.length - value.priced }) }}</div>
      </template>
      <div class="line">
        <HlButton v-if="missing.length" size="sm" :disabled="crawl.running" :loading="submitting" @click="fillPrices">{{ t('offers.fill', { n: missing.length }) }}</HlButton>
        <HlButton v-if="value.ids.length" size="sm" :loading="fetching" @click="updateQuotes">{{ t('offers.update') }}</HlButton>
      </div>
      <span v-if="quoteError" class="hint" role="alert">{{ t(quoteError) }}</span>
      <small>{{ t('offers.basis') }}</small>
    </section>
    <div class="line spread">
      <strong>{{ tier.pick ? t('offers.picked', { n: picked.length, limit: tier.pick }) : t('hbChoice.included', { n: tier.games.length }) }}</strong>
      <template v-if="tier.pick">
        <span v-if="chosen === null" role="status">{{ t('offers.suggested') }}</span>
        <HlButton v-else size="sm" @click="chosen = null">{{ t('offers.suggest') }}</HlButton>
        <HlButton size="sm" :disabled="!picked.length" @click="chosen = []">{{ t('offers.clear') }}</HlButton>
      </template>
    </div>
    <small v-if="tier.pick">{{ t('offers.why') }}</small>
    <div v-for="(entry, i) in tier.games" :key="i" class="entry">
      <div class="line">
        <HlCheckbox v-if="tier.pick" :model-value="picked.includes(i)" :disabled="full && !picked.includes(i)"
          :label="t(picked.includes(i) ? 'offers.selected' : 'offers.choose')" @update:model-value="toggle(i)" />
        <div class="parts">
          <div v-if="entry.collection || entry.members?.length" class="line collection">
            <a data-jump v-if="entry.productUrl" :href="entry.productUrl" target="_blank" rel="noopener noreferrer">{{ entry.title }}</a>
            <strong v-else>{{ entry.title }}</strong>
            <small v-if="entry.savedMembers">{{ t('offers.savedMembers') }}</small>
            <span>{{ entry.members?.length ? t('offers.collection', { n: entry.members.length }) : t('offers.unresolved') }}</span>
          </div>
          <div v-for="(g,j) in entry.collection ? entry.members : contents(entry)" :key="j" class="member">
            <HlImg v-if="g.image" :src="g.image" alt="" loading="lazy" />
            <div class="parts">
              <div class="line">
                <RouterLink data-jump v-if="g.appid && g.catalogued" :to="'/game/' + g.appid" @click="emit('navigate')">{{ g.title }}</RouterLink>
                <a data-jump v-else-if="g.appid" :href="'https://store.steampowered.com/app/' + g.appid" target="_blank" rel="noopener noreferrer">{{ g.title }}</a>
                <span v-else>{{ g.title }}</span>
                <small v-if="g.steamTitle">{{ t('offers.steamName', { name: g.steamTitle }) }}</small>
                <span v-if="g.appid && owners[g.appid]?.type" class="saving">{{ badge(g.appid) }}</span>
                <small v-else-if="!g.appid">{{ t(g.platform === 'steam' ? 'hbChoice.unlinked' : 'hbChoice.extra') }}</small>
              </div>
              <small v-if="g.freeStarter">{{ t('offers.starter') }}</small>
              <small v-else-if="g.editionUnknown">{{ t('offers.edition') }}</small>
              <div v-else-if="g.appid" class="line prices">
                <span>{{ t('offers.now') }} {{ cny(quote(g)?.steamFen) }}</span>
                <span>{{ t('offers.low') }} {{ cny(quote(g)?.lowFen) }}</span>
                <a data-jump v-if="keyFen(quote(g)) != null && quote(g)?.url" :href="quote(g)?.url" target="_blank" rel="noopener noreferrer">
                  {{ t('offers.key') }} {{ cny(keyFen(quote(g))) }}
                  {{ quote(g)?.stock == null ? t('offers.unverified') : t('offers.stock', { n: quote(g)?.stock ?? 0 }) }}
                </a>
                <span v-else>{{ t('offers.key') }} —</span>
              </div>
            </div>
          </div>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.valuation, .parts { min-width: 0; overflow-wrap: anywhere; }
.valuation { display: grid; gap: 12px; font-size: 14px; }
.line, .member { display: flex; flex-wrap: wrap; align-items: center; gap: 8px 12px; }
.spread { justify-content: space-between; }
.currencies :deep(.hl-select-wrap) { min-width: 94px; }
.estimate { display: grid; gap: 8px; background: var(--accent-a08); border: 1px solid var(--accent-a20); border-radius: var(--radius-lg); padding: 16px; font-variant-numeric: tabular-nums; }
.estimate strong { font-size: 17px; }
.estimate .spread { border-bottom: 1px solid var(--border-soft); padding-bottom: 10px; }
.estimate .saving { font-weight: 700; }
.entry { border-top: 1px solid var(--border-soft); padding-top: 12px; }
.parts { flex: 1; }
.member { flex-wrap: nowrap; }
.member + .member, .collection { margin: 8px 0; }
.member :deep(img) { width: 88px; height: 42px; object-fit: cover; border-radius: var(--radius-sm); }
.prices, small { font-size: 12px; color: var(--text-secondary); line-height: 1.6; }
.saving { color: var(--success); }
.hint { color: var(--warning); }
</style>
