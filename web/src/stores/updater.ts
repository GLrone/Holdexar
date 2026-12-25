import { computed, ref, watch } from 'vue'
import { defineStore } from 'pinia'

import { systemApi, type UpdateCheckResult, type UpdateProgress } from '@/api/client'
import { activityManager } from '@/components/ui/activity'
import { useI18n } from '@/locales'
import { useSettingsStore } from '@/stores/settings'

/**
 * 应用更新状态（检查 + 下载进度 + 待重启暂存）。
 *
 * **下载态为什么放 store 而不是设置页组件里**：下载是后端的 fire-and-forget 任务，
 * 前端组件一离开页面就卸载——放组件里必然「切走再回来进度条没了、再点下载还被
 * 后端 409（已有下载在进行）顶回来」。store 是 pinia 单例、跨页存活：进设置页时
 * 只要后端还在 `running` 就接着轮询，进度自然续上，也不会重复发起下载。
 *
 * 与全局更新弹窗的职责分工：弹窗是更新模块的唯一交互面（检查/下载/重启/跳过
 * 都在它里面），本 store 负责状态收口与顶部状态胶囊投影，并在应用启动时查一次。
 * 检查结果缓存在这里，弹窗主动检查时也会回写同一份。
 *
 * 设计要点：
 * - `hasUpdate` 跟随实际可用状态，用户没更新就一直亮红点
 * - 「跳过此版本」持久化在 settings store（app_settings KV），本 store 只投影
 * - `pendingTag` 非空 = 新版本已下载校验完成、等待重启换装：全局弹窗与顶部状态胶囊
 *   都以此为准（后端 /system/update-pending 是唯一事实来源）
 * - 顶部状态胶囊是唯一的常驻更新提示面：待重启 > 下载中 > 换装失败 > 下载失败 >
 *   发现新版，同一时刻只呈现最高优先级的一态；发现新版遵循「零打扰」开关
 *   与跳过版本，进行中/失败态无视开关强制可见；点击一律打开全局更新弹窗
 */
