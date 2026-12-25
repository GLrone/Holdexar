import assert from 'node:assert/strict'
import { test } from 'node:test'
import { backtopTargets, scrollToTop } from '../src/lib/backtop.ts'

function scroller(name: string, scrollTop: number, child?: HTMLElement) {
  const calls: unknown[] = []
  const el = {
    scrollTop,
    querySelector: (selector: string) => child && selector.split(', ').includes(child.className) ? child : null,
    className: name,
    hasAttribute: () => true,
    focus: (options: FocusOptions) => calls.push(options),
    scrollTo: (options: ScrollToOptions) => calls.push(options),
  }
  return { el: el as unknown as HTMLElement, calls }
}

test('主页面回顶只处理当前页面，忽略侧栏、弹窗和卡片内的小滚动区', () => {
  for (const name of ['.view-container', '.m-scroll']) {
    const card = scroller('.review-list', 600)
    const page = scroller(name, 239, card.el)
    const root = scroller('#app', 0, page.el)
    assert.deepEqual(backtopTargets(root.el), [])
    page.el.scrollTop = 240
    scrollToTop(backtopTargets(root.el), false)
    assert.deepEqual(page.calls, [{ preventScroll: true }, { top: 0, behavior: 'smooth' }])
    assert.deepEqual(card.calls, [])
  }
  for (const name of ['.hl-drawer', '.hl-sb', '.hl-dialog']) {
    assert.deepEqual(backtopTargets(scroller('#app', 0, scroller(name, 600).el).el), [])
  }
})

test('键盘回顶给主页面临时焦点，离开后还原原有的 Tab 顺序', () => {
  const page = scroller('.m-scroll', 300)
  let leave: () => void
  Object.assign(page.el, {
    hasAttribute: () => false,
    addEventListener(type: string, fn: () => void) {
      assert.equal(type, 'blur')
      leave = fn
    },
    removeAttribute(name: string) { page.calls.push(name) },
  })
  scrollToTop([page.el], true)
  assert.equal(page.el.tabIndex, -1)
  leave!()
  assert.equal(page.calls.at(-1), 'tabindex')
})

test('游戏列表与日志区滚动时也能回顶，减少动态效果时直接归零', () => {
  for (const name of ['.hl-scroll-list', '.logs-box']) {
    const list = scroller(name, 500)
    const page = scroller('.view-container', 30, list.el)
    const root = scroller('#app', 0, page.el)
    const targets = backtopTargets(root.el)
    assert.deepEqual(list.calls, [])
    scrollToTop(targets, true)
    assert.deepEqual(page.calls, [{ preventScroll: true }, { top: 0, behavior: 'instant' }])
    assert.deepEqual(list.calls, [{ top: 0, behavior: 'instant' }])
    list.el.scrollTop = 0
    assert.deepEqual(backtopTargets(root.el), [])
  }
})
