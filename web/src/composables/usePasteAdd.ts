import { ref, type Ref } from 'vue'

import { ApiError, crawlApi } from '@/api/client'
import { parseAppRefs } from '@/lib/appidRefs'
import { message } from '@/components/ui'
import { useI18n } from '@/locales'

// 分类不写目录，待后端登记取价任务后才允许清空输入。
export function useGameImport() {
  const { t } = useI18n()
  return async (appids: number[], kind: 'import' | 'fav_import', invalid = 0) => {
    const progress = message.progress(t('crawl.import.checking', { done: 0, total: appids.length }))
    let checked = 0
    try {
      const batches = Array.from({ length: Math.ceil(appids.length / 100) }, (_, i) => appids.slice(i * 100, i * 100 + 100))
      const results = await Promise.all(batches.map(async ids => {
        const result = await crawlApi.importApps(ids)
        checked += result.results.length
        progress.update(t('crawl.import.checking', { done: checked, total: appids.length }))
        return result.results
      }))
      const items = results.flat()
      const ids = items.flatMap(item => item.status === 'ok' && item.appid ? [item.appid] : [])
      const owned = items.filter(item => item.status === 'own').length
      const failed = items.filter(item => item.status === 'fail').length
      let started = 0
      if (ids.length) {
        progress.update(t('crawl.import.starting', { n: ids.length }))
        const job = await crawlApi.run('appids', ids, kind)
        if (job.id == null || !job.count) throw new Error()
        started = job.count
      }
      const parts = []
      if (started) parts.push(t('dashboard.welcome.added', { n: started }))
      if (owned) parts.push(t('dashboard.welcome.addOwned', { n: owned }))
      if (failed) parts.push(t('crawl.import.invalid', { n: failed }))
      if (invalid) parts.push(t('crawl.import.unrecognized', { n: invalid }))
      const text = parts.join(' · ') || t('dashboard.welcome.addNone')
      message[failed || invalid ? 'warning' : started ? 'success' : 'info'](text, { to: '/crawl' })
      return { text, items, started }
    } catch (e) {
      const text = t(e instanceof ApiError && e.status === 409 ? 'crawl.import.busy' : 'dashboard.welcome.addFailed')
      message.error(text, { to: '/crawl' })
      return { text, items: [], started: 0 }
    } finally {
      progress.close()
    }
  }
}

export function usePasteAdd(handlers: {
  /** 有新导入（added > 0）时回调：调用方据此切「正在获取价格」等状态 */
  onAdded?: (added: number) => void
  /** 一次提交有结果（新增或全部已在目录）后的收尾：调用方重取列表 */
  onSettled: () => void | Promise<void>
}) {
  const { t } = useI18n()
  const importGames = useGameImport()
  const addOpen: Ref<boolean> = ref(false)
  const addText = ref('')
  const addMsg = ref('')
  const addBusy = ref(false)

  async function submitAdd() {
    const submitted = addText.value
    if (!submitted.trim() || addBusy.value) return
    const { appids, invalid } = parseAppRefs(submitted)
    if (!appids.length) {
      addMsg.value = t('dashboard.welcome.addNone')
      return
    }
    addBusy.value = true
    addMsg.value = ''
    try {
      const { text, items, started } = await importGames(appids, 'import', invalid.length)
      if (started) {
        if (addText.value === submitted) {
          const failed = items.flatMap(item => item.status === 'fail' && item.appid ? [item.appid] : [])
          addText.value = [...invalid, ...failed].join('\n')
          addOpen.value = !!addText.value
        }
        if (addText.value) addMsg.value = text
        handlers.onAdded?.(started)
      } else {
        addMsg.value = text
      }
      if (items.length) await handlers.onSettled()
    } finally {
      addBusy.value = false
    }
  }

  return { addOpen, addText, addMsg, addBusy, submitAdd }
}
