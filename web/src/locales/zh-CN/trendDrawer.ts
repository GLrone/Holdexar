/* trendDrawer 词条 —— 价格走势抽屉（components/business/PriceTrendDrawer.vue）。
   复用：version.standard / version.gold 在版本下拉、详情页价格区块与「全部版本」chips 三处同一件事；
   legend.lowest 同时是图例项与统计格标签（与 trendChart 的同名词条英文须一致）。
   不变量：带 {占位符} 的词条禁止组件侧拼中文片段（中英语序不同）。 */

const trendDrawer = {
  /* 时间范围 chips（值是天数，显示文本走这里） */
  'trendDrawer.range.90d': '90天',
  'trendDrawer.range.1y': '1年',
  'trendDrawer.range.3y': '3年',
  'trendDrawer.range.all': '全部',

  /* 版本标签 */
  'trendDrawer.version.standard': '标准版',
  'trendDrawer.version.unknown': '版本未识别（社区数据源）',
  'trendDrawer.version.gold': 'Gold 版',

  /* 史低事件标记 */
  'trendDrawer.event.first': '首发',
  'trendDrawer.event.lowest': '史低',
  'trendDrawer.event.drop': '降至',

  /* 走势卡头部与价格状态 */
  'trendDrawer.header.subtitle': 'AppID {appid} · {region}价格走势',
  'trendDrawer.price.discount': '▼ -{pct}% · 折扣中',
  'trendDrawer.price.noDiscount': '未打折',

  /* 图例与统计格 */
  'trendDrawer.legend.localPrice': 'Steam 价格',
  'trendDrawer.legend.lowest': '历史最低',
  'trendDrawer.pattern.latest': '{date} 记录价 {price}',
  'trendDrawer.pattern.cn': '国区近一年 {price} 或更低 · {n} 轮',
  'trendDrawer.pattern.lastRound': '上轮开始于 {date}',
  'trendDrawer.pattern.lowest': '近一年最低折扣价 {price}',
  'trendDrawer.pattern.previous': '最近折扣价 {price}',
  'trendDrawer.pattern.count': '近一年观测到 {n} 轮同价或更低的折扣',
  'trendDrawer.pattern.interval': '间隔中位数 {n} 天',
  'trendDrawer.pattern.short': '不足三轮，暂不计算间隔',
  'trendDrawer.pattern.dates': '各轮首次记录日期',
  'trendDrawer.pattern.limit': '截至 {date}，仅统计同一商品的 {currency} 报价。连续低价算一轮，缺失的记录可能影响统计。',
  'trendDrawer.pattern.buyLow': '现在买 · 已达到近一年最低折扣价 {low} 或更低',
  'trendDrawer.pattern.buyNear': '现在买 · 仅高出低点 {gap}，相近低价间隔中位数为 {days} 天',
  'trendDrawer.pattern.waitFrequent': '继续等 · 比低点贵 {gap}，同价或更低的折扣通常相隔 {days} 天',
  'trendDrawer.pattern.waitLow': '继续等 · 近一年低点为 {low}，比现在少付 {gap}',
  'trendDrawer.pattern.waitSale': '等下次折扣 · 近一年低点为 {low}，比现在少付 {gap}',
  'trendDrawer.pattern.limited': '先观望 · 只记录到一轮折扣，暂时看不出规律',
  'trendDrawer.pattern.refresh': '先更新价格 · 当前报价需要重新确认',
  'trendDrawer.pattern.historical': '仅供参考 · 暂无该版本的有效现价',
  'trendDrawer.pattern.empty': '暂无可比较的同版本折扣记录',
  'trendDrawer.stats.current': '当前价',
  'trendDrawer.stats.highest': '区间最高',
  'trendDrawer.stats.lowestHits': '史低次数',
  'trendDrawer.stats.slices': '切片数',

  /* 空态 */
  'trendDrawer.empty.noData': '该版本在此地区暂无历史数据',
  'trendDrawer.empty.hint': '可获取该地区的历史价格，或切换其他地区查看。',

  /* 全部版本区块。`versions.title` 同时是**页内分节锚点的显示名**——
     该区块的 `data-section` 直接写这个 key（锚点与语言无关，切语言时
     ProductTour 的选择器不会断），HlSectionRail 读到后用 t() 显示。
     ProductTour 将来要指向本节，target 写 `[data-section="trendDrawer.versions.title"]`。 */
  'trendDrawer.versions.title': '全部版本',
  'trendDrawer.versions.hint': '（当前地区价 · 点击切换走势）',

  'trendDrawer.backfill.import': '从本地扩展导入',
  'trendDrawer.backfill.error': '导入失败，请检查历史价格扩展',
  'trendDrawer.backfill.empty': '扩展没有提供新的历史价格',
  'trendDrawer.backfill.islandTask': '正在导入历史价格 · {appid}',
  'trendDrawer.backfill.done': '历史价格已更新',

  /* 抽屉底部详情入口（箭头 → 留在组件侧） */
  'trendDrawer.detail.viewFull': '查看完整详情',
} as const

export default trendDrawer
