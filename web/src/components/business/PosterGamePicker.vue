<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { gamesApi, systemApi, type GameListItem } from '@/api/client'
import { HlButton, HlIcon } from '@/components/ui'
import { errorText } from '@/lib/errorText'
import { buildManualPosterRows, isVrEditionName, uniquePosterGames, type PosterRow } from '@/lib/posterRenderer'
import { useI18n } from '@/locales'
import { useRegionsStore } from '@/stores/regions'

const props = defineProps<{ keyword: string; region: string; queue: PosterRow[]; disabled: boolean }>()
const emit = defineEmits<{ add: [rows: PosterRow[], skipped: number] }>()
const { t } = useI18n()
const regions = useRegionsStore()
const items = ref<GameListItem[]>([])
const selected = ref(new Set<number>())
const cursor = ref<string | null>(null)
const loading = ref(false)
const error = ref('')
const brokenCovers = reactive<Record<number, boolean>>({})
let sequence = 0

function markCoverBroken(appid: number) {
  brokenCovers[appid] = true
}

async function load() {
  const current = ++sequence
  loading.value = true
  error.value = ''
  try {
    const result = await gamesApi.list({ q: props.keyword, sort: 'reviews', limit: 40, after: cursor.value })
    if (sequence !== current) return
    items.value = uniquePosterGames([...items.value, ...result.items])
    cursor.value = result.hasMore && result.nextCursor !== cursor.value ? result.nextCursor : null
  } catch (e) {
    if (sequence === current) error.value = errorText(e)
  } finally {
    if (sequence === current) loading.value = false
  }
}

watch(() => props.keyword, (_, __, onCleanup) => {
  items.value = []
  selected.value.clear()
  cursor.value = null
  loading.value = true
  error.value = ''
  const timer = window.setTimeout(load, 240)
  onCleanup(() => {
    window.clearTimeout(timer)
    sequence++
  })
}, { immediate: true })

const listed = computed(() => new Set(props.queue.map(row => row.appid)))
const existing = computed(() => items.value.filter(game => listed.value.has(game.appid)).length)
const matches = computed(() => {
  const rows = buildManualPosterRows(items.value, props.region, code => regions.regionName(code))
  const prices = new Map(rows.map(row => [row.appid, row]))
  return items.value.map(game => ({ game, row: prices.get(game.appid) }))
})
const available = computed(() => matches.value.flatMap(({ row }) => row && !listed.value.has(row.appid) ? [row] : []))
const picked = computed(() => available.value.filter(row => selected.value.has(row.appid)))
const allPicked = computed(() => available.value.length > 0 && picked.value.length === available.value.length)

function toggleAll() {
  selected.value = new Set(allPicked.value ? [] : available.value.map(row => row.appid))
}

function add(rows: PosterRow[], skipped = 0) {
  emit('add', rows, skipped)
  for (const row of rows) selected.value.delete(row.appid)
}
</script>

<template>
  <div class="picker">
    <div v-if="items.length" class="picker-summary" role="status">
      {{ t('share.poster.searchCount', { total: items.length, n: existing }) }}
    </div>
    <div class="picker-list">
      <div v-for="{ game, row } in matches" :key="game.appid" class="pick" :class="{ chosen: selected.has(game.appid) }">
        <label>
          <input v-if="listed.has(game.appid)" type="checkbox" checked disabled :aria-label="game.name" />
          <input v-else v-model="selected" type="checkbox" :value="game.appid"
            :aria-label="game.name" :disabled="disabled || !row" />
          <img
            v-if="!brokenCovers[game.appid]"
            class="pick-cover"
            :src="systemApi.posterCoverUrl(game.appid)"
            :alt="game.name"
            loading="lazy"
            @error="markCoverBroken(game.appid)"
          />
          <span v-else class="pick-cover-fallback" aria-hidden="true">
            {{ game.name.slice(0, 1).toUpperCase() }}
          </span>
          <span class="pick-text">
            <strong :title="game.name">{{ game.name }}</strong>
            <small v-if="game.nameEn && game.nameEn !== game.name" class="pick-en" :title="game.nameEn">
              {{ game.nameEn }}
            </small>
            <small>
              #{{ game.appid }}
              <template v-if="row">
                · {{ row.targetRegionName }} ¥{{ (row.targetFen / 100).toFixed(2) }}
              </template>
            </small>
          </span>
        </label>
        <span v-if="listed.has(game.appid)" class="listed">
          <HlIcon name="check" :size="13" />{{ t('share.poster.inQueue') }}
        </span>
        <HlButton
          v-else-if="row" variant="ghost" size="sm" :disabled="disabled"
          :aria-label="t('share.poster.addOne', { name: game.name })"
          @click="add([row])"
        >
          <HlIcon name="plus" :size="13" />{{ t('share.poster.add') }}
        </HlButton>
        <small v-else>{{ isVrEditionName(game.name) || isVrEditionName(game.nameEn || '')
          ? t('share.poster.vrEdition') : t('share.poster.noDeal') }}</small>
      </div>
      <div v-if="error" role="alert">
        {{ error }} <HlButton variant="text" size="sm" @click="load">{{ t('common.retry') }}</HlButton>
      </div>
      <div v-else-if="loading" role="status">{{ t('common.loading') }}</div>
      <HlButton v-else-if="cursor" block variant="text" size="sm" @click="load">
        {{ t('share.poster.moreGames') }}
      </HlButton>
      <div v-else-if="!items.length" role="status">{{ t('share.poster.noMatches') }}</div>
    </div>
    <div v-if="items.length" class="picker-actions">
      <HlButton variant="ghost" size="sm" :disabled="disabled || !available.length" @click="toggleAll">
        {{ allPicked ? t('share.poster.batchClear') : t('share.poster.pickAvailable') }}
      </HlButton>
      <HlButton tone="blue" size="sm" :disabled="disabled || !picked.length" @click="add(picked, allPicked ? existing : 0)">
        {{ t('share.poster.addSelected', { n: picked.length }) }}
      </HlButton>
    </div>
  </div>
</template>

<style scoped>
.picker {
  display: flex;
  flex-direction: column;
  gap: 10px;
  min-height: 0;
  font-size: 12px;
  color: var(--text-secondary);
}
.picker-list {
  overflow-y: auto;
  max-height: 60vh;
  overscroll-behavior: contain;
}
.pick, .pick label, .picker-actions, .listed {
  display: flex;
  align-items: center;
  gap: 6px;
}
.pick {
  border-bottom: 1px solid var(--row-border);
  padding: 10px 2px;
}
.pick.chosen { background: var(--accent-a10); }
.pick label { flex: 1; min-width: 0; }
.pick label:has(:enabled) { cursor: pointer; }
.pick input { accent-color: var(--accent); margin: 0; flex-shrink: 0; }
.pick-cover,
.pick-cover-fallback {
  width: 68px;
  height: 32px;
  border-radius: 4px;
  flex-shrink: 0;
}
.pick-cover {
  object-fit: cover;
  background: var(--bg-subtle);
  display: block;
}
.pick-cover-fallback {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  background: var(--accent-a15);
  color: var(--accent);
  font-weight: 700;
  font-size: 13px;
}
.pick-text { min-width: 0; overflow-wrap: anywhere; }
.pick strong { display: block; color: var(--text-primary); font-weight: 600; }
.pick-en {
  display: block;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
.pick small { font-size: 11px; color: var(--text-muted); }
.listed { color: var(--success); gap: 2px; }
.picker-actions { justify-content: space-between; flex-wrap: wrap; }
</style>
