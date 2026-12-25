<script setup lang="ts">
import { computed } from 'vue'
import { useRouter } from 'vue-router'
import type { GameListItem } from '@/api/client'
import { formatCnyFen } from '@/api/regions'
import { useFollowsStore } from '@/stores/follows'
import { useI18n } from '@/locales'
import { HlIcon, HlImg, message } from '@/components/ui'
import { errorText } from '@/lib/errorText'

const props = withDefaults(
  defineProps<{
    game: GameListItem
    showHistoryBadge?: boolean
    compact?: boolean
  }>(),
  { showHistoryBadge: false, compact: false },
)

const router = useRouter()
const follows = useFollowsStore()
const { t } = useI18n()

const isFollowed = computed(() => follows.has(props.game.appid))

const cnPriceText = computed(() => {
  const fen = props.game.basePriceFen
  if (fen === null || fen === undefined) return '—'
  if (fen === 0) return t('mobile.card.free')
  return formatCnyFen(fen)
})

const lowestPriceText = computed(() => {
  const low = props.game.lowestPriceFen
  const cn = props.game.basePriceFen
  if (low === null || low === undefined || low <= 0) return ''
  if (cn !== null && cn !== undefined && low >= cn) return ''
  return formatCnyFen(low)
})

const hlBadge = computed(() => {
  if (props.game.hlFlag === 1) {
    const state = props.game.historyLowState
    if (state === undefined || state === null || state === 'unknown') return null
    return { text: t('mobile.card.hlNew'), cls: 'm-badge--success' }
  }
  if (props.game.hlFlag === 2) return { text: t('mobile.card.hlFlat'), cls: 'm-badge--accent' }
  if (props.game.ppFlag === 1) return { text: t('mobile.card.pp'), cls: 'm-badge--purple' }
  return null
})

function openDetail() {
  void router.push(`/game/${props.game.appid}`)
}

async function toggleFollow(e: Event) {
  e.stopPropagation()
  try {
    await follows.toggle(props.game.appid)
  } catch (err) {
    message.error(errorText(err))
  }
}
</script>

<template>
  <article class="mg-card" :class="{ 'mg-card--compact': compact }" @click="openDetail">
    <HlImg class="mg-card__cover" :src="game.headerImage" :alt="game.name" loading="lazy" />
    <div class="mg-card__body">
      <div class="mg-card__top">
        <div class="mg-card__title-wrap">
          <h3 class="mg-card__title">{{ game.name }}</h3>
          <div class="mg-card__sub">
            <span v-if="game.positiveRate !== null">{{ Math.round(game.positiveRate) }}%</span>
            <span v-if="game.releaseDate">{{ game.releaseDate.slice(0, 4) }}</span>
            <span v-if="game.isEpic">Epic</span>
            <span v-if="game.isHb">HB</span>
            <span v-if="game.xgpTier">XGP</span>
          </div>
        </div>
        <button
          type="button"
          class="m-icon-btn mg-card__star"
          :class="{ 'is-on': isFollowed }"
          :aria-label="isFollowed ? t('mobile.card.followed') : t('mobile.card.follow')"
          @click="toggleFollow"
        >
          <HlIcon name="star" :size="18" />
        </button>
      </div>

      <div class="mg-card__badges">
        <span v-if="game.discount > 0" class="m-badge m-badge--success">-{{ game.discount }}%</span>
        <span v-if="hlBadge" class="m-badge" :class="hlBadge.cls">{{ hlBadge.text }}</span>
        <span v-if="showHistoryBadge && game.hasHistory === true" class="m-badge m-badge--muted">{{ t('mobile.watch.historyOk') }}</span>
        <span v-else-if="showHistoryBadge && game.hasHistory === false" class="m-badge m-badge--warning">{{ t('mobile.watch.historyNeed') }}</span>
      </div>

      <div class="mg-card__foot">
        <div class="mg-card__prices">
          <span class="mg-card__price">{{ cnPriceText }}</span>
          <span v-if="lowestPriceText" class="mg-card__lowest">
            {{ t('mobile.card.lowestRef', { price: lowestPriceText }) }}
          </span>
        </div>
        <router-link data-jump class="mg-card__regions" :to="`/game/${game.appid}`" @click.stop>
          {{ t('mobile.card.multiRegion') }}
        </router-link>
      </div>
    </div>
  </article>
</template>

<style scoped>
.mg-card {
  display: flex;
  gap: 10px;
  padding: 10px;
  background: var(--bg-card);
  border: 1px solid var(--border-soft);
  border-radius: var(--radius-lg);
  cursor: pointer;
}

.mg-card__cover {
  width: 112px;
  height: 64px;
  border-radius: var(--radius);
  object-fit: cover;
  flex-shrink: 0;
  background: var(--surface-cover-1);
}

.mg-card--compact .mg-card__cover {
  width: 96px;
  height: 54px;
}

.mg-card__body {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 5px;
}

.mg-card__top {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 4px;
}

.mg-card__title-wrap {
  min-width: 0;
  flex: 1;
}

.mg-card__title {
  margin: 0;
  font-size: 14px;
  font-weight: 600;
  color: var(--text-primary);
  line-height: 1.3;
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  overflow: hidden;
}

.mg-card__sub {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  margin-top: 2px;
  font-size: 11px;
  color: var(--text-muted);
}

.mg-card__star {
  margin: -6px -6px 0 0;
  color: var(--text-muted);
}

.mg-card__star.is-on {
  color: var(--warning);
}

.mg-card__badges {
  display: flex;
  flex-wrap: wrap;
  gap: 4px;
}

.mg-card__foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  margin-top: auto;
}

.mg-card__prices {
  display: flex;
  align-items: baseline;
  gap: 6px;
  flex-wrap: wrap;
}

.mg-card__price {
  font-size: 15px;
  font-weight: 700;
  color: var(--accent);
  font-variant-numeric: tabular-nums;
}

.mg-card__lowest {
  font-size: 11px;
  color: var(--success);
  font-variant-numeric: tabular-nums;
}

.mg-card__regions { flex-shrink: 0; max-width: 50%; padding-inline: 7px; text-align: center; }
</style>
