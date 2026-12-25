/** API 客户端：统一请求封装 + 各资源 API。 */

import type { MessageKey } from '@/locales'

const BASE = '/api/v1'

export class ApiError extends Error {
  status: number
  /** 服务端错误码与随错附带的本机验证页地址，缺省为空串。 */
  code = ''
  captchaUrl = ''
  constructor(status: number, message: string) {
    super(message)
    this.status = status
  }
}

/** 将接口错误 detail 拍平为人可读文本。
 *  422 校验失败的 detail 是对象数组（{loc, msg, type}），直接 String()
 *  会渲染成 "[object Object]"——错误提示要能一眼看懂（如「flag: String
 *  should match pattern ...」）。 */
function formatApiDetail(detail: unknown): string {
  if (typeof detail === 'string') return detail
  if (Array.isArray(detail)) {
    const parts = detail
      .map((d) => {
        if (typeof d === 'string') return d
        if (d && typeof d === 'object') {
          const item = d as { loc?: unknown[]; msg?: string }
          // loc 首段是来源（query/body/path），去掉只留参数名
          const loc = Array.isArray(item.loc) ? item.loc.slice(1).join('.') : ''
          return [loc, item.msg ?? ''].filter(Boolean).join(': ')
        }
        return String(d)
      })
      .filter(Boolean)
    return parts.join('; ') || `HTTP ${detail.length}`
  }
  if (detail && typeof detail === 'object') return JSON.stringify(detail)
  return String(detail)
}

// ─── GET 时间窗缓存 + inflight 去重 ──────────────────────
// 各视图 onMounted 无条件重拉是板块切换延迟的主因之一；这里在唯一请求
// 出口收口：切换往返（< TTL）直接复用上次响应，并发同 URL 共享同一请求。

const DEFAULT_REQUEST_TIMEOUT_MS = 30_000
const GET_CACHE_TTL = 60_000
const GET_CACHE_MAX = 128
/** Map 插入序即 LRU 序：命中时摘下重插，超限淘汰最老一条 */
const getCache = new Map<string, { data: unknown; ts: number }>()
const inflightGets = new Map<string, Promise<unknown>>()
let sessionBootstrapPromise: Promise<void> | null = null

/** 本地会话自举与首屏设置预热：跨启动挂点幂等去重，200 时直接回填 GET 缓存避免重复请求 /settings。 */
export function ensureSessionOnce(): Promise<void> {
  if (sessionBootstrapPromise) return sessionBootstrapPromise
  sessionBootstrapPromise = (async () => {
    try {
      const signal = typeof AbortSignal !== 'undefined' && typeof AbortSignal.timeout === 'function'
        ? AbortSignal.timeout(DEFAULT_REQUEST_TIMEOUT_MS)
        : undefined
      const probe = await fetch(`${BASE}/settings`, { credentials: 'same-origin', signal })
      if (probe.ok) {
        try {
          const data = await probe.json()
          getCache.delete('/settings')
          getCache.set('/settings', { data, ts: Date.now() })
        } catch {
          /* 忽略解析失败：后续按常规 GET 拉取 */
        }
        return
      }
      if (probe.status === 401) {
        await fetch(`${BASE}/session/dev`, { credentials: 'same-origin', signal })
      }
    } catch {
      /* 网络未就绪：后续请求各自处理 */
    }
  })()
  return sessionBootstrapPromise
}

/** 实时性敏感端点（轮询/进度/状态）：响应每次都可能变，不进时间窗缓存。
 * 匹配按路径段精确前缀（'/account' 不误伤 '/accounts'）。新增轮询端点
 * 要么登记在这里，要么调用 request 时显式传 { noCache: true }。 */
const NO_CACHE_PATHS = [
  '/account', // 顶栏每分钟轮转（在线状态/游戏中）
  '/accounts',
  '/owned-library',
  '/ownership',
  '/family',
  '/bills/imports',
  '/bills/sync', // 账单同步进行中的快照轮询
  '/crawl/active', // 任务状态（页内刷新）
  '/crawl/cycles',
  '/crawl/jobs',
  '/crawl/queue-specs', // 下轮队列组成（开关切换后重拉要立即可见）
  '/system/logs', // 用户点「刷新」要看新日志
  '/system/update-progress', // 更新下载进度 800ms 轮询
  '/system/update-pending',
  '/proxies/clash/install/progress',
  '/proxies/clash/test', // 检测进度轮询（/proxies/clash/test/progress 由前缀规则覆盖）
  '/achievements/sync', // 成就同步进行中的快照轮询
  // Epic 卡片：新鲜度由后端快照缓存管理（过期即回旧数据 + 后台刷新），
  // 前端再叠 60s 时间窗会把 stale→fresh 的覆盖整个吞掉（轮询永远读旧响应）
  '/metadata/epic/offers',
  '/metadata/hb/offers',
  '/metadata/steam/offers', // Steam 喜加一：10min 轮询，赠送结束要立即消失
  '/notifications/facts', // 内容链事实通知 60s 轮询（增量游标语义）
]

function isNoCachePath(path: string): boolean {
  return NO_CACHE_PATHS.some((p) => path === p || path.startsWith(`${p}?`) || path.startsWith(`${p}/`))
}

/** 精确失效：只清匹配 prefix 的时间窗条目（路径段前缀，与 NO_CACHE_PATHS 同规则）。
 * 后台价格周期完成后由 SSE 触发——此时该拉新数据，但没有写操作可用来全量清。 */
export function invalidateGetCache(prefix: string): void {
  for (const key of [...getCache.keys()]) {
    if (key === prefix || key.startsWith(`${prefix}?`) || key.startsWith(`${prefix}/`)) {
      getCache.delete(key)
    }
  }
}

// 401 退解锁页的一次性闸（见 request 内注释）
let redirectingToUnlock = false

export async function request<T>(
  method: string,
  path: string,
  body?: unknown,
  opts?: { noCache?: boolean; rawBody?: BodyInit; contentType?: string; timeoutMs?: number; signal?: AbortSignal },
): Promise<T> {
  if (sessionBootstrapPromise && !path.startsWith('/session/')) await sessionBootstrapPromise
  const cacheable = method === 'GET' && !opts?.noCache && !isNoCachePath(path)
  if (cacheable) {
    const hit = getCache.get(path)
    if (hit && Date.now() - hit.ts < GET_CACHE_TTL) {
      getCache.delete(path)
      getCache.set(path, hit)
      return hit.data as T
    }
    const running = inflightGets.get(path)
    if (running) return running as Promise<T>
  }

  const promise = (async (): Promise<T> => {
    const timeoutMs = opts?.timeoutMs ?? DEFAULT_REQUEST_TIMEOUT_MS
    const timeoutSig =
      timeoutMs > 0 && typeof AbortSignal !== 'undefined' && typeof AbortSignal.timeout === 'function'
        ? AbortSignal.timeout(timeoutMs)
        : undefined
    const signal =
      opts?.signal && timeoutSig && typeof AbortSignal.any === 'function'
        ? AbortSignal.any([opts.signal, timeoutSig])
        : (opts?.signal ?? timeoutSig)

    let response: Response
    try {
      response = await fetch(`${BASE}${path}`, {
        method,
        // 本地会话以 HttpOnly Cookie 承载，同源请求必须显式带上
        credentials: 'same-origin',
        headers: opts?.rawBody instanceof FormData ? undefined : opts?.rawBody !== undefined
          ? { 'Content-Type': opts.contentType ?? 'application/octet-stream' }
          : body !== undefined ? { 'Content-Type': 'application/json' } : undefined,
        body: opts?.rawBody ?? (body !== undefined ? JSON.stringify(body) : undefined),
        signal,
      })
    } catch (e) {
      if (e instanceof DOMException && e.name === 'TimeoutError') {
        throw new ApiError(408, 'Request timed out')
      }
      throw e
    }
    if (!response.ok) {
      let detail = `HTTP ${response.status}`
      let extra: { code?: unknown; captchaUrl?: unknown } = {}
      try {
        const data = await response.json()
        if (data?.detail) detail = formatApiDetail(data.detail)
        extra = data
      } catch {
        /* 忽略解析失败 */
      }
      // 局域网模式会话失效时退到解锁页；桌面/开发态 bootstrap 先行不会命中。
      // 一次页面生命周期只导航一次：启动风暴里并发的多个 401 各自 assign
      // 会排队重复导航，竞态下浏览器可能落在空白页。
      if (
        response.status === 401 &&
        !path.startsWith('/session/') &&
        window.location.pathname !== '/unlock' &&
        !redirectingToUnlock
      ) {
        redirectingToUnlock = true
        const next = window.location.pathname + window.location.search + (window.location.hash || '')
        const unlockUrl = next && next !== '/' && next !== '/unlock'
          ? `/unlock?next=${encodeURIComponent(next)}`
          : '/unlock'
        window.location.assign(unlockUrl)
      }
      const error = new ApiError(response.status, detail)
      if (typeof extra.code === 'string') error.code = extra.code
      if (typeof extra.captchaUrl === 'string') error.captchaUrl = extra.captchaUrl
      throw error
    }
    if (response.status === 204) return undefined as T
    return (await response.json()) as T
  })()

  if (cacheable) {
    inflightGets.set(path, promise)
    promise.then(
      (data) => {
        inflightGets.delete(path)
        getCache.delete(path)
        getCache.set(path, { data, ts: Date.now() })
        if (getCache.size > GET_CACHE_MAX) {
          const oldest = getCache.keys().next().value
          if (oldest !== undefined) getCache.delete(oldest)
        }
      },
      () => {
        // 失败不缓存，只摘 inflight 让下次重试
        inflightGets.delete(path)
      },
    )
  } else if (method !== 'GET') {
    // 写操作成功后全量失效：保守侧宁可多拉一次，不给页面留旧数据
    promise.then(() => getCache.clear(), () => {})
  }
  return promise
}

// ─── 类型 ────────────────────────────────────────────────

export const accentColors = ['blue', 'jade', 'violet', 'rose'] as const
export type AccentColor = typeof accentColors[number]

export interface SettingsPayload {
  theme: 'dark' | 'light'
  accent: AccentColor
  account: {
    steam_id: string
    steam_api_key: string
    has_api_key: boolean
  }
  /** 新手教程完成标志：false = 首次启动（自动弹教程） */
  onboarding_done: boolean
  /** 自动价格链总开关：false = 定时爬价与失败修复停转，只留手动爬取 */
  auto_price: boolean
  /** 每日自动备份开关：false = 只留手动备份（启动补备同闸） */
  backup_auto: boolean
  /** 已主动提示过的版本号：启动告知按「一次一版本」去重的锚点 */
  update_notified: string
  /** 用户跳过的版本号：气泡/自动提示不再出现该版本（手动检查不受限） */
  update_skipped: string
  /** 新版本提示总开关：false = 有新版也不弹窗/不亮红点（只留手动检查） */
  update_notify: boolean
  /** 静默自动更新：true = 检测到新版本后台自动下载校验，不打扰，下次启动换装 */
  update_auto: boolean
  /** 接收测试版更新：true = 同时检查测试版通道，稳定版高于测试版时自动切回稳定版 */
  update_beta?: boolean
  /** 直连模式加速器建议弹窗已看过：false = 首次使用直连（自动弹一次） */
  direct_notice_seen: boolean
  /** 侧边栏分组常驻展开：true = 全部分类一直展开不再收拢，false = 按分类收拢 */
  sidebar_expand_all: boolean
  /** 新版本功能角标开关：true = 侧边栏与新增功能标题旁显示 NEW 标记 */
  show_new_badges?: boolean
  /** 局域网访问模式状态；密码原文永不回显，设置走 update 的 lan_access.password */
  lan_access: {
    enabled: boolean
    /** 环境变量强制开启：界面开关与密码均不可改 */
    env_forced: boolean
    /** 是否已设置访问密码（密码原文不回显到界面） */
    has_password: boolean
    password_source?: 'user' | 'env' | 'none'
    /** 监听范围：loopback 仅本机（默认）/ lan 局域网开放（绑全部网卡） */
    bind_scope: 'loopback' | 'lan'
    /** 环境变量显式指定监听地址：监听范围不可改 */
    env_host_forced?: boolean
    tls_mode?: 'self_signed' | 'custom'
    tls_fingerprint?: string
  }
  capabilities?: {
    self_update: boolean
  }
}

// ─── regions（区服元数据单一来源：服务端下发，前端零硬编码）───

export interface RegionInfo {
  code: string
  name: string
  currency: string
  enabled: boolean
  sort: number
}

export const regionsApi = {
  list: () => request<{ regions: RegionInfo[]; ownedRegions: string[] | null }>(
    'GET',
    '/regions',
  ),
  setEnabled: (enabled: string[] | null) =>
    request<{ regions: RegionInfo[] }>('PUT', '/regions/enabled', { enabled }),
  // 已购游戏抓取区：null = 跟随启用集；否则为自定义子集
  setOwned: (regions: string[] | null) =>
    request<{ ownedRegions: string[] | null }>('PUT', '/regions/owned', { regions }),
}

// ─── settings ────────────────────────────────────────────

/** 内容源自动刷新节奏：时刻（HH:MM）+ 间隔天数（1=每天，上限 30） */
export interface ContentSchedule {
  time: string
  days: number
}

export interface FetchSettingsPayload {
  /** Epic 免费游戏：每日核对 + 首页卡片 */
  epic_free: boolean
  /** Humble Choice 当月包核对 */
  hb_choice: boolean
  fanatical: boolean
  gmg: boolean
  /** Steam 榜单四板（热销/特惠/新品/即将推出） */
  boards: boolean
  /** 第三方档案进包计数 */
  bundle_counts: boolean
  /** 汇率每日自动更新 */
  fx_auto: boolean
  /** 汇率历史缺口修复 */
  fx_history: boolean
  /** 价格刷新网格步长（小时，1..72，默认 6） */
  price_interval_hours: number
  /** 目录层随价格更新：True = 每轮价格更新带上未关注的目录游戏；下一轮生效 */
  catalog_refresh: boolean
  /** 任务队列逐段开关（欠账补抓随轮）：下一轮组队生效 */
  queue_missing: boolean
  /** 任务队列逐段开关（关注与监控随轮）：下一轮组队生效 */
  queue_pool: boolean
  /** 任务队列逐段开关（折扣榜单随轮，关闭目录层时生效）：下一轮组队生效 */
  queue_discounts: boolean
  /** HB 月包自动刷新节奏（默认每天 02:30） */
  hb_schedule: ContentSchedule
  /** Epic 喜加一自动刷新节奏（默认每天 23:05） */
  epic_schedule: ContentSchedule
}

export interface LocalSteamAccountCandidate {
  steam_id: string
  persona_name: string
}

/** 下轮预期队列组成：段名 = missing/pool/discounts/catalog/specials；
 *  kind 为通道/段身份标签（missing/specials_backfill/discounts），scope 段无 kind */
export interface QueueSpecsPayload {
  specs: { name: string; kind?: string | null }[]
}

export const settingsApi = {
  get: () => request<SettingsPayload>('GET', '/settings'),
  getLocalSteamAccounts: () =>
    request<{ accounts: LocalSteamAccountCandidate[] }>('GET', '/settings/steam-local-accounts'),
  importLocalSteamAccount: (steamId: string) =>
    request<LocalSteamAccountCandidate>('POST', '/settings/steam-local-accounts/import', {
      steam_id: steamId,
    }),
  update: (payload: {
    theme?: 'dark' | 'light'
    accent?: AccentColor
    account?: { steam_id?: string; steam_api_key?: string }
    onboarding_done?: boolean
    auto_price?: boolean
    /** 每日自动备份开关 */
    backup_auto?: boolean
    /** 记录已主动提示过的版本号（启动告知去重用） */
    update_notified?: string
    /** 跳过此版本（严格等值匹配：跳过 A 不拦 A 之后的 B） */
    update_skipped?: string
    /** 新版本提示总开关 */
    update_notify?: boolean
    /** 静默自动更新开关 */
    update_auto?: boolean
    /** 接收测试版更新开关 */
    update_beta?: boolean
    /** 直连模式加速器建议弹窗已看过 */
    direct_notice_seen?: boolean
    /** 侧边栏分组常驻展开 */
    sidebar_expand_all?: boolean
    /** 新版本功能角标开关 */
    show_new_badges?: boolean
    /** 局域网访问开关/访问密码/监听范围（密码≥8 位；空串清密码；改/清即吊销旧解锁会话，无需旧密码） */
    lan_access?: { enabled?: boolean; password?: string; bind_scope?: 'loopback' | 'lan' }
  }) => request<SettingsPayload>('PUT', '/settings', payload),
  getFetch: () => request<FetchSettingsPayload>('GET', '/settings/fetch'),
  updateFetch: (payload: Partial<FetchSettingsPayload>) =>
    request<FetchSettingsPayload>('PUT', '/settings/fetch', payload),
}

// ─── 局域网访问解锁 ──────────────────────────────────────

/** 局域网找回登录状态（Steam 官方登录流程的状态机投影，无凭据字段） */
export interface RecoveryLoginState {
  state: 'idle' | 'signing' | 'awaiting_code' | 'awaiting_confirmation' | 'finalizing' | 'done' | 'failed'
  message: string
  error: string
  /** 'email' = 邮箱码；'totp' = 手机令牌码 */
  code_hint: '' | 'email' | 'totp'
  code_available: boolean
  started_at: string
  updated_at: string
}

/** 局域网访问解锁：访问密码换会话 Cookie（局域网模式关闭时后端 404） */
export async function unlockAccess(password: string): Promise<{ ok: boolean }> {
  return request<{ ok: boolean }>('POST', '/session/unlock', { password }, { noCache: true })
}

/** 退出当前局域网解锁会话（清除会话 Cookie） */
export async function logoutAccess(): Promise<void> {
  return request<void>('POST', '/session/logout', undefined, { noCache: true })
}

// ─── 忘记密码找回：Steam 官方登录验证号主身份（锁定态公开通道）──────────

export async function recoveryStart(
  account: string,
  password: string,
): Promise<{ ok: boolean; state?: RecoveryLoginState; error?: string; attempt_token?: string }> {
  return request('POST', '/session/recovery/login/start', { account, password }, { noCache: true })
}

export async function recoverySubmitCode(
  code: string,
  token: string,
): Promise<{ ok: boolean; no_session?: boolean; state?: RecoveryLoginState; error?: string }> {
  return request('POST', '/session/recovery/login/code', { code, token }, { noCache: true })
}

export async function recoveryStatus(token = ''): Promise<RecoveryLoginState> {
  const query = token ? `?t=${encodeURIComponent(token)}` : ''
  return request('GET', `/session/recovery/login/status${query}`, undefined, { noCache: true })
}

export async function recoveryCancel(token: string): Promise<{ ok: boolean }> {
  return request('POST', '/session/recovery/cancel', { token }, { noCache: true })
}

export async function recoveryComplete(token: string): Promise<{ ok: boolean; error?: string }> {
  return request('POST', '/session/recovery/complete', { token }, { noCache: true })
}

// ─── account（Steam 账户绑定 / 钱包余额）────────────────────

export interface WalletSnapshot {
  balance: number
  balance_display: string
  currency_code: string
  currency_symbol: string
  currency_id: number
  region_code: string
  country_code: string
  /** 最近一次尝试时刻（成功失败都写） */
  checked_at: string | null
  /** 上次成功获取余额的时刻（失败改写时保留；显示层缓存窗判定用） */
  ok_at?: string | null
  check_ok: boolean
  error: string
}

export interface AccountProfile {
  persona_name: string
  avatar_url: string
  steam_id: string
  fetched_at: string | null
}

