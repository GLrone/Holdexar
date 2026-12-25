<script setup lang="ts">
import { ref, useAttrs, useId, watch } from 'vue'
import { usePanelWidth, type DrawerSize } from '@/composables/usePanelWidth'
import { useI18n } from '@/locales'

import { useOverlayA11y } from './useOverlayA11y'

const props = withDefaults(
  defineProps<{
    title?: string
    width?: string
    resizable?: DrawerSize
    /** 点击遮罩关闭（仅 modal=true 时生效） */
    maskClosable?: boolean
    /** 是否模态（有遮罩+锁滚动），默认 true；非模态时底层可交互 */
    modal?: boolean
    /** 是否显示默认头部，默认 true；设为 false 时由 slot 完全自定义内容 */
    withHeader?: boolean
    /** 顶部偏移像素（如避开 sticky 导航栏），默认 0 */
    top?: number
  }>(),
  { title: '', width: '250px', maskClosable: true, modal: true, withHeader: true, top: 0 },
)

const attrs = useAttrs()
const model = defineModel<boolean>({ default: false })
const panel = ref<HTMLElement | null>(null)
const { t } = useI18n()
const panelId = useId()
const resize = props.resizable && usePanelWidth(props.resizable)
if (resize) {
  watch(panel, el => { resize.detailBody.value = el ? document.documentElement : null })
}

// 焦点管理与 Esc 只归模态管：非模态抽屉底层可交互，不抢焦点、不拦按键
useOverlayA11y(model, panel, () => props.modal)

// 仅模态时锁定 body 滚动；非模态不锁
watch(model, (v) => {
  if (props.modal) {
    document.body.style.overflow = v ? 'hidden' : ''
  }
})

defineOptions({ inheritAttrs: false })
</script>

<template>
  <Teleport to="body">
    <Transition name="hl-drawer-fade" appear>
      <div v-if="model && modal" class="hl-drawer-mask" @click="maskClosable && (model = false)" />
    </Transition>
    <Transition name="hl-drawer-slide" appear>
      <div
        v-if="model"
        ref="panel"
        :id="panelId"
        class="hl-drawer"
        :class="[attrs.class, { 'hl-drawer--non-modal': !modal }]"
        :role="modal ? 'dialog' : undefined"
        :aria-modal="modal ? true : undefined"
        :aria-label="title || undefined"
        :tabindex="modal ? -1 : undefined"
        :style="[
          attrs.style as Record<string, string>,
          {
            width: resize ? resize.sidebarWidth.value + 'px' : width,
            maxWidth: resize ? '96vw' : undefined,
            top: top ? top + 'px' : undefined,
            height: top ? `calc(100% - ${top}px)` : undefined,
          },
        ]"
      >
        <div
          v-if="resize"
          v-bind="resize.grip.value"
          class="hl-panel-grip"
          :aria-controls="panelId"
          :aria-label="t('gameDetail.sidebar.drawer')"
          :title="t('gameDetail.sidebar.hint')"
        />
        <div v-if="withHeader" class="hl-drawer__head">
          {{ title }}
          <button type="button" class="hl-dialog__close" @click="model = false">✕</button>
        </div>
        <div class="hl-drawer__body" :class="{ 'hl-drawer__body--full': !withHeader }">
          <slot />
        </div>
      </div>
    </Transition>
  </Teleport>
</template>
