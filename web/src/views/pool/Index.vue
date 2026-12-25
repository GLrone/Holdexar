<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { storeToRefs } from 'pinia'
import { useTrackedAccountsStore } from '@/stores/trackedAccounts'
import { useLocalPluginsStore } from '@/stores/localPlugins'
import GameNote from '@/components/business/GameNote.vue'
import { noteScope, usePersonalGames } from '@/composables/usePersonalGames'

import {
  ApiError,
  watchPoolApi,
  type CommunityUser,
  type PoolGroupDetail,
  type PoolGroupGame,
  type PoolGroupKind,
  type PoolGroupSummary,
  type PoolImportPreview,
  gamesApi,
  type PoolItemPayload,
  type PoolShareIdentity,
  type TrackedAccount,
} from '@/api/client'
import { formatCnyFen } from '@/api/regions'
import { friendCodeOrRaw } from '@/utils/steamId'
import { useRegionsStore } from '@/stores/regions'
import { useI18n, type MessageKey } from '@/locales'
import { useGameMatches } from '@/composables/useGameMatches'
import { useCrawlStatusStore } from '@/stores/crawlStatus'
import DiscountPattern from '@/components/business/DiscountPattern.vue'
import { parseFavoritesRefs } from '@/lib/appidRefs'
import { errorText } from '@/lib/errorText'
import { resolvePromoTier } from '@/lib/posterRenderer'
import RegionFlag from '@/components/RegionFlag.vue'
import DiscoveryRulesDrawer from '@/components/business/DiscoveryRulesDrawer.vue'
import GroupEditorDialog from '@/components/business/GroupEditorDialog.vue'
import GroupShareDialog from '@/components/business/GroupShareDialog.vue'
import GroupShortlist from './GroupShortlist.vue'
import {
  HlAvatar,
  HlButton,
  HlCheckbox,
  HlChip,
  HlDialog,
  HlEmpty,
  HlIcon,
  HlImg,
  HlInput,
  HlPagination,
  HlPopconfirm,
  HlSelect,
  HlSkeleton,
  HlSpinner,
  HlSwitch,
  HlTable,
  HlTextarea,
  HlTooltip,
  message,
  type HlSelectOption,
  type HlTableColumn,
  type IconName,
} from '@/components/ui'

/* 监控池：数据源（账户绑定）→ 抓取区服（监控地区）→ 池内容（监控条目）。
   监控条目是池内所有必爬的游戏，来源四类——愿望单（Steam 同步）、
   关注（游戏卡星标）、已购（库同步）、手动添加（本页/任务页导入）；
   愿望单与关注是叠加在监控条目之上的爬取第一优先级。
   本页承担监控池管理：条目的添加（单个/批量粘贴）与移除（管理模式下多选），
   以及监控地区的圈定（自任务页迁入，同属监控域）。 */

const router = useRouter()
const route = useRoute()
const { t, locale } = useI18n()
const regionsStore = useRegionsStore()

// ─── 追踪账户（监控池数据源）────────────────────────────────

type AccountPlatform = 'steam' | 'community'

const tracked = useTrackedAccountsStore()
const localPlugins = useLocalPluginsStore()
const { accounts, items, loading } = storeToRefs(tracked)
const { load } = tracked
const newPlatform = ref<AccountPlatform>('steam')
const wishlistPluginLabel = computed(
  () => localPlugins.wishlistPlugins[0]?.name || t('pool.account.platformCommunity'),
)
const platformOptions = computed<HlSelectOption[]>(() => {
  const opts: HlSelectOption[] = [
    { value: 'steam', label: t('pool.account.platformSteam'), icon: 'gamepad' },
  ]
  if (localPlugins.hasWishlistPlugin) {
    opts.push({ value: 'community', label: wishlistPluginLabel.value, icon: 'smartphone' })
  }
  return opts
})
const newSteamid = ref('')
const newLabel = ref('')
const binding = ref(false)
const syncingIds = ref(new Set<string>())
const provider = ref<{ available: boolean; supportsQR?: boolean }>()
const unavailable = computed(
  () => newPlatform.value === 'community' && (!localPlugins.hasWishlistPlugin || provider.value?.available === false),
)

async function checkProvider() {
  try {
    provider.value = (await watchPoolApi.providers()).community
  } catch (e) {
    provider.value = undefined
    message.error(errorText(e))
  }
}

watch(newPlatform, (platform) => {
  if (platform === 'community' && localPlugins.hasWishlistPlugin) void checkProvider()
})

watch(() => localPlugins.hasWishlistPlugin, (has) => {
  if (!has && newPlatform.value === 'community') {
    newPlatform.value = 'steam'
    qrOpen.value = false
    userPicker.value = false
  }
})

const qrOpen = ref(false)
const qrLoading = ref(false)
const qrToken = ref('')
const qrDataUrl = ref('')
const qrState = ref<'wait' | 'ready' | 'expired'>('wait')
const qrError = ref('')
let qrPollTimer: ReturnType<typeof setInterval> | null = null
let qrPollingInFlight = false

// ─── 监控条目类别（关注 / 愿望单 / 已购 / 榜单 / 手动添加）─────────
//
// 主类别取爬取优先级口径的展示映射：关注 > 愿望单 > 已购 > 榜单 > 手动。
// 一个条目可能同时命中多个来源（如愿望单条目后来被星标），展示取最靠前
// 的那个；类别计数互斥、合计 = 条目总数（筛选 tab 的数字才对得上）。

type PoolKind = 'follow' | 'wishlist' | 'owned' | 'discovery' | 'board' | 'bundle' | 'share' | 'manual'

/** 类别词条 key（存 key 不存译文：模块级常量只求值一次，会把语言冻住） */
const KIND_LABEL_KEYS: Record<PoolKind, MessageKey> = {
  follow: 'pool.items.kind.follow',
  wishlist: 'pool.items.kind.wishlist',
  owned: 'pool.items.kind.owned',
  discovery: 'pool.items.kind.discovery',
  board: 'pool.items.kind.board',
  bundle: 'pool.items.kind.bundle',
  share: 'pool.items.kind.share',
  manual: 'pool.items.kind.manual',
}

const KIND_ICONS: Record<PoolKind, IconName> = {
  follow: 'star',
  wishlist: 'heart',
  owned: 'check',
  discovery: 'zap',
  board: 'trophy',
  bundle: 'package',
  share: 'share',
  manual: 'plus',
}

function itemKind(it: PoolItemPayload): PoolKind {
  if (it.followed) return 'follow'
  if (it.wishlisted) return 'wishlist'
  if (it.owned) return 'owned'
  if (it.discoveryPool) return 'discovery'
  if (it.boardPool) return 'board'
  if (it.bundlePool) return 'bundle'
  if (it.sharedPool) return 'share'
  return 'manual'
}

const filterKind = ref<'all' | PoolKind>('all')
const filterAccount = ref<string>('all')
watch(filterAccount, value => { noteScope.value = value === 'all' ? undefined : value })
const discoveryOpen = ref(false)

const accountById = computed(() => {
  const map = new Map<string, TrackedAccount>()
  for (const a of accounts.value) map.set(a.steamid, a)
  return map
})

watch(accounts, (list) => {
  if (filterAccount.value !== 'all' && !list.some((a) => a.steamid === filterAccount.value)) {
    filterAccount.value = 'all'
  }
})

const accountTabs = computed(() => {
  const counts = new Map<string, number>()
  for (const it of items.value) {
    for (const sid of it.steamids) {
      counts.set(sid, (counts.get(sid) ?? 0) + 1)
    }
  }
  return accounts.value.map((a) => ({
    id: a.steamid,
    icon: (a.platform === 'community' ? 'smartphone' : 'gamepad') as IconName,
    label: `${platformLabel(a.platform)} · ${acctName(a)}`,
    count: counts.get(a.steamid) ?? 0,
  }))
})

const scopedByAccount = computed(() =>
  filterAccount.value === 'all'
    ? items.value
    : items.value.filter((it) => it.steamids.includes(filterAccount.value)),
)

const kindCounts = computed(() => {
  const c = { all: scopedByAccount.value.length, follow: 0, wishlist: 0, owned: 0, discovery: 0, board: 0, bundle: 0, share: 0, manual: 0 }
  for (const it of scopedByAccount.value) c[itemKind(it)] += 1
  return c
})

/** 类别筛选标签（渲染期取译文；计数随条目集重算；icon 空串 = 不渲染） */
const kindTabs = computed(() => [
  { id: 'all' as const, label: t('pool.items.kind.all'), count: kindCounts.value.all, icon: '' },
  { id: 'follow' as const, label: t(KIND_LABEL_KEYS.follow), count: kindCounts.value.follow, icon: KIND_ICONS.follow },
  { id: 'wishlist' as const, label: t(KIND_LABEL_KEYS.wishlist), count: kindCounts.value.wishlist, icon: KIND_ICONS.wishlist },
  { id: 'owned' as const, label: t(KIND_LABEL_KEYS.owned), count: kindCounts.value.owned, icon: KIND_ICONS.owned },
  { id: 'discovery' as const, label: t(KIND_LABEL_KEYS.discovery), count: kindCounts.value.discovery, icon: KIND_ICONS.discovery },
  { id: 'board' as const, label: t(KIND_LABEL_KEYS.board), count: kindCounts.value.board, icon: KIND_ICONS.board },
  { id: 'bundle' as const, label: t(KIND_LABEL_KEYS.bundle), count: kindCounts.value.bundle, icon: KIND_ICONS.bundle },
  { id: 'share' as const, label: t(KIND_LABEL_KEYS.share), count: kindCounts.value.share, icon: KIND_ICONS.share },
  { id: 'manual' as const, label: t(KIND_LABEL_KEYS.manual), count: kindCounts.value.manual, icon: KIND_ICONS.manual },
])

const search = ref('')
const itemMatches = useGameMatches(search)
const filteredItems = computed(() => {
  const q = search.value.trim().toLowerCase()
  let list = scopedByAccount.value
  if (filterKind.value !== 'all') {
    list = list.filter((it) => itemKind(it) === filterKind.value)
  }
  if (!q) return list
  return list.filter(
    (it) =>
      itemMatches.value.has(it.appid) ||
      (it.name || '').toLowerCase().includes(q) ||
      (it.nameEn || '').toLowerCase().includes(q) ||
      String(it.appid).includes(q),
  )
})

function formatTipTime(iso?: string | null): string {
  if (!iso) return ''
  return iso.slice(0, 19).replace('T', ' ')
}

const tipAlign = ref<Record<number, 'start' | 'center' | 'end'>>({})

function updateTipAlign(appid: number, ev: MouseEvent) {
  const el = ev.currentTarget as HTMLElement | null
  if (!el) return
  const rect = el.getBoundingClientRect()
  const card = el.closest('.section-card')?.getBoundingClientRect()
  const leftEdge = card ? card.left + 12 : 260
  const rightEdge = card ? card.right - 12 : window.innerWidth - 16
  const next: 'start' | 'center' | 'end' =
    rect.left - leftEdge < 140 ? 'start' : rightEdge - rect.right < 140 ? 'end' : 'center'
  if (tipAlign.value[appid] !== next) {
    tipAlign.value = { ...tipAlign.value, [appid]: next }
  }
}

function itemAccountSources(it: PoolItemPayload) {
  const raw =
    it.accountSources && it.accountSources.length
      ? it.accountSources
      : it.steamids.map((steamid, idx) => ({
          steamid,
          addedAt: idx === 0 ? it.addedAt : null,
          wishlisted: it.wishlisted,
          owned: it.owned,
        }))
  return raw.map((src) => {
    const acc = accountById.value.get(src.steamid)
    const label = acc ? `${platformLabel(acc.platform)} · ${acctName(acc)}` : src.steamid
    return {
      steamid: src.steamid,
      icon: (acc?.platform === 'community' ? 'smartphone' : 'gamepad') as IconName,
      label,
      addedText: formatTipTime(src.addedAt) || t('pool.items.tipNoTime'),
    }
  })
}

