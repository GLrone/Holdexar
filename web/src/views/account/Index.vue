<script setup lang="ts">
/* Steam 账户页：Cookie/账号密码绑定、多账号管理、SteamID64 与 Web API Key。
   从设置页拆出的独立页面——绑定属于账户域而非偏好设置；侧栏「账户与账务」
   组与顶栏钱包胶囊/头像的未绑定引导均落到本页。 */
import { storeToRefs } from 'pinia'
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'

import { currencyName } from '@/api/currencies'
import {
  accountLoginApi,
  settingsApi,
  type LocalSteamAccountCandidate,
  type SteamAccountItem,
} from '@/api/client'
import { useI18n, type MessageKey } from '@/locales'
import { useAccountStore } from '@/stores/account'
import { useAccountLoginStore } from '@/stores/accountLogin'
import { useRegionsStore } from '@/stores/regions'
import { friendCodeOf } from '@/utils/steamId'
import { walletSyncOk, walletSyncedAt } from '@/lib/walletSync'
import { errorText } from '@/lib/errorText'
import CurrencyFlag from '@/components/CurrencyFlag.vue'
import RegionFlag from '@/components/RegionFlag.vue'
import { HlButton, HlCheckbox, HlDialog, HlIcon, HlImg, HlInput, HlPopconfirm, HlSkeleton, message } from '@/components/ui'

const { t } = useI18n()

const loading = ref(true)
const saving = ref(false)
const errorMsg = ref('')

/* ── SteamID64 / Web API Key（数据管道的采集身份配置）── */
const steamId = ref('')
const apiKeyInput = ref('')
const apiKeyMasked = ref('')
const hasApiKey = ref(false)
const localSteamAccounts = ref<LocalSteamAccountCandidate[]>([])
const localSteamLoading = ref(false)
const importingLocalSteamId = ref('')

/* ── Steam 多账户绑定（Cookie → 钱包余额 / 结算地区 / 愿望单与游戏计数）── */
const accountStore = useAccountStore()
/* 地区列截断后的 title 全名（区服名以 stores/regions 为单一来源） */
const regionsStore = useRegionsStore()
const cookieInput = ref('')
const cookieSaving = ref(false)

const accounts = computed(() => accountStore.accounts)
const activeAccount = computed(() => accountStore.active)
const hasCookie = computed(() => accountStore.status?.has_cookie ?? false)
const mismatch = computed(() => accountStore.status?.mismatch ?? false)
/** 当前账号登录态已过期（访问令牌到期）；是否还需用户动手看 session_has_refresh */
const sessionExpired = computed(() => accountStore.status?.session_expired ?? false)
/** 留有续期凭据：过期后系统会自行续期，用户不必立刻重新登录 */
const sessionHasRefresh = computed(() => accountStore.status?.session_has_refresh ?? false)

/** active 账号的钱包（顶层 wallet 与 active 一致） */
const wallet = computed(() => accountStore.status?.wallet ?? null)
/** 账户摘要的同步时刻：缓存窗内取上次成功时刻，窗外取最近尝试时刻 */
const walletMetaTime = computed(() => (wallet.value ? walletSyncedAt(wallet.value) : null))

/* 每账号同步状态：登录过期优先于同步结果（过期的账号余额本就抓不到）；
   同步成功走显示缓存窗：上次成功获取余额（wallet.ok_at）在 10 分钟内即按
   成功呈现（余额本身是窗内的真实数据），窗外的失败才如实显示；
   无钱包快照 = 尚未同步。 */
type SyncTone = 'ok' | 'fail' | 'idle'
function syncStateOf(acc: SteamAccountItem): { tone: SyncTone; label: string; tip: string } {
  if (acc.session_expired) {
    // 有续期凭据 = 系统自己在续，不需要用户动作（给中性态 + 兜底出路）
    return acc.session_has_refresh
      ? {
          tone: 'idle',
          label: t('settings.steam.syncRenewing'),
          tip: t('settings.steam.syncTipRenewing'),
        }
      : {
          tone: 'fail',
          label: t('settings.steam.syncExpired'),
          tip: t('settings.steam.syncTipExpired'),
        }
  }
  if (!acc.wallet) {
    return { tone: 'idle', label: t('settings.steam.syncIdle'), tip: t('settings.steam.syncTipIdle') }
  }
  const time = walletSyncedAt(acc.wallet)
  const timeText = time ? time.replace('T', ' ').slice(0, 19) : ''
  const error = acc.wallet_error || acc.wallet.error || ''
  if (error && !walletSyncOk(acc.wallet)) {
    return {
      tone: 'fail',
      label: t('settings.steam.syncFail'),
      tip: timeText ? t('settings.steam.syncTipFail', { time: timeText, error }) : t('settings.steam.syncFail'),
    }
  }
  return {
    tone: 'ok',
    label: t('settings.steam.syncOk'),
    tip: timeText ? t('settings.steam.syncTipOk', { time: timeText }) : t('settings.steam.syncOk'),
  }
}

/* 绑定态身份展示：好友码（SteamID64 换算，统一出口）；缺失/异常时退化 */
const boundIdentity = computed(() => {
  const fc = friendCodeOf(accountStore.status?.cookie_steam_id || '')
  return fc ? t('settings.steam.friendCode', { code: fc }) : t('settings.steam.friendCodeUnknown')
})

/* 绑定输入框默认聚焦「当前账号」；切换/删除即时生效 */
async function setActiveAccount(steamId: string) {
  if (steamId === activeAccount.value?.steam_id) return
  try {
    await accountStore.setActive(steamId)
    message.success(t('settings.toast.accountSwitched'))
  } catch (e) {
    message.error(errorText(e))
  }
}

