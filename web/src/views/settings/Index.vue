<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRouter, useRoute } from 'vue-router'

import {
  alertsApi,
  invalidateGetCache,
  notificationsApi,
  settingsApi,
  systemApi,

  type NotificationPrefs,
  type NotificationPrefsUpdate,
  type NotificationStats,
  type SettingsPayload,
  type BackupItem,
  type SecurityStatus,
  type SmtpConfigPayload,
} from '@/api/client'
import { useI18n, type MessageKey } from '@/locales'

import { useSettingsStore } from '@/stores/settings'
import { useTourStore } from '@/stores/tour'
import { usePageTabs } from '@/composables/usePageTabs'
import { useReportFiles } from '@/composables/useReportFiles'
import { pageTabs } from '@/stores/pageTabs'

import { pluginsChangedEvent } from '@/lib/pluginsApi'
import { errorText } from '@/lib/errorText'

import {
  HlButton, HlIcon, HlInput, HlNewBadge, HlPopconfirm, HlSelect, HlSkeleton, HlSpinner, HlSwitch, HlTabs, message,
} from '@/components/ui'
import { newFeatureHintKey, useNewFeatureSeen } from '@/lib/newFeatures'
import PluginsSettings from '@/components/business/PluginsSettings.vue'
import AccentPicker from '@/components/AccentPicker.vue'
import HelpDiagnostics from './HelpDiagnostics.vue'
import LocalPluginsCard from './LocalPluginsCard.vue'

const { t } = useI18n()

const loading = ref(true)
const errorMsg = ref('')

/* 产品导览手动重开（首次启动已自动弹过）：开的是 App.vue 里那个全局实例，
   本页不自己挂浮层——页面实例会被导览第一步的 router.push 卸载 */
const tour = useTourStore()

const router = useRouter()
const route = useRoute()

/* ── 数据备份（VACUUM INTO 在线快照：不占用库文件、含 WAL 已提交事务）── */
const backups = ref<BackupItem[]>([])
const backingUp = ref(false)
const verifyingName = ref('')
const restoringName = ref('')
const removingName = ref('')

function fmtSize(bytes: number): string {
  return bytes >= 1024 * 1024 ? `${(bytes / 1024 / 1024).toFixed(1)} MB` : `${(bytes / 1024).toFixed(0)} KB`
}

async function loadBackups() {
  try {
    const data = await systemApi.backupList()
    backups.value = data.items
  } catch {
    /* 列表失败不阻塞设置页 */
  }
}

async function createBackup() {
  backingUp.value = true
  const finish = message.loading(t('settings.backup.creating'))
  try {
    const res = await systemApi.backupCreate()
    if (!res.integrityOk) {
      message.error(t('settings.toast.backupVerifyFailed', { name: res.name }))
      await loadBackups()
      return
    }
    message.success(
      t('settings.toast.backupCreated', {
        name: res.name,
        size: fmtSize(res.sizeBytes),
        games: res.games,
      }),
    )
    await loadBackups()
  } catch (e) {
    message.error(errorText(e))
  } finally {
    finish()
    backingUp.value = false
  }
}

async function verifyBackup(name: string, deep = false) {
  verifyingName.value = name
  const finish = message.loading(t('settings.backup.verifying'))
  try {
    const res = await systemApi.backupVerify(name, deep)
    if (res.integrityOk) {
      message.success(
        t(deep ? 'settings.toast.backupVerifiedDeep' : 'settings.toast.backupVerified', {
          name,
          games: res.games,
        }),
      )
    } else {
      message.error(t('settings.toast.backupVerifyFailed', { name }))
    }
  } catch (e) {
    message.error(errorText(e))
  } finally {
    finish()
    verifyingName.value = ''
  }
}

/* 回收空闲空间：删数据/删索引留下的空页交还磁盘；期间写入暂停、大库是分钟级 */
const compacting = ref(false)
const compactArmed = ref(false)
let compactArmTimer: ReturnType<typeof setTimeout> | null = null

async function compactDb() {
  if (!compactArmed.value) {
    compactArmed.value = true
    if (compactArmTimer) clearTimeout(compactArmTimer)
    compactArmTimer = setTimeout(() => (compactArmed.value = false), 3000)
    return
  }
  if (compactArmTimer) clearTimeout(compactArmTimer)
  compactArmed.value = false
  compacting.value = true
  const finish = message.loading(t('settings.backup.compacting'))
  try {
    const res = await systemApi.compactDb()
    message.success(t('settings.toast.compactDone', { size: fmtSize(res.freedBytes) }))
    await load()
  } catch (e) {
    message.error(errorText(e))
  } finally {
    finish()
    compacting.value = false
  }
}

/* 恢复两段确认：第一次点变红「确认恢复」，3s 内再点才执行（防误触） */
const restoreArmedName = ref('')
let restoreArmTimer: ReturnType<typeof setTimeout> | null = null

function armRestore(name: string) {
  restoreArmedName.value = name
  if (restoreArmTimer) clearTimeout(restoreArmTimer)
  restoreArmTimer = setTimeout(() => (restoreArmedName.value = ''), 3000)
}

async function restoreBackup(name: string) {
  if (restoreArmedName.value !== name) {
    armRestore(name)
    return
  }
  if (restoreArmTimer) clearTimeout(restoreArmTimer)
  restoreArmedName.value = ''
  restoringName.value = name
  const finish = message.loading(t('settings.backup.restoring'))
  try {
    const res = await systemApi.backupRestore(name)
    if (!res.restored || res.rolledBack) {
      message.error(t('settings.backup.restoreFailed'))
    } else {
      message.success(t('settings.toast.backupRestored', { name }))
      await load()
    }
  } catch (e) {
    message.error(errorText(e))
  } finally {
    finish()
    restoringName.value = ''
  }
}

async function removeBackup(name: string) {
  removingName.value = name
  try {
    await systemApi.backupRemove(name)
    message.success(t('settings.toast.backupRemoved', { name }))
    await loadBackups()
  } catch (e) {
    message.error(errorText(e))
  } finally {
    removingName.value = ''
  }
}

/* ── 应用更新 ──
 * 更新交互已全部收进全局更新弹窗（components/business/UpdateDialog.vue），
 * 常驻提示由顶部状态胶囊的更新活动承担，本页不设常驻更新面板。
 * 手动「检查更新」入口在「关于」页版本徽标旁。 */

/* ── 更新行为开关 ──
 * 提示/静默两个开关已随更新面板一起移进全局更新弹窗；本页只留备份开关
 * （null 未拉到按「开」处理——与后端默认值一致，UI 不会闪错态）。 */
const settingsStore = useSettingsStore()
const backupAutoOn = computed(() => settingsStore.backupAuto !== false)
const backupToggling = ref(false)
const sidebarExpandAllOn = computed(() => settingsStore.sidebarExpandAll)
const sidebarExpandToggling = ref(false)
const showNewBadgesOn = computed(() => settingsStore.showNewBadges)
const showNewBadgesToggling = ref(false)

