<script setup lang="ts">
/**
 * HlSectionRail —— 页内分节定位轨（二级侧边栏）。
 *
 * 紧贴主侧边栏右缘的细刻度列：每个 [data-section] 分节一枚横向段落，
 * 激活段（scrollspy 判定）变长变主色，光标邻近段平滑生长；
 * 点击段落 = 平滑滚动到对应分节。
 *
 * 动效引擎：单个 rAF 循环驱动全部段落，段状态**不进响应式系统**——每帧把 0..1 写进
 * 各段自己的 CSS 自定义属性 `--effect`，长度/颜色/位移三条曲线同读这一个值
 * （见 hl-framework.css 的 `.hl-rail__seg`），所以一帧只碰 DOM 样式，不触发重渲染。
 * 缓动按两帧时间差做指数插值而非「每帧走固定比例」，故帧率无关——
 * 120Hz 与 60Hz 下跟手感一致，不会在慢机器上整体变迟钝。
 * 分节由视图层声明（data-section="分节名"），本组件自动发现；
 * MutationObserver 兜住晚挂载分节（game-detail 接口返回后才渲染等）。
 */
import { nextTick, onBeforeUnmount, onMounted, ref, useId } from 'vue'
import { isNavigationFailure, NavigationFailureType, useRoute, useRouter } from 'vue-router'
import { useI18n, type MessageKey } from '@/locales'

/** 单个分节（自动扫描 [data-section] 生成） */
export interface HlSectionRailItem {
  label: string
  el: HTMLElement
}

const props = withDefaults(
  defineProps<{
    /** 滚动容器选择器（分节在该容器内扫描） */
    container?: string
    /** 分节锚点选择器（label 取 data-section 属性值） */
    selector?: string
    /** 光标邻近感应半径（px） */
    proximityRadius?: number
    /** 邻近动画半衰期（ms，越小越跟手） */
    halfLife?: number
    /** 邻近时段落位移上限（px） */
    maxShift?: number
  }>(),
  {
    container: '.view-container',
    selector: '[data-section]',
    proximityRadius: 48,
    halfLife: 70,
    maxShift: 3,
  },
)

/** scrollspy 阈值线：距滚动容器顶部的分节判定线（px） */
const SPY_THRESHOLD = 96

const sections = ref<HlSectionRailItem[]>([])
const activeIndex = ref(-1)
const railListEl = ref<HTMLElement | null>(null)

/* 引擎状态（非响应式：rAF 热路径不走 proxy） */
const targets: number[] = []
const currents: number[] = []
let rafId: number | null = null
let lastTime = 0
let containerEl: HTMLElement | null = null
let mutationObserver: MutationObserver | null = null
let mutationTimer: number | undefined
let scrollRaf = false

/* 点击粘滞：平滑滚动途中 spy 以中间位置覆盖点击目标。粘滞期不按时长冻结，
   而是跟随滚动：滚动进行中每次 scroll 事件续期，停手后短暂宽限才释放——
   远距离跳转的平滑滚动可达一秒以上，固定时长会在途中过期、指针被中间分节扫回 */
let stickyIdx = -1
let stickyTimer: number | undefined

/* 悬停弹窗（cf-status-tip 同款：跟随光标、鼠标离开/滚动即收） */
const tip = ref<{ label: string; x: number; y: number } | null>(null)
let tipHideTimer: number | undefined

/* ── 跳转临时聚光：点段定位后目标分节亮起（导览同款视觉）──
   非模态：整个聚光层 pointer-events: none，聚光期间底层照常可点可滚。
   rAF 逐帧量靶点矩形，平滑滚动途中聚光框/镂空一直咬住分节，落地即就位。
   寿命跟随滚动：滚动未落定就一直保持（最短显示时长后仍继续），落定并停稳
   一小段才淡出——固定时长会让远距离跳转在途中就淡掉，用户只看到边框残影。 */
const FLASH_MIN_MS = 700
const FLASH_SETTLE_MS = 160
const FLASH_MAX_MS = 4000

const flash = ref<{ el: HTMLElement } | null>(null)
const flashBox = ref({ top: 0, left: 0, width: 0, height: 0 })
const flashViewport = ref({ w: 0, h: 0 })
/** 靶点首次量到才显示镂空/描边（量到前只暗化，不闪空框） */
const flashVisible = ref(false)
const flashFading = ref(false)
const flashMaskId = useId()
let flashRaf: number | null = null
let flashHideTimer: number | undefined
let flashFadeTimer: number | undefined

