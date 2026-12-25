/* Steam 活动日历（views/events/Index.vue + SteamEventCountdown 卡片）。
   活动名本体是数据（后端 nameEn/nameZh），这里只承载界面语义文案。 */

const steamEvents = {
  'steamEvents.updatedAt': '同步于 {time}',
  'steamEvents.refreshing': '日历待更新',
  'steamEvents.sync': '立即同步',
  'steamEvents.syncing': '正在同步活动日历',
  'steamEvents.synced': '已同步 {count} 场活动',
  'steamEvents.backfilled': '已为 {count} 条历史价格补充活动标记',
  'steamEvents.syncFailed': '活动日历同步未完成，请稍后重试',
  'steamEvents.reloadFailed': '日历已同步，重新读取失败，请重试',
  'steamEvents.loadFailed': '活动日历暂时获取不到，稍后会自动重试',
  'steamEvents.empty': '暂无已公布的活动',
  'steamEvents.retry': '重试',
  'steamEvents.goCalendar': '查看完整日历',
  'steamEvents.noNext': '暂无已公布的未来活动',

  'steamEvents.section.hero': '活动日历',
  'steamEvents.section.live': '进行中',
  'steamEvents.section.upcoming': '即将开始',
  'steamEvents.section.ended': '最近已结束',

  'steamEvents.countdown.label': '距离 {name} 开始',
  'steamEvents.countdown.endLabel': '距离 {name} 结束',
  'steamEvents.countdown.days': '天',
  'steamEvents.countdown.hours': '时',
  'steamEvents.countdown.minutes': '分',
  'steamEvents.countdown.seconds': '秒',

  'steamEvents.startsToday': '今天开始',
  'steamEvents.startsTomorrow': '明天开始',
  'steamEvents.startsIn': '{n} 天后开始',
  'steamEvents.endsToday': '今天结束',
  'steamEvents.endsTomorrow': '明天结束',
  'steamEvents.endsIn': '剩 {days} 天 {hours} 小时',
  'steamEvents.dateRange': '{start} ~ {end}',
  'steamEvents.tzNote': '(北京时间)',

  'steamEvents.category.seasonal_sale': '季节大促',
  'steamEvents.category.next_fest': '新品节',
  'steamEvents.category.themed_fest': '主题特卖',
} as const

export default steamEvents