// ─── 渲染层分页 ───
// 数据仍全量留在前端供本地搜索，但模板只挂当前页：每个 chip 都带一个富气泡
// tooltip（内嵌封面图），上万条全量挂载会把打开页面的渲染拖到秒级卡死。
const PAGE_SIZE = 120
const page = ref(1)
const pagedItems = computed(() =>
  filteredItems.value.slice((page.value - 1) * PAGE_SIZE, page.value * PAGE_SIZE),
)
const editingNote = ref<PoolItemPayload | null>(null)
const { account: noteOwner, entries: personal, failed: noteError, reload: retryNotes } = usePersonalGames(
  () => pagedItems.value.map(item => item.appid), () => filterAccount.value === 'all' ? undefined : filterAccount.value,
)
const crawl = useCrawlStatusStore()
const patterns = ref<Awaited<ReturnType<typeof gamesApi.discountPatterns>>>({})
watch([pagedItems, () => crawl.dataEpoch], async ([games], _, cleanup) => {
  patterns.value = {}
  if (!games.length) return
  const ctrl = new AbortController()
  cleanup(() => ctrl.abort())
  const result = await gamesApi.discountPatterns(games.map(g => g.appid), ctrl.signal).catch(() => ({}))
  if (!ctrl.signal.aborted) patterns.value = result
})
// 搜索词/类别或账户筛选或数据集替换后回第一页，防旧页码悬空
watch([search, filterKind, filterAccount, items], () => {
  page.value = 1
})

/** 展示名：昵称优先，备注名兜底，最后平台编号 */
function acctName(a: TrackedAccount): string {
  if (a.platform === 'community') {
    return a.personaName || a.label || a.externalId || a.steamid.replace(/^ext:/, '')
  }
  return a.personaName || a.label || a.friendCode || friendCodeOrRaw(a.steamid)
}

/** 第二行辅助编码：展示名已是编码时不重复 */
function acctCode(a: TrackedAccount): string {
  if (a.platform === 'community') {
    const code = a.externalId || a.steamid.replace(/^ext:/, '')
    return acctName(a) === code ? '' : t('pool.account.communityId', { code })
  }
  const code = a.friendCode || friendCodeOrRaw(a.steamid)
  return acctName(a) === code ? '' : t('pool.account.friendCode', { code })
}

function platformLabel(platform?: string): string {
  return platform === 'community'
    ? wishlistPluginLabel.value
    : t('pool.account.platformSteam')
}

/** 账户表列定义（HlTable：声明式列 + 插槽渲染） */
const accountCols = computed<HlTableColumn[]>(() => [
  { key: 'account', label: t('pool.account.colAccount') },
  { key: 'itemCount', label: t('pool.account.colItemCount'), numeric: true },
  { key: 'lastSync', label: t('pool.account.colLastSync') },
  { key: 'actions', label: t('pool.account.colActions') },
])

/** HlTable 的行数据：接口字段渲染期组装（切语言时表头随 computed 重算） */
const accountRows = computed(() =>
  accounts.value.map((a) => ({
    account: a,
    itemCount: a.itemCount,
    lastSync: a.syncing ? t('pool.account.syncing') : a.lastSyncAt
      ? a.lastSyncAt.slice(0, 19).replace('T', ' ')
      : t('pool.account.neverSynced'),
    actions: a,
  })),
)

const userPicker = ref(false)
const searching = ref(false)
const matches = ref<CommunityUser[]>([])
const communityQuery = computed(() => {
  if (newPlatform.value !== 'community') return ''
  const raw = newSteamid.value.trim()
  if (/^\d+$/.test(raw)) return ''
  if (!/[/?]/.test(raw)) return raw
  const params = new URLSearchParams(raw.replaceAll('\\&', '&').split('?')[1]?.split('#')[0] ?? '')
  return params.get('search_type') === 'user' ? params.get('q')?.trim() || '' : ''
})

const searchByName = computed(
  () => newPlatform.value === 'community' && (!newSteamid.value.trim() || Boolean(communityQuery.value)),
)

function alreadyBound(id: string): boolean {
  return accounts.value.some((a) => a.platform === 'community' && a.externalId === id)
}

async function submitAccount(event: Event) {
  if ((event instanceof KeyboardEvent && event.isComposing) || binding.value || searching.value) return
  if (unavailable.value) return
  const query = communityQuery.value
  if (!query) return add(newSteamid.value.trim())
  searching.value = true
  try {
    const users = await searchCommunityUsers(query)
    if (!users || communityQuery.value !== query) return
    matches.value = users
    userPicker.value = true
  } catch (e) {
    message.error(errorText(e))
  } finally {
    searching.value = false
  }
}

// ─── 人机验证（昵称搜索被拦时）──────────────────────────────
// 验证页在本机独立端口、与界面不同源：只认它回传的消息；票据 10 分钟内复用。
const captchaProofTtlMs = 10 * 60 * 1000
const captchaPageReachable = ['127.0.0.1', 'localhost', '[::1]'].includes(window.location.hostname)
const captchaOpen = ref(false)
const captchaFailed = ref(false)
const captchaBase = ref('')
const captchaAttempt = ref(0)
const captchaFrame = ref<HTMLIFrameElement | null>(null)
let captchaProof: { ticket: string; randstr: string; until: number } | null = null
let captchaResolve: ((proof: { ticket: string; randstr: string } | null) => void) | null = null

function closeCaptcha(proof: { ticket: string; randstr: string } | null) {
  captchaOpen.value = false
  const resolve = captchaResolve
  captchaResolve = null
  resolve?.(proof)
}

function onCaptchaMessage(event: MessageEvent) {
  const data = event.data as { kind?: string; ticket?: unknown; randstr?: unknown } | null
  if (!captchaBase.value || event.source !== captchaFrame.value?.contentWindow) return
  if (event.origin !== new URL(captchaBase.value).origin) return
  if (data?.kind === 'passed' && typeof data.ticket === 'string' && typeof data.randstr === 'string') {
    closeCaptcha({ ticket: data.ticket, randstr: data.randstr })
  } else if (data?.kind === 'closed') {
    closeCaptcha(null)
  } else if (data?.kind === 'error') {
    captchaFailed.value = true
  }
}

watch(captchaOpen, (open) => {
  if (!open) closeCaptcha(null)
})

// 昵称搜索被人机验证拦下时弹验证小窗，点完带票据重搜；验证页只在本机打开的界面上可用。
async function searchCommunityUsers(query: string): Promise<CommunityUser[] | null> {
  type Proof = { ticket: string; randstr: string }
  const search = (proof?: Proof) => watchPoolApi.searchUsers(query, proof)
  try {
    return await search(captchaProof && captchaProof.until > Date.now() ? captchaProof : undefined)
  } catch (e) {
    if (!(e instanceof ApiError) || e.code !== 'captcha' || !captchaPageReachable) throw e
    captchaProof = null
    const proof = await new Promise<Proof | null>((resolve) => {
      captchaResolve = resolve
      captchaBase.value = `${e.captchaUrl}${e.captchaUrl.includes('?') ? '&' : '?'}lang=${locale === 'en' ? 'en' : 'zh-cn'}`
      captchaFailed.value = false
      captchaAttempt.value++
      captchaOpen.value = true
    })
    if (!proof) {
      message.info(t('pool.account.captchaCancelled'))
      return null
    }
    const users = await search(proof)
    captchaProof = { ...proof, until: Date.now() + captchaProofTtlMs }
    return users
  }
}

async function add(raw: string) {
  if (!raw || binding.value) return
  binding.value = true
  try {
    const res = await watchPoolApi.add(raw, newLabel.value.trim(), undefined, newPlatform.value)
    message.success(
      t('pool.account.bindSuccess', {
        code: res.friendCode || res.externalId || friendCodeOrRaw(res.steamid),
      }),
    )
    userPicker.value = false
    matches.value = []
    newSteamid.value = ''
    newLabel.value = ''
    await load()
  } catch (e) {
    message.error(errorText(e))
  } finally {
    binding.value = false
  }
}

function stopQrTimer() {
  if (qrPollTimer) {
    clearInterval(qrPollTimer)
    qrPollTimer = null
  }
  qrPollingInFlight = false
}

function cleanupQrSession(sendCancel: boolean) {
  stopQrTimer()
  const tok = qrToken.value
  qrToken.value = ''
  qrDataUrl.value = ''
  if (sendCancel && tok) {
    watchPoolApi.qrCancel(tok).catch(() => {})
  }
}

async function startQrSession() {
  cleanupQrSession(true)
  qrLoading.value = true
  qrError.value = ''
  qrState.value = 'wait'
  try {
    const res = await watchPoolApi.qrStart('community')
    if (!qrOpen.value) {
      watchPoolApi.qrCancel(res.token).catch(() => {})
      return
    }
    qrToken.value = res.token
    qrDataUrl.value = res.qrDataUrl
    qrPollTimer = setInterval(pollQrSession, 2000)
  } catch (e) {
    qrError.value = errorText(e)
  } finally {
    qrLoading.value = false
  }
}

async function pollQrSession() {
  const tok = qrToken.value
  if (!tok || !qrOpen.value || qrPollingInFlight) return
  qrPollingInFlight = true
  try {
    const res = await watchPoolApi.qrState(tok)
    if (qrToken.value !== tok || !qrOpen.value) return
    if (res.state === 'ok') {
      cleanupQrSession(false)
      qrOpen.value = false
      const displayName = res.personaName || res.externalId || res.steamid || ''
      message.success(t('pool.account.qrSuccess', { name: displayName }))
      await load()
    } else if (res.state === 'expired') {
      cleanupQrSession(false)
      qrState.value = 'expired'
    } else if (res.state === 'ready') {
      qrState.value = 'ready'
    } else {
      qrState.value = 'wait'
    }
  } catch (e) {
    qrError.value = errorText(e)
    stopQrTimer()
  } finally {
    qrPollingInFlight = false
  }
}

function openQrDialog() {
  if (!localPlugins.hasWishlistPlugin) return
  qrOpen.value = true
  void startQrSession()
}

watch(qrOpen, (open) => {
  if (!open) {
    cleanupQrSession(true)
  }
})

onBeforeUnmount(() => {
  window.removeEventListener('message', onCaptchaMessage)
  cleanupQrSession(true)
})

async function sync(account: TrackedAccount) {
  if (syncingIds.value.has(account.steamid) || account.syncing) return
  syncingIds.value.add(account.steamid)
  const finish = message.loading(t('pool.account.working', { name: acctName(account) }))
  try {
    const res = await watchPoolApi.sync(account.steamid)
    if (res.added > 0) {
      // 是否自动开爬决定整句（两条独立词条，不在组件侧拼分句）
      message.success(
        res.crawlTriggered
          ? t('pool.account.syncAddedCrawling', { n: res.added })
          : t('pool.account.syncAdded', { n: res.added }),
      )
    } else {
      message.info(t('pool.account.syncNoNew', { n: res.wishlistCount }))
    }
    await load()
  } catch (e) {
    message.error(errorText(e))
  } finally {
    finish()
    syncingIds.value.delete(account.steamid)
  }
}

async function remove(account: TrackedAccount) {
  try {
    await watchPoolApi.remove(account.steamid)
    message.success(t('pool.account.unbindSuccess'))
    await load()
  } catch (e) {
    message.error(errorText(e))
  }
}

const batchSize = 500
const addOpen = ref(false)

function openFromRoute() {
  if (route.path !== '/pool') return
  if (route.query.add === '1') addOpen.value = true
  else if (route.query.rules === '1') discoveryOpen.value = true
  else return
  void router.replace({ query: { ...route.query, add: undefined, rules: undefined }, hash: route.hash })
}
onMounted(openFromRoute)
watch([() => route.query.add, () => route.query.rules], openFromRoute)

const addText = ref('')
const adding = ref(false)
/** 文件导入来源（文件名）：非空时提交携带并登记预设池；手动编辑文本即清除 */
const addSource = ref('')
const fileInput = ref<HTMLInputElement | null>(null)
const addPreview = computed(() => parseFavoritesRefs(addText.value))