/** 多账号列表行（绑定顺序，第一个即主账号；不含 Cookie 明文） */
export interface SteamAccountItem {
  steam_id: string
  friend_code: string
  persona_name: string
  avatar_url: string
  is_active: boolean
  is_primary: boolean
  bound_at: string | null
  wallet: WalletSnapshot | null
  wallet_error: string
  /** 登录态是否已过期（访问令牌到期且未能自动续期；has_cookie 仍为真） */
  session_expired: boolean
  /** 访问令牌到期时刻（北京时间 ISO；null = 无法判定） */
  session_expires_at: string | null
  /** 是否留有自动续期凭据（登录时勾选「记住我」才有） */
  session_has_refresh: boolean
  wishlist_count: number
  game_count: number
  bills_synced_at: string | null
  /** 30 分钟窗口内已用激活次数（后端进程计数） */
  redeem_used: number
  /** Steam 真实在线状态（每分钟轮转刷新） */
  is_online: boolean
  /** 正在玩的游戏名（在线且非空 = 游戏中） */
  in_game: string
}

export interface AccountStatus {
  has_cookie: boolean
  cookie_steam_id: string
  bound_steam_id: string
  mismatch: boolean
  profile: AccountProfile | null
  wallet: WalletSnapshot | null
  /** 最近一次同步的错误（空串 = 正常）*/
  sync_error?: string
  /** 换绑一致性提示（如 SteamID 不匹配警告）*/
  message?: string
  /** 多账号列表（active 的钱包在顶层 wallet；这里每个账号各自的钱包） */
  accounts: SteamAccountItem[]
  /** 主账号 SteamID64（第一个绑定的） */
  primary_steam_id: string
  /** 登录态：has_cookie 只表示"绑过"，能否继续用看下面三项 */
  session_expired: boolean
  session_expires_at: string | null
  session_has_refresh: boolean
  /** 当前账号 Steam 真实在线状态（顶栏头像 dot 数据源） */
  is_online: boolean
  /** 当前账号正在玩的游戏名 */
  in_game: string
}

export const accountApi = {
  status: () => request<AccountStatus>('GET', '/account'),
  bindCookies: (cookies: string) =>
    request<AccountStatus>('PUT', '/account/cookies', { cookies }),
  setActive: (steamId: string) =>
    request<AccountStatus>('PUT', '/account/active', { steam_id: steamId }),
  removeAccount: (steamId: string) =>
    request<AccountStatus>('DELETE', `/account/cookies/${steamId}`),
  /** 解绑全部账号（清账号表；手填 SteamID64 / API Key 不动） */
  unbind: () => request<AccountStatus>('DELETE', '/account/cookies'),
  sync: () => request<AccountStatus>('POST', '/account/sync'),
  /** 按账号聚合刷新：钱包+资料同步完成在响应内；queued 是后台受理标记，
   *  完成与否要靠随后的账号快照重拉（GET /account）确认。400=steamid 非数字，404=账号不存在 */
  refreshAccount: (steamId: string) =>
    request<AccountRefreshResult>('POST', `/account/steam_id/${steamId}/refresh`),
}

/** 按账号聚合刷新响应（受理式：wallet 即时结果 + queued 后台受理标记） */
export interface AccountRefreshResult {
  ok: boolean
  steamId: string
  wallet: { ok: boolean; wallet: WalletSnapshot }
  /** 后台受理的同步项（wishlist / family / bills） */
  queued: string[]
}

/** 应用内账号密码登录的会话状态快照（后端状态机，见 /account/login/*） */
export interface LoginSessionState {
  state:
    | 'idle'
    | 'signing'
    | 'awaiting_code'
    | 'awaiting_confirmation'
    | 'finalizing'
    | 'done'
    | 'failed'
  message: string
  error: string
  /** awaiting_code 时的验证码来源提示：email = 邮箱验证码，totp = 手机令牌 */
  code_hint: '' | 'email' | 'totp'
  /** 会话是否具备可输码形态（等待确认态下可切换为输码） */
  code_available?: boolean
  started_at: string
  updated_at: string
}

export const accountLoginApi = {
  /** 发起登录；后端 409 = 已有登录进行中（busy） */
  start: (accountName: string, password: string) =>
    request<{ ok: true; state: LoginSessionState } | { ok: false; busy?: boolean; state?: LoginSessionState; error?: string }>(
      'POST',
      '/account/login/start',
      { account_name: accountName, password },
    ),
  status: () => request<LoginSessionState>('GET', '/account/login/status', undefined, { noCache: true }),
  code: (code: string) =>
    request<{ ok: boolean; state: LoginSessionState; error?: string }>(
      'POST',
      '/account/login/code',
      { code },
    ),
  cancel: () => request<{ ok: boolean; state: LoginSessionState }>('POST', '/account/login/cancel'),
}

// ─── family（Steam 家庭组发现 / 成员管理）─────────────────

export interface FamilyResolveResult {
  steamid: string
  kind: 'friend_code' | 'steamid64' | 'vanity'
  personaName: string
  avatarUrl: string
}

export interface FamilyMemberItem {
  steamid: string
  role: string
  personaName: string
  avatarUrl: string
  /** 成员来源：steam=家庭组同步镜像；manual=用户手动添加 */
  origin: 'steam' | 'manual'
  /** 服务端判定的地区（手动 > 钱包结算区 > 资料国家）；null = 未设置 */
  region: string | null
  regionSource: 'manual' | 'wallet' | 'profile' | null
}

/** 一个绑定账号的家庭组记录（家庭组跟随该账号的 Cookie 发现） */
export interface FamilyGroupStatus {
  steamid: string
  accountName: string
  /** 是否同步过家庭组（false = 尚无快照行） */
  synced: boolean
  /** true=已加入 / false=确认未加入 / null=未同步 */
  joined: boolean | null
  familyName: string | null
  familyGroupid: string | null
  updatedAt: string | null
  lastError: string | null
  members: FamilyMemberItem[]
}

export interface FamilySyncResultItem {
  steamid: string
  joined: boolean
  familyName?: string
  memberCount?: number
  error?: string
}

export interface FamilyStatus {
  bound: boolean
  primarySteamid: string
  steamid?: string
  memberDetailsPending?: boolean
  /** 各已加入组成员按 steamid 去重的并集（赠礼等跨组消费方直接取用） */
  members: FamilyMemberItem[]
  groups: FamilyGroupStatus[]
  joined?: boolean
  message?: string
  lastError?: string | null
  /** 主账号钱包结算区（兼容字段；成员地区以 members[].region 为准） */
  walletRegion?: string | null
  /** 成员手动选择的地区（持久化恢复现场） */
  memberRegions?: Record<string, string>
}

// ─── family/library（家庭共享库聚合：GetSharedLibraryApps + 成员已购/游玩）───

export interface FamilyLibMember {
  steamid: string
  role: string
  personaName: string
  avatarUrl: string
  ownedCount: number
}

export interface FamilyLibGame {
  appid: number
  name: string | null
  headerImage: string | null
  releaseDate: string | null
  tags: GameTag[]
  cnPriceFen: number | null
  originalPriceFen: number | null
  discount: number
  owners: string[]
  ownerCount: number
  presence: number
  excluded: boolean
  inSharedLib: boolean
  /** 入库时间（rt_time_acquired，秒）——热力图/增长趋势/购买动态口径 */
  timeAcquired: number
  /** 最近入库者（owner_steamids.at(-1)，购买动态的购买者） */
  buyer: string | null
  playtimeMinutes: number
  lastPlayed: number
}

export interface FamilyMemberPlayEntry {
  appid: number
  minutes: number
  minutes2w: number
  last: number
}

export interface FamilyLibraryPayload {
  familyGroupid: string
  familyName: string | null
  members: FamilyLibMember[]
  games: FamilyLibGame[]
  memberPlay: Record<string, FamilyMemberPlayEntry[]>
  sharedCount: number
  /** 快照兜底数据（实时聚合失败/冷启动首开时为 true，游玩明细缺失） */
  fromSnapshot?: boolean
}

export interface FamilyWishlistItem {
  appid: number
  name: string | null
  headerImage: string | null
  tags: GameTag[]
  releaseDate: string | null
  cnPriceFen: number | null
  discount: number
  wantCount: number
  members: string[]
  addedAt: string | null
}

export interface FamilyWishlistPayload {
  fallback: boolean
  familyName: string | null
  memberIds: string[]
  items: FamilyWishlistItem[]
}

export const familyApi = {
  bind: (input: string) =>
    request<FamilyResolveResult & { message: string }>('POST', '/family/bind', { input }),
  resolve: (input: string) =>
    request<FamilyResolveResult>('GET', `/family/resolve${toQuery({ input })}`),
  sync: (steamId?: string) =>
    request<{ results: FamilySyncResultItem[]; synced: number; joined: number; failed: number }>(
      'POST',
      `/family/sync${toQuery(steamId ? { steam_id: steamId } : {})}`,
    ),
  status: (signal?: AbortSignal) => request<FamilyStatus>('GET', '/family/status', undefined, { signal }),
  /** 手动添加家庭成员（manual 条目落家庭组账）；groupSteamid 缺省 = 主账号组 */
  addMember: (steamid: string, personaName = '', avatarUrl = '', groupSteamid?: string) =>
    request<{ ok: boolean }>('POST', '/family/members', {
      steamid,
      personaName,
      avatarUrl,
      groupSteamid: groupSteamid || null,
    }),
  /** 移除家庭成员：manual 删条目；steam 来源落持久排除标记（同步不复活） */
  removeMember: (steamid: string, groupSteamid?: string) =>
    request<{ ok: boolean; removed: boolean }>(
      'DELETE',
      `/family/members/${steamid}${toQuery(groupSteamid ? { group_steamid: groupSteamid } : {})}`,
    ),
  saveMemberRegions: (regions: Record<string, string>) =>
    request<{ ok: boolean; memberRegions: Record<string, string> }>(
      'PUT',
      '/family/member-regions',
      { regions },
    ),
  library: (steamId?: string) =>
    request<FamilyLibraryPayload>(
      'GET',
      `/family/library${toQuery(steamId ? { steam_id: steamId } : {})}`,
    ),
  refreshLibrary: (steamId?: string) =>
    request<FamilyLibraryPayload>(
      'POST',
      `/family/library/refresh${toQuery(steamId ? { steam_id: steamId } : {})}`,
    ),
  wishlist: (steamId?: string) =>
    request<FamilyWishlistPayload>(
      'GET',
      `/family/wishlist${toQuery(steamId ? { steam_id: steamId } : {})}`,
    ),
}

// ─── games ───────────────────────────────────────────────

/** 覆盖（活表尝试状态口径）：每个游戏×区的最近一次抓取结果，与触发方
    无关（自动轮/手动/补抓写同一处）。成功观察 = 拿到 Steam 明确答复
    （含 locked / 无购买选项）；failed = 传输类失败（旧价保留展示）。 */
export interface PriceCoverage {
  /** 分母：用户启用区服数 */
  expectedUnits: number
  /** 成功观察区数（含 locked / no_options） */
  success: number
  /** 本次失败区数（传输类） */
  failed: number
  /** 应抓但尚无尝试记录的区数 */
  notAttempted: number
  coverage: number | null
  /** 区级问题明细（大写区码 → 尝试态），只含非成功区：
      failed 带 lastSuccessAt（「展示的是 X 时刻的数据」） */
  regions?: Record<
    string,
    { outcome: 'failed' | 'notAttempted'; answer: string | null; lastSuccessAt: string | null }
  >
}

/** 价格数据状态。观察时间/新鲜度是**价格**维度，与 updatedAt（实体更新时间）不同源 */
export interface PriceData {
  /** 启用地区中最旧的成功观察时刻 */
  observedAt: string | null
  /** 距现在的时长（小时） */
  ageHours: number | null
  /** fresh <6h / lagging <12h / stale ≥12h（对象级，不按地区分档） */
  freshness: 'fresh' | 'lagging' | 'stale' | null
  /** null = 不属本轮期望集（无 Cycle 归属，不冒充 100%） */
  coverage: PriceCoverage | null
  regions?: Record<string, {
    status: string
    outcome: 'success' | 'failed' | 'notAttempted'
    answer: string | null
    lastSuccessAt: string | null
    lastAttemptAt: string | null
    ageHours: number | null
    freshness: 'fresh' | 'lagging' | 'stale' | null
    pending: boolean
    needsUpdate: boolean
  }>
}

/** 捆绑包价格数据状态：与 PriceData 同口径（观察时刻/新鲜度分档），无
    coverage——捆绑包不属价格刷新 Cycle 的期望集 */
export type BundlePriceData = Omit<PriceData, 'coverage'>

/** 游戏热门用户标签（Steam 玩家自定义标签；数组顺序即票重降序 = 热门程度，
    至少一个语言对照到名字的冷门标签不会下发；name=中文名 nameEn=英文名） */
export interface GameTag {
  tagid: number
  name: string
  nameEn?: string | null
}

export interface GameListItem {
  appid: number
  boardRank?: number
  name: string
  /** 中文展示名（后端已优先此值，name 即中文名兜底；null=未采集） */
  nameCn?: string | null
  nameEn: string | null
  /** 史低五态：unknown/recorded_low/confirmed_low/not_low；null=尚未重算（无证据不标新史低） */
  historyLowState?: string | null
  discount: number
  discountLabel: string
  /** 国区折扣截止（Unix 秒；null=无折扣/未带促销元数据） */
  discountEndsAt?: number | null
  positiveRate: number | null
  reviewCount: number
  releaseDate: string
  /** 国区折后现价分（历史名沿用：base=当前基础报价，非原价） */
  basePriceFen: number | null
  lowestPriceFen: number | null
  savingsFen: number
  headerImage: string
  /** 区服键控价格矩阵：{"CN": [formatted, cnyFen, cents, discountPct], ...}，只含有价区 */
  priceMatrix: Record<string, [string, number, number, number, boolean?]>
  /** 爬过但未抓到价格的区（大写码，missing/blocked）——黄框「待更新」依据 */
  unavailableRegions?: string[]
  hlFlag: number
  /** 0=无 1=永降 2=永涨（国区原价最近一次调价方向） */
  ppFlag: number
  /** 最近一次原价跳变时刻（ISO）；永降/永涨徽章 14 天时效判据 */
  ppChangedAt: string | null
  /** 库内最近变动时间（ISO，updated_at）；降价动态 feed 排序键 */
  updatedAt: string | null
  /** 价格数据状态（列表接口下发；详情接口不带） */
  priceData?: PriceData | null
  familySharing: boolean
  tradingCards: boolean
  xgpTier: string | null
  isHb: boolean
  isEpic: boolean
  epicDate: string | null
  hbData: string | null
  /** 第三方渠道 bundle 计数（Barter.vg 档案；null = 未拉取，不展示） */
  bundleCount: number | null
  /** 下架监控：非空 = 已判定下架（ISO）；null = 在售 */
  removedAt: string | null
  /** 仅展示导入数据：true = 来自 HTML/Excel 报告导入，不参与监控与自动刷新 */
  isImported?: boolean
  /** 导入来源文件名（仅导入数据返回） */
  importedSource?: string
  /** 导入时间（ISO，仅导入数据返回） */
  importedAt?: string
  hasHistory?: boolean
}

export interface RegionLinkInfo {
  subId: number | null
  updatedAt: string | null
  editionKey: string
  regionVariant?: string | null
  consistency: 'same_sub' | 'same_edition' | 'region_variant' | 'unverified'
}

export interface GamesListPayload {
  items: GameListItem[]
  total: number
  hasMore: boolean
  nextCursor: string | null
}

export interface GameVersion {
  /** 标准版无后缀（history 的 versions 里 null = 标准版） */
  suffix: string | null
  isGold: boolean
  subId: number | null
  /** 商品归属标注：standard=标准版 / sub=具体变体 / unknown=商品身份未知（社区源独立序列） */
  product?: 'standard' | 'sub' | 'unknown'
}

/** 截至某日的价格上下文条目（单查与批量共用）；无有效快照时两值均 null */
export interface GamePriceContextItem {
  appid: number
  date: string
  at: { cnyFen: number; discount: number; snapshotAt: string | null } | null
  lowest: { cnyFen: number; discount: number; snapshotAt: string | null } | null
}

export interface LinkedBundle {
  bundleId: number
  name: string
  headerImage: string
  url: string
  /** 0=可补齐 1=必须整包 -1=未知（购买语义） */
  mustPurchaseAsSet: number
  /** 链接/CDN 形态：0=bundle 1=sub（与购买语义解耦） */
  itemKind: number
  priceCny: number | null
  lowestRegion: string
  lowestPriceFen: number | null
  diffFen: number
}

/** 同系列成员（GPW「同系列」区块行，/games/{appid}/series） */
export interface GameSeriesMember {
  appid: number
  name: string
  headerImage: string
  isSelf: boolean
  type: string
  cnPriceFen: number | null
  cnOriginalFen: number | null
  cnDiscount: number
  lowestPriceFen: number | null
  savingsFen: number
}

/** 同系列归组（服务端名称聚类维护，识别不到 = 404） */
export interface GameSeriesInfo {
  seriesId: string
  /** 展示名：成员展示名公共汉字前缀，缺失回落 seriesId */
  seriesName: string
  members: GameSeriesMember[]
}

/** 捆绑包单区价格行（区键大写，来自 /bundles 列表聚合） */
export interface BundleRegionPrice {
  priceMinor: number | null
  currency: string | null
  discountPercent: number
  /** 整包基础折扣 %（补齐时额外优惠） */
  baseDiscount: number
  /** 促销截止（Unix 秒；null=无促销/未下发促销元数据） */
  discountEndsAt?: number | null
  cnyFen: number | null
  /** 该区实际包含的 AppID（锁区检测依据）。**仅详情下发** */
  appIds?: number[]
  /** 相对基准区缺失的游戏数（部分锁区）。**仅详情下发** */
  lockedCount?: number
  /** 服务端按 minor units + 币种格式化的展示字符串。**仅详情下发** */
  formatted?: string
}

export interface BundleSummary {
  bundleId: number
  name: string
  headerImage: string
  url: string
  mustPurchaseAsSet: number
  /** 链接/CDN 形态：0=bundle 1=sub（与购买语义解耦） */
  itemKind: number
  /** 基准区 appids（取 app_ids 最多的区） */
  appIds: number[]
  regionPrices: Record<string, BundleRegionPrice>
  cnCnyFen: number | null
  lowestRegion: string
  lowestCnyFen: number | null
  diffFen: number
  /** smart 四因子评分（服务端预计算，0~1）。选区重锚排序用：
      save(该区差价) + (smartScore − save(diffFen)) 即该区视角的评分 */
  smartScore: number
  ownership?: { type: 'owned' | 'family' | null; account: string | null }
  /** 价格数据状态（观察时刻/新鲜度，与游戏卡同口径）；列表聚合是缓存载荷，
      ageHours/freshness 冻结在构建时刻——展示期以 observedAt 现算为准 */
  priceData?: BundlePriceData | null
}

export interface BundleGamePrice {
  priceMinor: number | null
  currency: string | null
  cnyFen: number | null
}

export interface BundleGame {
  appid: number
  /** games 表无行时为 null（前端回退 AppID 展示 + 计算器按无数据自动排除） */
  name: string | null
  headerImage: string
  prices: Record<string, BundleGamePrice>
}

export interface BundleDetail extends BundleSummary {
  games: BundleGame[]
}

export interface GameDetail extends GameListItem {
  type: string
  storeUrl: string
  chineseSupport: string | null
  tags: GameTag[]
  developers: string[]
  publishers: string[]
  positiveReviews: number
  cnPriceCents: number | null
  cnCnyFen: number | null
  cnDiscount: number
  /** 国区折扣截止（Unix 秒；null=无折扣/未带促销元数据） */
  cnDiscountEndsAt?: number | null
  lowestRegionCode: string
  isAdult: boolean
  isVisualNovel: boolean
  seriesId: string | null
  versions: GameVersion[]
  linkedBundles: LinkedBundle[]
  viewCount: number
  /** 免费态：f2p=永久免费 / promo=限时赠送中；null=付费正常 */
  freeKind: 'f2p' | 'promo' | null
  /** 赠送结束 Unix 秒（仅 promo 态有值） */
  promoEndAt: number | null
  /** 现价矩阵完全为空（无任何可用观察行）——「重新探测」横幅显隐依据 */
  storeDataMissing: boolean
  regionLinkage?: Record<string, RegionLinkInfo>
}

