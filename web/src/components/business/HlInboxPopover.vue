<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { inboxApi, type InboxGroup, type InboxItem } from '@/api/client'
import { errorText } from '@/lib/errorText'
import { INBOX_LABEL_KEYS } from '@/lib/inboxCategories'
import { useCrawlStatusStore } from '@/stores/crawlStatus'
import { useI18n } from '@/locales'
import { HlButton, HlIcon, HlImg, message } from '@/components/ui'
import RegionFlag from '@/components/RegionFlag.vue'

defineOptions({ name: 'HlInboxPopover' })

const router = useRouter()
const { t } = useI18n()
const crawlStore = useCrawlStatusStore()

const hostRef = ref<HTMLElement | null>(null)
const open = ref(false)
const pos = ref({ top: 0, right: 0 })
const loading = ref(false)
const marking = ref(false)
const groups = ref<InboxGroup[]>([])
const expanded = ref<Record<string, boolean>>({})
const unreadCount = ref(0)

const buttonTitle = computed(() =>
  unreadCount.value > 0
    ? t('shell.inbox.unread', { count: unreadCount.value })
    : t('shell.inbox.title'),
)

function categoryLabel(cat: InboxItem['category']): string {
  return t(INBOX_LABEL_KEYS[cat])
}

function categoryClass(cat: InboxItem['category']): string {
  if (cat === 'new_low') return 'is-success'
  if (cat === 'drop') return 'is-accent'
  if (cat === 'free') return 'is-purple'
  if (cat === 'system_error') return 'is-danger'
  return 'is-muted'
}

function desktopRoute(routePath: string): string {
  if (!routePath) return '/alerts'
  if (!routePath.startsWith('/m/')) return routePath
  const sub = routePath.slice(2)
  // 手机端的服务状态页在桌面端对应采集任务页
  if (sub === '/status') return '/crawl'
  if (sub.startsWith('/alert-rules')) return '/alerts'
  return sub || '/dashboard'
}

function isPriceIncrease(item: InboxItem): boolean {
  return (
    item.eventType === 'PRICE_INCREASE' ||
    (item.eventType === 'PERMANENT_PRICE_CHANGE' && item.category === 'watch_update')
  )
}

function shortTime(iso: string): string {
  if (!iso) return ''
  return iso.replace('T', ' ').slice(5, 16)
}

async function refresh(silent = true) {
  if (loading.value) return
  loading.value = true
  try {
    const res = await inboxApi.listGrouped(40)
    groups.value = res.groups
    unreadCount.value = res.groups.filter((g) => g.unreadCount > 0).length
    // 只有一类时直接展开；用户手动收起过的不再自动展开
    const only = res.groups.length === 1 ? res.groups[0].category : ''
    if (only && expanded.value[only] === undefined) {
      expanded.value = { ...expanded.value, [only]: true }
    }
  } catch (err) {
    if (!silent) message.error(errorText(err))
  } finally {
    loading.value = false
  }
}

async function markAllRead() {
  if (marking.value || (!groups.value.length && unreadCount.value === 0)) return
  marking.value = true
  try {
    await inboxApi.markRead()
    groups.value = []
    expanded.value = {}
    unreadCount.value = 0
    message.success(t('shell.inbox.markedRead'))
  } catch (err) {
    message.error(errorText(err))
  } finally {
    marking.value = false
  }
}

function toggle() {
  if (open.value) {
    open.value = false
    return
  }
  const el = hostRef.value?.getBoundingClientRect()
  if (el) {
    pos.value = { top: el.bottom + 8, right: window.innerWidth - el.right }
  }
  open.value = true
  void refresh(false)
}

function toggleGroup(category: string) {
  expanded.value = { ...expanded.value, [category]: !expanded.value[category] }
}

function openItem(item: InboxItem) {
  open.value = false
  if (item.actionUrl) {
    window.open(item.actionUrl, '_blank', 'noopener noreferrer')
    return
  }
  void router.push(desktopRoute(item.actionRoute))
}

function goManage() {
  open.value = false
  void router.push('/alerts')
}

function onDocClick(e: MouseEvent) {
  if (!open.value) return
  const target = e.target as HTMLElement | null
  if (!target) return
  if (hostRef.value?.contains(target)) return
  if (target.closest('.hl-inbox-pop')) return
  open.value = false
}

onMounted(() => {
  void refresh(true)
  document.addEventListener('click', onDocClick)
})

onUnmounted(() => {
  document.removeEventListener('click', onDocClick)
})

watch(() => crawlStore.dataEpoch, () => void refresh(true))
</script>