function pickFile() {
  fileInput.value?.click()
}

async function onPickFile(ev: Event) {
  const input = ev.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = '' // 复位：允许连续两次选择同一文件
  if (!file) return
  try {
    addText.value = await file.text()
    addSource.value = file.name
  } catch (e) {
    message.error(errorText(e))
  }
}

async function submitAdd() {
  const { appids, invalid } = addPreview.value
  if (!appids.length) {
    message.warning(t('pool.items.addNoValid'))
    return
  }
  if (adding.value) return
  adding.value = true
  const progress = message.progress(t('pool.items.adding', { done: 0, total: appids.length }))
  try {
    let added = 0
    let restored = 0
    let exists = 0
    let failed = invalid.length
    for (let i = 0; i < appids.length; i += batchSize) {
      if (i) progress.update(t('pool.items.adding', { done: i, total: appids.length }))
      const r = await watchPoolApi.addItems(
        appids.slice(i, i + batchSize),
        addSource.value || undefined,
      )
      added += r.added ?? 0
      restored += r.restored ?? 0
      exists += r.exists ?? 0
      failed += r.fail ?? 0
    }
    message.success(t('pool.items.addResult', { added, restored, exists, invalid: failed }))
    addOpen.value = false
    addText.value = ''
    addSource.value = ''
    await load()
  } catch (e) {
    message.error(errorText(e))
  } finally {
    progress.close()
    adding.value = false
  }
}

// ─── 监控池管理：管理模式（多选批量移除）───────────────────

const manageMode = ref(false)
const selected = ref<Set<number>>(new Set())
const removing = ref(false)

const selectedItemsCount = computed(() => selected.value.size)
const pageSelectedCount = computed(
  () => pagedItems.value.filter((it) => selected.value.has(it.appid)).length,
)
const allPageSelected = computed(
  () => pagedItems.value.length > 0 && pageSelectedCount.value === pagedItems.value.length,
)

function toggleManage() {
  manageMode.value = !manageMode.value
  if (!manageMode.value) selected.value = new Set()
}

function toggleSelect(appid: number) {
  const next = new Set(selected.value)
  if (next.has(appid)) next.delete(appid)
  else next.add(appid)
  selected.value = next
}

function toggleSelectPage() {
  const next = new Set(selected.value)
  if (allPageSelected.value) {
    for (const it of pagedItems.value) next.delete(it.appid)
  } else {
    for (const it of pagedItems.value) next.add(it.appid)
  }
  selected.value = next
}

/** 条目点击：管理模式下切换选中，否则跳转价格详情 */
function onItemClick(it: PoolItemPayload) {
  if (manageMode.value) toggleSelect(it.appid)
  else router.push(`/game/${it.appid}`)
}

async function removeSelected() {
  const ids = [...selected.value]
  if (!ids.length || removing.value) return
  removing.value = true
  const progress = message.progress(t('pool.items.removing', { done: 0, total: ids.length }))
  try {
    let removed = 0
    for (let i = 0; i < ids.length; i += batchSize) {
      if (i) progress.update(t('pool.items.removing', { done: i, total: ids.length }))
      const r = await watchPoolApi.removeItems(ids.slice(i, i + batchSize))
      removed += r.removed ?? 0
    }
    message.success(t('pool.items.removeResult', { n: removed }))
    selected.value = new Set()
    await load()
  } catch (e) {
    message.error(errorText(e))
  } finally {
    progress.close()
    removing.value = false
  }
}

// ─── 监控地区（自任务页迁入：爬取区服的圈定）────────────────

/** 区服列表（服务端下发，含 enabled 状态）；null = 全部启用 */
const availableRegions = computed(() => regionsStore.list)
const enabledRegions = ref<string[] | null>(null)
const savingRegions = ref(false)
const regionsExpanded = ref(false)

const LOW_PRICE_CODES = new Set(['cn', 'ru', 'kz', 'ua', 'tr'])

const selectedRegionObjects = computed(() => {
  if (enabledRegions.value === null) return availableRegions.value
  const set = new Set(enabledRegions.value)
  return availableRegions.value.filter((r) => set.has(r.code))
})

function selectLowPricePreset() {
  const picked = availableRegions.value
    .filter((r) => LOW_PRICE_CODES.has(r.code.toLowerCase()))
    .map((r) => r.code)
  if (picked.length) enabledRegions.value = picked
}

/** 地区搜索：区名（含服务端下发的中文全名）/ 代码 / 币种，大小写不敏感 */
const regionSearch = ref('')
const filteredRegions = computed(() => {
  const q = regionSearch.value.trim().toLowerCase()
  if (!q) return availableRegions.value
  return availableRegions.value.filter(
    (r) =>
      r.name.toLowerCase().includes(q) ||
      r.code.toLowerCase().includes(q) ||
      r.currency.toLowerCase().includes(q),
  )
})

const selectedCount = computed(() =>
  enabledRegions.value === null
    ? availableRegions.value.length
    : enabledRegions.value.length,
)

function isSelected(code: string) {
  return allSelected.value || enabledRegions.value?.includes(code) === true
}

function toggleRegion(code: string) {
  if (enabledRegions.value === null) {
    enabledRegions.value = availableRegions.value
      .map((r) => r.code)
      .filter((c) => c !== code)
    return
  }
  const set = new Set(enabledRegions.value)
  if (set.has(code)) {
    set.delete(code)
  } else {
    set.add(code)
  }
  enabledRegions.value = [...set]
}

const allSelected = computed(
  () =>
    enabledRegions.value === null ||
    (enabledRegions.value.length === availableRegions.value.length &&
      availableRegions.value.length > 0),
)

function selectAll() {
  enabledRegions.value = null
}

function clearAll() {
  enabledRegions.value = []
}

async function saveRegions() {
  savingRegions.value = true
  try {
    await regionsStore.setEnabled(enabledRegions.value)
    message.success(
      enabledRegions.value !== null && enabledRegions.value.length === 0
        ? t('pool.regions.savedNone')
        : t('pool.regions.savedStrict'),
    )
  } catch (e) {
    message.error(errorText(e))
  } finally {
    savingRegions.value = false
  }
}

// ─── 关注分组（按获得方式归类 + 分享导入）────────────────────

const groups = ref<PoolGroupSummary[]>([])
const shareIdentity = ref<PoolShareIdentity | null>(null)
const groupsLoading = ref(false)

const GROUP_KIND_KEYS: Record<PoolGroupKind, MessageKey> = {
  sniff: 'pool.groups.kind.sniff',
  bundle: 'pool.groups.kind.bundle',
  shared: 'pool.groups.kind.shared',
  custom: 'pool.groups.kind.custom',
}

const GROUP_DESC_KEYS: Record<PoolGroupKind, MessageKey> = {
  sniff: 'pool.groups.desc.sniff',
  bundle: 'pool.groups.desc.bundle',
  shared: 'pool.groups.desc.shared',
  custom: 'pool.groups.desc.custom',
}

const GROUP_ICONS: Record<PoolGroupKind, IconName> = {
  sniff: 'zap',
  bundle: 'package',
  shared: 'user',
  custom: 'layers',
}

function formatGroupTime(iso?: string | null): string {
  return iso ? iso.slice(0, 19).replace('T', ' ') : ''
}

function groupDesc(g: PoolGroupSummary): string {
  return t(GROUP_DESC_KEYS[g.kind])
}

async function loadGroups() {
  groupsLoading.value = true
  try {
    const res = await watchPoolApi.groups()
    groups.value = res.groups
    shareIdentity.value = res.identity
  } catch (e) {
    message.error(errorText(e))
  } finally {
    groupsLoading.value = false
  }
}

// 分组游戏清单弹窗
const GROUP_DETAIL_PAGE_SIZE = 48
const groupDetailOpen = ref(false)
const groupDetail = ref<PoolGroupDetail | null>(null)
const groupDetailLoading = ref(false)
const groupDetailSearch = ref('')
const groupBuying = ref(false)
const groupMatches = useGameMatches(groupDetailSearch)
const groupDetailPage = ref(1)

const filteredGroupGames = computed(() => {
  const list = groupDetail.value?.games ?? []
  const q = groupDetailSearch.value.trim().toLowerCase()
  if (!q) return list
  return list.filter(
    (g) =>
      groupMatches.value.has(g.appid) ||
      (g.name || '').toLowerCase().includes(q) ||
      (g.nameEn || '').toLowerCase().includes(q) ||
      String(g.appid).includes(q),
  )
})
const pagedGroupGames = computed(() =>
  filteredGroupGames.value.slice(
    (groupDetailPage.value - 1) * GROUP_DETAIL_PAGE_SIZE,
    groupDetailPage.value * GROUP_DETAIL_PAGE_SIZE,
  ),
)
watch([groupDetailSearch, groupDetail], () => {
  groupDetailPage.value = 1
})

/** 史低徽章档位：1 新史低 / 2 平史低 / 3 非史低 / 4 史低态缺失（无状态文字）/ 0 无折扣（沿用游戏卡口径） */
function groupGameLowTier(g: PoolGroupGame): number {
  return resolvePromoTier(g.discount ?? 0, g.hlFlag ?? 0, g.historyLowState)
}

function groupHasSeed(games: PoolGroupGame[]): boolean {
  return games.some((g) => (g.historyLowFen ?? 0) > 0)
}

watch([groups, () => route.query.group], ([list, id]) => {
  if (!id || !list.length) return
  const group = list.find(g => String(g.id) === id)
  if (group) void openGroupDetail(group)
  void router.replace({ query: { ...route.query, group: undefined }, hash: route.hash })
})
async function openGroupDetail(g: PoolGroupSummary) {
  groupDetailOpen.value = true
  groupDetail.value = null
  groupBuying.value = false
  groupDetailSearch.value = ''
  groupDetailPage.value = 1
  groupDetailLoading.value = true
  try {
    groupDetail.value = await watchPoolApi.group(g.id)
  } catch (e) {
    message.error(errorText(e))
    groupDetailOpen.value = false
  } finally {
    groupDetailLoading.value = false
  }
}

function openGroupGame(appid: number) {
  groupDetailOpen.value = false
  router.push(`/game/${appid}`)
}

// 分享分组弹窗（与榜单长图工作台共用 GroupShareDialog，支持自定义分组显示名）
const shareOpen = ref(false)
const shareGroupTarget = ref<PoolGroupSummary | null>(null)

function openShareDialog(g: PoolGroupSummary) {
  shareGroupTarget.value = g
  shareOpen.value = true
}

function onShareIdentityUpdated(name: string, id: string) {
  shareIdentity.value = shareIdentity.value
    ? { ...shareIdentity.value, sharerId: id || shareIdentity.value.sharerId, name, customName: name }
    : { sharerId: id, name, defaultName: name, customName: name }
}

function openGroupInWorkbench(g: PoolGroupSummary) {
  void router.push({ path: '/toolbox', query: { s: 'poster', group: g.id } })
}

// 导入分享弹窗
const importOpen = ref(false)
const importText = ref('')
const importFileName = ref('')
const importFileInput = ref<HTMLInputElement | null>(null)
const importPreviewing = ref(false)
const importPreviewData = ref<PoolImportPreview | null>(null)
const importGroupName = ref('')
const importApplyNames = ref(true)
const importing = ref(false)

function openImportDialog() {
  importText.value = ''
  importFileName.value = ''
  importPreviewData.value = null
  importGroupName.value = ''
  importApplyNames.value = true
  importOpen.value = true
}

async function onPickImportFile(ev: Event) {
  const input = ev.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = ''
  if (!file) return
  try {
    importText.value = await file.text()
    importFileName.value = file.name
    importPreviewData.value = null
  } catch (e) {
    message.error(errorText(e))
  }
}

async function previewImport() {
  const payload = importText.value.trim()
  if (!payload) {
    message.warning(t('pool.groups.importInvalid'))
    return
  }
  importPreviewing.value = true
  try {
    const res = await watchPoolApi.previewGroupImport(payload)
    importPreviewData.value = res
    importGroupName.value = res.groupName
  } catch (e) {
    importPreviewData.value = null
    message.error(errorText(e))
  } finally {
    importPreviewing.value = false
  }
}