export interface HistoryPoint {
  timestamp: string | null
  cnyFen: number
  cnyYuan: number | null
  originalCents: number | null
  formattedPrice: string
  discount: number
  currency: string
}

/** 历史采集任务账本行（GET /history/tasks；持久化任务，页面刷新后轮询恢复） */
export interface HistoryTaskItem {
  id: number
  automatic: boolean
  appid?: number
  region?: string
  rowsAdded?: number
  state: string
  kind: string
  priority: number
  appCount: number
  rowsStored: number
  retries: number
  lastError: string
  createdAt: string
  updatedAt: string
  finishedAt: string
}

export interface HistoryPayload {
  discountPattern?: {
    advice: 'buyLow' | 'buyNear' | 'waitFrequent' | 'waitLow' | 'waitSale' | 'limited' | 'refresh' | 'historical'
    aboveLow?: string
    asOf: string
    currency: string
    price: string
    lowest: string
    onSale: boolean
    dates: string[]
    medianDays?: number
    endsAt?: number
  }
  region: string
  points: HistoryPoint[]
  lowest: { cnyFen: number; cnyYuan: number; formattedPrice?: string; timestamp?: string | null } | null
  highest: { cnyFen: number; cnyYuan: number } | null
  count?: number
  /** 价格追平/跌破史低的事件数（同一促销期内连续快照只计一次） */
  lowestHits?: number
  /** 该 appid+region 库内 distinct 版本（下拉数据源；标准版 = suffix null 且非 gold，排首位） */
  versions?: GameVersion[]
  /** 社区历史源回填的最小同步状态（行为状态，非事实） */
  backfill?: HistoryBackfillState
}

/** 历史回填同步状态（GET history 附带；POST /history/backfill 派发） */
export interface HistoryBackfillState {
  state: 'idle' | 'running' | 'ok' | 'empty' | 'error'
  lastOkAt: string | null
  lastError: string | null
}

/** 版本 × 地区最新价（走势抽屉「全部版本」区块 & 详情页逻辑版本矩阵，/games/{appid}/versions） */
export interface VersionRegionPrice {
  cents: number
  formatted: string
  discount: number
  cnyFen: number | null
  subId?: number
  regionVariant?: string | null
}

export interface GameVersionPrices {
  editionKey?: string
  label?: string | null
  subId: number
  /** 标准版 null；bundle 行后端已剔除 */
  suffix: string | null
  isGold: boolean
  regions: Record<string, VersionRegionPrice>
}

export interface GamesListParams {
  board?: 'specials' | 'topsellers' | 'popularnew' | 'comingsoon'
  sort?: string
  limit?: number
  after?: string | null
  q?: string
  region?: string
  filterMode?: string
  onlyDiscounted?: boolean
  minDiscount?: number
  maxTargetPrice?: number
  onlyFamilySharing?: boolean
  onlyTradingCards?: boolean
  minRating?: number
  maxRating?: number
  minReviews?: number
  maxReviews?: number
  minPrice?: number
  maxPrice?: number
  isLowest?: boolean
  /** 史低/永降标记过滤：hl=新史低+平史低、pp=永降、any=并集、deals=降价动态、deals_new=已核实的新史低；
   *  new/flat/nonhl=史低三态，可逗号组合按 OR 叠加（游戏库史低多选） */
  flag?: string
  /** 送礼分析模式：out=我可以送给谁（giftSender 固定送礼方）；
   *  in=哪些游戏可以低价送给我（giftReceivers 单收礼方，送礼方全区自动遍历）。
   *  判据=收礼侧区价 ≤ 送礼侧区价×1.15（付款双轨的送礼方价轨） */
  giftMode?: string
  /** out 模式送礼方区码（小写）；in 模式不使用 */
  giftSender?: string
  /** out 模式=目标地区 csv 多选；in 模式=收礼方单值 */
  giftReceivers?: string
  onlyHb?: boolean
  onlyEpic?: boolean
  onlyXgp?: boolean
  /** 隐藏已拥有（主账户已购库，未配置主账户时任一追踪账户） */
  hideOwned?: boolean
  /** 屏蔽家庭共享（非主账户的追踪账户已拥有 = 家人库可玩；与卡片「家庭共享」徽章同口径） */
  hideFamilySharing?: boolean
  /** 与国区差价区间（分；percent 模式为 0-100 百分值）——已选地区基准，未选回退全区最低 */
  diffMin?: number
  diffMax?: number
  /** 差价区间解释方式：absolute 分 / percent 百分比 */
  diffType?: string
  /** 三模式「近似全区最低」容差（分）；缺省走后端默认 5 元 */
  toleranceFen?: number
  /** 绝对低价：最低区价实质低于国区（差价 > toleranceFen，缺省 0=严格任何分差） */
  strictLowest?: boolean
  /** 关注和愿望单优先：关注恒置顶，开启后愿望单成员（含家庭愿望单）叠加置顶前缀 */
  wishlistPriority?: boolean
  /** 游戏商店默认隐藏 DLC（白名单豁免个别常驻 DLC）；false = 含 DLC */
  excludeDlc?: boolean
  /** 目录移除作用域：false/缺省 = 常规列表（隐藏已移除款）；true = 只出已移除款（恢复视图） */
  removed?: boolean
  monitoredOnly?: boolean
  followStatus?: '' | 'dropped' | 'hl' | 'changed' | 'history_missing'
  tag?: number | number[]
  tagMode?: 'any' | 'all'
}

export interface GameTagItem {
  tagid: number
  nameZh: string
  nameEn: string
  count: number
}

function toQuery(params: Record<string, unknown>): string {
  const search = new URLSearchParams()
  for (const [key, value] of Object.entries(params)) {
    if (value === undefined || value === null || value === '' || value === false) continue
    search.set(key, String(value))
  }
  const s = search.toString()
  return s ? `?${s}` : ''
}

export interface GameImportSource {
  name: string
  count: number
  importedAt: string
}

export interface GameImportStatus {
  count: number
  sources: GameImportSource[]
}

export interface GameImportResult {
  source: string
  format: string
  totalParsed: number
  inserted: number
  updated: number
  skippedExisting: number
  priceRows: number
  regionsMatched: number
  warning?: string
}

export const gamesApi = {
  importReport: (file: File) => {
    const form = new FormData()
    form.append('file', file)
    return request<GameImportResult>('POST', '/games/import', undefined, { rawBody: form, noCache: true, timeoutMs: 120_000 })
  },
  importStatus: () =>
    request<GameImportStatus>('GET', '/games/import/status', undefined, { noCache: true }),
  clearImported: () =>
    request<{ deleted: number }>('DELETE', '/games/import', undefined, { noCache: true, timeoutMs: 120_000 }),
  discountPatterns: (appids: number[], signal?: AbortSignal) =>
    request<Record<number, HistoryPayload['discountPattern']>>('POST', '/games/discount-patterns', { appids }, { signal }),
  nameMatches: (q: string, signal: AbortSignal) =>
    request<{ appids: number[] }>('GET', `/games/search${toQuery({ q, idsOnly: 1 })}`, undefined, { signal, noCache: true }),
  search: (q: string, signal?: AbortSignal) =>
    request<{ items: { appid: number; name: string }[] }>(
      'GET', `/games/search${toQuery({ q })}`, undefined, { signal, noCache: true },
    ),
  aliases: (appid: number) =>
    request<{ aliases: string[] }>('GET', `/games/${appid}/aliases`, undefined, { noCache: true }),
  saveAliases: (appid: number, aliases: string[]) =>
    request<{ aliases: string[] }>('PUT', `/games/${appid}/aliases`, { aliases }),
  list: (params: GamesListParams = {}, signal?: AbortSignal) =>
    request<GamesListPayload>(
      'GET',
      `/games${toQuery(params as Record<string, unknown>)}`,
      undefined,
      { signal, noCache: !!signal || !!params.q, timeoutMs: params.board ? 120_000 : undefined },
    ),
  tags: () => request<{ items: GameTagItem[] }>('GET', '/games/tags'),
  detail: (appid: number | string) =>
    request<GameDetail>('GET', `/games/${appid}`),
  // days 默认 0 = 全部时间：服务端按 sub 代际取并集，前端时间窗只在图表端开窗
  // （预设 365 会让调用方静默拿到截断序列——正是「库里更早有数据」那类投诉的来源）
  history: (appid: number | string, region = 'cn', days = 0, subId?: number, product?: 'unknown') =>
    request<HistoryPayload>(
      'GET',
      `/games/${appid}/history${toQuery({ region, days, subId, product })}`,
    ),
  // 历史回填：无历史时派发一次后台采集（同键在飞服务端直接返回运行态）
  historyBackfill: (appid: number | string, region = 'cn') =>
    request<{ started: boolean; state: string }>(
      'POST',
      `/games/${appid}/history/backfill${toQuery({ region })}`,
    ),
  historyTasks: (limit = 50) =>
    request<{ items: HistoryTaskItem[]; automaticEnabled: boolean; providerAvailable: boolean }>(
      'GET',
      `/history/tasks${toQuery({ limit })}`,
      undefined, { noCache: true },
    ),
  setHistoryAutomatic: (enabled: boolean) =>
    request<{ automaticEnabled: boolean }>('PUT', '/history/automatic', { enabled }),
  historyCollect: (appid: number | string, region = 'cn') =>
    request<{ taskId: number; state: string; created: boolean; priority: number }>(
      'POST',
      `/games/${appid}/history/collect${toQuery({ region })}`,
    ),
  versions: (appid: number | string) =>
    request<{ versions: GameVersionPrices[] }>('GET', `/games/${appid}/versions`),
  // 批量（账单消费明细展开行补拉；服务端 ≤200 对截断）
  priceContextBatch: (items: { appid: number; date: string }[]) =>
    request<{ results: GamePriceContextItem[] }>('POST', '/games/price-context-batch', { items }),
  bundles: (appid: number | string) =>
    request<{ bundles: LinkedBundle[] }>('GET', `/games/${appid}/bundles`),
  // 同系列成员（打开 GPW 时懒加载；404 = 未识别到系列，区块隐藏）。
  // 方法名避开 series——eslint 图表契约规则按「含 series 键的对象」识别
  // option，API 对象里出现这个键会误报
  seriesInfo: (appid: number | string) =>
    request<GameSeriesInfo>('GET', `/games/${appid}/series`),
  cdk: (appid: number | string, subId?: number) =>
    request<{
      appid: number
      subId: number | null
      steampy: { listed: boolean; price: string | null; url: string; error?: string }
      steamcici: { listed: boolean; price: string | null; url: string; error?: string }
    }>('GET', `/games/${appid}/cdk${subId !== undefined ? `?sub_id=${subId}` : ''}`),
  retryRemoved: (appid: number | string) =>
    request<{ ok: boolean; jobId: number | null; requeued: boolean; note?: string }>(
      'POST',
      `/games/${appid}/retry-removed`,
    ),
  /** 批量移出游戏商店（假删除：列表隐藏 + 停止取价；单批上限 500，超出分批调） */
  remove: (appids: number[]) =>
    request<{ removed: number; missing: number }>('POST', '/games/remove', { appids }),
  /** 批量恢复被移除的游戏（回到商店并补一次取价；单批上限 500，超出分批调） */
  restore: (appids: number[]) =>
    request<{ restored: number; missing: number }>('POST', '/games/restore', { appids }),
}

// ─── bundles（捆绑包浏览视图：列表聚合 + 补齐计算详情） ──────────────────

export interface BundleListQuery {
  sort?: 'diff' | 'smart' | 'discount'
  offset?: number
  limit?: number
  removed?: boolean
  query?: string
  region?: string
  region_mode?: 'all' | 'cheaper' | 'locked'
  followed_only?: boolean
  completable_only?: boolean
  cn_lowest_only?: boolean
  only_discounted?: boolean
  gift_only?: boolean
  hide_owned?: boolean
  hide_family?: boolean
  price_min?: number
  price_max?: number
  diff_min?: number
  diff_max?: number
  diff_type?: 'absolute' | 'percent'
}

export interface BundleListPage {
  bundles: BundleSummary[]
  total: number
  completableCount: number
  offset: number
  limit: number
}

export const bundlesApi = {
  refresh: () => request<{
    ok: boolean
    updated: number
    total: number
    failed: number[]
    appsEnqueued?: number
  }>('POST', '/bundles/refresh', undefined, { timeoutMs: 300_000 }),
  list: (params: BundleListQuery = {}) =>
    request<BundleListPage>(
      'GET',
      `/bundles${toQuery(params as Record<string, unknown>)}`,
      undefined,
      { noCache: true },
    ),
  /** 单包详情：列表字段 + 包内游戏各区现价（补齐计算求和用） */
  detail: (bundleId: number | string) =>
    request<BundleDetail>('GET', `/bundles/${bundleId}`),
  /** 导入捆绑包/Sub：Steam 商店或 SteamDB 链接（/bundle/ 或 /sub/）、裸 ID */
  importBundle: (text: string) =>
    request<BundleImportResult>('POST', '/bundles/import', { text }),
  /** 当前关注的包 id 全集（升序；卡片星标状态一次性整表拉取） */
  follows: () => request<{ bundleIds: number[] }>('GET', '/bundles/follows'),
  /** 关注一个包（挂 favorite 来源，列表置顶） */
  follow: (bundleId: number) =>
    request<{ bundleId: number; followed: boolean }>('PUT', `/bundles/${bundleId}/follow`),
  /** 取消关注：只摘 favorite 来源 */
  unfollow: (bundleId: number) =>
    request<{ bundleId: number; followed: boolean }>('DELETE', `/bundles/${bundleId}/follow`),
  /** 移除一个包：列表隐藏 + 退出刷新（可在已移除视图恢复） */
  remove: (bundleId: number) =>
    request<{ removed: boolean; bundleId: number }>('POST', `/bundles/${bundleId}/remove`),
  /** 恢复被移除的包（只解除移除链路所挂的排除） */
  restore: (bundleId: number) =>
    request<{ restored: boolean; bundleId: number }>('POST', `/bundles/${bundleId}/restore`),
}

/** POST /bundles/import 结果 */
export interface BundleImportResult {
  ok: boolean
  bundleId: number
  kind: 'bundle' | 'sub'
  /** 导入前是否已在库（true = 本次为单包刷新） */
  existed: boolean
  regionPrices: number
  name: string
  appsEnqueued?: number
  appsSkippedNonGame?: number
}

// ─── watch pool（监控池：账户绑定 + 池条目。后端仍走 wishlist 域端点）─────

export interface CommunityUser {
  userId: string
  nickname: string
  avatar: string
  level: number
  summary: string
}

export interface TrackedAccount {
  wishlistCount?: number
  newWishlistCount?: number
  wishlistSyncedAt?: string | null
  syncing?: boolean
  steamid: string
  platform?: 'steam' | 'community'
  externalId?: string | null
  authMode?: string | null
  hasAuth?: boolean
  label: string | null
  /** 账号昵称 */
  personaName?: string | null
  /** 头像 URL */
  avatarUrl?: string | null
  /** Steam 好友码（steamid - 76561197960265728） */
  friendCode?: string | null
  kinds: { wishlist: boolean; owned: boolean }
  lastSyncAt: string | null
  itemCount: number
  /** 已购条目数（active 且 owned=True 行数，账户设置弹窗展示） */
  ownedCount?: number
}

export interface ProviderQRStartPayload {
  token: string
  qrUrl: string
  qrDataUrl: string
  expire: number
}

export interface ProviderQRStatePayload {
  state: 'wait' | 'ready' | 'ok' | 'expired'
  steamid?: string
  platform?: 'community'
  externalId?: string
  authMode?: string
  personaName?: string | null
  avatarUrl?: string | null
}

export interface PoolItemAccountSource {
  steamid: string
  addedAt: string | null
  wishlisted: boolean
  owned: boolean
}

export interface PoolItemPayload {
  appid: number
  addedAt: string | null
  /** 游戏名（games 主档中文名；新入池未爬时为 null，前端回落显示 appid） */
  name?: string | null
  /** 游戏英文名（games 主档 name_en；监控条目搜索用） */
  nameEn?: string | null
  /** 封面缩略图 URL（games 主档 header_image；新入池未爬时为 null） */
  headerImage?: string | null
  /** 覆盖该条目的追踪账户（多账户同款聚合为一条的来源清单） */
  steamids: string[]
  /** 按账号记录的入池明细与添加时间 */
  accountSources?: PoolItemAccountSource[]
  /** 愿望单成员（Steam 愿望单同步来源；爬取第一优先级） */
  wishlisted: boolean
  /** 星标关注（游戏卡星标；爬取第一优先级） */
  followed: boolean
  /** 已购库来源（普通监控条目） */
  owned: boolean
  /** 手动加入监控池（池页添加 / 导入；普通监控条目） */
  manualPool: boolean
  /** 榜单发现源落池（热销/新品/即将推出轮询并入；普通监控条目） */
  boardPool: boolean
  /** 自动发现清洗纳入的监控条目 */
  discoveryPool?: boolean
  /** 捆绑包详情「补充到关注」加入的条目 */
  bundlePool?: boolean
  /** 其他用户分享分组导入的条目 */
  sharedPool?: boolean
}

export type PoolGroupKind = 'sniff' | 'bundle' | 'shared' | 'custom'

export interface PoolGroupSummary {
  id: string
  kind: PoolGroupKind
  name: string
  count: number
  system: boolean
  updatedAt?: string | null
  sharerId?: string | null
  sharerName?: string | null
  verified?: boolean
  shareUpdatedAt?: string | null
  importedAt?: string | null
}

export interface PoolGroupGame {
  appid: number
  name: string
  nameEn?: string | null
  headerImage: string
  addedAt?: string | null
  /** 国区现价（分） */
  priceFen?: number
  /** 国区现折扣（%） */
  discount?: number
  /** 国区史低价（分） */
  historyLowFen?: number
  /** 史低折扣（%） */
  historyLowDiscount?: number
  /** 史低首次到达日期 YYYY-MM-DD */
  historyLowAt?: string
  /** 史低标记：1 新史低 2 平史低 3 打折非史低 */
  hlFlag?: number
  /** 史低五态：unknown/recorded_low/confirmed_low/not_low */
  historyLowState?: string
}

export interface PoolGroupDetail extends PoolGroupSummary {
  games: PoolGroupGame[]
}

export interface PoolShareIdentity {
  sharerId: string
  name: string
  defaultName: string
  customName?: string | null
}

export interface PoolGroupsPayload {
  groups: PoolGroupSummary[]
  identity: PoolShareIdentity
}

export interface PoolShareResult {
  fileName: string
  payload: string
  groupName?: string
  sharerId: string
  sharerName: string
  gameCount?: number
  /** 分享内容中含史低价格的游戏数 */
  lowCount?: number
  /** 分享内容中当前新史低的游戏数 */
  newLowCount?: number
}

export interface PoolNameChange {
  appid: number
  oldName: string
  newName: string
}

export interface PoolImportPreview {
  sharer: { id: string; name: string; verified: boolean }
  groupName: string
  sourceGroup: { name: string; kind: string; updatedAt: string }
  gameCount: number
  existingCount: number
  newCount: number
  /** 分享内容中含史低价格的游戏数 */
  lowCount?: number
  /** 分享内容中当前新史低的游戏数 */
  newLowCount?: number
  nameChanges: PoolNameChange[]
  nameChangeCount: number
}

export interface PoolImportResult {
  groupId: number
  groupName: string
  gameCount: number
  added: number
  restored: number
  existed: number
  namesApplied: number
  nameChanges: PoolNameChange[]
  crawlTriggered?: boolean
}

