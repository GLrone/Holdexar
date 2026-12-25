import type { SteamEventItem } from '@/api/client'

const beijing = new Intl.DateTimeFormat('sv-SE', { timeZone: 'Asia/Shanghai', dateStyle: 'short', timeStyle: 'short' })
const pacific = new Intl.DateTimeFormat('sv-SE', { timeZone: 'America/Los_Angeles', dateStyle: 'short', timeStyle: 'short' })

function eventDate(ms: number, locale: string, withTime = false): string {
  const text = (locale === 'zh-CN' ? beijing : pacific).format(ms)
  return withTime ? text : text.slice(0, 10)
}

export function displayRangeIso(e: SteamEventItem, locale: string, withTime = false) {
  return {
    start: eventDate(e.startTs * 1000, locale, withTime),
    end: eventDate(e.endTs * 1000, locale, withTime),
  }
}

export function eventDaysUntil(ts: number, nowMs: number, locale: string): number {
  return (Date.parse(eventDate(ts * 1000, locale)) - Date.parse(eventDate(nowMs, locale))) / 86_400_000
}

function countdown(event: SteamEventItem, now: number) {
  const ending = event.startTs <= now
  const left = (ending ? event.endTs : event.startTs) - now
  const pad = (n: number) => String(Math.floor(n)).padStart(2, '0')
  return {
    event,
    ending,
    labelKey: ending ? 'steamEvents.countdown.endLabel' : 'steamEvents.countdown.label',
    days: Math.floor(left / 86_400),
    hours: pad((left % 86_400) / 3600),
    minutes: pad((left % 3600) / 60),
    seconds: pad(left % 60),
  } as const
}

// 按接口给出的起止时刻逐秒切换，页面跨过开场或截止时无需重新请求。
export function eventCalendar(events: SteamEventItem[], nowMs: number) {
  const now = Math.floor(nowMs / 1000)
  const live = events
    .filter((e) => e.startTs <= now && now < e.endTs)
    .sort((a, b) => a.endTs - b.endTs)
    .map((e) => countdown(e, now))
  const upcoming = events.filter((e) => e.startTs > now)
  const recentEnded = events
    .filter((e) => e.endTs <= now && e.endTs >= now - 90 * 86_400)
    .sort((a, b) => b.endTs - a.endTs)
    .slice(0, 6)
  const hero = live[0] ?? (upcoming[0] ? countdown(upcoming[0], now) : null)
  return { hero, live, upcoming: live.length ? upcoming : upcoming.slice(1), recentEnded }
}