async function submitImport() {
  const payload = importText.value.trim()
  if (!payload || !importPreviewData.value || importing.value) return
  importing.value = true
  try {
    const res = await watchPoolApi.importGroup(payload, importGroupName.value.trim(), importApplyNames.value)
    message.success(
      t('pool.groups.importDone', {
        name: res.groupName,
        n: res.gameCount,
        added: res.added + res.restored,
        renamed: res.namesApplied,
      }),
    )
    importOpen.value = false
    await Promise.all([loadGroups(), load()])
  } catch (e) {
    message.error(errorText(e))
  } finally {
    importing.value = false
  }
}

// 重命名与移除分享分组
const renameOpen = ref(false)
const renameTarget = ref<PoolGroupSummary | null>(null)
const renameValue = ref('')
const renaming = ref(false)

function openRenameDialog(g: PoolGroupSummary) {
  renameTarget.value = g
  renameValue.value = g.name
  renameOpen.value = true
}

async function submitRename() {
  const g = renameTarget.value
  if (!g || renaming.value) return
  const name = renameValue.value.trim()
  if (!name) {
    message.warning(t('pool.groups.renameEmpty'))
    return
  }
  renaming.value = true
  try {
    await watchPoolApi.renameGroup(g.id, name)
    message.success(t('pool.groups.renameDone'))
    renameOpen.value = false
    await loadGroups()
  } catch (e) {
    message.error(errorText(e))
  } finally {
    renaming.value = false
  }
}

async function removeGroup(g: PoolGroupSummary) {
  try {
    await watchPoolApi.deleteGroup(g.id)
    message.success(t('pool.groups.removeDone'))
    if (groupDetail.value?.id === g.id) groupDetailOpen.value = false
    await Promise.all([loadGroups(), load()])
  } catch (e) {
    message.error(errorText(e))
  }
}

// 新建自建分组与分组编辑器
const createGroupOpen = ref(false)
const newGroupName = ref('')
const createNameMissing = ref(false)
const creatingGroup = ref(false)
const groupEditorOpen = ref(false)
const groupEditorTarget = ref<PoolGroupSummary | null>(null)

function openCreateDialog() {
  newGroupName.value = ''
  createNameMissing.value = false
  createGroupOpen.value = true
}

function openGroupEditor(g: PoolGroupSummary) {
  groupEditorTarget.value = g
  groupEditorOpen.value = true
}

async function submitCreateGroup() {
  const name = newGroupName.value.trim()
  if (!name) {
    createNameMissing.value = true
    message.warning(t('pool.groups.createEmpty'))
    return
  }
  if (creatingGroup.value) return
  creatingGroup.value = true
  try {
    const res = await watchPoolApi.createGroup(name)
    message.success(t('pool.groups.createDone', { name: res.name }))
    createGroupOpen.value = false
    openGroupEditor({ ...res, system: false, count: res.added ?? 0 })
    await loadGroups()
  } catch (e) {
    message.error(errorText(e))
  } finally {
    creatingGroup.value = false
  }
}

async function onGroupEditorChanged() {
  await Promise.all([loadGroups(), load()])
}

onMounted(async () => {
  window.addEventListener('message', onCaptchaMessage)
  void localPlugins.ensureLoaded()
  load()
  void loadGroups()
  // 区服启用集随列表下发（store 启动时已 load 过一次，这里刷新拿 enabled 现值）
  await regionsStore.load(true)
  enabledRegions.value = regionsStore.list.every((r) => r.enabled)
    ? null
    : regionsStore.list.filter((r) => r.enabled).map((r) => r.code)
})
</script>