export interface PoolGroupCreateResult {
  id: string
  name: string
  kind: PoolGroupKind
  added?: number
  invalid?: number
}

export interface PoolGroupSyncResult {
  count: number
  added: number
  removed: number
  invalid: number
}

export interface PoolGroupItemsResult {
  added: number
  exists: number
  invalid: number
  total: number
}

export interface PoolGroupRemoveResult {
  removed: number
  missing: number
}

export interface PoolGroupDraftQuery {
  tags?: number[]
  tagMode?: 'any' | 'all'
  onlyDiscounted?: boolean
  minDiscount?: number
  minRating?: number
  minReviews?: number
  minPriceFen?: number
  maxPriceFen?: number
  excludeOwned?: boolean
  sort?: 'smart' | 'reviews' | 'discount' | 'price' | 'rating' | 'release'
  limit?: number
}

export interface PoolGroupDraftGame {
  appid: number
  name: string
  nameEn?: string | null
  headerImage: string
  priceFen?: number | null
  originalPriceFen?: number | null
  discount: number
  positiveRate?: number | null
  reviewCount: number
  releaseDate?: string
}

export interface PoolGroupDraftResult {
  items: PoolGroupDraftGame[]
  total: number
}

export interface BundleSupplementResult {
  added: number
  restored: number
  exists: number
  fail: number
  total: number
  crawlTriggered?: boolean
}

/** 监控条目批量操作结果（添加 / 移除共用逐条明细形状） */
export interface PoolMutationResult {
  results: { appid: number | string; status: string; detail: string }[]
  added?: number
  restored?: number
  exists?: number
  removed?: number
  missing?: number
  fail?: number
  /** 添加后自动触发首爬（任务占用时为 false） */
  crawlTriggered?: boolean
}

export interface SyncResult {
  inflight?: boolean
  newWishlistAppids?: number[]
  steamid: string
  wishlistCount: number
  ownedCount: number
  added: number
  active: number
  newAppids: number[]
  crawlTriggered?: boolean
}

// ─── owned-library（游戏库页：全部追踪账户的已购游戏矩阵）─────────────────

export interface OwnedLibOwner {
  steamid: string
  /** 本系统首次看到该账户拥有此游戏的时间（同步入库时刻，非 Steam 购买时间） */
  addedAt: string | null
}

export interface OwnedLibGame {
  appid: number
  name: string | null
  nameEn: string | null
  headerImage: string | null
  tags: GameTag[]
  releaseDate: string | null
  /** CN 价 CNY 分（未爬到的游戏为 null，不计价值合计） */
  cnPriceFen: number | null
  needsCnPrice: boolean
  originalPriceFen: number | null
  discount: number
  owners: OwnedLibOwner[]
}

export interface OwnedLibAccount {
  steamid: string
  label: string | null
  personaName: string | null
  avatarUrl: string | null
  friendCode: string | null
  isPrimary: boolean
  kinds: { wishlist: boolean; owned: boolean }
  lastSyncAt: string | null
  ownedCount: number
  valueFen: number
  freeCount: number
}

export interface OwnedLibraryPayload {
  accounts: OwnedLibAccount[]
  games: OwnedLibGame[]
  generatedAt: string
}

export const watchPoolApi = {
  ownedLibrary: () => request<OwnedLibraryPayload>('GET', '/owned-library'),
  accounts: () => request<TrackedAccount[]>('GET', '/accounts'),
  searchUsers: (q: string, proof?: { ticket: string; randstr: string }) =>
    request<CommunityUser[]>(
      'GET',
      `/accounts/provider/search${toQuery({ q, ticket: proof?.ticket, randstr: proof?.randstr })}`,
    ),
  providers: () =>
    request<Record<string, { available: boolean; supportsQR?: boolean }>>('GET', '/accounts/providers'),
  add: (
    steamid: string,
    label = '',
    kinds?: { wishlist?: boolean; owned?: boolean },
    platform: 'steam' | 'community' = 'steam',
  ) =>
    request<{ steamid: string; platform?: string; externalId?: string | null; friendCode?: string | null }>(
      'POST',
      '/accounts',
      { platform, steamid, label, kinds },
    ),
  qrStart: (platform: 'community' = 'community') =>
    request<ProviderQRStartPayload>('POST', '/accounts/provider/qr/start', { platform }),
  qrState: (token: string) =>
    request<ProviderQRStatePayload>('GET', `/accounts/provider/qr/state${toQuery({ token })}`),
  qrCancel: (token: string) =>
    request<{ cancelled: boolean }>('POST', '/accounts/provider/qr/cancel', { token }),
  updateKinds: (steamid: string, kinds: { wishlist?: boolean; owned?: boolean }) =>
    request<{ steamid: string; kinds: { wishlist: boolean; owned: boolean } }>(
      'PUT',
      `/accounts/${steamid}/kinds`,
      kinds,
    ),
  remove: (steamid: string) =>
    request<{ removed: boolean }>('DELETE', `/accounts/${steamid}`),
  sync: (steamid: string, autoCrawl = true) =>
    request<SyncResult>('POST', `/accounts/${steamid}/sync${toQuery({ autoCrawl })}`),
  items: (steamid?: string) =>
    request<PoolItemPayload[]>('GET', `/wishlist${toQuery({ steamid })}`, undefined, { noCache: true }),
  /** 监控池 appid 轻量全集（dashboard 展厅判定用，避免全量条目的大 JSON） */
  appids: () => request<{ appids: number[]; total: number }>('GET', '/wishlist/appids'),
  /** 批量添加监控条目（池页添加 / 导入文件 / 任务页导入共用；单批上限 500，超出分批调）。
      source = 导入文件名：非空时后端把 appid 登记进预设池清单（随资产种子分发） */
  addItems: (appids: number[], source?: string) =>
    request<PoolMutationResult>('POST', '/pool/items', source ? { appids, source } : { appids }),
  /** 批量移除监控条目（脱池 + 同步免疫 + 清星标） */
  removeItems: (appids: number[]) =>
    request<PoolMutationResult>('POST', '/pool/items/remove', { appids }),
  /** 关注分组（自动嗅探 / 捆绑包补充 / 其他用户分享）及本机分享身份 */
  groups: () => request<PoolGroupsPayload>('GET', '/pool/groups', undefined, { noCache: true }),
  group: (id: string) =>
    request<PoolGroupDetail>('GET', `/pool/groups/${encodeURIComponent(id)}`, undefined, { noCache: true }),
  renameGroup: (id: string, name: string) =>
    request<{ id: string; name: string }>('PATCH', `/pool/groups/${encodeURIComponent(id)}`, { name }),
  deleteGroup: (id: string) =>
    request<{ removed: boolean; released: number }>('DELETE', `/pool/groups/${encodeURIComponent(id)}`),
  /** 导出分组签名分享内容（可选覆盖分组名；sharerName 非空时更新本机分享者名称） */
  shareGroup: (id: string, sharerName = '', groupName = '') =>
    request<PoolShareResult>('POST', `/pool/groups/${encodeURIComponent(id)}/share`, {
      sharerName,
      ...(groupName ? { groupName } : {}),
    }),
  /** 直接为指定游戏列表生成带自定义分组名的签名分享内容 */
  shareAppids: (groupName: string, appids: number[], sharerName = '') =>
    request<PoolShareResult>('POST', '/pool/groups/share', { groupName, sharerName, appids }),
  previewGroupImport: (payload: string) =>
    request<PoolImportPreview>('POST', '/pool/groups/import/preview', { payload }),
  importGroup: (payload: string, groupName: string, applyNames: boolean) =>
    request<PoolImportResult>('POST', '/pool/groups/import', { payload, groupName, applyNames }),
  /** 新建自建分组（可选在同一事务内写入初始游戏列表） */
  createGroup: (name: string, appids?: number[]) =>
    request<PoolGroupCreateResult>('POST', '/pool/groups', appids?.length ? { name, appids } : { name }),
  /** 自建分组批量加入游戏（后端按目录存在性校验，按 500 一批提交） */
  addGroupItems: (id: string, appids: number[]) =>
    request<PoolGroupItemsResult>('POST', `/pool/groups/${encodeURIComponent(id)}/items`, { appids }),
  /** 原子同步自建分组的游戏清单 */
  replaceGroupItems: (id: string, appids: number[]) =>
    request<PoolGroupSyncResult>('PUT', `/pool/groups/${encodeURIComponent(id)}/items`, { appids }),
  removeGroupItems: (id: string, appids: number[]) =>
    request<PoolGroupRemoveResult>('POST', `/pool/groups/${encodeURIComponent(id)}/items/remove`, { appids }),
  clearGroupItems: (id: string) =>
    request<{ removed: number }>('POST', `/pool/groups/${encodeURIComponent(id)}/items/clear`),
  /** 按分类/统计条件生成分享底稿候选（不写库） */
  draftGroup: (query: PoolGroupDraftQuery) =>
    request<PoolGroupDraftResult>('POST', '/pool/groups/draft', query),
  /** 捆绑包详情「补充到我的关注」：以捆绑包来源并入关注池 */
  supplementBundle: (appids: number[]) =>
    request<BundleSupplementResult>('POST', '/pool/bundle-supplement', { appids }),
}

// ─── follows（关注列表：游戏卡星标 = 追踪池 manual 条目）──────────────────

export const followsApi = {
  /** 当前关注的 appid 全集（升序；星标状态一次性整表拉取） */
  list: () => request<{ appids: number[] }>('GET', '/follows'),
  /** 关注：入追踪池 + manual 标（爬取最优先、同步免疫） */
  add: (appid: number) =>
    request<{ appid: number; followed: boolean }>('PUT', `/follows/${appid}`),
  /** 取消关注：只清 manual 标 */
  remove: (appid: number) =>
    request<{ appid: number; followed: boolean }>('DELETE', `/follows/${appid}`),
}

// ─── ownership（游戏卡左上角归属状态徽章）──────────────────

export type OwnershipType = 'owned' | 'family' | 'wishlist'

export interface OwnershipInfo {
  wishlisted?: boolean
  type: OwnershipType
  /** 归属账户显示名（主账户显示「我」） */
  owners: string[]
  /** 与 owners 按下标对齐的头像 URL；空串 = 无头像，展示层落首字符占位 */
  ownerAvatars?: string[]
}

export const ownershipApi = {
  /** 批量查询（单次上限 200，由服务端截断） */
  batch: (appids: number[], scope?: 'primary') =>
    request<{ ownerships: Record<string, OwnershipInfo>; primaryBound?: boolean }>(
      'GET',
      `/ownership${toQuery({ appids: appids.join(','), scope })}`,
    ),
}

// ─── crawl ───────────────────────────────────────────────

export interface CrawlJobStats {
  plan?: string
  processed?: number
  total?: number
  success?: number
  failed?: number
  skipped_no_discount?: number
  elapsed_seconds?: number
  [key: string]: number | string | undefined
}

export interface CrawlJob {
  id: number
  kind: string
  status: string
  mode: string | null
  cycleId: number | null
  regions: string[] | null
  stats: CrawlJobStats | null
  startedAt: string | null
  finishedAt: string | null
  error: string | null
}

/** 价格变化事件类型，与后端事件定义一一对应 */
export const PRICE_EVENT_TYPES = [
  'PRICE_DROP',
  'PRICE_INCREASE',
  'NEW_HISTORICAL_LOW',
  'HISTORICAL_LOW_MATCH',
  'PERMANENT_PRICE_CHANGE',
  'REGION_LOCKED',
  'REGION_UNLOCKED',
  'PRICE_UNAVAILABLE',
  'PRICE_RESTORED',
  'FREE_PROMO',
  'REMOVED',
] as const

export type PriceEventType = (typeof PRICE_EVENT_TYPES)[number]

/**
 * 一条价格事实变化（`price_events` 一行）。
 * 只增不改、没有状态流转；语义（变化判没判出来）全在后端，前端不重判。
 */
export interface PriceEventItem {
  id: number
  cycleId: number
  appid: number
  /** 大写区码；null = 该事件由游戏级对象表达（促销免费 / 下架），不属单一地区 */
  region: string | null
  eventType: PriceEventType
  /** 变化前的有效值；没有前值时为 null */
  previous: Record<string, unknown> | null
  current: Record<string, unknown> | null
  /** 事实发生时刻（ISO）。展示时间只用它，不用实体更新时间 */
  occurredAt: string | null
}

/** 一轮价格刷新（`price_cycles` 一行）；前端只看「最近一轮收敛没有」 */
export interface PriceCycleItem {
  id: number
  kind: string
  status: string
  scope: string
  expectedUnits: number
  /** 轮批次总账：分母 = 建轮冻结的预估（欠账段不在内），done = 已收尾段已处理量 */
  batchesExpected: number | null
  batchesDone: number | null
  enteredRepairing: boolean
  startedAt: string | null
  finishedAt: string | null
  error: string | null
  stats: Record<string, number | null> | null
}

export type TrackingAction = 'track' | 'stop' | 'include' | 'exclude'

export const trackingApi = {
  snapshot: (appid: number) =>
    request<{ state: 'active' | 'released' | 'excluded' | null; sources: string[]; excluded: boolean }>(
      'GET', `/monitoring/state?target_id=${appid}`, undefined, { noCache: true }),
  change: (appid: number, action: TrackingAction) =>
    request<{ ok: boolean; state: string }>('POST', `/monitoring/${action}`, { target_id: appid, source: 'manual' }),
  stats: () =>
    request<{ monitoring: { active: number; released: number; excluded: number } }>(
      'GET', '/monitoring/stats', undefined, { noCache: true }),
}

export const crawlApi = {
  coverage: (cycleId: number) =>
    request<{ expectedUnits: number; targetsDone: number; targetsTotal: number; ok: number; locked: number; missing: number; blocked: number; unobserved: number }>(
      'GET', `/crawl/cycles/${cycleId}/coverage`, undefined, { noCache: true }),
  freshness: (appid: number) =>
    request<{ items: Pick<PriceData, 'observedAt' | 'regions'>[] }>('GET', `/crawl/freshness?appid=${appid}`, undefined, { noCache: true }),
  stop: (jobId?: number) =>
    request<{ stopped: boolean }>('POST', '/crawl/stop', jobId ? { jobId } : {}),
  jobs: (limit = 20) => request<CrawlJob[]>('GET', `/crawl/jobs${toQuery({ limit })}`),
  active: () =>
    request<{
      activeJobId: number | null
      activeCycleId?: number | null
      activeJobKind?: string | null
      activeJobPlan?: string | null
      busy?: boolean
      done?: number
      total?: number
      ok?: number
      fail?: number
      qsize?: number
      speed?: number
      count?: number
      /** 池体检（整池串行探测）进行中——不是任务，任务列表看不到 */
      maintenance?: boolean
      /** 体检/重建进行中的实时情况：体检账本投影（开跑时刻 + 已探测计数）。
          totals 是各层目标量（缺省时前端走无总数兜底展示） */
      maintenanceInfo?: {
        kind: string
        reason?: string | null
        startedAt?: string | null
        probed?: { l1: number; l2: number }
        totals?: { l1: number; l2: number }
      } | null
      /** 正在限流窗口外排队的请求数（>0 = 任务启动后请求还没放行） */
      throttled?: number
    }>('GET', '/crawl/active'),
  /**
   * 启动爬取。cooldown = missing/repair 补抓冷却覆盖（分钟），0 = 立即补，
   * 不传 = 通道默认（补抓失败地区入口传 0，其余调用方不传）。
   */
  run: (scope: string, appids?: number[], kind?: string, cooldown?: number, regions?: string[]) =>
    request<{ id: number | null; count: number; regions: string[] | null }>('POST', '/crawl/run', {
      scope,
      appids,
      kind,
      cooldown,
      regions,
    }),
  /** 首个任务登记后返回其编号和本轮已确定的游戏数。 */
  runAll: () =>
    request<{
      id: number
      queued: boolean
      scope: string
      total: number
      segments: { name: string; count: number }[]
    }>('POST', '/crawl/run', {
      scope: 'all',
    }),
  /**
   * 批量导入监控池：后端入池（manual_pool 条目）+ 分类（ok 待首爬 / own 已在库 /
   * fail 无效）；首爬由调用方对新导入（status=ok）触发。复用 RedeemBatchResult
   * 的批量结果形状，另带 poolAdded / poolRestored 池写入计数。
   */
  importApps: (appids: number[]) =>
    request<RedeemBatchResult & { poolAdded?: number; poolRestored?: number }>(
      'POST',
      '/crawl/import',
      { appids },
    ),
  /** 价格刷新轮次（新→旧）；前端只用来看「最近一轮是否已收敛」 */
  cycles: (limit = 1) => request<PriceCycleItem[]>('GET', `/crawl/cycles${toQuery({ limit })}`),
  /** 下轮预期队列组成：逐段开关过滤后的段名序列（组队顺序即返回顺序）。
   *  队列组成卡的唯一数据源——开关态与组成同源，前端不自行推导。 */
  queueSpecs: () => request<QueueSpecsPayload>('GET', '/crawl/queue-specs'),
  /** 全库最近一次成功价格观察（顶部状态胶囊时钟事实源，活表 last_success_at 的 MAX；
   *  自动轮/手动/补抓/回填的成功写入同样推进；null=从未成功观察） */
  latestObservation: () => request<{ lastSuccessAt: string | null; serverNow: string | null; eventRecoveryPending: boolean }>(
    'GET',
    '/crawl/freshness/latest',
  ),
  /**
   * 价格事件：**唯一**的事件来源，事实记录只读。
   * 事件类型与前后值都由后端判定，前端只做格式化展示，不据价格矩阵自行推断。
   */
  priceEvents: (params: { cycleId?: number; appid?: number; eventType?: string; limit?: number } = {}) =>
    request<PriceEventItem[]>(
      'GET',
      `/crawl/price-events${toQuery({
        cycle_id: params.cycleId,
        appid: params.appid,
        event_type: params.eventType,
        limit: params.limit,
      })}`,
    ),
}

// ─── system（运行日志 / 数据备份 / 应用更新）──────────────────

export interface BackupItem {
  name: string
  sizeBytes: number
  createdAt: string
}

export interface BackupCreateResult {
  path: string
  name: string
  sizeBytes: number
  integrityOk: boolean
  games: number
  createdAt: string
}

/** 更新检查结果（GitHub Releases 对比；网络不可达 available=false 不抛错） */
export interface UpdateCheckResult {
  available: boolean
  reason?: 'no_releases' | 'no_asset' | 'network' | 'bad_manifest'
  error?: string
  current?: string
  latest?: string
  tag?: string
  notes?: string
  sizeBytes?: number
  downloadSizeBytes?: number
  publishedAt?: string
  /** 期望校验值（清单提供；GitHub API 路径取资产 digest）。缺省表示未提供 */
  sha256?: string | null
  /** 确切资产名（下载时直连，省掉一次 API 反查） */
  asset?: string | null
  /** 检查结果来源：manifest=读更新清单（首选），api=回落 GitHub API */
  source?: 'manifest' | 'api'
  /** 是否为测试版（预发布版本号含连字符） */
  is_prerelease?: boolean
  /** 命中的发布通道 */
  channel?: 'stable' | 'beta'
}

/** 下载/校验/解包进度（轮询） */
export interface UpdateProgress {
  running: boolean
  /** probe = 并发探测通道（判资产在不在 + 量延迟），download/verify/extract/done 见名知义 */
  phase: 'probe' | 'download' | 'verify' | 'extract' | 'done' | null
  percent: number | null
  received: number
  total: number | null
  error: string | null
  ok: boolean
  /** 机器可读失败归因：asset_missing=该版本没包 / network=通道全挂 /
   *  verify_failed=校验不过 / cancelled=用户取消 / error=其它 */
  code: 'asset_missing' | 'network' | 'verify_failed' | 'cancelled' | 'error' | null
  /** 瞬时速率（B/s，后端每秒刷新一次；0 = 暂无） */
  speed: number
  /** 当前通道名（"直连" / "直连·镜像" / "本地混合端口"…） */
  channel: string | null
}