<template>
  <div ref="hostRef" class="hl-inbox-host">
    <button
      type="button"
      class="hl-theme-btn hl-inbox-btn"
      :class="{ 'is-open': open }"
      :title="buttonTitle"
      :aria-label="buttonTitle"
      @click="toggle"
    >
      <HlIcon name="bell" :size="16" />
    </button>

    <Teleport to="body">
      <div
        v-if="open"
        class="hl-inbox-pop"
        :style="{ top: pos.top + 'px', right: pos.right + 'px' }"
      >
        <div class="hl-inbox-pop__head">
          <span>{{ t('shell.inbox.title') }}</span>
          <HlButton
            v-if="groups.length > 0"
            size="sm"
            variant="text"
            :loading="marking"
            @click="markAllRead"
          >
            {{ t('shell.inbox.markRead') }}
          </HlButton>
        </div>

        <div class="hl-inbox-pop__body">
          <div v-if="loading && !groups.length" class="hl-inbox-pop__empty">
            {{ t('common.loading') }}
          </div>
          <div v-else-if="!groups.length" class="hl-inbox-pop__empty">
            {{ t('shell.inbox.empty') }}
          </div>
          <section v-for="group in groups" v-else :key="group.category" class="hl-inbox-group">
            <button
              type="button"
              class="hl-inbox-group__head"
              :class="{ 'is-unread': group.unreadCount > 0 }"
              :aria-expanded="!!expanded[group.category]"
              @click="toggleGroup(group.category)"
            >
              <span class="hl-inbox-item__cat" :class="categoryClass(group.category)">
                {{ categoryLabel(group.category) }}
              </span>
              <span class="hl-inbox-group__count">{{ group.items.length }}{{ group.hasMore ? '+' : '' }}</span>
              <span class="hl-inbox-group__time">{{ shortTime(group.items[0]?.occurredAt) }}</span>
              <HlIcon name="chevron-down" :size="14" class="hl-inbox-group__chevron" />
            </button>
            <template v-if="expanded[group.category]">
              <button
                v-for="item in group.items"
                :key="item.id"
                type="button"
                class="hl-inbox-item hl-inbox-group__item"
                :class="{ 'is-unread': item.unread }"
                @click="openItem(item)"
              >
                <HlImg
                  v-if="item.headerImage"
                  class="hl-inbox-item__cover"
                  :src="item.headerImage"
                  :alt="item.title"
                  loading="lazy"
                >
                  <template #fallback>
                    <span v-if="item.source === 'game_pass'" class="hl-inbox-item__cover" aria-hidden="true"><HlIcon name="gamepad" :size="18" /></span>
                  </template>
                </HlImg>
                <div class="hl-inbox-item__body">
                  <div class="hl-inbox-item__top">
                    <span class="hl-inbox-item__title">{{ item.title }}</span>
                    <span class="hl-inbox-item__time">{{ shortTime(item.occurredAt) }}</span>
                  </div>
                  <div
                    v-if="item.beforePriceText || item.afterPriceText || item.region"
                    class="hl-inbox-item__price-row"
                  >
                    <RegionFlag v-if="item.region" :code="item.region" :show-name="false" />
                    <span v-if="item.source === 'game_pass' && item.appid" class="hl-inbox-item__game">
                      AppID {{ item.appid }}<span v-if="item.nameEn" lang="en"> · {{ item.nameEn }}</span>
                    </span>
                    <span v-if="item.beforePriceText" class="hl-inbox-item__before">
                      {{ item.beforePriceText }}
                    </span>
                    <span
                      v-if="item.beforePriceText && item.afterPriceText"
                      class="hl-inbox-item__arrow"
                    >
                      →
                    </span>
                    <span
                      v-if="item.afterPriceText"
                      class="hl-inbox-item__after"
                      :class="{ 'is-up': isPriceIncrease(item) }"
                    >
                      {{ item.afterPriceText }}
                    </span>
                  </div>
                  <div v-if="item.detail" class="hl-inbox-item__detail" :class="{ 'hl-inbox-group__kind': item.source !== 'game_pass' }">
                    {{ item.detail }}
                  </div>
                </div>
              </button>
            </template>
          </section>
        </div>

        <div class="hl-inbox-pop__foot">
          <button data-jump type="button" class="hl-inbox-pop__manage" @click="goManage">
            {{ t('shell.inbox.manage') }}
          </button>
        </div>
      </div>
    </Teleport>
  </div>
</template>

<style scoped>
.hl-inbox-host {
  display: inline-flex;
  position: relative;
}

.hl-inbox-btn {
  position: relative;
}

.hl-inbox-btn.is-open {
  border-color: var(--accent);
  color: var(--accent);
}
</style>

