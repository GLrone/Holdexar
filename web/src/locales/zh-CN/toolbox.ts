/* toolbox 词条 —— views/toolbox/Index.vue（CDK 批量激活 + 分享导出工作台）。
   分节锚点 data-section 值直接复用分节标题词条（HlSectionRail 读 key 显示，锚点与语言无关）。
   不变量：异步回调里的进度/批次/提示文案一律「state 只存词条 key 或数字，句子在模板里 t() 现取」。 */

const toolbox = {
  /* ── 页签 ── */
  'toolbox.tab.cdk': 'CDK 批量激活',

  /* ── 分节锚点（data-section 值 = 模块标题）── */
  'toolbox.section.cdk': 'CDK 批量激活',

  /* ── 多账号切换（模块头部的账号下拉）── */
  'toolbox.account.noNickname': '未同步昵称',
  /* 下拉项整条入词条：昵称缺省值（上一条）作为参数传入，语序由本条决定 */
  'toolbox.account.optionLabel': '{name} · 好友码 {code}',
  'toolbox.account.switched': '已切换当前账号，激活配额按新账号重计',

  /* ── CDK 批量激活 ── */
  'toolbox.cdk.subtitle':
    '真实调用 Steam 激活端点（登录态 Cookie）· 每批 9 个串行 · 批间等待 20s · 结果含 SubID + 版本名',

  /* 未绑账号引导块 */
  'toolbox.cdk.needCookie.title': '激活需要先绑定 Steam 登录账号',
  'toolbox.cdk.needCookie.hint':
    '在「Steam 账户」页点击「账号密码登录」（或粘贴登录凭据）后，即可在此批量激活',
  'toolbox.cdk.needCookie.action': '前往「Steam 账户」页绑定',
  /* 模块头部状态胶囊（账号下拉缺席时）与激活前的进度兜底文案，同一句 */
  'toolbox.cdk.quotaMissing': '尚未绑定 Steam 账号，激活前请先前往「Steam 账户」页登录',
  'toolbox.cdk.bindFirst': '请先在「Steam 账户」页登录 Steam 账号再激活',

  /* 左栏：输入与进度 */
  'toolbox.cdk.input.title': '激活码输入（每行一个）',
  'toolbox.cdk.input.placeholder':
    '支持批量激活，可直接粘贴整段网页文字，自动识别 XXXXX-XXXXX-XXXXX 格式激活码',
  'toolbox.cdk.start': '开始激活',
  'toolbox.cdk.reset': '重置',
  'toolbox.cdk.resetDone': '激活状态已重置，保留原输入',
  'toolbox.cdk.enterCodes': '请先输入有效的激活码',
  'toolbox.cdk.noResults': '暂无可复制的版本信息',
  'toolbox.cdk.copiedCount': '已复制 {n} 条版本信息',
  'toolbox.cdk.batch.label': '批次 {current} / {total}',

  /* 进度文案 —— 存的是本组 key，不是成品译文（见文件头） */
  'toolbox.cdk.progress.ready': '就绪 · 待开始',
  'toolbox.cdk.progress.running': '激活中',
  'toolbox.cdk.progress.batchWait': '批间等待 20s（Steam 激活尝试限制节奏）',
  'toolbox.cdk.progress.done': '激活完成',
  'toolbox.cdk.progress.limitReached':
    '本账号激活次数已达上限（30分钟内10次）——换绑其他账号即可重计，或稍后再试',
  'toolbox.cdk.progress.noCookie': '未绑定 Steam 账号',

  /* 配额说明条与账号计数 */
  'toolbox.cdk.limit.hint':
    '激活上限按账号独立：30 分钟内 10 次（无论成败）· 换绑账号即重计 · 单批最多 9 个',
  'toolbox.cdk.limit.used': '本账号已用 {used} / {total}',

  /* 激活队列 */
  'toolbox.cdk.queue.title': '激活队列',
  'toolbox.cdk.queue.empty': '左侧输入激活码后，队列将显示在此',

  /* 状态词。队列徽章与结果表徽章语义相同但用词有别（「激活成功」/「成功」），
     各自成条；summary.（无效/失败、已拥有/重复）是统计格标签，与徽章不同条 */
  'toolbox.cdk.status.wait': '等待中',
  'toolbox.cdk.status.doing': '激活中',
  'toolbox.cdk.status.queueOk': '激活成功',
  'toolbox.cdk.status.ok': '成功',
  'toolbox.cdk.status.own': '已拥有',
  'toolbox.cdk.status.fail': '失败',
  'toolbox.cdk.summary.fail': '无效/失败',
  'toolbox.cdk.summary.own': '已拥有/重复',

  /* 右栏：结果表 */
  'toolbox.cdk.result.title': '激活结果',
  'toolbox.cdk.result.copyTitle': '复制所有 SubID + 版本名（一行一个）',
  'toolbox.cdk.result.col.index': '序号',
  'toolbox.cdk.result.col.result': '结果',
  'toolbox.cdk.result.col.detail': '详情',
  'toolbox.cdk.result.col.game': '游戏 / 版本名',
  'toolbox.cdk.raw.expand': '展开 Steam 返回原文',
  'toolbox.cdk.raw.collapse': '收起 Steam 返回原文',
  'toolbox.cdk.failNoResult': '激活失败（响应无结果）',

  /* 完成汇总气泡：三档 × 「有无因配额跳过」。
     原实现是「主句 + 拼接后缀」，中英语序不同拼不出来，故每档各成一条参数化词条。 */
  'toolbox.cdk.done.ok': '激活完成：成功 {ok} · 已有 {own}',
  'toolbox.cdk.done.okSkipped': '激活完成：成功 {ok} · 已有 {own} · 因配额跳过 {skipped}',
  'toolbox.cdk.done.partial': '激活完成：成功 {ok} · 已有 {own} · 失败 {fail}',
  'toolbox.cdk.done.partialSkipped':
    '激活完成：成功 {ok} · 已有 {own} · 失败 {fail} · 跳过 {skipped}',
  'toolbox.cdk.done.allFailed': '激活全部失败（{fail} 个）——详情见结果列表',
  'toolbox.cdk.done.allFailedSkipped':
    '激活全部失败（{fail} 个）——详情见结果列表 · 配额跳过 {skipped}',

  /* 激活历史（后端账本投影：成功/已拥有/失败与免费领取都留痕，跨会话可查） */
  'toolbox.cdk.history.title': '激活历史',
  'toolbox.cdk.history.count': '共 {n} 条',
  'toolbox.cdk.history.loading': '历史记录加载中…',
  'toolbox.cdk.history.empty': '暂无激活记录',
  'toolbox.cdk.history.col.time': '时间',
  'toolbox.cdk.history.col.result': '结果',
  'toolbox.cdk.history.col.key': '激活码',
  'toolbox.cdk.history.col.item': '内容',
  'toolbox.cdk.history.col.account': '账号',
  'toolbox.cdk.history.col.detail': '说明',
  'toolbox.cdk.history.freeItem': '免费领取 · SubID {subid}',
  'toolbox.cdk.history.search': '搜索激活码 / 版本 / 说明 / 账号',
  'toolbox.cdk.history.emptyFiltered': '没有匹配的记录',
  'toolbox.cdk.history.copy.title': '点击复制激活码',
  'toolbox.cdk.history.copied': '激活码已复制',
  'toolbox.cdk.removeOk': '移除已成功',
  'toolbox.cdk.removeOk.title': '从输入框移除本次激活成功的码，便于切号后兑换剩余的',
  'toolbox.cdk.okBadge.title': '此码此前激活成功过 · 点击查看记录',
  'toolbox.cdk.okBadge.records': '此码的激活成功记录',
  'toolbox.cdk.history.loadMore': '加载更多',
  'toolbox.copy.failedHint': '复制失败——请检查浏览器剪贴板权限后重试',
} as const

export default toolbox
