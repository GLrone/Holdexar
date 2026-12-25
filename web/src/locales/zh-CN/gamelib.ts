/* gamelib 词条 —— 游戏库页（views/gamelib/Index.vue 及其页签：账号游戏库 / 库分析 / 家庭库 / 游玩动态）。
   不变量：「入库」→ acquired / added；多人共有 → co-owned，与家庭库侧 shared（家庭组共享）刻意分词、两个口径；
   库价值口径 = CN 现价合计，与 famLib.kpi.value 同源。 */

const gamelib = {
  /* ── 页签与分节锚点（data-section 值 = 词条 key，HlSectionRail 渲染期 t()）── */
  'gamelib.tab.owned': '账号游戏库',
  'gamelib.tab.insights': '库分析',
  'gamelib.tab.family': '家庭库',
  'gamelib.tab.play': '游玩动态',
  'gamelib.section.owned': '账号游戏库',
  'gamelib.section.insights': '库分析',
  'gamelib.section.family': '家庭库',
  'gamelib.section.play': '游玩动态',

  /* ── 空态与加载 ── */
  'gamelib.empty.loading': '账户已购数据拉取中…',
  'gamelib.empty.error': '拉取失败：{err}',
  'gamelib.empty.noAccounts': '还没有可展示的账户',
  'gamelib.empty.noAccountsHint': '在「Steam 账户」页登录后，或在家庭组添加成员后，这里会汇总每个账号的拥有游戏',
  'gamelib.empty.noGames': '该账号暂无已购游戏数据',
  'gamelib.empty.noGamesHint': '可能是尚未同步，或该账号的已购同步未开启',
  'gamelib.empty.noMatch': '没有符合筛选的游戏',

  /* ── 账号游戏库页签 ── */
  'gamelib.owned.all': '全部账号',
  'gamelib.owned.syncOff': '已购同步未开启',
  'gamelib.owned.kpi.count': '拥有游戏',
  'gamelib.owned.kpi.value': '库价值（CN 现价）',
  'gamelib.owned.kpi.free': '免费游戏',
  'gamelib.owned.kpi.new30': '30天入库',
  'gamelib.owned.kpi.shared': '多人共有',
  'gamelib.owned.searchPlaceholder': '搜索游戏名…',
  'gamelib.owned.sortLabel': '排序：',
  'gamelib.owned.sort.recent': '最近入库',
  'gamelib.owned.sort.name': '名称 A-Z',
  'gamelib.owned.sort.price': '价格',
  'gamelib.owned.sort.owners': '拥有人数',
  'gamelib.owned.filter.shared': '多人共有',
  'gamelib.owned.fillPrice': '补齐国区价格（{n}）',
  'gamelib.owned.fillHint': '更新当前筛选结果中缺少国区价格的游戏，包含所有分页',
  'gamelib.owned.noMissingPrice': '当前筛选结果中没有需要补价的游戏',
  'gamelib.owned.priceStarted': '正在更新 {n} 款游戏的国区价格，完成后列表会自动刷新',

  /* ── 分页 ── */
  'gamelib.pager.range': '第 {from}–{to} 款 · 共 {n} 款',
  'gamelib.pager.refresh': '刷新已购数据',

  /* ── 游戏卡片（components/business/LibGameCard.vue）── */
  'gamelib.card.free': '免费',
  'gamelib.card.noPrice': '暂无价格',

  /* ── 库分析页签 ── */
  'gamelib.insight.accountCmp': '账号对比',
  'gamelib.insight.accountCmp.sub': '各账号拥有款数与库价值（CN 现价合计）',
  'gamelib.insight.tagDist': '标签分布',
  'gamelib.insight.tagDist.sub': '按每款游戏的首个热门标签统计',
  'gamelib.insight.tagUnknown': '未分类',
  'gamelib.insight.overlap': '账号间重合',
  'gamelib.insight.overlap.sub': '同一款游戏被几个账号同时拥有',
  'gamelib.insight.overlap.exclusive': '单人独享',
  'gamelib.insight.overlap.shared': '多人共有',
  'gamelib.insight.overlap.top': '共有最多的游戏',
  'gamelib.insight.recent': '最近入库',
  'gamelib.insight.recent.sub': '本系统首次见到该游戏的时间（同步入库时刻）',
  'gamelib.insight.topValue': '价值榜',
  'gamelib.insight.topValue.sub': 'CN 现价最高的五款',
  'gamelib.insight.owners': '{n} 人拥有',
  'gamelib.insight.uncrawled': '{n} 款游戏缺少国区价格，可在账号游戏库补齐',
} as const

export default gamelib
