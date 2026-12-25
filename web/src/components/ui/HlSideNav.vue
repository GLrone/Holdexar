<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'

import { useRoute, useRouter } from 'vue-router'
import HlIcon from './HlIcon.vue'
import HlNavSearch from './HlNavSearch.vue'
import HlNewBadge from './HlNewBadge.vue'
import { useI18n } from '@/locales'
import { pageTabHash } from '@/lib/navSearch'
import {
  hasNewNavBadge,
  hasNewTab,
  markNewNavSeen,
  markNewTabSeen,
  newFeatureHintKey,
  newNavHintKey,
  pageTabNewMeta,
} from '@/lib/newFeatures'
import { activePageTab, pageTabs, type PageTabEntry } from '@/stores/pageTabs'
import { useSettingsStore } from '@/stores/settings'

import type { HlSideNavItem, HlSideNavGroup, SidebarUpdateState } from './types'
export type { HlSideNavItem, HlSideNavGroup, SidebarUpdateState }

const props = withDefaults(
  defineProps<{
    groups: HlSideNavGroup[]
    bottomItem: HlSideNavItem
    /** 品牌区 */
    brandName?: string
    /** 品牌 logo 图 URL（浅/深主题由父层切换） */
    logoSrc?: string
    /** 全部分组常驻展开，不再收拢 */
    alwaysExpandGroups?: boolean
    /** 不占侧边栏位置、仍可通过快捷键搜索直达的次级页面 */
    extraSearchItems?: HlSideNavItem[]
    /** 后台更新接管态：临时掩盖品牌区展示下载进度或重启升级按钮 */
    sidebarUpdate?: SidebarUpdateState | null
  }>(),
  { brandName: '', logoSrc: '', alwaysExpandGroups: false, extraSearchItems: () => [], sidebarUpdate: null },
)

const emit = defineEmits<{
  'update-click': []
  'update-restart': []
}>()

const navSections = computed<{ pinned: boolean; groups: HlSideNavGroup[] }[]>(() => [
  { pinned: false, groups: props.groups },
  { pinned: true, groups: [{ items: [props.bottomItem] }] },
])
const searchItems = computed(() => [
  ...navSections.value.flatMap(section => section.groups.flatMap(group => group.items)),
  ...props.extraSearchItems,
])

const collapsed = defineModel<boolean>('collapsed', { default: false })

function onSidebarUpdateClick() {
  if (!props.sidebarUpdate) return
  if (props.sidebarUpdate.mode === 'ready') {
    emit('update-restart')
    return
  }
  emit('update-click')
}

/** 品牌区点击：收起态 = 展开（悬停时 logo 已换「侧边栏」图标）。
 *  展开态无动作（「点击 logo 打开新手引导」的入口在「关于」页 logo）。
 *  收起/展开只保留品牌区这一处入口。
 */
function onBrandClick() {
  if (collapsed.value) collapsed.value = false
}

/* ── 滚动条：默认隐藏，滚动时显形、停手 1.2s 隐去 ──
   宽度由 CSS 的 .is-scrolling 控制（两侧三角形箭头一律不渲染）。 */
const navScrolling = ref(false)
let scrollbarTimer: number | undefined

function onNavScroll() {
  navScrolling.value = true
  if (scrollbarTimer !== undefined) window.clearTimeout(scrollbarTimer)
  scrollbarTimer = window.setTimeout(() => (navScrolling.value = false), 1200)
}

onBeforeUnmount(() => {
  if (scrollbarTimer !== undefined) window.clearTimeout(scrollbarTimer)
})

const route = useRoute()
const router = useRouter()
const { t } = useI18n()
const settingsStore = useSettingsStore()

function navNewHint(to: string): string | undefined {
  if (!hasNewNavBadge(to, settingsStore.showNewBadges, settingsStore.appVersion)) return undefined
  const key = newNavHintKey(to)
  return key ? t(key) : undefined
}

function subTabNewHint(path: string, tabKey: string): string | undefined {
  if (!hasNewTab(path, tabKey, settingsStore.showNewBadges, settingsStore.appVersion)) return undefined
  const meta = pageTabNewMeta(path, tabKey)
  return meta ? t(newFeatureHintKey(meta.feature)) : undefined
}

