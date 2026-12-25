import type { IconName } from './icons'

export interface HlSelectOption<Value extends string | number = string | number> {
  label: string
  value: Value
  /** 左侧图标名（ui/icons.ts 认可清单，可选） */
  icon?: string
  /** 左侧旗帜图 URL（国徽/区旗，可选，优先于 icon） */
  flag?: string
  /** 左侧头像图 URL（圆形象素，介于 flag 与 icon 之间，可选） */
  avatar?: string
  /** 名称后的弱化说明小字（行内等宽，如币种 ISO 代号）；纯展示，不参与搜索匹配 */
  meta?: string
  /** 视觉弱化（置灰提示，如「该地区暂无数据」）；纯视觉标记，不挡选择 */
  dimmed?: boolean
}

export interface HlTableColumn {
  key: string
  label: string
  width?: string
  /** 数字列默认右对齐并使用等宽数字。 */
  numeric?: boolean
}

export interface HlTabItem {
  key: string
  label: string
  /** 当前版本新增或内含新模块（统一显示 NEW 胶囊，点击后消费） */
  isNew?: boolean
  /** 悬停提示文案 */
  newHint?: string
  /** 点击页签时把对应 NEW 记为已看 */
  markNew?: () => void
}

export interface HlSideNavItem {
  label: string
  /** 路由路径；激活判定 = route.path.startsWith(to) */
  to: string
  /** ui/icons.ts 认可清单图标名 */
  icon?: IconName
  /** 产品导览锚点（ProductTour 聚光定位用，如 "sb-proxies"）；缺省按 to 派生 */
  tour?: string
  /** 条目右上角红点（如「我」有新版本可用）；状态提示用，非计数 */
  dot?: boolean
  /** 红点的悬停说明（缺省无 tooltip） */
  dotTitle?: string
}

export interface HlSideNavGroup {
  /** 分组标题：一级可点击条目（默认收拢，点击展开/收起该组子项） */
  label?: string
  /** 分组图标（ui/icons.ts 认可清单） */
  icon?: IconName
  items: HlSideNavItem[]
}

export interface SidebarUpdateState {
  mode: 'downloading' | 'ready'
  percent: number
  label: string
  sublabel?: string
  title: string
}
