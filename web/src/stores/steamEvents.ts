import { defineStore } from 'pinia'
import { ref } from 'vue'

import { steamEventsApi, type SteamEventsPayload } from '@/api/client'

const HOUR_MS = 3_600_000

export const useSteamEventsStore = defineStore('steamEvents', () => {
  const payload = ref<SteamEventsPayload | null>(null)
  /** loading=首次拉取中 / ok=有数据（含 stale 旧数据）/ failed=无数据可显 */
  const state = ref<'loading' | 'ok' | 'failed'>('loading')

  const syncing = ref(false)
  let revision = 0

  async function load() {
    const current = ++revision
    try {
      const res = await steamEventsApi.list()
      if (current !== revision) return false
      payload.value = res
      state.value = 'ok'
      return true
    } catch {
      if (current === revision && payload.value === null) state.value = 'failed'
      return false
    }
  }

  async function sync() {
    if (syncing.value) return
    syncing.value = true
    try {
      const result = await steamEventsApi.sync()
      return { ...result, loaded: await load() }
    } finally {
      syncing.value = false
    }
  }

  let started = false

  /** 首个消费者挂载时启动：即拉一次 + 每小时轮询（store 生命周期内只起一次） */
  function start(): void {
    if (started) return
    started = true
    void load()
    window.setInterval(() => { if (!syncing.value) void load() }, HOUR_MS)
  }

  return { payload, state, syncing, load, sync, start }
})