/** 暂存就绪状态（「重启以完成更新」提示依据） */
export interface UpdatePending {
  pending: boolean
  tag?: string
  /** 当前运行版本正在验收，等待换装提交诊断 */
  installing?: boolean
  /** 上次换装失败已回滚（前端给「重新下载」出路的依据） */
  swapFailed?: boolean
  /** 刚刚完成换装并首次启动（弹窗提醒升级成功） */
  justUpdated?: {
    previousVersion: string
    currentVersion: string
    notes?: string | null
  } | null
}

/** 密钥保护状态：凭据静态加密的密钥托管方式与解锁态 */
export interface SecurityStatus {
  /** legacy=机器绑定（默认）/ dpapi=系统凭据保护 / passphrase=口令保护 / unknown=密钥文件损坏 */
  mode: 'legacy' | 'dpapi' | 'passphrase' | 'unknown'
  /** 口令模式下未解锁时为 true：此间凭据不可读写 */
  locked: boolean
  /** 系统凭据保护（Windows DPAPI）在当前平台是否可用 */
  dpapi_available: boolean
  error: string
}

/** 加密导出文件（.hxexport） */
export interface ExportItem {
  name: string
  sizeBytes: number
  createdAt: string
}

export interface HtmlReportOptions {
  fileName?: string
  title?: string
  authorLabel?: string
  authorUrl?: string
  includeBundles?: boolean
  onlyDiscounted?: boolean
  excludeDlc?: boolean
}

export interface HtmlReportResult {
  name: string
  title: string
  sizeBytes: number
  gameCount: number
  bundleCount: number
  regionCount: number
  createdAt: string
}

export interface XlsxReportOptions {
  fileName?: string
  author?: string
  onlyGames?: boolean
  onlyDiscounted?: boolean
  includeRegionalSplit?: boolean
}

export interface XlsxReportResult {
  name: string
  sizeBytes: number
  gameCount: number
  sheetCount: number
  regionCount: number
  createdAt: string
}

export interface ExportDirState {
  dir: string
  defaultDir: string
  isCustom: boolean
  canOpen: boolean
  canPick: boolean
}

export interface ExportResult {
  path: string
  name: string
  sizeBytes: number
  createdAt: string
  /** 各用户数据表导出行数 */
  counts: Record<string, number>
  /** 明确排除的公共数据说明（随包种子/目录/价格） */
  excludes: string[]
}

export interface SystemDiagnosticsResponse {
  generated_at: string
  identity: {
    app_version?: string
    data_dir?: string
    error?: string
    strategy: string
    network_hijacked: boolean
    pool_available_exits: number
    system_proxy?: string
    clash_running: boolean
  }
  cycles?: { last?: { status: string } | null; error?: string }
  job_runs?: { error?: string }
  backlog?: { error?: string }
  write_ledger?: { error?: string }
  signals: Array<{
    code: string
    severity: string
    text: string
  }>
}

export interface PosterList {
  appids: number[]
  title: string
  region: string
  highlightRegion: string
  theme: 'light' | 'dark'
  layout: 'full' | 'compact'
  perPage: number
}

export interface PosterListSummary {
  name: string
  count: number
  version: string
}

const posterListsPath = '/export/poster/lists'
export const posterListsApi = {
  list: () => request<{ lists: PosterListSummary[] }>('GET', posterListsPath, undefined, { noCache: true }),
  load: (name: string) => request<PosterList & { items: GameListItem[]; version: string }>(
    'GET', posterListsPath + toQuery({ name }), undefined, { noCache: true }),
  save: (name: string, list: PosterList, version?: string) =>
    request<void>('PUT', posterListsPath + toQuery({ name, version }), list),
  remove: ({ name, version }: PosterListSummary) =>
    request<void>('DELETE', posterListsPath + toQuery({ name, version })),
  items: (appids: number[]) =>
    request<{ items: GameListItem[] }>('POST', '/export/poster/items', { appids }),
}

export const systemApi = {
  diagnostics: ({ reuseRecent = false } = {}) => {
    const path = '/system/diagnostics'
    if (!reuseRecent) invalidateGetCache(path)
    return request<SystemDiagnosticsResponse>('GET', path)
  },
  /** 运行信息（关于页）：应用名 / 版本 / 运行时 / 平台 / 数据目录 / 运行时长 / 发布仓库 */
  info: () =>
    request<{
      app: string
      version: string
      python: string
      platform: string
      data_dir: string
      web_dist_ready: boolean
      uptime_seconds: number
      /** 发布仓库 owner/repo：前端拼发布页链接的唯一来源 */
      repo: string
    }>('GET', '/info'),
  /** 内存环形缓冲的最近日志行 */
  logs: (limit = 200) =>
    request<{ lines: string[] }>('GET', `/system/logs${toQuery({ limit })}`),
  // 数据备份（VACUUM INTO 在线快照）
  backupList: () => request<{ items: BackupItem[] }>('GET', '/system/backup'),
  backupCreate: (label?: string) =>
    request<BackupCreateResult>('POST', '/system/backup', { label: label || null }),
  backupVerify: (name: string, deep = false) =>
    request<{
      name: string
      integrityOk: boolean
      games: number
      sizeBytes: number
      /** 逐档结论：哈希 / 可还原 / 深校验；未执行的档为 null */
      checks: { hashOk: boolean | null; restorableOk: boolean | null; deepOk: boolean | null }
    }>('POST', `/system/backup/${encodeURIComponent(name)}/verify`, { deep }),
  /** 回收主库空闲空间（原地收缩，期间写入暂停） */
  compactDb: () =>
    request<{ ok: boolean; freedBytes: number; beforeBytes: number; afterBytes: number }>(
      'POST',
      '/system/compact',
    ),
  backupRestore: (name: string) =>
    request<{ restored: boolean; name: string; rolledBack: boolean }>(
      'POST',
      `/system/backup/${encodeURIComponent(name)}/restore`,
    ),
  backupRemove: (name: string) =>
    request<{ removed: boolean }>('DELETE', `/system/backup/${encodeURIComponent(name)}`),
  // 密钥保护（凭据静态加密的密钥托管：机器绑定 / 系统凭据 / 口令）
  securityStatus: () => request<SecurityStatus>('GET', '/system/security'),
  /** 切换保护方式：后端全库换钥重加密（失败不改动库与密钥文件） */
  securitySetMode: (mode: string, passphrase?: string, currentPassphrase?: string) =>
    request<{ ok: boolean; counts: Record<string, number>; security: SecurityStatus }>(
      'POST',
      '/system/security/mode',
      { mode, passphrase: passphrase || null, current_passphrase: currentPassphrase || null },
    ),
  securityUnlock: (passphrase: string) =>
    request<{ ok: boolean; security: SecurityStatus }>('POST', '/system/security/unlock', {
      passphrase,
    }),
  securityLock: () =>
    request<{ ok: boolean; security: SecurityStatus }>('POST', '/system/security/lock'),
  // 敏感数据加密导出（只含用户侧数据；不含随包种子与公共目录/价格数据）
  exportCreate: (password: string) => request<ExportResult>('POST', '/export', { password }),
  exportList: () => request<{ items: ExportItem[] }>('GET', '/export/list', undefined, { noCache: true }),
  exportRemove: (name: string) =>
    request<{ removed: boolean }>('DELETE', `/export/${encodeURIComponent(name)}`),
  /** 导出文件下载地址（浏览器直下，不经 request 封装） */
  exportDownloadUrl: (name: string) => `${BASE}/export/download/${encodeURIComponent(name)}`,
  // 静态 HTML 分享报告（仅含公开目录、价格与捆绑包，不含任何个人数据）
  htmlReportCreate: (opts: HtmlReportOptions) =>
    request<HtmlReportResult>('POST', '/export/html', opts, { timeoutMs: 120_000 }),
  htmlReportList: () => request<{ items: ExportItem[] }>('GET', '/export/html/list', undefined, { noCache: true }),
  htmlReportRemove: (name: string) =>
    request<{ removed: boolean }>('DELETE', `/export/html/${encodeURIComponent(name)}`),
  htmlReportDownloadUrl: (name: string) =>
    `${BASE}/export/html/download/${encodeURIComponent(name)}`,
  htmlReportPreviewUrl: (name: string) =>
    `${BASE}/export/html/download/${encodeURIComponent(name)}?preview=1`,
  // 多区比价 Excel 表格（仅含公开目录与各区现价，不含任何个人数据）
  xlsxReportCreate: (opts: XlsxReportOptions) =>
    request<XlsxReportResult>('POST', '/export/xlsx', opts, { timeoutMs: 120_000 }),
  xlsxReportList: () => request<{ items: ExportItem[] }>('GET', '/export/xlsx/list', undefined, { noCache: true }),
  xlsxReportRemove: (name: string) =>
    request<{ removed: boolean }>('DELETE', `/export/xlsx/${encodeURIComponent(name)}`),
  xlsxReportDownloadUrl: (name: string) =>
    `${BASE}/export/xlsx/download/${encodeURIComponent(name)}`,
  // 分享导出统一存储目录（仅本机直连读写/浏览；默认 <程序目录>/exports）
  exportDirGet: () => request<ExportDirState>('GET', '/export/dir', undefined, { noCache: true }),
  exportDirSet: (dir: string) => request<ExportDirState>('PUT', '/export/dir', { dir }),
  exportDirOpen: () => request<void>('POST', '/export/dir/open'),
  exportDirPick: () =>
    request<{ dir: string; cancelled: boolean }>('POST', '/export/dir/pick', undefined, {
      timeoutMs: 300_000,
    }),
  /** 榜单长图封面同源代理地址（供 Canvas 导出避开跨域限制） */
  posterCoverUrl: (appid: number) => `${BASE}/export/poster/cover/${appid}`,
  savePosters: (pages: FormData) =>
    request<{ saved: number }>('POST', '/export/poster/save', undefined, { rawBody: pages, timeoutMs: 120_000 }),
  openPosterFolder: () => request<void>('POST', '/export/poster/open-folder'),
  // 应用更新（GitHub Releases）
  updateCheck: () => request<UpdateCheckResult>('GET', '/system/update-check'),
  /** 发起下载（后端 fire-and-forget，进度走 updateProgress 轮询）。
      size = 清单体积：镜像分块响应不给 Content-Length 时后端用它算百分比 */
  updateDownload: (
    tag: string,
    sha256?: string | null,
    asset?: string | null,
    size?: number | null,
    notes?: string | null,
  ) =>
    request<{ started: boolean }>('POST', '/system/update-download', {
      tag,
      sha256: sha256 ?? null,
      asset: asset ?? null,
      size: size ?? null,
      notes: notes ?? null,
    }),
  updateProgress: () => request<UpdateProgress>('GET', '/system/update-progress'),
  updatePending: () => request<UpdatePending>('GET', '/system/update-pending'),
  updateCancel: () => request<{ cleared: boolean }>('POST', '/system/update-cancel'),
  updateAck: () => request<{ acknowledged: boolean }>('POST', '/system/update-ack'),
  nasSummary: () => request<NasSummary>('GET', '/system/nas-summary', undefined, { noCache: true }),
}

export interface NasSummary {
  status: 'healthy' | 'warning' | 'error'
  generatedAt: string
  database: {
    ok: boolean
    error: string | null
    sizeBytes: number
    walBytes: number
  }
  storage: {
    dataDir: string
    backupBytes: number
    backupCount: number
    freeBytes?: number
    totalBytes?: number
  }
  crawler: {
    running: boolean
    activeJobId?: number | null
    activeCycleId?: number | null
    activePlan: string | null
    busy: boolean
    throttled: boolean
    lastCycle: PriceCycleItem | null
  }
  notifications: {
    enabled: boolean
    configured: boolean
    lastStatus: string | null
    lastAt: string | null
  }
  recentActivities: Array<{
    id: number
    type: string
    kind: string
    status: string
    at: string | null
    error: string | null
    retryable: boolean
  }>
  signals: Array<{ code: string; severity: string; text: string }>
}

/** 运行日志 SSE 订阅地址（EventSource 直连） */
export const LOGS_STREAM_URL = '/api/v1/system/logs/stream'

// ─── proxies ─────────────────────────────────────────────

export interface ProxyItem {
  id: number
  label: string | null
  scheme: string
  host: string
  port: number
  hasAuth: boolean
  url: string
  enabled: boolean
  status: string
  latencyMs: number | null
  consecutiveFailures: number
  lastCheckedAt: string | null
  testError?: string | null
}

export interface ProxyStrategy {
  strategy: string
  followTun?: boolean
  clashPort: number | null
  clashPortMode: 'auto' | 'fixed'
  runtimeRunning?: boolean
  runtimeEntryReady?: boolean
  /** 内核随服务自启开关（undefined = 未拉到，UI 按开处理） */
  autostart?: boolean
  /** 自动节点体检开关（undefined = 未拉到，UI 按开处理） */
  healthAuto?: boolean
}

export interface ClashStatus {
  running: boolean
  port: number | null
  /** 混合入口就绪事实：启动/重载时验证过端口真的在听（进程活着 ≠ 入口可用） */
  entryReady?: boolean
  configPath: string | null
  /** 内核当前跑的订阅 URL（启动/切换时登记）——检测结果归属的事实源 */
  subscriptionUrl: string | null
  kernel: { found: boolean; path: string | null; builtin: boolean }
  version: string | null
  kernelDir: string
  /** 用户最近一次显式选中的订阅（点选/切换/启动成功都落库）——回显与启动缺省同源 */
  selectedSubscriptionId: number | null
  /** 启动响应扩展：实际拉起内核用的订阅（候选遍历后胜出的那条） */
  subscription?: { id: number; label: string | null }
  /** 启动响应扩展：非空 = 请求的订阅取不到配置，已降级到其他订阅启动 */
  fallbackFrom?: { id: number; label: string | null } | null
}

/** 选中订阅即切换（内核热重载，进程不动）；switched=false = 本就在跑这条 */
export interface ClashSwitchResult {
  switched: boolean
  subscriptionUrl: string | null
  port: number | null
}

export interface ProxySubscriptionItem {
  id: number
  kind: 'clash' | 'plain'
  url: string
  label: string | null
  createdAt: string | null
  lastImportedAt: string | null
  lastStats: {
    fetched?: number
    added?: number
    skipped?: number
    total?: number
    alive?: number
    traffic?: string
    nodes?: number
    cached?: boolean
  } | null
  deprecated?: boolean
  deprecatedAt?: string | null
  deprecatedReason?: string | null
  /** 自动更新订阅：false 时定时刷新跳过它，只保留手动重拉 */
  autoRefresh?: boolean
}

export interface ClashNodeTestItem {
  name: string
  alive: boolean
  steamOk: boolean
  exitIp: string | null
  ms: number | null
  duplicate: boolean
  probed?: boolean
  cooling?: boolean
}

/** 节点检测会话快照：后台逐节点探测，phase 驱动按钮进度与结果面板。
 *  idle = 当前进程无会话；queued = 已受理待开测（如前一轮体检占着串行锁）；
 *  running = 探测中（nodes 逐节点追加）；done/failed 终态保留最近一次结果。 */
export interface ClashTestProgress {
  phase: 'idle' | 'queued' | 'running' | 'done' | 'failed'
  total: number | null
  toProbe: number | null
  probed: number
  cooldownSkipped: number
  alive: number
  aliveUnique: number | null
  selector: string | null
  subscriptionId: number | null
  deprecated: boolean | null
  nodes: ClashNodeTestItem[]
  startedAt: string | null
  finishedAt: string | null
  error: string | null
}

export interface ProxyEventItem {
  id: number
  ts: string | null
  kind: string
  target: string | null
  proxyLabel: string | null
  statusCode: number | null
  durationMs: number | null
  error: string | null
}

export const proxiesApi = {
  list: () =>
    request<{ items: ProxyItem[]; strategy: ProxyStrategy; subscriptions: ProxySubscriptionItem[] }>(
      'GET',
      '/proxies',
    ),
  add: (url: string, label?: string) =>
    request<{ added: number; items: ProxyItem[] }>('POST', '/proxies', { url, label }),
  update: (id: number, payload: { enabled?: boolean; label?: string }) =>
    request<ProxyItem>('PUT', `/proxies/${id}`, payload),
  remove: (id: number) => request<{ removed: boolean }>('DELETE', `/proxies/${id}`),
  removeBatch: (ids: number[]) => request<{ removed: number }>('DELETE', '/proxies', { ids }),
  test: (id: number) => request<ProxyItem>('POST', `/proxies/${id}/test`),
  testAll: () => request<{ items: ProxyItem[] }>('POST', '/proxies/test_all'),
  setStrategy: (payload: Partial<ProxyStrategy>) =>
    request<ProxyStrategy>('PUT', '/proxies/strategy', payload),
  events: (limit = 100) => request<ProxyEventItem[]>('GET', `/proxies/events${toQuery({ limit })}`),
  // 订阅（clash / plain 双方式，长期保存）
  /** 显式取用完整订阅链接（列表里是掩码，编辑时才拉一次） */
  revealSubscriptionUrl: (id: number) =>
    request<{ id: number; url: string }>('GET', `/proxies/subscriptions/${id}/url`),
  addSubscription: (kind: 'clash' | 'plain', url: string, label?: string) =>
    request<{
      id: number
      kind: 'clash' | 'plain'
      url: string
      label: string | null
      nodes?: number
      traffic?: string | null
      cached?: boolean
      warning?: string
      kernelInstalled?: boolean
      kernelVersion?: string | null
      /** 订阅有效且导入时处于默认直连：已自动切到代理优先 */
      strategySwitched?: boolean
    }>('POST', '/proxies/subscriptions', { kind, url, label }),
  removeSubscription: (id: number) =>
    request<{ removed: boolean }>('DELETE', `/proxies/subscriptions/${id}`),
  /** 编辑订阅：改名 + 换链接（换链接的 clash 订阅保存即自动重拉，synced=true） */
  updateSubscription: (id: number, payload: { label?: string; url?: string; autoRefresh?: boolean }) =>
    request<{
      id: number
      kind: 'clash' | 'plain'
      url: string
      label: string | null
      synced: boolean
      nodes?: number | null
      traffic?: string | null
      alive?: number
      total?: number
      restarted?: boolean
      warning?: string
    }>('PUT', `/proxies/subscriptions/${id}`, payload),
  refreshSubscriptionTraffic: (id: number) =>
    request<{ id: number; traffic: string }>('POST', `/proxies/subscriptions/${id}/refresh`),
  syncSubscription: (id: number) =>
    request<{
      id: number
      label: string | null
      nodes: number | null
      traffic: string | null
      alive: number
      total: number
      usedCache: boolean
      restarted: boolean
      /** 订阅有效且重拉时处于默认直连：已自动切到代理优先 */
      strategySwitched?: boolean
    }>('POST', `/proxies/subscriptions/${id}/sync`),
  importSubscription: (id: number) =>
    request<{
      fetched: number
      added: number
      skipped: number
      checked?: number
      alive?: number
      /** 订阅有效且导入时处于默认直连：已自动切到代理优先 */
      strategySwitched?: boolean
    }>('POST', `/proxies/subscriptions/${id}/import`),
  clashStatus: () => request<ClashStatus>('GET', '/proxies/clash'),
  clashInstall: () =>
    request<{ ok: boolean; path?: string; version?: string; error?: string }>(
      'POST',
      '/proxies/clash/install',
    ),
  clashInstallProgress: () =>
    request<{
      running: boolean
      phase: string | null
      percent: number | null
      received: number
      total: number | null
      source: string | null
      via: string | null
      error: string | null
      ok: boolean
    }>('GET', '/proxies/clash/install/progress'),
  clashStart: (subscriptionId?: number) =>
    request<ClashStatus>('POST', '/proxies/clash/start', { subscriptionId }),
  clashSwitch: (subscriptionId: number) =>
    request<ClashSwitchResult>('POST', '/proxies/clash/switch', { subscriptionId }),
  /** 内核未运行时记录订阅行点选（跨页面与重启保留，启动缺省用它） */
  clashSelect: (subscriptionId: number) =>
    request<{ selected: number }>('POST', '/proxies/clash/select', { subscriptionId }),
  clashTestStart: () => request<ClashTestProgress>('POST', '/proxies/clash/test'),
  clashTestProgress: () => request<ClashTestProgress>('GET', '/proxies/clash/test/progress'),
  clashStop: () => request<ClashStatus>('POST', '/proxies/clash/stop'),
}

