import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { parse } from '@vue/compiler-sfc'
import { createPinia, defineStore, setActivePinia, storeToRefs } from 'pinia'
import { computed, ref } from 'vue'
import ts from 'typescript'

class ApiError extends Error {
  status = 409
}

function polling(initialState: string) {
  setActivePinia(createPinia())
  const store = readFileSync(new URL('../src/stores/accountLogin.ts', import.meta.url), 'utf8')
  const source = readFileSync(new URL('../src/views/account/Index.vue', import.meta.url), 'utf8')
  const view = parse(source).descriptor.scriptSetup!.content
  const ast = ts.createSourceFile('Account.ts', view, ts.ScriptTarget.Latest, true)
  const form = ast.statements.filter(s => ts.isFunctionDeclaration(s)
    && ['startPasswordLogin', 'submitLoginCode'].includes(s.name?.text ?? '')).map(s => s.getText(ast))
  assert.equal(form.length, 2)
  const code = [
    store.replace(/^import .*$/gm, '').replace(/^export /gm, ''),
    'const login = useAccountLoginStore()',
    'const { loginCodeError } = storeToRefs(login)',
    ...form,
  ].join('\n')
  const js = ts.transpileModule(code, { compilerOptions: { target: ts.ScriptTarget.ESNext } }).outputText
  let callback: (() => Promise<void>) | undefined
  let reads = 0
  let loads = 0
  let codes = 0
  const messages: string[] = []
  const tasks: string[] = []
  const response = { state: initialState, error: '' }
  const api = {
    async status() { reads++; return { ...response } },
    async start() { return { ok: false, error: 'Steam 暂时不可用' } },
    async cancel() { return { ok: true, state: { state: 'idle' } } },
    async code() { codes++; return { ok: false, state: response, error: '验证码不正确' } },
  }
  const record = (text: string) => messages.push(text)
  const task = (_: string, text: string) => tasks.push(text)
  const t = (key: string) => key
  const bindings = {
    computed, ref, defineStore, storeToRefs, ApiError, t, useI18n: () => ({ t }),
    useAccountStore: () => ({ load() { loads++ } }),
    accountLoginApi: api, errorText: (e: Error) => e.message,
    loginAccount: ref('test'), loginPassword: ref('test-password'), loginCodeInput: ref(''),
    message: { success: record, error: record, info: record, warning: record },
    beginTask: task, updateTask: task, endTask: () => tasks.push('end'),
    window: {
      setTimeout(handler: () => Promise<void>) { callback = handler; return 7 },
      clearTimeout() { callback = undefined },
    },
  }
  const actions = new Function(...Object.keys(bindings),
    js + '\nreturn { login, startPasswordLogin, submitLoginCode }')(...Object.values(bindings))
  return { ...actions, api, response, bindings, tasks, messages, callback: () => callback,
    reads: () => reads, loads: () => loads, codes: () => codes }
}

test('切页复用同一登录轮询，完成后更新账号、关闭状态胶囊任务，只报一次成功', async () => {
  const h = polling('awaiting_confirmation')
  await h.login.attach()
  await h.login.attach()
  assert.equal(h.reads(), 1)
  assert.deepEqual(h.tasks, ['settings.steam.loginConfirmWait'])
  h.response.state = 'done'
  await h.callback()()
  assert.equal(h.login.loginActive, false)
  assert.equal(h.callback(), undefined)
  assert.equal(h.tasks.at(-1), 'end')
  await h.login.attach()
  assert.deepEqual(h.messages, ['settings.steam.loginDone'])
  assert.equal(h.loads(), 1)
})

test('已完成的登录多次进页不重放条幅或提示', async () => {
  const h = polling('done')
  await h.login.attach()
  await h.login.attach()
  assert.equal(h.login.loginState, null)
  assert.deepEqual(h.messages, [])
  assert.equal(h.loads(), 0)
  assert.equal(h.callback(), undefined)
})

test('登录发起只返回失败原因时，保留原因、清除密码并结束等待', async () => {
  const h = polling('idle')
  await h.startPasswordLogin()
  assert.equal(h.login.loginState.state, 'failed')
  assert.equal(h.login.loginState.error, 'Steam 暂时不可用')
  assert.equal(h.bindings.loginPassword.value, '')
  assert.deepEqual(h.messages, ['Steam 暂时不可用'])
  assert.equal(h.callback(), undefined)
})

test('已有登录时接续状态，空码不发请求，错码反馈后仍能重试', async () => {
  const h = polling('awaiting_code')
  h.api.start = async () => { throw new ApiError() }
  await h.startPasswordLogin()
  assert.equal(h.login.loginActive, true)
  h.bindings.loginCodeInput.value = '  '
  await h.submitLoginCode()
  assert.equal(h.login.loginCodeError, 'settings.steam.loginCodeTitle')
  assert.equal(h.codes(), 0)
  h.bindings.loginCodeInput.value = 'abcde'
  await h.submitLoginCode()
  assert.equal(h.codes(), 1)
  assert.equal(h.login.loginCodeError, '验证码不正确')
  assert.equal(typeof h.callback(), 'function')
})

test('取消失败保留输入和轮询，登录失败后停止等待', async () => {
  const h = polling('awaiting_code')
  await h.login.attach()
  h.api.cancel = async () => { throw new Error('暂时无法取消') }
  await h.login.cancel()
  assert.equal(h.login.loginState.state, 'awaiting_code')
  assert.deepEqual(h.messages, ['暂时无法取消'])
  h.response.state = 'failed'
  h.response.error = '登录未完成'
  await h.callback()()
  assert.equal(h.callback(), undefined)
  assert.equal(h.tasks.at(-1), 'end')
  assert.equal(h.login.loginState.error, '登录未完成')
  assert.deepEqual(h.messages, ['暂时无法取消', '登录未完成'])
})

test('确认取消后忽略较晚返回的旧状态，不恢复旧轮询', async () => {
  const h = polling('awaiting_code')
  await h.login.attach()
  const stale = h.callback()()
  await h.login.cancel()
  await stale
  assert.equal(h.login.loginState, null)
  assert.equal(h.callback(), undefined)
  assert.deepEqual(h.messages, ['settings.steam.loginCanceled'])
})
