<script setup lang="ts">
import { computed, reactive, ref, shallowRef, watch } from 'vue'
import type { PoolGroupGame } from '@/api/client'
import { formatMinor } from '@/api/currencies'
import { groupQuotes, type GroupQuotes } from '@/api/groupQuotes'
import { formatCnyFen } from '@/api/regions'
import { regionSelectOptions } from '@/api/selectOptions'
import RegionFlag from '@/components/RegionFlag.vue'
import GameIdentity from '@/components/business/GameIdentity.vue'
import { HlButton, HlCheckbox, HlNewBadge, HlPagination, HlSelect, HlSpinner } from '@/components/ui'
import { errorText } from '@/lib/errorText'
import { newFeatureHintKey, useNewFeatureSeen } from '@/lib/newFeatures'
import { useI18n, useLocaleFormat } from '@/locales'
import { useAccountStore } from '@/stores/account'
import { useSettingsStore } from '@/stores/settings'
import { comparisonLabel } from './groupSubtotal'

const props = defineProps<{ games: PoolGroupGame[]; filtered: PoolGroupGame[]; pageSize: number }>()
const { t } = useI18n()
const fmt = useLocaleFormat()
const account = useAccountStore()
const settings = useSettingsStore()
const { show: showShortlistNew, dismiss: dismissShortlistNew } = useNewFeatureSeen(
  'pool.shortlist',
  settings,
)
const regionOptions = computed(() => regionSelectOptions())
const region = ref('cn')
const page = ref(1)
const reload = ref(0)
const error = ref('')
const quotes = shallowRef<GroupQuotes>()
const selected = reactive(new Set<number>())
const loading = ref(false)
const total = computed(() => quotes.value?.totals[0])
const gamesById = computed(() => new Map(props.filtered.map(game => [game.appid, game])))
const rows = computed(() => quotes.value?.items.filter(item => gamesById.value.has(item.appid)) ?? [])
const visible = computed(() => rows.value.slice((page.value - 1) * props.pageSize, page.value * props.pageSize))

function toggle(appid: number) {
  if (!selected.delete(appid)) selected.add(appid)
}

watch([region, gamesById], () => { page.value = 1 })
watch([() => account.primary?.steam_id, () => props.games], () => selected.clear(), { flush: 'sync' })
watch([region, () => account.primary?.steam_id, reload, () => props.games, () => [...selected]], async ([code, primary, , games, picked], previous, cleanup) => {
  const controller = new AbortController()
  let timer: ReturnType<typeof setTimeout> | undefined
  cleanup(() => {
    controller.abort()
    clearTimeout(timer)
  })
  if (previous[0] !== code || previous[1] !== primary || previous[3] !== games) quotes.value = undefined
  loading.value = true
  error.value = ''
  try {
    const result = await groupQuotes(code, games.map(game => game.appid), picked, controller.signal)
    if (controller.signal.aborted) return
    for (const item of result.items) {
      if (item.status === 'owned') selected.delete(item.appid)
    }
    quotes.value = result
    if (result.endTs) {
      const delay = result.endTs * 1000 - Date.now()
      timer = setTimeout(() => { reload.value++ }, Math.min(Math.max(delay, 1000), 2147483647))
    }
  } catch (e) {
    if (!controller.signal.aborted) error.value = errorText(e)
  } finally {
    if (!controller.signal.aborted) loading.value = false
  }
}, { immediate: true })
</script>