async function toggleSidebarExpandAll(on: boolean) {
  if (sidebarExpandToggling.value) return
  sidebarExpandToggling.value = true
  try {
    const ok = await settingsStore.setSidebarExpandAll(on)
    if (ok) message.success(t(on ? 'settings.sidebar.expandAllOn' : 'settings.sidebar.expandAllOff'))
    else message.error(t('settings.update.switchFailed'))
  } finally {
    sidebarExpandToggling.value = false
  }
}

async function toggleShowNewBadges(on: boolean) {
  dismissNewBadgesNew()
  if (showNewBadgesToggling.value) return
  showNewBadgesToggling.value = true
  try {
    const ok = await settingsStore.setShowNewBadges(on)
    if (ok) message.success(t(on ? 'settings.sidebar.showNewBadgesOn' : 'settings.sidebar.showNewBadgesOff'))
    else message.error(t('settings.update.switchFailed'))
  } finally {
    showNewBadgesToggling.value = false
  }
}

async function toggleBackupAuto(on: boolean) {
  if (backupToggling.value) return
  backupToggling.value = true
  try {
    const ok = await settingsStore.setBackupAuto(on)
    if (ok) message.success(t(on ? 'settings.backup.autoOn' : 'settings.backup.autoOff'))
    else message.error(t('settings.update.switchFailed'))
  } finally {
    backupToggling.value = false
  }
}

/* ── 局域网访问（LAN）：开关 + 访问密码 + 本机地址投影 ──
 * 密码只写不回读：输入框永不预填服务端回显值；忘记密码即在本机此处设新密
 * （无需旧密码），改密或清密都会吊销既有解锁会话。本机地址来自桌面宿主桥。 */
const lanEnabled = ref(false)
const lanForced = ref(false)
const lanHasPassword = ref(false)
const lanPasswordSource = ref<'user' | 'env' | 'none'>('none')
const lanBusy = ref(false)
const lanPassword = ref('')
const lanHosts = ref<string[]>([])
const lanBindScope = ref<'loopback' | 'lan'>('loopback')
const lanEnvHostForced = ref(false)
const lanTlsMode = ref<'self_signed' | 'custom' | ''>('')
const lanTlsFingerprint = ref('')

const lanAccessHint = computed(() => {
  if (lanForced.value) return t('settings.lan.forcedHint')
  return t(lanHasPassword.value ? 'settings.lan.enabledHint' : 'settings.lan.noPasswordWarning')
})

const lanBindScopeOptions = computed(() => [
  { label: t('settings.lan.scopeLoopback'), value: 'loopback' },
  { label: t('settings.lan.scopeLan'), value: 'lan' },
])

const lanPasswordStateLabel = computed(() =>
  lanPasswordSource.value === 'user'
    ? t('settings.lan.stateUser')
    : lanPasswordSource.value === 'env'
      ? t('settings.lan.stateEnv')
      : t('settings.lan.stateNone'),
)

function applyLanPayload(data: SettingsPayload) {
  if (!data.lan_access) return
  lanEnabled.value = data.lan_access.enabled
  lanForced.value = data.lan_access.env_forced
  lanHasPassword.value = data.lan_access.has_password
  lanPasswordSource.value =
    data.lan_access.password_source ?? (data.lan_access.has_password ? 'user' : 'none')
  lanTlsMode.value = data.lan_access.tls_mode ?? ''
  lanTlsFingerprint.value = data.lan_access.tls_fingerprint ?? ''
  lanBindScope.value = data.lan_access.bind_scope ?? 'loopback'
  lanEnvHostForced.value = data.lan_access.env_host_forced ?? false
}

async function saveLanBindScope(scope: 'loopback' | 'lan') {
  if (lanBusy.value || lanEnvHostForced.value || scope === lanBindScope.value) return
  lanBusy.value = true
  try {
    const data = await settingsApi.update({ lan_access: { bind_scope: scope } })
    applyLanPayload(data)
    message.success(t('settings.lan.scopeChanged'))
  } catch (e) {
    applyLanPayload(await settingsApi.get())
    message.error(errorText(e))
  } finally {
    lanBusy.value = false
  }
}

async function saveLanEnabled(on: boolean) {
  if (lanBusy.value || lanForced.value) return
  lanBusy.value = true
  try {
    const data = await settingsApi.update({ lan_access: { enabled: on } })
    applyLanPayload(data)
    message.success(t(on ? 'settings.lan.onPost' : 'settings.lan.offPost'))
  } catch (e) {
    message.error(errorText(e))
  } finally {
    lanBusy.value = false
  }
}

async function saveLanPassword() {
  const pwd = lanPassword.value.trim()
  if (lanBusy.value || pwd.length < 8) return
  lanBusy.value = true
  try {
    const data = await settingsApi.update({ lan_access: { password: pwd } })
    applyLanPayload(data)
    lanPassword.value = ''
    message.success(t('settings.lan.passwordSaved'))
  } catch (e) {
    message.error(errorText(e))
  } finally {
    lanBusy.value = false
  }
}

async function clearLanPassword() {
  if (lanBusy.value) return
  lanBusy.value = true
  try {
    const data = await settingsApi.update({ lan_access: { password: '' } })
    applyLanPayload(data)
    message.success(t('settings.lan.passwordCleared'))
  } catch (e) {
    message.error(errorText(e))
  } finally {
    lanBusy.value = false
  }
}

async function loadLanHosts() {
  const bridge = (
    window as unknown as {
      pywebview?: { api?: { lan_hosts?: () => Promise<{ hosts?: string[] }> } }
    }
  ).pywebview
  if (!bridge?.api?.lan_hosts) return
  try {
    const res = await bridge.api.lan_hosts()
    lanHosts.value = res.hosts ?? []
  } catch {
    /* 宿主不支持：保持通用指引文案 */
  }
}

async function load() {
  loading.value = true
  errorMsg.value = ''
  /* 数据来源互不依赖：主表单数据先发出，备份列表并行跟进吞错，骨架屏只等主数据 */
  const main = settingsApi.get()
  void loadBackups()
  try {
    const data: SettingsPayload = await main
    applyLanPayload(data)
  } catch (e) {
    errorMsg.value = e instanceof Error ? e.message : String(e)
  } finally {
    loading.value = false
  }
}

// ─── 价格事件通知 ─────────────────────────────────────────────
// 类别是用户面分类（价格变化 / 历史低价 / 可购买状态 / 免费与下架），
// 内部事件枚举不出现在界面上。通知默认关闭：SMTP 配好也不会自动开。

const notifyPrefs = ref<NotificationPrefs | null>(null)
const notifyStats = ref<NotificationStats | null>(null)
const notifyBusy = ref(false)
const notifyTesting = ref(false)

async function loadNotifications() {
  try {
    const [prefs, stats] = await Promise.all([
      notificationsApi.prefs(),
      notificationsApi.stats(),
    ])
    notifyPrefs.value = prefs
    notifyStats.value = stats
  } catch (e) {
    message.error(errorText(e))
  }
}

async function patchNotifications(patch: NotificationPrefsUpdate) {
  notifyBusy.value = true
  try {
    await notificationsApi.updatePrefs(patch)
    await loadNotifications()
  } catch (e) {
    message.error(errorText(e))
    // 失败回读：不让开关停在错的那一侧
    await loadNotifications()
  } finally {
    notifyBusy.value = false
  }
}

