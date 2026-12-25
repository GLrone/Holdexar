/* 中文词典汇总。zh-CN 是回退源，也是 MessageKey 的唯一推导来源——新增词条先落这里，en 补译。
   词典按模块拆文件，模块文件与视图/组件同构；新增模块两步：建 <module>.ts（as const 默认导出）+ 在此展开一行。
   不变量：as const 不能省——MessageKey 靠它推导字面量联合类型，缺了 t() 退化成接受任意 string。 */

import common from './common'
import shell from './shell'
// ── 共享业务组件（components/business/*，五个组件各一模块）──
import filterPanel from './filterPanel'
import gameCard from './gameCard'
import navbar from './navbar'
import trendChart from './trendChart'
import trendDrawer from './trendDrawer'
// ── 高频独立视图（views/<name>/Index.vue，一视图一模块）──
import about from './about'
import sponsor from './sponsor'
import bundles from './bundles'
import dashboard from './dashboard'
import library from './library'
import logs from './logs'
import rates from './rates'
import toolbox from './toolbox'
import share from './share'
// ── 独立视图与组件（views/<name>/Index.vue、components/ProductTour.vue）──
import proxies from './proxies'
import settings from './settings'
import crawl from './crawl'
import gameDetail from './gameDetail'
import alerts from './alerts'
import bills from './bills'
import productTour from './productTour'
import pool from './pool'
// ── 家庭组及其页签（views/family/Index.vue、views/family/tabs/*.vue）──
import family from './family'
import famWish from './famWish'
import famLib from './famLib'
import famBuy from './famBuy'
import famPlay from './famPlay'
import famContrib from './famContrib'
import famGrowth from './famGrowth'
import famHeat from './famHeat'
// famLicense（入库许可证模块）已并入 bills 页许可证页签，词条归 bills.cdk.*
// ── 数据层词汇（api/currencies.ts 的币种名、stores/regions.ts 的表外区名）──
//    它们不属于任何视图，故不与视图同构，而是与**数据来源模块**同构。
import currencies from './currencies'
import regions from './regions'
// ── 共享业务组件（components/business/EpicFreeCards.vue）──
import epicFree from './epicFree'
// ── 共享业务组件（components/business/SteamFreeCards.vue）──
import steamFree from './steamFree'
// ── 共享业务组件（components/business/HbChoiceCards.vue）──
import hbChoice from './hbChoice'
import market from './market'
// ── 游戏库页（views/gamelib/Index.vue 及其页签）──
import gamelib from './gamelib'
import wishes from './wishes'
// ── 全局更新弹窗（components/business/UpdateDialog.vue）──
import updateDialog from './updateDialog'
// ── 成就殿堂（views/achievements/Index.vue 与 DetailDrawer.vue）──
import achievements from './achievements'
// ── 游戏生涯（views/achievements/ 的 career/ 子模块与穿插分节）──
import achievementsCareer from './achievementsCareer'
// ── 奖杯大厅（views/achievements/sections/ 的等级卡与猎手挑战）──
import achievementsHall from './achievementsHall'
// ── 奖杯社交面（账号对比/解锁动态/成就批注，sections/ 三件与批注区）──
import achievementsSocial from './achievementsSocial'
// ── 价格事件面（游戏详情「最近价格变化」+ 仪表盘「本轮更新」）──
import priceEvent from './priceEvent'
// ── 自动抓取页（views/fetch/Index.vue，内容源开关）──
import fetchPage from './fetch'
// ── 顶部状态胶囊消息面（components/ui/HlIsland.vue，与组件同构）──
import island from './island'
// ── Steam 活动日历（views/events/Index.vue 与 SteamEventCountdown 卡片）──
import steamEvents from './steamEvents'
// ── 统一结构化展示系统（components/structured/*）──
import structured from './structured'
import access from './access'
import plugins from './plugins'
import mobile from './mobile'

/** 全量中文词典 */
export const messages = {
  ...common,
  ...shell,
  ...gameCard,
  ...filterPanel,
  ...trendDrawer,
  ...navbar,
  ...trendChart,
  ...toolbox,
  ...bundles,
  ...about,
  ...sponsor,
  ...dashboard,
  ...rates,
  ...library,
  ...logs,
  ...proxies,
  ...settings,
  ...crawl,
  ...gameDetail,
  ...alerts,
  ...bills,
  ...productTour,
  ...pool,
  ...family,
  ...famWish,
  ...famLib,
  ...famBuy,
  ...famPlay,
  ...famContrib,
  ...famGrowth,
  ...famHeat,
  ...currencies,
  ...regions,
  ...epicFree,
  ...steamFree,
  ...hbChoice,
  ...market,
  ...gamelib,
  ...wishes,
  ...updateDialog,
  ...achievements,
  ...achievementsCareer,
  ...achievementsHall,
  ...achievementsSocial,
  ...priceEvent,
  ...fetchPage,
  ...island,
  ...steamEvents,
  ...structured,
  ...access,
  ...plugins,
  ...mobile,
  ...share,
} as const

export type MessageKey = keyof typeof messages

export default messages
