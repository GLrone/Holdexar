/**
 * 赞助者与支持渠道清单（单一事实源，排名不分先后）。
 *
 * 新增赞助者只需在 SPONSORS 追加条目；新增收款码/平台链接只需在 SUPPORT_LINKS 追加条目。
 */

export interface SponsorEntry {
  /** 赞助者显示名称 */
  name: string
  /** 可选留言或备注 */
  note?: string
  /** 可选个人主页/GitHub 链接 */
  url?: string
  /** 可选日期标签（如 2026-12） */
  since?: string
}

export interface SupportChannel {
  /** 渠道唯一标识 */
  id: string
  /** 渠道标题 */
  label: string
  /** 可选跳转链接（如爱发电、GitHub Sponsors） */
  url?: string
  /** 可选静态二维码图片路径（放置于 /assets/） */
  qrImage?: string
  /** 可选简短说明 */
  note?: string
}

/** 排名不分先后 */
export const SPONSORS: SponsorEntry[] = []

/** 可选赞助/收款渠道（留空时页面展示开源支持与社区交流入口） */
export const SUPPORT_CHANNELS: SupportChannel[] = []
