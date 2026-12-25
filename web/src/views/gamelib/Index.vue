<script setup lang="ts">
/* 游戏库：账号游戏库 / 库分析 / 家庭库 / 游玩动态 四页签。
   - 账号游戏库 + 库分析 → ownedLib store（GET /owned-library，
     wishlist_items.owned 全量矩阵：绑定账号 + 追踪账户 + 家庭组成员）；
   - 家庭库 → familyLib store（GET /family/library），自 family 页迁入，
     页签激活时由 FamilyLib 自行拉取（familyLib store 的 ready 守卫复用缓存）；
   - 游玩动态（GlPlay）同数据源，自 family 页迁入（词条 famPlay.* 随迁）。 */
import { watch, type Component } from 'vue'
import { HlPaneSwitch, HlTabs } from '@/components/ui'
import { useCrawlStatusStore } from '@/stores/crawlStatus'
import { useOwnedLibStore } from '@/stores/ownedLib'
import { usePageTabs } from '@/composables/usePageTabs'
import GlOwned from './tabs/GlOwned.vue'
import GlWishlist from './tabs/GlWishlist.vue'
import GlInsights from './tabs/GlInsights.vue'
import FamilyLib from './tabs/FamilyLib.vue'
import GlPlay from './tabs/GlPlay.vue'

const ownedStore = useOwnedLibStore()
const crawl = useCrawlStatusStore()
watch(
  [() => crawl.dataEpoch, () => crawl.sseConnected],
  ([epoch, online], [previous]) => {
    if (epoch !== previous || online) void ownedStore.load(true)
  },
  { immediate: true },
)

const { activeTab, tabItems } = usePageTabs('/gamelib')

/* 页签 → 面板组件。**映射而不是 v-if 链**：面板切换要过渡，<Transition> 只接受
   单个子节点，v-if 链会编译成 fragment，过渡不触发（family 页同款教训）。 */
const PANES: Record<string, Component> = {
  owned: GlOwned,
  wishlist: GlWishlist,
  insights: GlInsights,
  family: FamilyLib,
  play: GlPlay,
}
</script>

<template>
  <section class="gamelib-page">
    <HlTabs v-model="activeTab" :tabs="tabItems" class="gl-tabs">
      <HlPaneSwitch :pane-key="activeTab">
        <component :is="PANES[activeTab]" />
      </HlPaneSwitch>
    </HlTabs>
  </section>
</template>

<style scoped>
.gamelib-page {
  max-width: 1200px;
  margin: 0 auto;
}
.gl-tabs {
  margin-top: 4px;
}
</style>
