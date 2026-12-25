import { defineStore } from 'pinia'
import { ref } from 'vue'

import { gamesApi, invalidateGetCache, type HistoryTaskItem } from '@/api/client'
import { activityManager } from '@/components/ui/activity'
import { beginTask, endTask, updateTask } from '@/components/ui/island'
import { message } from '@/components/ui'
import { useI18n, type MessageKey } from '@/locales'
import { errorText } from '@/lib/errorText'

/**
 * 历史采集任务生命周期（持久化账本的岛面投影）。
 *
 * 任务本体在后端 history_tasks 账本（批次文件握手由引擎侧消费），前端这里
 * 只做投影：轮询账本把活跃任务同步到状态胶囊任务位，完成/失败收场出消息。
 * 页面刷新后轮询自动恢复岛面状态——任务真实状态以账本为准，不存本地。
 */
export const useHistoryTasksStore = defineStore('historyTasks', () => {
  const { t } = useI18n()

  const tasks = ref<HistoryTaskItem[]>([])
  const automatic = ref<boolean | null>(null)
  const providerAvailable = ref<boolean | null>(null)
  const saving = ref(false)
  const loadFailed = ref(false)
  const to = '/crawl#crawl.section.historyTasks'
  let read = 0
  let reading = false
  const TASK_KEY = 'history-collection'
  const IDLE_POLL_MS = 60_000
  let pollTimer: number | null = null
  let nextPollAt = 0
  let initialized = false
  let visibilityBound = false
  const seenDone = new Set<number>()
  let registeredSig = ''
  let dismissedSig = ''
  let unsubActivity: (() => void) | null = null

  function active(task: HistoryTaskItem) {
    return ['pending', 'running', 'partial', 'retry_pending'].includes(task.state)
  }

  function stateText(task: HistoryTaskItem) {
    if (task.state === 'paused' || (active(task) && task.automatic && automatic.value === false)) return t('historyTasks.paused')
    if (active(task) && providerAvailable.value === false) return t('historyTasks.unavailable')
    if (task.state === 'completed' && (task.rowsAdded ?? task.rowsStored) === 0) return t('historyTasks.empty')
    if (task.state === 'retry_pending' && task.lastError?.startsWith('PARTIAL:')) return t('crawl.history.state.partial')
    const key = `crawl.history.state.${task.state}` as MessageKey
    return t(key) === key ? t('historyTasks.unknown') : t(key)
  }

  function recordText(task: HistoryTaskItem) {
    if (task.rowsAdded != null) return t('historyTasks.newRows', { rows: task.rowsAdded })
    return task.rowsStored ? t('historyTasks.existing', { rows: task.rowsStored }) : '—'
  }

  function reason(task: HistoryTaskItem) {
    if (!task.lastError || task.lastError.startsWith('PARTIAL:') || task.state === 'paused') return ''
    if (/403|forbidden/i.test(task.lastError)) return t('historyTasks.forbidden')
    if (/network|timeout/i.test(task.lastError)) return t('historyTasks.network')
    return t('historyTasks.tryLater')
  }

  function activeSig(active: HistoryTaskItem[]): string {
    return active
      .map((task) => `${task.id}:${task.state}`)
      .sort()
      .join('|')
  }

  function ensureSubscribed() {
    if (unsubActivity) return
    unsubActivity = activityManager.subscribe(() => {
      if (registeredSig && !activityManager.get(`task:${TASK_KEY}`)) {
        dismissedSig = registeredSig
        registeredSig = ''
      }
    })
  }

  function taskText(items: HistoryTaskItem[]): string {
    if (loadFailed.value) return t('historyTasks.readFailed')
    if (providerAvailable.value === false) return t('historyTasks.unavailable')
    const running = items.filter(item => item.state === 'running')
    if (running.length) return t('historyTasks.islandRunning', { count: running.length })
    if (items.some(item => item.state === 'pending')) return t('historyTasks.waiting')
    return t('historyTasks.retry', { state: stateText(items[0]!) })
  }

  function syncIsland() {
    const current = tasks.value.filter(item => active(item) && !(item.automatic && automatic.value === false))
    if (current.length > 0) {
      const sig = activeSig(current)
      if (sig !== dismissedSig) {
        dismissedSig = ''
        registeredSig = sig
        ensureSubscribed()
        const text = taskText(current)
        const canPause = automatic.value && current.some(item => item.automatic)
        beginTask(TASK_KEY, text, {
          background: current.every(item => item.automatic),
          to, toLabel: t('historyTasks.view'),
          cancel: canPause ? () => void setAutomatic(false) : null,
          cancelLabel: t('historyTasks.pause'),
        })
        updateTask(TASK_KEY, text, null)
      }
    } else {
      dismissedSig = ''
      registeredSig = ''
      endTask(TASK_KEY)
    }
    const isInitial = !initialized
    initialized = true
    for (const task of tasks.value) {
      const finished = task.state === 'completed' || task.state === 'failed'
      if (finished && !seenDone.has(task.id)) {
        seenDone.add(task.id)
        if (isInitial) continue
        if (task.appid) invalidateGetCache(`/games/${task.appid}/history`)
        const opts = { to, toLabel: t('historyTasks.view') }
        if (task.state === 'failed') message.error(t('historyTasks.failed'), opts)
        else if (task.rowsAdded) message.success(t('historyTasks.added', { rows: task.rowsAdded }), opts)
        else if (task.rowsAdded === 0 || !task.rowsStored) message.info(t('historyTasks.noNew'), opts)
        else message.success(t('historyTasks.done', { rows: task.rowsStored }), opts)
      }
    }
  }

  function hasActiveTasks(): boolean {
    return tasks.value.some(item => active(item) && !(item.automatic && automatic.value === false))
  }

  function onVisibilityChange() {
    if (typeof document === 'undefined' || document.hidden || reading || saving.value) return
    if (hasActiveTasks() || Date.now() >= nextPollAt) void poll()
  }

  async function poll() {
    const current = ++read
    reading = true
    try {
      const res = await gamesApi.historyTasks(50)
      if (current !== read) return
      automatic.value = res.automaticEnabled ?? null
      providerAvailable.value = res.providerAvailable ?? null
      loadFailed.value = false
      tasks.value = res.items
      nextPollAt = Date.now() + (hasActiveTasks() ? 0 : IDLE_POLL_MS)
    } catch {
      if (current !== read) return
      loadFailed.value = true
      nextPollAt = Date.now() + (hasActiveTasks() ? 0 : IDLE_POLL_MS)
      if (registeredSig) updateTask(TASK_KEY, t('historyTasks.readFailed'), null)
      return
    } finally {
      if (current === read) reading = false
    }
    syncIsland()
  }

  async function setAutomatic(enabled: boolean) {
    if (saving.value || automatic.value === enabled) return
    saving.value = true
    try {
      const result = await gamesApi.setHistoryAutomatic(enabled)
      if (result.automaticEnabled !== enabled) {
        message.error(t('historyTasks.saveFailed'))
        return
      }
      automatic.value = result.automaticEnabled
      syncIsland()
      message.success(t(enabled ? 'historyTasks.on' : 'historyTasks.off'), { to })
      await poll()
    } catch (error) {
      message.error(errorText(error))
    } finally {
      saving.value = false
    }
  }

  function start() {
    if (pollTimer !== null) return
    if (typeof document !== 'undefined' && !visibilityBound) {
      document.addEventListener('visibilitychange', onVisibilityChange)
      visibilityBound = true
    }
    void poll()
    pollTimer = window.setInterval(() => {
      if (reading || saving.value) return
      if (typeof document !== 'undefined' && document.hidden) return
      if (!hasActiveTasks() && Date.now() < nextPollAt) return
      void poll()
    }, 5000)
  }

  function stop() {
    if (pollTimer !== null) {
      clearInterval(pollTimer)
      pollTimer = null
    }
    if (visibilityBound && typeof document !== 'undefined') {
      document.removeEventListener('visibilitychange', onVisibilityChange)
      visibilityBound = false
    }
    if (unsubActivity) {
      unsubActivity()
      unsubActivity = null
    }
  }

  return { tasks, poll, start, stop, seenDone, automatic, providerAvailable, saving, loadFailed, setAutomatic, active, stateText, recordText, reason, to }
})