function isActive(item: HlSideNavItem) {
  return route.path.startsWith(item.to)
}

/* ── 分组收拢/展开 ──
   组是一级条目：默认全部收拢（子侧边栏隐藏）；点击组行展开/收起它的子项。
   激活页所在组自动展开（跟随导航标示当前位置）；手动收起的组到下一次
   路由变化进组前保持收起。会话态不持久化——每次启动回到「默认收拢」。 */
const expandedGroups = ref<string[]>([])

function syncActiveGroupExpanded() {
  for (const g of props.groups) {
    if (!g.label || expandedGroups.value.includes(g.label)) continue
    if (g.items.some((it) => route.path.startsWith(it.to))) expandedGroups.value.push(g.label)
  }
}

watch(
  () => route.path,
  () => {
    syncActiveGroupExpanded()
  },
  { immediate: true },
)

watch(
  () => props.alwaysExpandGroups,
  (always) => {
    if (!always) {
      expandedGroups.value = []
      syncActiveGroupExpanded()
    }
  },
)

function isOpen(label?: string) {
  return !!label && (props.alwaysExpandGroups || expandedGroups.value.includes(label))
}

function toggleGroup(label: string) {
  if (props.alwaysExpandGroups) return
  const i = expandedGroups.value.indexOf(label)
  if (i >= 0) expandedGroups.value.splice(i, 1)
  else expandedGroups.value.push(label)
}

const FOLD_KEY = 'holdexar-sidebar-folded-pages'
const foldedPages = ref<string[]>(readFolded())

function readFolded(): string[] {
  try {
    const raw = JSON.parse(localStorage.getItem(FOLD_KEY) || '[]')
    return Array.isArray(raw) ? raw.filter((x) => typeof x === 'string') : []
  } catch {
    return []
  }
}

const activeTabs = computed(() => collapsed.value ? undefined : pageTabs[route.path])

/** 子项归属的激活条目（子项列表只渲染在这一个条目下方） */
const activeItemTo = computed<string | null>(() => {
  if (!activeTabs.value) return null
  if (isActive(props.bottomItem)) return props.bottomItem.to
  for (const g of props.groups) {
    for (const it of g.items) if (isActive(it)) return it.to
  }
  return null
})

/** 该条目当前可折（激活页 + 页签多于一个 + 侧栏展开态） */
function canFoldFor(item: HlSideNavItem) {
  return !collapsed.value && item.to === activeItemTo.value && !!activeTabs.value
}

/** 激活页的页签列表是否被用户折拢（按页记忆） */
const shut = computed(() => {
  const to = activeItemTo.value
  return !!to && foldedPages.value.includes(to)
})

function go(item: HlSideNavItem) {
  markNewNavSeen(item.to, settingsStore.appVersion)
  if (!isActive(item)) {
    router.push(item.to)
    return
  }
  // 已在该页：点击折/展开该页的页签子项列表（不导航）
  if (!canFoldFor(item)) return
  const i = foldedPages.value.indexOf(item.to)
  if (i >= 0) foldedPages.value.splice(i, 1)
  else foldedPages.value.push(item.to)
  localStorage.setItem(FOLD_KEY, JSON.stringify(foldedPages.value))
}

function childActive(entry: PageTabEntry) {
  return activePageTab(route.path, route.query.s) === entry.key
}

function goChild(entry: PageTabEntry) {
  markNewTabSeen(route.path, entry.key, settingsStore.appVersion)
  void router.push({ query: { ...route.query, s: entry.key }, hash: pageTabHash(route.path) })
}

/** 导览锚点：显式 tour 优先，否则按路由路径派生（/proxies → sb-proxies） */
function tourAttr(item: HlSideNavItem): string | undefined {
  return item.tour ?? (item.to.startsWith('/') ? `sb-${item.to.slice(1)}` : undefined)
}

defineOptions({ name: 'HlSideNav' })
</script>

