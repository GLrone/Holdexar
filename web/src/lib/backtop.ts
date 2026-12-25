export const pageSelector = '.view-container, .m-scroll'
const listSelector = '.hl-scroll-list'
const logSelector = '.logs-box'
export const scrollerSelector = `${pageSelector}, ${listSelector}, ${logSelector}`

export function backtopTargets(root: HTMLElement): HTMLElement[] {
  const page = root.querySelector<HTMLElement>(pageSelector)
  if (!page) return []
  const inner = page.querySelector<HTMLElement>(listSelector) ?? page.querySelector<HTMLElement>(logSelector)
  if (page.scrollTop + (inner?.scrollTop ?? 0) < 240) return []
  return inner ? [page, inner] : [page]
}

export function scrollToTop(targets: HTMLElement[], reducedMotion: boolean) {
  const page = targets[0]
  if (!page) return
  if (!page.hasAttribute('tabindex')) {
    page.tabIndex = -1
    page.addEventListener('blur', () => page.removeAttribute('tabindex'), { once: true })
  }
  page.focus({ preventScroll: true })
  for (const el of targets) el.scrollTo({ top: 0, behavior: reducedMotion ? 'instant' : 'smooth' })
}