<template>
  <section class="shortlist" :aria-label="t('pool.buy.open')" @click.capture="dismissShortlistNew">
    <div class="summary">
      <HlNewBadge
        v-if="showShortlistNew"
        size="sm"
        :hint="t(newFeatureHintKey('pool.shortlist'))"
      />
      <HlSelect v-model="region" :options="regionOptions" searchable class="region" />
      <HlSpinner v-if="loading && quotes" :size="16" />
      <div v-else-if="total && !error" class="subtotal" aria-live="polite">
        <span>{{ t('pool.buy.total', { selected: selected.size, count: total.count }) }}</span>
        <strong>{{ total.count ? formatMinor(total.amount, total.currency) + ' ' + total.currency : '—' }}</strong>
      </div>
      <HlButton v-if="selected.size" size="sm" variant="text" @click="selected.clear()">
        {{ t('pool.buy.clear') }}
      </HlButton>
    </div>
    <div class="hint">{{ t('pool.buy.hint') }}</div>
    <div v-if="error" role="alert">
      {{ error }} <HlButton size="sm" @click="reload++">{{ t('common.retry') }}</HlButton>
    </div>
    <HlSpinner v-else-if="!quotes" :size="24" />
    <template v-else>
      <div v-if="!quotes.primaryBound" class="hint">{{ t('pool.buy.unbound') }}</div>
      <div v-if="total && (total.family || total.excluded || total.duplicates)" class="summary hint">
        <span v-if="total.family" class="family">{{ t('pool.buy.shared', { n: total.family }) }}</span>
        <span v-if="total.excluded">{{ t('pool.buy.excluded', { n: total.excluded }) }}</span>
        <span v-if="total.duplicates">{{ t('pool.buy.duplicates', { n: total.duplicates }) }}</span>
      </div>
      <div v-if="total" :aria-busy="loading" class="comparison">
        <div class="hint">{{ t('pool.buy.compare.hint') }}</div>
        <div class="basket-totals">
          <button
            v-for="market in quotes.totals" :key="market.region" type="button"
            :data-region="market.region" :aria-pressed="market.region === region"
            class="market" :class="{ best: market.best }" @click="region = market.region"
          >
            <span class="market-head">
              <RegionFlag :code="market.region" />
              <strong v-if="market.best" class="family">{{ t('pool.buy.compare.best') }}</strong>
            </span>
            <span v-if="market.count" class="amount">
              <strong>{{ formatMinor(market.amount, market.currency) }} {{ market.currency }}</strong>
              <span v-if="market.currency !== 'CNY' && market.cnyFen !== null"> ≈ {{ formatCnyFen(market.cnyFen) }}</span>
            </span>
            <span v-else>{{ t('pool.buy.compare.none') }}</span>
            <span v-if="market.original !== null" class="hint">
              {{ t('pool.buy.compare.original', { price: formatMinor(market.original, market.currency), saved: formatMinor(market.saved, market.currency) }) }}
            </span>
            <span v-else-if="market.count" class="hint">{{ t('pool.buy.compare.noOriginal') }}</span>
            <span :class="market.savingFen && market.savingFen > 0 ? 'family' : 'hint'">
              {{ t(comparisonLabel(market), { n: market.excluded, amount: formatCnyFen(Math.abs(market.savingFen ?? 0)) }) }}
            </span>
          </button>
        </div>
      </div>
      <div v-if="!rows.length" class="hint">{{ t('pool.groups.detail.noMatch') }}</div>
      <div v-else :key="page" class="rows">
        <div v-for="item in visible" :key="item.appid" class="row">
          <HlCheckbox
            class="title"
            role="checkbox"
            :aria-checked="selected.has(item.appid)"
            :aria-disabled="item.status === 'owned'"
            :tabindex="item.status === 'owned' ? -1 : 0"
            :disabled="item.status === 'owned'"
            :model-value="selected.has(item.appid)"
            @keydown.space.prevent="item.status !== 'owned' && toggle(item.appid)"
            @update:model-value="item.status !== 'owned' && toggle(item.appid)"
          >
            <GameIdentity :game="gamesById.get(item.appid)!" />
          </HlCheckbox>
          <span v-if="item.family" class="family">{{ t(item.status === 'priced' ? 'pool.buy.familyBuy' : 'pool.buy.family') }}</span>
          <span v-if="item.status === 'priced'" class="price">
            <span v-if="item.endTs" class="hint">{{ t('pool.buy.ends', { time: fmt.dateTime(item.endTs * 1000, { dateStyle: 'medium', timeStyle: 'short' }) }) }}</span>
            <span v-if="item.duplicate" class="hint">{{ t('pool.buy.duplicate') }}</span>
            <strong v-else>{{ formatMinor(item.price, quotes.currency) }}</strong>
          </span>
          <span v-else class="hint">{{ t(`pool.buy.${item.status}`) }}</span>
        </div>
      </div>
      <HlPagination v-if="rows.length > pageSize" v-model="page" :total="rows.length" :page-size="pageSize" />
    </template>
  </section>
</template>

<style scoped>
.shortlist { display: grid; gap: 9px; min-width: 0; }
.summary, .row, .price { display: flex; align-items: center; flex-wrap: wrap; gap: 6px 12px; }
.shortlist > .summary:first-child {
  font-size: 14px; padding: 12px; border-radius: var(--radius);
  background: linear-gradient(110deg, var(--accent-a15), var(--accent-a08));
}
.subtotal { display: flex; align-items: baseline; flex-wrap: wrap; gap: 4px 10px; font-size: 13px; color: var(--text-secondary); }
.subtotal strong { color: var(--text-primary); font-size: 20px; font-variant-numeric: tabular-nums; }
.shortlist > .summary:first-child > button { margin-left: auto; }
.region { width: 180px; max-width: 100%; }
.hint, .family { font-size: 12px; color: var(--text-muted); }
.family { color: var(--accent); }
.comparison { min-width: 0; }
.comparison[aria-busy="true"] .basket-totals { opacity: 0.55; }
.basket-totals {
  display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 180px), 1fr));
  gap: 10px; margin-top: 10px; max-height: 310px; overflow-y: auto;
}
.market {
  display: grid; grid-template-rows: auto 1fr auto auto; gap: 4px; align-content: start; padding: 10px; text-align: left; cursor: pointer;
  background: var(--bg-base); color: inherit; border: 1px solid var(--border-soft); border-radius: var(--radius-sm);
  font: inherit; font-size: 13px; font-variant-numeric: tabular-nums; overflow-wrap: anywhere;
}
.market:is(:hover, :focus-visible) { border-color: var(--accent); }
.market[aria-pressed="true"] { border-color: var(--accent); background: var(--accent-a10); box-shadow: inset 0 0 0 1px var(--accent); }
.market.best .market-head strong { color: var(--success); background: var(--success-a15); padding: 2px 6px; border-radius: var(--radius-sm); }
.amount { display: grid; gap: 2px; color: var(--text-secondary); }
.amount > span { font-weight: 600; }
.market > span:last-child { grid-row: 4; align-self: end; }
.amount strong { color: var(--text-primary); font-size: 16px; }
.market.best .amount strong, .market.best > .family { color: var(--success); }
.row:is(:hover, :focus-within, :has([aria-checked="true"])) { background: var(--accent-a08); }
.price { font-weight: 600; }
.price .hint { font-weight: 400; }
@media (max-width: 540px) {
  .basket-totals { grid-template-columns: repeat(auto-fit, minmax(min(100%, 148px), 1fr)); max-height: 306px; }
  .market { padding: 8px; }
  .subtotal { order: 1; flex-basis: 100%; justify-content: space-between; }
}
.market-head { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 4px; }
.rows { max-height: 44vh; overflow-y: auto; }
.row { padding: 9px 4px; border-top: 1px solid var(--border-soft); font-size: 13px; }
.title { flex: 1 1 270px; min-width: 0; }
.title :deep(.hl-checkbox__label) { min-width: 0; }
.price { margin-left: auto; justify-content: flex-end; font-variant-numeric: tabular-nums; }
</style>
