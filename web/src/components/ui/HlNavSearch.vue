<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, useId, watch } from 'vue'
import { isNavigationFailure, NavigationFailureType, useRouter } from 'vue-router'
import { gamesApi } from '@/api/client'
import { isSearchablePage, navigationLinks, searchNavigation } from '@/lib/navSearch'
import { useI18n, type MessageKey } from '@/locales'
import zh from '@/locales/zh-CN'
import en from '@/locales/en'
import { pageTabs } from '@/stores/pageTabs'
import HlButton from './HlButton.vue'
import HlDialog from './HlDialog.vue'
import HlEmpty from './HlEmpty.vue'
import HlIcon from './HlIcon.vue'
import type { HlSideNavItem } from './HlSideNav.vue'

const props = defineProps<{ items: HlSideNavItem[]; collapsed: boolean }>()
const { t } = useI18n()
const router = useRouter()
const shortcut = /Mac|iPhone|iPad/.test(navigator.platform) ? '⌘ K' : 'Ctrl K'
const listId = useId()
const input = ref<HTMLInputElement>()
const open = ref(false)
const query = ref('')
const selected = ref(0)
const opening = ref(false)
const failed = ref(false)
const names = (key: MessageKey) => [zh[key], en[key] ?? zh[key]]
const pages = computed(() => {
  const pages = [...props.items]
  for (const { path, meta, redirect } of router.getRoutes()) {
    if (redirect || !meta.titleKey || !isSearchablePage(path) || pages.some(item => item.to === path)) continue
    pages.push({ to: path, label: t(meta.titleKey as MessageKey), icon: 'search' })
  }
  return pages
})
const links = computed(() => pages.value.flatMap(item => {
  const page = router.resolve(item.to).meta.titleKey as MessageKey
  return navigationLinks(item.to, page, pageTabs[item.to]).map(link => ({
    to: link.to,
    title: t(link.key),
    parent: link.key === page ? '' : item.label,
    icon: item.icon,
    titles: names(link.key),
    terms: [page, ...link.keywords].flatMap(names).join(' '),
  }))
}))
const games = ref<{ appid: number; name: string }[]>([])
const searching = ref(false)
const searchFailed = ref(false)
const results = computed(() => [
  ...searchNavigation(links.value, query.value),
  ...games.value.map(g => ({
    to: `/game/${g.appid}`, title: g.name, parent: `${t('nav.gameDetail')} · ${g.appid}`, icon: 'gamepad',
  })),
])

function show() {
  if (open.value) {
    input.value?.select()
    return
  }
  query.value = ''
  selected.value = 0
  failed.value = false
  open.value = true
}

function onShortcut(event: KeyboardEvent) {
  if (event.defaultPrevented || event.isComposing || event.altKey || event.shiftKey) return
  if (!(event.ctrlKey || event.metaKey) || event.key.toLowerCase() !== 'k') return
  event.preventDefault()
  if (!open.value && document.querySelector('[aria-modal="true"]')) return
  show()
}
onMounted(() => window.addEventListener('keydown', onShortcut))
onBeforeUnmount(() => window.removeEventListener('keydown', onShortcut))

watch([open, query], ([visible, value], _, cleanup) => {
  selected.value = 0
  failed.value = false
  games.value = []
  searchFailed.value = false
  const list = document.getElementById(listId)
  if (list) list.scrollTop = 0
  const q = value.trim()
  searching.value = visible && !!q
  if (!searching.value) return
  const ctrl = new AbortController()
  const timer = setTimeout(async () => {
    try {
      const { items } = await gamesApi.search(q, ctrl.signal)
      if (!ctrl.signal.aborted) games.value = items
    } catch {
      if (!ctrl.signal.aborted) searchFailed.value = true
    } finally {
      if (!ctrl.signal.aborted) searching.value = false
    }
  }, 180)
  cleanup(() => {
    clearTimeout(timer)
    ctrl.abort()
  })
})

async function navigate(to: string) {
  if (opening.value) return
  failed.value = false
  opening.value = true
  try {
    const error = await router.push(to)
    if (error && !isNavigationFailure(error, NavigationFailureType.duplicated)) failed.value = true
    else open.value = false
  } catch {
    failed.value = true
  } finally {
    opening.value = false
  }
}

