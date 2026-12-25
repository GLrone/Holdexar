<script setup lang="ts">
import { computed, ref, useAttrs, useId } from 'vue'
import { useI18n } from '@/locales'
import { activityManager } from './activity/activityManager'
import { beginTask, endTask } from './island'
import { message } from './message'

defineOptions({ inheritAttrs: false })

/**
 * 标准按键 —— 艺术按键优先。
 * 传入 art 时渲染 .hl-btn-art（pattern 图案阴影 / outline 粗描边 / combo 深色波浪），
 * 否则渲染常规 .hl-btn 变体。视觉规范见 web/dev/component-framework.html。
 */
const props = withDefaults(
  defineProps<{
    /** 常规变体（art 未设置时生效） */
    variant?: 'default' | 'primary' | 'success' | 'danger' | 'warning' | 'info' | 'ghost' | 'text'
    /** 艺术按键方案：设置后优先于 variant */
    art?: '' | 'pattern' | 'outline' | 'combo'
    /** 艺术配色 / 图案（pattern 支持 steam|game|premium|discount 图案） */
    tone?: '' | 'green' | 'blue' | 'pink' | 'dark' | 'wine' | 'red' | 'steam' | 'game' | 'premium' | 'discount'
    /** 艺术按键矩形圆角变体 */
    rect?: boolean
    size?: 'md' | 'sm' | 'lg'
    block?: boolean
    disabled?: boolean
    /** 未指定时跟随点击回调的异步执行状态 */
    loading?: boolean
    type?: 'button' | 'submit' | 'reset'
  }>(),
  {
    variant: 'default',
    art: '',
    tone: '',
    rect: false,
    size: 'md',
    block: false,
    disabled: false,
    loading: undefined,
    type: 'button',
  },
)

const attrs = useAttrs()
const { t } = useI18n()
const key = `button-${useId()}`
const pending = ref(false)
const busy = computed(() => props.loading ?? pending.value)

function followAction(result: Promise<unknown>, label: string, doc?: Document) {
  const initial = new Set(activityManager.activities.map(item => item.id))
  const dialogs = () => doc?.querySelectorAll('[role="dialog"],[role="alertdialog"]').length ?? 0
  const open = dialogs()
  const hasFeedback = (finished: boolean) => activityManager.activities.some(item =>
    !initial.has(item.id) && item.source !== 'button' && item.kind !== 'system' &&
    (item.title.includes(label) || (finished && item.kind === 'notice' && item.status !== 'running')),
  )
  let started = false
  const delay = setTimeout(() => {
    if (dialogs() > open || hasFeedback(false)) return
    started = true
    beginTask(key, t('island.action.running', { label }))
  }, 650)
  function finish(failed: boolean) {
    clearTimeout(delay)
    if (started) endTask(key)
    if (hasFeedback(true)) return
    if (failed) message.error(t('island.action.failed', { label }))
    else if (started) message.info(t('island.action.ended', { label }))
  }
  return result.then(value => {
    finish(!!value && typeof value === 'object' && 'ok' in value && value.ok === false)
    return value
  }, error => {
    finish(true)
    throw error
  })
}

function buttonAttrs() {
  const click = attrs.onClick
  // 展开控件加载时仍可收起，表单由提交事件管理等待状态。
  if (props.type !== 'button' || attrs['aria-expanded'] != null || typeof click !== 'function') return attrs
  return {
    ...attrs,
    onClick(event: MouseEvent) {
      if (props.disabled || busy.value || pending.value) return
      const el = event?.currentTarget as HTMLElement | null
      const label = (el?.ariaLabel || el?.title || el?.innerText || '').trim()
      const before = activityManager.activities
      const result = click(event)
      if (!(result instanceof Promise)) return result
      pending.value = true
      const action = label && before === activityManager.activities ? followAction(result, label, el?.ownerDocument) : result
      return action.finally(() => { pending.value = false })
    },
  }
}

const classes = computed(() => {
  if (props.art) {
    return [
      'hl-btn-art',
      `hl-btn-art--${props.art}`,
      props.tone ? `hl-btn-art--${props.tone}` : '',
      props.rect ? 'hl-btn-art--rect' : '',
      props.size === 'sm' ? 'hl-btn-art--sm' : '',
    ]
  }
  return [
    'hl-btn',
    props.variant !== 'default' ? `hl-btn--${props.variant}` : '',
    props.size === 'sm' ? 'hl-btn--sm' : '',
    props.size === 'lg' ? 'hl-btn--lg' : '',
    props.block ? 'hl-btn--block' : '',
  ]
})
</script>

<template>
  <button
    :type="type"
    :class="classes"
    :disabled="disabled || busy || undefined"
    :aria-busy="busy || undefined"
    v-bind="buttonAttrs()"
  >
    <span v-if="art" class="hl-btn-art__txt">
      <span v-if="busy" class="hl-spinner hl-spinner--inline" aria-hidden="true" /><slot />
    </span>
    <template v-else>
      <span v-if="busy" class="hl-spinner hl-spinner--inline" aria-hidden="true" /><slot />
    </template>
  </button>
</template>
