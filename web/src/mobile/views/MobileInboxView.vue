<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { crawlApi, inboxApi, type InboxCategory, type InboxItem } from '@/api/client'
import { errorText } from '@/lib/errorText'
import { INBOX_LABEL_KEYS, inboxKinds } from '@/lib/inboxCategories'
import { useCrawlStatusStore } from '@/stores/crawlStatus'
import { useI18n, type MessageKey } from '@/locales'
import { HlButton, HlEmpty, HlIcon, HlImg, HlSkeleton, message } from '@/components/ui'
import RegionFlag from '@/components/RegionFlag.vue'

defineOptions({ name: 'MobileInboxView' })

const router = useRouter()
const { t } = useI18n()
const crawlStore = useCrawlStatusStore()

const activeCategory = ref<InboxCategory>('all')
const items = ref<InboxItem[]>([])
const unreadCount = ref(0)
const loading = ref(true)
const marking = ref(false)
const retryingId = ref<string | null>(null)
const retryResult = ref<{ id: string; text: string } | null>(null)

const categories = computed<{ id: InboxCategory; label: string }[]>(() => [
  { id: 'all', label: t('mobile.inbox.all') },
  ...inboxKinds().map((id) => ({ id, label: t(INBOX_LABEL_KEYS[id]) })),
])

function categoryTone(cat: InboxItem['category']): string {
  if (cat === 'new_low') return 'm-badge--success'
  if (cat === 'drop') return 'm-badge--accent'
  if (cat === 'free') return 'm-badge--purple'
  if (cat === 'system_error') return 'm-badge--danger'
  return 'm-badge--muted'
}

function categoryLabel(cat: InboxItem['category']): string {
  return t(INBOX_LABEL_KEYS[cat])
}

function sourceLabel(src: string): string {
  if (src === 'game_pass') return 'Game Pass'
  const map: Record<string, MessageKey> = {
    price_monitor: 'mobile.inbox.source.price_monitor',
    alert_rule: 'mobile.inbox.source.alert_rule',
    epic_free: 'mobile.inbox.source.epic_free',
    hb_choice: 'mobile.inbox.source.hb_choice',
    crawler: 'mobile.inbox.source.crawler',
  }
  return map[src] ? t(map[src]) : src
}

async function load() {
  loading.value = true
  try {
    const res = await inboxApi.list(activeCategory.value, 60)
    items.value = res.items
    unreadCount.value = res.unreadCount
  } catch (err) {
    message.error(errorText(err))
  } finally {
    loading.value = false
  }
}

async function markAllRead() {
  if (marking.value) return
  marking.value = true
  try {
    await inboxApi.markRead()
    items.value = []
    unreadCount.value = 0
    message.success(t('mobile.inbox.markedRead'))
  } catch (err) {
    message.error(errorText(err))
  } finally {
    marking.value = false
  }
}

async function retryJob(item: InboxItem, e: Event) {
  e.stopPropagation()
  if (retryingId.value) return
  retryingId.value = item.id
  retryResult.value = null
  try {
    const res = await crawlApi.run('appids', undefined, 'repair', 0)
    retryResult.value = { id: item.id, text: t(res.id == null ? 'crawl.start.repairEmpty' : 'mobile.inbox.retryQueued') }
  } catch (err) {
    retryResult.value = { id: item.id, text: errorText(err) }
  } finally {
    retryingId.value = null
  }
}

function openItem(item: InboxItem) {
  if (item.actionUrl) {
    window.open(item.actionUrl, '_blank', 'noopener noreferrer')
    return
  }
  if (item.actionRoute) void router.push(item.actionRoute)
}

function selectCategory(id: InboxCategory) {
  if (activeCategory.value === id) return
  activeCategory.value = id
  void load()
}

onMounted(() => void load())
watch(() => crawlStore.dataEpoch, () => void load())
</script>

