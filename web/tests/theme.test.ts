import assert from 'node:assert/strict'
import { registerHooks } from 'node:module'
import { test } from 'node:test'
import { createPinia } from 'pinia'
import { nextTick } from 'vue'
import { settingsApi } from '../src/api/client.ts'

const hooks = registerHooks({
  resolve(name, context, next) {
    if (name.startsWith('@/')) return next(new URL('../src/' + name.slice(2) + '.ts', import.meta.url).href, context)
    return next(name, context)
  },
})
const { useThemeStore } = await import('../src/stores/theme.ts')
hooks.deregister()

test('强调色和明暗模式独立保存，旧读取不能覆盖新选择，失败恢复最后保存的颜色', async t => {
  const cache = new Map([['holdexar.accent', 'unknown']])
  const root = { classList: { toggle() {} }, style: {}, dataset: {} }
  Object.defineProperty(globalThis, 'localStorage', { configurable: true, value: {
    getItem: key => cache.get(key), setItem: (key, v) => cache.set(key, v),
  } })
  globalThis.document = { documentElement: root }
  const store = useThemeStore(createPinia())
  store.apply()
  assert.equal(root.dataset.accent, 'blue')
  const saved = { accent: 'jade', theme: 'dark' }
  store.prepareHydration()(saved)
  assert.equal(store.accent, 'jade')
  const pendingRead = store.prepareHydration()
  t.mock.method(settingsApi, 'update', async change => {
    if (change.accent === 'rose') throw new Error('offline')
    Object.assign(saved, change)
    return { ...saved }
  })
  const results = await Promise.all([store.setAccent('violet'), store.setAccent('rose'), store.toggle()])
  assert.deepEqual(results, [true, false, true])
  pendingRead({ theme: 'dark', accent: 'blue' })
  await nextTick()
  assert.equal(root.dataset.accent, 'violet')
  assert.equal(cache.get('holdexar.accent'), 'violet')
  assert.equal(root.style.colorScheme, 'light')
  store.prepareHydration()({ theme: 'light', accent: 'blue' })
  assert.equal(store.accent, 'blue')
})
