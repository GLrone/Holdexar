import assert from 'node:assert/strict'
import { test } from 'node:test'
import { effectScope, nextTick } from 'vue'
import { usePanelWidth, type DrawerSize } from '../src/composables/usePanelWidth.ts'

function setup(initial: string | null = null, drawer?: DrawerSize) {
  const writes: (string | null)[] = []
  let size = 1200
  let resize = () => {}
  let captured = false
  let disconnected = false
  Object.defineProperty(globalThis, 'localStorage', { configurable: true, value: {
    getItem: () => writes.length ? writes.at(-1) : initial,
    setItem: (_key: string, value: string) => writes.push(value),
    removeItem: () => writes.push(null),
  } })
  Object.defineProperty(globalThis, 'ResizeObserver', { configurable: true, value: class {
    constructor(callback: () => void) { resize = callback }
    observe() {}
    disconnect() { disconnected = true }
  } })
  const scope = effectScope()
  const model = scope.run(() => usePanelWidth(drawer))!
  model.detailBody.value = { get clientWidth() { return size } } as HTMLElement
  const currentTarget = {
    setPointerCapture() { captured = true },
    releasePointerCapture() { captured = false },
    hasPointerCapture() { return captured },
  }
  const pointer = (clientX: number, pointerId = 1) =>
    ({ currentTarget, clientX, pointerId, button: 0, isPrimary: true } as unknown as PointerEvent)
  return {
    ...model, writes, pointer, scope,
    key: (key: string) => model.grip.value.onKeydown({ key, preventDefault() {}, stopPropagation() {} } as KeyboardEvent),
    resizeTo(width: number) { size = width; resize() },
    cleaned: () => disconnected && !captured,
  }
}

test('拖动即时预览，松手只保存一次，重新进入和临时缩窄不丢失偏好', async () => {
  const s = setup('corrupt')
  await nextTick()
  assert.equal(s.sidebarWidth.value, 264)
  s.grip.value.onPointerdown(s.pointer(300))
  s.grip.value.onPointermove(s.pointer(380))
  s.grip.value.onPointermove(s.pointer(550, 2))
  assert.equal(s.sidebarWidth.value, 344)
  assert.deepEqual(s.writes, [])
  s.grip.value.onPointerup(s.pointer(380))
  assert.deepEqual(s.writes, ['344'])
  assert.equal(s.scope.run(usePanelWidth)!.sidebarWidth.value, 344)
  s.resizeTo(760)
  assert.equal(s.sidebarWidth.value, 264)
  s.key('ArrowRight')
  s.key('End')
  s.resizeTo(1200)
  assert.equal(s.sidebarWidth.value, 344)
  assert.deepEqual(s.writes, ['344'])
  s.scope.stop()
})

test('键盘调整、上下限、重置与拖动取消共用同一宽度，离开页面时释放拖动', async () => {
  const s = setup()
  await nextTick()
  s.key('ArrowRight')
  assert.equal(s.sidebarWidth.value, 280)
  s.key('ArrowLeft')
  assert.equal(s.sidebarWidth.value, 264)
  s.key('Home')
  assert.equal(s.sidebarWidth.value, 208)
  s.key('End')
  assert.equal(s.sidebarWidth.value, 432)
  s.key('Enter')
  assert.equal(s.sidebarWidth.value, 264)
  assert.equal(s.writes.at(-1), null)
  s.grip.value.onPointerdown(s.pointer(300))
  s.grip.value.onPointermove(s.pointer(100))
  assert.equal(s.sidebarWidth.value, 208)
  s.key('Escape')
  assert.equal(s.sidebarWidth.value, 264)
  s.grip.value.onPointerdown(s.pointer(300))
  s.grip.value.onPointermove(s.pointer(420))
  s.resizeTo(700)
  s.grip.value.onPointerup(s.pointer(420))
  s.resizeTo(1200)
  assert.equal(s.sidebarWidth.value, 264)
  s.grip.value.onPointerdown(s.pointer(300))
  s.scope.stop()
  assert.ok(s.cleaned())
})

test('右侧详情面板向左拉宽，关闭再打开读取其他卡片保存的值，窄屏不覆盖偏好', async () => {
  const s = setup('820', { key: 'offer', width: 720 })
  await nextTick()
  assert.equal(s.sidebarWidth.value, 820)
  s.grip.value.onPointerdown(s.pointer(500))
  s.grip.value.onPointerup(s.pointer(400))
  assert.deepEqual(s.writes, ['920'])
  s.key('ArrowRight')
  assert.equal(s.sidebarWidth.value, 904)
  s.resizeTo(800)
  assert.equal(s.sidebarWidth.value, 768)
  s.resizeTo(1200)
  assert.equal(s.sidebarWidth.value, 904)
  s.detailBody.value = null
  await nextTick()
  s.writes.push('880')
  s.detailBody.value = { clientWidth: 1200 } as HTMLElement
  await nextTick()
  assert.equal(s.sidebarWidth.value, 880)
  s.grip.value.onDblclick()
  assert.equal(s.sidebarWidth.value, 720)
  s.scope.stop()
})
