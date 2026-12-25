import { computed, ref } from 'vue'
import { defineStore } from 'pinia'
import { listPlugins, type LocalPlugin } from '@/api/plugins'

export const LOCAL_PLUGINS_CHANGED_EVENT = 'holdexar:local-plugins-changed'

export function isPluginActiveForCapability(plugin: LocalPlugin, capability: string): boolean {
  return Boolean(
    plugin.enabled
      && plugin.executable_exists
      && Array.isArray(plugin.capabilities)
      && plugin.capabilities.includes(capability),
  )
}

let boundChangedHandler: (() => void) | null = null

export const useLocalPluginsStore = defineStore('localPlugins', () => {
  const plugins = ref<LocalPlugin[]>([])
  const loaded = ref(false)
  const loading = ref(false)
  let inflight: Promise<void> | null = null
  let requestSeq = 0

  async function refresh(): Promise<void> {
    const seq = ++requestSeq
    loading.value = true
    try {
      const res = await listPlugins()
      if (seq !== requestSeq) return
      plugins.value = Array.isArray(res?.plugins) ? res.plugins : []
      loaded.value = true
    } catch {
      // 保持已有列表（未加载时为空，默认隐藏插件注入项）
    } finally {
      if (seq === requestSeq) loading.value = false
    }
  }

  async function ensureLoaded(): Promise<void> {
    if (loaded.value) return
    if (inflight) return inflight
    inflight = refresh().finally(() => {
      inflight = null
    })
    return inflight
  }

  if (typeof window !== 'undefined' && typeof window.addEventListener === 'function') {
    if (boundChangedHandler) {
      window.removeEventListener(LOCAL_PLUGINS_CHANGED_EVENT, boundChangedHandler)
    }
    boundChangedHandler = () => {
      void refresh()
    }
    window.addEventListener(LOCAL_PLUGINS_CHANGED_EVENT, boundChangedHandler)
  }

  const wishlistPlugins = computed(() =>
    plugins.value.filter(p => isPluginActiveForCapability(p, 'wishlist')),
  )
  const hasWishlistPlugin = computed(() => wishlistPlugins.value.length > 0)
  const hasHistoryPlugin = computed(() =>
    plugins.value.some(p => isPluginActiveForCapability(p, 'history')),
  )

  return {
    plugins,
    loaded,
    loading,
    wishlistPlugins,
    hasWishlistPlugin,
    hasHistoryPlugin,
    ensureLoaded,
    refresh,
  }
})