// ─── alerts ──────────────────────────────────────────────

export interface PriceAlertItem {
  id: number
  appid: number
  gameName: string
  /** 封面（库内 header_image，缺档由服务端回退 Steam CDN 拼图） */
  gameHeader: string
  region: string
  /** 金额按 config.currency 的百分之一计，未标币种沿用人民币分。折扣为百分数。 */
  targetType: string
  targetValue: number | null
  active: boolean
  createdAt: string | null
  lastTriggeredAt: string | null
  config: PriceAlertConfig | null
  repeatMode: 'once' | 'cooldown' | 'always'
  repeatHours: number
}

export interface PriceAlertConfig { currency?: string; windowDays?: number | null; subId?: number; editionLabel?: string }
export interface PriceAlertDraft {
  appid: number
  region: string
  targetType: string
  targetValue?: number
  config?: PriceAlertConfig | null
  repeatMode?: 'once' | 'cooldown' | 'always'
  repeatHours?: number
}

export interface NotificationCondition {
  code: string
  passed: boolean
  actual?: unknown
  expected?: unknown
}

export interface RuleEvaluation {
  matched: boolean
  conditions: NotificationCondition[]
  exclusions: NotificationCondition[]
  comparison: { baselineLow?: number | null; previousPrice?: number | null; firstAt?: string | null; lastAt?: string | null; points?: number; complete: boolean; windowDays?: number | null }
  observed: { appid?: number; gameName?: string; region?: string; subId?: number; editionLabel?: string; currency?: string | null; price?: number | null; originalPrice?: number | null; discount?: number | null; observedAt?: string | null; thresholdBasis?: string }
  labels: string[]
}

export interface FeaturedConfig {
  scope: string[]
  minDiscount: number | null
  minSavings: number | null
  maxPrice: number | null
  lowMode: 'any' | 'low' | 'new_low'
  allowFullPrice: boolean
  minPositiveRate: number | null
  minReviews: number | null
  missingReviews: 'include' | 'exclude'
  includeOwned: boolean
  includeIgnored: boolean
  sort: string
  windowDays: number | null
}

export interface FeaturedPreview {
  items: RuleEvaluation[]
  matched: number
  total: number
  config: FeaturedConfig
  exclusions?: NotificationCondition[]
}

export interface AlertEventItem {
  id: number
  alertId: number
  details?: { editionLabel?: string; subId?: number }
  appid: number
  gameName: string
  /** 封面（同规则列表口径） */
  gameHeader: string
  region: string
  /** 触发时该区货币最小单位（原始快照） */
  price: number | null
  /** 触发时刻人民币分快照；旧事件无快照为 null（前端回退 priceText） */
  priceCny: number | null
  /** 本币价文本（如 "$59.99"），服务端按区币种格式化 */
  priceText: string
  triggeredAt: string | null
  notified: boolean
}

export const alertsApi = {
  list: () => request<PriceAlertItem[]>('GET', '/alerts'),
  add: (appid: number, region: string, targetType: string, targetValue?: number, options: Partial<PriceAlertDraft> = {}) =>
    request<PriceAlertItem>('POST', '/alerts', { ...options, appid, region, targetType, targetValue }),
  update: (id: number, payload: Partial<PriceAlertDraft> & { active?: boolean }) =>
    request<PriceAlertItem>('PUT', `/alerts/${id}`, payload),
  preview: (payload: PriceAlertDraft) => request<RuleEvaluation>('POST', '/alerts/preview', payload),
  featuredPreview: (featured: FeaturedConfig, region?: string) =>
    request<FeaturedPreview>('POST', '/alerts/featured/preview', { featured, region }),
  remove: (id: number) => request<{ removed: boolean }>('DELETE', `/alerts/${id}`),
  events: (limit = 50) => request<AlertEventItem[]>('GET', `/alerts/events${toQuery({ limit })}`),
  removeEvent: (id: number) => request<{ removed: boolean }>('DELETE', `/alerts/events/${id}`),
  /** 清空全部触发历史，返回删除条数 */
  clearEvents: () => request<{ removed: number; protected: number }>('DELETE', '/alerts/events'),
  getSmtp: () => request<SmtpConfig>('GET', '/alerts/smtp'),
  updateSmtp: (payload: SmtpConfigPayload) => request<SmtpConfig>('PUT', '/alerts/smtp', payload),
  /** 连通性测试：按表单当前值发测试邮件（密码空 = 用已存密码） */
  testSmtp: (payload: SmtpConfigPayload) => request<{ ok: boolean }>('POST', '/alerts/smtp/test', payload),
  // 游戏搜索
  search: (q: string, region?: string) =>
    request<{ items: GameSearchResult[]; error?: string }>('GET', `/alerts/search${toQuery({ q, region })}`),
}

export interface SmtpConfig {
  host: string
  port: number
  user: string
  password: string
  hasPassword: boolean
  toAddr: string
  useSsl: boolean
}

export interface SmtpConfigPayload {
  host: string
  port: number
  user: string
  password: string
  toAddr: string
  useSsl: boolean
}

export interface GameSearchResult {
  appid: number
  name: string
  nameEn: string
  isFree: boolean
}

// ─── rates ───────────────────────────────────────────────

export interface RateItem {
  currency: string
  rateToCny: number
  fetchedAt: string | null
}

export interface RateHistoryItem {
  date: string
  rateToCny: number
  source: string | null
  fetchedAt: string | null
}

// ─── notifications（价格事件通知）─────────────────────────────

/** 通知类别：用户面分类，一个类别覆盖多个内部事件类型（内部枚举不出界面） */
export interface NotificationCategory {
  key: string
  label: string
  enabled: boolean
  /** 该类别覆盖的内部事件类型数量（只用于展示说明） */
  eventTypes: number
}

export interface NotificationPrefs {
  enabled: boolean
  quietEnabled: boolean
  quietStart: string
  quietEnd: string
  includeDetails: boolean
  /** 单条候选最多投递次数 */
  maxAttempts: number
  categories: NotificationCategory[]
  manualRegion: string | null
  digestTime: string
  digestWeekday: number
  featured: FeaturedConfig
  region: { region: string | null; source: string; currency?: string | null; currencySource?: string | null }
  types: { key: string; label: string; category: string; enabled: boolean; frequency: NotificationFrequency }[]
  delivery?: { kind: 'smtp' | 'plugin'; configured: boolean; name?: string }
  /** SMTP 的可公开部分：不含密码 / 授权码 */
  smtp: {
    configured: boolean
    complete: boolean
    host: string
    port: number
    userMasked: string
    hasPassword: boolean
    useSsl: boolean
  }
  lastDelivery: {
    status: string
    at: string | null
    attempts: number
    reason: string | null
    retryable: boolean
  } | null
}

export interface NotificationPrefsUpdate {
  enabled?: boolean
  quietEnabled?: boolean
  quietStart?: string
  quietEnd?: string
  includeDetails?: boolean
  /** 只传要改的类别，后端按已知类别合并 */
  categories?: Record<string, boolean>
  manualRegion?: string | null
  digestTime?: string
  digestWeekday?: number
  featured?: Partial<FeaturedConfig>
  types?: Record<string, Partial<{ enabled: boolean; frequency: NotificationFrequency }>>
}

export type NotificationFrequency = 'immediate' | 'daily' | 'weekly' | 'off'
export interface NotificationCandidate {
  id: number
  appid: number
  sourceKind: string
  eventType: string
  eventLabel: string
  region: string | null
  status: string
  reason: string | null
  attempts: number
  createdAt: string | null
  dueAt: string | null
  deliveredAt: string | null
  verificationCode?: string
  payload: { gameName?: string; subId?: number; editionLabel?: string; price?: number | null; currency?: string | null; observedAt?: string | null; current?: RuleEvaluation['observed']; evaluation?: RuleEvaluation; rule?: PriceAlertDraft; labels?: string[] }
}

export interface NotificationStats {
  total: number
  delivered: number
  pending: number
  suppressed: number
  sending: number
  unknown: number
  failed: number
  /** 失败里还能再试的（临时故障且未到次数上限） */
  retryable: number
  /** 已经永久放弃的（凭据/配置错误或次数用尽） */
  permanent: number
  attempts: number
  maxAttempts: number
  byStatus: Record<string, { count: number; attempts: number }>
}

export const notificationsApi = {
  prefs: () => request<NotificationPrefs>('GET', '/notifications/prefs', undefined, { noCache: true }),
  updatePrefs: (payload: NotificationPrefsUpdate) =>
    request<NotificationPrefs & { ok: boolean }>('PUT', '/notifications/prefs', payload),
  candidates: (limit = 100) => request<{ items: NotificationCandidate[] }>('GET', `/notifications/candidates${toQuery({ limit })}`, undefined, { noCache: true }),
  /** 连通性测试：与 Price Event / Candidate / Cycle 无关，不写任何业务数据 */
  test: () => request<{ ok: boolean }>('POST', '/notifications/test'),
  stats: () => request<NotificationStats>('GET', '/notifications/stats'),
  /** 内容链事实通知（顶部状态胶囊轮询）：afterId 缺省 = 只对齐游标不回历史 */
  facts: (afterId?: number) =>
    request<FactNoticeBatch>(
      'GET',
      afterId != null ? `/notifications/facts?afterId=${afterId}` : '/notifications/facts',
      undefined,
      { noCache: true },
    ),
}

export type InboxCategory = 'all' | 'new_low' | 'low_match' | 'drop' | 'discount' | 'free' | 'watch_update' | 'system_error'

export interface InboxItem {
  id: string
  category: Exclude<InboxCategory, 'all'>
  eventType: string
  appid?: number | null
  gameName?: string
  nameEn?: string
  headerImage?: string
  region?: string
  beforePriceText?: string
  afterPriceText?: string
  source: string
  title: string
  detail?: string
  occurredAt: string
  unread: boolean
  actionRoute: string
  /** 站外领取页；有值时在系统浏览器打开，不做站内跳转。 */
  actionUrl?: string
  retryable?: boolean
  jobId?: number | null
  jobKind?: string | null
}

/** 收件箱里的一类消息：同类收拢成一组，每类各自保留最近记录。 */
export interface InboxGroup {
  category: Exclude<InboxCategory, 'all'>
  items: InboxItem[]
  unreadCount: number
  /** 该类还有更早的记录未列出。 */
  hasMore: boolean
}

/** 收件箱列表与是否还有更早的记录。 */
export interface InboxPage {
  items: InboxItem[]
  unreadCount: number
  readAt: string | null
  hasMore: boolean
}

export const inboxApi = {
  list: (category: InboxCategory = 'all', limit = 60) =>
    request<InboxPage>(
      'GET',
      `/inbox${toQuery({ category, limit })}`,
      undefined,
      { noCache: true },
    ),
  listGrouped: (limit = 20) =>
    request<{ groups: InboxGroup[]; unreadCount: number; readAt: string | null }>(
      'GET',
      `/inbox${toQuery({ grouped: 1, limit })}`,
      undefined,
      { noCache: true },
    ),
  markRead: () => request<{ ok: boolean; readAt: string }>('POST', '/inbox/read'),
}

/** 一条内容链事实变化（HB 当月包换新 / Epic 喜加一轮换 / 成就域同步事实）。
 *  文案由前端按 source+kind 映射词条现译，后端只发结构化事实。 */
export interface FactNotice {
  id: number
  source: 'hb_choice' | 'epic_free' | 'achievements' | string
  kind:
    | 'bundle_changed'
    | 'free_rotation'
    | 'level_up'
    | 'challenge_completed'
    | 'achievement_unlocked_batch'
    | string
  /** 消费参数：HB = {label, productName, count}；Epic = {count, appid?, titles[]}；
   *  成就 = {fromLevel, toLevel} / {challengeId} / {count, appid?, titles[]} */
  data: {
    label?: string
    productName?: string
    count?: number
    appid?: number
    titles?: string[]
    fromLevel?: number
    toLevel?: number
    challengeId?: string
  } | null
  occurredAt: string | null
}

export interface FactNoticeBatch {
  latestId: number
  items: FactNotice[]
}

/** 历史窗口档位（null = 档案全量） */
export type RateRange = '1mo' | '6mo' | '1y' | '5y' | '10y' | 'all'

/**
 * 汇率时间窗。
 *
 * **存 `labelKey` 不存 `label`**：模块级常量只在模块加载时求值一次，值里写死
 * 译文会把语言冻在首次加载那一刻（冻结陷阱），写死 `t()` 同理。存 key、渲染期
 * `t(r.labelKey)` 现取——`stores/familyLib.ts` 的 `statusKey`、各视图的 `*Key`
 * 常量表都是同一形状。对应关系只在此处定义一份，视图不另存映射。
 */
export const RATE_RANGES: { id: RateRange; labelKey: MessageKey }[] = [
  { id: '1mo', labelKey: 'rates.range.oneMonth' },
  { id: '6mo', labelKey: 'rates.range.sixMonths' },
  { id: '1y', labelKey: 'rates.range.oneYear' },
  { id: '5y', labelKey: 'rates.range.fiveYears' },
  { id: '10y', labelKey: 'rates.range.tenYears' },
  { id: 'all', labelKey: 'rates.range.all' },
]

export interface RateHistoryGaps {
  historyStart: string
  horizon: string
  totalDays: number
  totalPairs: number
  windows: { start: string; end: string; days: number }[]
}

export interface RateHistoryRepairResult {
  status: 'ok' | 'no_gaps' | 'dry_run' | 'provider_error'
  historyStart: string
  windowsPlanned: number
  requests: number
  written: number
  error?: string
}

export const ratesApi = {
  list: () => request<{ rates: RateItem[] }>('GET', '/rates'),
  refresh: () =>
    request<{ source: string; count: number; fetchedAt: string }>('POST', '/rates/refresh'),
  history: (currency = 'USD', range: RateRange = 'all') =>
    request<RateHistoryItem[]>('GET', `/rates/history${toQuery({ currency, range })}`),
  historyGaps: (start?: string) =>
    request<RateHistoryGaps>('GET', `/rates/history/gaps${toQuery({ start })}`, undefined, {
      noCache: true,
    }),
  setHistoryStart: (start: string) =>
    request<{ historyStart: string }>('PUT', '/rates/history/start', { start }),
  repairHistory: (start?: string) =>
    request<RateHistoryRepairResult>(
      'POST',
      `/rates/history/repair${toQuery({ start })}`,
      undefined,
      { timeoutMs: 180_000 },
    ),
}

// ─── bills（完整账单分析）────────────────────────────────

export interface BillImportItem {
  id: number
  steamId: string | null
  nickname: string
  sourceFile: string
  importedAt: string | null
  gameNetFen: number
  gameSpendFen: number
  gameRefundFen: number
  orders: number
  fxMissing: number
}

/** 混合支付拆分段（Steam 导出原文：支付渠道 pm + 渠道金额 amount） */
export interface BillPaymentPart {
  pm: string
  amount: string
}

export interface BillTxItem {
  id: number
  date: string
  txType: string
  items: string[]
  currency: string
  amount: number
  sign: number
  cnyFen: number | null
  fxRate: number | null
  fxNote: string
  payment: string
  discountPct: string
  origPrice: number | null
  /** 交易后钱包余额（Steam 账单原文，含区币符号） */
  walletBalance: string | null
  /** 商店区基准价原文（Steam 新版账单基准价列；与 origPrice 折前原价数值不同源） */
  basePrice: string | null
  /** 混合支付拆分（原文金额） */
  paymentParts: BillPaymentPart[] | null
  /** 送出礼物的受赠人（可多个） */
  giftTo: string[] | null
  isGift: boolean
  isRefund: boolean
  origIsGift: boolean
}

export interface BillTopupItem {
  id: number
  date: string
  desc: string
  currency: string
  amount: number
  sign: number
  cnyFen: number | null
  fxRate: number | null
  payment: string
  txType: string
  isRefund: boolean
}

export interface BillCdkItem {
  id: number
  name: string
  /** 许可 appid（steam_fetch 从名称列商店链接提取；老快照/外部导出为 null） */
  appid: number | null
  date: string
  /** free = 免费入库（只展示不计价） */
  acq: 'cdk' | 'gift' | 'free'
  acqLabel: string
  manualFen: number | null
}

interface BillPeriod {
  netFen: number
  spendFen: number
  refundFen: number
  orders: number
  fxMissing: number
  ingame: { spendFen: number | null; sharePct: number | null; orders: number; missing: number }
}

export interface BillSummary extends BillPeriod {
  txCount: number
  buyTotalFen: number
  buyRefundFen: number
  giftTotalFen: number
  giftRefundFen: number
  selfNetFen: number
  giftNetFen: number
  quotaFen: number
  accountValueFen: number
  cdkPriced: number
  cdkTotalFen: number
  topupNetFen: number
  topupSpendFen: number
  topupRefundFen: number
}

export interface BillYearStat extends BillPeriod {
  year: string
  count: number
  months: Record<string, { netFen: number; count: number }>
}

export interface BillMonthStat {
  month: string
  netFen: number
  spendFen: number
  refundFen: number
  count: number
}

export interface BillOverview {
  id: number
  steamId: string | null
  nickname: string
  avatar: string
  sourceFile: string
  importedAt: string | null
  warnings: string[]
  summary: BillSummary
  years: BillYearStat[]
  monthSeries: BillMonthStat[]
  topupByCurrency: { currency: string; total: number; cnyFen: number; count: number }[]
  purchaseDiscounts: Record<'full' | 'under25' | 'from25' | 'from50' | 'from75' | 'unknown', number>
  market: {
    byCurrency: { currency: string; income: number; expense: number; net: number }[]
    unclassified: number
  } | null
  counts: { gameTxs: number; topupTxs: number; cdkGames: number; cdk: number; gift: number; free: number }
}

export interface BillSyncResult {
  importId: number
  steamId?: string | null
  nickname: string
  gameTxs: number
  topupTxs: number
  cdkGames: number
  fxMissing: number
  warnings: string[]
  replaced?: number
  ok: true
  status?: never
  historyRows: number
  licenseRows: number
}

export interface BillSyncSnapshot {
  running: boolean
  steamId?: string
  ok?: boolean
  status?: string
  error?: string
  syncedAt?: string
  importId?: number
  nickname?: string
  gameTxs?: number
  topupTxs?: number
  cdkGames?: number
  fxMissing?: number
  historyRows?: number
  licenseRows?: number
  replaced?: number
  /* 同步进行中的实时进度（sync_bills 的 _progress 回调写入快照） */
  stage?: 'identity' | 'history' | 'licenses' | 'import'
  pages?: number
  rows?: number
}

export interface BillTxQuery {
  year?: string
  month?: string
  txType?: string
  search?: string
  limit?: number
  offset?: number
}

