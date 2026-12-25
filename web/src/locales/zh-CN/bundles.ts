/* bundles 词条 —— 捆绑包浏览视图（views/bundles/Index.vue）。
   不变量：带 {占位符} 的词条禁止组件侧拼中文片段（中英语序不同，拼不出版行）；calc.excludeHint 整句进词条、
   行内强调 <em> 写在值里由组件侧 v-html 渲染（应用自有静态文案，无注入面）；
   mps.* 同时用于卡片标签与抽屉「补齐状态」栏（改一条两处同步）；status.owned / status.family 为状态栏独有。
   gameTag.* 值带前导空格（拼在游戏名之后：`名字 [已拥有]`），不是笔误。 */

const bundles = {
  /* 抽屉「补齐状态」栏（statusBar computed；completable/unknown 复用 mps.*） */
  'bundles.status.owned': '✅ 已拥有全部内容',
  'bundles.status.family': '✅ 家庭组已拥有全套',

  /* 整包购买语义标签（卡片标签行 + 状态栏共用） */
  'bundles.mps.completable': '✅ 支持补齐',
  'bundles.mps.setOnly': '❌ 不支持补齐',
  'bundles.mps.unknown': '❓ 未知',
  'bundles.mps.completableTip': '可只买缺少的部分并享受整包基础折扣',
  'bundles.mps.setOnlyTip': '必须整包购买',

  /* 游戏名后缀徽标（gameTitle()，含前导空格） */
  'bundles.gameTag.owned': ' [已拥有]',
  'bundles.gameTag.family': ' [家庭组: {owners}]',
  'bundles.gameTag.wishlist': ' [愿望单: {owners}]',

  /* 列表头 */
  'bundles.head.total': '共 {n} 个捆绑包',
  'bundles.head.completable': '· 可补齐 {n} 个',
  'bundles.empty.noData': '暂无捆绑包数据',
  'bundles.empty.noDataHint': '可以刷新已关注和新发现的捆绑包，或在任务页导入捆绑包链接。',
  'bundles.empty.noMatch': '没有匹配的捆绑包',
  'bundles.empty.filterHint': '试试调整搜索词，或清除筛选条件。',
  'bundles.empty.filterClear': '清除搜索与筛选',
  'bundles.error.title': '列表加载失败',
  'bundles.nav.search': '搜索捆绑包… (Enter)',
  'bundles.refresh.action': '刷新捆绑包',
  'bundles.refresh.busy': '正在刷新捆绑包',
  'bundles.refresh.done': '已更新 {updated}/{total} 个捆绑包',
  'bundles.refresh.partial': '已更新 {updated}/{total} 个捆绑包，部分价格未能获取',
  'bundles.refresh.apps': '发现 {count} 款需要补充资料的游戏',
  'bundles.refresh.empty': '没有需要更新的捆绑包',
  'bundles.refresh.failed': '捆绑包刷新未完成，请稍后重试',
  'bundles.refresh.reloadFailed': '已更新 {updated}/{total} 个捆绑包，列表未能重新加载',
  'bundles.list.loadingMore': '加载更多...',
  'bundles.list.end': '已经到底了',

  /* 地区维度（选区后差价重新锚定到该区） */
  'bundles.regionMode.all': '全部',
  'bundles.regionMode.cheaper': '该区更低',
  'bundles.regionMode.locked': '该区无货',

  /* 高级筛选（只放捆绑包有数据源的维度） */
  'bundles.filter.section.basic': '购买形态',
  'bundles.filter.followedOnly': '只看关注',
  'bundles.filter.completableOnly': '仅可补齐（不必整包）',
  'bundles.filter.cnLowestOnly': '国区最低',
  'bundles.filter.section.ownership': '撞库结果',
  'bundles.filter.hideOwned': '隐藏已拥有',
  'bundles.filter.hideFamily': '隐藏家庭可享',
  'bundles.filter.section.price': '价格（国区）',
  'bundles.filter.price': '国区价',
  'bundles.filter.onlyDiscounted': '仅显示有折扣',
  'bundles.filter.giftOnly': '仅显示可跨区送礼',
  'bundles.filter.diffType': '差价单位',
  'bundles.filter.min': '最小',
  'bundles.filter.max': '最大',
  'bundles.filter.cny': '元',
  'bundles.filter.diffMinRegionHint': '已选地区：按该区相对国区差价计',

  /* 归属徽章（封面上的 status-badge；`我` 进 data-owners 属性） */
  'bundles.badge.me': '我',
  'bundles.badge.owned': '已拥有',
  'bundles.badge.family': '家庭组',
  'bundles.badge.wishlist': '愿望单',

  /* 卡片价格区 */
  'bundles.tag.baseDiscount': '基础折扣 {pct}%',
  'bundles.link.store': 'STEAM商店',
  'bundles.price.none': '暂无',
  'bundles.price.lowest': '最低',
  'bundles.price.diff': '差价',
  'bundles.price.save': '省{amt}',
  'bundles.price.noDiff': '无差价',
  'bundles.action.allRegionPrices': '全区价格',

  /* 详情抽屉 */
  'bundles.action.steamStore': 'Steam 商店',
  'bundles.action.calc': '✨ 计算购买捆绑包价格',
  'bundles.action.supplement': '补充到关注',
  'bundles.action.supplementHint': '把包内游戏加入「我的关注」，归入「捆绑包补充」分组',
  'bundles.supplement.done': '已补充到关注：新增 {added} 款 · 恢复 {restored} 款 · 已在关注 {exists} 款',
  'bundles.supplement.fail': '补充到关注失败',
  'bundles.supplement.progress': '正在补充关注 · 已处理 {done}/{total} 款',
  'bundles.supplement.partial': '已确认关注 {n}/{total} 款游戏，其余请重试',
  'bundles.drawer.statusLabel': '补齐状态:',
  'bundles.drawer.lockHint': 'ℹ️ 浅黄色背景表示该地区部分游戏锁区',
  'bundles.drawer.detailError': '详情加载失败：{err}',
  'bundles.drawer.giftTooltip': '点击查看「{region}」赠礼地区分析',
  'bundles.drawer.lockedTip': '{n} 款游戏在该区锁区',
  'bundles.drawer.lockedBadge': '{n}锁',
  'bundles.drawer.locked': '锁区',

  /* 促销截止（折扣角标 tooltip + 抽屉区域行共用） */
  'bundles.promo.endsAt': '折扣 {date} 结束',

  /* 赠礼地区分析 */
  'bundles.gift.head': '🎁 以「{region}」为赠礼目标',
  'bundles.gift.collapse': '收起',
  'bundles.gift.canGive': '✅ 可赠出（未锁区均可送）',
  'bundles.gift.cannotGive': '⛔ 不可赠出',
  'bundles.gift.canReceive': '📥 可接收来自',

  /* 包内游戏 */
  'bundles.games.title': '🎮 捆绑包包含游戏',
  'bundles.games.empty': '无游戏数据',
  'bundles.games.viewAll': '查看全部 {n} 款游戏',

  /* 地区 AppID 差异（AGR） */
  'bundles.agr.title': '地区 AppID 差异：',
  'bundles.agr.count': '{n} 款游戏',

  /* 「游戏全览 / AGR 差异」弹窗标题（模板参数在 computed 里现取） */
  'bundles.dialog.allGamesTitle': '🎮 捆绑包包含 {n} 款游戏',
  'bundles.dialog.agrTitle': '🎮 差异地区（{regions}）包含 {n} 款游戏',

  /* 补齐计算器 */
  'bundles.calc.title': '🧮 捆绑包价格计算器',
  'bundles.calc.region': '选择地区:',
  'bundles.calc.foreignTotal': '预估外币总价:',
  'bundles.calc.cnyTotal': '换算CNY价格:',
  'bundles.calc.run': '计算',
  'bundles.calc.excludeHint': '💡 请在下方列表中选出<em class="calc-hint-em">不购买</em>的游戏',
  'bundles.calc.autoPreselect': '(已自动预选您的库中拥有及无法获取数据的无效商品)',
  'bundles.calc.noValidItems': '无有效商品',
  'bundles.calc.noPrice': '暂无价格',
  'bundles.calc.noGames': '该地区暂无游戏明细',

  /* 锁区蒙层 */
  'bundles.mask.regionLocked': '🔒锁区',

  /* ── 卡片动作：星标关注 / 移除（假删除，可撤销可恢复）──
     用户词汇只用「关注 / 移除 / 恢复」；监控来源、排除标等实现细节不进文案 */
  'bundles.follow.tip': '关注 / 取消关注',
  'bundles.follow.fail': '关注操作失败',
  'bundles.action.remove': '移除这个包',
  'bundles.action.restore': '恢复这个包',
  'bundles.removed.view': '已移除',
  'bundles.removed.empty': '没有移除过包',
  'bundles.removed.emptyHint': '浏览时点卡片上的移除按钮，移除的包会收进这里，随时可恢复。',
  'bundles.removed.toast': '已移除 {n} 个包',
  'bundles.restored.toast': '已恢复 {n} 个包',
  'bundles.removed.fail': '移除失败，请重试',
  'bundles.restored.fail': '恢复失败，请重试',
  'bundles.restored.protected': '此包已被手动排除，未恢复',
} as const

export default bundles