function startFlash(el: HTMLElement) {
  endFlash(false)
  flashViewport.value = { w: window.innerWidth, h: window.innerHeight }
  flash.value = { el }
  flashVisible.value = false
  flashFading.value = false
  const started = performance.now()
  let lastScrollTop = containerEl?.scrollTop ?? -1
  let lastScrollMoveAt = performance.now()
  const step = () => {
    const f = flash.value
    if (!f) return
    if (!f.el.isConnected) {
      endFlash(true)
      return
    }
    const now = performance.now()
    if (containerEl) {
      if (containerEl.scrollTop !== lastScrollTop) {
        lastScrollTop = containerEl.scrollTop
        lastScrollMoveAt = now
      }
    }
    const r = f.el.getBoundingClientRect()
    if (r.width > 0 && r.height > 0) {
      flashVisible.value = true
      flashBox.value = {
        top: r.top - 6,
        left: r.left - 6,
        width: r.width + 12,
        height: r.height + 12,
      }
    }
    const settled = now - lastScrollMoveAt >= FLASH_SETTLE_MS
    if (
      (now - started >= FLASH_MIN_MS && settled) ||
      now - started >= FLASH_MAX_MS
    ) {
      endFlash(true)
      return
    }
    flashRaf = requestAnimationFrame(step)
  }
  flashRaf = requestAnimationFrame(step)
  // 兜底清理：页面隐藏（rAF 冻结）时也能保证聚光层最终移除
  flashHideTimer = window.setTimeout(() => endFlash(true), FLASH_MAX_MS + 800)
}

function endFlash(fade: boolean) {
  if (flashRaf != null) {
    cancelAnimationFrame(flashRaf)
    flashRaf = null
  }
  window.clearTimeout(flashHideTimer)
  if (!flash.value) return
  if (fade) {
    flashFading.value = true
    window.clearTimeout(flashFadeTimer)
    flashFadeTimer = window.setTimeout(() => {
      flash.value = null
      flashFading.value = false
    }, 400)
  } else {
    // 换靶点重挂：不淡出，直接让位
    flash.value = null
    flashFading.value = false
  }
}

const reducedMotion = window.matchMedia('(prefers-reduced-motion: reduce)')
let pendingSection = useRoute().hash.slice(1)

const { t } = useI18n()

/* 分节标签：`data-section` 的值**优先按词条 key 解释**，取不到就原样显示。
 *
 * 属性值放 key 而不是直接放译文：`data-section` 同时是 ProductTour 的
 * querySelector 目标。写成 `:data-section="t('x.y')"` 会让锚点随语言变——
 * 切语言后 ProductTour 的选择器就选不中，引导高亮**静默落空**。写 key 则锚点
 * 与语言无关，显示仍是译文的。
 *
 * 兼容性：`t()` 的兜底链是「当前语言 → zh-CN → key 原文」，故仍是中文原文的
 * `data-section`（如 `data-section="添加提醒规则"`）不受影响，只是照原样显示。
 *
 * **在渲染期取**，不把结果写进 sections：那等于把语言冻在扫描那一刻，
 * 而这些分节是 MutationObserver 长期持有的（切语言后不会重扫）。 */
const labelOf = (s: { label: string }) =>
  s.label ? t(s.label as MessageKey) : t('rail.unnamed')

/** 遍历当前段落 li（v-for 子项，index 与 sections 对齐） */
function forEachItem(fn: (el: HTMLElement, i: number) => void) {
  const list = railListEl.value
  if (!list) return
  for (let i = 0; i < list.children.length; i++) fn(list.children[i] as HTMLElement, i)
}

/** 全量扫描容器内的分节锚点（路由切换 / DOM 变更后调用） */
function scan() {
  if (!containerEl) return
  const els = Array.from(containerEl.querySelectorAll<HTMLElement>(props.selector))
  const next = els.map((el) => ({
    // 原样保留（可能为空）：兜底词条在渲染期取，见 labelOf
    label: (el.dataset.section ?? '').trim(),
    el,
  }))
  const changed =
    next.length !== sections.value.length ||
    next.some((s, i) => s.el !== sections.value[i]?.el)
  sections.value = next
  if (changed) {
    targets.fill(0)
    currents.length = 0
  }
  // 分节未变但数据加载改变分节高度时，激活态须重算（首屏高亮不等到首次滚动）
  updateSpy()
  if (pendingSection) {
    const index = next.findIndex(item => item.label === pendingSection)
    if (index < 0) return
    pendingSection = ''
    jump(index)
  }
}

