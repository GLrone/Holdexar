import { computed, onMounted, onUnmounted, ref } from 'vue'

const OVERRIDE_KEY = 'holdexar-ui-mode'
const MOBILE_QUERY =
  '(max-width: 767px), (max-height: 480px) and (max-width: 960px), (hover: none) and (pointer: coarse) and (max-width: 1024px)'

const viewportMobile = ref(
  typeof window !== 'undefined' && typeof window.matchMedia === 'function'
    ? window.matchMedia(MOBILE_QUERY).matches
    : false,
)
const overrideMode = ref<'mobile' | 'desktop' | null>(readInitialOverride())

function readInitialOverride(): 'mobile' | 'desktop' | null {
  if (typeof window === 'undefined') return null
  try {
    const param = new URLSearchParams(window.location.search).get('ui')
    if (param === 'mobile' || param === 'desktop') {
      window.sessionStorage.setItem(OVERRIDE_KEY, param)
      return param
    }
    const saved = window.sessionStorage.getItem(OVERRIDE_KEY)
    if (saved === 'mobile' || saved === 'desktop') return saved
  } catch {
    /* ignore storage errors */
  }
  return null
}

let refCount = 0
let mql: MediaQueryList | null = null
const onMediaChange = (e: MediaQueryListEvent) => {
  viewportMobile.value = e.matches
}

export function useMobileShell() {
  onMounted(() => {
    refCount += 1
    if (refCount === 1 && typeof window !== 'undefined' && typeof window.matchMedia === 'function') {
      mql = window.matchMedia(MOBILE_QUERY)
      viewportMobile.value = mql.matches
      mql.addEventListener('change', onMediaChange)
    }
  })
  onUnmounted(() => {
    refCount = Math.max(0, refCount - 1)
    if (refCount === 0 && mql) {
      mql.removeEventListener('change', onMediaChange)
      mql = null
    }
  })

  const isMobileShell = computed(() => {
    if (overrideMode.value === 'mobile') return true
    if (overrideMode.value === 'desktop') return false
    return viewportMobile.value
  })

  function setUiMode(mode: 'mobile' | 'desktop' | null) {
    overrideMode.value = mode
    try {
      if (mode) window.sessionStorage.setItem(OVERRIDE_KEY, mode)
      else window.sessionStorage.removeItem(OVERRIDE_KEY)
    } catch {
      /* ignore */
    }
  }

  return { isMobileShell, viewportMobile, overrideMode, setUiMode }
}
