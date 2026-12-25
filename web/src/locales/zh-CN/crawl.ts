/* crawl 词条 —— 任务中心页（views/crawl/Index.vue）。
   分节锚点 crawl.section.* 一条定义两处消费（data-section 属性值 + 可见区块标题）。
   契约：crawl.section.bulkImport 的字符串被 ProductTour 的 target 选择器引用，改名前与 ProductTour 侧同步。
   复用：crawl.action.* 三处同一动作；crawl.import.importing/detected/detectedInvalid 两个导入框共用；「全部」复用 common.all。
   不变量：汇总行与导入结果一律参数化整句、组件侧不拼片段（中英语序不同）；行内 <code>/<b> 写进词条值由组件侧 v-html 渲染。 */

const crawl = {
  /* ── 分节锚点（data-section 属性值 + 可见区块标题共用）──
     监控地区的圈定在监控池页（pool.section.regions），本页没有该分节。 */
  'crawl.section.start': '启动爬取',
  'crawl.section.bundleImport': '捆绑包导入',
  'crawl.section.localData': '本地游戏资料',
  'localData.desc': '联网更新入包次数，或从本机文件导入免费领取、月度包和订阅标记。只更新商店中已有的游戏。',
  'localData.bundles': '入包次数',
  'localData.refreshBundles': '更新入包次数',
  'localData.passUpdate': '更新 Game Pass 清单',
  'localData.passTitle': 'Game Pass · 美国 PC',
  'localData.passHint': '每 6 小时自动更新。新入库仅展示 Xbox 官方清单中近 90 天加入的游戏。可在通知设置里为关注或愿望单中的游戏开启入库和离库提醒。',
  'localData.passRecent': '新入库 {n}',
  'localData.passUpcoming': '即将入库 {n}',
  'localData.passLeaving': '即将离库 {n}',
  'localData.passStart': '北京时间 {time} 入库 · {n} 款',
  'localData.passUnscheduled': '入库时间待确认 · {n} 款',
  'localData.passDate': '离库 · {n} 款',
  'localData.passLastFullDay': '最后完整可玩日（美国太平洋时间）· {n} 款',
  'localData.passExpiry': '北京时间 {time} 到期',
  'localData.passCatalog': 'Xbox 官方目录',
  'localData.passSource': '查看 Xbox 原文',
  'localData.passImported': '本地导入',
  'localData.passUnmatched': '暂未匹配到 Steam 游戏',
  'localData.passEmpty': '暂无已确认的离库游戏。',
  'localData.passRecentEmpty': '暂无新入库游戏。',
  'localData.passUpcomingEmpty': '暂无已确认的即将入库游戏。',
  'localData.passReadError': '暂时无法读取最新 Game Pass 清单。',
  'localData.passPending': '正在等待首次自动同步，也可点击上方按钮立即更新。',
  'localData.passLoading': '正在更新 Game Pass 清单',
  'localData.passUpdated': '新入库 {recent} 款，即将入库 {upcoming} 款。即将离库 {total} 款，其中 {count} 款已匹配本地游戏。',
  'localData.passUpdatedLocal': '新入库 {recent} 款，即将入库 {upcoming} 款。本地离库公告共 {total} 款，其中 {count} 款已匹配本地游戏。',
  'localData.passArrivalsError': '离库清单已更新。入库清单暂时无法更新，已保留原有记录。',
  'localData.passDepartureError': '新入库 {recent} 款，即将入库 {upcoming} 款。离库清单暂时无法更新，已保留原有记录。',
  'localData.passOnline': '官方离库清单共 {total} 款，已匹配本地游戏 {count} 款。',
  'localData.passLocal': '本地导入公告共 {total} 款，已匹配本地游戏 {count} 款。',
  'localData.passError': '暂时无法更新 Game Pass 清单，已保留原有记录。请检查网络后重试。',
  'localData.fetching': '正在更新游戏入包次数',
  'localData.bundleError': '未能确认入包次数更新，请检查网络后重试。',
  'localData.last': '上次更新于 {time}（北京时间）',
  'localData.never': '暂无更新记录',
  'localData.view': '查看资料与导入',
  'localData.reading': '正在导入 {name} 资料',
  'localData.refreshing': '正在读取收录情况',
  'localData.updated': '已更新收录统计',
  'localData.count': '{name} · 已收录 {n} 款',
  'localData.import': '导入 {name}',
  'localData.done': '{name} · 更新了 {n} 款游戏',
  'localData.failed': '资料读取失败，请重试',
  'localData.unavailable': '未能导入 {name}，请检查下方目录中的资料文件是否存在且可读。',
  'localData.recheck': '资料已更新，统计暂时无法读取，请刷新查看',
  'localData.folder': '资料目录为 {dir}',
  'localData.working': '请把下列文件放在应用启动时的工作目录中，再导入对应资料。',
  'tracking.title': '自动跟价',
  'tracking.overview': '查看跟价范围与本轮结果',
  'tracking.scope': '当前自动跟价范围',
  'tracking.totals': '跟价中 {active} 项 · 暂停 {excluded} 项 · 已停止 {released} 项',
  'tracking.round': '第 {id} 轮价格更新',
  'tracking.games': '已完成 {targetsDone} / {targetsTotal} 个目标',
  'tracking.regions': '共 {expectedUnits} 项地区报价，取得 {ok} 项，锁区 {locked} 项，缺价 {missing} 项，受阻 {blocked} 项，未查 {unobserved} 项。',
  'tracking.saving': '正在保存跟价设置',
  'tracking.loading': '正在查询跟价情况',
  'tracking.loaded': '已读取跟价情况',
  'tracking.failed': '未能确认跟价状态，请重试',
  'tracking.readAfterSave': '跟价设置已保存，请刷新查看最新状态',
  'tracking.active': '正在自动跟价',
  'tracking.manualRemoved': '已取消手动跟价，其他来源仍在跟价',
  'tracking.paused': '已暂停自动跟价',
  'tracking.inactive': '未开启自动跟价',
  'tracking.help': '暂停会使这款游戏退出后续自动更新，保留关注和历史价格。取消手动跟价后，其他来源仍可继续更新。',
  'tracking.add': '加入手动跟价',
  'tracking.remove': '取消手动跟价',
  'tracking.pause': '暂停自动跟价',
  'tracking.resume': '恢复自动跟价',
  'tracking.last': '各地区上次取得结果的时间',
  'tracking.empty': '暂无记录',
  'tracking.wait': '等待中',
  'tracking.stale': '待更新',
  'tracking.fresh': '已更新',
  'tracking.locked': '锁区',
  'tracking.reload': '刷新状态',
  'crawl.section.bulkImport': '批量导入', // ← ProductTour 契约，勿改字符串
  'crawl.section.favImport': '收藏列表导入',
  'crawl.section.owned': '已购游戏抓取',
  'crawl.section.jobs': '任务记录',
  'crawl.section.queue': '队列组成',
  'crawl.section.discovery': '自动发现与清洗',

  /* ── 启动爬取 ── */
  'crawl.start.desc':
    '选择「全部游戏」会先更新已启用的关注列表和游戏库目录，再补齐缺失的价格。更新地区可在「我的关注」中设置。',
  'crawl.start.scopeAll': '全部游戏',
  'crawl.start.scopeWishlist': '愿望单与已关注',
  'crawl.start.scopeAppids': '指定 AppID',
  'crawl.start.appidsPlaceholder': '例如 620,105600',
  'crawl.start.button': '启动任务',
  'crawl.start.running': '任务进行中…',
  'crawl.discovery.cleaningNow': '正在检查候选游戏和观察规则',
  'crawl.start.preparing': '正在准备价格更新',
  'crawl.jobs.updated': '已刷新任务记录，共 {n} 条',
  'crawl.stop.failed': '停止请求未成功，请查看进度后重试',
  'crawl.result.done': '{plan}处理完成',
  'crawl.result.partial': '部分价格未更新，下次更新将优先补齐',
  'crawl.result.failed': '本轮价格更新失败，请查看任务记录',
  'crawl.result.stopped': '价格更新已停止',
  'crawl.start.invalidAppids': '请输入有效的 AppID（逗号分隔）',
  'crawl.start.started': '任务 #{id} 已启动（{count} 款游戏）',
  'crawl.start.startedQueue': '全量抓取已启动：本轮 {n} 款游戏排队抓取',
  'crawl.start.repair': '立即补抓失败地区',
  'crawl.start.repairTip':
    '立即补抓上次更新失败或缺少价格记录的地区，仍未成功的稍后自动重试。',
  'crawl.start.repairEmpty': '当前没有需要补抓的失败地区',
  'crawl.start.repairStarted': '补抓任务 #{id} 已启动（{count} 个地区批次）',
  'crawl.stop.button': '停止',
  'crawl.stop.requested': '已请求停止',
  'crawl.stop.none': '没有运行中的任务',
  'crawl.jobs.refresh': '刷新任务记录',

  /* 实时进度（SSE）：一条整句，分隔符在词条内。done/total 是批次口径
     （1 批 = 1 区 × ≤300 款）；价格主轮跑动中为轮内累计——多段串行
     （监控池 → 未关注目录 → 特惠榜）合成一个总队列；ok/fail/qsize/speed
     仍是当前任务段的实时计数。速度按批次/分钟显示 */
  'crawl.progress.meta':
    '已处理 {done}/{total} 批 · 当前阶段成功 {ok} 批，失败 {fail} 批，待处理 {qsize} 批 · {speed} 批/分',
  /* 预计结束时刻（{time} 走 format.ts 的时:分出口：zh-CN `14:30` / en-US `02:30 PM`）；
     速度未知或剩余量已跑完时整段不出现 */
  'crawl.progress.eta': '预计 {time} 结束',

  /* 系统侧活动（不是任务，任务列表看不到）。probed 是 L2 层（节点连通检测）
     口径；probedCount 是总数未下发时的累计计数兜底（占位符判据要求两键分开）；
     exitCheck 是 L1 阶段（出口身份核对，还没有可数的节点结论）。 */
  'crawl.sys.starting': '正在准备游戏列表和网络连接…',
  'crawl.sys.maintenance':
    '系统体检进行中：正在逐个检测代理通道，价格抓取会自动让路，无需操作',
  'crawl.sys.exitCheck': '正在核对出口身份',
  'crawl.sys.probed': '已检测 {n}/{total} 个节点',
  'crawl.sys.probedCount': '已检测 {n} 个节点',
  'crawl.sys.rebuild': '代理通道重建中：正在整理出口节点，价格抓取会自动让路，无需操作',
  'crawl.sys.throttled':
    '已达到请求频率上限，{n} 个请求正在等待，稍后会自动继续。',

  /* 自动价格链开关 */
  'crawl.autoPrice.label': '自动价格更新',
  'crawl.autoPrice.badgeOn': '自动更新中',
  'crawl.autoPrice.badgeOff': '已转手动',
  'crawl.autoPrice.tip':
    '关闭后定时价格更新停转：6h 主轮（含捆绑包刷新）、失败修复、新增条目的入库首爬都不再自动执行；榜单反哺与手动发起的爬取不受影响（账户同步只同步成员资格）',
  'crawl.autoPrice.on': '自动价格更新已开启：按锚点网格每 6 小时自动爬价',
  'crawl.autoPrice.off': '自动价格更新已关闭：定时爬价停转，价格更新全凭手动',
  'crawl.autoPrice.failed': '设置失败，请重试',

  /* ── 捆绑包导入 ── */
  'crawl.bundle.desc':
    '粘贴 Steam 商店 / SteamDB 捆绑包或 Sub 链接（或裸 ID）；入库后包内游戏自动进爬取队列，已在库的包按刷新处理。',
  'crawl.bundle.import': '导入',
  'crawl.bundle.refreshed': '已刷新：{name}',
  'crawl.bundle.imported': '已导入：{name}',

  /* ── 批量导入（入库并立即获取首轮价格）── */
  'crawl.bulk.desc':
    '粘贴 Steam 商店 / SteamDB 游戏链接或裸 AppID（空格、逗号、换行分隔均可，自动去重）；导入后会立即获取一轮各区价格并收录到「游戏商店」。如需后续每 6 小时自动盯价，请到「游戏商店」点卡片星标或在「我的关注」添加。',
  'crawl.bulk.import': '导入并获取价格',
  'crawl.bulk.moreHidden': '其余 {n} 条明细从略 —— 到「游戏商店」页查看全部',

  /* ── 收藏列表导入（FAVORITES 通道）──
     两枚 <code> 写在词条值里、组件侧 v-html 渲染（同 bundles.calc.excludeHint）。
     曾按标记边界切三段（descPrefix / descMid / descSuffix），理由是「两枚代码
     标识符在中英里的落点相同」——那个理由不成立：切分把标识符钉死在固定位置，
     英文就没有余地写「FAVORITES_RESPONSE 里的 favorites」，只能拼成
     "FAVORITES_RESPONSE → favorites"，读成了转换关系（原意是嵌套关系）。
     词条是应用自有静态文案（非用户输入），v-html 无注入面；本处无 code 样式，
     故 <code> 走浏览器默认，与迁移前逐字相同。 */
  'crawl.fav.desc':
    '浏览器脚本控制台导出的收藏列表（<code>FAVORITES_RESPONSE</code> 的 <code>favorites</code> JSON，数字数组或对象数组）整段粘贴即可；导入后会立即获取一轮价格并收录到「游戏商店」（不包含长期自动盯价，如需持续跟踪请点星标关注）。',
  'crawl.fav.import': '导入收藏',
  'crawl.fav.placeholder':
    '[2561580,1173800,1173820,3837340]\n或 [{"appid":620,"name":"Portal 2"},…]',
  /* 教程窗：这条通道的数据来自浏览器脚本，脚本原文与控制台代码一并给出，
     用户不必再去别处翻（脚本随前端产物分发，见 crawl/Index.vue 的说明）。
     文件名常量在组件里（词典不收文件名——英文值里留中文会被词典检查判为残留） */
  'crawl.fav.tutorial': '导入教程',
  'crawl.fav.tutTitle': '收藏列表导入教程',
  'crawl.fav.tut.step1': '安装 Tampermonkey（油猴）扩展，把下方脚本添加进去（或下载文件后拖进扩展面板）。',
  'crawl.fav.tut.step2': '打开脚本生效的页面（本地 HTML 报告 / Steam 收藏页），脚本会把你的收藏存到本地。',
  'crawl.fav.tut.step3': '按 F12 打开控制台，粘贴并执行下方命令——收藏列表会以 JSON 复制到剪贴板。',
  'crawl.fav.tut.step4': '回到本页粘贴进输入框并点「导入收藏」：系统会为尚未收录的游戏立即获取首轮价格。',
  'crawl.fav.tut.console': '控制台命令（在脚本生效的页面执行）',
  'crawl.fav.tut.script': '油猴脚本：Steam 助手',
  'crawl.fav.tut.copy': '复制',
  'crawl.fav.tut.copied': '已复制',
  'crawl.fav.tut.download': '下载脚本',
  'crawl.fav.tut.scriptEmpty': '脚本未取到——关窗重试，或用上面的下载链接',

  /* ── 两个导入框共用 ── */
  'crawl.import.importing': '导入中…',
  'crawl.import.needBundle': '请先粘贴 Steam 捆绑包链接。',
  'crawl.import.needFavorites': '请先粘贴收藏列表。',
  'crawl.import.needGames': '请先粘贴游戏链接或 AppID。',
  'crawl.import.detected': '识别到 {n} 个 AppID',
  'crawl.import.detectedInvalid': '{n} 条未识别',
  'crawl.import.added': '新导入 {n}',
  'crawl.import.alreadyTracked': '已在库 {n}',
  'crawl.import.poolAdded': '加入监控池 {n}',
  'crawl.import.unrecognized': '未识别 {n}',
  'crawl.import.invalid': '无效 {n}',
  'crawl.import.checking': '正在核对游戏 {done}/{total}',
  'crawl.import.starting': '正在为 {n} 款游戏启动取价',
  'crawl.import.busy': '暂时无法开始取价，请稍后重试。输入已保留。',
  /* 无法解析时的整句提示：末段「等」随是否截断二选一，故拆成两条完整句
     （而不是拼接「列表 + 等」两个片段），中英各自成句。 */
  'crawl.import.noValidAppid': '没有识别到 AppID（无法解析：{list}）',
  'crawl.import.noValidAppidMore': '没有识别到 AppID（无法解析：{list} 等）',
  'crawl.import.noValidItems': '没有识别到有效条目（无法解析：{list}）',
  'crawl.import.noValidItemsMore': '没有识别到有效条目（无法解析：{list} 等）',

  /* ── 通用动作（清空 / 保存；全选已随监控地区分节迁走，走 common.selectAll）── */
  'crawl.action.clear': '清空',
  'crawl.action.save': '保存',

  /* ── 区服计数（已购游戏抓取地区分节的「跟随」计数展示）──
     圈定监控地区的完整分节在监控池页（pool.regions.*），本页只留
     这一条计数句式给已购分节的「自定义」态角标用。 */
  'crawl.regions.selected': '已选 {n} / {total} 区',

  /* ── 已购游戏抓取地区（独立于监控地区的子集配置；圈定入口在我的关注页）── */
  'crawl.owned.desc':
    '「账户设置」按账户开关已购库同步（库太大的账户可关，只盯愿望单）；已购游戏随愿望单同步自动进监控池，地区跟随监控地区（默认，我的关注页圈定）或圈定子集省配额。',
  'crawl.owned.acctSet': '账户设置',
  'crawl.owned.acctSetTip': '按账户开关已购库同步',
  'crawl.owned.follow': '跟随监控地区',
  'crawl.owned.hintFollow': '已购游戏与愿望单共用同一套地区抓取（我的关注页可改）',
  'crawl.owned.hintCustom': '已购游戏仅抓取下方勾选的地区（至少一个）',
  'crawl.owned.savedFollow': '已保存：已购游戏跟随监控地区抓取',
  'crawl.owned.savedCustom': '已保存：已购游戏将抓取 {n} 个区的价格',
  'crawl.owned.emptyWarn': '已购抓取地区不能为空：至少勾选一个地区，或改回「跟随监控地区」',

  /* ── 已购同步账户弹窗 ── */
  'crawl.acct.title': '已购同步账户',
  'crawl.acct.hint':
    '开 = 该账户已购库并入监控池；库太大的账户可关，只同步愿望单。开关下次同步生效。',
  'crawl.acct.meta': '好友码 {code} · 已购 {n} 款',
  'crawl.acct.empty': '还没有绑定账户 —— 到「我的关注」页绑定或同步家庭组。',
  'crawl.acct.ownedOn': '已开启 {name} 的已购同步，下次同步生效',
  'crawl.acct.ownedOff': '已关闭 {name} 的已购同步，下次同步生效',

  /* ── 任务记录表 ── */
  'crawl.jobs.kind': '类型',
  'crawl.jobs.status': '状态',
  'crawl.jobs.regions': '区服',
  'crawl.jobs.stats': '统计',
  'crawl.jobs.startedAt': '开始时间',
  'crawl.jobs.statsText': '{ok} 成功 / {fail} 失败 / {skip} 预检跳过 · {secs}s',

  /* 任务状态（表格状态列） */
  'crawl.status.done': '已完成',
  'crawl.status.running': '进行中',
  'crawl.status.failed': '失败',
  'crawl.status.stopped': '已停止',
  'crawl.status.interrupted': '已中断',

  /* 任务类型（后端 kind → 标签；后端新 kind 会原样回落到 kind 值） */
  'crawl.kind.manual': '手动',
  'crawl.kind.scheduled': '定时',
  'crawl.kind.wishlistSync': '愿望单同步',
  'crawl.kind.ownedSync': '已购同步',
  'crawl.kind.missing': '缺失补抓',
  'crawl.kind.repair': '失败修复',
  'crawl.kind.backfill': '历史数据补抓',
  'crawl.kind.import': '批量导入',
  'crawl.kind.favImport': '收藏导入',
  'crawl.kind.poolAdd': '添加监控',
  'crawl.kind.familyWishlist': '家庭愿望单同步',
  'crawl.kind.removedRetry': '下架重试',
  'crawl.kind.comingsoonRetry': '即将推出重探',
  'crawl.kind.freePromoRetry': '免费促销重试',
  'crawl.kind.top100Backfill': '热销榜回补',
  'crawl.kind.popularnewBackfill': '热门新品回补',
  'crawl.kind.specialsBackfill': '特惠榜回补',
  'crawl.kind.comingsoonBackfill': '即将推出回补',
  'crawl.kind.discounts': '折扣队列',
  'crawl.kind.discoveryAdmit': '自动发现首爬',
  'crawl.kind.pool': '关注与监控',
  'crawl.kind.catalog': '游戏库目录',
  'crawl.kind.wishlist': '愿望单',
  'crawl.kind.wishlistOnly': '仅愿望单',
  'crawl.kind.owned': '已购游戏',
  'crawl.kind.catalogRestore': '目录恢复',
  'crawl.kind.hbBackfill': 'Humble 包回补',
  'crawl.kind.bundleApps': '捆绑包补抓',

  /* ── 任务队列组成（流线卡）──
     数据源唯一 = GET /crawl/queue-specs（下轮预期组成，组队顺序即返回顺序）；
     特惠榜尾段无独立开关（跟随目录层）。停用态 = 灰色框。 */
  'crawl.queue.desc':
    '选择自动更新价格时要检查的内容。更改从下一轮生效，手动选择「全部游戏」始终包含游戏库目录。',
  'crawl.queue.seg.missing': '缺失补抓',
  'crawl.queue.seg.missingDesc': '上次没抓成功的地区，自动补齐',
  'crawl.queue.seg.pool': '关注与监控',
  'crawl.queue.seg.poolDesc': '愿望单、星标关注与手动加入监控的游戏',
  'crawl.queue.seg.discounts': '折扣榜单',
  'crawl.queue.seg.discountsDesc': '关闭目录层时的轻量替代：仅刷 Steam 特惠榜全量并自动发现新游戏',
  'crawl.queue.seg.catalog': '游戏库目录',
  'crawl.queue.seg.catalogDesc': '按入库规则分批更新价格和游戏资料。',
  'crawl.queue.seg.specials': '特惠榜新面孔',
  'crawl.queue.seg.specialsDesc': 'Steam 特惠榜中尚未入库的新游戏，自动抓取入库',
  'crawl.queue.followCatalog': '跟随目录层',
  'crawl.queue.poolOffWarn': '停用后你关注的游戏将不再自动刷新价格',
  'crawl.queue.total': '下次自动更新',
  'crawl.queue.stateRunning': '当前任务的进度见上方',
  'crawl.queue.stateIdle': '按编号顺序更新',
  'crawl.queue.emptyAll': '所有队列都已停用，价格更新将没有可爬的内容',
  'crawl.queue.savedNextRound': '已保存，下一轮生效',

  /* ── 自动发现与队列清洗卡 ── */
  'crawl.discovery.desc': '自动观察的游戏随个人关注更新，持续低分会退出。可分别设置精品筛选、未发行游戏入库、捆绑包监控和外部评分规则。',
  'crawl.discovery.enabled': '每日自动清洗',
  'crawl.discovery.shadowMode': '影子预演模式',
  'crawl.discovery.badgeShadow': '仅预演不改列表',
  'crawl.discovery.badgeLive': '正式生效中',
  'crawl.discovery.runDry': '立即试跑预演',
  'crawl.discovery.runLive': '立即清洗更新',
  'crawl.discovery.running': '正在清洗…',
  'crawl.discovery.maxAutoPool': '自动监控上限',
  'crawl.discovery.exploreRatio': '新游探索占比（%）',
  'crawl.discovery.saveBudget': '保存配额',
  'crawl.discovery.budgetSaved': '配额已保存',
  'crawl.discovery.statPool': '自动监控池',
  'crawl.discovery.statPoolSub': '上限 {max} 款',
  'crawl.discovery.statCandidates': '候选与观察',
  'crawl.discovery.statCandidatesSub': '总候补 {total} 款',
  'crawl.discovery.statAdmit': '本轮纳入',
  'crawl.discovery.statAdmitShadow': '本轮拟纳入',
  'crawl.discovery.statAdmitSub': '含新游观察 {n} 款',
  'crawl.discovery.statRetire': '本轮淘汰',
  'crawl.discovery.statRetireShadow': '本轮拟淘汰',
  'crawl.discovery.statRetireSub': '含已拥有 {n} 款',
  'crawl.discovery.lastRunSummary':
    '最近运行：{time} · 采样 {sampled} · 探针 {probed} · 评估 {evaluated}',
  'crawl.discovery.previewAdmitTab': '拟纳入 / 新纳入（{n}）',
  'crawl.discovery.previewRetireTab': '拟淘汰 / 已淘汰（{n}）',
  'crawl.discovery.previewEmpty': '本轮暂无需要展示的变更条目。',
  'crawl.discovery.cleanDoneShadow': '影子预演完成：拟纳入 {admit} 款，拟淘汰 {retire} 款（未修改实际列表）',
  'crawl.discovery.cleanDoneLive': '清洗完成：新纳入 {admit} 款，淘汰 {retire} 款',
  'crawl.discovery.openRules': '前往配置规则',

  /* 历史采集任务（持久化账本投影） */
  'crawl.section.historyTasks': '历史价格采集',
  'crawl.section.historyTasksDesc': '关闭后暂停自动采集，重启后仍保持关闭。已有走势保留，仍可在游戏详情手动获取。',
  'crawl.section.historyTasksEmpty': '暂无历史采集任务。',
  'crawl.history.col.task': '任务',
  'crawl.history.col.state': '状态',
  'crawl.history.col.games': '游戏数',
  'crawl.history.col.rows': '价格记录',
  'crawl.history.col.updated': '最近更新',
  'crawl.history.state.pending': '等待执行',
  'crawl.history.state.running': '正在采集',
  'crawl.history.state.partial': '部分完成，等待续传',
  'crawl.history.state.completed': '已完成',
  'crawl.history.state.retry_pending': '等待重试',
  'crawl.history.state.failed': '失败',
} as const

export default crawl