<template>
  <section class="pool-page">
    <!-- Steam 账户（监控池数据源） -->
    <div class="card section-card" data-section="pool.section.steamAccount">
      <div class="section-title">{{ t('pool.section.steamAccount') }}</div>
      <div class="section-desc">
        {{ t(localPlugins.hasWishlistPlugin ? 'pool.account.desc' : 'pool.account.descSteamOnly') }}
      </div>

      <div class="add-row">
        <HlSelect
          v-if="platformOptions.length > 1"
          v-model="newPlatform"
          :options="platformOptions"
          class="add-row__platform"
        />
        <HlInput
          v-model="newSteamid"
          :placeholder="newPlatform === 'community' ? t('pool.account.communityPlaceholder') : t('pool.account.steamidPlaceholder')"
          class="add-row__input"
          @keydown.enter="submitAccount"
        />
        <HlInput
          v-model="newLabel"
          :placeholder="t('pool.account.labelPlaceholder')"
          class="add-row__label"
          @keydown.enter="submitAccount"
        />
        <HlButton variant="primary" size="sm" :loading="binding || searching" :disabled="!newSteamid.trim() || unavailable" @click="submitAccount">
          <HlIcon v-if="!binding && !searching" :name="searchByName ? 'search' : 'plus'" :size="14" />
          {{ searchByName ? t('pool.account.searchUsers') : t('pool.account.bind') }}
        </HlButton>
        <HlButton
          v-if="localPlugins.hasWishlistPlugin && newPlatform === 'community' && !unavailable && provider?.supportsQR !== false"
          variant="ghost"
          size="sm"
          @click="openQrDialog"
        >
          <HlIcon name="smartphone" :size="14" />
          {{ t('pool.account.qrBind') }}
        </HlButton>
      </div>

      <div v-if="unavailable" class="section-desc" role="status">
        {{ t('pool.account.missingProvider') }}
        <HlButton size="sm" variant="text" @click="checkProvider">{{ t('common.retry') }}</HlButton>
      </div>
      <div v-else-if="newPlatform === 'community' && provider?.supportsQR === false" class="section-desc" role="status">{{ t('pool.account.noQr') }}</div>
      <HlSkeleton v-if="loading" variant="text" :rows="1" avatar :count="4" />
      <template v-else>
        <HlTable :columns="accountCols" :rows="accountRows">
          <template #account="{ row }">
            <div class="acct-row">
              <HlAvatar :src="row.account.avatarUrl || ''" :name="acctName(row.account)" size="sm" />
              <div class="acct-main">
                <div class="acct-name">
                  {{ acctName(row.account) }}
                  <span
                    class="acct-platform"
                    :class="{ 'acct-platform--community': row.account.platform === 'community' }"
                  >
                    {{ platformLabel(row.account.platform) }}
                  </span>
                  <span v-if="row.account.kinds?.wishlist" class="acct-kind">{{ t('pool.account.kindWishlist') }}</span>
                  <span v-if="row.account.kinds?.owned" class="acct-kind acct-kind--owned">{{ t('pool.account.kindOwned') }}</span>
                  <span v-if="row.account.hasAuth" class="acct-kind acct-kind--auth">{{ t('pool.account.kindQrAuth') }}</span>
                </div>
                <div class="acct-code">
                  {{ acctCode(row.account) }}<template v-if="row.account.label && row.account.label !== acctName(row.account)"> · {{ row.account.label }}</template>
                </div>
              </div>
            </div>
          </template>
          <template #lastSync="{ row }">
            <span class="acct-sync">{{ row.lastSync }}</span>
          </template>
          <template #actions="{ row }">
            <div class="acct-actions">
              <HlButton
                variant="primary"
                size="sm"
                :loading="row.account.syncing || syncingIds.has(row.account.steamid)"
                @click="sync(row.account)"
              >
                {{ t('pool.account.sync') }}
              </HlButton>
              <HlPopconfirm
                :text="t('pool.account.unbindConfirm', { name: acctName(row.account) })"
                :confirm-label="t('common.confirm')"
                :cancel-label="t('common.cancel')"
                @confirm="remove(row.account)"
              >
                <HlButton variant="danger" size="sm" :title="t('pool.account.unbind')">
                  <HlIcon name="delete" :size="14" />
                </HlButton>
              </HlPopconfirm>
            </div>
          </template>
        </HlTable>
        <HlEmpty
          v-if="!accounts.length"
          icon=""
          :text="t(localPlugins.hasWishlistPlugin ? 'pool.accounts.empty' : 'pool.accounts.emptySteamOnly')"
        />
      </template>
    </div>

    <!-- 监控地区（自任务页迁入） -->
    <div class="card section-card" data-section="pool.section.regions">
      <div class="section-card__header">
        <div>
          <div class="section-title">{{ t('pool.section.regions') }}</div>
          <div class="section-desc">
            {{ t('pool.regions.desc') }}
          </div>
        </div>
        <div class="region-actions">
          <span class="tag tag--accent">{{
            t('pool.regions.selected', { n: selectedCount, total: availableRegions.length })
          }}</span>
          <HlButton size="sm" @click="selectLowPricePreset">{{ t('pool.regions.lowPricePreset') }}</HlButton>
          <HlButton size="sm" @click="regionsExpanded = !regionsExpanded">
            {{ regionsExpanded ? t('pool.regions.collapse') : t('pool.regions.expand', { n: availableRegions.length }) }}
          </HlButton>
          <template v-if="regionsExpanded">
            <HlButton size="sm" @click="selectAll">{{ t('common.selectAll') }}</HlButton>
            <HlButton size="sm" @click="clearAll">{{ t('common.clear') }}</HlButton>
          </template>
          <HlButton variant="primary" size="sm" :loading="savingRegions" @click="saveRegions">
            <HlIcon v-if="!savingRegions" name="check" :size="14" />
            {{ t('common.save') }}
          </HlButton>
        </div>
      </div>

      <div v-if="!regionsExpanded && !regionSearch.trim()" class="region-summary">
        <span v-if="allSelected" class="tag">{{ t('pool.regions.allSelectedSummary', { n: availableRegions.length }) }}</span>
        <span v-else-if="selectedRegionObjects.length === 0" class="region-summary__empty">{{ t('pool.regions.noneSelectedSummary') }}</span>
        <template v-else>
          <span v-for="r in selectedRegionObjects.slice(0, 12)" :key="r.code" class="tag region-summary__pill">
            <RegionFlag :code="r.code" />
            {{ r.code.toUpperCase() }}
          </span>
          <span v-if="selectedRegionObjects.length > 12" class="tag">+{{ selectedRegionObjects.length - 12 }}</span>
        </template>
      </div>

      <template v-else>
        <!-- 地区搜索（与监控条目搜索同款交互） -->
        <div class="region-search">
          <HlInput
            v-model="regionSearch"
            :placeholder="t('pool.regions.searchPlaceholder')"
            prefix-icon="search"
            class="region-search__input"
          />
        </div>

        <div v-if="filteredRegions.length" class="region-grid">
          <button
            v-for="region in filteredRegions"
            :key="region.code"
            class="region-item"
            :class="{ 'is-active': isSelected(region.code) }"
            @click="toggleRegion(region.code)"
          >
            <span class="region-item__text">
              <RegionFlag :code="region.code" />
              <span class="region-item__meta">{{ region.code.toUpperCase() }} · {{ region.currency }}</span>
            </span>
            <span class="region-item__check">
              <HlIcon v-if="isSelected(region.code)" name="check" :size="12" />
            </span>
          </button>
        </div>
        <HlEmpty
          v-else
          icon=""
          :text="t('pool.regions.noMatch')"
        />
      </template>
    </div>

    <!-- 关注分组（按获得方式归类 + 分享导入） -->
    <div class="card section-card" data-section="pool.section.groups">
      <div class="section-card__header">
        <div>
          <div class="section-title">{{ t('pool.section.groups') }}</div>
          <div class="section-desc">{{ t('pool.groups.desc') }}</div>
        </div>
        <div class="header-actions">
          <HlButton variant="primary" size="sm" @click="openCreateDialog">
            <HlIcon name="plus" :size="14" />
            {{ t('pool.groups.new') }}
          </HlButton>
          <HlButton size="sm" @click="openImportDialog">
            <HlIcon name="upload" :size="14" />
            {{ t('pool.groups.import') }}
          </HlButton>
        </div>
      </div>

      <HlSkeleton v-if="groupsLoading && !groups.length" variant="text" :rows="1" :count="3" />
      <div v-else class="group-list">
        <div v-for="g in groups" :key="g.id" class="group-card">
          <div class="group-card__main">
            <span class="group-card__icon" :class="`group-card__icon--${g.kind}`">
              <HlIcon :name="GROUP_ICONS[g.kind]" :size="16" />
            </span>
            <div class="group-card__text">
              <div class="group-card__name-row">
                <span class="group-card__name">{{ g.name }}</span>
                <span v-if="g.kind === 'shared' || g.kind === 'custom'" class="tag">{{ t(GROUP_KIND_KEYS[g.kind]) }}</span>
                <span v-if="g.kind === 'shared' && g.verified" class="group-card__verified">
                  <HlIcon name="check-circle" :size="12" />
                  {{ t('pool.groups.detail.verified') }}
                </span>
              </div>
              <div class="group-card__meta">
                {{ groupDesc(g) }}
                <template v-if="g.kind === 'shared' && (g.sharerId || g.sharerName)">
                  · {{ t('pool.groups.sharerLine', { name: g.sharerName || '—', id: g.sharerId || '—' }) }}
                </template>
                <span v-if="g.updatedAt">&nbsp;· {{ t('pool.groups.detail.updatedAt', { time: formatGroupTime(g.updatedAt) }) }}</span>
              </div>
            </div>
          </div>
          <div class="group-card__actions">
            <HlButton
              size="sm"
              :disabled="!g.count && g.kind !== 'custom'"
              :title="t('pool.groups.openWorkbench')"
              @click="openGroupInWorkbench(g)"
            >
              <HlIcon name="sliders" :size="14" />
            </HlButton>
            <HlButton
              size="sm"
              variant="text"
              :disabled="!g.count"
              :title="t('pool.groups.share')"
              @click="openShareDialog(g)"
            >
              <HlIcon name="share" :size="14" />
            </HlButton>
            <template v-if="!g.system">
              <HlButton size="sm" variant="text" :title="t('pool.groups.rename')" @click="openRenameDialog(g)">
                <HlIcon name="edit" :size="14" />
              </HlButton>
              <HlPopconfirm
                :text="g.kind === 'custom'
                  ? t('pool.groups.removeConfirmCustom', { name: g.name })
                  : t('pool.groups.removeConfirm', { name: g.name })"
                :confirm-label="t('common.confirm')"
                :cancel-label="t('common.cancel')"
                @confirm="removeGroup(g)"
              >
                <HlButton size="sm" variant="text" :title="t('pool.groups.remove')">
                  <HlIcon name="delete" :size="14" />
                </HlButton>
              </HlPopconfirm>
            </template>
            <HlButton
              v-if="g.kind === 'custom'"
              size="sm"
              :variant="g.count ? 'text' : 'primary'"
              :title="t('pool.groups.editCount', { n: g.count })"
              @click="openGroupEditor(g)"
            >
              <HlIcon name="edit" :size="13" />
              {{ t('pool.groups.editCount', { n: g.count }) }}
            </HlButton>
            <HlButton v-if="g.kind !== 'custom' || g.count" size="sm" variant="primary" :title="t('pool.groups.view')" @click="openGroupDetail(g)">
              {{ g.kind === 'custom' ? t('pool.groups.view') : t('pool.groups.count', { n: g.count }) }}
              <HlIcon name="chevron-right" :size="14" />
            </HlButton>
          </div>
        </div>
      </div>
    </div>

    <!-- 监控条目（监控池管理：增删 + 批量操作） -->
    <div class="card section-card" data-section="pool.section.items">
      <div class="section-card__header">
        <div>
          <div class="section-title">{{ t('pool.section.items') }}</div>
          <div class="section-desc">
            <template v-if="search.trim() || filterKind !== 'all'">{{ t('pool.items.matchCount', { matched: filteredItems.length, total: items.length }) }}</template>
            <template v-else>{{ t('pool.items.totalHint', { total: items.length }) }}</template>
          </div>
        </div>
        <div class="header-actions">
          <HlInput
            v-model="search"
            :placeholder="t('pool.items.searchPlaceholder')"
            prefix-icon="search"
            class="pool-search"
          />
          <HlButton size="sm" @click="discoveryOpen = true">
            <HlIcon name="filter" :size="14" />
            {{ t('pool.discovery.open') }}
          </HlButton>
          <HlButton size="sm" @click="addOpen = true">
            <HlIcon name="plus" :size="14" />
            {{ t('pool.items.add') }}
          </HlButton>
          <HlButton
            size="sm"
            :variant="manageMode ? 'primary' : 'default'"
            @click="toggleManage"
          >
            <HlIcon name="edit" :size="14" />
            {{ manageMode ? t('pool.items.manageDone') : t('pool.items.manage') }}
          </HlButton>
          <HlButton size="sm" @click="router.push('/crawl')">
            <HlIcon name="play" :size="14" />
            {{ t('pool.items.crawlAll') }}
          </HlButton>
        </div>
      </div>

      <!-- 类别筛选：关注/愿望单（爬取第一优先级）与已购/榜单/手动（普通条目） -->
      <div class="kind-filter">
        <HlChip
          v-for="k in kindTabs"
          :key="k.id"
          shape="soft"
          :on="filterKind === k.id"
          @click="filterKind = k.id"
        >
          <HlIcon v-if="k.icon" :name="k.icon" :size="12" />
          {{ k.label }} · {{ k.count }}
        </HlChip>
      </div>

      <!-- 账户筛选：按已绑定的平台账号筛查条目 -->
      <div v-if="accounts.length" class="account-filter">
        <HlChip
          shape="soft"
          :on="filterAccount === 'all'"
          @click="filterAccount = 'all'"
        >
          <HlIcon name="user" :size="12" />
          {{ t('pool.items.filterAllAccounts') }} · {{ items.length }}
        </HlChip>
        <HlChip
          v-for="a in accountTabs"
          :key="a.id"
          shape="soft"
          :on="filterAccount === a.id"
          @click="filterAccount = a.id"
        >
          <HlIcon :name="a.icon" :size="12" />
          {{ a.label }} · {{ a.count }}
        </HlChip>
      </div>

      <!-- 管理模式操作条：多选 + 批量移除 -->
      <div v-if="manageMode" class="manage-bar">
        <span class="manage-bar__count">{{ t('pool.items.selected', { n: selectedItemsCount }) }}</span>
        <HlButton size="sm" @click="toggleSelectPage">
          {{ allPageSelected ? t('pool.items.unselectPage') : t('pool.items.selectPage') }}
        </HlButton>
        <HlButton size="sm" :disabled="!selectedItemsCount" @click="selected = new Set()">
          {{ t('pool.items.clearSelection') }}
        </HlButton>
        <HlPopconfirm
          :text="t('pool.items.removeConfirm', { n: selectedItemsCount })"
          :confirm-label="t('common.confirm')"
          :cancel-label="t('common.cancel')"
          @confirm="removeSelected"
        >
          <HlButton variant="danger" size="sm" :disabled="!selectedItemsCount" :loading="removing">
            <HlIcon name="delete" :size="14" />
            {{ t('pool.items.removeSelected') }}
          </HlButton>
        </HlPopconfirm>
        <span class="manage-bar__hint">{{ t('pool.items.manageHint') }}</span>
      </div>

      <!-- 加载态：骨架屏用卡片形态，与 .item-grid 的卡片网格同形 -->
      <HlSkeleton v-if="loading" variant="card" :count="8" />
      <!-- 有数据：网格 + 超一页才出的分页条 -->
      <template v-else-if="filteredItems.length">
        <GameNote v-if="editingNote" :appid="editingNote.appid" :scope="noteOwner" :initial="personal[editingNote.appid]?.note ?? ''"
          :title="t('library.notes.edit', { name: editingNote.name || editingNote.appid })" @close="editingNote = null" />
        <HlButton v-if="noteError" size="sm" @click="retryNotes">{{ t('library.notes.failed') }} · {{ t('common.retry') }}</HlButton>
        <div class="item-grid">
          <div v-for="item in pagedItems" :key="item.appid" class="item-entry">
          <HlTooltip
            :content="String(item.appid)"
            :align="tipAlign[item.appid] === 'end' ? 'end' : 'center'"
            :class="{ 'is-tip-start': tipAlign[item.appid] === 'start' }"
            rich
            :dark="false"
            @mouseenter="updateTipAlign(item.appid, $event)"
          >
            <button
              class="item-chip"
              :class="{ 'is-managed': manageMode, 'is-selected': manageMode && selected.has(item.appid) }"
              @click="onItemClick(item)"
            >
              <HlCheckbox
                v-if="manageMode"
                :model-value="selected.has(item.appid)"
                class="item-chip__check"
              />
              <HlIcon
                v-else
                :name="KIND_ICONS[itemKind(item)]"
                :size="12"
                class="item-chip__kind"
                :class="`item-chip__kind--${itemKind(item)}`"
              />
              <span class="item-chip__name">{{ item.name || item.appid }}</span>
            </button>
            <template #popper>
              <div class="item-tip">
                <div class="item-tip__head">
                  <HlImg
                    class="item-tip__cover"
                    :src="item.headerImage"
                    alt=""
                    loading="lazy"
                  >
                    <template #fallback>
                      <span class="item-tip__cover">🎮</span>
                    </template>
                  </HlImg>
                  <div class="item-tip__main">
                    <div class="item-tip__name">{{ item.name || t('pool.items.pendingName') }}</div>
                    <div class="item-tip__appid">{{ item.appid }}</div>
                    <div class="item-tip__kind">
                      <HlIcon :name="KIND_ICONS[itemKind(item)]" :size="11" />
                      {{ t(KIND_LABEL_KEYS[itemKind(item)]) }}
                    </div>
                  </div>
                </div>
                <DiscountPattern compact :pattern="patterns[item.appid]" />
                <div v-if="personal[item.appid]?.note" class="item-note-text">{{ personal[item.appid].note }}</div>
                <div v-if="itemAccountSources(item).length" class="item-tip__sources">
                  <div
                    v-for="src in itemAccountSources(item)"
                    :key="src.steamid"
                    class="item-tip__source-row"
                  >
                    <span class="item-tip__source-acct">
                      <HlIcon :name="src.icon" :size="11" />
                      {{ src.label }}
                    </span>
                    <span class="item-tip__source-time">{{ src.addedText }}</span>
                  </div>
                </div>
                <div v-else-if="item.addedAt" class="item-tip__sources">
                  <div class="item-tip__source-row">
                    <span class="item-tip__source-acct">{{ t('pool.items.tipAddedAt') }}</span>
                    <span class="item-tip__source-time">{{ formatTipTime(item.addedAt) }}</span>
                  </div>
                </div>
              </div>
            </template>
          </HlTooltip>
          <button v-if="!manageMode" class="item-note" :class="{ 'has-note': personal[item.appid]?.note }"
            :disabled="!personal[item.appid]" :title="t('library.notes.edit', { name: item.name || item.appid })"
            :aria-label="t('library.notes.edit', { name: item.name || item.appid })" @click="editingNote = item">
            <HlIcon name="edit" :size="14" />
          </button>
          </div>
        </div>
        <!-- 超过一页才出分页条；词条无需新增（纯页码） -->
        <HlPagination
          v-if="filteredItems.length > PAGE_SIZE"
          v-model="page"
          :total="filteredItems.length"
          :page-size="PAGE_SIZE"
          class="item-pagination"
        />
      </template>
      <!-- 空态分支：池为空 / 搜索无匹配 / 按账户或类别筛选无条目，同一个 HlEmpty -->
      <HlEmpty
        v-else
        icon=""
        :text="items.length ? (search.trim() ? t('pool.items.noMatch', { query: search.trim() }) : (filterAccount !== 'all' ? t('pool.items.noAccountMatch') : t('pool.items.noKindMatch'))) : t('pool.items.empty')"
      />
    </div>

    <!-- 添加监控条目对话框（单个 / 批量粘贴 / 导入文件；加入即入池必爬） -->
    <HlDialog v-model="addOpen" :title="t('pool.items.addTitle')" :width="560">
      <div class="add-panel__hint">{{ t('pool.items.addHint') }}</div>
      <HlTextarea
        v-model="addText"
        :rows="6"
        :placeholder="t('pool.items.addPlaceholder')"
        @input="addSource = ''"
      />
      <div class="add-panel__file">
        <!-- 原生 file input（浏览器/WebView2 系统文件框）；隐藏本体，按钮触发。
             说明不放悬停气泡：按钮贴对话框左缘，气泡再宽也会被内容区裁掉左半
             ——长说明走 addHint 常驻，气泡形态只留给短句。 -->
        <input
          ref="fileInput"
          type="file"
          accept=".json,.txt,application/json,text/plain"
          class="add-panel__file-input"
          @change="onPickFile"
        />
        <HlButton variant="text" size="sm" :disabled="adding" @click="pickFile">
          <HlIcon name="download" :size="14" />
          {{ t('pool.items.importFile') }}
        </HlButton>
        <span v-if="addSource" class="add-panel__file-src">
          {{ t('pool.items.importFileLoaded', { name: addSource }) }}
        </span>
      </div>
      <div class="add-panel__meta">
        <template v-if="addPreview.appids.length || addPreview.invalid.length">
          {{ t('crawl.import.detected', { n: addPreview.appids.length }) }}<span v-if="addPreview.invalid.length"> · {{ t('crawl.import.detectedInvalid', { n: addPreview.invalid.length }) }}</span>
        </template>
      </div>
      <template #footer>
        <div class="add-panel__foot">
          <HlButton variant="text" size="sm" :disabled="adding" @click="addOpen = false">
            {{ t('common.cancel') }}
          </HlButton>
          <HlButton variant="primary" size="sm" :loading="adding" @click="submitAdd">
            <HlIcon v-if="!adding" name="plus" :size="14" />
            {{ t('pool.items.addSubmit') }}
          </HlButton>
        </div>
      </template>
    </HlDialog>

    <HlDialog
      v-model="userPicker"
      :title="t('pool.account.userResults', { name: communityQuery })"
      :width="540"
    >
      <HlEmpty v-if="!matches.length" icon="" :text="t('pool.account.noUsers')" />
      <div v-else class="user-results">
        <div v-for="user in matches" :key="user.userId" class="acct-row user-result">
          <HlAvatar :src="user.avatar" :name="user.nickname" />
          <div class="acct-main">
            <div class="acct-name">
              <span class="user-result__name">{{ user.nickname }}</span>
              <span class="acct-kind">{{ t('pool.account.level', { n: user.level }) }}</span>
            </div>
            <div class="acct-code">
              {{ t('pool.account.communityId', { code: user.userId }) }}<template v-if="user.summary"> · {{ user.summary }}</template>
            </div>
          </div>
          <HlButton
            :variant="alreadyBound(user.userId) ? 'ghost' : 'primary'"
            size="sm"
            :disabled="binding || alreadyBound(user.userId)"
            @click="add(user.userId)"
          >
            {{ alreadyBound(user.userId) ? t('pool.account.bound') : t('pool.account.bind') }}
          </HlButton>
        </div>
      </div>
    </HlDialog>

    <HlDialog v-model="captchaOpen" :title="t('pool.account.captchaTitle')" :width="380" :mask-closable="false">
      <p class="captcha-dialog__desc">{{ t('pool.account.captchaDesc') }}</p>
      <div class="captcha-dialog__frame">
        <iframe
          v-if="!captchaFailed"
          ref="captchaFrame"
          :src="`${captchaBase}&r=${captchaAttempt}`"
          sandbox="allow-scripts allow-same-origin"
          :title="t('pool.account.captchaTitle')"
          class="captcha-dialog__page"
        />
        <div v-else class="captcha-dialog__fallback">
          <p class="captcha-dialog__err">{{ t('pool.account.captchaFailed') }}</p>
          <HlButton variant="primary" size="sm" autofocus @click="captchaFailed = false; captchaAttempt++">
            <HlIcon name="refresh" :size="14" />
            {{ t('common.retry') }}
          </HlButton>
        </div>
      </div>
    </HlDialog>

    <HlDialog v-model="qrOpen" :title="t('pool.account.qrTitle')" :width="400">
      <div class="qr-dialog">
        <p class="qr-dialog__desc">{{ t('pool.account.qrDesc') }}</p>
        <div class="qr-dialog__frame">
          <HlSpinner v-if="qrLoading" :size="28" />
          <img
            v-else-if="qrDataUrl && qrState !== 'expired' && !qrError"
            :src="qrDataUrl"
            :alt="t('pool.account.qrTitle')"
            class="qr-dialog__img"
          />
          <div v-else class="qr-dialog__fallback">
            <p class="qr-dialog__err">{{ qrError || t('pool.account.qrExpired') }}</p>
            <HlButton variant="primary" size="sm" autofocus @click="startQrSession">
              <HlIcon name="refresh" :size="14" />
              {{ t('pool.account.qrRefresh') }}
            </HlButton>
          </div>
        </div>
        <p class="qr-dialog__status" :class="{ 'is-ready': qrState === 'ready' }">
          <template v-if="qrError">{{ qrError }}</template>
          <template v-else-if="qrState === 'ready'">{{ t('pool.account.qrReady') }}</template>
          <template v-else-if="qrState === 'expired'">{{ t('pool.account.qrExpired') }}</template>
          <template v-else>{{ t('pool.account.qrWait') }}</template>
        </p>
      </div>
      <template #footer>
        <div class="add-panel__foot">
          <HlButton variant="text" size="sm" @click="qrOpen = false">
            {{ t('common.cancel') }}
          </HlButton>
        </div>
      </template>
    </HlDialog>

    <!-- 分组游戏清单弹窗（封面 / 游戏名 / AppID） -->
    <HlDialog
      v-model="groupDetailOpen"
      :title="groupDetail?.name || t('pool.section.groups')"
      :width="840"
    >
      <div class="group-detail">
        <div v-if="groupDetail" class="group-detail__meta">
          <span v-if="groupDetail.kind === 'shared'" class="tag">{{ t(GROUP_KIND_KEYS[groupDetail.kind]) }}</span>
          <span>{{ t('pool.groups.detail.count', { n: groupDetail.count }) }}</span>
          <span v-if="groupDetail.kind === 'shared'">
            {{ t('pool.groups.sharerLine', { name: groupDetail.sharerName || '—', id: groupDetail.sharerId || '—' }) }}
          </span>
          <span v-if="groupDetail.kind === 'shared' && groupDetail.verified" class="group-card__verified">
            <HlIcon name="check-circle" :size="12" />
            {{ t('pool.groups.detail.verified') }}
          </span>
          <span v-if="groupDetail.shareUpdatedAt">
            {{ t('pool.groups.shareUpdated', { time: formatGroupTime(groupDetail.shareUpdatedAt) }) }}
          </span>
          <span v-else-if="groupDetail.updatedAt">
            {{ t('pool.groups.detail.updatedAt', { time: formatGroupTime(groupDetail.updatedAt) }) }}
          </span>
          <span v-if="!groupBuying && groupDetail.kind === 'shared' && groupHasSeed(groupDetail.games)" class="group-detail__seed">
            {{ t('pool.groups.detail.seedHint') }}
          </span>
          <HlButton
            v-if="groupDetail.count"
            size="sm"
            :variant="groupBuying ? 'default' : 'primary'"
            :aria-pressed="groupBuying"
            @click="groupBuying = !groupBuying"
          >
            {{ t(groupBuying ? 'pool.buy.back' : 'pool.buy.open') }}
          </HlButton>
        </div>
        <HlInput
          v-model="groupDetailSearch"
          :placeholder="t('pool.groups.detail.searchPlaceholder')"
          prefix-icon="search"
        />
        <div v-if="groupDetailLoading" class="group-detail__loading">
          <HlSpinner :size="26" />
        </div>
        <KeepAlive v-if="groupDetail">
          <GroupShortlist
            v-if="groupBuying"
            :games="groupDetail.games"
            :filtered="filteredGroupGames"
            :page-size="GROUP_DETAIL_PAGE_SIZE"
          />
        </KeepAlive>
        <template v-if="!groupDetailLoading && !groupBuying && groupDetail && filteredGroupGames.length">
          <div class="group-games">
            <button
              v-for="game in pagedGroupGames"
              :key="game.appid"
              class="group-game"
              @click="openGroupGame(game.appid)"
            >
              <span class="group-game__cover">
                <HlImg :src="game.headerImage" :alt="game.name" loading="lazy">
                  <template #fallback>
                    <span class="group-game__fallback">🎮</span>
                  </template>
                </HlImg>
              </span>
              <span class="group-game__name" :title="game.name">{{ game.name }}</span>
              <span v-if="game.nameEn && game.nameEn.toLowerCase() !== game.name.toLowerCase()"
                class="group-game__en" :title="game.nameEn" lang="en">{{ game.nameEn }}</span>
              <span
                v-if="game.historyLowFen || groupGameLowTier(game) === 1 || groupGameLowTier(game) === 2"
                class="group-game__price"
              >
                <span v-if="game.historyLowFen" class="group-game__low">
                  {{ t('pool.groups.price.low', { price: formatCnyFen(game.historyLowFen) }) }}
                </span>
                <span v-if="game.historyLowDiscount" class="group-game__off">-{{ game.historyLowDiscount }}%</span>
                <span v-if="groupGameLowTier(game) === 1" class="group-game__badge is-new">
                  {{ t('pool.groups.price.newLow') }}
                </span>
                <span v-else-if="groupGameLowTier(game) === 2" class="group-game__badge is-same">
                  {{ t('pool.groups.price.sameLow') }}
                </span>
              </span>
              <span v-if="game.priceFen" class="group-game__price">
                <span class="group-game__now">
                  {{ t('pool.groups.price.now', { price: formatCnyFen(game.priceFen) }) }}
                </span>
                <span v-if="game.discount" class="group-game__off">-{{ game.discount }}%</span>
              </span>
              <span class="group-game__appid">{{ t('pool.groups.detail.appid', { id: game.appid }) }}</span>
            </button>
          </div>
          <HlPagination
            v-if="filteredGroupGames.length > GROUP_DETAIL_PAGE_SIZE"
            v-model="groupDetailPage"
            :total="filteredGroupGames.length"
            :page-size="GROUP_DETAIL_PAGE_SIZE"
            class="item-pagination"
          />
        </template>
        <div v-else-if="!groupBuying && groupDetail?.count && groupDetailSearch.trim()" class="group-detail__empty">
          {{ t('pool.groups.detail.matched', { matched: 0, total: groupDetail.count }) }} —— {{ t('pool.groups.detail.noMatch') }}
        </div>
        <HlEmpty v-else-if="!groupBuying && !groupDetailLoading" icon="" :text="t('pool.groups.detail.empty')" />
      </div>
    </HlDialog>

    <!-- 分享分组弹窗（与榜单长图共用组件） -->
    <GroupShareDialog
      v-model="shareOpen"
      :group-id="shareGroupTarget?.id"
      :default-group-name="shareGroupTarget?.name || ''"
      :default-sharer-name="shareIdentity?.name || ''"
      :sharer-id="shareIdentity?.sharerId || ''"
      @identity-updated="onShareIdentityUpdated"
    />

    <!-- 导入分组分享弹窗 -->
    <HlDialog v-model="importOpen" :title="t('pool.groups.importTitle')" :width="700">
      <div class="group-import">
        <p class="group-import__hint">{{ t('pool.groups.importHint') }}</p>
        <div class="group-import__file">
          <input
            ref="importFileInput"
            type="file"
            accept=".json,.hxgroup,application/json,text/plain"
            class="add-panel__file-input"
            @change="onPickImportFile"
          />
          <HlButton variant="text" size="sm" :disabled="importPreviewing || importing" @click="importFileInput?.click()">
            <HlIcon name="upload" :size="14" />
            {{ t('pool.groups.importPickFile') }}
          </HlButton>
          <span v-if="importFileName" class="add-panel__file-src">
            {{ t('pool.groups.importFileLoaded', { name: importFileName }) }}
          </span>
        </div>
        <div class="group-import__label">{{ t('pool.groups.importPaste') }}</div>
        <HlTextarea
          v-model="importText"
          :rows="5"
          :placeholder="t('pool.groups.importPastePlaceholder')"
          @input="importPreviewData = null"
        />
        <div class="group-import__preview-row">
          <HlButton size="sm" :loading="importPreviewing" :disabled="importing" @click="previewImport">
            <HlIcon v-if="!importPreviewing" name="check-circle" :size="14" />
            {{ t('pool.groups.importPreview') }}
          </HlButton>
        </div>

        <div v-if="importPreviewData" class="group-import__card">
          <div class="group-import__sharer">
            <span>{{ t('pool.groups.importSummary', { name: importPreviewData.sharer.name, id: importPreviewData.sharer.id }) }}</span>
            <span class="group-card__verified">
              <HlIcon name="check-circle" :size="12" />
              {{ t('pool.groups.importVerified') }}
            </span>
          </div>
          <div class="group-import__meta">
            <span>{{ t('pool.groups.importUpdatedAt', { time: formatGroupTime(importPreviewData.sourceGroup.updatedAt) }) }}</span>
            <span v-if="importPreviewData.sourceGroup.name">
              {{ t('pool.groups.importSource', { name: importPreviewData.sourceGroup.name }) }}
            </span>
          </div>
          <div class="group-import__meta">
            {{ t('pool.groups.importGames', {
              n: importPreviewData.gameCount,
              added: importPreviewData.newCount,
              exists: importPreviewData.existingCount,
            }) }}
          </div>
          <div v-if="importPreviewData.lowCount" class="group-import__meta">
            {{ t('pool.groups.importSeed', { n: importPreviewData.lowCount, low: importPreviewData.newLowCount ?? 0 }) }}
          </div>
          <div class="group-import__name-row">
            <label class="group-import__label">{{ t('pool.groups.importNameLabel') }}</label>
            <HlInput v-model="importGroupName" :placeholder="t('pool.groups.importNamePlaceholder')" />
          </div>
          <div class="group-import__toggle">
            <HlSwitch v-model="importApplyNames" />
            <div>
              <div class="group-import__toggle-title">{{ t('pool.groups.importApplyNames') }}</div>
              <div class="group-import__toggle-hint">{{ t('pool.groups.importApplyNamesHint') }}</div>
            </div>
          </div>
          <template v-if="importApplyNames">
            <div v-if="importPreviewData.nameChanges.length" class="group-import__changes">
              <div class="group-import__changes-title">
                {{ t('pool.groups.importNameChanges', { n: importPreviewData.nameChangeCount }) }}
              </div>
              <div class="group-import__change-row group-import__changes-head">
                <span></span>
                <span>{{ t('pool.groups.importOldName') }}</span>
                <span></span>
                <span>{{ t('pool.groups.importNewName') }}</span>
              </div>
              <div v-for="ch in importPreviewData.nameChanges" :key="ch.appid" class="group-import__change-row">
                <span class="group-import__change-appid">AppID {{ ch.appid }}</span>
                <span class="group-import__change-old">{{ ch.oldName || '—' }}</span>
                <span class="group-import__change-arrow">→</span>
                <span class="group-import__change-new">{{ ch.newName }}</span>
              </div>
            </div>
            <div v-else class="group-import__no-changes">{{ t('pool.groups.importNoNameChanges') }}</div>
          </template>
        </div>
      </div>
      <template #footer>
        <div class="add-panel__foot">
          <HlButton variant="text" size="sm" :disabled="importing" @click="importOpen = false">
            {{ t('common.cancel') }}
          </HlButton>
          <HlButton variant="primary" size="sm" :loading="importing" :disabled="!importPreviewData" @click="submitImport">
            <HlIcon v-if="!importing" name="download" :size="14" />
            {{ t('pool.groups.importConfirm') }}
          </HlButton>
        </div>
      </template>
    </HlDialog>

    <!-- 重命名分享分组弹窗 -->
    <HlDialog v-model="renameOpen" :title="t('pool.groups.renameTitle')" :width="420">
      <HlInput v-model="renameValue" :placeholder="t('pool.groups.renamePlaceholder')" @keydown.enter="submitRename" />
      <template #footer>
        <div class="add-panel__foot">
          <HlButton variant="text" size="sm" @click="renameOpen = false">
            {{ t('common.cancel') }}
          </HlButton>
          <HlButton variant="primary" size="sm" :loading="renaming" @click="submitRename">
            {{ t('common.confirm') }}
          </HlButton>
        </div>
      </template>
    </HlDialog>

    <!-- 新建自建分组弹窗 -->
    <HlDialog v-model="createGroupOpen" :title="t('pool.groups.createTitle')" :width="440">
      <div class="group-create">
        <p class="group-create__hint">{{ t('pool.groups.desc.custom') }}</p>
        <HlInput
          v-model="newGroupName"
          :placeholder="t('pool.groups.createPlaceholder')"
          @keydown.enter="submitCreateGroup"
        />
        <span v-if="createNameMissing && !newGroupName.trim()" role="alert">{{ t('pool.groups.createEmpty') }}</span>
      </div>
      <template #footer>
        <div class="add-panel__foot">
          <HlButton variant="text" size="sm" :disabled="creatingGroup" @click="createGroupOpen = false">
            {{ t('common.cancel') }}
          </HlButton>
          <HlButton variant="primary" size="sm" :loading="creatingGroup" @click="submitCreateGroup">
            {{ t('pool.groups.createSubmit') }}
          </HlButton>
        </div>
      </template>
    </HlDialog>

    <GroupEditorDialog
      v-if="groupEditorTarget"
      v-model="groupEditorOpen"
      :group="groupEditorTarget"
      @changed="onGroupEditorChanged"
      @open-workbench="openGroupInWorkbench"
      @share="openShareDialog"
    />

    <DiscoveryRulesDrawer v-model="discoveryOpen" @changed="load" />
  </section>
