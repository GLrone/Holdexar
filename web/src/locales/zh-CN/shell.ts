/* ════════════════════════════════════════════════════════════════════
   外壳（app shell）：侧边导航 / 顶栏胶囊 / 头像 / 应用更新。
   这些文案挂在常驻的 App.vue 上，不随路由进出，故单独成模块。
   ════════════════════════════════════════════════════════════════════ */

const shell = {
  /* 路由页标题：router meta.titleKey → document.title（App.vue pageTitle）。
     与上面的 nav.* 同值但**刻意分成同一批 key 复用**——侧边栏条目与页面标题
     本就该同名，两份 key 迟早会漂移。nav.gameDetail 是唯一例外：游戏详情页
     没有侧边栏入口，只为标题而存在。 */
  'nav.gameDetail': '游戏详情',

  'nav.group.overview': '总览',
  'nav.group.browse': '发现游戏',
  'nav.group.myGames': '我的游戏',
  'nav.group.prices': '关注与价格',
  'nav.group.account': '账户与账务',
  'nav.group.system': '运行与维护',
  'nav.dashboard': '仪表盘',
  'nav.library': '游戏商店',
  'nav.gamelib': '游戏库',
  'nav.achievements': '成就',
  'nav.bundles': '捆绑包',
  'nav.pool': '我的关注',
  'nav.family': '家庭',
  'nav.bills': '账单',
  'nav.events': '活动日历',
  'nav.share': '分享导出',
  'nav.crawl': '任务',
  'nav.fetch': '自动抓取',
  'nav.proxies': '网络',
  'nav.alerts': '价格提醒',
  'nav.rates': '汇率',
  'nav.logs': '日志',
  'nav.me': '设置',
  'nav.about': '关于',
  'nav.support': '支持',
  'nav.steamAccount': 'Steam 账户',
  'nav.toolbox': '工具箱',

  /* 顶栏钱包胶囊 + 余额弹层 */
  'wallet.bind': '绑定钱包',
  'wallet.unboundTip': '未绑定 Steam 账号，点击前往「Steam 账户」页绑定',
  'wallet.titleMain': '主账号钱包余额：{balance}',
  'wallet.titleMore': '（点击查看全部账号余额）',
  'wallet.titleSynced': ' · 同步于 {time}',
  'wallet.popTitle': '全部账号余额',
  'wallet.popRefresh': '立即刷新当前账号余额',
  'wallet.popSwitchTip': '点击切换为当前账号',
  'wallet.popFoot': '每分钟自动轮转刷新 · 多账号随机错峰',
  'wallet.noNickname': '（未同步昵称）',
  'wallet.badgePrimary': '主',
  'wallet.badgeCurrent': '当前',
  'wallet.toastRefreshed': '已刷新：{balance}',
  'wallet.toastSwitched': '已切换当前账号：{name}',
  'wallet.toastFailed': '刷新失败，请稍后再试',
  'wallet.toastExpired': 'Steam 登录已过期，请在「Steam 账户」页重新登录',
  'wallet.toastRenewing': 'Steam 登录正在自动续期，稍后会自动恢复',

  /* 顶栏头像 */
  'avatar.title': '我的 Steam 账号 · {name}',
  /** 头像组件的 `title` prop 缺省值。**不能写进 withDefaults**：那里的默认值只在
   *  defineProps 求值那一刻算一次，会把语言冻结在组件创建时。 */
  'avatar.defaultTitle': '我的 Steam 账号',
  'avatar.status': '{title} · Steam 状态：{status}',
  'avatar.presenceOnline': '在线',
  'avatar.presenceInGame': '游戏中',
  'avatar.presenceOffline': '离线',

  /* 外壳自身的控件（不属于任何路由条目） */
  'shell.tour': '新手教程',
  'shell.helpTour': '重看新手导览',
  'shell.backtop': '返回顶部',
  'shell.inbox.title': '站内通知',
  'shell.inbox.empty': '暂无通知，价格触发提醒或限免更新会显示在这里',
  'shell.inbox.markRead': '全部已读',
  'shell.inbox.manage': '管理提醒规则',
  'shell.inbox.unread': '有 {count} 类未读通知',
  'shell.inbox.markedRead': '已全部标记为已读',
  'shell.inbox.cat.new_low': '新史低',
  'shell.inbox.cat.low_match': '史低',
  'shell.inbox.cat.drop': '降价',
  'shell.inbox.cat.discount': '打折',
  'shell.inbox.cat.free': '喜加一',
  'shell.inbox.cat.watch_update': '关注动态',
  'shell.inbox.cat.system_error': '系统提示',
  'shell.network.hijackedTitle': '检测到加速器或系统代理正接管本机流量（TUN 虚拟网卡或全局代理）',
  'shell.network.hijackedBody':
    '开启「跟随 TUN」可沿用电脑当前网络，退出 TUN 后会自动恢复代理优先。',
  'shell.network.proxyUnavailableTitle': '暂未找到可用代理',
  'shell.network.proxyUnavailableBody': '请在「网络」页检查代理订阅和节点状态。',
  'shell.network.autoDirect': 'TUN 或加速器已接管，已自动切为直连',
  'shell.network.autoProxy': '网络接管已解除，已自动切回代理优先',
  'shell.network.autoNoProxy': '未配置代理，已自动切换为直连',
  'shell.network.openProxies': '前往网络设置',
  'shell.sidebar.expand': '展开侧边栏',
  'shell.sidebar.collapse': '折叠侧边栏',
  'shell.find.title': '找功能',
  'shell.find.placeholder': '搜索功能，例如添加关注、导出、备份',
  'shell.find.empty': '没找到这个功能，换个关键词试试',
  'shell.find.count': '{count} 个结果',
  'shell.find.keys': '↑ ↓ 选择 · 回车打开 · Esc 关闭',
  'shell.find.opening': '正在打开…',
  'shell.find.failed': '页面没有打开，请重试',
  'shell.find.store': '找游戏 发现页 比价 低价 筛选 搜索游戏',
  'shell.find.account': '添加账号 登录 绑定账号 切换账号 钱包 余额',
  'shell.find.pool': '监控池 追踪列表 愿望单 心愿单',
  'shell.find.add': '添加游戏 导入文件 批量关注 关注游戏',
  'shell.find.alert': '降价提醒 到价提醒 设置提醒 添加提醒规则 史低',
  'shell.find.mail': '邮件通知设置 邮箱 发邮件 SMTP 测试邮件',
  'shell.find.network': '代理订阅 网络设置 添加订阅',
  'shell.find.backup': '恢复数据 数据恢复 备份还原 回收空间',
  'shell.find.security': '加密导出 迁移数据 口令保护',
  'shell.find.lan': '手机访问 远程访问 访问密码',
  'shell.find.calendar': '促销 大促 打折日历',
  'shell.find.key': '兑换码 激活码 激活密钥',
  'shell.find.tasks': '手动刷新 更新价格 抓取价格',
  'shell.find.clean': '清理未发行游戏 清洗数据 自动发现',
  'shell.find.history': '价格走势 价格历史 关闭历史采集 关闭历史价格采集 暂停历史采集 关闭自动采集',
  'shell.find.poster': '榜单图片 海报 导出长图',
  'shell.find.sheet': 'XLSX 导出表格',
  'shell.find.auto': '自动观察 自动刷新 抓取规则',
  'shell.find.about': '更新版本 检查更新',
  'shell.theme.toLight': '切换到浅色主题',
  'shell.theme.toDark': '切换到深色主题',
  /* 语言钮：文案**显示目标语言**（当前中文 → EN；当前英文 → 中），与主题钮
     「展示切换后状态」同理。两条词条在两种语言下取值相同（各自语言自洽可读），
     英文词典里照抄——这不是漏译，是刻意的语言无关文案。 */
  'shell.lang.toEn': '切换到 English',
  'shell.lang.toZh': 'Switch to 中文',
  /* 语言钮上的短码：显示**目标语言的自称**（语言选择器的通行做法，
     如同 "中文 / English" 并列时各自用自己的语言书写）。故两种语言下同值。 */
  'shell.lang.targetEn': 'EN',
  'shell.lang.targetZh': '中',

  /* 应用更新：侧栏红点（常驻提示由顶部状态胶囊更新活动承担） */
  'update.navDot': '有新版本可用',

  /* 更新已下载：全局重启提示（下载可能在任意页面完成，提示不能只留在设置页） */
  'shell.updateReady.title': '更新已下载完成',
  'shell.updateReady.body': 'v{version} 已下载并通过校验，重启应用即可完成安装。',
  'shell.updateReady.hint':
    '重启期间界面会短暂关闭，随后自动回到新版；游戏库与账号数据不受影响。',
  'shell.updateReady.restart': '立即重启并更新',
  'shell.updateReady.later': '稍后重启',

  /* 左上角品牌区临时接管：后台更新进度与重启安装按钮 */
  'shell.sidebarUpdate.probe': '准备下载…',
  'shell.sidebarUpdate.downloading': '正在更新',
  'shell.sidebarUpdate.verify': '正在校验…',
  'shell.sidebarUpdate.extract': '正在解包…',
  'shell.sidebarUpdate.ready': '重启安装升级',
  'shell.sidebarUpdate.readySub': '{version} · 校验完成',
  'shell.sidebarUpdate.downloadingTitle': '后台更新中（{pct}%），点击查看详情',
  'shell.sidebarUpdate.readyTitle': '{version} 已完成下载与校验，点击重启安装升级',
} as const

export default shell