/** 通知是否真的可用——开关开了但出口没配好，界面必须说清楚 */
const notifyUsesPlugin = computed(() => notifyPrefs.value?.delivery?.kind === 'plugin')
const notifyReady = computed(() => notifyPrefs.value?.delivery?.configured ?? !!notifyPrefs.value?.smtp.configured)
const notifyStateIsBad = computed(() => {
  const status = notifyPrefs.value?.lastDelivery?.status
  return !notifyReady.value || status === 'failed' || status === 'unknown'
})

const notifyStateKey = computed<MessageKey>(() => {
  const prefs = notifyPrefs.value
  if (!prefs) return 'settings.notification.off'
  const last = prefs.lastDelivery
  if (last?.status === 'unknown') return notifyUsesPlugin.value ? 'plugins.deliveryUnknown' : 'settings.notification.lastUnknown'
  if (!notifyReady.value) return notifyUsesPlugin.value ? 'plugins.deliveryMissing' : 'settings.notification.smtpMissing'
  if (!prefs.enabled) return 'settings.notification.off'
  if (last?.status === 'delivered') return notifyUsesPlugin.value ? 'plugins.deliveryOk' : 'settings.notification.lastOk'
  if (last?.status === 'failed') {
    return last.retryable
      ? 'settings.notification.lastRetryable'
      : notifyUsesPlugin.value ? 'plugins.deliveryFailed' : 'settings.notification.lastPermanent'
  }
  return 'settings.notification.on'
})

const notifyStateParams = computed(() => {
  const last = notifyPrefs.value?.lastDelivery
  if (!last) return undefined
  return {
    time: last.at ? last.at.slice(5, 16).replace('T', ' ') : '—',
    reason: last.reason ?? '',
    n: last.attempts ?? 0,
  }
})

async function sendTestNotification() {
  notifyTesting.value = true
  const finish = message.loading(t('settings.notification.testing'))
  try {
    const { ok } = await notificationsApi.test()
    if (ok) message.success(t('settings.notification.testSent'))
    else message.error(t('settings.notification.testFailed'))
  } catch (e) {
    // 400 = SMTP 配置 / 凭据错误：必须让用户看到，不能显示成功
    message.error(errorText(e))
  } finally {
    finish()
    notifyTesting.value = false
  }
}

/* ── SMTP 出口配置（本卡折叠面；提醒页「邮件设置」深链 ?s=notification 的落点）──
 * 密码仅存本地；GET/PUT 返回的 password 都是掩码，表单留空 = 沿用已存授权码。 */
const smtpOpen = ref(false)
const smtpSaving = ref(false)
const smtpTesting = ref(false)
const smtpMaskedPassword = ref('')
const smtpTestResult = ref<{ ok: boolean; text: string } | null>(null)
const smtpForm = ref({ host: '', portText: '', user: '', password: '', toAddr: '', useSsl: true })

const SMTP_PRESETS = [
  { id: 'qq', labelKey: 'settings.notification.smtpPresetQq', host: 'smtp.qq.com', port: '465', useSsl: true },
  { id: '163', labelKey: 'settings.notification.smtpPreset163', host: 'smtp.163.com', port: '465', useSsl: true },
  { id: 'gmail', labelKey: 'settings.notification.smtpPresetGmail', host: 'smtp.gmail.com', port: '587', useSsl: false },
  { id: 'outlook', labelKey: 'settings.notification.smtpPresetOutlook', host: 'smtp-mail.outlook.com', port: '587', useSsl: false },
] as const

const smtpEncryptOptions = computed(() => [
  { label: t('alerts.smtp.ssl'), value: 'ssl' },
  { label: t('alerts.smtp.starttls'), value: 'starttls' },
])
const smtpSslMode = computed({
  get: () => (smtpForm.value.useSsl ? 'ssl' : 'starttls'),
  set: (v: string | number | Array<string | number>) => {
    const nextSsl = v === 'ssl'
    smtpForm.value.useSsl = nextSsl
    const port = smtpForm.value.portText.trim()
    if (!port || port === '465' || port === '587') {
      smtpForm.value.portText = nextSsl ? '465' : '587'
    }
  },
})

function applySmtpPreset(preset: (typeof SMTP_PRESETS)[number]) {
  smtpForm.value.host = preset.host
  smtpForm.value.portText = preset.port
  smtpForm.value.useSsl = preset.useSsl
}
const smtpPasswordPlaceholder = computed(() =>
  smtpMaskedPassword.value
    ? t('alerts.smtp.passwordConfigured', { masked: smtpMaskedPassword.value })
    : t('alerts.smtp.passwordPlaceholder'),
)

async function toggleSmtpPanel(open?: boolean) {
  smtpOpen.value = open ?? !smtpOpen.value
  if (!smtpOpen.value) return
  smtpTestResult.value = null
  try {
    invalidateGetCache('/alerts/smtp')
    const cfg = await alertsApi.getSmtp()
    smtpForm.value = {
      host: cfg.host,
      portText: String(cfg.port),
      user: cfg.user,
      password: '',
      toAddr: cfg.toAddr,
      useSsl: cfg.useSsl,
    }
    smtpMaskedPassword.value = cfg.password
  } catch (e) {
    message.error(errorText(e))
  }
}

function smtpPayload(): SmtpConfigPayload {
  const port = Number(smtpForm.value.portText.trim())
  return {
    host: smtpForm.value.host.trim(),
    port: Number.isInteger(port) ? port : 0,
    user: smtpForm.value.user.trim(),
    password: smtpForm.value.password,
    toAddr: smtpForm.value.toAddr.trim(),
    useSsl: smtpForm.value.useSsl,
  }
}

async function saveSmtp() {
  smtpSaving.value = true
  smtpTestResult.value = null
  try {
    const cfg = await alertsApi.updateSmtp(smtpPayload())
    smtpForm.value.host = cfg.host
    smtpForm.value.portText = String(cfg.port)
    smtpForm.value.user = cfg.user
    smtpForm.value.toAddr = cfg.toAddr
    smtpForm.value.useSsl = cfg.useSsl
    smtpForm.value.password = ''
    smtpMaskedPassword.value = cfg.password
    // GET /notifications/* 有 60s 时间窗缓存：不失效则状态区仍旧显示未配置
    invalidateGetCache('/notifications/prefs')
    invalidateGetCache('/notifications/stats')
    await loadNotifications()
    message.success(t('alerts.toast.smtpSaved'))
  } catch (e) {
    message.error(errorText(e))
  } finally {
    smtpSaving.value = false
  }
}

async function testSmtpForm() {
  smtpTesting.value = true
  smtpTestResult.value = null
  const finish = message.loading(t('settings.notification.testing'))
  try {
    const { ok } = await alertsApi.testSmtp(smtpPayload())
    const text = t(ok ? 'settings.notification.smtpTestOk' : 'settings.notification.testFailed')
    smtpTestResult.value = { ok, text }
    message[ok ? 'success' : 'error'](text)
  } catch (e) {
    smtpTestResult.value = { ok: false, text: errorText(e) }
    message.error(smtpTestResult.value.text)
  } finally {
    finish()
    smtpTesting.value = false
  }
}