/** scrollspy：顶边已越过阈值线的最后一节（标准滚动监听语义）。
 *
 *  「跨距包含阈值线」的旧算法有两个盲区：矮分节（< 阈值线高度）点击定位后
 *  顶边落到 0、阈值线落进下一节，指针永远差一节；页尾矮节受页尾留白限制
 *  滚动到底也够不到阈值线，指针停在较早的分节。改按顶边判定后这两类落点
 *  都归位；嵌套分节时内层在文档序更靠后、顶边同时越线时天然胜出
 *  （外层容器如 family 的 Steam 家庭库不再恒占高亮）。 */
function updateSpy() {
  if (stickyIdx >= 0) return // 点击粘滞期内不覆盖
  if (!containerEl || !sections.value.length) {
    if (activeIndex.value !== -1) setActive(-1)
    return
  }
  const cTop = containerEl.getBoundingClientRect().top
  let best = -1
  for (let i = 0; i < sections.value.length; i++) {
    const el = sections.value[i].el
    if (!el.isConnected) continue
    if (el.getBoundingClientRect().top - cTop <= SPY_THRESHOLD) best = i
  }
  // 滚到底：末节可能永远够不到阈值线，钳位到最后一个已挂载分节。
  // 容器本身不滚（整页一屏放下）不做钳位——那不是「到底」，是根本没有滚动位置
  if (
    containerEl.scrollHeight > containerEl.clientHeight + 2 &&
    containerEl.scrollTop + containerEl.clientHeight >=
      containerEl.scrollHeight - 2
  ) {
    for (let i = sections.value.length - 1; i >= 0; i--) {
      if (sections.value[i].el.isConnected) {
        best = i
        break
      }
    }
  }
  // 全部分节仍在阈值线下方（页顶瞬间）→ 第一节
  if (best === -1) best = 0
  if (best !== activeIndex.value) setActive(best)
}

function setActive(idx: number) {
  activeIndex.value = idx
  if (reducedMotion.matches) {
    // 降级：无插值，直接吸附激活态
    forEachItem((el, i) => el.style.setProperty('--effect', i === idx ? '1' : '0'))
  } else {
    ensureLoop()
  }
}

/** 逐帧把 --effect 收拢到 max(邻近值, 激活值)。
 *
 *  缓动用**半衰期**表述：每过 halfLife 毫秒，当前值与目标的差距减半，
 *  即 k = 1 - 2^(-dt/halfLife)。取半衰期而非指数的时间常数，是因为它能直接读懂：
 *  「70ms 追平一半差距」比「70ms 后到达 63%」少一次脑内换算。
 *
 *  dt 上限 50ms：页面切回前台或长时间掉帧后，两帧间隔可能是几秒，
 *  不夹住的话这一帧的 k 会≈1，段落直接跳到位、看不出过渡。 */
function runFrame(now: number) {
  const dt = Math.min((now - lastTime) / 1000, 0.05)
  lastTime = now
  const halfLife = Math.max(props.halfLife, 1) / 1000
  const k = 1 - Math.pow(2, -dt / halfLife)

  let moving = false
  const active = activeIndex.value
  forEachItem((el, i) => {
    const target = Math.max(targets[i] || 0, active === i ? 1 : 0)
    const cur = currents[i] || 0
    const next = cur + (target - cur) * k
    const settled = Math.abs(target - next) < 0.0015
    const value = settled ? target : next
    currents[i] = value
    el.style.setProperty('--effect', value.toFixed(4))
    if (!settled) moving = true
  })

  rafId = moving ? requestAnimationFrame(runFrame) : null
}

function ensureLoop() {
  if (reducedMotion.matches || rafId != null) return
  lastTime = performance.now()
  rafId = requestAnimationFrame(runFrame)
}

function onPointerMove(e: PointerEvent) {
  if (reducedMotion.matches) return
  const list = railListEl.value
  if (!list) return
  const pointerY = e.clientY - list.getBoundingClientRect().top
  forEachItem((el, i) => {
    const center = el.offsetTop + el.offsetHeight / 2
    /* 感应圈内的线性距离 → 0..1 的邻近度 */
    const p = Math.max(0, 1 - Math.abs(pointerY - center) / props.proximityRadius)
    /* 升余弦衰减 0.5·(1 - cos πp)：两端导数为 0，段进出感应圈时不会突然
       变亮/变暗；中段比 ease-out 陡，因为这条曲线的职责是**空间分辨**——
       让最近的那一段明显最亮。换成中段就冲到 ~0.9 的曲线，
       光标附近三四个段会一起接近满值，读起来像「几段同时激活」。 */
    targets[i] = 0.5 * (1 - Math.cos(Math.PI * p))
  })
  ensureLoop()
}