<style lang="css">
.hl-inbox-pop {
  position: fixed;
  z-index: 1200;
  width: 400px;
  max-width: calc(100vw - 24px);
  border-radius: 12px;
  border: 1px solid var(--border-soft);
  background: var(--bg-card);
  box-shadow: var(--shadow-island);
  overflow: hidden;
}

.hl-inbox-pop__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 10px 12px;
  border-bottom: 1px solid var(--border-soft);
  font-size: 13px;
  font-weight: 600;
  color: var(--text-primary);
}

.hl-inbox-pop__body {
  max-height: 440px;
  overflow-y: auto;
  padding: 6px;
}

.hl-inbox-pop__empty {
  padding: 24px 12px;
  text-align: center;
  font-size: 12.5px;
  line-height: 1.6;
  color: var(--text-muted);
}

.hl-inbox-group__head {
  width: 100%;
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 8px 10px;
  border: 0;
  border-radius: 8px;
  background: transparent;
  text-align: left;
  cursor: pointer;
  transition: background var(--transition);
}

.hl-inbox-group__head:hover {
  background: var(--hover-soft);
}

.hl-inbox-group__head.is-unread {
  background: var(--accent-soft);
}

.hl-inbox-group__count {
  font-size: 12.5px;
  font-weight: 700;
  color: var(--text-primary);
}

.hl-inbox-group__time {
  margin-left: auto;
  font-size: 11px;
  color: var(--text-muted);
}

.hl-inbox-group__chevron {
  flex-shrink: 0;
  color: var(--text-muted);
  transition: transform var(--transition);
}

.hl-inbox-group__head[aria-expanded='true'] .hl-inbox-group__chevron {
  transform: rotate(180deg);
}

.hl-inbox-group__item {
  padding-left: 12px;
}

.hl-inbox-group__kind {
  min-width: 0;
  overflow: hidden;
  white-space: nowrap;
  text-overflow: ellipsis;
}

.hl-inbox-item {
  width: 100%;
  display: flex;
  flex-direction: row;
  align-items: center;
  gap: 10px;
  padding: 8px 10px;
  border: 0;
  border-radius: 8px;
  background: transparent;
  text-align: left;
  cursor: pointer;
  transition: background var(--transition);
}

.hl-inbox-item__cover {
  display: grid;
  place-items: center;
  width: 78px;
  height: 37px;
  border-radius: 6px;
  object-fit: cover;
  flex-shrink: 0;
  background: var(--surface-cover-1);
}

.hl-inbox-item__game {
  min-width: 0;
  flex: 1;
  overflow-wrap: anywhere;
  color: var(--text-secondary);
}

.hl-inbox-item__body {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.hl-inbox-item:hover {
  background: var(--hover-soft);
}

.hl-inbox-item.is-unread {
  background: var(--accent-soft);
}

.hl-inbox-item__top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.hl-inbox-item__price-row {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 5px;
  font-size: 12px;
  font-variant-numeric: tabular-nums;
  line-height: 1.35;
}

.hl-inbox-item__before {
  color: var(--text-muted);
  text-decoration: line-through;
}

.hl-inbox-item__arrow {
  color: var(--text-muted);
  font-size: 11px;
}

.hl-inbox-item__after {
  color: var(--success);
  font-weight: 700;
}

.hl-inbox-item__after.is-up {
  color: var(--warning);
}

.hl-inbox-item__cat {
  font-size: 10.5px;
  font-weight: 600;
  padding: 1px 6px;
  border-radius: 999px;
  border: 1px solid var(--border-soft);
  color: var(--text-muted);
}

.hl-inbox-item__cat.is-success {
  color: var(--success);
  border-color: var(--success);
}

.hl-inbox-item__cat.is-accent {
  color: var(--accent);
  border-color: var(--accent);
}

.hl-inbox-item__cat.is-purple {
  color: var(--purple);
  border-color: var(--purple);
}

.hl-inbox-item__cat.is-danger {
  color: var(--danger);
  border-color: var(--danger);
}

.hl-inbox-item__time {
  flex-shrink: 0;
  font-size: 11px;
  color: var(--text-muted);
}

.hl-inbox-item__title {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  white-space: nowrap;
  text-overflow: ellipsis;
  font-size: 12.5px;
  font-weight: 600;
  color: var(--text-primary);
  line-height: 1.35;
}

.hl-inbox-item__detail {
  font-size: 11.5px;
  color: var(--text-muted);
  line-height: 1.45;
}

.hl-inbox-pop__foot {
  padding: 8px 12px;
  border-top: 1px solid var(--border-soft);
  text-align: right;
}

</style>
