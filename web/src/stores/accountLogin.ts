import { defineStore } from 'pinia'
import { computed, ref } from 'vue'

import { ApiError, accountLoginApi, type LoginSessionState } from '@/api/client'
import { message } from '@/components/ui'
import { beginTask, endTask, updateTask } from '@/components/ui/island'
import { errorText } from '@/lib/errorText'
import { useI18n } from '@/locales'
import { useAccountStore } from './account'

/** 跨页跟进登录会话，密码和验证码只从表单提交。 */
export const useAccountLoginStore = defineStore('accountLogin', () => {
  const { t } = useI18n()
  const account = useAccountStore()
  const task = 'account-login'
  const route = { to: '/account' }
  const loginState = ref<LoginSessionState | null>(null)
  const loginCodeError = ref('')
  const loginCodeAccepted = ref(false)
  const loginCodeMode = ref(false)
  const pending = ref(false)
  const loginActive = computed(() => !!loginState.value && !['idle', 'failed', 'done'].includes(loginState.value.state))
  const loginStateTip = computed(() => {
    switch (loginState.value?.state) {
      case 'signing': return t('settings.steam.loginSigning')
      case 'awaiting_code': return t('settings.steam.loginCodeTitle')
      case 'awaiting_confirmation':
        if (loginCodeMode.value) return t('settings.steam.loginCodeTitle')
        return t(loginCodeAccepted.value ? 'settings.steam.loginConfirmWaitCode' : 'settings.steam.loginConfirmWait')
      case 'finalizing': return t('settings.steam.loginFinalizing')
      case 'done': return t('settings.steam.loginDone')
      default: return ''
    }
  })

  let timer: number | undefined
  let sequence = 0
  function stopPolling() {
    ++sequence
    window.clearTimeout(timer)
    timer = undefined
  }

  function apply(state: LoginSessionState) {
    const watching = loginActive.value
    stopPolling()
    loginState.value = state
    if (loginActive.value) {
      if (watching) updateTask(task, loginStateTip.value)
      else beginTask(task, loginStateTip.value, route)
      timer = window.setTimeout(refresh, 1000)
      return
    }
    endTask(task)
    loginCodeAccepted.value = loginCodeMode.value = false
    loginCodeError.value = ''
    if (state.state === 'failed') {
      if (watching) message.error(state.error || t('settings.steam.loginStartFailed'), route)
      return
    }
    loginState.value = null
    if (!watching) return
    if (state.state === 'done') {
      message.success(t('settings.steam.loginDone'), route)
      void account.load()
    } else message.info(t('settings.steam.loginCanceled'), route)
  }

  async function refresh() {
    const seq = ++sequence
    try {
      const state = await accountLoginApi.status()
      if (seq === sequence) apply(state)
    } catch {
      if (seq !== sequence || !loginActive.value) return
      updateTask(task, t('settings.steam.loginReconnect'))
      timer = window.setTimeout(refresh, 3000)
    }
  }

  function attach() {
    if (!loginActive.value && !pending.value) return refresh()
  }

  async function start(submit: () => ReturnType<typeof accountLoginApi.start>) {
    if (loginActive.value || pending.value) return
    pending.value = true
    stopPolling()
    const signing: LoginSessionState = {
      state: 'signing', message: '', error: '', code_hint: '', started_at: '', updated_at: '',
    }
    loginState.value = signing
    beginTask(task, loginStateTip.value, route)
    try {
      const res = await submit()
      if (res.ok) apply(res.state)
      else if (res.busy) await refresh()
      else apply({ ...signing, state: 'failed', error: res.error || res.state?.error || t('settings.steam.loginStartFailed') })
    } catch (e) {
      if (e instanceof ApiError && e.status === 409) await refresh()
      else apply({ ...signing, state: 'failed', error: errorText(e) })
    } finally {
      pending.value = false
    }
  }

  async function submitCode(submit: () => ReturnType<typeof accountLoginApi.code>) {
    if (!loginActive.value || pending.value) return false
    pending.value = true
    loginCodeError.value = ''
    stopPolling()
    updateTask(task, t('settings.steam.loginSigning'))
    try {
      const res = await submit()
      if (res.ok) {
        loginCodeAccepted.value = true
        loginCodeMode.value = false
      } else loginCodeError.value = res.error || t('common.error.request')
      apply(res.state)
      if (loginCodeError.value) message.error(loginCodeError.value, route)
      return res.ok
    } catch (e) {
      loginCodeError.value = errorText(e)
      message.error(loginCodeError.value, route)
      updateTask(task, loginStateTip.value)
      timer = window.setTimeout(refresh, 1000)
      return false
    } finally {
      pending.value = false
    }
  }

  async function cancel() {
    if (!loginActive.value || pending.value) return
    pending.value = true
    stopPolling()
    try {
      const res = await accountLoginApi.cancel()
      if (!res.ok) throw new Error(t('common.error.request'))
      apply(res.state)
    } catch (e) {
      message.error(errorText(e), route)
      if (loginActive.value) timer = window.setTimeout(refresh, 1000)
    } finally {
      pending.value = false
    }
  }

  return { loginState, loginActive, loginStateTip, loginCodeMode, loginCodeError, loginCodeAccepted, pending,
    attach, start, submitCode, cancel }
})
