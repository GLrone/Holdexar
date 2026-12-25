import { defineStore } from 'pinia'
import { computed, shallowRef, watch } from 'vue'
import { accentColors, settingsApi, type SettingsPayload } from '@/api/client'
import { APP_SLUG } from '@/appInfo'

export type ThemeMode = SettingsPayload['theme']

function preference<K extends 'theme' | 'accent'>(key: K, options: readonly SettingsPayload[K][]) {
  const storageKey = `${APP_SLUG}.${key}`
  const cached = localStorage.getItem(storageKey)
  const value = shallowRef<SettingsPayload[K]>(options.find(item => item === cached) ?? options[0]!)
  let confirmed = value.value
  let pending = 0
  let version = 0
  let tail: Promise<unknown> = Promise.resolve()

  // 只接受读取开始后未被新保存覆盖的设置。
  function prepareHydration() {
    const before = version
    return (settings: SettingsPayload) => {
      if (before !== version) return
      confirmed = options.includes(settings[key]) ? settings[key] : options[0]!
      if (!pending) value.value = confirmed
    }
  }

  async function set(next: SettingsPayload[K]) {
    if (next === value.value) return true
    value.value = next
    pending++
    const saving = tail.then(() => settingsApi.update({ [key]: next }))
    tail = saving.catch(() => {})
    try {
      const saved = await saving
      if (!options.includes(saved[key])) return false
      confirmed = saved[key]
      version++
      return confirmed === next
    } catch {
      return false
    } finally {
      pending--
      if (!pending) value.value = confirmed
    }
  }

  watch(value, current => localStorage.setItem(storageKey, current))
  return { value, prepareHydration, set }
}

export const useThemeStore = defineStore('theme', () => {
  const mode = preference('theme', ['dark', 'light'])
  const color = preference('accent', accentColors)
  const theme = mode.value
  const accent = color.value
  const isDark = computed(() => theme.value === 'dark')

  function apply() {
    const root = document.documentElement
    root.classList.toggle('dark', isDark.value)
    root.style.colorScheme = theme.value
    root.dataset.accent = accent.value
  }

  function prepareHydration() {
    const hydrateMode = mode.prepareHydration()
    const hydrateColor = color.prepareHydration()
    return (settings: SettingsPayload) => {
      hydrateMode(settings)
      hydrateColor(settings)
    }
  }

  watch([theme, accent], apply, { flush: 'sync' })

  return {
    theme, accent, isDark, apply, prepareHydration,
    toggle: () => mode.set(isDark.value ? 'light' : 'dark'),
    setAccent: color.set,
  }
})
