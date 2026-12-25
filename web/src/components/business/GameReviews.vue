<script setup lang="ts">
import { computed, toRef, watch } from 'vue'
import { getGameReviews } from '@/api/gameReviews'
import { useGameReviews } from '@/composables/useGameReviews'
import { useI18n, useLocaleFormat } from '@/locales'
import HlButton from '@/components/ui/HlButton.vue'
import HlChip from '@/components/ui/HlChip.vue'
import HlIcon from '@/components/ui/HlIcon.vue'
import HlInput from '@/components/ui/HlInput.vue'
import HlNewBadge from '@/components/ui/HlNewBadge.vue'
import HlSwitch from '@/components/ui/HlSwitch.vue'
import { message } from '@/components/ui/message'
import { newFeatureHintKey, useNewFeatureSeen } from '@/lib/newFeatures'
import { useSettingsStore } from '@/stores/settings'

const props = defineProps<{ appid: number }>()
const { t } = useI18n()
const fmt = useLocaleFormat()
const settings = useSettingsStore()
const { show: showReviewsNew, dismiss: dismissReviewsNew } = useNewFeatureSeen(
  'gameDetail.reviews',
  settings,
)
const {
  open, filters, keyword, hideShort, hideDuplicates, topic, sample, matches, searching,
  page, visible, pageNo, totalPages, failed, loading, toggle, load, next, previous,
} = useGameReviews(toRef(props, 'appid'), getGameReviews)

watch(loading, (busy, _, onCleanup) => {
  if (busy) onCleanup(message.loading(t('gameDetail.reviews.loading')))
  else if (!open.value) return
  else if (failed.value) message.error(t('gameDetail.reviews.failed'))
  else if (page.value) message.success(t('gameDetail.reviews.loaded', { n: page.value.items.length }))
}, { flush: 'sync' })

const languages = computed(() => ({
  schinese: t('gameDetail.reviews.simplified'),
  tchinese: t('gameDetail.reviews.traditional'),
  english: t('gameDetail.reviews.english'),
  all: t('common.all'),
}))
const sentiments = computed(() => ({
  negative: t('gameDetail.reviews.negative'),
  positive: t('gameDetail.reviews.positive'),
  all: t('common.all'),
}))
const topicNames = computed(() => ({
  stability: t('gameDetail.reviews.stability'),
  performance: t('gameDetail.reviews.performance'),
  network: t('gameDetail.reviews.network'),
  bugs: t('gameDetail.reviews.bugs'),
  controls: t('gameDetail.reviews.controls'),
  language: t('gameDetail.reviews.localization'),
  value: t('gameDetail.reviews.value'),
}))
const title = computed(() => {
  if (filters.sentiment === 'all') return t('gameDetail.info.reviews')
  return filters.sentiment === 'positive' ? t('gameDetail.reviews.positiveTitle') : t('gameDetail.reviews.title')
})

function onReviewsToggle() {
  dismissReviewsNew()
  toggle()
}
</script>

<template>
  <section class="game-reviews">
    <HlButton class="review-toggle" variant="ghost" block :aria-expanded="open" @click="onReviewsToggle">
      <strong>{{ title }}</strong>
      <HlNewBadge
        v-if="showReviewsNew"
        size="sm"
        :hint="t(newFeatureHintKey('gameDetail.reviews'))"
      />
      <span>{{ t('gameDetail.reviews.recent') }}</span>
      <HlIcon name="chevron-down" aria-hidden="true" />
    </HlButton>
    <div v-if="open" class="review-body">
      <div class="review-row" role="group" :aria-label="t('gameDetail.reviews.language')">
        <span>{{ t('gameDetail.reviews.language') }}</span>
        <HlChip
          v-for="(label, key) in languages" :key="key"
          :on="filters.language === key" :aria-pressed="filters.language === key"
          @click="filters.language = key"
        >{{ label }}</HlChip>
      </div>
      <div class="review-row" role="group" :aria-label="t('gameDetail.reviews.sentiment')">
        <span>{{ t('gameDetail.reviews.sentiment') }}</span>
        <HlChip
          v-for="(label, key) in sentiments" :key="key"
          :on="filters.sentiment === key" :aria-pressed="filters.sentiment === key"
          @click="filters.sentiment = key"
        >{{ label }}</HlChip>
      </div>
      <div class="review-row" role="group" :aria-label="t('gameDetail.reviews.playtime')">
        <span>{{ t('gameDetail.reviews.playtime') }}</span>
        <HlChip
          v-for="n in [0, 2, 10, 50]" :key="n"
          :on="filters.minHours === n" :aria-pressed="filters.minHours === n"
          @click="filters.minHours = n"
        >{{ n ? t('gameDetail.reviews.minHours', { n }) : t('common.all') }}</HlChip>
      </div>
      <div class="review-row">
        <HlInput
          v-model="keyword" type="search" prefix-icon="search"
          :placeholder="t('gameDetail.reviews.search')" :aria-label="t('gameDetail.reviews.search')"
        />
        <HlSwitch v-model="hideShort" accent :label="t('gameDetail.reviews.hideShort')" />
        <HlSwitch v-model="hideDuplicates" accent :label="t('gameDetail.reviews.hideDuplicates')" />
      </div>
      <div v-if="sample.issues.length" class="review-row review-issues" role="group" :aria-label="t('gameDetail.reviews.issues')">
        <strong>{{ t('gameDetail.reviews.issues') }}</strong>
        <HlChip
          v-for="[key, count] in sample.issues" :key="key"
          :on="topic === key" :aria-pressed="topic === key"
          @click="topic = topic === key ? undefined : key"
        >{{ topicNames[key] }} · {{ count }}</HlChip>
        <span class="review-scope">{{ t('gameDetail.reviews.scope') }}</span>
      </div>
      <div class="review-row review-status" aria-live="polite">
        <span v-if="page">{{ t('gameDetail.reviews.sample', { shown: matches.length, total: page.items.length }) }}</span>
        <span v-if="loading">{{ t('common.loading') }}</span>
        <template v-else-if="failed">
          <span>{{ t('gameDetail.reviews.failed') }}</span>
          <HlButton size="sm" @click="load">{{ t('common.retry') }}</HlButton>
        </template>
        <HlButton v-else-if="searching && page?.nextCursor" class="review-more" size="sm" @click="load">
          {{ t('gameDetail.reviews.more') }}
        </HlButton>
        <span v-else-if="page && !page.nextCursor && page.items.length">{{ t('gameDetail.reviews.end') }}</span>
      </div>
      <div v-if="page && visible.length" :key="pageNo" class="review-list">
        <details v-for="item in visible" :key="item.id" class="review">
          <summary>
            <span class="review-meta">
              <strong :class="item.positive ? 'positive' : 'negative'">
                {{ item.positive ? sentiments.positive : sentiments.negative }}
              </strong>
              <span>{{ t('gameDetail.reviews.played', { n: fmt.round2(item.minutes / 60) }) }}</span>
              <span>{{ new Date(item.createdAt * 1000).toISOString().slice(0, 10) }}</span>
              <span class="show-text">{{ t('gameDetail.reviews.read') }}</span>
              <span class="hide-text">{{ t('gameDetail.reviews.fold') }}</span>
            </span>
            <span class="review-preview">{{ item.text }}</span>
          </summary>
          <p dir="auto">{{ item.text }}</p>
        </details>
      </div>
      <span v-else-if="page && !loading && !failed">{{ page.items.length ? t('gameDetail.reviews.noMatch') : t('gameDetail.reviews.empty') }}</span>
      <div v-if="totalPages > 1 || (!searching && page?.nextCursor)" class="review-row review-pages">
        <span v-if="totalPages">{{ t('gameDetail.reviews.page', { n: pageNo, pages: totalPages }) }}</span>
        <HlButton size="sm" :disabled="pageNo < 2" @click="previous">{{ t('gameDetail.reviews.prev') }}</HlButton>
        <HlButton size="sm" :disabled="loading || (pageNo >= totalPages && (searching || !page?.nextCursor || failed))" @click="next">{{ t('gameDetail.reviews.next') }}</HlButton>
      </div>
    </div>
  </section>