async function removeAccount(steamId: string, label: string) {
  try {
    await accountStore.removeAccount(steamId)
    message.success(t('settings.toast.accountUnbound', { name: label }))
  } catch (e) {
    message.error(errorText(e))
  }
}

/* 行内「同步」：按账号聚合刷新（钱包/资料同步完成在响应内，账单/家庭/愿望单为
   后台受理——完成与否看随后的账号快照重拉，这里安排一次延迟刷新更新该行） */
const syncingSteamId = ref('')
let snapshotRefreshTimer: ReturnType<typeof setTimeout> | null = null
let accountRefreshDisposed = false
function scheduleSnapshotRefresh() {
  if (snapshotRefreshTimer) clearTimeout(snapshotRefreshTimer)
  snapshotRefreshTimer = setTimeout(() => {
    snapshotRefreshTimer = null
    void accountStore.load()
  }, 4000)
}
async function refreshOneAccount(acc: SteamAccountItem) {
  if (syncingSteamId.value) return
  syncingSteamId.value = acc.steam_id
  try {
    const r = await accountStore.refreshAccount(acc.steam_id)
    if (accountRefreshDisposed) return
    if (r.ok) {
      message.success(t('settings.toast.accountSyncQueued', { name: acc.persona_name || acc.friend_code }))
      scheduleSnapshotRefresh()
    } else {
      message.error(t('settings.toast.accountSyncFailed', { error: t('settings.steam.unknown') }))
    }
  } catch (e) {
    if (!accountRefreshDisposed) {
      message.error(t('settings.toast.accountSyncFailed', { error: errorText(e) }))
    }
  } finally {
    syncingSteamId.value = ''
  }
}

async function save() {
  saving.value = true
  errorMsg.value = ''
  try {
    const key = apiKeyInput.value.trim()
    const data = await settingsApi.update({
      account: {
        steam_id: steamId.value.trim(),
        ...(key ? { steam_api_key: key } : {}),
      },
    })
    apiKeyMasked.value = data.account.steam_api_key
    hasApiKey.value = data.account.has_api_key
    apiKeyInput.value = ''
    message.success(t('settings.toast.accountSaved'))
  } catch (e) {
    errorMsg.value = e instanceof Error ? e.message : String(e)
  } finally {
    saving.value = false
  }
}

async function findLocalSteamAccounts() {
  localSteamLoading.value = true
  localSteamAccounts.value = []
  try {
    const result = await settingsApi.getLocalSteamAccounts()
    localSteamAccounts.value = result.accounts
    if (!result.accounts.length) message.warning(t('settings.account.localSteamNone'))
  } catch {
    message.error(t('settings.account.localSteamFindFailed'))
  } finally {
    localSteamLoading.value = false
  }
}

async function importLocalSteamAccount(candidate: LocalSteamAccountCandidate) {
  importingLocalSteamId.value = candidate.steam_id
  try {
    const imported = await settingsApi.importLocalSteamAccount(candidate.steam_id)
    steamId.value = imported.steam_id
    localSteamAccounts.value = []
    message.success(
      t('settings.account.localSteamImported', {
        name: imported.persona_name || imported.steam_id,
      }),
    )
  } catch (error) {
    message.error(error instanceof Error ? error.message : t('settings.account.localSteamFindFailed'))
  } finally {
    importingLocalSteamId.value = ''
  }
}

/* 粘贴归一化：兼容整行 "Cookie: ..." 复制、换行分隔、多余空白
   （后端只按 "; " 切分，这里统一成该形态再上传） */
function normalizeCookieRaw(raw: string): string {
  const text = raw.trim().replace(/^cookie\s*:\s*/i, '')
  return text
    .split(/\r?\n|;/)
    .map((s) => s.trim())
    .filter((s) => s && s.includes('='))
    .join('; ')
}

/* 绑定结果统一汇报（手动粘贴与自动抓取共用） */
function reportBindResult() {
  const status = accountStore.status
  if (status?.mismatch) {
    message.error(status.message || t('settings.toast.cookieMismatch'))
  } else if (status?.wallet && walletSyncOk(status.wallet)) {
    message.success(t('settings.toast.bindSuccess', { balance: status.wallet.balance_display }))
  } else if (status?.sync_error) {
    message.warning(t('settings.toast.bindSyncFailed', { error: status.sync_error }))
  } else {
    message.success(t('settings.toast.cookieSaved'))
  }
  // 没有续期凭据 = 这份登录态约一天后到期（登录 Steam 时未勾选「记住我」）
  if (status?.has_cookie && status.session_has_refresh === false) {
    message.warning(t('settings.toast.noRefreshToken'))
  }
}

/* ── 绑定风险弹窗 ────────────────────────────────────────────
   每次绑定动作（账号密码登录 / 手动粘贴）都会先弹；标红同意勾选框
   勾选后确定键才可用，每次打开重新勾选、不做停留时长强制。确定后才
   继续原流程——'login' 走应用内账号密码登录，'manual' 提交已粘贴的
   Cookie。 */
type RiskNextAction = 'login' | 'manual'

/* 弹窗正文条目：每条 = 加粗关键词(lead) + 短说明(rest)，扫加粗词即可抓住重点；
   首条（凭据加密保存）是核心风险，danger 色强调。常量只存词条 key 不存译文
   （模块常量只求值一次，存译文会把语言冻在加载那一刻）。 */