function onPointerLeave() {
  if (reducedMotion.matches) return
  targets.fill(0)
  ensureLoop()
}

function jump(i: number) {
  const s = sections.value[i]
  if (!s || !s.el.isConnected) return
  // 点击粘滞：立即高亮目标段并冻结 spy；释放跟随滚动（onScroll 续期），
  // 停稳后才交还 spy——远距离平滑滚动全程指针都咬住点击目标
  window.clearTimeout(stickyTimer)
  stickyIdx = i
  setActive(i)
  stickyTimer = window.setTimeout(releaseSticky, STICKY_GRACE_MS)
  s.el.scrollIntoView({
    behavior: reducedMotion.matches ? 'auto' : 'smooth',
    block: 'start',
  })
  // 临时聚光：滚动途中就亮起，帮用户在落定前就锁定目标分节
  startFlash(s.el)
}

function releaseSticky() {
  stickyIdx = -1
  updateSpy()
}

/** 悬停弹窗：段按键右侧、垂直居中对齐（cf-status-tip 同款视觉），离开 120ms 后收起 */
function showTip(i: number, e: PointerEvent) {
  const s = sections.value[i]
  if (!s) return
  window.clearTimeout(tipHideTimer)
  const rect = (e.currentTarget as HTMLElement).getBoundingClientRect()
  tip.value = { label: labelOf(s), x: rect.right + 8, y: rect.top + rect.height / 2 }
}

function scheduleHideTip() {
  window.clearTimeout(tipHideTimer)
  tipHideTimer = window.setTimeout(() => (tip.value = null), 120)
}

/** 点击粘滞宽限：最后一次滚动事件后停稳这么久才交还 spy */
const STICKY_GRACE_MS = 220

function onScroll() {
  tip.value = null // 弹窗锚定视口坐标，滚动即收
  if (stickyIdx >= 0) {
    // 粘滞期跟随滚动续期：滚动不停指针不松，停稳一个宽限后归位
    window.clearTimeout(stickyTimer)
    stickyTimer = window.setTimeout(releaseSticky, STICKY_GRACE_MS)
  }
  if (scrollRaf) return
  scrollRaf = true
  requestAnimationFrame(() => {
    scrollRaf = false
    updateSpy()
  })
}

/** 晚挂载分节兜底：game-detail / toolbox 等接口返回后才渲染的区块 */
function scheduleScan() {
  window.clearTimeout(mutationTimer)
  mutationTimer = window.setTimeout(scan, 200)
}

onMounted(() => {
  // .view-container 是兄弟节点，须等整树挂完再取
  nextTick(() => {
    containerEl = document.querySelector<HTMLElement>(props.container)
    if (containerEl) {
      containerEl.addEventListener('scroll', onScroll, { passive: true })
      mutationObserver = new MutationObserver(scheduleScan)
      mutationObserver.observe(containerEl, { childList: true, subtree: true })
    }
    scan()
  })
})

// 重复选择同一分节也要重新定位，异步挂载的目标留到下一次扫描。
const stopNavigation = useRouter().afterEach((to, _from, failure) => {
  if (failure && !isNavigationFailure(failure, NavigationFailureType.duplicated)) return
  pendingSection = to.hash.slice(1)
  if (pendingSection) requestAnimationFrame(scan)
  else void nextTick(scan)
})

onBeforeUnmount(() => {
  stopNavigation()
  containerEl?.removeEventListener('scroll', onScroll)
  mutationObserver?.disconnect()
  window.clearTimeout(mutationTimer)
  window.clearTimeout(stickyTimer)
  window.clearTimeout(tipHideTimer)
  endFlash(false)
  if (rafId != null) cancelAnimationFrame(rafId)
  rafId = null
})

defineOptions({ name: 'HlSectionRail' })
</script>