export const useUpdaterStore = defineStore('updater', () => {
  const settingsStore = useSettingsStore()
  const info = ref<UpdateCheckResult | null>(null)
  const checking = ref(false)
  /** 本次会话是否已查过（避免重复自动检查；手动检查传 force） */
  const checked = ref(false)

  /** 有可用新版 = 侧栏红点依据 */
  const hasUpdate = computed(() => info.value?.available === true)
  /** 当前检出的候选版本是否为测试版通道 */
  const isPrerelease = computed(
    () => info.value?.is_prerelease === true || info.value?.channel === 'beta',
  )

  /** 下载进度（后端单例，最近一次状态；切换页面不丢） */
  const progress = ref<UpdateProgress | null>(null)
  const receivedBytes = computed(() => {
    const p = progress.value
    if (!p) return 0
    return p.received ?? ('downloaded' in p && typeof p.downloaded === 'number' ? p.downloaded : 0)
  })
  const progressPercent = computed(() => {
    const p = progress.value
    const pct = typeof p?.percent === 'number' && Number.isFinite(p.percent)
      ? p.percent
      : p?.total && p.total > 0 ? receivedBytes.value * 100 / p.total : 0
    return Math.max(0, Math.min(100, Math.round(pct)))
  })
  /** 正在下载（后端 running 的前端镜像；发起后立即置位，避免按钮空窗） */
  const downloading = ref(false)
  /** 暂存就绪的版本 tag（非空 = 下载完成待重启） */
  const pendingTag = ref('')
  /** 上次换装失败已回滚（后端 .swap-failed 标记投影；给「重新下载」出路的依据） */
  const swapFailed = ref(false)
  /** 全局「已下载，需重启」弹窗是否已被用户关掉（本次会话内不再打扰） */
  const pendingDialogDismissed = ref(false)
  /** 刚刚完成换装更新并首次启动（展示更新成功弹窗的依据） */
  const justUpdated = ref<{ previousVersion: string; currentVersion: string; notes?: string } | null>(null)

  /** 全局更新弹窗（模糊幕布）是否展开：更新模块已从设置页搬到这里 */
  const dialogOpen = ref(false)
  /** 被用户跳过的版本：持久化在 settings（app_settings KV），跨启动有效。
   *  严格等值匹配——跳过 A 不拦 A 之后发布的 B；手动检查不受它限制。 */
  const skipped = computed(() => settingsStore.updateSkipped)
  /** 最近一次失败（下载/校验/通道），弹窗按 code 给不同出路 */
  const failure = ref<{ code: string; message: string } | null>(null)

  let timer: ReturnType<typeof setInterval> | null = null
  let installing = false
  let pendingRevision = 0
  let pendingRequest: Promise<void> | null = null
  let readingProgress: number | null = null

  function stopPolling(): void {
    if (timer) {
      clearInterval(timer)
      timer = null
    }
  }

  /** 读一次进度；跑完即停轮询并把「待重启」置位 */
  async function poll(resuming = false): Promise<void> {
    if (installing) {
      await refreshPending()
      return
    }
    const revision = pendingRevision
    if (readingProgress === revision) return
    readingProgress = revision
    try {
      const p = await systemApi.updateProgress()
      if (revision !== pendingRevision) return
      progress.value = p
      if (p.running) {
        downloading.value = true
        startPolling()
        return
      }
      downloading.value = false
      stopPolling()
      if (resuming) return
      if (p.ok) {
        failure.value = null
        await refreshPending()
        return
      }
      // 跑完但没成：把后端给的结果翻成弹窗能用的失败态（code 优先，
      // 兜底按 error 文案——老后端没有 code 字段时也不至于哑掉）
      if (p.error || p.code) {
        failure.value = { code: p.code || 'error', message: p.error || '' }
      }
    } catch {
      /* 暂时读不到进度时保持原状态，等待下次轮询。 */
    } finally {
      if (readingProgress === revision) readingProgress = null
    }
  }

  function startPolling(): void {
    if (timer) return
    timer = setInterval(() => void poll(), 800)
  }

  /** 与后端对齐（应用启动、进设置页时调用）：续上别人发起的下载 */
  async function sync(): Promise<void> {
    const revision = pendingRevision
    await refreshPending()
    if (!installing && revision === pendingRevision) await poll(!downloading.value)
  }

  /** 暂存状态刷新（换装完成或用户取消后后端即为准） */
  function refreshPending(): Promise<void> {
    if (pendingRequest) return pendingRequest
    const revision = pendingRevision
    const request = (async () => {
      try {
        const p = await systemApi.updatePending()
        if (revision !== pendingRevision) return
        installing = p.installing === true
        pendingTag.value = p.pending ? (p.tag || '') : ''
        swapFailed.value = p.swapFailed === true
        if (p.justUpdated) {
          justUpdated.value = {
            previousVersion: p.justUpdated.previousVersion,
            currentVersion: p.justUpdated.currentVersion,
            notes: p.justUpdated.notes || undefined,
          }
        }
        if (installing) startPolling()
        else if (!downloading.value) stopPolling()
      } catch {
        /* 安装中的瞬时读取失败保留原轮询，终态由后端确认。 */
      }
    })()
    pendingRequest = request
    return request.finally(() => {
      if (pendingRequest === request) pendingRequest = null
    })
  }

  /** 校验值：优先用清单下发的 sha256；旧发布（无清单）从 release body 的 SHA256 行兜底 */
  function extractSha(notes: string | undefined): string | null {
    if (!notes) return null
    const m = notes.match(/^SHA256:\s*([0-9a-fA-F]{64})\s*$/m)
    return m ? m[1] : null
  }

  /**
   * 发起下载。后端若回 409（已有任务在跑）**不算失败**——那正是「切页回来后
   * 又点了一次」的常态，直接切回跟着进度走。**判据不靠错误文案**（文案会随
   * 语言变）：出错后与后端对齐一次，后端在跑就当续看进度。
   */
  async function download(): Promise<{ ok: boolean; error?: string }> {
    const latest = info.value
    if (!latest?.tag) return { ok: false, error: 'no_tag' }
    const revision = ++pendingRevision
    pendingRequest = null
    progress.value = null
    downloading.value = true
    failure.value = null
    try {
      await systemApi.updateDownload(
        latest.tag,
        latest.sha256 ?? extractSha(latest.notes),
        latest.asset,
        latest.sizeBytes,
        latest.notes,
      )
      if (revision !== pendingRevision) return { ok: false }
      startPolling()
      void poll()
      return { ok: true }
    } catch (e) {
      if (revision !== pendingRevision) return { ok: false }
      const msg = e instanceof Error ? e.message : String(e)
      downloading.value = false
      await sync()
      if (revision !== pendingRevision) return { ok: false }
      return downloading.value ? { ok: true } : { ok: false, error: msg }
    }
  }

  async function cancel(): Promise<boolean> {
    const revision = ++pendingRevision
    pendingRequest = null
    stopPolling()
    installing = false
    try {
      await systemApi.updateCancel()
    } catch {
      if (revision !== pendingRevision) return false
      await sync()
      if (downloading.value) startPolling()
      return false
    }
    if (revision !== pendingRevision) return false
    pendingRevision += 1
    pendingRequest = null
    stopPolling()
    progress.value = null
    downloading.value = false
    failure.value = null
    pendingTag.value = ''
    return true
  }

  /** 关掉全局弹窗但保留暂存（「稍后重启」，更新包不被丢弃） */
  function dismissPendingDialog(): void {
    pendingDialogDismissed.value = true
  }

  /** 打开全局更新弹窗（设置页「检查更新」/侧栏红点的唯一出口）。
   *  顺带把检查结果拉一次——弹窗不能靠「用户先进过某页才查过」碰运气。 */
  async function openDialog(): Promise<void> {
    dialogOpen.value = true
    // 已有检查结果时直接展示，不强制重查网络（避免遮住已知更新内容）
    if (!info.value && !checking.value) {
      await check(false)
    }
  }

  function closeDialog(): void {
    dialogOpen.value = false
  }

  /** 跳过此版本：持久化到后端 KV，气泡与自动提示不再出现该版本。
   *  已下载的暂存包不删（用户下次仍可从弹窗重启换装）。 */
  async function skipVersion(version: string): Promise<void> {
    if (!version) return
    await settingsStore.setUpdateSkipped(version)
    dialogOpen.value = false
  }

  /**
   * 重启换装：桌面壳桥接（restart_app 会拉起新进程并让本进程退出，
   * 新进程启动时完成换装）。浏览器态没有这个桥，返回 unsupported 交给调用方提示。
   */
  async function restartForUpdate(): Promise<{
    ok: boolean
    unsupported?: boolean
    error?: string
  }> {
    const bridge = (
      window as unknown as {
        pywebview?: { api?: { restart_app?: () => Promise<{ ok: boolean; error?: string }> } }
      }
    ).pywebview
    try {
      if (!bridge?.api?.restart_app) return { ok: false, unsupported: true }
      const res = await bridge.api.restart_app()
      return res.ok ? { ok: true } : { ok: false, error: res.error }
    } catch (e) {
      return { ok: false, error: e instanceof Error ? e.message : String(e) }
    }
  }

  /** 检查更新。网络不可达时后端降级返回 available=false（不抛），
   * 所以这里只需兜住 request 层异常，失败静默——检查更新不该打断启动。 */
  async function check(force = false): Promise<UpdateCheckResult | null> {
    if (checked.value && !force) return info.value
    if (checking.value) return info.value
    checking.value = true
    try {
      info.value = await systemApi.updateCheck()
      checked.value = true
      return info.value
    } catch {
      return null
    } finally {
      checking.value = false
    }
  }

  /** 关闭更新成功弹窗并闭合确认账本 */
  async function dismissUpdated(): Promise<boolean> {
    pendingRevision += 1
    pendingRequest = null
    installing = false
    if (!downloading.value) stopPolling()
    try {
      const result = await systemApi.updateAck()
      if (!result.acknowledged) return false
    } catch {
      return false
    }
    pendingRevision += 1
    pendingRequest = null
    justUpdated.value = null
    dialogOpen.value = false
    await refreshPending()
    return true
  }

  const UPDATER_ACTIVITY_ID = 'updater:activity'

  function syncUpdaterActivity(): void {
    const { t } = useI18n()
    const open = (): void => { void openDialog() }
    if (pendingTag.value) {
      activityManager.register({
        id: UPDATER_ACTIVITY_ID,
        source: 'updater',
        kind: 'system',
        status: 'attention',
        title: t('island.updater.ready'),
        priority: 50,
        onOpen: open,
        metadata: { type: 'ready', tag: pendingTag.value },
      })
      return
    }
    if (downloading.value && progress.value) {
      const p = progress.value
      const pct = progressPercent.value
      activityManager.register({
        id: UPDATER_ACTIVITY_ID,
        source: 'updater',
        kind: 'task',
        status: 'running',
        title: t('island.updater.downloading', { pct }),
        detail: p.speed ? `${p.speed}` : undefined,
        progress: pct,
        priority: 45,
        onOpen: open,
        metadata: { type: 'download' },
      })
      return
    }
    if (swapFailed.value) {
      activityManager.register({
        id: UPDATER_ACTIVITY_ID,
        source: 'updater',
        kind: 'notice',
        status: 'failed',
        tone: 'error',
        title: t('island.updater.swapFailed'),
        priority: 55,
        onOpen: open,
        metadata: { type: 'swap-failed' },
      })
      return
    }
    if (failure.value) {
      activityManager.register({
        id: UPDATER_ACTIVITY_ID,
        source: 'updater',
        kind: 'notice',
        status: 'failed',
        tone: 'error',
        title: t('island.updater.failed'),
        detail: failure.value.message || failure.value.code,
        priority: 60,
        onOpen: open,
        metadata: { type: 'failed' },
      })
      return
    }
    /* 发现新版 = 纯提示态：遵循「零打扰」开关与跳过版本（严格等值，拦同版本不拦后续）；
       版本号剥掉 v 前缀再与跳过值比对（跳过值存的是无前缀版本） */
    const latestTag = info.value?.tag || ''
    const skippedCurrent = Boolean(skipped.value) && skipped.value === latestTag.replace(/^v/, '')
    if (hasUpdate.value && latestTag && !skippedCurrent && settingsStore.updateNotify !== false) {
      activityManager.register({
        id: UPDATER_ACTIVITY_ID,
        source: 'updater',
        kind: 'notice',
        status: 'attention',
        title: t('island.updater.available', { tag: latestTag }),
        priority: 25,
        onOpen: open,
        metadata: {
          type: 'available',
          tag: latestTag,
          isPrerelease: isPrerelease.value,
          channel: info.value?.channel ?? (isPrerelease.value ? 'beta' : 'stable'),
        },
      })
      return
    }
    activityManager.remove(UPDATER_ACTIVITY_ID)
  }

  watch(
    [hasUpdate, downloading, pendingTag, swapFailed, failure, skipped,
      () => settingsStore.updateNotify,
      progressPercent, () => progress.value?.speed, () => progress.value?.phase,
      () => info.value?.tag],
    () => {
      syncUpdaterActivity()
    },
    { immediate: true },
  )

  return {
    info,
    checking,
    checked,
    hasUpdate,
    isPrerelease,
    check,
    progress,
    progressPercent,
    receivedBytes,
    downloading,
    pendingTag,
    swapFailed,
    pendingDialogDismissed,
    justUpdated,
    dialogOpen,
    skipped,
    failure,
    sync,
    refreshPending,
    download,
    cancel,
    dismissPendingDialog,
    dismissUpdated,
    openDialog,
    closeDialog,
    skipVersion,
    restartForUpdate,
  }
})