const { activeTab, tabItems } = usePageTabs('/settings')
const { show: showNewBadgesNew, dismiss: dismissNewBadgesNew } = useNewFeatureSeen(
  'settings.newBadges',
  settingsStore,
  () => activeTab.value === 'general',
)

/* 迁出分节的旧深链直接改道新页 */
const MOVED_SECTION_ROUTES: Record<string, string> = {
  steamAccount: '/account',
  account: '/account',
  toolbox: '/toolbox',
}

function applyQuerySection(s: string) {
  const moved = MOVED_SECTION_ROUTES[s]
  if (moved) {
    void router.replace({ path: moved })
    return
  }
  if (pageTabs['/settings']!.some(x => x.key === s)) {
    if (s === 'notification') void toggleSmtpPanel(true)
    return
  }
  // 分节卡异步加载会持续改变页高，落点需滚动后两次收敛，否则停在目标上方
  void nextTick(() => revealQuerySection(s))
}

/* 深链锚点：?s= → 页签 + data-section 定位（缺省前缀回退）。
 * ?s= 同时是侧栏子项切换页签的通道（stores/pageTabs 约定）。 */
function scrollToQuerySection(s: string) {
  const sel = (v: string) => `[data-section="${CSS.escape(v)}"]`
  const el =
    document.querySelector<HTMLElement>(sel(`settings.section.${s}`)) ??
    document.querySelector<HTMLElement>(sel(s)) ??
    document.querySelector<HTMLElement>(`[data-section^="${CSS.escape(s)}"]`)
  el?.scrollIntoView({ behavior: 'smooth', block: 'start' })
}
function revealQuerySection(s: string) {
  scrollToQuerySection(s)
  window.setTimeout(() => scrollToQuerySection(s), 800)
  window.setTimeout(() => scrollToQuerySection(s), 1800)
}
watch(
  () => route.query.s,
  (s) => {
    if (route.path === '/settings' && typeof s === 'string' && s) applyQuerySection(s)
  },
)

/* ── 数据与安全（密钥保护 + 加密导出）──
 * 保护方式切换会在后端做全库换钥重加密，耗时与库内凭据条数相关：期间禁用按钮，
 * 成功后才刷新状态。口令模式下 `locked` 为真时凭据不可读写，导出会直接失败。 */
const securityStatus = ref<SecurityStatus | null>(null)
const securityMode = ref<SecurityStatus['mode']>('legacy')
const securityBusy = ref(false)
const newPassphrase = ref('')
const currentPassphrase = ref('')
const unlockPassphrase = ref('')

const securityModeOptions = computed(() => {
  const options: { value: string; label: string }[] = [
    { value: 'legacy', label: t('settings.security.modeLegacy') },
    { value: 'passphrase', label: t('settings.security.modePassphrase') },
  ]
  if (securityStatus.value?.dpapi_available)
    options.splice(1, 0, { value: 'dpapi', label: t('settings.security.modeDpapi') })
  return options
})

function securityModeLabel(mode: SecurityStatus['mode']): string {
  if (mode === 'dpapi') return t('settings.security.modeDpapi')
  if (mode === 'passphrase') return t('settings.security.modePassphrase')
  return t('settings.security.modeLegacy')
}

const securityModeHint = computed(() => {
  const m = securityStatus.value?.mode
  if (m === 'dpapi') return t('settings.security.modeDpapiHint')
  if (m === 'passphrase') return t('settings.security.modePassphraseHint')
  return t('settings.security.modeLegacyHint')
})

async function loadSecurity() {
  try {
    const st = await systemApi.securityStatus()
    securityStatus.value = st
    securityMode.value = st.mode
  } catch {
    /* 状态读取失败不阻塞设置页 */
  }
}

async function applySecurityMode() {
  if (securityMode.value === securityStatus.value?.mode) return
  if (securityMode.value === 'passphrase' && newPassphrase.value.length < 6) {
    message.error(t('settings.security.passphraseTooShort'))
    return
  }
  securityBusy.value = true
  try {
    const res = await systemApi.securitySetMode(
      securityMode.value,
      newPassphrase.value || undefined,
      currentPassphrase.value || undefined,
    )
    securityStatus.value = res.security
    securityMode.value = res.security.mode
    newPassphrase.value = ''
    currentPassphrase.value = ''
    message.success(t('settings.security.modeChanged'))
    await load()
  } catch (e) {
    securityMode.value = securityStatus.value?.mode ?? 'legacy'
    message.error(errorText(e))
  } finally {
    securityBusy.value = false
  }
}

async function doUnlock() {
  securityBusy.value = true
  try {
    const res = await systemApi.securityUnlock(unlockPassphrase.value)
    securityStatus.value = res.security
    unlockPassphrase.value = ''
    message.success(t('settings.security.unlocked'))
    await load()
  } catch (e) {
    message.error(errorText(e))
  } finally {
    securityBusy.value = false
  }
}

async function doLock() {
  securityBusy.value = true
  try {
    const res = await systemApi.securityLock()
    securityStatus.value = res.security
    message.success(t('settings.security.lockedToast'))
  } catch (e) {
    message.error(errorText(e))
  } finally {
    securityBusy.value = false
  }
}

/* 加密导出：导出文件列表与口令（口令不落库，仅本次提交用） */
const exportPassword = ref('')
const {
  items: exportItems, creating: exporting, removingName: removingExportName, listState: exportListState,
  loadList: loadExports, generate, removeReport: removeExport,
} = useReportFiles('data')

async function createExport() {
  if (exportPassword.value.length < 6) {
    message.error(t('settings.export.pwTooShort'))
    return
  }
  await generate(async () => {
    const res = await systemApi.exportCreate(exportPassword.value)
    exportPassword.value = ''
    return t('settings.export.done', { name: res.name, size: fmtSize(res.sizeBytes) })
  })
}

onMounted(() => {
  /* 更新开关存在 settings store（启动逻辑与侧栏红点共用）：本页也要保证它拉到过
     ——深链直接进本页时 App 外壳虽会 load，但失败重试的兜底放在这里更稳。 */
  void settingsStore.load()
  void load().then(() => {
    // 分节卡在 loading 结束后才挂载：深链 ?s= 必须等渲染完再滚
    const s = route.query.s
    if (typeof s === 'string' && s) void nextTick(() => applyQuerySection(s))
  })
  void loadNotifications()
  window.addEventListener(pluginsChangedEvent, loadNotifications)
  void loadSecurity()
  void loadLanHosts()

})

onUnmounted(() => {
  window.removeEventListener(pluginsChangedEvent, loadNotifications)
})
</script>

