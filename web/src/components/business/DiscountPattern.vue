<script setup lang="ts">
import { computed } from 'vue'
import type { HistoryPayload } from '@/api/client'
import HlNewBadge from '@/components/ui/HlNewBadge.vue'
import { useNow } from '@/composables/useNow'
import { newFeatureHintKey, useNewFeatureSeen } from '@/lib/newFeatures'
import { useI18n } from '@/locales'
import { useSettingsStore } from '@/stores/settings'

const props = defineProps<{ pattern: HistoryPayload['discountPattern']; compact?: boolean }>()
const { t } = useI18n()
const settings = useSettingsStore()
const { show: showPatternNew, dismiss: dismissPatternNew } = useNewFeatureSeen(
  'gameDetail.discountPattern',
  settings,
  () => !props.compact,
)
const now = useNow(30_000)
const adviceKeys = {
  buyLow: 'trendDrawer.pattern.buyLow',
  buyNear: 'trendDrawer.pattern.buyNear',
  waitFrequent: 'trendDrawer.pattern.waitFrequent',
  waitLow: 'trendDrawer.pattern.waitLow',
  waitSale: 'trendDrawer.pattern.waitSale',
  limited: 'trendDrawer.pattern.limited',
  refresh: 'trendDrawer.pattern.refresh',
  historical: 'trendDrawer.pattern.historical',
} as const
const advice = computed(() => {
  const p = props.pattern
  if (!p?.advice) return ''
  if (p.endsAt && p.endsAt > 0 && p.endsAt * 1000 <= now.value) return t(adviceKeys.refresh)
  return t(adviceKeys[p.advice], { low: p.lowest, gap: p.aboveLow ?? '', days: p.medianDays ?? 0 })
})
const previous = computed(() => props.pattern?.dates.at(props.pattern.onSale ? -2 : -1))
const deadline = computed(() => {
  const end = (props.pattern?.endsAt ?? 0) * 1000
  return end > now.value ? new Date(end).toLocaleDateString('sv-SE') : ''
})
</script>

<template>
  <div v-if="compact && pattern" class="pattern-summary">
    <span v-if="advice" class="pattern-advice">{{ advice }}</span>
    <strong>{{ t('trendDrawer.pattern.cn', { price: pattern.price, n: pattern.dates.length }) }}</strong>
    <span v-if="previous">{{ t('trendDrawer.pattern.lastRound', { date: previous }) }}</span>
    <span v-if="deadline">{{ t('gameDetail.discount.endsAt', { date: deadline }) }}</span>
  </div>
  <details v-else-if="pattern" class="discount-pattern">
    <summary @click="dismissPatternNew">
      <span v-if="advice" class="pattern-advice">{{ advice }}</span>
      <HlNewBadge
        v-if="showPatternNew"
        size="sm"
        :hint="t(newFeatureHintKey('gameDetail.discountPattern'))"
      />
      <strong>{{ t(pattern.onSale ? 'trendDrawer.pattern.latest' : 'trendDrawer.pattern.previous', { price: pattern.price, date: pattern.asOf }) }}</strong>
      <span>{{ t('trendDrawer.pattern.count', { n: pattern.dates.length }) }}</span>
      <span v-if="pattern.medianDays">{{ t('trendDrawer.pattern.interval', { n: pattern.medianDays }) }}</span>
      <span v-else>{{ t('trendDrawer.pattern.short') }}</span>
    </summary>
    <div>{{ t('trendDrawer.pattern.lowest', { price: pattern.lowest }) }}</div>
    <div class="pattern-dates">
      {{ t('trendDrawer.pattern.dates') }}
      <time v-for="date in pattern.dates" :key="date" :datetime="date">{{ date }}</time>
    </div>
    {{ t('trendDrawer.pattern.limit', { date: pattern.asOf, currency: pattern.currency }) }}
  </details>
  <div v-else-if="!compact" class="pattern-empty">{{ t('trendDrawer.pattern.empty') }}</div>
</template>

<style scoped>
.pattern-summary { display: flex; gap: 2px 10px; flex-wrap: wrap; font-size: 12px; color: var(--text-secondary); }
.pattern-summary strong { color: var(--accent); }
.discount-pattern, .pattern-empty {
  margin-block: 12px;
  color: var(--text-muted);
  font-size: 12px;
  line-height: 1.8;
  font-variant-numeric: tabular-nums;
}
.discount-pattern {
  padding: 12px 16px;
  border-radius: var(--radius);
  border-inline-start: 3px solid var(--accent);
  background: linear-gradient(105deg, var(--accent-a15), var(--accent-a08));
}
summary { cursor: pointer; color: var(--text-secondary); list-style: none; position: relative; padding-right: 22px; }
summary::after {
  content: ''; position: absolute; top: 6px; right: 2px; width: 8px; height: 8px;
  border: solid currentColor; border-width: 0 2px 2px 0; transform: rotate(45deg);
}
details[open] summary { padding-bottom: 8px; border-bottom: 1px solid var(--border-soft); margin-bottom: 8px; }
details[open] summary::after { top: 10px; transform: rotate(225deg); }
summary .pattern-advice { font-size: 15px; }
summary strong { color: var(--accent); font-size: 14px; }
summary .pattern-advice, .pattern-summary .pattern-advice { display: block; flex-basis: 100%; margin: 0; font-weight: 600; color: var(--text-primary); }
summary span { display: inline-block; margin-inline-start: 12px; }
.pattern-dates { display: flex; align-items: center; gap: 4px 10px; flex-wrap: wrap; margin-block: 8px; }
time { color: var(--text-primary); background: var(--bg-card); padding: 1px 7px; border-radius: var(--radius-sm); }
@media (max-width: 600px) {
  summary span { display: block; margin-inline-start: 0; }
}
</style>