</template>

<style scoped>
.game-reviews {
  min-width: 0;
  background: var(--bg-card);
  border: 1px solid var(--border-soft);
  border-radius: var(--radius-lg);
  box-shadow: var(--shadow-sm);
  color: var(--text-secondary);
  font-size: 13px;
}
.review-toggle {
  justify-content: flex-start;
  gap: 10px;
  padding: 12px 16px;
  height: auto;
  color: var(--text-secondary);
  white-space: normal;
  text-align: left;
}
.review-toggle strong { color: var(--text-primary); font-size: 15px; }
.review-toggle span { font-size: 12px; font-weight: 400; }
.review-toggle :deep(svg) { margin-left: auto; flex-shrink: 0; }
.review-toggle[aria-expanded="true"] :deep(svg) { transform: rotate(180deg); }
.review-body { display: grid; grid-template-columns: minmax(0, 1fr); gap: 12px; padding: 4px 16px 16px; }
.review-row, .review-meta { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }
.review-row[role="group"]:not(.review-issues) > span:first-child { min-width: 6em; font-size: 12px; color: var(--text-secondary); }
.review-row:has(.hl-input-wrap) { border-top: 1px solid var(--border-soft); padding-top: 12px; gap: 12px; }
.review-row .hl-input-wrap { flex: 1 1 220px; min-width: 0; }
.review-row :deep(input) { min-width: 0; }
.review-issues { padding: 14px; border-radius: var(--radius); background: var(--accent-a08); border: 1px solid var(--accent-a20); }
.review-issues strong { font-size: 14px; color: var(--text-primary); }
.review-status { color: var(--text-secondary); font-size: 12px; }
.review-status > button { margin-left: auto; }
.review-scope { flex-basis: 100%; color: var(--text-muted); font-size: 12px; }
.review-list { max-height: min(55vh, 480px); overflow-y: auto; }
.review { padding: 14px 8px; border-top: 1px solid var(--border-soft); }
.review:is(:hover, :focus-within, [open]) { background: var(--accent-a08); }
.review-meta strong { padding: 2px 6px; border: 1px solid currentColor; border-radius: var(--radius-sm); }
@media (max-width: 580px) {
  .review-row[role="group"] > :first-child { flex-basis: 100%; }
  .review-row .hl-input-wrap { flex-basis: 100%; }
}
.review summary { cursor: pointer; list-style: none; }
.review-meta { margin-bottom: 6px; font-size: 12px; }
.positive { color: var(--success); }
.negative { color: var(--danger); }
.show-text, .hide-text { color: var(--accent); margin-left: auto; }
.review-preview, .review p { line-height: 1.65; color: var(--text-primary); overflow-wrap: anywhere; }
.review-preview { display: -webkit-box; overflow: hidden; -webkit-line-clamp: 2; -webkit-box-orient: vertical; }
.review p { margin: 0; white-space: pre-wrap; }
.review[open] .review-preview, .review[open] .show-text, .review:not([open]) .hide-text { display: none; }
.review-pages { justify-content: flex-end; }
.review-pages span { margin-right: auto; }
</style>
