/* ════════════════════════════════════════════════════════════════════
   通用词条：跨模块复用的短文案（组件默认值、状态词、按钮）。
   判据是「与业务无关、多个模块都要用」——只在一个视图出现的文案，
   请放进那个视图的模块文件，别往这里堆。
   ════════════════════════════════════════════════════════════════════ */

const common = {
  'common.empty': '暂无数据',
  'common.reveal': '显示明文',
  'common.mask': '隐藏',
  'common.loading': '加载中…',
  'common.confirm': '确定',
  'common.cancel': '取消',
  'common.undo': '撤销',
  'common.close': '关闭',
  'common.retry': '重试',
  'common.refresh': '刷新',
  'common.copy': '复制',
  'common.copied': '已复制',
  'common.savingFollow': '正在更新关注状态',
  'common.savingBundle': '正在更新捆绑包',
  'common.copyQuote': '复制为引用',
  'common.quoted': '已复制为引用',
  'common.all': '全部',
  'common.total': '合计',

  /* 通用动作（监控地区等分节的按键）：与业务无关、多处可复用，故在 common。 */
  'common.save': '保存',
  'common.selectAll': '全选',
  'common.clear': '清空',

  /* 控件默认值（HlSelect / HlPopconfirm）——
     注意这些**不能**写进 withDefaults：那里的默认值只在 defineProps
     求值那一刻算一次，会把语言冻结在组件创建时。 */
  'common.select': '请选择',
  'common.selectDate': '选择日期',
  'common.confirmTip': '确定执行该操作？',

  /* 下拉弹层搜索（HlSelect searchable） */
  'common.search': '搜索…',
  'common.noMatch': '无匹配结果',

  /* 步进器（HlStepper）页脚与完成页 */
  'common.prev': '上一步',
  'common.next': '下一步',
  'common.finish': '完成',
  'common.restart': '重新开始',
  'stepper.doneTitle': '全部就绪 🎉',
  'stepper.doneHint': '引导已完成，可随时重新开始。',

  /* 时长单位 —— 跨模块共用，故在 common 而不在任何一个 family 模块里。
     「h」不是语言中立的：中文写 `128h`，英文写 `128 hrs`。带 k 的简写同理
     （KPI 卡里数字要短）。 */
  'common.hours': '{h}h',
  'common.hoursK': '{h}kh',

  /* 窄列区名简写的后缀（api/regions.ts 的 compactRegionName 第二个参数）。
     「哈萨克斯坦」→「哈萨区」是中文的排版习惯（取前两字 + 区），英文照搬会得到
     「Ka区」——所以后缀必须随语言给：中文 `区`，英文**空串**。
     空串在这个出口里是**有意义的取值**，不是缺译：它表示"不做简写，原样返回"，
     英文的截断交给 CSS 的 ellipsis（"Kazakhstan" 截成 "Kazakh…" 远好过 "Ka区"）。
     调用点见 components/RegionFlag.vue 与 business/HlGameCard.vue 的列表布局。 */
  'common.regionSuffix': '区',

  /* 错误出口词条（lib/errorText.ts 的类别映射）：catch 到的异常按类别给
     用户语言（结果+影响+下一步），未知错误用 prefix 前缀保留原文。 */
  'common.error.network': '网络连接不可用，请检查网络后重试',
  'common.error.timeout': '请求超时，请检查网络或稍后重试',
  'common.error.rateLimit': '请求过于频繁，请稍后再试',
  'common.error.auth': '登录已过期，请重新登录后再试',
  'common.error.forbidden': '当前没有权限执行此操作',
  'common.error.server': '服务暂时不可用，请稍后重试',
  'common.error.request': '请求失败，请稍后重试',
  'common.error.prefix': '操作未完成：',

  /* 页内分节轨（HlSectionRail）：分节无 data-section 名时的兜底标签 */
  'rail.unnamed': '分节',
  'rail.navLabel': '页面分节导航',
  'rail.jumpTo': '定位到「{label}」',

  /* 「施工中」占位视图（views/_stub/Missing.vue）——构建期兜底，
     正常不应出现在用户面前，但一旦出现它就是用户可见文案。 */
  'stub.title': '模块施工中',
  'stub.hint': '路由已挂载但视图尚未完成（并行施工半成品）。正式页面落地后此占位自动消失。',
} as const

export default common