<template>
  <!-- 单分节 / 无分节页面不渲染轨道（不占宽度） -->
  <nav
    v-if="sections.length > 1"
    class="hl-rail"
    :style="{ '--max-shift': `${maxShift}px` }"
    :aria-label="t('rail.navLabel')"
  >
    <ul
      ref="railListEl"
      class="hl-rail__list"
      @pointermove="onPointerMove"
      @pointerleave="onPointerLeave"
    >
      <li
        v-for="(s, i) in sections"
        :key="`${i}-${s.label}`"
        class="hl-rail__item"
        :class="{ 'is-active': i === activeIndex }"
      >
        <button
          type="button"
          class="hl-rail__btn"
          :aria-label="t('rail.jumpTo', { label: labelOf(s) })"
          :aria-current="i === activeIndex ? 'true' : undefined"
          @click="jump(i)"
          @pointerenter="showTip(i, $event)"
          @pointerleave="scheduleHideTip()"
        >
          <span class="hl-rail__seg" aria-hidden="true" />
        </button>
      </li>
    </ul>
  </nav>

  <!-- 悬停弹窗（cf-status-tip 同款视觉：毛玻璃浮层 + 蓝边 + 上浮入场） -->
  <Teleport to="body">
    <div
      v-if="tip"
      class="hl-rail-tip"
      :style="{ left: `${tip.x}px`, top: `${tip.y}px` }"
      role="tooltip"
    >
      {{ tip.label }}
    </div>
  </Teleport>

  <!-- 跳转临时聚光：导览同款「蒙层暗化 + 镂空 + 呼吸描边」，FLASH_MS 后淡出。
       整层 pointer-events: none（非模态），聚光期间底层照常可点可滚 -->
  <Teleport to="body">
    <div
      v-if="flash"
      class="hl-flash"
      :class="{ 'is-fading': flashFading }"
      aria-hidden="true"
    >
      <svg class="hl-flash__mask" :width="flashViewport.w" :height="flashViewport.h">
        <defs>
          <mask :id="flashMaskId">
            <rect fill="#fff" x="0" y="0" :width="flashViewport.w" :height="flashViewport.h" />
            <template v-if="flashVisible">
              <rect
                fill="#000"
                fill-opacity="0.55"
                :x="flashBox.left"
                :y="flashBox.top"
                :width="Math.max(flashBox.width, 0)"
                :height="Math.max(flashBox.height, 0)"
                rx="12"
              />
              <rect
                fill="#000"
                :x="flashBox.left + 4"
                :y="flashBox.top + 4"
                :width="Math.max(flashBox.width - 8, 0)"
                :height="Math.max(flashBox.height - 8, 0)"
                rx="9"
              />
            </template>
          </mask>
        </defs>
        <rect
          class="hl-flash__dim"
          x="0"
          y="0"
          :width="flashViewport.w"
          :height="flashViewport.h"
          :mask="`url(#${flashMaskId})`"
        />
      </svg>
      <div
        v-if="flashVisible"
        class="hl-flash__frame"
        :style="{
          top: `${flashBox.top}px`,
          left: `${flashBox.left}px`,
          width: `${flashBox.width}px`,
          height: `${flashBox.height}px`,
        }"
      />
    </div>
  </Teleport>
</template>

<style scoped>
/* ═══ 跳转临时聚光（导览同款视觉；非模态：全层 pointer-events 放行）═══ */
.hl-flash {
  position: fixed;
  inset: 0;
  /* 低于 ProductTour（2000）：导览开着时轮不到本效果出场 */
  z-index: 1990;
  pointer-events: none;
  transition: opacity calc(var(--duration-3) * var(--motion-scale)) var(--ease-inout);
}

.hl-flash.is-fading {
  opacity: 0;
}

.hl-flash__mask {
  position: absolute;
  inset: 0;
}

.hl-flash__dim {
  fill: rgb(0 0 0 / 0.62);
}

/* 描边框：呼吸发光。位置不加过渡——逐帧贴着滚动中的靶点走，
   与镂空保持逐帧同位（导览的弹簧过渡是「定位后展示」语义，这里跟手优先） */
.hl-flash__frame {
  position: absolute;
  border: 2px solid var(--accent);
  border-radius: 12px;
  animation: hl-flash-breath 2.4s ease-in-out infinite;
}

@keyframes hl-flash-breath {
  0%,
  100% {
    box-shadow:
      0 0 0 4px color-mix(in srgb, var(--accent) 20%, transparent),
      0 0 22px color-mix(in srgb, var(--accent) 45%, transparent);
  }
  50% {
    box-shadow:
      0 0 0 7px color-mix(in srgb, var(--accent) 30%, transparent),
      0 0 36px color-mix(in srgb, var(--accent) 60%, transparent);
  }
}

/* 循环动画在减弱动态下必须显式关断（0s + infinite 会让浏览器空转） */
@media (prefers-reduced-motion: reduce) {
  .hl-flash__frame {
    animation: none;
  }
}
</style>
