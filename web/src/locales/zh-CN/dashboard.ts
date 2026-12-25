/* dashboard 词条 —— 仪表盘（views/dashboard/Index.vue）。
   分节 key（section.*）同时是页内分节锚点的显示名；「概览」「打折速报」两节无可见标题，key 只为锚点与悬停气泡存在。
   复用：badge.*（新史低 / 史低 / 打折 / 降价）在跑马灯、轮播、动态列表三处共用；「最低价区」兼作 🏆 图标 alt；「全部 →」箭头留在组件侧。
   不变量：welcome.* 空库首屏是参数化整句、组件侧不拼片段（中英语序与量词不同）。 */

const dashboard = {
  /* 分节锚点 + 区块标题 */
  'dashboard.section.overview': '概览',
  'dashboard.section.steamEvent': '活动倒计时',
  'dashboard.section.steamFree': 'Steam 免费游戏',
  'dashboard.section.priceDrops': '打折速报',
  'dashboard.section.epicFree': 'Epic 喜加一',
  'dashboard.section.hbChoice': 'HB 月包',
  'dashboard.section.spotlight': '新史低精选',
  'dashboard.section.priceMoves': '价格动态',
  'dashboard.section.rates': '主要汇率',

  /* 统计格（空库时整块不渲染） */
  'dashboard.stats.totalGames': '游戏商店总量',
  'dashboard.stats.discounts': '当前打折',
  'dashboard.stats.monitored': '正在关注',
  'dashboard.loadFailed': '部分概览数据暂时无法加载，仍可打开下方功能。',
  'dashboard.toast.syncFailed': '愿望单同步失败，请到「我的关注」检查账户后重试。',

  /* 空库首屏：只回答「第一步做什么」 */
  'dashboard.welcome.title': '欢迎来到 {app}',
  'dashboard.welcome.ask': '你想开始盯哪款游戏的价格？',
  'dashboard.welcome.paste': '粘贴游戏链接添加',
  'dashboard.welcome.sync': '从 Steam 愿望单同步',
  'dashboard.welcome.import': '导入游戏列表 / 文件',
  'dashboard.welcome.pasteHint':
    '一行一个 Steam 商店链接（如 store.steampowered.com/app/620 或数字编号），也可以一次粘入多行。',
  'dashboard.welcome.add': '添加',
  'dashboard.welcome.adding': '添加中…',
  'dashboard.welcome.added': '已开始为 {n} 款游戏获取价格',
  'dashboard.welcome.addOwned': '{n} 款已经在库里了',
  'dashboard.welcome.addNone': '没识别出可用的游戏，检查一下链接或 AppID',
  'dashboard.welcome.addFailed': '暂时没能添加，稍后再试一次。',
  'dashboard.welcome.autoTitle': '系统会自动',
  'dashboard.welcome.autoPrice': '获取各区价格',
  'dashboard.welcome.autoRefresh': '定期更新',
  'dashboard.welcome.autoEvent': '发现打折',
  'dashboard.welcome.autoAlert': '到价提醒',

  /* 价格状态角标（跑马灯 / 轮播 / 动态列表共用） */
  'dashboard.badge.newLow': '新史低',
  'dashboard.badge.tieLow': '史低',
  'dashboard.badge.discount': '打折',
  'dashboard.badge.permDrop': '降价',

  /* 🏆 冠军区图标的 alt */
  'dashboard.lowestRegion': '最低价区',

  /* 区块右上角入口（箭头 → 留在组件侧） */
  'dashboard.action.viewAll': '全部',

  /* 愿望单同步的结果提示 */
  'dashboard.toast.noAccounts': '还没有绑定 Steam 账号——绑定后可以自动同步愿望单',
  'dashboard.toast.synced': '已同步 {ok}/{total} 个账户，新增 {added} 款',
  'dashboard.syncing': '正在同步愿望单 · 已处理 {done}/{total} 个账户',
  'dashboard.toast.crawlTriggerFailed': '新增条目获取价格触发失败（可能已有任务在跑），稍后会自动重试',

  /* 空态 */
  'dashboard.empty.noMoves': '暂无价格动态',
  'dashboard.empty.noRates': '暂无汇率数据（可在汇率页自选追踪币种）',
} as const

export default dashboard
