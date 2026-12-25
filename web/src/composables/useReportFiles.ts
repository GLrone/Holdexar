import { ref, watch } from 'vue'
import { systemApi, type ExportItem } from '@/api/client'
import { message } from '@/components/ui'
import { beginTask, dropNotice, endTask } from '@/components/ui/island'
import { errorText } from '@/lib/errorText'
import { useI18n } from '@/locales'

// 切换导出标签后仍跟随原请求，完成时由当前面板读取文件。
const creatingByFormat = { html: ref(false), xlsx: ref(false), data: ref(false) }

export function fmtSize(bytes: number): string {
  if (bytes >= 1024 * 1024) return `${(bytes / (1024 * 1024)).toFixed(2)} MB`
  if (bytes >= 1024) return `${Math.round(bytes / 1024)} KB`
  return `${bytes} B`
}

export function useReportFiles(format: keyof typeof creatingByFormat, dirVersion: () => number | undefined = () => undefined) {
  const { t } = useI18n()
  const items = ref<ExportItem[]>([])
  const creating = creatingByFormat[format]
  const removingName = ref('')
  const listState = ref<'loading' | 'ready' | 'failed'>('loading')
  const to = format === 'data' ? '/settings?s=data' : `/toolbox?s=${format}`
  const prefix = format === 'data' ? 'export' : `${format}Report` as const
  let latest = 0
  let removalError: { name: string; id: number } | undefined

  async function loadList() {
    const request = ++latest
    listState.value = 'loading'
    try {
      const result = await systemApi[`${prefix}List`]()
      if (request !== latest) return
      items.value = result.items
      listState.value = 'ready'
    } catch {
      if (request === latest) listState.value = 'failed'
    }
  }

  async function generate(run: () => Promise<string>) {
    if (creating.value) return
    creating.value = true
    const task = `export-${format}`
    beginTask(task, t(format === 'data' ? 'settings.export.creating' : `share.${format}.create`), { to })
    try {
      message.success(await run(), { to })
    } catch (e) {
      message.error(errorText(e), { to })
    } finally {
      creating.value = false
      endTask(task)
    }
  }

  async function removeReport(name: string) {
    if (removingName.value) return
    if (removalError?.name === name) {
      dropNotice(removalError.id)
      removalError = undefined
    }
    removingName.value = name
    try {
      const result = await systemApi[`${prefix}Remove`](name)
      if (result.removed) message.success(t(format === 'data' ? 'settings.export.removed' : `share.${format}.removed`, { name }), { to })
      else removalError = { name, id: message.error(t('share.fileNotRemoved', { name }), { to }) }
      await loadList()
    } catch (e) {
      removalError = { name, id: message.error(errorText(e), { to }) }
    } finally {
      removingName.value = ''
    }
  }

  watch([dirVersion, creating], () => {
    if (!creating.value) void loadList()
  }, { immediate: true })

  return { items, creating, removingName, listState, loadList, generate, removeReport }
}
