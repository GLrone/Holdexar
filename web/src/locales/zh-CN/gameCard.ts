/* gameCard 词条 —— 游戏卡（components/business/HlGameCard.vue）。
   不变量：带 {占位符} 的条目禁止在组件侧拼中文片段（中英语序不同，拼不出版行）；
   STATUS_META 等模块级常量只存 key 不存译文；评测量级走 reviewCount 一条（数字格式组件侧现取）。
   复用：regionPrice.title（卡片按钮 + GPW 弹窗小标题）、price.save（差价徽章 + 捆绑包条目）；
   归属三态的徽章显示字与弹窗标题分列两条（同一 owned 两处语义不同）。 */

const gameCard = {
  'gameCard.referenceName': '参考译名',
  /* ── 折扣 / 史低标签（hlFlag：1 新史低 2 史低 其余非史低）── */
  'gameCard.hl.newLow': '新史低',
  'gameCard.hl.sameLow': '史低',
  'gameCard.hl.notLow': '非史低',

  /* ── 折扣徽章悬停气泡（截止日期随促销元数据下发，无数据不弹）── */
  'gameCard.discount.endsAt': '折扣 {date} 结束',

  /* ── EPIC / HB 徽章（品牌词 EPIC 无日期时不建条，留在组件侧）── */
  'gameCard.epic.given': 'EPIC {date} 送过',
  'gameCard.hb.bundle': 'HB慈善包',

  /* ── 下架角标与 tooltip（tooltip 的日期是移除判定日）── */
  'gameCard.removed.tag': '已下架',
  'gameCard.removed.tip': '已从 Steam 商店移除（{date} 判定）',
  'gameCard.imported.tag': '导入·未监控',
  'gameCard.imported.tip': '来自 {source} 的仅展示导入数据，不自动刷新且不触发提醒',

  /* ── 归属状态徽章 / 悬停弹窗标题 ── */
  'gameCard.status.owned': '已拥有',
  'gameCard.status.ownedTitle': '归属账号',
  'gameCard.status.family': '家庭共享',
  'gameCard.status.familyTitle': '家庭共享来源',
  'gameCard.status.wishlist': '愿望单',
  'gameCard.status.wishlistTitle': '愿望单所属',
  'gameCard.status.wishlistMore': '愿望单 +{n}',

  /* ── 归属弹窗里的账号名兜底（后端未给显示名）── */
  'gameCard.owner.unknown': '未知',

  /* ── 关注星标（状态存后端追踪池；失败时优先弹后端 detail，此条兜底）── */
  'gameCard.follow.tip': '关注 / 取消关注',
  'gameCard.follow.fail': '关注操作失败',

  /* ── 商店页动作按钮（storeAction prop 决定显隐；点击上报事件，API 由页面处理）── */
  'gameCard.action.remove': '移出商店',
  'gameCard.action.restore': '恢复到商店',

  /* ── 评测：好评率（null 落 rating.none）与评测数（量级由组件侧定）── */
  'gameCard.rating.positive': '好评{rate}',
  'gameCard.rating.none': '好评暂无',
  'gameCard.reviewCount': '{n} 评测',

  /* ── 属性 tags（悬停 tooltip）── */
  'gameCard.tag.familySharing': '支持家庭共享',
  'gameCard.tag.tradingCards': '包含 Steam 集换式卡牌',
  'gameCard.tag.ppCut': '降价',
  'gameCard.tag.ppCutTip': '国区原价曾永久下调',

  /* ── Steam 商店外链（品牌词 STEAM 与「商店」是同一句标签，整句成条）── */
  'gameCard.steamLink': 'STEAM商店',

  /* ── 价格区 ── */
  'gameCard.price.cn': '国区',
  'gameCard.price.free': '免费',
  'gameCard.price.cnLowest': '中国 最低',
  'gameCard.price.diff': '差价',
  'gameCard.price.save': '省¥{amount}',
  'gameCard.price.saveWithRatio': '省¥{amount} · {fold}折',
  'gameCard.price.diffRatioTip': '比国区便宜 {pct}%，相当于国区 {fold} 折',
  'gameCard.price.noDiff': '无差价',

  /* ── 价格数据状态（观察时间 / 新鲜度 / 本轮覆盖）──
     锁区、抓取失败、本轮没结果三者措辞必须分开：锁区不是失败，
     没结果也不等于价格不可用。 */
  /* 送礼分析行（游戏库送礼筛选激活时逐卡展示） */
  'gameCard.gift.sources': '可送来源',
  'gameCard.gift.targets': '可送目标',

  'gameCard.priceData.label': '价格数据',
  'gameCard.priceData.justNow': '刚刚更新',
  'gameCard.priceData.minutesAgo': '{n} 分钟前',
  'gameCard.priceData.hoursAgo': '{n} 小时前',
  'gameCard.priceData.daysAgo': '{n} 天前',
  'gameCard.priceData.none': '尚无价格数据',
  'gameCard.priceData.coveragePartial': '覆盖 {ok}/{expected}，未完整',
  'gameCard.priceData.tipRegion.failed': '{region}：本次抓取失败，稍后自动重试',
  'gameCard.priceData.tipRegion.failedStale':
    '{region}：本次抓取失败，展示的是 {time} 的数据',
  'gameCard.priceData.tipRegion.notAttempted': '{region}：还没抓过',
  'gameCard.priceData.tipRegion.outdated': '{region}：上次成功更新于 {time}，需要更新',

  /* ── 卡片操作行（regionPrice.title 与 GPW 弹窗小标题同条）── */
  'gameCard.regionPrice.title': '全区价格',
  'gameCard.trend.tip': '价格历史走势',
  'gameCard.trend.label': '走势',

  /* ── GPW 弹窗 tab（图标按钮的 title）── */
  'gameCard.tabs.list': '列表',
  'gameCard.tabs.chart': '柱状图',

  /* ── 地区格状态（列表 tab 与柱状图 tab 共用）── */
  'gameCard.region.unavailableTip': '该地区价格本次未能获取，系统稍后会自动重试',
  'gameCard.region.staleTip': '本次抓取失败，展示的是上次成功抓到的价格',
  'gameCard.region.clickGiftTip': '点击查看赠礼分析',
  'gameCard.region.pending': '待更新',
  'gameCard.region.locked': '锁区',
  'gameCard.region.fold': '{fold}折',

  /* ── 同系列区块（服务端名称聚类，未识别到不渲染）── */
  'gameCard.series.count': '{n} 款',
  'gameCard.series.self': '本作',
  'gameCard.series.openTip': '查看详情',

  /* ── 关联捆绑包区块 ── */
  'gameCard.bundles.title': '关联捆绑包 ({n})',
  'gameCard.bundles.completable': '可补齐',
  'gameCard.bundles.cnPrice': '国区 ¥{amount}',

  /* ── 第三方平台（CDK 查价）── */
  'gameCard.cdk.title': '第三方平台',
  'gameCard.cdk.loading': '查询中…',
  'gameCard.cdk.notListed': '未收录',

  /* ── 进包史（Barter.vg 计数）── */
  'gameCard.bundled.tag': '进过{n}包',
  'gameCard.bundled.tip': '此游戏曾出现在 {n} 个第三方捆绑包中（数据来源：Barter.vg）',

  /* ── 赠礼分析弹窗 ── */
  'gameCard.gift.title': '赠礼地区分析',
  'gameCard.gift.member': '成员{id}',
  'gameCard.gift.friends': '好友互动 ({name} · {region} 基准价 ¥{price})',
  'gameCard.gift.friendsNoPrice': '好友互动 ({name} · {region} 基准价 —（该区无价格）)',
  'gameCard.gift.noPrimaryPrice': '主账号区（{region}）暂无该游戏价格数据，好友实付无法计算',
  'gameCard.gift.sendLabel': '送出：',
  'gameCard.gift.receiveLabel': '收自：',
  'gameCard.gift.sendReceiverPriced':
    '{from} 送 {to}：{region}区价超基准 ×1.15，实付 ¥{amount}（{region}区价）',
  'gameCard.gift.sendBase': '{from} 送 {to}：实付 ¥{amount}（基准区价）',
  'gameCard.gift.receiveReceiverPriced':
    '{from} 送 {to}：基准区价超 {region} 区价 ×1.15，TA 实付 ¥{amount}（基准区价）',
  'gameCard.gift.receiveBase': '{from} 送 {to}：TA 实付 ¥{amount}（{region}区价）',
  'gameCard.gift.globalSend': '全域送礼能力 (作为发起方)',
  'gameCard.gift.canSendLabel': '可送：',
  'gameCard.gift.cannotSendLabel': '不可：',
  'gameCard.gift.sendGlobalPriced':
    '{region}区价超出本区 ×1.15，实付 ¥{amount}（按收礼方区价）',
  'gameCard.gift.sendGlobalBase': '{region}：实付 ¥{amount}（按本区区价）',
  'gameCard.gift.globalReceive': '全域收礼能力 (作为接收方)',
  'gameCard.gift.canReceiveLabel': '可收：',
  'gameCard.gift.receiveGlobalPriced': '{region} 送礼方须付 ¥{amount}（本区区价超出 ×1.15）',
  'gameCard.gift.receiveGlobalBase': '{region} 送礼方实付 ¥{amount}（{region}区价）',
  'gameCard.gift.rule':
    '规则：收礼方 ≤ 送礼方区价 ×1.15 按送礼方区价付款；超出按收礼方区价付款（↗）；锁区不可送',
} as const

export default gameCard
