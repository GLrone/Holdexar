import { createPinia } from 'pinia'
import { createApp } from 'vue'

import App from './App.vue'
import router from './router'
import { APP_NAME } from './appInfo'
import { ensureSessionOnce } from './api/client'

import './styles/tokens.css'
// 框架标准层（hl-* 隔离类名，规范来源 web/dev/component-framework.html）
import './styles/hl-framework.css'
// 库页/商店页的卡片与列表样式层（globals + gamecard 全量）
import './styles/hl-globals.css'
import './styles/hl-gamecard.css'
// 捆绑包浏览视图专属规则（复用 game-card 骨架，主题化字面量）
import './styles/hl-bundles.css'
import './mobile/mobile.css'
// 浅色适配层必须最后加载（覆盖深色样式层的表面）
import './styles/hl-light.css'

import { useThemeStore } from './stores/theme'
import { useLocaleStore } from './stores/locale'
import { useRegionsStore } from './stores/regions'
import { useTourStore } from './stores/tour'
// 组件框架层：全局注册 Hl* 组件（视图层唯一入口，见 components/ui/index.ts）
import hlUi from './components/ui'
// 全局快捷键：F5 / Ctrl+R 强制刷新网页（桌面终端没有浏览器刷新键）
import { setupForceReload } from './lib/forceReload'

if (typeof document !== 'undefined') {
  const syncDocVisibility = () => {
    document.documentElement.classList.toggle('hl-doc-hidden', document.hidden)
  }
  syncDocVisibility()
  document.addEventListener('visibilitychange', syncDocVisibility)
}

const app = createApp(App)
const pinia = createPinia()

app.use(pinia)
app.use(router)
app.use(hlUi)
setupForceReload()

// 主题：读取 localStorage 持久化偏好（默认深色），挂载前应用
const themeStore = useThemeStore(pinia)
themeStore.apply()
// 界面语言：同款挂载前应用（html.lang + localStorage，词典见 @/locales）
const localeStore = useLocaleStore(pinia)
localeStore.apply()

document.title = APP_NAME

// 先建立共享的会话准备任务，挂载外壳无需等待网络。
const isUnlockRoute = typeof window !== 'undefined' && window.location.pathname === '/unlock'
const regionsStore = useRegionsStore(pinia)
const regionsReady = isUnlockRoute ? Promise.resolve() : ensureSessionOnce().then(() => regionsStore.load())
const root = document.getElementById('app')
app.mount('#app')

Promise.allSettled([
  fetch('/api/v1/health')
    .then((r) => r.json())
    .catch(() => ({})),
  router.isReady(),
]).then(async ([healthResult, routeResult]) => {
  if (routeResult.status !== 'fulfilled') return
  const health = (healthResult.status === 'fulfilled' ? healthResult.value : {}) as {
    writeProtected?: boolean
    updateDataProtocol?: number
    updateAttemptId?: string
  }
  if (health.writeProtected) {
    if (root) root.inert = true
    if (health.updateDataProtocol === 1) {
      try {
        // 普通启动无需等区服列表，换装仍须等首屏数据准备完毕。
        await regionsReady
        await fetch('/api/v1/system/update-ready', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ attemptId: health.updateAttemptId }),
        })
        while (health.writeProtected) {
          await new Promise((resolve) => setTimeout(resolve, 100))
          const latest = await (await fetch('/api/v1/health')).json()
          health.writeProtected = latest.writeProtected
        }
      } catch {
        // 更新验收由宿主在超时后处理。
      }
    }
    if (root) root.inert = false
  }
  useTourStore(pinia).startupReady = !health.writeProtected
})