export const billsApi = {
  listImports: () => request<{ imports: BillImportItem[] }>('GET', '/bills/imports'),
  syncBills: (steamId?: string) =>
    request<BillSyncResult | { ok: false; status: 'busy' }>('POST', `/bills/sync${toQuery(steamId ? { steam_id: steamId } : {})}`),
  syncStatus: () => request<BillSyncSnapshot>('GET', '/bills/sync'),
  removeImport: (id: number) =>
    request<{ deleted: boolean; importId: number }>('DELETE', `/bills/imports/${id}`),
  overview: (id: number) => request<BillOverview>('GET', `/bills/imports/${id}/overview`),
  gameTxs: (id: number, q: BillTxQuery = {}) =>
    request<{ total: number; rows: BillTxItem[]; limit: number; offset: number }>(
      'GET',
      `/bills/imports/${id}/game-txs${toQuery({ year: q.year, month: q.month, txType: q.txType, search: q.search, limit: q.limit, offset: q.offset })}`,
    ),
  topupTxs: (id: number, limit = 200, offset = 0) =>
    request<{ total: number; rows: BillTopupItem[]; limit: number; offset: number }>(
      'GET',
      `/bills/imports/${id}/topup-txs${toQuery({ limit, offset })}`,
    ),
  cdks: (id: number, q: { acq?: string; search?: string; limit?: number; offset?: number } = {}) =>
    request<{ total: number; rows: BillCdkItem[]; limit: number; offset: number }>(
      'GET',
      `/bills/imports/${id}/cdk${toQuery({ acq: q.acq, search: q.search, limit: q.limit, offset: q.offset })}`,
    ),
  setCdkPrice: (cdkId: number, manualFen: number | null) =>
    request<BillCdkItem>('PUT', `/bills/cdk/${cdkId}/price`, { manualFen }),
}

// ─── redeem（CDK 批量激活 + 免费产品领取）────────────────────────

export interface RedeemResultItem {
  code?: string
  subid?: number
  appid?: number
  status: 'ok' | 'own' | 'fail'
  detail: string
  subId: string
  subName: string
  /** Steam 返回原文（CDK 激活结果专有，前端"展开原文"核对用） */
  raw?: string
}

export interface RedeemBatchResult {
  results: RedeemResultItem[]
  ok: number
  own: number
  fail: number
}

export interface RedeemQuota {
  hasCookie: boolean
  hasSessionId: boolean
  /** 当前绑定账号 SteamID（激活计数按账号独立） */
  steamId: string
  /** 该账号 30 分钟窗口内已用激活次数 */
  used: number
  limit: number
}

export interface RedeemActivationRow {
  id: number
  /** 记录时间（本地时区 "YYYY-MM-DD HH:mm:ss"） */
  createdAt: string
  /** cdk=激活码激活 · free=免费领取 */
  kind: 'cdk' | 'free'
  status: 'ok' | 'own' | 'fail'
  /** 激活码原文（免费领取行为空） */
  key: string
  subId: string
  subName: string
  /** 结果说明 / 失败原因 */
  detail: string
  steamId: string
}

export interface RedeemActivationList {
  total: number
  rows: RedeemActivationRow[]
}

export const redeemApi = {
  activateKeys: (keys: string[]) =>
    request<RedeemBatchResult>('POST', '/redeem/keys', { keys }),
  quota: () => request<RedeemQuota>('GET', '/redeem/quota'),
  activations: (q: { limit?: number; offset?: number; status?: string; q?: string; key?: string } = {}) =>
    request<RedeemActivationList>(
      'GET',
      `/redeem/activations${toQuery({ limit: q.limit, offset: q.offset, status: q.status, q: q.q, key: q.key })}`,
      undefined,
      { noCache: true },
    ),
}

// ─── metadata（Epic 喜加一展示链：仪表盘卡片）───

export interface EpicOffer {
  title: string
  /** Epic 中文标题，可能为空（回落 title） */
  titleCn: string
  /** Steam appid（标记链另行落库；展示卡不依赖） */
  appid: number | null
  /** 白送起止日（YYYY-M-D 无前导零，UTC 日期） */
  start: string
  end: string
  /** true = 下周预告（尚未开始） */
  upcoming: boolean
  /** 横版封面（空串 = 素材缺失，卡片渲染占位底） */
  image: string
  /** Epic 商店页（新开窗口直达领取） */
  url: string
  /** 原价文案（中文区响应，如 "¥68.00"；划线展示） */
  priceOriginal: string
}

export interface EpicMobileOffer {
  /** 游戏名（sandbox 探测官方直出）；null = breaker 兜底（名称在图里） */
  title: string | null
  /** 立绘（促销元素官方封面或 CMS breaker 图） */
  image: string
  /** 领取入口：结账直链 / 移动商品页 / 官方移动商店页 */
  url: string
  /** 截止日 YYYY-M-D（零填充；breaker 兜底时 null） */
  end: string | null
  /** 原价文案如 "$4.99"（划线展示） */
  worth: string | null
  /** 数据来源：epic=官方数据探测真名真链 / breaker=兜底立绘 */
  source: 'epic' | 'breaker'
  /** false = 入口不是一键领取（官方未公开该期移动 offer，只能去移动商店页
   *  在 App 内领取）；true = 登录后直达结算或带「免费」按钮的商品页 */
  direct?: boolean
}

export interface EpicOffersPayload {
  ok: boolean
  offers: EpicOffer[]
  /** 移动端每周白送（sandbox offers 探测，breaker 立绘兜底）；null = 未取到 */
  mobile: EpicMobileOffer | null
  /** 北京时间 ISO（卡片「更新于」；快照态为上次抓取时刻） */
  fetchedAt: string | null
  /** true = 本次响应来自缓存（含进程重启后的落库快照） */
  cached?: boolean
  /** true = 快照已过期、后台正在刷新（前端短轮询届时自动覆盖） */
  stale?: boolean
}

export const metadataApi = {
  status: () => request<{
    counts: { isEpic: number; isHb: number; xgpTier: number; bundleCount: number }
    bartervg: { fetchedAt: string | null }
    files: { epic: string; hb: string; xgpTiered: string; xgpLinks: string }
    sourceDir: string
  }>('GET', '/metadata/status', undefined, { noCache: true }),
  refreshBundleCounts: () =>
    request<{ ok: boolean; updated?: number }>('POST', '/metadata/bundles/refresh', undefined, { timeoutMs: 120_000 }),
  importLocal: (source: 'epic' | 'hb' | 'xgp') =>
    request<{ ok: boolean; updated?: number; inSource?: number; error?: string }>('POST', '/metadata/import', { source }),
  /** 当期 + 预告白送元素；后端快照缓存 30 分钟（冷启动先回快照 + 后台刷新）；
   *  force=true 绕过缓存现拉（手动强刷） */
  epicOffers: (opts?: { noCache?: boolean; force?: boolean }) =>
    request<EpicOffersPayload>(
      'GET',
      opts?.force ? '/metadata/epic/offers?force=true' : '/metadata/epic/offers',
      undefined,
      opts,
    ),
  /** 当月 HB Choice 游戏清单（只读本地数据库；ok=false = 尚未入库） */
  hbChoiceOffers: () => request<HbChoiceOffersPayload>('GET', '/metadata/hb/offers'),
  hbHistory: (months: number, refresh = false) =>
    request<HbArchive>(refresh ? 'POST' : 'GET',
      `/metadata/hb/history${refresh ? '/refresh' : ''}?months=${months}`, undefined,
      { noCache: true, timeoutMs: 180_000 }),
  hbBundles: (source: StoreSource = 'hb') => request<HbStore>('GET', `/metadata/${source}/bundles`, undefined, { noCache: true }),
  hbRefreshBundles: (slug?: string, source: StoreSource = 'hb') =>
    request<HbStore>('POST', `/metadata/${source}/bundles${slug ? '/' + encodeURIComponent(slug) : ''}/refresh`,
      undefined, { timeoutMs: 180_000 }),
  hbSeen: (slug: string, source: StoreSource = 'hb') =>
    request<HbStore>('POST', `/metadata/${source}/bundles/${encodeURIComponent(slug)}/seen`),
  /** 手动强刷 HB 当月包（重新抓 membership 页解析打标，绕过月包判重） */
  hbRefresh: () => request<HbRefreshPayload>('POST', '/metadata/hb/refresh'),
  /** 正在赠送中的 Steam 限时免费（只读本地数据库；offers 空 = 无赠送，模块整块隐藏） */
  steamFreeOffers: () => request<SteamFreeOffersPayload>('GET', '/metadata/steam/offers'),
}

export interface SteamFreeOffer {
  appid: number
  name: string
  /** Steam 横版封面 */
  headerImage: string | null
  /** 国区原价（分，赠送期划线展示） */
  originalPriceFen: number | null
  /** 赠送结束 Unix 秒（Steam free_to_keep_ends） */
  endTs: number
}

export interface SteamFreeOffersPayload {
  ok: boolean
  offers: SteamFreeOffer[]
  /** 北京时间 ISO */
  fetchedAt: string | null
}

export interface HbMonth {
  period: string
  games: HbChoiceGame[]
}

export interface HbArchive {
  months: HbMonth[]
  running: boolean
}

export type StoreSource = 'hb' | 'fanatical' | 'gmg'

export interface HbStoreGame {
  savedMembers?: boolean
  steamTitle?: string
  freeStarter?: boolean
  editionUnknown?: boolean
  productUrl?: string
  collection?: boolean
  members?: HbStoreGame[]
  title: string
  appid: number | null
  catalogued?: boolean
  image: string
  platform: string
}

export interface HbOffer {
  slug: string
  title: string
  url: string
  image: string
  startsAt: string
  endsAt: string
  sold: number | null
  seen: boolean
  updatedAt: string
  tiers: { price: number; currency: string; games: HbStoreGame[]; prices?: Record<string, number>; pick?: number }[]
}

export interface HbStore {
  refreshFailed?: boolean
  automatic: boolean
  items: HbOffer[]
  updatedAt: string
  busy: boolean
  failed: string[]
}

export interface HbChoiceGame {
  retailCurrency?: string
  appid: number
  /** games 行名（占位行 = HB 侧标题） */
  name: string
  /** Steam 横版封面；null = 占位行待回补（卡片渲染占位底） */
  headerImage: string | null
  /** 国区现价（分）；null = 无价格行 */
  priceFen: number | null
  /** Steam 国区原价或其他平台原币价格，均以百分之一为单位 */
  originalPriceFen: number | null
  discount: number
  /** 非 CN 区最低 CNY 分（games.min_cny_fen 预计算列）；null = 无 */
  lowestCnyFen: number | null
  /** 非 Steam 平台标识（blizzard/epic/ubisoft/gog/origin/ea/itch/drm-free…原值，
   *  展示层本地化）；Steam 游戏无此字段。appid=0（非 Steam 游戏无 Steam 页面） */
  platform?: string
}

export type HbChoiceOffersPayload = { ok: false; error: string } | {
  ok: true
  /** 当月标签（与 games.hb_data 同一约定，如 "HB慈善包26年9月包"） */
  label: string
  machineName: string | null
  productName: string | null
  /** 当月包页（machineName 推导 /membership/{Month}-{Year}；无游标回落订阅主页） */
  monthUrl: string
  /** 跳过本月直达页（官方 secureArea，未登录跳登录页） */
  skipUrl: string
  settingsUrl: string
  games: HbChoiceGame[]
}

export type HbRefreshPayload = { skipped: string; ok?: never } | {
  ok: boolean
  /** true = 月包标识未变且未强刷，跳过打标 */
  skipped?: boolean
  /** 本轮新标记的条目（appid + 官方条目名） */
  marked?: { appid: number; title: string }[]
  /** 未能匹配出 appid 的条目名（次日自动重试） */
  unresolved?: string[]
  /** 刷新失败的用户可见原因（ok=false 时下发） */
  error?: string
}

// ─── 成就殿堂（奖杯）────────────────────────────────────

export type RarityTier = 'ultra' | 'very_rare' | 'rare' | 'uncommon' | 'common' | 'unknown'

/** 游戏行来源：owned=本号已购；shared=库外（家庭共享等）；manual=手动补录 */
export type AchievementSource = 'owned' | 'shared' | 'manual'

export interface AchievementAccount {
  steamid: string
  personaName: string
  avatarUrl: string
  isPrimary: boolean
  isActive: boolean
  /** bound=本地已绑账号（有 Cookie）；family=主账号所在家庭组成员 */
  relation: 'bound' | 'family'
}

export interface AchievementSummary {
  hasCredential: boolean
  steamid: string
  /** 白金（全成就）游戏数 */
  platinum: number
  /** 有成就系统的游戏数（含库外） */
  gamesWithAchievements: number
  /** 有游玩时长的游戏数 */
  playedGames: number
  totalAchievements: number
  unlockedAchievements: number
  completionRate: number
  totalPlaytimeMin: number
  /** 其中库外（家庭共享等）：游戏数 / 已获得成就数 / 白金数 */
  externalGames: number
  externalUnlocked: number
  externalPlatinum: number
  lastSyncedAt: string | null
  /** 白金殿堂陈列（按达成日期新→旧） */
  platinums: {
    appid: number
    name: string
    headerImage: string
    playtimeMin: number
    total: number
    /** 白金时刻 epoch 秒；0 = 未知 */
    date: number
    source: AchievementSource
  }[]
  /** 最稀有成就（已获得，按全服占比升序） */
  rarest: AchievementRow[]
  /** 最近解锁（按时间降序） */
  recentUnlocks: AchievementRow[]
  /** 接近白金（完成度 ≥ 门槛，按完成度降序） */
  nearCompletion: {
    appid: number
    name: string
    headerImage: string
    unlocked: number
    total: number
    percent: number
    remaining: number
    playtimeMin: number
    source: AchievementSource
  }[]
  /** 已获得成就的稀有度分布 */
  rarityBuckets: { tier: RarityTier; count: number }[]
  playtimeTop: { appid: number; name: string; playtimeMin: number }[]
  unlockTimeline: { month: string; count: number }[]
}

/** 汇总模块里的成就行（最稀有 / 最近解锁共用） */
export interface AchievementRow {
  appid: number
  name: string
  imageName: string
  icon: string | null
  globalPercent: number | null
  /** 解锁 epoch 秒 */
  unlockTime: number
  gameName: string
}

export type AchievementGameFilter = 'trophy' | 'platinum' | 'progress' | 'external' | 'all'
export type AchievementGameSort = 'playtime' | 'progress' | 'recent' | 'name'

export interface AchievementGameItem {
  appid: number
  name: string
  headerImage: string | null
  playtimeMin: number
  lastPlayed: number
  total: number
  unlocked: number
  /** 还差几枚（未解锁数） */
  remaining: number
  percent: number
  platinum: boolean
  source: AchievementSource
  /** 是否在本人已购库里（false = 库外：家庭共享等，时长未知） */
  owned: boolean
}

export interface AchievementGamesPayload {
  games: AchievementGameItem[]
  count: number
}

export interface AchievementItem {
  imageName: string
  name: string
  description: string
  icon: string | null
  iconGray: string | null
  /** 全服解锁占比 0~100；null = 未取到 */
  globalPercent: number | null
  rarity: RarityTier
  achieved: boolean
  /** 解锁 epoch 秒；0 = 未解锁 */
  unlockTime: number
}

export interface AchievementDetailPayload extends AchievementGameItem {
  /** 白金达成时刻 epoch 秒；0 = 未白金 */
  perfectDate: number
  achievements: AchievementItem[]
}

export interface AchievementSyncSnapshot {
  running: boolean
  ok?: boolean | null
  stage?: string
  done?: number
  total?: number
  current?: string
  error?: string
  startedAt?: string
  syncedAt?: string
  /** 本轮同步的目标账号（多账号下用于判断状态是否属于当前所选账号） */
  steamid?: string
}

export const achievementsApi = {
  summary: (steamid = '') =>
    request<AchievementSummary>('GET', `/achievements/summary${toQuery({ steamid })}`),
  /** 可切换账号清单（已绑账号 + 家庭成员；不含凭证） */
  accounts: () => request<{ accounts: AchievementAccount[] }>('GET', '/achievements/accounts'),
  games: (filter: AchievementGameFilter, sort: AchievementGameSort, q = '', steamid = '') =>
    request<AchievementGamesPayload>(
      'GET',
      `/achievements/games${toQuery({ filter, sort, q, steamid })}`,
    ),
  gameDetail: (appid: number, steamid = '') =>
    request<AchievementDetailPayload>('GET', `/achievements/games/${appid}${toQuery({ steamid })}`),
  sync: (steamid = '') =>
    request<AchievementSyncSnapshot>('POST', `/achievements/sync${toQuery({ steamid })}`),
  syncStatus: () => request<AchievementSyncSnapshot>('GET', '/achievements/sync'),
  /** 猎手等级（经验流水在后端，等级纯派生；fresh 绕开时间窗缓存） */
  level: (steamid = '', fresh = false) =>
    request<LevelPayload>('GET', `/achievements/level${toQuery({ steamid })}`, undefined, {
      noCache: fresh,
    }),
  /** 挑战目录 + 进度（GET 即触发后端幂等重算） */
  challenges: (steamid = '', fresh = false) =>
    request<ChallengesPayload>('GET', `/achievements/challenges${toQuery({ steamid })}`, undefined, {
      noCache: fresh,
    }),
  /** 领取挑战奖励（409 = 未完成或已领取） */
  claimChallenge: (challengeId: string, steamid = '') =>
    request<ChallengeClaimResult>(
      'POST',
      `/achievements/challenges/${encodeURIComponent(challengeId)}/claim${toQuery({ steamid })}`,
    ),
  /** 锚定到具体成就的批注墙 */
  notes: (steamid = '', fresh = false) =>
    request<NotesPayload>('GET', `/achievements/notes${toQuery({ steamid })}`, undefined, {
      noCache: fresh,
    }),
  /** 保存批注；仅首次写入给 XP（后端按幂等键判定） */
  addNote: (payload: NoteWriteInput) =>
    request<NoteWriteResult>('POST', '/achievements/notes', payload),
  deleteNote: (appid: number, imageName: string, steamid = '') =>
    request<NoteRemoveResult>(
      'DELETE',
      `/achievements/notes/${appid}/${encodeURIComponent(imageName)}${toQuery({ steamid })}`,
    ),
  /** 多账号对比（steamids 缺省 = 后端取可切换账号前 4 个；上限 6） */
  compare: (steamids: string[] = [], fresh = false) =>
    request<ComparePayload>(
      'GET',
      `/achievements/compare${steamids.length ? toQuery({ steamids: steamids.join(',') }) : ''}`,
      undefined,
      { noCache: fresh },
    ),
  /** 最近解锁流（unlock_time 降序；limit ≤ 100） */
  feed: (limit = 30, steamid = '', fresh = false) =>
    request<FeedPayload>('GET', `/achievements/feed${toQuery({ limit, steamid })}`, undefined, {
      noCache: fresh,
    }),
}

// ─── 成就殿堂 · 猎手等级 / 挑战 / 批注 / 社交 ──────────────
// 曲线、段位、奖励数值全部由后端派生下发，前端只消费形状、不做本地推算。

/** 段位（后端按等级分档；legend 无下一档） */
export type LevelTier = 'bronze' | 'silver' | 'gold' | 'platinum' | 'legend'

/** 经验事件来源（与后端账本枚举同源，仅用于词条翻译，不参与前端推算） */
export type XpEventSource =
  | 'achievement_unlock'
  | 'platinum'
  | 'playtime_bucket'
  | 'streak_day'
  | 'challenge_claim'
  | 'comment'
  | 'baseline'

export interface LevelCurvePoint {
  level: number
  /** 升入该级所需经验 */
  costXp: number
  cumulativeXp: number
}

export interface LevelMilestone {
  level: number
  tier: LevelTier
  reached: boolean
}

export interface LevelBonus {
  kind: 'streak'
  multiplier: number
  streakDays: number
}

export interface LevelEvent {
  id: number
  source: XpEventSource
  xp: number
  multiplier: number
  createdAt: string
}