<template>
  <div class="m-page">
    <div class="mi-toolbar">
      <div class="mi-toolbar__left">
        <HlButton v-if="unreadCount > 0" size="sm" :loading="marking" @click="markAllRead">
          {{ t('mobile.inbox.markAllRead') }}
        </HlButton>
      </div>
      <HlButton data-jump size="sm" @click="router.push('/m/alert-rules')">
        <HlIcon name="sliders" :size="14" />
        {{ t('mobile.inbox.manageRules') }}
      </HlButton>
    </div>

    <div class="m-chip-row">
      <button
        v-for="c in categories"
        :key="c.id"
        type="button"
        class="m-chip"
        :class="{ 'is-active': activeCategory === c.id }"
        @click="selectCategory(c.id)"
      >
        {{ c.label }}
      </button>
    </div>

    <HlSkeleton v-if="loading" variant="text" :count="5" :rows="2" />
    <HlEmpty v-else-if="items.length === 0" :text="t('mobile.inbox.empty')" />

    <div v-else class="mi-list">
      <article
        v-for="it in items"
        :key="it.id"
        class="m-card mi-item"
        :class="{ 'is-unread': it.unread }"
        @click="openItem(it)"
      >
        <HlImg v-if="it.headerImage" class="mi-item__img" :src="it.headerImage" :alt="it.title" loading="lazy">
          <template #fallback>
            <span v-if="it.source === 'game_pass'" class="mi-item__img" aria-hidden="true"><HlIcon name="gamepad" :size="18" /></span>
          </template>
        </HlImg>
        <div class="mi-item__body">
          <div class="mi-item__top">
            <span class="m-badge" :class="categoryTone(it.category)">{{ categoryLabel(it.category) }}</span>
            <span class="mi-item__src">{{ sourceLabel(it.source) }}</span>
            <span v-if="it.unread" class="mi-unread-dot" />
          </div>

          <h3 class="mi-item__title">{{ it.title }}</h3>

          <div v-if="it.source === 'game_pass' && it.appid" class="mi-item__game">
            AppID {{ it.appid }}<span v-if="it.nameEn" lang="en"> · {{ it.nameEn }}</span>
          </div>

          <div v-if="it.beforePriceText || it.afterPriceText || (it.region && it.source !== 'game_pass')" class="mi-item__price-row">
            <RegionFlag v-if="it.region" :code="it.region" :show-name="false" />
            <span v-if="it.beforePriceText" class="mi-item__before">{{ it.beforePriceText }}</span>
            <span v-if="it.beforePriceText && it.afterPriceText">→</span>
            <span v-if="it.afterPriceText" class="mi-item__after">{{ it.afterPriceText }}</span>
          </div>

          <p v-else-if="it.detail" class="mi-item__detail">{{ it.detail }}</p>

          <div class="mi-item__foot">
            <span class="mi-item__time">{{ it.occurredAt.slice(0, 16).replace('T', ' ') }}</span>
            <HlButton
              v-if="it.retryable"
              size="sm"
              variant="primary"
              :loading="retryingId === it.id"
              @click="retryJob(it, $event)"
            >
              {{ t('mobile.inbox.retryJob') }}
            </HlButton>
          </div>
          <p v-if="retryResult?.id === it.id" class="mi-item__detail" role="status">{{ retryResult.text }}</p>
        </div>
      </article>
    </div>
  </div>
</template>

<style scoped>
.mi-toolbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.mi-list {
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.mi-item {
  display: flex;
  gap: 10px;
  cursor: pointer;
}

.mi-item.is-unread {
  border-color: var(--accent);
}

.mi-item__img {
  display: grid;
  place-items: center;
  width: 84px;
  height: 48px;
  border-radius: var(--radius-sm);
  object-fit: cover;
  flex-shrink: 0;
  background: var(--surface-cover-1);
}

.mi-item__body {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 5px;
}

.mi-item__top {
  display: flex;
  align-items: center;
  gap: 6px;
}

.mi-item__src {
  font-size: 11px;
  color: var(--text-muted);
}

.mi-unread-dot {
  width: 7px;
  height: 7px;
  border-radius: 999px;
  background: var(--accent);
  margin-left: auto;
}

.mi-item__title {
  margin: 0;
  font-size: 14px;
  font-weight: 600;
  color: var(--text-primary);
}

.mi-item__game {
  overflow-wrap: anywhere;
  font-size: 12px;
  color: var(--text-secondary);
}

.mi-item__price-row {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: 13px;
  font-variant-numeric: tabular-nums;
}

.mi-item__before {
  color: var(--text-muted);
  text-decoration: line-through;
}

.mi-item__after {
  color: var(--success);
  font-weight: 700;
}

.mi-item__detail {
  margin: 0;
  font-size: 12px;
  color: var(--text-secondary);
}

.mi-item__foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  font-size: 11px;
  color: var(--text-muted);
}
</style>