interface RiskItem {
  lead: MessageKey
  rest: MessageKey
  danger?: boolean
}
const RISK_ITEMS: RiskItem[] = [
  { lead: 'settings.risk.item1Lead', rest: 'settings.risk.item1Rest', danger: true },
  { lead: 'settings.risk.item2Lead', rest: 'settings.risk.item2Rest' },
  { lead: 'settings.risk.item3Lead', rest: 'settings.risk.item3Rest' },
  { lead: 'settings.risk.item4Lead', rest: 'settings.risk.item4Rest' },
  { lead: 'settings.risk.item5Lead', rest: 'settings.risk.item5Rest' },
]
const LEAK_ITEMS: RiskItem[] = [
  { lead: 'settings.risk.leak1Lead', rest: 'settings.risk.leak1Rest' },
  { lead: 'settings.risk.leak2Lead', rest: 'settings.risk.leak2Rest' },
  { lead: 'settings.risk.leak3Lead', rest: 'settings.risk.leak3Rest' },
  { lead: 'settings.risk.leak4Lead', rest: 'settings.risk.leak4Rest' },
]
const riskDialogOpen = ref(false)
const riskNextAction = ref<RiskNextAction>('manual')
// 标红同意勾选：未勾选时确定键禁用；每次打开弹窗重置，逐次确认
const riskConsent = ref(false)

function openRiskDialog(action: RiskNextAction) {
  riskNextAction.value = action
  riskConsent.value = false
  riskDialogOpen.value = true
}

function riskConfirm() {
  if (!riskConsent.value) return
  riskDialogOpen.value = false
  if (riskNextAction.value === 'login') void startPasswordLogin()
  else void bindCookie()
}

async function bindCookie() {
  const raw = normalizeCookieRaw(cookieInput.value)
  if (!raw) {
    message.warning(t('settings.toast.cookieEmpty'))
    return
  }
  cookieSaving.value = true
  try {
    await accountStore.bindCookies(raw)
    cookieInput.value = ''
    reportBindResult()
  } catch (e) {
    message.error(errorText(e))
  } finally {
    cookieSaving.value = false
  }
}

const login = useAccountLoginStore()
const { loginState, loginActive, loginStateTip, loginCodeMode, loginCodeError, loginCodeAccepted, pending: loginPending } = storeToRefs(login)
const loginAccount = ref('')
const loginPassword = ref('')
const loginCodeInput = ref('')

watch(loginActive, active => {
  if (active) return
  loginCodeInput.value = ''
  if (!loginState.value) loginAccount.value = ''
})

async function startPasswordLogin() {
  if (!loginAccount.value.trim() || !loginPassword.value) {
    message.warning(t(!loginAccount.value.trim() ? 'settings.steam.loginAccountPlaceholder' : 'settings.steam.loginPassword'))
    return
  }
  try {
    await login.start(() => accountLoginApi.start(loginAccount.value.trim(), loginPassword.value))
  } finally {
    loginPassword.value = ''
  }
}

async function submitLoginCode() {
  if (!loginCodeInput.value.trim()) {
    loginCodeError.value = t('settings.steam.loginCodeTitle')
    return
  }
  if (await login.submitCode(() => accountLoginApi.code(loginCodeInput.value.trim()))) loginCodeInput.value = ''
}

const showLoginCodeEntry = computed(() => {
  const st = loginState.value
  if (!st) return false
  if (st.state === 'awaiting_code') return true
  return st.state === 'awaiting_confirmation' && loginCodeMode.value
})

const loginCodeHint = computed(() =>
  loginState.value?.code_hint === 'email'
    ? t('settings.steam.loginCodeHintEmail')
    : t('settings.steam.loginCodeHintTotp'),
)

async function resyncWallet() {
  cookieSaving.value = true
  const stopLoading = message.loading(t('settings.toast.fetching'))
  try {
    await accountStore.sync()
    if (walletSyncOk(accountStore.status?.wallet)) {
      message.success(t('settings.toast.walletRefreshed'))
    } else if (accountStore.status?.session_expired) {
      if (accountStore.status?.session_has_refresh) message.error(t('settings.steam.syncTipRenewing'))
      else message.error(t('settings.steam.syncTipExpired'))
    } else {
      message.error(accountStore.status?.sync_error || t('settings.toast.walletRefreshFailed'))
    }
  } catch (e) {
    message.error(errorText(e))
  } finally {
    stopLoading()
    cookieSaving.value = false
  }
}

function openSteamidIo() {
  window.open('https://steamid.io', '_blank', 'noopener noreferrer')
}

onMounted(async () => {
  void accountStore.load()
  void login.attach()
  try {
    const data = await settingsApi.get()
    steamId.value = data.account.steam_id
    apiKeyMasked.value = data.account.steam_api_key
    hasApiKey.value = data.account.has_api_key
  } catch (e) {
    errorMsg.value = e instanceof Error ? e.message : String(e)
  } finally {
    loading.value = false
  }
})

onUnmounted(() => {
  accountRefreshDisposed = true
  if (snapshotRefreshTimer) clearTimeout(snapshotRefreshTimer)
})
</script>