export interface LevelPayload {
  steamid: string
  level: number
  tier: LevelTier
  /** legend 之后无下一档：null */
  nextTier: LevelTier | null
  /** 本段位内进度 0~1 */
  tierProgress: number
  totalXp: number
  xpIntoLevel: number
  xpForNextLevel: number
  xpRemaining: number
  /** 本级内进度 0~1 */
  levelProgress: number
  /** 上一级花费（与下一级需要的差值构成「越升越贵」直读） */
  lastLevelCost: number
  /** 下一级成本相对上一级的增幅（0.092 = +9.2%） */
  nextCostGrowth: number
  /** 未来 6 级成本预览 */
  curvePreview: LevelCurvePoint[]
  milestones: LevelMilestone[]
  activeBonuses: LevelBonus[]
  /** 最近 10 条经验事件（不含机读备注） */
  recentEvents: LevelEvent[]
}

export type ChallengeTier = 'bronze' | 'silver' | 'gold'

export type ChallengeCategory =
  | 'milestone'
  | 'cumulative'
  | 'streak'
  | 'collection'
  | 'platinum'
  | 'comment'
  | 'social'

export type ChallengeStatus = 'active' | 'completed' | 'claimed'

export interface ChallengeItem {
  challengeId: string
  tier: ChallengeTier
  category: ChallengeCategory
  /** 目标值与奖励恒出自后端目录常量 */
  target: number
  progress: number
  rewardXp: number
  status: ChallengeStatus
  /** 已完成且未领取（后端判定，前端不复算） */
  claimable: boolean
  completedAt: string | null
  claimedAt: string | null
  updatedAt: string | null
}

export interface ChallengesSummary {
  total: number
  completed: number
  claimed: number
  claimable: number
}

export interface ChallengesPayload {
  steamid: string
  challenges: ChallengeItem[]
  summary: ChallengesSummary
}

export interface ChallengeClaimResult {
  challengeId: string
  status: 'claimed'
  xpGranted: number
  totalXp: number
  /** 涨级即时反馈（不依赖轮询） */
  level: { previous: number; current: number; leveledUp: boolean }
}

export type NoteMood = 'love' | 'wow' | 'hard' | 'fun'

export interface AchievementNoteItem {
  appid: number
  imageName: string
  content: string
  mood: NoteMood | null
  /** join 成就定义与游戏行的展示字段 */
  achievementName: string
  achievementIcon: string
  achievementGrayIcon: string
  gameName: string
  createdAt: string
  updatedAt: string
}

export interface NotesPayload {
  total: number
  notes: AchievementNoteItem[]
}

export interface NoteWriteInput {
  steamid: string
  appid: number
  imageName: string
  /** 上限 140 字（超出后端 400） */
  content: string
  mood?: NoteMood | null
}

export interface NoteWriteResult {
  note: AchievementNoteItem
  /** 仅首次写入 > 0；编辑重存为 0 */
  xpGranted: number
  firstForAchievement: boolean
}

export interface NoteRemoveResult {
  removed: boolean
}

export interface CompareAccount {
  steamid: string
  personaName: string
  avatarUrl: string
  relation: AchievementAccount['relation']
  level: number
  tier: LevelTier
  totalXp: number
  unlockedCount: number
  platinumCount: number
  playtimeMinutes: number
  challengesCompleted: number
  /** 稀有度分布（只含非空档，序与后端稀有度切点一致） */
  rarityBuckets: { tier: RarityTier; count: number }[]
}

export interface ComparePayload {
  accounts: CompareAccount[]
}

export interface FeedItem {
  appid: number
  imageName: string
  name: string
  iconUrl: string
  iconGrayUrl: string
  gameName: string
  /** 全服解锁占比 0~100；null = 未取到 */
  globalPercent: number | null
  rarity: RarityTier
  /** 解锁 epoch 秒 */
  unlockTime: number
}

export interface FeedPayload {
  items: FeedItem[]
}

// ─── 游戏生涯（称号 / 热力图 / 偏好画像 / 纪录 / 评语墙）──────────
// 后端只吐原始度量：称号阈值、评分权重与全部文案在前端（lib/careerTitles.ts
// 与词典），因此调阈值不用改接口。

/** 生涯里反复出现的游戏摘要（封面图始终来自 store header_image） */
export interface CareerGame {
  appid: number
  name: string
  headerImage: string | null
  playtimeMin: number
  unlocked: number
  total: number
  platinum: boolean
}

/** 时长/偏好排行行（标签、开发商、发行商、系列） */
export interface CareerTasteRow {
  games: number
  playtimeMin: number
  platinum: number
  tag?: string
  name?: string
}

/** 生涯口味画像（雷达/条形/年代构成的数据源） */
export interface CareerTasteProfile {
  tags: (CareerTasteRow & { tag: string })[]
  developers: (CareerTasteRow & { name: string })[]
  publishers: (CareerTasteRow & { name: string })[]
  series: (CareerTasteRow & { name: string })[]
  decades: { decade: string; games: number; playtimeMin: number }[]
  chineseGames: number
  freshGames: number
  avgReleaseYear: number
  oldestGame: (CareerGame & { releaseDate: string }) | null
  newestGame: (CareerGame & { releaseDate: string }) | null
}

/** 系列进度行（按 games.series_id 聚合，只含拥有 ≥2 款的系列） */
export interface CareerSeriesRow {
  /** 系列标识（games.series_id 原样；展示名见 name） */
  seriesId: string
  /** 展示名：成员展示名的最长公共汉字前缀，否则回落标识 */
  name: string
  owned: number
  played: number
  platinum: number
  /** 系列内已全成就（unlocked ≥ total）的作品数 */
  completed: number
  /** 全拥有作品的成就账 */
  unlocked: number
  total: number
  /** 只算已玩成员的成就账（进度条口径） */
  playedUnlocked: number
  playedTotal: number
  playtimeMin: number
  /** playedUnlocked / playedTotal，0~1；无已玩成员时为 0 */
  progress: number
  /** 系列封面：该系列时长最高的一款 */
  topGame: CareerGame | null
  /** 缺口最小的一款（0 < unlocked < total），最有行动价值的下一步 */
  nextGame: (CareerGame & { unlocked: number; total: number; remaining: number }) | null
}

export interface CareerSeriesPayload {
  rows: CareerSeriesRow[]
  /** 拥有 ≥2 款的系列数 */
  seriesTotal: number
  /** 有系列标记的系列数（含单款） */
  taggedTotal: number
  /** 全白金系列数（每款都白金且至少一款） */
  perfected: number
}

export interface CareerPayload {
  hasCredential: boolean
  steamid: string
  lastSyncedAt: string | null
  playtime: {
    totalMin: number
    playedGames: number
    avgMin: number
    medianMin: number
    maxMin: number
    maxGame: CareerGame | null
    over10h: number
    over20h: number
    over50h: number
    over100h: number
    over200h: number
    idleGames: number
    untouchedGames: number
    /** 六档时长分布（分档文案由前端按序取 key） */
    histogram: number[]
  }
  trophy: {
    total: number
    unlocked: number
    rate: number
    gamesWithAchievements: number
    perfect: number
    platinumRate: number
    rareCount: number
    rareShare: number
    /** 已解锁成就全服占比均值（越低越硬核） */
    avgRarity: number
    /** 每小时解锁数 */
    perHour: number
    rarity: Record<RarityTier, number>
  }
  platinum: {
    count: number
    avgMin: number
    medianMin: number
    fastest: (CareerGame & { date: number }) | null
    slowest: (CareerGame & { date: number }) | null
    tags: { tag: string; count: number }[]
    spanDays: number
    perYear: { year: number; count: number }[]
    firstDate: number
    lastDate: number
  }
  activity: {
    /** 稀疏日表：'YYYY-MM-DD' → 当日解锁数 */
    days: Record<string, number>
    firstDate: string
    lastDate: string
    activeDays: number
    totalUnlocks: number
    currentStreak: number
    longestStreak: number
    longestStreakEnd: number
    busiestDay: { date: string; count: number } | null
    hourHistogram: number[]
    weekdayHistogram: number[]
    /** 7×24 展开的星期×时段矩阵（星期为主序） */
    hourWeekday: number[]
    monthly: { month: string; count: number }[]
    maxGapDays: number
    nightUnlocks: number
    morningUnlocks: number
    dayUnlocks: number
    eveningUnlocks: number
    weekendUnlocks: number
    firstUnlock: (AchievementRow & { headerImage?: string }) | null
    spanDays: number
  }
  yearly: { year: number; unlocks: number; games: number; platinum: number }[]
  taste: CareerTasteProfile
  series: CareerSeriesPayload
  milestones: {
    kind: 'count' | 'rarest'
    index: number
    at: number
    name: string
    icon: string
    gameName: string
    appid: number
    headerImage?: string
    globalPercent?: number
  }[]
  quotes: {
    name: string
    text: string
    icon: string
    globalPercent: number | null
    appid: number
    gameName: string
  }[]
  library: {
    valueFen: number
    pricedGames: number
    costPerHourFen: number
    avgPositiveRate: number
    topValue: (CareerGame & { priceFen: number; positiveRate: number }) | null
  }
  records: {
    fastestComplete: (CareerGame & { spanMin: number; spanSec: number; fromTime: number; toTime: number; unlocks: number }) | null
    slowestComplete: (CareerGame & { spanMin: number; spanSec: number; fromTime: number; toTime: number; unlocks: number }) | null
    marathonDay: { date: string; count: number } | null
    busiestHour: number
    mostUnlocksGame: (CareerGame & { unlocked: number }) | null
    biggestPlatinum: (CareerGame & { date: number }) | null
  }
  spotlight: CareerGame[]
  /** 开了坑没拿满的游戏（feed 未完待续墙） */
  unfinished: (CareerGame & { remaining: number })[]
  unfinishedCount: number
  /** 有实际时长但最后一次启动最早的那批（feed 尘封角落） */
  dormant: (CareerGame & { lastPlayed: number })[]
  completedGames: number
}

export const careerApi = {
  /** 生涯全量度量（一次读取喂满全部子模块）。
   *  默认吃 60s 时间窗缓存（聚合不便宜），只有用户点「重新推导」才绕开。 */
  career: (fresh = false, steamid = '') =>
    request<CareerPayload>('GET', `/achievements/career${toQuery({ steamid })}`, undefined, {
      noCache: fresh,
    }),
}

// ─── proxypool 生产作业台账（/proxies 页「生产作业」分节）──────────────
// 只读：一次真实爬取作业一行，只记事实，不带健康分/等级/判死结论。

export type ProxyJobRunStatus = 'running' | 'success' | 'partial' | 'failed' | 'interrupted'

export interface ProxyJobRunSummary {
  /** 本地日历日（与 crawl_jobs.startedAt 同源） */
  day: string
  runs: number
  success: number
  partial: number
  failed: number
  interrupted: number
  running: number
  /** null = 当日还没有带耗时的作业（显示 —，**不是 0**） */
  avgDurationMs: number | null
  /** null = 池内出口 IP 尚未探测（显示 —，**不是 0**） */
  poolExitIpCount: number | null
}

export interface ProxyJobRunItem {
  id: number
  status: ProxyJobRunStatus
  kind: string
  startedAt: string | null
  finishedAt: string | null
  durationMs: number | null
  taskCount: number | null
  successCount: number | null
  errorCount: number | null
  /** GLOBAL 选中节点（`<订阅>|<原名>`）；读不到为 null */
  node: string | null
  nodeExitIp: string | null
  poolNodeCount: number | null
  poolExitIpCount: number | null
  poolSha256: string | null
  proxyUrl: string | null
  regions: string[]
  workers: number | null
  subscriptionIds: number[]
  snapshotIds: number[]
  /** null = 此行没有错误汇总（与「零失败」不是一回事） */
  byError: Record<string, number> | null
  errorSummaryTruncated: boolean
  interrupted: boolean
}

export interface ProxyJobRunsPayload {
  summary: ProxyJobRunSummary
  total: number
  items: ProxyJobRunItem[]
}

/** 单次作业的出口聚合行（按出口 × 端点记账） */
export interface ProxyRunExitRow {
  exitIp: string
  endpoint: string
  node: string | null
  requests: number
  success: number
  e429: number
  e4xx: number
  e5xx: number
  timeout: number
  connectError: number
  other: number
  durationMs: number
}

export interface ProxyJobRunDetail extends ProxyJobRunItem {
  exits: ProxyRunExitRow[]
}

export const proxypoolApi = {
  jobRuns: (limit = 20, offset = 0) =>
    request<ProxyJobRunsPayload>(
      'GET',
      `/proxypool/job-runs${toQuery({ limit, offset })}`,
      undefined,
      { noCache: true },
    ),
  jobRun: (id: number) =>
    request<ProxyJobRunDetail>(
      'GET',
      `/proxypool/job-runs/${id}`,
      undefined,
      { noCache: true },
    ),
}

// ─── proxypool 体检台账（/proxies 页「最近体检」分节）──────────────────
// 系统侧体检一次一轮：L1 出口身份核对 + L2 节点连通检测，行内是收敛后的结论。

export interface PoolHealthRunItem {
  id: number
  /** scheduled = 周期自动体检；manual = 手动触发 */
  channel: 'scheduled' | 'manual'
  startedAt: string | null
  /** null = 还在跑（进行中） */
  finishedAt: string | null
  durationMs: number | null
  /** 以下结论字段都可能缺（该轮还没有结论）：缺时显示 —，不是 0 */
  total: number | null
  steamOk: number | null
  failed: number | null
  ipKnown: number | null
  /** interrupted = 被重启打断，未跑完 */
  endReason: string | null
}

export interface PoolHealthRunsPayload {
  runs: PoolHealthRunItem[]
}

export const poolHealthApi = {
  healthRuns: (limit = 20) =>
    request<PoolHealthRunsPayload>(
      'GET',
      `/proxypool/health-runs${toQuery({ limit })}`,
      undefined,
      { noCache: true },
    ),
}

// ─── Steam 官方活动日历（季节大促 / Next Fest / 主题 Fest）───

export type SteamEventCategory = 'seasonal_sale' | 'next_fest' | 'themed_fest'

export interface SteamEventItem {
  /** 稳定标识（不随界面语言漂移；价格历史周期标签同源） */
  key: string
  category: SteamEventCategory
  nameEn: string
  nameZh: string | null
  /** 活动日（PT 口径，YYYY-MM-DD） */
  start: string
  end: string
  /** 日历使用的起止时刻（Unix 秒），含开始、不含结束。 */
  startTs: number
  endTs: number
  /** 精确 Unix 起止（活动页上线后由商店页元数据补齐；null = 暂无） */
  preciseStartTs: number | null
  preciseEndTs: number | null
  storeUrl: string | null
}

export interface SteamEventsPayload {
  /** 按实际开始时刻升序排列。 */
  events: SteamEventItem[]
  /** 请求时正在进行的活动，最早截止的在前。 */
  live: SteamEventItem[]
  /** 最近一个尚未开始的活动；null = 无未来活动 */
  next: SteamEventItem | null
  /** 上次成功同步时刻（北京时间 ISO）；null = 尚未同步过 */
  fetchedAt: string | null
  /** true = 数据已超 7 天未同步（同步源不可达或开关关闭） */
  stale: boolean
}

export const steamEventsApi = {
  list: () => request<SteamEventsPayload>('GET', '/steam-events', undefined, { noCache: true }),
  sync: () => request<{ count: number; backfilled: number; fetchedAt: string }>(
    'POST', '/steam-events/sync', undefined, { timeoutMs: 120_000 },
  ),
}

export interface DiscoverySourcesConfig {
  topsellers: boolean
  popularnew: boolean
  comingsoon: boolean
  specials: boolean
  featured: boolean
}

export interface DiscoveryConfig {
  catalogDays: number
  missingFirst: boolean
  upcomingFilter: boolean
  minMembers: number
  upcomingDays: number
  keepTrending: boolean
  bundleAuto: boolean
  bundlePercent: number
  bundleDays: number
  bundleFollowed: boolean
  bundleQuality: boolean
  bundleUnknown: boolean
  bundleDlc: boolean
  criticFloor: number
  metaBonus: number
  openBonus: number
  ratingAuto: boolean
  ratingWorkers: number
  ratingDays: number
  ratingOldYears: number
  ratingOldDays: number
  ratingEmptyDays: number
  qualityWeight: number
  signalWeight: number
  freshWeight: number
  tagWeight: number
  enabled: boolean
  shadowMode: boolean
  maxAutoPool: number
  exploreRatioPct: number
  minReviews: number
  minPositiveRate: number
  allowNewReleases: boolean
  newReleaseMaxDays: number
  excludeDlc: boolean
  excludeAdult: boolean
  retireOwned: boolean
  notifyOwned: boolean
  retireStreak: number
  retireCooldownDays: number
  admitScoreThreshold: number
  keepScoreThreshold: number
  sources: DiscoverySourcesConfig
  tagIds: number[]
  excludeTagIds: number[]
  keywords: string[]
}

export interface DiscoveryPreviewItem {
  appid: number
  name: string
  score: number
  stage: string
  action: string
  reason: string
  sources: string[]
  reviewCount: number
  positiveRate: number | null
  owned: boolean
}

export interface DiscoveryCleanReport {
  ranAt: string
  shadowMode: boolean
  sampled: number
  probed: number
  evaluated: number
  admitted: number
  observing: number
  retired: number
  ownedRetired: number
  capped: number
  autoPoolSize: number
  sourceErrors: string[]
  admitPreview: DiscoveryPreviewItem[]
  retirePreview: DiscoveryPreviewItem[]
}

export interface DiscoveryStats {
  ratingTotal: number
  ratingChecked: number
  ratingAvailable: number
  upcomingRemoved: number
  enabled: boolean
  shadowMode: boolean
  running: boolean
  maxAutoPool: number
  autoPoolSize: number
  stages: Record<string, number>
  total: number
  lastClean: DiscoveryCleanReport | null
}

export interface DiscoveryCandidate {
  appid: number
  name: string
  nameEn: string
  headerImage: string
  type: string
  stage: string
  score: number
  sources: string[]
  sourceHits: number
  bestRank: number | null
  lowScoreStreak: number
  reason: string
  reviewCount: number
  positiveRate: number | null
  releaseDate: string
  owned: boolean
  monitorState: string
  firstSeenAt: string
  lastSeenAt: string
  lastProbedAt: string
  lastEvaluatedAt: string
  cooldownUntil: string
}

export interface DiscoveryTagOption {
  tagId: number
  name: string
  nameEn: string
  gamesCount: number
}

export const discoveryApi = {
  getConfig: () => request<DiscoveryConfig>('GET', '/discovery/config', undefined, { noCache: true }),
  defaults: () => request<DiscoveryConfig>('GET', '/discovery/config/defaults', undefined, { noCache: true }),
  saveConfig: (cfg: Partial<DiscoveryConfig>) => request<DiscoveryConfig>('PUT', '/discovery/config', cfg),
  stats: () => request<DiscoveryStats>('GET', '/discovery/stats', undefined, { noCache: true }),
  candidates: (params?: { stage?: string; q?: string; limit?: number; offset?: number }) =>
    request<{ items: DiscoveryCandidate[]; total: number }>(
      'GET',
      `/discovery/candidates${toQuery(params ?? {})}`,
      undefined,
      { noCache: true },
    ),
  tags: (q = '', limit = 60) =>
    request<{ items: DiscoveryTagOption[] }>(
      'GET',
      `/discovery/tags${toQuery({ q: q || undefined, limit })}`,
    ),
  clean: (opts?: { sample?: boolean; probe?: boolean; probeLimit?: number; dryRun?: boolean }) =>
    request<DiscoveryCleanReport>('POST', '/discovery/clean', opts ?? {}),
  pin: (appid: number) =>
    request<{ ok: boolean; appid: number; stage: string; monitorState: string }>(
      'POST',
      `/discovery/candidates/${appid}/pin`,
    ),
  block: (appid: number, reason = '') =>
    request<{ ok: boolean; appid: number; stage: string; monitorState: string }>(
      'POST',
      `/discovery/candidates/${appid}/block`,
      reason ? { reason } : {},
    ),
  restore: (appid: number) =>
    request<{ ok: boolean; appid: number; stage: string; monitorState: string }>(
      'POST',
      `/discovery/candidates/${appid}/restore`,
    ),
}