function onKey(event: KeyboardEvent) {
  if (event.isComposing) {
    event.stopPropagation()
    return
  }
  const count = results.value.length
  if (!count || opening.value) return
  if (event.key === 'Enter') {
    event.preventDefault()
    void navigate(results.value[selected.value].to)
  } else if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
    event.preventDefault()
    selected.value = (selected.value + (event.key === 'ArrowDown' ? 1 : -1) + count) % count
    document.getElementById(`${listId}-${selected.value}`)?.scrollIntoView({ block: 'nearest' })
  }
}
</script>

<template>
  <HlButton
    class="nav-find"
    :class="{ 'is-compact': collapsed }"
    :title="`${t('library.find.title')} · ${shortcut}`"
    :aria-label="t('library.find.title')"
    aria-keyshortcuts="Control+k Meta+k"
    aria-haspopup="dialog"
    :aria-expanded="open"
    @click="show"
  >
    <HlIcon name="search" :size="16" />
    <template v-if="!collapsed">
      {{ t('library.find.title') }} <kbd>{{ shortcut }}</kbd>
    </template>
  </HlButton>
  <HlDialog v-model="open" :title="t('library.find.title')" :width="560">
    <label class="hl-input-wrap nav-input">
      <span class="hl-iprefix"><HlIcon name="search" /></span>
      <input
        ref="input"
        autofocus
        v-model="query"
        role="combobox"
        aria-autocomplete="list"
        :aria-expanded="true"
        :aria-controls="listId"
        :aria-activedescendant="results.length ? `${listId}-${selected}` : undefined"
        :aria-label="t('library.find.title')"
        :placeholder="t('library.find.input')"
        maxlength="200"
        autocomplete="off"
        :readonly="opening"
        @keydown="onKey"
      />
    </label>
    <div class="nav-hints">
      <span role="status">
        {{ opening ? t('shell.find.opening') : searching ? t('common.loading') : t('shell.find.count', { count: results.length }) }}
      </span>
      <span>{{ t('shell.find.keys') }}</span>
    </div>
    <div v-if="failed" role="alert">{{ t('shell.find.failed') }}</div>
    <div v-if="searchFailed" role="alert">{{ t('library.find.failed') }}</div>
    <div :id="listId" class="nav-results" role="listbox" :aria-label="t('library.find.title')">
      <HlButton
        v-for="(item, i) in results"
        :id="`${listId}-${i}`"
        :key="item.to"
        class="nav-result"
        variant="ghost"
        role="option"
        tabindex="-1"
        :aria-selected="i === selected"
        @mousedown.prevent
        @pointermove="selected = i"
        @click="navigate(item.to)"
      >
        <HlIcon v-if="item.icon" :name="item.icon" :size="15" />
        {{ item.title }}
        <span v-if="item.parent">{{ item.parent }}</span>
      </HlButton>
    </div>
    <HlEmpty v-if="!results.length && !searching && !searchFailed" size="sm" icon="" :text="t('library.find.empty')" />
  </HlDialog>
</template>

<style scoped>
.nav-find {
  flex-shrink: 0;
  padding: 9px 12px;
  margin-bottom: 8px;
  gap: 9px;
  background: var(--input-bg);
}
.nav-find.is-compact { padding: 9px; }
.nav-find kbd {
  margin-left: auto;
  padding: 2px 5px;
  border: 1px solid var(--border-soft);
  border-radius: var(--radius-sm);
  font: inherit;
  font-size: 11px;
}
.nav-input { width: 100%; height: 40px; }
.nav-input:focus-within { box-shadow: 0 0 0 1px var(--accent) inset; }
.nav-hints {
  display: flex;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 4px;
  margin: 10px 0 6px;
  font-size: 12px;
}
.nav-results { max-height: min(48dvh, 390px); overflow-y: auto; overscroll-behavior: contain; }
.nav-result { width: 100%; justify-content: flex-start; gap: 10px; padding: 11px; text-align: left; white-space: normal; overflow-wrap: anywhere; }
.nav-result span { margin-left: auto; font-size: 12px; flex-shrink: 0; }
.nav-result[aria-selected='true'] { color: var(--accent); background: var(--accent-soft); }
</style>