<template>
  <section class="settings-page">
    <div v-if="errorMsg" class="card" style="padding: 12px 16px; border-color: var(--danger-a40)">
      <span class="tag tag--danger">{{ errorMsg }}</span>
    </div>

    <div v-if="loading" class="hl-loading-pane">
      <HlSkeleton variant="text" :count="1" :rows="6" />
    </div>

    <template v-else>
      <HlTabs v-model="activeTab" :tabs="tabItems" class="settings-tabs">
        <!-- 通用：侧边栏导航 + 产品导览重放 -->
        <div v-if="activeTab === 'general'" class="tab-stack">
          <div class="card settings-card" data-section="settings.section.accent">
            <div class="section-title">{{ t('settings.section.accent') }}</div>
            <AccentPicker />
          </div>
          <div class="card settings-card" data-section="settings.section.sidebar">
            <div class="section-title">{{ t('settings.section.sidebar') }}</div>
            <div class="section-desc">{{ t('settings.sidebar.desc') }}</div>
            <div class="settings-row">
              <div class="settings-row__line">
                <HlSwitch
                  :model-value="sidebarExpandAllOn"
                  accent
                  :disabled="sidebarExpandToggling"
                  :label="t('settings.sidebar.expandAllLabel')"
                  @update:model-value="toggleSidebarExpandAll"
                />
              </div>
              <div class="section-desc">{{ t('settings.sidebar.expandAllHint') }}</div>
            </div>
            <div class="settings-row">
              <div class="settings-row__line">
                <HlSwitch
                  :model-value="showNewBadgesOn"
                  accent
                  :disabled="showNewBadgesToggling"
                  :label="t('settings.sidebar.showNewBadgesLabel')"
                  @update:model-value="toggleShowNewBadges"
                />
                <HlNewBadge
                  v-if="showNewBadgesNew"
                  size="sm"
                  :hint="t(newFeatureHintKey('settings.newBadges'))"
                />
              </div>
              <div class="section-desc">{{ t('settings.sidebar.showNewBadgesHint') }}</div>
            </div>
          </div>

          <!-- 产品导览：首次启动自动展示过，这里手动重开（幂等） -->
      <div class="card settings-card" data-section="settings.section.tour">
        <div class="section-title">{{ t('settings.section.tour') }}</div>
        <div class="section-desc">{{ t('settings.tour.desc') }}</div>
        <HlButton size="sm" @click="tour.show()">{{ t('settings.tour.replay') }}</HlButton>
      </div>

        </div>

        <!-- 通知：偏好 + SMTP 出口 -->
        <div v-if="activeTab === 'notification'" class="tab-stack">      <!-- 应用更新不设常驻面板：常驻提示在顶部状态胶囊，交互收进全局更新弹窗 -->

      <!-- 价格事件通知：总开关 + 用户类别 + 静默窗 + 出口状态 + 测试邮件。
           类别是用户面分类，内部事件枚举不出现在这里。 -->
      <div class="card settings-card" data-section="settings.section.notification">
        <div class="section-title">{{ t('settings.section.notification') }}</div>
        <div class="section-desc">{{ t(notifyUsesPlugin ? 'plugins.deliveryDescription' : 'settings.notification.desc') }}</div>

        <div class="settings-row">
          <div class="settings-row__line">
            <HlSwitch
              :model-value="!!notifyPrefs?.enabled"
              accent
              :disabled="notifyBusy || !notifyPrefs"
              :label="t('settings.notification.enabledLabel')"
              @update:model-value="(on: boolean) => patchNotifications({ enabled: on })"
            />
          </div>
          <div class="section-desc">{{ t('settings.notification.enabledHint') }}</div>
        </div>

        <div class="settings-row">
          <div class="section-desc notify-cat-label">
            {{ t('settings.notification.categoriesLabel') }}
          </div>
          <div class="settings-row__line notify-cats">
            <HlSwitch
              v-for="cat in notifyPrefs?.categories || []"
              :key="cat.key"
              :model-value="cat.enabled"
              accent
              :disabled="notifyBusy || !notifyPrefs?.enabled"
              :label="cat.label"
              @update:model-value="
                (on: boolean) => patchNotifications({ categories: { [cat.key]: on } })
              "
            />
          </div>
          <div class="section-desc">{{ t('settings.notification.categoriesHint') }}</div>
        </div>

        <div class="settings-row">
          <div class="settings-row__line">
            <HlSwitch
              :model-value="!!notifyPrefs?.quietEnabled"
              accent
              :disabled="notifyBusy || !notifyPrefs?.enabled"
              :label="t('settings.notification.quietLabel')"
              @update:model-value="(on: boolean) => patchNotifications({ quietEnabled: on })"
            />
          </div>
          <div v-if="notifyPrefs?.quietEnabled" class="settings-row__line notify-times">
            <HlInput
              :model-value="notifyPrefs?.quietStart || '23:00'"
              type="time"
              :disabled="notifyBusy"
              @update:model-value="(v: string) => patchNotifications({ quietStart: v })"
            />
            <span class="notify-times__sep">–</span>
            <HlInput
              :model-value="notifyPrefs?.quietEnd || '08:00'"
              type="time"
              :disabled="notifyBusy"
              @update:model-value="(v: string) => patchNotifications({ quietEnd: v })"
            />
          </div>
          <div class="section-desc">{{ t('settings.notification.quietHint') }}</div>
        </div>

        <div class="settings-row">
          <div class="settings-row__line">
            <HlSwitch
              :model-value="!!notifyPrefs?.includeDetails"
              accent
              :disabled="notifyBusy || !notifyPrefs?.enabled"
              :label="t(notifyUsesPlugin ? 'plugins.includeDetails' : 'settings.notification.detailsLabel')"
              @update:model-value="(on: boolean) => patchNotifications({ includeDetails: on })"
            />
          </div>
        </div>

        <!-- 状态：出口是否可用 + 最近一次投递结果（不展示任何凭据） -->
        <div class="settings-row">
          <div class="notify-status" :class="{ 'is-bad': notifyStateIsBad }">
            <span class="notify-status__dot" />
            <span>{{ t(notifyStateKey, notifyStateParams) }}</span>
            <HlButton
              v-if="notifyStateKey === 'settings.notification.smtpMissing'"
              variant="text"
              size="sm"
              @click="toggleSmtpPanel(true)"
            >
              {{ t('settings.notification.smtpConfigure') }}
            </HlButton>
          </div>
          <div class="section-desc">
            {{ t('plugins.currentChannel', { name: notifyUsesPlugin ? notifyPrefs?.delivery?.name || t('plugins.title') : t('plugins.email') }) }}
          </div>
          <div v-if="!notifyUsesPlugin && notifyPrefs?.smtp.configured" class="section-desc">
            {{ t('settings.notification.smtpInfo', {
              host: notifyPrefs.smtp.host,
              port: notifyPrefs.smtp.port,
              user: notifyPrefs.smtp.userMasked,
            }) }}
            <template v-if="!notifyPrefs.smtp.hasPassword">
              · {{ t('settings.notification.smtpNoPassword') }}
            </template>
          </div>
          <div v-if="notifyStats && notifyStats.total > 0" class="section-desc">
            {{ t('settings.notification.stats', {
              delivered: notifyStats.delivered,
              failed: notifyStats.failed,
              retryable: notifyStats.retryable,
            }) }}
          </div>
          <div v-if="notifyStats && notifyStats.unknown > 0" class="section-desc">
            {{ t(notifyUsesPlugin ? 'plugins.deliveryUnknownCount' : 'settings.notification.unknownCount', { unknown: notifyStats.unknown }) }}
          </div>
        </div>

        <!-- SMTP 出口配置（默认收起，不占主开关层级）：测试只验连通不落库，保存才生效 -->
        <div class="settings-row">
          <div class="settings-row__line">
            <HlButton variant="text" size="sm" :aria-expanded="smtpOpen" @click="toggleSmtpPanel()">
              <HlIcon :name="smtpOpen ? 'chevron-down' : 'chevron-right'" />
              {{ t('settings.notification.smtpPanel') }}
            </HlButton>
          </div>
          <div v-if="smtpOpen" class="smtp-form">
            <div class="section-desc">{{ t('alerts.smtp.desc') }}</div>
            <div class="smtp-presets">
              <span class="smtp-presets__label">{{ t('settings.notification.smtpPresets') }}</span>
              <HlButton
                v-for="preset in SMTP_PRESETS"
                :key="preset.id"
                size="sm"
                variant="text"
                @click="applySmtpPreset(preset)"
              >
                {{ t(preset.labelKey) }}
              </HlButton>
            </div>
            <div class="settings-row__line">
              <HlInput
                v-model="smtpForm.host"
                :placeholder="t('alerts.smtp.hostPlaceholder', { host: 'smtp.example.com' })"
                class="smtp-form__host"
              />
              <HlInput v-model="smtpForm.portText" placeholder="465" class="smtp-form__port" />
            </div>
            <div class="settings-row__line">
              <HlInput
                v-model="smtpForm.user"
                :placeholder="t('alerts.smtp.userPlaceholder', { email: 'user@example.com' })"
                class="smtp-form__input"
              />
            </div>
            <div class="settings-row__line">
              <HlInput
                v-model="smtpForm.password"
                type="password"
                :placeholder="smtpPasswordPlaceholder"
                class="smtp-form__input"
                @keydown.enter="saveSmtp"
              />
            </div>
            <div class="section-desc">{{ t('settings.notification.smtpAuthCodeHint') }}</div>
            <div class="settings-row__line">
              <HlInput
                v-model="smtpForm.toAddr"
                :placeholder="t('alerts.smtp.toAddrPlaceholder')"
                class="smtp-form__input"
                @keydown.enter="saveSmtp"
              />
              <HlSelect v-model="smtpSslMode" :options="smtpEncryptOptions" class="smtp-form__select" />
            </div>
            <div class="settings-row__line">
              <HlButton
                art="outline"
                tone="green"
                size="sm"
                :loading="smtpSaving"
                :disabled="smtpTesting"
                @click="saveSmtp"
              >
                {{ t('alerts.smtp.save') }}
              </HlButton>
              <HlButton
                art="outline"
                tone="blue"
                size="sm"
                :loading="smtpTesting"
                :disabled="smtpSaving"
                @click="testSmtpForm"
              >
                {{ t('alerts.smtp.test') }}
              </HlButton>
            </div>
            <div v-if="smtpTestResult" class="smtp-test-result" :class="{ 'is-bad': !smtpTestResult.ok }">
              {{ smtpTestResult.text }}
            </div>
            <div
              v-if="notifyPrefs?.smtp.configured && !notifyPrefs?.enabled"
              class="settings-row__line"
            >
              <HlButton
                size="sm"
                variant="primary"
                :loading="notifyBusy"
                @click="patchNotifications({ enabled: true })"
              >
                {{ t('settings.notification.smtpSavedEnableNow') }}
              </HlButton>
            </div>
          </div>
        </div>

        <div class="settings-row">
          <div class="settings-row__line">
            <HlButton
              art="outline"
              tone="green"
              size="sm"
              :loading="notifyTesting"
              :disabled="notifyBusy"
              @click="sendTestNotification"
            >
              {{ t('settings.notification.test') }}
            </HlButton>
          </div>
        </div>
      </div>

        </div>

        <!-- 数据与安全：备份 + 密钥托管 + 加密导出 -->
        <div v-if="activeTab === 'data'" class="tab-stack">      <!-- 数据备份（VACUUM INTO 在线快照） -->
      <div class="card settings-card" data-section="settings.section.backup">
        <div class="section-title">{{ t('settings.section.backup') }}</div>
        <div class="section-desc">{{ t('settings.backup.desc') }}</div>

        <div class="settings-row">
          <div class="settings-row__line">
            <HlSwitch
              :model-value="backupAutoOn"
              accent
              :disabled="backupToggling"
              :label="t('settings.backup.autoLabel')"
              :title="t('settings.backup.autoHint')"
              @update:model-value="toggleBackupAuto"
            />
          </div>
          <div class="section-desc">{{ t('settings.backup.autoHint') }}</div>
        </div>

        <div class="settings-row">
          <div class="settings-row__line">
            <HlButton art="outline" tone="blue" size="sm" :disabled="backingUp" :loading="backingUp" @click="createBackup">
              <HlIcon v-if="!backingUp" name="plus" />
              {{ backingUp ? t('settings.backup.snapshotting') : t('settings.backup.createNow') }}
            </HlButton>
            <HlButton
              art="outline"
              size="sm"
              :disabled="compacting || backingUp"
              :loading="compacting"
              :class="{ 'settings-backup-armed': compactArmed }"
              @click="compactDb"
            >
              {{
                compacting
                  ? t('settings.backup.compacting')
                  : compactArmed
                    ? t('settings.backup.confirmCompact')
                    : t('settings.backup.compact')
              }}
            </HlButton>
            <span class="section-desc" style="display: inline; margin-left: 8px">
              {{ t('settings.backup.count', { n: backups.length }) }}
            </span>
          </div>
          <div class="section-desc">{{ t('settings.backup.compactHint') }}</div>
        </div>

        <div v-if="backups.length" class="settings-backup-list">
          <div v-for="b in backups" :key="b.name" class="settings-backup-item">
            <span style="min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-family: var(--font-mono, monospace); font-size: 12px">
              {{ b.name }}
            </span>
            <span class="section-desc" style="flex-shrink: 0">{{ fmtSize(b.sizeBytes) }}</span>
            <span class="section-desc" style="flex-shrink: 0">
              {{ b.createdAt.replace('T', ' ').slice(0, 19) }}
            </span>
            <span class="settings-backup-actions">
              <HlButton
                variant="text"
                size="sm"
                :disabled="verifyingName === b.name"
                :loading="verifyingName === b.name"
                @click="verifyBackup(b.name)"
              >
                {{ verifyingName === b.name ? t('settings.backup.verifying') : t('settings.backup.verify') }}
              </HlButton>
              <HlButton
                variant="text"
                size="sm"
                :disabled="verifyingName === b.name"
                :title="t('settings.backup.verifyDeepHint')"
                @click="verifyBackup(b.name, true)"
              >
                {{ t('settings.backup.verifyDeep') }}
              </HlButton>
              <a data-jump
                class="settings-backup-download"
                :href="`/api/v1/system/backup/${encodeURIComponent(b.name)}/download`"
                download
                >{{ t('settings.backup.download') }}</a
              >
              <HlButton
                variant="text"
                size="sm"
                :disabled="restoringName === b.name || backingUp"
                :loading="restoringName === b.name"
                :class="{ 'settings-backup-armed': restoreArmedName === b.name }"
                @click="restoreBackup(b.name)"
              >
                {{
                  restoringName === b.name
                    ? t('settings.backup.restoring')
                    : restoreArmedName === b.name
                      ? t('settings.backup.confirmRestore')
                      : t('settings.backup.restore')
                }}
              </HlButton>
              <HlButton
                variant="text"
                size="sm"
                :disabled="removingName === b.name"
                :loading="removingName === b.name"
                @click="removeBackup(b.name)"
              >
                {{ removingName === b.name ? t('settings.backup.removing') : t('settings.backup.remove') }}
              </HlButton>
            </span>
          </div>
        </div>
        <div v-else class="section-desc">{{ t('settings.backup.empty') }}</div>
      </div>


      <!-- 数据与安全（凭据密钥托管 + 敏感数据加密导出） -->
      <div class="card settings-card" data-section="settings.section.security">
        <div class="section-title">{{ t('settings.section.security') }}</div>
        <div class="section-desc">{{ t('settings.security.desc') }}</div>

        <div class="settings-row">
          <div class="settings-row__line">
            <span class="section-desc" style="display: inline">{{ t('settings.security.modeLabel') }}</span>
            <HlSelect
              v-model="securityMode"
              :options="securityModeOptions"
              :disabled="securityBusy"
              style="max-width: 220px"
            />
            <HlButton
              size="sm"
              :disabled="securityBusy || securityMode === securityStatus?.mode"
              :loading="securityBusy"
              @click="applySecurityMode"
            >
              {{ t('settings.security.apply') }}
            </HlButton>
          </div>
          <div class="section-desc">
            {{ t('settings.security.current', { mode: securityModeLabel(securityStatus?.mode ?? 'legacy') }) }}
            · {{ securityModeHint }}
          </div>
        </div>

        <div
          v-if="securityMode === 'passphrase' || securityStatus?.mode === 'passphrase'"
          class="settings-row"
        >
          <div class="settings-row__line">
            <HlInput
              v-if="securityMode === 'passphrase'"
              v-model="newPassphrase"
              name="new_passphrase"
              type="password"
              show-password
              autocomplete="new-password"
              :aria-label="t('settings.security.passphraseLabel')"
              :placeholder="t('settings.security.passphraseLabel')"
              style="max-width: 220px"
            />
            <HlInput
              v-if="securityStatus?.mode === 'passphrase'"
              v-model="currentPassphrase"
              name="current_passphrase"
              type="password"
              show-password
              autocomplete="current-password"
              :aria-label="t('settings.security.currentPassphrasePlaceholder')"
              :placeholder="t('settings.security.currentPassphrasePlaceholder')"
              style="max-width: 220px"
            />
          </div>
        </div>

        <div v-if="securityStatus?.locked" class="settings-row">
          <div class="section-desc">{{ t('settings.security.locked') }}</div>
          <div class="settings-row__line">
            <HlInput
              v-model="unlockPassphrase"
              type="password"
              :placeholder="t('settings.security.unlockLabel')"
              style="max-width: 220px"
              @keydown.enter="doUnlock"
            />
            <HlButton art="outline" tone="green" size="sm" :disabled="securityBusy" @click="doUnlock">
              {{ t('settings.security.unlock') }}
            </HlButton>
          </div>
        </div>

        <div
          v-else-if="securityStatus?.mode === 'passphrase'"
          class="settings-row"
        >
          <div class="settings-row__line">
            <HlButton art="outline" size="sm" :disabled="securityBusy" @click="doLock">
              {{ t('settings.security.lock') }}
            </HlButton>
          </div>
        </div>

        <!-- 加密导出（只含用户侧数据，不含随包种子与公共目录/价格数据） -->
        <div class="section-title" style="margin-top: 14px; font-size: 14px">
          {{ t('settings.export.create') }}
        </div>
        <div class="section-desc">{{ t('settings.export.desc') }}</div>
        <div class="section-desc">{{ t('settings.export.excludeNote') }}</div>

        <div class="settings-row">
          <div class="settings-row__line">
            <HlInput
              v-model="exportPassword"
              type="password"
              :placeholder="t('settings.export.passwordPlaceholder')"
              style="max-width: 220px"
              :disabled="exporting"
            />
            <HlButton
              art="outline"
              tone="blue"
              size="sm"
              :disabled="exporting"
              :loading="exporting"
              @click="createExport"
            >
              <HlIcon v-if="!exporting" name="download" />
              {{ exporting ? t('settings.export.creating') : t('settings.export.create') }}
            </HlButton>
            <span v-if="exportListState === 'ready'" class="section-desc" style="display: inline; margin-left: 8px">
              {{ t('settings.export.count', { n: exportItems.length }) }}
            </span>
          </div>
        </div>

        <HlSpinner v-if="exportListState === 'loading'" />
        <div v-else-if="exportListState === 'failed'" role="alert" class="section-desc">
          {{ t('share.listFailed') }}
          <HlButton variant="text" size="sm" @click="loadExports">{{ t('common.retry') }}</HlButton>
        </div>
        <div v-else-if="exportItems.length" class="settings-backup-list">
          <div v-for="e in exportItems" :key="e.name" class="settings-backup-item">
            <span style="min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-family: var(--font-mono, monospace); font-size: 12px">
              {{ e.name }}
            </span>
            <span class="section-desc" style="flex-shrink: 0">{{ fmtSize(e.sizeBytes) }}</span>
            <span class="section-desc" style="flex-shrink: 0">
              {{ e.createdAt.replace('T', ' ').slice(0, 19) }}
            </span>
            <span class="settings-backup-actions">
              <a data-jump class="settings-backup-download" :href="systemApi.exportDownloadUrl(e.name)" download>
                {{ t('settings.export.download') }}
              </a>
              <HlButton
                variant="text"
                size="sm"
                :disabled="!!removingExportName"
                :loading="removingExportName === e.name"
                @click="removeExport(e.name)"
              >
                {{ removingExportName === e.name ? t('settings.export.removing') : t('settings.export.remove') }}
              </HlButton>
            </span>
          </div>
        </div>
        <div v-else class="section-desc">{{ t('settings.export.empty') }}</div>
      </div>

        </div>

        <!-- 插件与接入：本地插件 + 扩展插件 + 局域网 -->
        <div v-if="activeTab === 'access'" class="tab-stack">
      <LocalPluginsCard />
      <PluginsSettings />

      <!-- 局域网访问：手机/其他电脑凭「本机地址 + 访问密码」经浏览器使用应用；
           关闭 = 仅本机回环访问（默认）。密码只写不回读；忘记密码即在本机此处设新密。 -->
      <div class="card settings-card" data-section="settings.section.lan">
        <div class="section-title">{{ t('settings.section.lan') }}</div>
        <div class="section-desc">{{ t('settings.lan.desc') }}</div>

        <div class="settings-row">
          <div class="settings-row__line">
            <HlSwitch
              :model-value="lanEnabled"
              accent
              :disabled="lanBusy || lanForced || (!lanHasPassword && !lanEnabled)"
              :label="t('settings.lan.enabledLabel')"
              :title="lanAccessHint"
              @update:model-value="saveLanEnabled"
            />
            <span class="lan-status" :class="lanEnabled ? 'is-ok' : ''">
              <span class="lan-status__dot" />
              {{ lanEnabled ? t('settings.lan.statusOn') : t('settings.lan.statusOff') }}
            </span>
          </div>
          <div class="section-desc">
            {{ lanAccessHint }}
          </div>
          <div v-if="lanPasswordSource === 'env'" class="section-desc">
            {{ t('settings.lan.envForced') }}
          </div>
          <div v-else class="section-desc">
            {{ t('settings.lan.passwordState', { state: lanPasswordStateLabel }) }}
            · {{ t('settings.lan.forgotHint') }}
          </div>
        </div>

        <div class="settings-row">
          <div class="settings-row__line">
            <span class="lan-status">{{ t('settings.lan.scopeLabel') }}</span>
            <HlSelect
              :model-value="lanBindScope"
              :options="lanBindScopeOptions"
              :aria-label="t('settings.lan.scopeLabel')"
              :disabled="lanBusy || lanEnvHostForced"
              :title="lanEnvHostForced ? t('settings.lan.scopeEnvHint') : t('settings.lan.scopeHint')"
              class="lan-scope-select"
              @update:model-value="($event === 'loopback' || $event === 'lan') && saveLanBindScope($event)"
            />
          </div>
          <div class="section-desc">
            {{ lanEnvHostForced ? t('settings.lan.scopeEnvHint') : t('settings.lan.scopeHint') }}
          </div>
        </div>

        <div v-if="lanPasswordSource !== 'env'" class="settings-row">
          <div class="settings-row__line">
            <HlInput
              v-model="lanPassword"
              name="lan_password"
              type="password"
              show-password
              autocomplete="new-password"
              minlength="8"
              :aria-label="t('settings.lan.passwordPlaceholder')"
              :placeholder="
                lanHasPassword
                  ? t('settings.lan.passwordPlaceholderSet')
                  : t('settings.lan.passwordPlaceholder')
              "
              style="max-width: 220px"
              :disabled="lanBusy"
              @keydown.enter="saveLanPassword"
            />
            <HlButton
              type="button"
              art="outline"
              tone="blue"
              size="sm"
              :disabled="lanBusy || lanPassword.trim().length < 8"
              :loading="lanBusy"
              @click="saveLanPassword"
            >
              {{ t('settings.lan.setPassword') }}
            </HlButton>
            <HlPopconfirm
              v-if="lanHasPassword && lanPasswordSource === 'user'"
              :text="t('settings.lan.clearConfirm')"
              @confirm="clearLanPassword"
            >
              <HlButton type="button" variant="text" size="sm" tone="red" :disabled="lanBusy">
                {{ t('settings.lan.clearPassword') }}
              </HlButton>
            </HlPopconfirm>
          </div>
          <div class="section-desc">{{ t('settings.lan.passwordHint') }}</div>
        </div>

        <div v-if="lanEnabled && lanBindScope === 'lan'" class="settings-row">
          <div class="section-desc">{{ t('settings.lan.addressHint') }}</div>
          <ul v-if="lanHosts.length" class="settings-lan-hosts">
            <li v-for="host in lanHosts" :key="host"><code>{{ host }}</code></li>
          </ul>
          <template v-if="lanTlsFingerprint">
            <div class="section-desc">
              {{
                lanTlsMode === 'custom'
                  ? t('settings.lan.tlsCustom')
                  : t('settings.lan.tlsSelfSigned')
              }}
            </div>
            <div class="section-desc">
              <code>{{ t('settings.lan.tlsFingerprint', { fingerprint: lanTlsFingerprint }) }}</code>
            </div>
          </template>
        </div>
      </div>

        </div>
        <HelpDiagnostics v-if="activeTab === 'help'" class="tab-stack" />
      </HlTabs>
    </template>

  </section>