<template>
  <aside class="hl-sidebar" :class="{ 'is-collapsed': collapsed }">
    <!-- 头部：后台更新进行中/就绪时临时掩盖品牌区展示实时进度或重启升级按钮 -->
    <div class="hl-sb-head">
      <button
        v-if="sidebarUpdate"
        type="button"
        class="hl-sb-update"
        :class="sidebarUpdate.mode === 'ready' ? 'is-ready' : 'is-downloading'"
        :title="sidebarUpdate.title"
        :aria-label="sidebarUpdate.title"
        @click="onSidebarUpdateClick"
      >
        <template v-if="sidebarUpdate.mode === 'ready'">
          <span class="hl-sb-update__icon">
            <HlIcon name="refresh" :size="16" />
          </span>
          <span v-if="!collapsed" class="hl-sb-update__ready-txt">
            <span class="hl-sb-update__ready-title">{{ sidebarUpdate.label }}</span>
            <span v-if="sidebarUpdate.sublabel" class="hl-sb-update__ready-sub">
              {{ sidebarUpdate.sublabel }}
            </span>
          </span>
        </template>
        <template v-else>
          <span v-if="collapsed" class="hl-sb-update__mini">
            <span class="hl-sb-update__mini-pct">{{ sidebarUpdate.percent }}%</span>
            <span class="hl-sb-update__bar hl-sb-update__bar--mini">
              <span
                class="hl-sb-update__fill"
                :style="{ width: `${sidebarUpdate.percent}%` }"
              />
            </span>
          </span>
          <template v-else>
            <span class="hl-sb-update__row">
              <span class="hl-sb-update__label">
                <HlIcon name="download" :size="13" />
                <span>{{ sidebarUpdate.label }}</span>
              </span>
              <span class="hl-sb-update__pct">{{ sidebarUpdate.percent }}%</span>
            </span>
            <span class="hl-sb-update__bar">
              <span
                class="hl-sb-update__fill"
                :style="{ width: `${sidebarUpdate.percent}%` }"
              />
            </span>
          </template>
        </template>
      </button>
      <button
        v-else
        type="button"
        class="hl-sb-brand"
        :title="collapsed ? t('shell.sidebar.expand') : ''"
        @click="onBrandClick"
      >
        <div class="hl-sb-brand__logo">
          <img v-if="logoSrc" class="hl-sb-brand__logo-img" :src="logoSrc" :alt="brandName" />
          <span
            v-else
            class="hl-sb-brand__logo-fallback"
            style="font-size: 18px; font-weight: 700; color: var(--accent)"
          >
            {{ brandName.charAt(0) || 'H' }}
          </span>
          <HlIcon v-if="collapsed" name="sidebar" :size="18" class="hl-sb-brand__expand" />
        </div>
        <div class="hl-sb-brand__txt">
          <div class="hl-sb-brand__name">{{ brandName }}</div>
        </div>
      </button>
      <button
        v-if="!collapsed || sidebarUpdate"
        type="button"
        class="hl-sb-toggle"
        :title="collapsed ? t('shell.sidebar.expand') : t('shell.sidebar.collapse')"
        @click="collapsed = !collapsed"
      >
        <HlIcon name="sidebar" :size="16" />
      </button>
    </div>

    <HlNavSearch :items="searchItems" :collapsed="collapsed" />

    <!-- 分组导航：组是一级条目（默认收拢，点击展开子项）；展开后子项下钻，
         激活页条目再镜像页内页签（总-分-分第三层） -->
    <nav class="hl-sb-navigation">
      <div
        v-for="section in navSections"
        :key="section.pinned ? 'bottom' : 'groups'"
        :class="section.pinned ? 'hl-sb-bottom' : ['hl-sb-nav', { 'is-scrolling': navScrolling }]"
        @scroll.self="onNavScroll"
        @wheel="onNavScroll"
      >
        <template v-for="(group, gi) in section.groups" :key="gi">
          <!-- 收起态侧栏：组不参与，全部条目平铺成图标列 -->
          <template v-if="collapsed">
            <button
              v-for="item in group.items"
              :key="item.to"
              type="button"
              class="hl-sb-item"
              :class="{ 'is-active': isActive(item) }"
              :data-tour="tourAttr(item)"
              :title="item.label"
              @click="go(item)"
            >
              <HlIcon v-if="item.icon" :name="item.icon" :size="17" />
              <span class="hl-sb-item__label">{{ item.label }}</span>
              <span v-if="item.dot" class="hl-sb-dot" :title="item.dotTitle" />
              <HlNewBadge
                v-else-if="navNewHint(item.to)"
                size="sm"
                :hint="navNewHint(item.to)"
                class="hl-sb-new-collapsed"
              />
            </button>
          </template>
          <template v-else>
            <!-- 组一级条目：常驻展开态显示静态分类头，收拢态支持点击开合 -->
            <div
              v-if="group.label && props.alwaysExpandGroups"
              class="hl-sb-gitem is-static"
            >
              <HlIcon v-if="group.icon" :name="group.icon" :size="15" />
              <span class="hl-sb-gitem__label">{{ group.label }}</span>
            </div>
            <button
              v-else-if="group.label"
              type="button"
              class="hl-sb-gitem"
              :aria-expanded="isOpen(group.label)"
              @click="toggleGroup(group.label)"
            >
              <HlIcon v-if="group.icon" :name="group.icon" :size="15" />
              <span class="hl-sb-gitem__label">{{ group.label }}</span>
              <HlIcon name="chevron-right" :size="12" class="hl-sb-gitem__chev" />
            </button>
            <!-- 组体：grid 0fr/1fr 收展；内包裹层把整组内容收进单轨道（多子元素直接
                 平铺会生成不受 0fr 约束的隐式轨道，折叠形同虚设）；无标题组恒展开 -->
            <div
              class="hl-sb-gbody"
              :class="{ 'is-folded': group.label ? !isOpen(group.label) : false }"
              :inert="group.label ? !isOpen(group.label) : false"
            >
              <div class="hl-sb-gbody__in">
                <template v-for="item in group.items" :key="item.to">
                  <button
                    type="button"
                    class="hl-sb-item"
                    :class="{ 'is-active': isActive(item), 'can-fold': canFoldFor(item) }"
                    :data-tour="tourAttr(item)"
                    :aria-expanded="canFoldFor(item) ? !shut : undefined"
                    @click="go(item)"
                  >
                    <HlIcon v-if="item.icon" :name="item.icon" :size="17" />
                    <span class="hl-sb-item__label">{{ item.label }}</span>
                    <HlNewBadge
                      v-if="navNewHint(item.to)"
                      size="sm"
                      :hint="navNewHint(item.to)"
                      class="hl-sb-new-pill"
                    />
                    <span v-if="item.dot" class="hl-sb-dot" :title="item.dotTitle" />
                    <HlIcon v-if="canFoldFor(item)" name="chevron-right" :size="12" class="hl-sb-fold" />
                  </button>
                  <!-- 页内页签子项：仅激活条目；grid 0fr/1fr 收展，折拢时 inert -->
                  <div
                    v-if="item.to === activeItemTo && activeTabs"
                    class="hl-sb-subwrap"
                    :class="{ 'is-folded': shut }"
                    :inert="shut"
                  >
                    <div class="hl-sb-sub">
                      <button
                        v-for="entry in activeTabs"
                        :key="entry.key"
                        type="button"
                        class="hl-sb-sub__item"
                        :class="{ 'is-on': childActive(entry) }"
                        @click="goChild(entry)"
                      >
                        <span>{{ t(entry.labelKey) }}</span>
                        <HlNewBadge
                          v-if="subTabNewHint(item.to, entry.key)"
                          size="sm"
                          :hint="subTabNewHint(item.to, entry.key)"
                          class="hl-sb-sub__new"
                        />
                      </button>
                    </div>
                  </div>
                </template>
              </div>
            </div>
          </template>
        </template>
      </div>
    </nav>

  </aside>
</template>

<style scoped>
.hl-sb-new-pill {
  margin-left: auto;
}

.hl-sb-new-collapsed {
  position: absolute;
  top: 3px;
  right: 3px;
  padding: 1px 4px;
  font-size: 8px;
  letter-spacing: 0.02em;
}

.hl-sb-sub__new {
  margin-left: auto;
}
</style>
