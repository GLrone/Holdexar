/* about 词条 —— 项目说明页（views/about/Index.vue）。
   不变量：FEATURES / CREDITS 是模块级数组，只存词条 key（titleKey / descKey / noteKey），模板里 t() 现取，
   不得把 t() 结果存进常量表；技术栈 / 数据来源是「<b>类别</b> — 说明」两条式，破折号留在组件侧；
   致谢条目只有说明需翻译（项目名与外链是专名，留在组件侧）；hero.desc 英文为整段重写，不逐字直译。 */

const about = {
  /* 定位（hero 段落） */
  'about.hero.desc':
    '运行在本机的 Steam 多区比价与个人游戏管理工具，集中查看价格变化、愿望单、家庭共享库、消费账单和网络设置。个人数据存在本机 SQLite 里；没有中心服务端，需要更新数据时直接请求 Steam 和你开启的公开数据源。',
  'about.checkUpdate': '检查更新',

  /* 运行时长（页脚「已运行」后的值，由秒数分档） */
  'about.uptime.seconds': '{n} 秒',
  'about.uptime.minutes': '{n} 分钟',
  'about.uptime.hours': '{h} 小时 {m} 分',
  'about.uptime.days': '{d} 天 {h} 小时',

  /* 章节标题 */
  'about.section.features': '功能特性',
  'about.section.tech': '技术栈',
  'about.section.sources': '数据来源',
  'about.section.privacy': '隐私与免责',
  'about.section.credits': '致谢',

  /* hero 项目名旁的 GitHub 仓库与 QQ 群链接 */
  'about.githubRepo': 'GitHub 仓库',
  'about.qqGroup': '加入 QQ 群',

  /* hero logo = 新手引导重看入口（点击打开浮层；首次启动仍由外壳自动弹出） */
  'about.logo.tourTitle': '重新查看新手引导',

  /* 功能特性卡（FEATURES 常量表，与侧边栏模块一一对应） */
  'about.feature.multiRegion.title': '多区价格矩阵',
  'about.feature.multiRegion.desc':
    '41 地区实时价格 / 史低 / 折扣追踪，按汇率自动折算人民币横向对比',
  'about.feature.wishlist.title': '我的关注',
  'about.feature.wishlist.desc': '绑定账号后愿望单与已购游戏自动进入关注列表，每 6 小时自动刷新关注地区价格',
  'about.feature.alerts.title': '价格提醒',
  'about.feature.alerts.desc': '打折、史低与原价下调站内实时提示，并支持按需配置邮件推送',
  'about.feature.rates.title': '汇率追踪',
  'about.feature.rates.desc': '多币种汇率走势图表，方便参考各区实际消费成本',
  'about.feature.bundles.title': '捆绑包',
  'about.feature.bundles.desc': '同游戏多版本与跨区捆绑包比价，支持按已购与家庭库自动估算补齐成本',
  'about.feature.family.title': '我的家庭组',
  'about.feature.family.desc': '家庭共享库聚合分析：贡献分布、入库热力、价值洞察、成员动态',
  'about.feature.bills.title': '完整账单',
  'about.feature.bills.desc': '多币种消费记录按入账日汇率统一折算人民币',
  'about.feature.proxies.title': '网络管理',
  'about.feature.proxies.desc': '默认走本机直连或加速器；需要时可导入代理订阅并检测节点连通性',
  'about.feature.tasks.title': '任务中心',
  'about.feature.tasks.desc': '手动立即更新、批量导入游戏链接，查看后台更新进度',
  'about.feature.toolbox.title': '工具箱',
  'about.feature.toolbox.desc': 'CDK 批量激活与常用账号消费摘要',

  /* 技术栈（label = <b> 里的类别，desc = 破折号后的说明） */
  'about.tech.frontend.label': '前端',
  'about.tech.frontend.desc':
    'Vue 3 + TypeScript + Vite + Pinia + ECharts，自制 Hl* 组件体系（深 / 浅双主题）',
  'about.tech.backend.label': '后端',
  'about.tech.backend.desc': 'Go 原生本地服务 + 本地 SQLite 数据库',
  'about.tech.desktop.label': '桌面',
  'about.tech.desktop.desc': '原生 Windows 窗口宿主（WebView2）',
  'about.tech.proxy.label': '代理链',
  'about.tech.proxy.desc': 'mihomo（Clash 内核）+ 自动网络调度',

  /* 数据来源 */
  'about.source.price.label': '价格',
  'about.source.price.desc': 'Steam 商店公开多区价格（41 个国家/地区按周期更新）',
  'about.source.account.label': '账户',
  'about.source.account.desc': 'Steam 官方接口（读取你绑定账号的信息）',
  'about.source.network.label': '出网',
  'about.source.network.desc': '按你选择的直连或代理策略直接访问目标服务',
  'about.source.flags.label': '旗帜',
  /* 尾部的「；」绑定同一行里的下一对（旗帜 … ；汇率 …）——标点随语言走，
     故留在词条里，不在模板里写全角分号（英文界面下会很难看）。 */
  'about.source.flags.desc': '内置素材；',
  'about.source.rates.label': '汇率',
  'about.source.rates.desc': '第三方汇率接口',

  /* 隐私与免责 */
  'about.privacy.localOnly':
    '个人数据（Cookie、账单、笔记、家庭库等）只存在本机 SQLite，不上传到项目方服务器；联网请求直接发往 Steam 与你开启的第三方公开接口',
  'about.privacy.noBypass': '不绕过 Steam 任何隐私限制；他人资料需本人设为公开方可读取',
  'about.privacy.disclaimer': '价格与统计结果仅供参考，购买决策请以 Steam 商店实际展示为准',
  'about.privacy.personalUse':
    '本项目以 GNU GPL-3.0 开源协议分发；与 Valve / Steam、Epic Games、Humble Bundle 无官方合作或隶属关系',

  /* 致谢（CREDITS 常量表；项目名与外链留在组件侧） */
  'about.sponsorLink': '支持与捐赠',
  'about.credits.oss': 'GitHub 开源项目与社区清单',
  'about.credits.data': '汇率与社区信息源',
  'about.credit.mihomo': 'Clash 代理内核（GPL-3.0，订阅接入与节点管理）',
  'about.credit.pinyin': '本地中文拼音检索转换与拼音词库（MIT）',
  'about.credit.augmentedSteam': '社区开源 Steam 增强项目',
  'about.credit.steamBuff': 'GPL-3.0-or-later，多版本提醒、折扣分析、差评筛选与购前提示灵感参考',
  'about.credit.holdexarPlus': 'GPL-3.0，Holdexar 独立演进分支（直连修复、多抓取方案、榜单与诊断增强）',
  'about.credit.epicHistory': 'GitHub 开源 Epic 历史免费游戏清单',
  'about.credit.humbleHistory': 'GitHub 开源 Humble 月包历史清单',
  'about.credit.humbleMonthlies': '社区维护的 Humble 月包历史归档',
  'about.credit.frankfurter': '开源历史汇率接口项目（api.frankfurter.dev）',
  'about.credit.scriptFamilyAnalysis': 'SmallRob · GPL-3.0，家庭库共享分析与价值洞察',
  'about.credit.scriptRedeemKeys': 'Makazeu，网页批量激活 Key',
  'about.credit.augmentedRates': '主用实时多币种汇率接口',
  'about.credit.erApi': '备用实时多币种汇率接口',
  'about.credit.barter': '游戏历史入包次数社区统计',
  'about.credit.gamerPower': '移动端 / Android 喜加一信息源',

  /* 运行环境页脚（/system/info 实时） */
  'about.env.version': '版本 v{v}',
  'about.env.dataDir': '数据 {path}',
  'about.env.uptime': '已运行 {d}',
  'about.env.disconnected': '后端未连接——运行环境信息暂缺',
} as const

export default about