</template>

<style scoped>
.settings-tabs {
  margin-top: 2px;
}

.tab-stack {
  display: grid;
  gap: 16px;
}

.settings-page {
  max-width: 860px;
  margin: 0 auto;
  display: flex;
  flex-direction: column;
  gap: 16px;
}

.settings-card {
  padding: 20px 24px;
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

/* ── 数据备份列表 ── */
.settings-backup-list {
  margin-top: 14px;
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.settings-backup-item {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 8px 12px;
  border: 1px solid var(--border-soft);
  border-radius: var(--radius);
  background: var(--bg-soft);
  font-size: 12.5px;
}

.settings-backup-item > span:first-child {
  flex: 1;
  min-width: 0;
}

.settings-backup-actions {
  display: flex;
  align-items: center;
  gap: 4px;
  flex-shrink: 0;
}

/* 恢复两段确认态：红字警示 */
.settings-backup-armed {
  color: var(--danger) !important;
  font-weight: 700;
}

/* ── 通知区块 ── */
.notify-cat-label {
  font-weight: 600;
  color: var(--text-primary);
}
.notify-cats {
  display: flex;
  flex-wrap: wrap;
  gap: 10px 22px;
}
.notify-times {
  align-items: center;
  gap: 8px;
}
.notify-times__sep {
  color: var(--text-dim);
}
.notify-status {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  font-size: 12.5px;
  color: var(--text-secondary);
}
.notify-status__dot {
  width: 8px;
  height: 8px;
  border-radius: 50%;
  background: var(--rate-good);
  flex-shrink: 0;
}
.notify-status.is-bad .notify-status__dot {
  background: var(--danger);
}
/* 深链/分节轨落点留位：sticky 顶栏约 130px，scrollIntoView block:start 不被盖 */
[data-section] {
  scroll-margin-top: 140px;
}
.smtp-form__host {
  flex: 1 1 180px;
  max-width: 260px;
}
.smtp-presets {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}
.smtp-presets__label {
  font-size: 12px;
  color: var(--text-muted);
}
.smtp-form__port {
  max-width: 90px;
}
.smtp-form__input {
  max-width: 280px;
}
.smtp-form__select {
  max-width: 200px;
}
.lan-scope-select {
  max-width: 200px;
}
.smtp-test-result {
  font-size: 12.5px;
  color: var(--rate-good);
  word-break: break-all;
}
.smtp-test-result.is-bad {
  color: var(--danger);
}
.lan-status {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  font-size: 12.5px;
  color: var(--text-secondary);
  margin-left: 12px;
}
.lan-status__dot {
  width: 8px;
  height: 8px;
  border-radius: 50%;
  background: var(--text-secondary);
  flex-shrink: 0;
}
.lan-status.is-ok .lan-status__dot {
  background: var(--rate-good);
}
.settings-lan-hosts {
  list-style: none;
  margin: 6px 0 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 4px;
  font-size: 13px;
}
.settings-lan-hosts code {
  font-size: 12.5px;
  color: var(--text-secondary);
}

</style>