<template>
  <section class="account-page">
    <div v-if="errorMsg" class="card" style="padding: 12px 16px; border-color: var(--danger-a40)">
      <span class="tag tag--danger">{{ errorMsg }}</span>
    </div>

    <div v-if="loading" class="hl-loading-pane">
      <HlSkeleton variant="text" :count="1" :rows="6" />
    </div>

    <template v-else>
      <!-- Steam 三档凭据解锁能力速览 -->
      <div class="card settings-card acct-matrix">
        <div class="section-title">{{ t('settings.account.matrixTitle') }}</div>
        <div class="acct-matrix__rows">
          <div class="acct-matrix__row">
            <strong>{{ t('settings.account.tierIdLead') }}</strong>
            <span>{{ t('settings.account.tierIdDesc') }}</span>
          </div>
          <div class="acct-matrix__row">
            <strong>{{ t('settings.account.tierLoginLead') }}</strong>
            <span>{{ t('settings.account.tierLoginDesc') }}</span>
          </div>
          <div class="acct-matrix__row">
            <strong>{{ t('settings.account.tierKeyLead') }}</strong>
            <span>{{ t('settings.account.tierKeyDesc') }}</span>
          </div>
        </div>
      </div>

      <!-- Steam 账户绑定（Cookie → 钱包/结算区） -->
      <div class="card settings-card" data-section="settings.section.steamAccount">
        <div class="section-title">
          {{ t('settings.section.steamAccount') }}
          <span v-if="accounts.length" class="section-title__count">
            {{ t('settings.steam.accountCount', { n: accounts.length }) }}
          </span>
        </div>
        <div class="section-desc">{{ t('settings.steam.desc') }}</div>

        <!-- 应用内账号密码登录：后端直调 Steam 认证 API，二次验证与应用内完成 -->
        <div class="settings-row login-block">
          <div class="settings-row__line">
            <HlInput
              v-model="loginAccount"
              :placeholder="t('settings.steam.loginAccountPlaceholder')"
              :disabled="loginActive"
              class="login-block__input"
            />
            <HlInput
              v-model="loginPassword"
              type="password"
              :placeholder="t('settings.steam.loginPassword')"
              :disabled="loginActive"
              class="login-block__input"
              @keydown.enter="openRiskDialog('login')"
            />
            <HlButton
              art="outline"
              tone="blue"
              size="sm"
              :disabled="loginActive || cookieSaving"
              :loading="loginActive"
              @click="openRiskDialog('login')"
            >
              <HlIcon v-if="!loginActive" name="zap" />
              {{ t('settings.steam.autoFetch') }}
            </HlButton>
          </div>

          <!-- 登录状态卡：进行中 / 失败各有形态，成功后自动收起 -->
          <div v-if="loginState && loginState.state !== 'idle'" class="login-state" :class="`is-${loginState.state}`">
            <template v-if="showLoginCodeEntry">
              <div class="login-state__title">{{ t('settings.steam.loginCodeTitle') }}</div>
              <div class="login-state__hint">{{ loginCodeHint }}</div>
              <div class="settings-row__line">
                <HlInput
                  v-model="loginCodeInput"
                  @update:model-value="loginCodeError = ''"
                  :disabled="loginPending"
                  :placeholder="t('settings.steam.loginCodePlaceholder')"
                  class="login-block__code"
                  @keydown.enter="submitLoginCode"
                />
                <HlButton art="outline" tone="green" size="sm" :disabled="loginPending" @click="submitLoginCode">
                  {{ t('settings.steam.loginCodeSubmit') }}
                </HlButton>
                <HlButton
                  v-if="loginState.state === 'awaiting_confirmation'"
                  variant="text"
                  size="sm"
                  :disabled="loginPending"
                  @click="loginCodeMode = false"
                >
                  {{ t('settings.steam.loginBackToConfirm') }}
                </HlButton>
                <HlButton variant="text" size="sm" :disabled="loginPending" @click="login.cancel">
                  {{ t('settings.steam.loginCancel') }}
                </HlButton>
              </div>
              <div v-if="loginCodeError" role="alert" class="login-state__error">{{ loginCodeError }}</div>
            </template>

            <template v-else-if="loginState.state === 'failed'">
              <div class="login-state__error">{{ loginState.error }}</div>
              <HlButton variant="text" size="sm" @click="loginState = null">
                {{ t('settings.steam.loginFailedRetry') }}
              </HlButton>
            </template>

            <template v-else>
              <div class="login-state__hint">
                <span class="login-state__spin" aria-hidden="true"></span>
                {{ loginStateTip }}
              </div>
              <div class="settings-row__line">
                <HlButton
                  v-if="loginState.state === 'awaiting_confirmation' && loginState.code_available && !loginCodeAccepted"
                  variant="text"
                  size="sm"
                  @click="loginCodeMode = true"
                >
                  {{ t('settings.steam.loginSwitchCode') }}
                </HlButton>
                <HlButton variant="text" size="sm" :disabled="loginPending" @click="login.cancel">
                  {{ t('settings.steam.loginCancel') }}
                </HlButton>
              </div>
            </template>
          </div>
        </div>

        <div class="settings-row">
          <label class="hl-form-label">Steam Cookie</label>
          <div class="settings-row__line">
            <HlInput
              v-model="cookieInput"
              type="password"
              show-password
              :placeholder="
                hasCookie
                  ? t('settings.steam.cookiePlaceholderBound', { identity: boundIdentity })
                  : t('settings.steam.cookiePlaceholder')
              "
              class="acct-input"
            />
            <HlButton
              v-if="!hasCookie"
              art="outline"
              tone="green"
              size="sm"
              :disabled="cookieSaving"
              :loading="cookieSaving"
              @click="openRiskDialog('manual')"
            >
              <HlIcon v-if="!cookieSaving" name="check" />
              {{ t('settings.steam.bind') }}
            </HlButton>
            <HlButton
              v-else
              art="outline"
              tone="green"
              size="sm"
              :disabled="cookieSaving"
              :loading="cookieSaving"
              @click="openRiskDialog('manual')"
            >
              <HlIcon v-if="!cookieSaving" name="check" />
              {{ t('settings.steam.addAccount') }}
            </HlButton>
          </div>

          <!-- 获取 Cookie 分步引导（默认收起） -->
          <details class="cookie-guide">
            <summary>{{ t('settings.steam.guideSummary') }}</summary>
            <ol class="cookie-guide__steps">
              <li>
                {{ t('settings.steam.guideStep1Pre') }}
                <a data-jump href="https://store.steampowered.com/login/" target="_blank" rel="noreferrer">store.steampowered.com</a>
                {{ t('settings.steam.guideStep1Post') }}
              </li>
              <!-- 第 2–4 步整步一条词条，行内 <kbd>/<code>/<b> 写在值里、由 v-html 渲染
                   （同 bundles.calc.excludeHint 的先例）。按元素边界切片会逼译文把被强调
                   的词钉死在原位，英文拼出来是残句。词条是应用自有静态文案（非用户输入），
                   v-html 无注入面；注入节点拿不到 scoped 属性，故下方 kbd/code 用 :deep()。 -->
              <li v-html="t('settings.steam.guideStep2')"></li>
              <li v-html="t('settings.steam.guideStep3')"></li>
              <li v-html="t('settings.steam.guideStep4')"></li>
            </ol>
            <div class="cookie-guide__notes">{{ t('settings.steam.guideNotes') }}</div>
          </details>
        </div>

        <!-- 绑定后展示：多账号列表（每个账号完整信息） -->
        <div v-if="hasCookie" class="account-summary">
          <div class="account-summary__head">
            <HlButton art="outline" tone="blue" size="sm" :disabled="cookieSaving" :loading="cookieSaving" @click="resyncWallet">
              <HlIcon v-if="!cookieSaving" name="refresh" />
              {{ t('settings.steam.refreshBalance') }}
            </HlButton>
          </div>
          <div v-if="mismatch" class="account-summary__warn">
            {{ t('settings.steam.mismatchWarn') }}
          </div>
          <div v-if="sessionExpired" class="account-summary__warn">
            {{ sessionHasRefresh ? t('settings.steam.sessionRenewingWarn') : t('settings.steam.sessionExpiredWarn') }}
          </div>

          <div class="account-list">
            <div
              v-for="acc in accounts"
              :key="acc.steam_id"
              class="account-row"
              :class="{ 'is-active': acc.is_active }"
            >
              <!-- 头像 / 昵称 / 标记 -->
              <HlImg class="account-row__avatar" :src="acc.avatar_url" alt="">
                <template #fallback>
                  <div class="account-row__avatar account-row__avatar--fallback">
                    {{ (acc.persona_name || acc.friend_code || '?').slice(0, 1) }}
                  </div>
                </template>
              </HlImg>
              <div class="account-row__id">
                <div class="account-row__name">
                  <!-- 昵称列定宽：超长昵称在本列内截断（title 悬停看全名），
                       不允许撑列——昵称长短是跨行统计列漂移的源头之一 -->
                  <span class="account-row__name-text" :title="acc.persona_name || ''">{{
                    acc.persona_name || t('settings.steam.noNickname')
                  }}</span>
                  <span v-if="acc.is_primary" class="account-badge account-badge--primary">{{ t('settings.steam.primary') }}</span>
                  <span v-if="acc.is_active" class="account-badge account-badge--active">{{ t('settings.steam.active') }}</span>
                  <!-- 同步状态标记：悬停看最近同步时间（失败时附错误详情） -->
                  <span
                    class="account-badge"
                    :class="`account-badge--sync-${syncStateOf(acc).tone}`"
                    :title="syncStateOf(acc).tip"
                  >{{ syncStateOf(acc).label }}</span>
                </div>
                <div class="account-row__friend">{{ t('settings.steam.friendCode', { code: acc.friend_code || t('settings.steam.unknown') }) }}</div>
              </div>

              <!-- 钱包 / 币种 / 地区 / 计数 / 激活配额 -->
              <div class="account-row__stats">
                <div class="account-stat">
                  <span class="account-stat__label">{{ t('settings.steam.balance') }}</span>
                  <span class="account-stat__value account-stat__value--balance">
                    {{ acc.wallet?.balance_display ?? '—' }}
                  </span>
                </div>
                <div class="account-stat">
                  <span class="account-stat__label">{{ t('settings.steam.currency') }}</span>
                  <CurrencyFlag
                    v-if="acc.wallet?.currency_code"
                    :code="acc.wallet.currency_code"
                    :title="currencyName(acc.wallet.currency_code)"
                  />
                  <span v-else class="account-stat__value">—</span>
                </div>
                <div class="account-stat">
                  <span class="account-stat__label">{{ t('settings.steam.region') }}</span>
                  <RegionFlag
                    v-if="acc.wallet?.region_code"
                    :code="acc.wallet.region_code"
                    compact
                    :title="regionsStore.regionName(acc.wallet.region_code)"
                  />
                  <span v-else class="account-stat__value">—</span>
                </div>
                <div class="account-stat">
                  <span class="account-stat__label">{{ t('settings.steam.games') }}</span>
                  <span class="account-stat__value">{{ acc.game_count || '—' }}</span>
                </div>
                <div class="account-stat">
                  <span class="account-stat__label">{{ t('settings.steam.wishlist') }}</span>
                  <span class="account-stat__value">{{ acc.wishlist_count || '—' }}</span>
                </div>
                <div class="account-stat">
                  <span class="account-stat__label">{{ t('settings.steam.redeems') }}</span>
                  <span class="account-stat__value">{{ acc.redeem_used }}/10</span>
                </div>
              </div>

              <!-- 行操作 -->
              <div class="account-row__actions">
                <HlButton
                  variant="text"
                  size="sm"
                  :disabled="!!syncingSteamId"
                  :loading="syncingSteamId === acc.steam_id"
                  @click="refreshOneAccount(acc)"
                >
                  {{ t('settings.steam.syncOne') }}
                </HlButton>
                <HlButton
                  v-if="!acc.is_active"
                  variant="text"
                  size="sm"
                  :disabled="accountStore.switching"
                  :loading="accountStore.switching"
                  @click="setActiveAccount(acc.steam_id)"
                >
                  {{ t('settings.steam.setActive') }}
                </HlButton>
                <HlPopconfirm
                  :text="t('settings.steam.unbindConfirm', { name: acc.persona_name || acc.friend_code })"
                  @confirm="removeAccount(acc.steam_id, acc.persona_name || acc.friend_code)"
                >
                  <HlButton variant="text" size="sm" tone="red">
                    {{ t('settings.steam.unbind') }}
                  </HlButton>
                </HlPopconfirm>
              </div>
            </div>
          </div>

          <div v-if="walletMetaTime" class="account-summary__meta">
            {{
              t('settings.steam.syncMeta', {
                time: walletMetaTime.replace('T', ' ').slice(0, 19),
              })
            }}
          </div>
        </div>
      </div>

      <!-- 账户（SteamID64 / 本地导入 / Web API Key） -->
      <div class="card settings-card" data-section="settings.section.account">
        <div class="section-title">{{ t('settings.section.account') }}</div>
        <div class="section-desc">{{ t('settings.account.desc') }}</div>

        <div class="settings-row">
          <label class="hl-form-label">SteamID64</label>
          <div class="settings-row__line">
            <HlInput
              v-model="steamId"
              :placeholder="t('settings.account.steamIdPlaceholder')"
              class="acct-input"
            />
            <HlButton art="outline" tone="blue" size="sm" @click="openSteamidIo">
              {{ t('settings.account.lookup') }}
            </HlButton>
          </div>
        </div>

        <div class="settings-row">
          <label class="hl-form-label">{{ t('settings.account.localSteamLabel') }}</label>
          <div class="settings-row__line">
            <HlButton
              art="outline"
              tone="blue"
              size="sm"
              :disabled="localSteamLoading || !!importingLocalSteamId"
              :loading="localSteamLoading"
              @click="findLocalSteamAccounts"
            >
              {{ t('settings.account.localSteamFind') }}
            </HlButton>
            <span class="section-desc">{{ t('settings.account.localSteamHint') }}</span>
          </div>
          <div v-if="localSteamAccounts.length" class="local-steam-list">
            <div
              v-for="candidate in localSteamAccounts"
              :key="candidate.steam_id"
              class="local-steam-row"
            >
              <div class="local-steam-row__identity">
                <span class="local-steam-row__name">
                  {{ candidate.persona_name || t('settings.account.localSteamUnnamed') }}
                </span>
                <span class="local-steam-row__id">{{ candidate.steam_id }}</span>
              </div>
              <HlButton
                art="outline"
                tone="green"
                size="sm"
                :disabled="!!importingLocalSteamId"
                :loading="importingLocalSteamId === candidate.steam_id"
                @click="importLocalSteamAccount(candidate)"
              >
                {{ t('settings.account.localSteamImport') }}
              </HlButton>
            </div>
          </div>
        </div>

        <div class="settings-row">
          <label class="hl-form-label">
            Steam Web API Key
            <span class="section-desc" style="display: inline; margin-left: 8px">
              <a data-jump
                href="https://steamcommunity.com/dev/apikey"
                target="_blank"
                rel="noreferrer"
                >{{ t('settings.account.applyFree') }}</a
              >
              · {{ t('settings.account.apiKeyHint') }}
            </span>
          </label>
          <div class="settings-row__line">
            <HlInput
              v-model="apiKeyInput"
              type="password"
              show-password
              :placeholder="
                hasApiKey
                  ? t('settings.account.apiKeyPlaceholderSet', { mask: apiKeyMasked })
                  : t('settings.account.apiKeyPlaceholder')
              "
              class="acct-input"
            />
            <HlButton art="outline" tone="green" size="sm" :disabled="saving" :loading="saving" @click="save">
              <HlIcon v-if="!saving" name="check" />
              {{ t('settings.account.save') }}
            </HlButton>
          </div>
        </div>
      </div>
    </template>

    <!-- 绑定风险弹窗：每次绑定动作（手动/自动）都会弹出，标红同意勾选后
         确定键才可用；确定后才继续——'auto' 打开 Steam 登录子窗口，'manual'
         提交已粘贴的 Cookie -->
    <HlDialog
      v-model="riskDialogOpen"
      :title="t('settings.risk.title')"
      :width="520"
      :mask-closable="false"
    >
      <div class="risk-body">
        <div class="risk-body__label">{{ t('settings.risk.bodyTitle') }}</div>
        <ul class="risk-body__list">
          <li v-for="it in RISK_ITEMS" :key="it.lead" :class="{ 'is-danger': it.danger }">
            <span class="risk-body__lead">{{ t(it.lead) }}</span>
            <span class="risk-body__rest">{{ t(it.rest) }}</span>
          </li>
        </ul>
        <div class="risk-body__label">{{ t('settings.risk.leakTitle') }}</div>
        <ol class="risk-body__list">
          <li v-for="it in LEAK_ITEMS" :key="it.lead">
            <span class="risk-body__lead">{{ t(it.lead) }}</span>
            <span class="risk-body__rest">{{ t(it.rest) }}</span>
          </li>
        </ol>
        <HlCheckbox v-model="riskConsent" class="risk-consent">
          <span class="risk-consent__text">{{ t('settings.risk.consent') }}</span>
        </HlCheckbox>
      </div>
      <template #footer>
        <HlButton variant="text" size="sm" @click="riskDialogOpen = false">
          {{ t('common.cancel') }}
        </HlButton>
        <HlButton art="outline" tone="green" size="sm" :disabled="!riskConsent" @click="riskConfirm">
          <HlIcon v-if="riskConsent" name="check" />
          {{ t('settings.risk.confirm') }}
        </HlButton>
      </template>
    </HlDialog>
  </section>
