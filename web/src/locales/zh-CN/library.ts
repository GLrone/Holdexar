/* library 词条 —— views/library/Index.vue（游戏库：Navbar + 筛选 + 卡片网格 + 无限滚动）。

   本页文案只有两类：统计条 / 状态与空态引导。空态分「库本身为空」（含监控池与
   爬虫的诊断引导）与「筛选无结果」两支，英文侧据此重写而非直译。

   复用：「重试」走 common.retry。 */

const library = {
  'library.notes.title': '私人备注',
  'library.notes.departure': '美国 PC Game Pass 将于 {date} 移除此游戏 · 查看公告',
  'library.notes.fromFile': '本地导入',
  'library.notes.catalog': '美国 PC Game Pass · 北京时间 {time} 到期 · 查看 Xbox 官方目录',
  'library.notes.recent': '美国 PC Game Pass 新入库 · {time} · 查看 Xbox 官方目录',
  'library.notes.upcoming': '美国 PC Game Pass 即将入库 · {time} · 查看 Xbox 官方目录',
  'library.notes.arrivalTime': '北京时间 {time}',
  'library.notes.noArrivalTime': '暂无入库时间',
  'library.notes.local': '本机',
  'library.notes.edit': '编辑「{name}」的私人备注',
  'library.notes.hint': '保存到「{owner}」，不会随分享或通知发出。清空后保存即可删除。',
  'library.notes.example': '例如，等朋友一起玩',
  'library.notes.failed': '暂时无法读取备注',
  'library.notes.saved': '私人备注已更新',
  'library.aliases.title': '私人别名与缩写',
  'library.aliases.hint': '可直接搜全拼、拼音首字母或英文首字母。也可以自己取简称，比如填入「黑猴」，以后搜「黑猴」「heihou」或「HH」都能找到。每款游戏最多 32 个别名，每个 64 字以内。别名只保存在本机，分享时仍显示原名。',
  'library.aliases.example': '例如 黑猴 或 WK99',
  'library.aliases.input': '别名 {n}',
  'library.aliases.add': '添加别名',
  'library.aliases.remove': '删除',
  'library.aliases.removeLabel': '删除第 {n} 个别名',
  'library.aliases.saved': '私人别名已保存',
  'library.find.title': '找功能和游戏',
  'library.find.input': '搜索功能、游戏名、拼音、首字母或别名',
  'library.find.empty': '没有找到匹配的功能或游戏，换个关键词试试',
  'library.find.failed': '暂时无法搜索本机游戏，请重试',
  'library.charts': 'Steam 榜单',
  'library.deals': '降价动态',
  'library.chart.specials': '特惠榜',
  'library.chart.topsellers': '热销榜',
  'library.chart.popularnew': '热门新品',
  'library.chart.comingsoon': '即将推出',
  'library.chart.note': '按 Steam 排名展示已收录的游戏。筛选后保留原名次。',
  'library.chart.regions': '不限地区',
  'library.chart.available': '该区有价',
  'library.chart.discount': '仅看折扣',
  'library.deals.new': '仅新史低',
  'library.deals.updated': '最近变动',
  'library.deals.discount': '折扣力度',
  'library.deals.note': '查看国区正在打折、达到史低或近期永久降价的游戏。',
  'library.discover.failed': '暂时无法更新列表，请重试。',
  'library.discover.empty': '暂无符合条件的游戏',
  'library.discover.more': '加载更多',
  'library.discover.refresh': '刷新列表',
  'library.discover.loading': '正在加载{page}',
  'library.removed.progress': '正在移除游戏 · 已处理 {done}/{total} 款',
  'library.restored.progress': '正在恢复游戏 · 已处理 {done}/{total} 款',
  'library.removed.partial': '已移除 {n}/{total} 款，请查看最新列表',
  'library.restored.partial': '已恢复 {n}/{total} 款，请查看最新列表',
  /* Navbar 统计条（总数 + 已加载），数字由 useLocaleFormat 预格式化后传入 */
  'library.stats': '共 {total} 款 · 已加载 {loaded}',

  /* 加载失败（错误消息来自后端，作为参数传入） */
  'library.error.title': '暂时无法加载游戏',
  'library.error.network': '无法连接到服务器',

  /* 空态 A：库本身为空（诊断监控池与更新状态，给引导） */
  /* 空态 A：库里没有游戏——只给用户动作与结果，不提监控池/任务/代理，
     添加动作与仪表盘欢迎卡同链（粘贴直添，导入列表走关注页批量入口） */
  /* 空态 B：刚添加还没拿到价格（新导入行要等首轮取价补全才可见）——
     不是「没有游戏」，必须让用户看到系统接住了 */
  'library.empty.library.pending': '正在获取价格',
  'library.empty.library.pendingHint': '添加成功，游戏会自动出现在这里。',
  'library.empty.library.title': '还没有游戏',
  'library.empty.library.hint': '添加游戏后，系统会自动获取各地区价格。',
  'library.empty.library.paste': '粘贴游戏链接',
  'library.empty.library.import': '导入游戏列表',

  /* 空态 C：有搜索/筛选条件但没匹配（与「库里没有游戏」分开说，给清除与添加入口） */
  'library.empty.filter.title': '没有找到符合条件的游戏',
  'library.empty.filter.hint': '试试调整搜索词，或清除筛选条件。',
  'library.empty.filter.clear': '清除搜索与筛选',
  'library.empty.filter.add': '没找到？粘贴链接添加',
  'library.empty.filter.addHint': '搜索词已填入，但它不是链接——请替换成该游戏的 Steam 商店页链接后再添加。',

  /* 无限滚动哨兵 */
  'library.loadingMore': '加载更多...',
  'library.end': '已经到底了',

  /* ── 目录移除（假删除）：浏览中逐卡移除 + 批量整理 + 已移除视图恢复 ──
     用户词汇只用「移除 / 恢复」；账本、排除等实现细节不进文案 */
  'library.manage': '批量整理',
  'library.manage.done': '完成整理',
  'library.manage.selected': '已选 {n} 款',
  'library.manage.selectAll': '全选已加载',
  'library.manage.unselectAll': '取消全选',
  'library.manage.clearSelection': '清除选择',
  'library.manage.removeSelected': '移除所选',
  'library.manage.removeConfirm': '移除所选 {n} 款游戏？之后可在「已移除」里恢复。',
  'library.manage.hint': '点卡片勾选，一次移除不再想要的款。',
  'library.removed.view': '已移除',
  'library.removed.empty': '没有移除过游戏',
  'library.removed.emptyHint': '浏览时点卡片上的移除按钮，移除的游戏会收进这里，随时可恢复。',
  'library.removed.toast': '已移除 {n} 款',
  'library.removed.restoreResult': '已恢复 {n} 款',
  'library.removed.fail': '移除失败，请重试',
  'library.removed.restoreFail': '恢复失败，请重试',

  /* ── 仅展示报告导入（HTML / Excel）── */
  'library.import.open': '导入数据',
  'library.import.title': '导入 HTML / Excel 报告数据',
  'library.import.noticeTitle': '仅用于游戏商店浏览展示',
  'library.import.noticeBody': '导入的数据不会加入监控、不会自动刷新价格、不会触发价格提醒，也不会覆盖已有的实时游戏数据。',
  'library.import.chooseFile': '选择文件',
  'library.import.fileHint': '支持 .html / .htm / .xlsx',
  'library.import.submit': '开始导入',
  'library.import.uploading': '正在导入…',
  'library.import.done': '导入完成，已处理 {n} 款游戏',
  'library.import.cleared': '已清空 {n} 款导入数据',
  'library.import.resultTitle': '已导入 {name}（{format}）',
  'library.import.statParsed': '解析条目',
  'library.import.statInserted': '新增导入',
  'library.import.statUpdated': '更新导入',
  'library.import.statSkipped': '跳过已有',
  'library.import.statPrices': '价格记录',
  'library.import.statRegions': '匹配地区',
  'library.import.currentCount': '当前共有 {n} 款仅展示导入数据',
  'library.import.clear': '清空导入数据',
  'library.import.clearConfirm': '确定清空全部 {n} 款仅展示导入数据？不影响实时监控的游戏。',
  'library.import.sourceMeta': '{n} 款 · {time}',
  'library.import.banner': '商店包含 {n} 款导入数据，仅用于浏览展示、未加入监控',
  'library.import.manage': '管理导入数据',
} as const

export default library
