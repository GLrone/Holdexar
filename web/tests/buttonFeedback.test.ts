import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import { test } from 'node:test'
import { compileScript, parse } from '@vue/compiler-sfc'
import { createRenderer, nextTick, withModifiers, type Component } from 'vue'
import ts from 'typescript'
import { activityManager } from '../src/components/ui/activity/activityManager.ts'
import * as island from '../src/components/ui/island.ts'

const source = readFileSync(new URL('../src/components/ui/HlButton.vue', import.meta.url), 'utf8')
const { content } = compileScript(parse(source).descriptor, { id: 'button', inlineTemplate: true })
const code = ts.transpileModule(content, {
  compilerOptions: { target: ts.ScriptTarget.ESNext, module: ts.ModuleKind.CommonJS },
}).outputText
const component = {} as { default: Component }
const require = createRequire(import.meta.url)
const notices: string[] = []
new Function('require', 'exports', code)((path: string) => {
  if (path === '@/locales') return { useI18n: () => ({ t: (key: string, { label }: { label: string }) => key + label }) }
  if (path === './activity/activityManager') return { activityManager }
  if (path === './island') return island
  if (path === './message') return { message: { info: (s: string) => notices.push(s), error: (s: string) => notices.push(s) } }
  return require(path)
}, component)

type Element = Record<string, unknown> & { parent?: Element }
function mount(props: Record<string, unknown>) {
  const children = new Set<Element>()
  const renderer = createRenderer<Element, Element>({
    createElement: () => ({}), createText: () => ({}), createComment: () => ({}),
    patchProp(el, key, _, value) { el[key] = value },
    insert(el, parent) { el.parent = parent; children.add(el) },
    remove(el) { children.delete(el) },
    parentNode: el => el.parent ?? null, nextSibling: () => null,
    setText() {}, setElementText() {},
  })
  const button = renderer.createApp(component.default, props).mount({}).$el
  const spinner = () => [...children].some(el => String(el.class).includes('hl-spinner'))
  return { button, spinner }
}

test('普通按钮等待返回结果并阻止重复点击，保留点击事件和业务返回值', async () => {
  const request = Promise.withResolvers<{ ok: boolean }>()
  let calls = 0
  const event = { stopPropagation() { calls++ } }
  const { button, spinner } = mount({
    class: 'action', title: '保存',
    onClick: withModifiers((e: Event) => { assert.equal(e, event); return request.promise }, ['stop']),
  })
  assert.match(button.class, /hl-btn action/)
  assert.equal(button.title, '保存')
  const result = button.onClick(event)
  button.onClick(event)
  await nextTick()
  assert.equal(calls, 1)
  assert.equal(spinner(), true)
  assert.equal(button.disabled, true)
  assert.equal(button['aria-busy'], true)
  request.resolve({ ok: false })
  assert.deepEqual(await result, { ok: false })
  assert.equal(button.disabled, undefined)
  assert.equal(button['aria-busy'], undefined)
  assert.equal(spinner(), false)
})

test('艺术按钮的异步异常继续交由原调用链处理，失败后可重试', async () => {
  const request = Promise.withResolvers()
  const { button, spinner } = mount({ art: 'outline', onClick: () => request.promise })
  const result = button.onClick()
  await nextTick()
  assert.equal(spinner(), true)
  request.reject(new Error('failed'))
  await assert.rejects(result, /failed/)
  assert.equal(spinner(), false)
  assert.equal(button.disabled, undefined)
})

test('显式加载、表单、展开控件及同步处理沿用原语义', async () => {
  const click = async () => true
  for (const props of [{ type: 'submit' }, { type: 'reset' }, { 'aria-expanded': false }]) {
    const { button } = mount({ ...props, onClick: click })
    assert.equal(button.onClick, click)
  }
  assert.equal(mount({ loading: true }).spinner(), true)
  const manual = mount({ loading: false, onClick: click })
  assert.equal(await manual.button.onClick(), true)
  assert.equal(manual.spinner(), false)
  assert.equal(mount({ onClickOnce: click }).button.onClickOnce, click)
  const { button } = mount({ onClick: () => 123 })
  assert.equal(button.onClick(), 123)
  assert.equal(button.onClick(), 123)
})

test('慢操作报告等待和返回，显式任务不重复上岛，拒绝及业务失败不报成功', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] })
  t.after(() => activityManager.clear())
  const event = { currentTarget: { innerText: 'Refresh' } }
  for (const result of [true, { ok: false }, new Error('failed')]) {
    const deferred = Promise.withResolvers()
    const { button } = mount({ onClick: () => deferred.promise })
    const done = button.onClick(event)
    t.mock.timers.tick(649)
    assert.equal(activityManager.count, 0)
    t.mock.timers.tick(1)
    assert.equal(activityManager.activities[0]?.title, 'island.action.runningRefresh')
    if (result instanceof Error) {
      deferred.reject(result)
      await assert.rejects(done, /failed/)
    } else {
      deferred.resolve(result)
      assert.equal(await done, result)
    }
    assert.equal(activityManager.count, 0)
    assert.equal(notices.pop(), result === true ? 'island.action.endedRefresh' : 'island.action.failedRefresh')
  }
  const { button } = mount({ onClick: async () => island.beginTask('actual', 'sync') })
  const promise = button.onClick(event)
  t.mock.timers.tick(1000)
  await promise
  assert.deepEqual(activityManager.activities.map(item => item.title), ['sync'])
  assert.equal(notices.length, 0)
})

test('确认窗口等待用户选择时不计作后台操作', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] })
  const deferred = Promise.withResolvers()
  const { button } = mount({ onClick: () => deferred.promise })
  const dialogs: string[] = []
  const ownerDocument = { querySelectorAll: () => dialogs }
  const done = button.onClick({ currentTarget: { innerText: 'Delete', ownerDocument } })
  dialogs.push('Confirm')
  t.mock.timers.tick(1000)
  assert.equal(activityManager.count, 0)
  deferred.resolve(false)
  await done
  assert.deepEqual(notices, [])
})