</template>

<style scoped>
.account-page {
  max-width: 860px;
  margin: 0 auto;
  display: flex;
  flex-direction: column;
  gap: 16px;
}

.settings-card {
  padding: 20px 24px;
}

.acct-matrix__rows {
  margin-top: 10px;
  display: grid;
  gap: 8px;
}

.acct-matrix__row {
  display: grid;
  grid-template-columns: 190px 1fr;
  gap: 12px;
  align-items: baseline;
  font-size: 12.5px;
  line-height: 1.5;
}

.acct-matrix__row strong {
  color: var(--text-primary);
}

.acct-matrix__row span {
  color: var(--text-muted);
}

@media (max-width: 640px) {
  .acct-matrix__row {
    grid-template-columns: 1fr;
    gap: 2px;
  }
}

.settings-row {
  margin-top: 16px;
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.settings-row__line {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
}

/* 长输入行（SteamID64 / Cookie / API Key）：与迁出前同宽 */
.acct-input {
  max-width: 420px;
}

.local-steam-list {
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.local-steam-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 8px 12px;
  border: 1px solid var(--border-soft);
  border-radius: var(--radius);
  background: var(--bg-soft);
  flex-wrap: wrap;
}

.local-steam-row__identity {
  display: flex;
  flex-direction: column;
  gap: 3px;
  min-width: 0;
}

.local-steam-row__name {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.local-steam-row__id {
  color: var(--text-secondary);
  font-size: 12px;
  font-variant-numeric: tabular-nums;
}

/* 卡标题内的账号计数 */
.section-title__count {
  margin-left: 8px;
  font-size: 12px;
  font-weight: 500;
  color: var(--text-muted);
}

/* ── 应用内账号密码登录 ── */
.login-block {
  gap: 8px;
}

.login-block__input {
  max-width: 200px;
}

.login-block__code {
  max-width: 140px;
}

/* 状态卡：左侧色条区分语义（蓝=进行中，绿=成功，红=失败） */
.login-state {
  border: 1px solid var(--border-soft, rgba(255, 255, 255, 0.12));
  border-left: 3px solid var(--primary, #4a90d9);
  border-radius: 8px;
  padding: 10px 12px;
  display: flex;
  flex-direction: column;
  gap: 8px;
  align-items: flex-start;
  font-size: 13px;
}

.login-state.is-done {
  border-left-color: var(--success, #4caf7d);
}

.login-state.is-failed {
  border-left-color: var(--danger, #e74c3c);
}

.login-state__title {
  font-weight: 700;
}

.login-state__hint {
  color: var(--text-secondary, inherit);
  display: flex;
  align-items: center;
  gap: 8px;
}

.login-state__error {
  color: var(--danger, #e74c3c);
}

/* 等待指示点：三拍呼吸，reduced-motion 下静止（总闸归零同样瞬时） */
.login-state__spin {
  width: 8px;
  height: 8px;
  border-radius: 50%;
  background: var(--primary, #4a90d9);
  animation: login-pulse calc(var(--duration-3, 1.2s) * var(--motion-scale, 1)) infinite;
}

@keyframes login-pulse {
  0%,
  100% {
    opacity: 0.35;
  }
  50% {
    opacity: 1;
  }
}

@media (prefers-reduced-motion: reduce) {
  .login-state__spin {
    animation: none;
  }
}

/* ── 绑定摘要区 ── */
.account-summary {
  margin-top: 18px;
  padding: 14px 16px;
  border: 1px solid var(--border-soft);
  border-radius: var(--radius-md, 10px);
  background: var(--bg-inset, var(--bg-card));
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.account-summary__warn {
  color: var(--danger, #e74c3c);
  font-size: 13px;
}

/* 账号区头部工具行：刷新余额靠右（与行内操作列同侧） */
.account-summary__head {
  display: flex;
  justify-content: flex-end;
}

.account-summary__meta {
  font-size: 12px;
  color: var(--text-muted);
}

/* ── 多账号列表行 ── */
.account-list {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.account-row {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 10px 12px;
  border: 1px solid var(--border-soft);
  border-radius: var(--radius-md, 10px);
  background: var(--bg-card);
  flex-wrap: wrap;
}

.account-row.is-active {
  border-color: var(--accent);
}

.account-row__avatar {
  width: 40px;
  height: 40px;
  border-radius: 8px;
  object-fit: cover;
  border: 1px solid var(--border-soft);
  flex-shrink: 0;
}

.account-row__avatar--fallback {
  display: flex;
  align-items: center;
  justify-content: center;
  font-size: 16px;
  color: var(--text-muted);
  background: var(--surface-inset, transparent);
}

/* ── 列对齐契约（本组样式是账户行跨行对齐的全部依赖，改动前先读注释）──
   行 = [头像 40px][身份 224px][统计 固定 6 列][操作 ≥160px]：
   前两段定宽 → 统计区起点跨行一致；统计区内部是固定像素列 →
   列位置只由列序号决定，与内容长短无关。任何一段改回「内容驱动宽度」
   （auto / 由内容撑的 min-width），错位立即复现（不同长度区名可差 ~70px）。 */
.account-row__id {
  flex: 0 0 224px;
  min-width: 0;
}

.account-row__name {
  font-size: 14px;
  font-weight: 600;
  color: var(--text-primary);
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}

.account-row__name-text {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  min-width: 0;
}

.account-row__friend {
  font-size: 12px;
  color: var(--text-muted);
  margin-top: 2px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.account-badge {
  font-size: 10.5px;
  font-weight: 500;
  padding: 1px 7px;
  border-radius: 999px;
  white-space: nowrap;
  flex-shrink: 0;
}

.account-badge--primary {
  color: var(--accent);
  border: 1px solid var(--accent);
  opacity: 0.9;
}

.account-badge--active {
  color: var(--success, #27ae60);
  border: 1px solid var(--success, #27ae60);
}

/* 同步状态三态：正常亮绿、失败亮红、未同步虚线收灰 */
.account-badge--sync-ok {
  color: var(--success, #27ae60);
  border: 1px solid var(--success, #27ae60);
  cursor: help;
}

.account-badge--sync-fail {
  color: var(--danger, #e74c3c);
  border: 1px solid var(--danger, #e74c3c);
  cursor: help;
}

.account-badge--sync-idle {
  color: var(--text-muted);
  border: 1px dashed var(--border-soft);
  cursor: help;
}

/* 统计区：固定模板列（grid 定宽），列位置与内容长短无关。
   列宽按最长内容定：余额 112 / 币种 140 / 地区 120 / 计数三列 60·68·60。 */
.account-row__stats {
  display: grid;
  grid-template-columns: 112px 140px 120px 60px 68px 60px;
  align-items: start;
  gap: 12px;
  flex: 1 1 auto;
  min-width: 0;
}

.account-stat {
  display: flex;
  flex-direction: column;
  gap: 3px;
  min-width: 0;
}

.account-stat__label {
  font-size: 11px;
  color: var(--text-muted);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.account-stat__value {
  font-size: 13px;
  color: var(--text-primary);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
  /* 等宽数字：位数不同的金额/计数在定宽列内字宽一致（.hl-num 同款） */
  font-variant-numeric: tabular-nums;
}

.account-stat__value--balance {
  font-size: 15px;
  font-weight: 700;
  color: var(--accent);
}

/* 币种/地区超列内截断（英文长名 "Ukrainian Hryvnia" 超 116px）：
   完整名走组件根元素 title（悬停可见），绝不撑列 */
.account-stat :deep(.currency-flag),
.account-stat :deep(.region-flag) {
  min-width: 0;
}

.account-stat :deep(.currency-flag__name),
.account-stat :deep(.region-flag__name) {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* 操作列定宽：活跃账号无「设为当前」——不定宽则两行按钮总宽不同，
   窄屏下会出现「一行统计换行、一行不换」的分叉（换行判定依赖剩余宽度） */
.account-row__actions {
  display: flex;
  gap: 4px;
  margin-left: auto;
  flex-shrink: 0;
  justify-content: flex-end;
  min-width: 160px;
}

/* ── Cookie 获取引导 ── */
.cookie-guide {
  margin-top: 4px;
  font-size: 13px;
  color: var(--text-muted);
}

.cookie-guide summary {
  cursor: pointer;
  user-select: none;
  color: var(--accent);
  width: fit-content;
}

.cookie-guide__steps {
  margin: 10px 0 0;
  padding-left: 20px;
  display: flex;
  flex-direction: column;
  gap: 6px;
  color: var(--text-primary);
}

/* :deep() —— 第 2–4 步的词条值由 v-html 注入，拿不到 scoped 属性，
   普通后代选择器命中不了（同 bundles 的 calc-hint 说明）。 */
.cookie-guide__steps :deep(kbd) {
  padding: 1px 5px;
  border: 1px solid var(--border-soft);
  border-bottom-width: 2px;
  border-radius: 4px;
  font-size: 12px;
  background: var(--surface-inset, transparent);
}

.cookie-guide__steps :deep(code) {
  padding: 1px 4px;
  border-radius: 4px;
  background: var(--surface-inset, var(--bg-card));
  border: 1px solid var(--border-soft);
  font-size: 12px;
}

.cookie-guide__notes {
  margin-top: 8px;
  font-size: 12px;
}

/* ── 绑定风险弹窗正文 ── */
.risk-body {
  display: flex;
  flex-direction: column;
  gap: 6px;
  font-size: 13px;
  line-height: 1.7;
  color: var(--text-secondary);
}

.risk-body__label {
  margin-top: 6px;
  font-weight: 600;
  color: var(--text-primary);
}

.risk-body__label:first-child {
  margin-top: 0;
}

.risk-body__list {
  margin: 0;
  padding-left: 18px;
  display: flex;
  flex-direction: column;
  gap: 5px;
}

/* 差异化：每条 = 加粗关键词 + 短说明，说明用次级色退后一层；
   核心风险条目（is-danger）关键词用语义红 */
.risk-body__lead {
  font-weight: 600;
  color: var(--text-primary);
  margin-right: 6px;
}

.risk-body__rest {
  color: var(--text-secondary);
}

.risk-body__list li.is-danger .risk-body__lead {
  color: var(--danger);
}

/* 标红同意勾选：勾选后确定键才可用（每次打开重新勾选） */
.risk-consent {
  margin-top: 12px;
}

.risk-consent__text {
  color: var(--danger);
  font-weight: 600;
  line-height: 1.6;
}
</style>