</template>

<style scoped>
.pool-page {
  max-width: 960px;
  margin: 0 auto;
  display: flex;
  flex-direction: column;
  gap: 16px;
}

.section-card {
  padding: 20px 24px;
}

.section-card__header {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
}

/* 头部右侧操作区：搜索框 + 全量爬取按钮（窄屏随 header 换行） */
.header-actions {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.pool-search {
  width: 200px;
}

.add-row {
  display: flex;
  gap: 8px;
  margin: 12px 0 16px;
  align-items: center;
  flex-wrap: wrap;
}

.add-row__platform {
  width: 118px;
  flex-shrink: 0;
}

.add-row__platform :deep(.hl-select-wrap) {
  width: 100%;
  min-width: 0;
}

.add-row__input {
  max-width: 380px;
  min-width: 220px;
  flex: 1 1 250px;
}

.add-row__label {
  width: 140px;
  flex: 0 1 150px;
}

.acct-row {
  display: flex;
  align-items: center;
  gap: 10px;
  min-width: 0;
}

.acct-main {
  min-width: 0;
}

.acct-name {
  font-weight: 600;
  color: var(--text-primary);
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}

.acct-platform {
  font-size: 9px;
  font-weight: 600;
  padding: 1px 5px;
  border-radius: 3px;
  background: var(--bg-soft);
  border: 1px solid var(--border-soft);
  color: var(--text-secondary);
}

.acct-platform--community {
  border-color: var(--accent-a15);
  color: var(--accent);
}

.acct-kind {
  font-size: 9px;
  font-weight: 600;
  padding: 1px 5px;
  border-radius: 3px;
  background: var(--accent-a15);
  color: var(--accent);
}

.acct-kind--owned,
.acct-kind--auth {
  background: var(--success-a15);
  color: var(--success);
}

.user-results {
  max-height: 56vh;
  overflow-y: auto;
  padding-right: 8px;
}

.user-result {
  padding: 10px 0;
}

.user-result + .user-result {
  border-top: 1px solid var(--border-soft);
}

.user-result .acct-main {
  flex: 1;
}

.user-result__name {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.acct-code {
  font-size: 11px;
  color: var(--text-muted);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.acct-sync {
  font-size: 12px;
  color: var(--text-muted);
}

.acct-actions {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: 8px;
}

/* ── 监控地区 ── */
.region-actions {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.region-summary {
  margin-top: 10px;
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}

.region-summary__pill {
  display: inline-flex;
  align-items: center;
  gap: 4px;
}

.region-summary__empty {
  font-size: 12.5px;
  color: var(--text-muted);
}

.region-search {
  margin: 8px 0 4px;
}

.region-search__input {
  width: 220px;
}

.region-grid {
  margin-top: 12px;
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(200px, 1fr));
  gap: 8px;
}

.region-item {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 10px 12px;
  border: 1px solid var(--border-soft);
  border-radius: var(--radius);
  background: var(--bg-soft);
  color: var(--text-muted);
  font-size: 13px;
  text-align: left;
  transition: all var(--transition);
  cursor: pointer;
}

.region-item:hover {
  border-color: var(--border-strong);
  color: var(--text-secondary);
}

.region-item.is-active {
  border-color: var(--success-a50);
  background: var(--success-a08);
  color: var(--success);
}

.region-item__text {
  display: flex;
  flex-direction: column;
  line-height: 1.35;
  min-width: 0;
  gap: 2px;
}

.region-item__meta {
  font-size: 11px;
  opacity: 0.75;
}

.region-item__check {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 18px;
  height: 18px;
  border-radius: 5px;
  border: 1px solid var(--border-strong);
  flex-shrink: 0;
  transition: all var(--transition);
}

.region-item.is-active .region-item__check {
  background: var(--success);
  border-color: var(--success);
  color: var(--ink-on-fill);
}

/* ── 类别筛选与管理模式 ── */
.kind-filter {
  margin-top: 12px;
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}

.account-filter {
  margin-top: 8px;
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}

.manage-bar {
  margin-top: 12px;
  padding: 8px 10px;
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  border: 1px solid var(--border-soft);
  border-radius: var(--radius);
  background: var(--bg-soft);
}

.manage-bar__count {
  font-size: 12px;
  font-weight: 600;
  color: var(--accent);
}

.manage-bar__hint {
  font-size: 11px;
  color: var(--text-muted);
}

/* ── 添加监控条目对话框 ── */
.add-panel__hint {
  margin-bottom: 10px;
  font-size: 12px;
  line-height: 1.6;
  color: var(--text-muted);
}

.add-panel__file {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-top: 6px;
}

.add-panel__file-input {
  display: none;
}

.add-panel__file-src {
  font-size: 11px;
  color: var(--text-dim);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.add-panel__meta {
  margin-top: 8px;
  min-height: 17px;
  font-size: 12px;
  color: var(--text-muted);
}

.add-panel__foot {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: 8px;
}

/* ── 监控条目 ── */
.item-entry { display: flex; align-items: center; min-width: 0; gap: 2px; }
.item-entry :deep(.hl-tip-host) { min-width: 0; flex: 1; }
.item-note { padding: 5px; border: 0; background: transparent; color: var(--text-muted); cursor: pointer; }
.item-note.has-note, .item-note:hover { color: var(--accent); }
.item-note-text { white-space: pre-wrap; overflow-wrap: anywhere; max-height: 6em; overflow: hidden; }
.item-grid {
  margin-top: 12px;
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(154px, 1fr));
  gap: 8px;
}

.item-pagination {
  margin-top: 14px;
  justify-content: center;
}

.item-chip {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 6px;
  padding: 10px;
  border: 1px solid var(--border-soft);
  border-radius: var(--radius);
  background: var(--bg-soft);
  color: var(--text-secondary);
  font-size: 12px;
  cursor: pointer;
  transition: all var(--transition);
  min-width: 0;
  /* HlTooltip 宿主 span 占据 grid item 地位，按钮须显式撑满宿主才恢复原拉伸 */
  width: 100%;
}

.item-chip:hover {
  border-color: var(--accent);
  color: var(--accent);
}

/* 名称单行省略——长名不拉长所在格（grid 列宽 1fr 固定，溢出走 ellipsis） */
.item-chip__name {
  max-width: 100%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* 来源类别标记（顶部筛选 chips 的同款图标：星=关注 / 心=愿望单 / 勾=已购 / 杯=榜单 / 加=手动） */
.item-chip__kind {
    flex-shrink: 0;
}

.item-chip__kind--follow {
  color: var(--warning);
}

.item-chip__kind--wishlist {
  color: var(--accent);
}

.item-chip__kind--owned {
  color: var(--success);
}

.item-chip__kind--discovery {
  color: var(--accent);
}

.item-chip__kind--board {
    color: var(--info);
}

.item-chip__kind--manual {
    color: var(--text-muted);
}

/* 管理模式：多选态高亮；勾选框点击穿透给外层 chip（选中语义只在一处） */
.item-chip.is-selected {
  border-color: var(--accent);
  background: var(--accent-a10);
  color: var(--accent);
}

.item-chip__check {
  pointer-events: none;
}

/* 悬停富气泡内容（HlTooltip #popper 插槽）：封面缩略图 + 名称/appid 两行 */
.item-tip {
  display: flex;
  flex-direction: column;
  gap: 8px;
  min-width: 240px;
}

.item-tip__head {
  display: flex;
  align-items: center;
  gap: 10px;
  min-width: 0;
}

.item-tip__cover {
  width: 92px;
  height: 43px;
  object-fit: cover;
  border-radius: var(--radius-sm);
  flex-shrink: 0;
  background: var(--bg-soft);
}

.item-tip__main {
  min-width: 0;
}

.item-tip__name {
  font-weight: 600;
  font-size: 12.5px;
  color: var(--text-primary);
  max-width: 200px;
  /* 气泡内两行封顶（-webkit-line-clamp）：超长名不撑破气泡，也不丢全文 */
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  overflow: hidden;
  line-height: 1.4;
}

.item-tip__appid {
  font-size: 11px;
  color: var(--text-muted);
  margin-top: 2px;
}

.item-tip__kind {
  margin-top: 3px;
  display: flex;
  align-items: center;
  gap: 4px;
  font-size: 11px;
  color: var(--text-muted);
}

.item-tip__sources {
  border-top: 1px solid var(--border-soft);
  padding-top: 6px;
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.item-tip__source-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  font-size: 11px;
  line-height: 1.4;
}

.item-tip__source-acct {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  color: var(--text-secondary);
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.item-tip__source-time {
  color: var(--text-muted);
  font-family: var(--font-mono);
  flex-shrink: 0;
}

.item-grid :deep(.is-tip-start .hl-popper) {
  left: 0;
  right: auto;
  --tip-x: 0%;
}

.item-grid :deep(.is-tip-start .hl-popper::after) {
  left: 20px;
  margin-left: 0;
}

.qr-dialog {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 12px;
  text-align: center;
}

.qr-dialog__desc {
  margin: 0;
  font-size: 12.5px;
  line-height: 1.5;
  color: var(--text-secondary);
}

.qr-dialog__frame {
  width: 204px;
  height: 204px;
  border-radius: var(--radius);
  border: 1px solid var(--border-soft);
  background: var(--bg-soft);
  display: flex;
  align-items: center;
  justify-content: center;
  overflow: hidden;
}

.qr-dialog__img {
  width: 196px;
  height: 196px;
  display: block;
}

.qr-dialog__fallback {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 10px;
  padding: 16px;
}

.qr-dialog__err {
  margin: 0;
  font-size: 12px;
  color: var(--text-secondary);
}

.qr-dialog__status {
  margin: 0;
  min-height: 20px;
  font-size: 12.5px;
  color: var(--text-muted);
}

.qr-dialog__status.is-ready {
  color: var(--success);
  font-weight: 600;
}

.captcha-dialog__desc {
  margin: 0;
  font-size: 12.5px;
  line-height: 1.5;
  color: var(--text-secondary);
}

.captcha-dialog__frame {
  margin-top: 12px;
  height: 372px;
  border-radius: var(--radius);
  border: 1px solid var(--border-soft);
  background: var(--bg-soft);
  overflow: hidden;
}

.captcha-dialog__page {
  display: block;
  width: 100%;
  height: 100%;
  border: 0;
}

.captcha-dialog__fallback {
  height: 100%;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 10px;
}

.captcha-dialog__err {
  margin: 0;
  font-size: 12px;
  color: var(--text-secondary);
}

/* ── 关注分组 ── */
.group-list {
  display: flex;
  flex-direction: column;
  gap: 8px;
  margin-top: 12px;
}

.group-card {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 10px 12px;
  border: 1px solid var(--border-soft);
  border-radius: var(--radius);
  background: var(--bg-soft);
}

.group-card__main {
  display: flex;
  align-items: center;
  gap: 10px;
  min-width: 0;
}

.group-card__icon {
  flex: 0 0 auto;
  width: 34px;
  height: 34px;
  border-radius: 9px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  background: var(--accent-a10);
  color: var(--accent);
}

.group-card__icon--bundle {
  background: var(--success-a15);
  color: var(--success);
}

.group-card__icon--shared {
  background: var(--info-a15);
  color: var(--info);
}

.group-card__text {
  min-width: 0;
}

.group-card__name-row {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}

.group-card__name {
  font-weight: 600;
  color: var(--text-primary);
  word-break: break-word;
}

.group-card__verified {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  font-size: 11px;
  color: var(--success);
}

.group-card__meta {
  font-size: 12px;
  color: var(--text-muted);
  line-height: 1.5;
}

.group-card__actions {
  display: flex;
  align-items: center;
  gap: 2px;
  flex-shrink: 0;
}

.group-detail {
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.group-detail__meta {
  display: flex;
  align-items: center;
  gap: 6px 12px;
  flex-wrap: wrap;
  font-size: 12px;
  color: var(--text-muted);
}

.group-detail__loading {
  display: flex;
  justify-content: center;
  padding: 28px 0;
}

.group-detail__empty {
  padding: 18px 0;
  text-align: center;
  font-size: 12.5px;
  color: var(--text-muted);
}

.group-games {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(168px, 1fr));
  gap: 10px;
  max-height: 54vh;
  overflow-y: auto;
  padding: 2px;
}

.group-game {
  display: flex;
  flex-direction: column;
  align-items: stretch;
  gap: 4px;
  padding: 0;
  border: 1px solid var(--border-soft);
  border-radius: var(--radius);
  background: var(--bg-soft);
  overflow: hidden;
  cursor: pointer;
  text-align: left;
  color: inherit;
  transition: border-color var(--transition);
}

.group-game:hover {
  border-color: var(--accent);
}

.group-game__cover {
  display: block;
  aspect-ratio: 460 / 215;
  background: var(--bg-card);
  overflow: hidden;
}

.group-game__cover :deep(img) {
  width: 100%;
  height: 100%;
  object-fit: cover;
  display: block;
}

.group-game__fallback {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 100%;
  height: 100%;
  font-size: 22px;
}

.group-game__name, .group-game__en {
  padding: 0 8px;
  font-size: 12.5px;
  font-weight: 600;
  color: var(--text-primary);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.group-game__en {
  font-weight: 400;
  font-size: 11.5px;
  color: var(--text-secondary);
}

.group-game__price {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 4px;
  padding: 0 8px;
  font-size: 11px;
  line-height: 1.35;
}

.group-game__low {
  font-weight: 600;
  color: var(--text-primary);
}

.group-game__off {
  font-weight: 600;
  color: var(--accent);
}

.group-game__now {
  color: var(--text-secondary);
}

.group-game__badge {
  padding: 0 4px;
  border: 1px solid transparent;
  border-radius: var(--radius-sm);
  font-size: 10px;
  line-height: 15px;
  white-space: nowrap;
}

.group-game__badge.is-new {
  color: var(--success);
  background: var(--success-a15);
  border-color: var(--success-a40);
}

.group-game__badge.is-same {
  color: var(--accent);
  background: var(--accent-a08);
  border-color: var(--accent-a40);
}

.group-game__appid {
  padding: 0 8px 8px;
  font-size: 11px;
  color: var(--text-muted);
  font-family: var(--font-mono);
}

.group-share {
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.group-share__intro {
  margin: 0;
  font-size: 12.5px;
  color: var(--text-muted);
}

.group-share__row {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.group-share__label {
  font-size: 12px;
  color: var(--text-secondary);
  flex-shrink: 0;
}

.group-share__input {
  flex: 1 1 180px;
  min-width: 140px;
}

.group-share__id {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 12px;
  color: var(--text-muted);
}

.group-share__id code {
  font-family: var(--font-mono);
  color: var(--text-primary);
  background: var(--bg-soft);
  border: 1px solid var(--border-soft);
  border-radius: var(--radius-sm);
  padding: 1px 6px;
}

.group-share__file {
  font-size: 12px;
  color: var(--text-muted);
  word-break: break-all;
}

.group-share__seed {
  font-size: 12px;
  color: var(--text-secondary);
}

.group-detail__seed {
  color: var(--text-muted);
}

.group-share__payload {
  font-family: var(--font-mono);
  font-size: 11.5px;
  line-height: 1.5;
  max-height: 220px;
}

.group-import {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.group-import__hint {
  margin: 0;
  font-size: 12.5px;
  color: var(--text-muted);
}

.group-import__file {
  display: flex;
  align-items: center;
  gap: 8px;
}

.group-import__label {
  font-size: 12px;
  font-weight: 600;
  color: var(--text-secondary);
}

.group-import__preview-row {
  display: flex;
  justify-content: flex-start;
}

.group-import__card {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 12px;
  border: 1px solid var(--border-soft);
  border-radius: var(--radius);
  background: var(--bg-soft);
}

.group-import__sharer {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
  font-weight: 600;
  color: var(--text-primary);
}

.group-import__meta {
  display: flex;
  gap: 4px 12px;
  flex-wrap: wrap;
  font-size: 12px;
  color: var(--text-muted);
}

.group-import__name-row {
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.group-import__toggle {
  display: flex;
  align-items: flex-start;
  gap: 8px;
}

.group-import__toggle-title {
  font-size: 12.5px;
  font-weight: 600;
  color: var(--text-primary);
}

.group-import__toggle-hint {
  font-size: 11.5px;
  color: var(--text-muted);
  line-height: 1.45;
}

.group-import__changes {
  border: 1px solid var(--border-soft);
  border-radius: var(--radius-sm);
  background: var(--bg-card);
  max-height: 200px;
  overflow-y: auto;
}

.group-import__changes-title {
  padding: 6px 10px;
  font-size: 12px;
  font-weight: 600;
  color: var(--text-primary);
  background: var(--bg-soft);
  border-bottom: 1px solid var(--border-soft);
}

.group-import__change-row {
  display: grid;
  grid-template-columns: 92px minmax(0, 1fr) 16px minmax(0, 1fr);
  align-items: center;
  gap: 6px;
  padding: 5px 10px;
  font-size: 12px;
  border-top: 1px solid var(--border-soft);
}

.group-import__changes-head {
  color: var(--text-muted);
  font-size: 11px;
  border-top: none;
}

.group-import__change-appid {
  font-family: var(--font-mono);
  font-size: 11px;
  color: var(--text-muted);
}

.group-import__change-old {
  color: var(--text-muted);
  text-decoration: line-through;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.group-import__change-arrow {
  color: var(--text-muted);
  text-align: center;
}

.group-import__change-new {
  color: var(--text-primary);
  font-weight: 600;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.group-import__no-changes {
  font-size: 12px;
  color: var(--text-muted);
}

.group-card__icon--custom {
  background: var(--accent-a15);
  color: var(--accent);
}

.group-create {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.group-create__hint {
  margin: 0;
  font-size: 12.5px;
  color: var(--text-muted);
}
</style>
