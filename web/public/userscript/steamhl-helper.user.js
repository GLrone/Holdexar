// ==UserScript==
// @name         Steam 助手
// @namespace    http://tampermonkey.net/
// @version      1.4.21
// @description  配合本地 HTML 报告使用：实现跨域查价 + 本地收藏数据同步 + Steam API 代理 + Package 凭证持久化 + 家庭组愿望单同步 + 自动读取登录账号家庭组 + Epic地区价格代理
// @match        file:///*.html
// @match        http://127.0.0.1/api/v1/export/html/download/*
// @match        http://localhost/api/v1/export/html/download/*
// @match        http://127.0.0.1/*/api/v1/export/html/*
// @match        http://localhost/*/api/v1/export/html/*
// @noframes
// @match        https://store.steampowered.com/*
// @match        https://steamcommunity.com/*
// @grant        GM_xmlhttpRequest
// @grant        GM_setValue
// @grant        GM_getValue
// @grant        GM_deleteValue
// @grant        GM_registerMenuCommand
// @grant        GM_cookie
// @grant        unsafeWindow
// @grant        GM_addValueChangeListener
// @grant        GM_removeValueChangeListener
// @connect      store.steampowered.com
// @connect      api.steampowered.com
// @connect      login.steampowered.com
// @connect      steampy.com
// @connect      steamcici.com
// @connect      api.augmentedsteam.com
// @connect      open.er-api.com
// @connect      steamcommunity.com
// @connect      store.epicgames.com
// @run-at       document-end
// ==/UserScript==

(function startHelper() {
    'use strict';
    if (document.readyState === 'loading') {
        document.addEventListener('DOMContentLoaded', startHelper, { once: true });
        return;
    }
    const LOG = '[Steam 助手]';
    const HELPER_VERSION = '1.4.21';
    function send(name, detail) {
        window.dispatchEvent(new CustomEvent(name, { detail }));
    }

    const isSteamSite = location.hostname === 'store.steampowered.com' || location.hostname === 'steamcommunity.com';
    if (!isSteamSite && !(document.getElementById('cardGrid') && document.getElementById('syncModalOverlay'))) return;

    // ==================== 家庭组自动读取 ====================
    const FAMILY_KEY = 'steam_family_group';
    const FAMILY_SEEN_KEY = 'steam_family_seen';
    const FAMILY_RETRY_KEY = 'steam_family_retry_at';
    const FAMILY_TTL = 6 * 60 * 60 * 1000;
    const FAMILY_RETRY_INTERVAL = 10 * 60 * 1000;
    const FAMILY_MAX_IDS = 100;

    function gmGet(url, timeout, cb, extraHeaders) {
        GM_xmlhttpRequest({
            method: 'GET',
            url,
            timeout,
            anonymous: false,
            headers: extraHeaders || undefined,
            onload: (res) => cb(null, res),
            onerror: () => cb('NETWORK_ERROR'),
            ontimeout: () => cb('TIMEOUT'),
        });
    }

    function gmGetWithRetry(url, timeout, extraHeaders, maxAttempts, cb, attempt = 0) {
        gmGet(url, timeout, (err, res) => {
            const status = res ? res.status : 0;
            const transient = Boolean(err) || status === 429 || status === 502 || status === 503 || status === 504;
            if (transient && attempt + 1 < maxAttempts) {
                const delay = attempt === 0 ? 400 : 800;
                if (typeof setTimeout === 'function') {
                    setTimeout(() => gmGetWithRetry(url, timeout, extraHeaders, maxAttempts, cb, attempt + 1), delay);
                    return;
                }
            }
            cb(err, res);
        }, extraHeaders);
    }

    function parseJwtPayload(token) {
        try {
            const part = String(token || '').split('.')[1];
            if (!part) return {};
            const norm = part.replace(/-/g, '+').replace(/_/g, '/');
            const pad = norm.length % 4 ? '='.repeat(4 - (norm.length % 4)) : '';
            const decoded = typeof atob === 'function' ? atob(norm + pad) : '';
            const payload = JSON.parse(decoded || '{}');
            return payload && typeof payload === 'object' ? payload : {};
        } catch {
            return {};
        }
    }

    function parseJwtSteamId(token) {
        const sub = String(parseJwtPayload(token).sub || '');
        return /^\d{17}$/.test(sub) ? sub : '';
    }

    function jwtRemainingSec(token) {
        const exp = Number(parseJwtPayload(token).exp);
        if (!Number.isFinite(exp) || exp <= 0) return null;
        return exp - Math.floor(Date.now() / 1000);
    }

    function isJwtExpired(token) {
        const rem = jwtRemainingSec(token);
        return rem !== null && rem <= 30;
    }

    function parseCookieSteamToken(raw) {
        if (!raw) return null;
        let text = String(raw).trim();
        try { text = decodeURIComponent(text); } catch {}
        const idx = text.indexOf('||');
        if (idx < 0) return null;
        const sid = text.slice(0, idx).trim();
        const token = text.slice(idx + 2).trim();
        if (!token) return null;
        const finalSid = /^\d{17}$/.test(sid) ? sid : parseJwtSteamId(token);
        const remaining = jwtRemainingSec(token);
        return { token, steamid: finalSid, expired: isJwtExpired(token), remaining };
    }

    function readCookieList(api, query) {
        return new Promise((resolve) => {
            let settled = false;
            const done = (val) => {
                if (settled) return;
                settled = true;
                resolve(val);
            };
            try {
                api.list(query, (cookies, err) => {
                    if (err || !Array.isArray(cookies)) return done([]);
                    done(cookies.map((c) => String(c && c.value || '')).filter(Boolean));
                });
            } catch {
                done([]);
            }
        });
    }

    async function inspectBrowserCookies() {
        const api = typeof GM_cookie !== 'undefined' && GM_cookie && typeof GM_cookie.list === 'function' ? GM_cookie : null;
        if (!api) return { valid: [], expired: [], refresh: null };
        const targets = [
            { url: 'https://store.steampowered.com/', domain: 'store.steampowered.com' },
            { url: 'https://steamcommunity.com/', domain: 'steamcommunity.com' },
        ];
        const valid = [];
        const expired = [];
        const refreshCandidates = [];
        for (const t of targets) {
            let vals = await readCookieList(api, { url: t.url, name: 'steamLoginSecure' });
            if (!vals.length) vals = await readCookieList(api, { domain: t.domain, name: 'steamLoginSecure' });
            for (const raw of vals) {
                const parsed = parseCookieSteamToken(raw);
                if (!parsed) continue;
                if (parsed.expired) expired.push(parsed);
                else valid.push(parsed);
            }
            let rVals = await readCookieList(api, { url: t.url, name: 'steamRefresh_steam' });
            if (!rVals.length) rVals = await readCookieList(api, { domain: t.domain, name: 'steamRefresh_steam' });
            for (const raw of rVals) {
                let text = raw.trim();
                try { text = decodeURIComponent(text); } catch {}
                const idx = text.indexOf('||');
                if (idx < 0) continue;
                const sid = text.slice(0, idx).trim();
                const tok = text.slice(idx + 2).trim();
                if (tok) refreshCandidates.push({ token: tok, steamid: /^\d{17}$/.test(sid) ? sid : parseJwtSteamId(tok) });
            }
        }
        valid.sort((a, b) => (b.remaining ?? 1e9) - (a.remaining ?? 1e9));
        return { valid, expired, refresh: refreshCandidates[0] || null };
    }

    function loadIdentityFromCookies(cb) {
        let finished = false;
        const timer = typeof setTimeout === 'function' ? setTimeout(() => {
            if (finished) return;
            finished = true;
            cb({ valid: [], expired: [], refresh: null });
        }, 1800) : 0;
        inspectBrowserCookies().then((res) => {
            if (finished) return;
            finished = true;
            if (timer && typeof clearTimeout === 'function') clearTimeout(timer);
            cb(res);
        });
    }

    function randomSessionId() {
        if (typeof crypto === 'undefined' || !crypto || typeof crypto.getRandomValues !== 'function') {
            return Date.now().toString(16) + Date.now().toString(16);
        }
        const bytes = new Uint8Array(12);
        crypto.getRandomValues(bytes);
        return Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('');
    }

    function isTrustedTransferUrl(raw) {
        try {
            const u = new URL(String(raw || ''));
            const host = u.hostname.toLowerCase();
            return u.protocol === 'https:' && (host === 'steampowered.com' || host.endsWith('.steampowered.com') || host === 'steamcommunity.com' || host === 'steam.tv');
        } catch {
            return false;
        }
    }

    function extractSetCookieHeader(headersText, name) {
        const re = new RegExp('^set-cookie:\\s*' + name + '=([^;\\r\\n]+)', 'gim');
        let last = '';
        let m;
        while ((m = re.exec(String(headersText || ''))) !== null) {
            last = m[1];
        }
        return last;
    }

    function gmPostForm(url, fields, timeout, cb) {
        const fd = new FormData();
        for (const [k, v] of Object.entries(fields || {})) {
            if (v != null && v !== '') fd.append(k, String(v));
        }
        GM_xmlhttpRequest({
            method: 'POST',
            url,
            data: fd,
            timeout,
            anonymous: false,
            onload: (res) => cb(null, res),
            onerror: () => cb('NETWORK_ERROR'),
            ontimeout: () => cb('TIMEOUT'),
        });
    }

    // 沿用登录态续期协议：使用 steamRefresh_steam 经 jwt/finalizelogin 换取新的访问令牌
    function refreshViaFinalizeLogin(refresh, cb) {
        if (!refresh || !refresh.token) return cb('NO_REFRESH');
        const sessionid = randomSessionId();
        gmPostForm('https://login.steampowered.com/jwt/finalizelogin', {
            nonce: refresh.token,
            sessionid,
            redir: 'https://steamcommunity.com/login/home/?goto=',
        }, 8000, (err, res) => {
            if (err || !res || res.status !== 200) return cb(err || ('FINALIZE_HTTP_' + (res ? res.status : 0)));
            let body;
            try { body = JSON.parse(res.responseText || '{}'); } catch { return cb('FINALIZE_PARSE'); }
            const transfers = Array.isArray(body.transfers) ? body.transfers
                : Array.isArray(body.transfer_info) ? body.transfer_info : [];
            if (!transfers.length) return cb('FINALIZE_EMPTY');
            const trusted = transfers.filter((t) => t && isTrustedTransferUrl(t.url));
            trusted.sort((a, b) => (String(b.url).includes('store.steampowered.com') ? 1 : 0) - (String(a.url).includes('store.steampowered.com') ? 1 : 0));
            const tryTransfer = (idx) => {
                if (idx >= trusted.length) {
                    return inspectBrowserCookies().then((jar) => {
                        if (jar.valid.length) return cb(null, jar.valid[0]);
                        cb('FINALIZE_NO_TOKEN');
                    });
                }
                const t = trusted[idx];
                const params = { ...(t.params || {}), steamID: refresh.steamid || '' };
                gmPostForm(t.url, params, 7000, (tErr, tRes) => {
                    if (!tErr && tRes) {
                        const rawCookie = extractSetCookieHeader(tRes.responseHeaders, 'steamLoginSecure');
                        const parsed = parseCookieSteamToken(rawCookie);
                        if (parsed && !parsed.expired && (!refresh.steamid || !parsed.steamid || parsed.steamid === refresh.steamid)) {
                            return cb(null, parsed);
                        }
                    }
                    tryTransfer(idx + 1);
                });
            };
            tryTransfer(0);
        });
    }

    function parseJsonAttr(value) {
        try { return JSON.parse(value || '{}'); } catch { return {}; }
    }

    function shaDigestToHex(raw) {
        const s = String(raw || '').trim();
        if (/^[0-9a-f]{40}$/i.test(s)) return s.toLowerCase();
        if (s && typeof atob === 'function') {
            try {
                const bin = atob(s);
                if (bin.length === 20) {
                    let hex = '';
                    for (let i = 0; i < 20; i++) hex += bin.charCodeAt(i).toString(16).padStart(2, '0');
                    return hex;
                }
            } catch {}
        }
        return '';
    }

    function normalizeAvatarUrl(raw, shaDigest) {
        let value = String(raw || '').trim();
        if (!value) {
            const hex = shaDigestToHex(shaDigest);
            if (hex) {
                const finalHex = /^0{40}$/.test(hex) ? 'fef49e7fa7e1997310d705b2a6158ff8dc1cdfeb' : hex;
                value = 'https://avatars.fastly.steamstatic.com/' + finalHex + '_full.jpg';
            }
        }
        if (!value) return '';
        value = value.replace('_medium.', '_full.');
        try {
            const u = new URL(value);
            const host = u.hostname.toLowerCase();
            if (host.startsWith('avatars.') && (host.endsWith('akamaized.net') || host.endsWith('steamstatic.com') || host.endsWith('queniuqe.com') || host.endsWith('eccdnx.com'))) {
                u.protocol = 'https:';
                u.hostname = 'avatars.fastly.steamstatic.com';
                return u.toString();
            }
        } catch {}
        return value;
    }

    function isLikelyJwt(val) {
        return typeof val === 'string' && val.length > 30 && val.split('.').length === 3 && Boolean(parseJwtSteamId(val));
    }

    function readStoreIdentityFromElement(el) {
        if (!el || typeof el.getAttribute !== 'function') return null;
        let token = '';
        let steamid = '';
        const attrNames = ['data-loyalty_webapi_token', 'data-store_user_config', 'data-loyaltystore', 'data-config', 'data-userinfo'];
        if (el.attributes && typeof el.attributes.length === 'number') {
            for (let i = 0; i < el.attributes.length; i++) {
                const name = el.attributes[i]?.name;
                if (name && name.startsWith('data-') && !attrNames.includes(name)) attrNames.push(name);
            }
        }
        for (const name of attrNames) {
            const raw = el.getAttribute(name);
            if (!raw) continue;
            const parsed = parseJsonAttr(raw);
            if (!token && typeof parsed === 'string' && (name.includes('token') || isLikelyJwt(parsed))) {
                token = parsed;
            }
            if (!token && parsed && typeof parsed === 'object') {
                const cand = parsed.webapi_token || parsed.loyalty_webapi_token || '';
                if (typeof cand === 'string' && cand) token = cand;
            }
            if (!steamid && parsed && typeof parsed === 'object' && /^\d{17}$/.test(String(parsed.steamid || ''))) {
                steamid = String(parsed.steamid);
            }
        }
        if (!token) return null;
        if (!steamid) steamid = parseJwtSteamId(token);
        return { token, steamid, expired: isJwtExpired(token) };
    }

    function readStoreIdentityFromDom() {
        try {
            const el = document.getElementById('application_config') ||
                (typeof unsafeWindow !== 'undefined' && unsafeWindow.application_config) ||
                (typeof window !== 'undefined' && window.application_config);
            return readStoreIdentityFromElement(el);
        } catch {
            return null;
        }
    }

    function decodeHtml(text) {
        return String(text || '')
            .replace(/&quot;/g, '"')
            .replace(/&#0*34;/g, '"')
            .replace(/&#x0*22;/gi, '"')
            .replace(/&apos;/g, "'")
            .replace(/&#0*39;/g, "'")
            .replace(/&lt;/g, '<')
            .replace(/&gt;/g, '>')
            .replace(/&amp;/g, '&');
    }

    function readStoreIdentityFromHtml(html) {
        const text = String(html || '');
        if (!text) return null;
        if (typeof DOMParser !== 'undefined') {
            try {
                const doc = new DOMParser().parseFromString(text, 'text/html');
                const found = readStoreIdentityFromElement(doc.getElementById('application_config'));
                if (found) return found;
            } catch {}
        }
        let token = '';
        let steamid = '';
        const loyMatch = text.match(/data-loyalty_webapi_token\s*=\s*(?:"([^"]*)"|'([^']*)')/i);
        if (loyMatch) {
            const parsed = parseJsonAttr(decodeHtml(loyMatch[1] ?? loyMatch[2]));
            if (typeof parsed === 'string' && parsed) token = parsed;
        }
        if (!token) {
            for (const attr of ['data-store_user_config', 'data-loyaltystore', 'data-config']) {
                const m = text.match(new RegExp(attr + '\\s*=\\s*(?:"([^"]*)"|\'([^\']*)\')', 'i'));
                if (!m) continue;
                const parsed = parseJsonAttr(decodeHtml(m[1] ?? m[2]));
                const cand = parsed && typeof parsed === 'object' ? (parsed.webapi_token || parsed.loyalty_webapi_token || '') : '';
                if (typeof cand === 'string' && cand) {
                    token = cand;
                    break;
                }
            }
        }
        if (!token) {
            const rawToken = text.match(/(?:&quot;|")(?:loyalty_)?webapi_token(?:&quot;|")\s*:\s*(?:&quot;|")([^"&]+)(?:&quot;|")/i);
            if (rawToken && rawToken[1]) token = decodeHtml(rawToken[1]);
        }
        if (!token) return null;
        const infoMatch = text.match(/data-userinfo\s*=\s*(?:"([^"]*)"|'([^']*)')/i);
        if (infoMatch) steamid = String(parseJsonAttr(decodeHtml(infoMatch[1] ?? infoMatch[2])).steamid || '');
        if (!/^\d{17}$/.test(steamid)) steamid = parseJwtSteamId(token);
        return { token, steamid, expired: isJwtExpired(token) };
    }

    function parseAsyncConfigToken(text) {
        try {
            const body = JSON.parse(text || '{}');
            const token = String(body?.data?.webapi_token || body?.webapi_token || body?.config?.webapi_token || '');
            if (!token) return null;
            return { token, steamid: parseJwtSteamId(token), expired: isJwtExpired(token) };
        } catch {
            return null;
        }
    }

    function loadStoreIdentity(cb, opts) {
        const skipCookie = Boolean(opts && opts.skipCookie);
        const local = !skipCookie ? readStoreIdentityFromDom() : null;
        if (local && !local.expired) return cb(null, local);

        const remoteSources = [
            { url: 'https://steamcommunity.com/my/edit/info', kind: 'html', timeout: 4500 },
            { url: 'https://store.steampowered.com/pointssummary/ajaxgetasyncconfig', kind: 'json', timeout: 4500, headers: { 'X-Requested-With': 'XMLHttpRequest', Accept: 'application/json' } },
            { url: 'https://store.steampowered.com/account/familymanagement', kind: 'html', timeout: 4500 },
            { url: 'https://store.steampowered.com/', kind: 'html', timeout: 4500 },
        ];

        const runRemoteChain = (idx, sawUnauth, lastErr) => {
            if (idx >= remoteSources.length) {
                return cb(sawUnauth ? 'NO_SESSION' : (lastErr || 'NO_SESSION'));
            }
            const src = remoteSources[idx];
            gmGet(src.url, src.timeout, (err, res) => {
                if (!err && res.status === 200) {
                    const found = src.kind === 'json'
                        ? parseAsyncConfigToken(res.responseText)
                        : readStoreIdentityFromHtml(res.responseText);
                    if (found && !found.expired) return cb(null, found);
                    const loginPage = /\/login(?:\/|\?|$)/i.test(res.finalUrl || '') || /id=["']login_form["']/.test(res.responseText);
                    return runRemoteChain(idx + 1, sawUnauth || loginPage, lastErr || 'TOKEN_UNAVAILABLE');
                }
                const errCode = err ? ('TOKEN_' + err) : ('TOKEN_HTTP_' + res.status);
                const unauth = sawUnauth || (!err && (res.status === 401 || res.status === 403));
                runRemoteChain(idx + 1, unauth, errCode);
            }, src.headers);
        };

        const runAfterCookie = (cookieState) => {
            if (cookieState && cookieState.valid && cookieState.valid.length) {
                return cb(null, cookieState.valid[0]);
            }
            const tryRemote = () => {
                if (!skipCookie && isSteamSite && typeof fetch === 'function') {
                    const sameOriginUrl = location.hostname === 'store.steampowered.com'
                        ? '/pointssummary/ajaxgetasyncconfig'
                        : '/my/edit/info';
                    fetch(sameOriginUrl, { credentials: 'include' })
                        .then((r) => (r.ok ? r.text() : ''))
                        .then((txt) => {
                            const found = location.hostname === 'store.steampowered.com'
                                ? parseAsyncConfigToken(txt)
                                : readStoreIdentityFromHtml(txt);
                            if (found && !found.expired) cb(null, found);
                            else runRemoteChain(0, true, '');
                        })
                        .catch(() => runRemoteChain(0, false, ''));
                    return;
                }
                runRemoteChain(0, false, '');
            };
            if (cookieState && cookieState.refresh) {
                return refreshViaFinalizeLogin(cookieState.refresh, (rErr, renewed) => {
                    if (!rErr && renewed && !renewed.expired) return cb(null, renewed);
                    tryRemote();
                });
            }
            tryRemote();
        };

        if (skipCookie) return runRemoteChain(0, false, '');
        loadIdentityFromCookies(runAfterCookie);
    }

    function fetchMemberProfiles(token, ids, cb) {
        const profiles = {};
        if (!ids.length) return cb(profiles);
        const query = ids.map((id, idx) => 'steamids[' + idx + ']=' + encodeURIComponent(id)).join('&');
        const trySummariesFallback = () => {
            const missing = ids.filter((id) => !profiles[id] || !profiles[id].name);
            const apiKey = GM_getValue('steam_api_key', '');
            if (!missing.length || !apiKey) return cb(profiles);
            gmGet('https://api.steampowered.com/ISteamUser/GetPlayerSummaries/v2/?key=' + encodeURIComponent(apiKey) +
                '&steamids=' + missing.join(','), 8000, (err, res) => {
                if (!err && res.status === 200) {
                    try {
                        for (const p of (JSON.parse(res.responseText)?.response?.players || [])) {
                            const sid = String(p?.steamid || '');
                            if (!sid) continue;
                            const cur = profiles[sid] || {};
                            profiles[sid] = {
                                name: cur.name || String(p.personaname || ''),
                                avatar: cur.avatar || normalizeAvatarUrl(p.avatarfull || p.avatarmedium || p.avatar || ''),
                            };
                        }
                    } catch {}
                }
                cb(profiles);
            });
        };
        gmGetWithRetry('https://api.steampowered.com/IPlayerService/GetPlayerLinkDetails/v1/?access_token=' +
            encodeURIComponent(token) + '&' + query, 8000, null, 2, (err, res) => {
            if (!err && res.status === 200) {
                try {
                    for (const acc of (JSON.parse(res.responseText)?.response?.accounts || [])) {
                        const pub = acc && acc.public_data;
                        const sid = String(pub?.steamid || '');
                        if (!/^\d{17}$/.test(sid)) continue;
                        profiles[sid] = {
                            name: String(pub.persona_name || ''),
                            avatar: normalizeAvatarUrl(pub.avatar, pub.sha_digest_avatar),
                        };
                    }
                } catch {}
            }
            trySummariesFallback();
        });
    }

    function fetchFamilyGroup(identity, cb) {
        const token = encodeURIComponent(identity.token);
        gmGetWithRetry('https://api.steampowered.com/IFamilyGroupsService/GetFamilyGroupForUser/v1/?access_token=' + token +
            '&include_family_group_response=true', 8000, null, 3, (err, res) => {
            if (err) return cb('API_' + err);
            if (res.status === 401 || res.status === 403) return cb('AUTH');
            if (res.status !== 200) return cb('API_HTTP_' + res.status);
            let body;
            try { body = JSON.parse(res.responseText); } catch { return cb('API_PARSE'); }
            const data = body && body.response;
            if (!data || typeof data !== 'object') return cb('API_EMPTY');
            const groupid = String(data.family_groupid || '');
            const loggedInSteamId = identity.steamid || '';
            if (!groupid || groupid === '0') {
                return cb(null, { groupid: '', name: '', loggedInSteamId, members: [], fetchedAt: Date.now() });
            }
            const group = data.family_group && typeof data.family_group === 'object' ? data.family_group : {};
            const members = [];
            const seen = new Set();
            for (const m of Array.isArray(group.members) ? group.members : []) {
                const sid = String(m && m.steamid || '');
                if (!/^\d{17}$/.test(sid) || seen.has(sid)) continue;
                seen.add(sid);
                members.push({ steamid: sid, role: String(m && m.role != null ? m.role : '') });
            }
            const finish = (profiles) => cb(null, {
                groupid,
                name: String(group.name || ''),
                loggedInSteamId,
                members: members.map((m) => {
                    const p = profiles[m.steamid] || {};
                    return { ...m, name: String(p.name || ''), avatar: String(p.avatar || '') };
                }),
                fetchedAt: Date.now(),
            });
            if (!members.length) return cb('API_MEMBERS_MISSING');
            fetchMemberProfiles(identity.token, members.slice(0, FAMILY_MAX_IDS).map((m) => m.steamid), finish);
        });
    }

    function toFriendCodeDisplay(sid) {
        try {
            return (BigInt(sid) - 76561197960265728n).toString();
        } catch {
            return String(sid);
        }
    }

    function syncFamilyToFriendCodes(data, force) {
        if (!data || !Array.isArray(data.members) || !data.members.length) return [];
        const loggedSid = /^\d{17}$/.test(String(data.loggedInSteamId || '')) ? String(data.loggedInSteamId) : '';
        const existingRaw = GM_getValue('steam_friend_codes', []);
        const list = Array.isArray(existingRaw) ? existingRaw.map((x) => ({ ...x })) : [];
        const seenAll = GM_getValue(FAMILY_SEEN_KEY, {});
        const seenKey = loggedSid || 'default';
        const seenRaw = seenAll && typeof seenAll === 'object' && !Array.isArray(seenAll) ? seenAll[seenKey] : seenAll;
        const seen = new Set((Array.isArray(seenRaw) ? seenRaw : []).map(String));
        const defaultRegion = (list[0] && list[0].region) || 'cn';
        let changed = false;
        const added = [];

        for (const m of data.members) {
            const hit = list.find((f) => String(f && f.id) === String(m.steamid));
            if (!hit) continue;
            if ((!hit.name || hit.name === '加载中...' || hit.name === '未命名') && m.name) { hit.name = m.name; changed = true; }
            if (!hit.avatar && m.avatar) { hit.avatar = m.avatar; changed = true; }
        }

        const ordered = [];
        if (loggedSid) {
            const self = data.members.find((m) => m.steamid === loggedSid);
            if (self) ordered.push(self);
        }
        for (const m of data.members) {
            if (m.steamid !== loggedSid) ordered.push(m);
        }
        for (const m of ordered) {
            if (list.length >= 6) break;
            if (list.some((f) => String(f && f.id) === String(m.steamid))) continue;
            if (!force && seen.has(m.steamid)) continue;
            list.push({
                id: m.steamid,
                code: toFriendCodeDisplay(m.steamid),
                name: m.name || '',
                avatar: m.avatar || '',
                region: defaultRegion,
            });
            added.push(m);
            changed = true;
        }
        if (changed) {
            try { GM_setValue('steam_friend_codes', list); } catch {}
        }
        if (added.length || force) {
            data.members.forEach((m) => seen.add(m.steamid));
            if (loggedSid) seen.add(loggedSid);
            const nextAll = seenAll && typeof seenAll === 'object' && !Array.isArray(seenAll) ? { ...seenAll } : {};
            nextAll[seenKey] = [...seen];
            try { GM_setValue(FAMILY_SEEN_KEY, nextAll); } catch {}
        }
        return added;
    }

    let familyRefreshing = false;
    let familyForcePending = false;
    let familyWaiters = [];
    function refreshFamilyGroup(reason, cb, opts) {
        const force = Boolean(opts && opts.force);
        if (cb) familyWaiters.push({ cb, force });
        if (force) familyForcePending = true;
        if (familyRefreshing) return;
        familyRefreshing = true;
        const done = (err, data) => {
            const waiters = familyWaiters;
            const useForce = familyForcePending;
            familyWaiters = [];
            familyForcePending = false;
            familyRefreshing = false;
            let added = [];
            if (!err && data) {
                try {
                    GM_setValue(FAMILY_KEY, data);
                    GM_setValue(FAMILY_RETRY_KEY, 0);
                    added = syncFamilyToFriendCodes(data, useForce);
                } catch {}
                console.log(`${LOG} 👨‍👩‍👧 家庭组信息已更新（${reason}，${data.members.length} 人${data.name ? ' · ' + data.name : ''}）`);
            } else {
                try { GM_setValue(FAMILY_RETRY_KEY, Date.now()); } catch {}
                console.warn(`${LOG} 家庭组信息读取失败（${reason}）: ${err || 'EMPTY'}`);
            }
            for (const w of waiters) {
                try { w.cb(err || null, data || null, added); } catch {}
            }
        };
        loadStoreIdentity((err, identity) => {
            if (err || !identity) return done(err || 'NO_SESSION');
            fetchFamilyGroup(identity, (fErr, fData) => {
                if (fErr !== 'AUTH') return done(fErr, fData);
                // 令牌失效时先尝试用续期凭据或远端页面换取新令牌重试一次
                inspectBrowserCookies().then((jar) => {
                    const afterRefresh = (rErr, renewed) => {
                        if (rErr || !renewed || renewed.token === identity.token) return done(fErr, null);
                        fetchFamilyGroup(renewed, done);
                    };
                    if (jar && jar.refresh) return refreshViaFinalizeLogin(jar.refresh, afterRefresh);
                    loadStoreIdentity(afterRefresh, { skipCookie: true });
                });
            });
        });
    }

    function familyCacheMismatch(loggedInUser) {
        const cache = GM_getValue(FAMILY_KEY, null);
        const sid = String(loggedInUser?.steamid || '');
        return !!(cache && /^\d{17}$/.test(sid) && cache.loggedInSteamId && String(cache.loggedInSteamId) !== sid);
    }

    function familyNeedsRefresh(loggedInUser) {
        if (familyCacheMismatch(loggedInUser)) return true;
        const now = Date.now();
        if (now - Number(GM_getValue(FAMILY_RETRY_KEY, 0) || 0) < FAMILY_RETRY_INTERVAL) return false;
        const cache = GM_getValue(FAMILY_KEY, null);
        return !cache || !cache.fetchedAt || now - Number(cache.fetchedAt) > FAMILY_TTL;
    }

    function buildFamilyPayload(loggedInUser, fillOverride) {
        const cache = GM_getValue(FAMILY_KEY, null);
        if (!cache || !Array.isArray(cache.members)) return null;
        const loggedSid = /^\d{17}$/.test(String(loggedInUser?.steamid || '')) ? String(loggedInUser.steamid)
            : /^\d{17}$/.test(String(cache.loggedInSteamId || '')) ? String(cache.loggedInSteamId) : '';
        if (cache.loggedInSteamId && loggedInUser?.steamid && String(cache.loggedInSteamId) !== String(loggedInUser.steamid)) return null;
        const members = cache.members
            .filter((m) => m && /^\d{17}$/.test(String(m.steamid)))
            .map((m) => ({ steamid: String(m.steamid), role: String(m.role || ''), name: String(m.name || ''), avatar: String(m.avatar || '') }));
        if (!members.length) return null;
        let fill;
        if (Array.isArray(fillOverride)) {
            fill = fillOverride.map((m) => ({ steamid: String(m.steamid), role: String(m.role || ''), name: String(m.name || ''), avatar: String(m.avatar || '') }));
        } else {
            const seenAll = GM_getValue(FAMILY_SEEN_KEY, {});
            const seenKey = loggedSid || 'default';
            const seenRaw = seenAll && typeof seenAll === 'object' && !Array.isArray(seenAll) ? seenAll[seenKey] : seenAll;
            const seen = new Set((Array.isArray(seenRaw) ? seenRaw : []).map(String));
            fill = members.filter((m) => m.steamid !== loggedSid && !seen.has(m.steamid));
            if (fill.length) {
                members.forEach((m) => seen.add(m.steamid));
                if (loggedSid) seen.add(loggedSid);
                const nextAll = seenAll && typeof seenAll === 'object' && !Array.isArray(seenAll) ? { ...seenAll } : {};
                nextAll[seenKey] = [...seen];
                GM_setValue(FAMILY_SEEN_KEY, nextAll);
            }
        }
        return {
            groupid: String(cache.groupid || ''),
            name: String(cache.name || ''),
            loggedInSteamId: loggedSid || String(cache.loggedInSteamId || ''),
            members,
            fill,
        };
    }

    function scheduleFamilyRefresh(loggedInUser) {
        if (!familyNeedsRefresh(loggedInUser)) return;
        refreshFamilyGroup('report', (err, data, added) => {
            if (err || !data || !Array.isArray(data.members) || !data.members.length) return;
            const familyGroup = buildFamilyPayload(loggedInUser, added);
            if (familyGroup) window.dispatchEvent(new CustomEvent('STEAM_FAMILY_GROUP_UPDATED', { detail: { familyGroup } }));
        });
    }

    const FAMILY_RESULT = 'steam_family_page_result';
    function requestSteamPage() {
        const fail = error => send('STEAM_FAMILY_GROUP_UPDATED', { manual: true, error });
        gmGet('https://store.steampowered.com/account/familymanagement', 15000, (err, res) => {
            if (err) return fail(err);
            if (res.status !== 200) return fail('HTTP_' + res.status);
            const doc = new DOMParser().parseFromString(res.responseText, 'text/html');
            const user = parseJsonAttr(doc.getElementById('application_config')?.getAttribute('data-userinfo')) || {};
            const sid = String(user.steamid || '');
            if (!/^\d{17}$/.test(sid)) return fail('NO_SESSION');
            const region = String(user.country_code || user.countrycode || '').toLowerCase();
            const finish = (data, fromCache = false) => {
                if (!data || data.loggedInSteamId !== sid) return fail('ACCOUNT_MISMATCH');
                const group = { ...data, region };
                if (!fromCache) {
                    GM_setValue(FAMILY_KEY, group);
                    syncFamilyToFriendCodes(group, true);
                }
                send('STEAM_FAMILY_GROUP_UPDATED', { manual: true, force: true, fromCache, familyGroup: group });
            };
            const fallback = (error) => {
                const id = crypto.randomUUID();
                const listener = GM_addValueChangeListener(FAMILY_RESULT, (_, old, result) => {
                    if (result?.id !== id || result.data?.loggedInSteamId !== sid) return;
                    clearTimeout(timer);
                    GM_removeValueChangeListener(listener);
                    finish(result.data);
                });
                const timer = setTimeout(() => {
                    GM_removeValueChangeListener(listener);
                    const cache = GM_getValue(FAMILY_KEY, null);
                    if (cache?.loggedInSteamId === sid && cache.members?.length) return finish(cache, true);
                    send('STEAM_FAMILY_GROUP_UPDATED', { manual: true, error, region, loggedInSteamId: sid });
                }, 2500);
                GM_setValue('steam_family_request', id);
            };
            loadIdentityFromCookies(jar => {
                const identity = jar.valid.find(item => item.steamid === sid);
                if (!identity) return fallback('FAMILY_PERMISSION');
                fetchFamilyGroup(identity, (error, data) => error ? fallback(error) : finish(data));
            });
        });
    }

    function triggerManualFamilyRefresh(reason) {
        if (!isSteamSite) return requestSteamPage();
        refreshFamilyGroup(reason, (error, data) => {
            if (!isSteamSite) send('STEAM_FAMILY_GROUP_UPDATED', { manual: true, force: true, error, familyGroup: data });
        }, { force: true });
    }

    window.addEventListener('FAVORITES_QUERY', () => {
        send('FAVORITES_RESPONSE', { favorites: GM_getValue('favorites', []) });
    });
    // ==================== 菜单命令：管理 API Key ====================

    function showApiKeyModal() {
        // 移除已存在的模态框
        const existing = document.getElementById('tm-apikey-modal');
        if (existing) existing.remove();

        // 创建模态框样式
        const style = document.createElement('style');
        style.textContent = `
            #tm-apikey-modal {
                position: fixed; top: 0; left: 0; right: 0; bottom: 0;
                background: rgba(0,0,0,0.8); z-index: 10000;
                display: flex; align-items: center; justify-content: center;
                font-family: sans-serif;
            }
            .tm-modal-content {
                background: #1b2838; border: 1px solid #66c0f4;
                padding: 20px; border-radius: 8px; width: 400px;
                box-shadow: 0 0 20px rgba(102, 192, 244, 0.2);
                color: #c7d5e0;
            }
            .tm-title { font-size: 18px; color: #66c0f4; margin-bottom: 15px; font-weight: bold; }
            .tm-input {
                width: 100%; padding: 8px; margin-bottom: 15px;
                background: #0e1a27; border: 1px solid #2a475e;
                color: #fff; border-radius: 4px; box-sizing: border-box;
            }
            .tm-input:focus { outline: none; border-color: #66c0f4; }
            .tm-buttons { display: flex; gap: 10px; justify-content: flex-end; }
            .tm-btn {
                padding: 8px 16px; border: none; border-radius: 4px;
                cursor: pointer; font-size: 13px; color: #fff;
                transition: opacity 0.2s;
            }
            .tm-btn:hover { opacity: 0.8; }
            .tm-btn-jump { background: #67c1f5; color: #fff; margin-right: auto; }
            .tm-btn-save { background: #a4d007; }
            .tm-btn-cancel { background: #3d4450; }
        `;
        document.head.appendChild(style);

        // 创建模态框 DOM
        const modal = document.createElement('div');
        modal.id = 'tm-apikey-modal';
        modal.innerHTML = `
            <div class="tm-modal-content">
                <div class="tm-title">⚙️ 配置 Steam Web API Key</div>
                <input type="password" id="tm-apikey-input" placeholder="在此粘贴您的 API Key..." maxlength="32">
                <div class="tm-buttons">
                    <button id="tm-btn-jump" class="tm-btn tm-btn-jump">跳转申请</button>
                    <button id="tm-btn-cancel" class="tm-btn tm-btn-cancel">取消</button>
                    <button id="tm-btn-save" class="tm-btn tm-btn-save">保存</button>
                </div>
            </div>
        `;
        document.body.appendChild(modal);

        // 绑定事件
        document.getElementById('tm-btn-jump').onclick = () => window.open('https://steamcommunity.com/dev/apikey', '_blank');
        document.getElementById('tm-btn-cancel').onclick = () => modal.remove();
        document.getElementById('tm-btn-save').onclick = () => {
            const key = document.getElementById('tm-apikey-input').value.trim();
            if (/^[a-f0-9]{32}$/i.test(key)) {
                GM_setValue('steam_api_key', key);
                alert('✅ API Key 已保存！\n请刷新网页以生效。');
                modal.remove();
            } else {
                alert('❌ 请输入有效的 API Key');
            }
        };
    }

    function deleteApiKey() {
        if (confirm('⚠️ 确定要删除已保存的 Steam API Key 吗？')) {
            GM_deleteValue('steam_api_key');
            alert('🗑️ API Key 已清除');
        }
    }

    GM_registerMenuCommand("⚙️ 添加 Steam API Key", showApiKeyModal);
    GM_registerMenuCommand("🗑️ 删除 Steam API Key", deleteApiKey);
    GM_registerMenuCommand("👨‍👩‍👧 刷新 Steam 家庭组", () => triggerManualFamilyRefresh('menu'));
    if (isSteamSite) {
        if (location.hostname === 'store.steampowered.com' && location.pathname.startsWith('/account/familymanagement')) GM_addValueChangeListener('steam_family_request', (_, old, id) => {
            if (!/^[0-9a-f-]{36}$/.test(id)) return;
            const start = Date.now();
            const timer = setInterval(() => {
                const doc = unsafeWindow.document;
                const count = Number(doc.body.innerText.match(/\b([1-6])\s*\/\s*6\b/)?.[1]);
                const members = new Map();
                let loggedInSteamId = '';
                for (const img of doc.querySelectorAll('img[src*="avatars."]')) {
                    if (img.getBoundingClientRect().width < 60) continue;
                    const row = img.parentElement.parentElement;
                    let fiber = img[Object.keys(img).find(k => k.startsWith('__reactFiber'))];
                    let sid = '';
                    for (let depth = 0; fiber && depth < 14; depth++, fiber = fiber.return) {
                        const p = fiber.memoizedProps || {};
                        const value = p.steamid || p.steamID || p.strSteamID || p.member?.steamid || p.persona?.m_steamid || p.accountid;
                        if (!value) continue;
                        sid = String(value.ConvertTo64BitString?.() || value);
                        if (/^\d{1,10}$/.test(sid)) sid = String(76561197960265728n + BigInt(sid));
                        if (/^7656119\d{10}$/.test(sid)) break;
                        sid = '';
                    }
                    if (!sid) continue;
                    const lines = row.innerText.trim().split(/\n+/);
                    if (lines.some(line => /^(我|you|me)$/i.test(line.trim()))) loggedInSteamId = sid;
                    members.set(sid, { steamid: sid, name: lines[0].trim(), avatar: img.src });
                }
                if (!count || members.size !== count) {
                    if (Date.now() - start < 7000) return;
                    clearInterval(timer);
                    GM_setValue(FAMILY_RESULT, { id, error: 'API_MEMBERS_MISSING' });
                    return;
                }
                clearInterval(timer);
                const cfg = doc.getElementById('application_config');
                const user = parseJsonAttr(cfg?.getAttribute('data-userinfo')) || {};
                if (members.has(String(user.steamid))) loggedInSteamId = String(user.steamid);
                const region = loggedInSteamId && loggedInSteamId === String(user.steamid)
                    ? String(user.country_code || user.countrycode || '').toLowerCase() : '';
                const data = { region, loggedInSteamId, members: [...members.values()], fetchedAt: Date.now() };
                GM_setValue(FAMILY_KEY, data);
                syncFamilyToFriendCodes(data, true);
                GM_setValue(FAMILY_RESULT, { id, data });
            }, 500);
        });
        setTimeout(() => refreshFamilyGroup('steam-site'), 300);
        return;
    }
    window.addEventListener('STEAM_FAMILY_REFRESH_REQUEST', () => triggerManualFamilyRefresh('report-button'));

    // ==================== 汇率定时更新引擎 ====================

    const RATE_CACHE_KEY = 'exchange_rates';
    const RATE_CACHE_TS_KEY = 'exchange_rates_ts';
    const RATE_UPDATE_INTERVAL = 3600000; // 1小时 = 3600000ms

    function updateExchangeRates() {
        const lastTs = GM_getValue(RATE_CACHE_TS_KEY, 0);
        const now = Date.now();
        if (now - lastTs < RATE_UPDATE_INTERVAL) {
            console.log(`${LOG} 汇率缓存有效，跳过更新`);
            return;
        }

        console.log(`${LOG} 开始更新汇率...`);

        // 优先请求 augmentedsteam
        GM_xmlhttpRequest({
            method: "GET",
            url: "https://api.augmentedsteam.com/rates/v1",
            timeout: 10000,
            onload: function (response) {
                if (response.status === 200) {
                    try {
                        const data = JSON.parse(response.responseText);
                        GM_setValue(RATE_CACHE_KEY, data);
                        GM_setValue(RATE_CACHE_TS_KEY, Date.now());
                        console.log(`${LOG} 汇率更新成功 (augmentedsteam)`);
                        return;
                    } catch (e) {
                        console.warn(`${LOG} augmentedsteam 解析失败，降级到 er-api`);
                    }
                } else {
                    console.warn(`${LOG} augmentedsteam 请求失败 (${response.status})，降级到 er-api`);
                }
                // 降级到 er-api
                fetchErApi();
            },
            onerror: function () {
                console.warn(`${LOG} augmentedsteam 网络错误，降级到 er-api`);
                fetchErApi();
            },
            ontimeout: function () {
                console.warn(`${LOG} augmentedsteam 超时，降级到 er-api`);
                fetchErApi();
            }
        });
    }

    function fetchErApi() {
        GM_xmlhttpRequest({
            method: "GET",
            url: "https://open.er-api.com/v6/latest/CNY",
            timeout: 10000,
            onload: function (response) {
                if (response.status === 200) {
                    try {
                        const data = JSON.parse(response.responseText);
                        GM_setValue(RATE_CACHE_KEY, data);
                        GM_setValue(RATE_CACHE_TS_KEY, Date.now());
                        console.log(`${LOG} 汇率更新成功 (er-api)`);
                    } catch (e) {
                        console.error(`${LOG} er-api 解析失败:`, e);
                    }
                } else {
                    console.error(`${LOG} er-api 请求失败 (${response.status})`);
                }
            },
            onerror: function () {
                console.error(`${LOG} er-api 网络错误`);
            }
        });
    }

    if (!document.getElementById('holdexar-report-data')) {
        updateExchangeRates();
        setInterval(updateExchangeRates, RATE_UPDATE_INTERVAL);
    }

    // ==================== 数据持久化与通信 ====================

    function initialize() {
        let initSent = false;
        let lastPayload = null;
        const ready = () => send('STEAM_HELPER_READY', { helperVersion: HELPER_VERSION });
        window.addEventListener('STEAM_HELPER_HELLO', () => {
            if (lastPayload) send('STEAM_DATA_INIT', { ...lastPayload, familyGroup: buildFamilyPayload(lastPayload.loggedInUser) });
            else ready();
        });
        ready();
        GM_xmlhttpRequest({
            method: "GET",
            url: "https://steamcommunity.com/chat/clientjstoken",
            timeout: 5000,
            onload: function (response) {
                let loggedInUser = null;
                if (response.status === 200) {
                    try {
                        const res = JSON.parse(response.responseText);
                        if (res.logged_in) {
                            loggedInUser = {
                                steamid: res.steamid,
                                accountid: res.accountid,
                                account_name: res.account_name
                            };
                        }
                    } catch (e) {
                        console.error(`${LOG} 解析 clientjstoken 失败:`, e);
                    }
                }
                sendInitPayload(loggedInUser);
            },
            onerror: function () { sendInitPayload(null); },
            onabort: function () { sendInitPayload(null); },
            ontimeout: function () { sendInitPayload(null); }
        });

        function sendInitPayload(loggedInUser) {
            const apiKey = GM_getValue('steam_api_key', '');
            const payload = {
                helperVersion: HELPER_VERSION,
                capabilities: { familyGroup: true },
                hasApiKey: !!apiKey,
                favorites: GM_getValue('favorites', []),
                friendCodes: GM_getValue('steam_friend_codes', []),
                wishlist: GM_getValue('steam_wishlist', null),
                wishlistOwner: GM_getValue('steam_wishlist_owner', ''),
                exchangeRates: GM_getValue(RATE_CACHE_KEY, null),
                loggedInUser: loggedInUser,
                familyGroup: buildFamilyPayload(loggedInUser)
            };
            lastPayload = payload;
            window.dispatchEvent(new CustomEvent('STEAM_DATA_INIT', { detail: payload }));
            if (!initSent) {
                initSent = true;
                scheduleFamilyRefresh(loggedInUser);
            }
        }
    }

    // 2. 监听网页数据更新请求 (收藏, 好友码, 愿望单, API Key)
    window.addEventListener('STEAM_DATA_UPDATE', function (e) {
        const { type, data } = e.detail;
        if (type === 'favorites') {
            GM_setValue('favorites', data);
            console.log(`${LOG} 💾 已保存收藏: ${data.length} 个`);
        } else if (type === 'friendCodes') {
            GM_setValue('steam_friend_codes', data);
            console.log(`${LOG} 💾 已保存好友码: ${data.length} 个`);
        } else if (type === 'wishlist') {
            GM_setValue('steam_wishlist', data);
            GM_setValue('steam_wishlist_owner', e.detail.steamId || '');
            console.log(`${LOG} 💾 已保存愿望单数据`);
        } else if (type === 'apiKey' && /^[a-f0-9]{32}$/i.test(data)) {
            GM_setValue('steam_api_key', data);
            console.log(`${LOG} 💾 已保存 API Key`);
        }
    });

    // 3. Package 凭证持久化 —— 接管 HTML 的 localStorage
    window.addEventListener('SAVE_PACKAGE_DATA', function (e) {
        const { steamId, data } = e.detail || {};
        if (!steamId) {
            console.warn(`${LOG} SAVE_PACKAGE_DATA: 缺少 steamId，跳过`);
            return;
        }
        try {
            GM_setValue('steam_packages_' + steamId, data);
            console.log(`${LOG} 💾 已保存 Package 凭证 (steamId=${steamId}, ${Array.isArray(data) ? data.length : 0} 个)`);
        } catch (err) {
            console.error(`${LOG} Package 凭证保存失败:`, err);
        }
    });

    window.addEventListener('LOAD_PACKAGE_DATA', function (e) {
        const { steamId } = e.detail || {};
        if (!steamId) {
            console.warn(`${LOG} LOAD_PACKAGE_DATA: 缺少 steamId，跳过`);
            return;
        }
        try {
            const saved = GM_getValue('steam_packages_' + steamId, []);
            console.log(`${LOG} 📦 读取 Package 凭证 (steamId=${steamId}, ${Array.isArray(saved) ? saved.length : 0} 个)`);
            window.dispatchEvent(new CustomEvent('PACKAGE_DATA_LOADED', {
                detail: { steamId: steamId, data: saved }
            }));
        } catch (err) {
            console.error(`${LOG} Package 凭证读取失败:`, err);
            window.dispatchEvent(new CustomEvent('PACKAGE_DATA_LOADED', {
                detail: { steamId: steamId, data: [] }
            }));
        }
    });

    window.addEventListener('FAVORITES_UPDATE', function (e) {
        GM_setValue('favorites', e.detail || []);
    });

    // ==================== API 请求转发引擎 ====================

    window.addEventListener('STEAM_API_FETCH', function (e) {
        const { type, steamIds, reqId } = e.detail || {};
        if (!/^\d{17}(,\d{17}){0,5}$/.test(steamIds) || (type !== 'summary' && String(steamIds).includes(','))) return;
        const apiKey = GM_getValue('steam_api_key');
        if (!apiKey) {
            console.error(`${LOG} ❌ 未配置 API Key`);
            window.dispatchEvent(new CustomEvent('STEAM_API_RESPONSE', {
                detail: { type, reqId, success: false, error: 'NO_API_KEY' }
            }));
            return;
        }

        let url = '';

        if (type === 'summary') {
            // v2: GetPlayerSummaries
            url = `https://api.steampowered.com/ISteamUser/GetPlayerSummaries/v2/?key=${apiKey}&steamids=${steamIds}`;
        } else if (type === 'owned') {
            // v1: GetOwnedGames
            url = `https://api.steampowered.com/IPlayerService/GetOwnedGames/v1/?key=${apiKey}&steamid=${steamIds}&include_appinfo=1&include_played_free_games=1&format=json`;
        } else if (type === 'wishlist') {
            // IWishlistService: GetWishlist（支持主账号 + 家庭组成员）
            url = `https://api.steampowered.com/IWishlistService/GetWishlist/v1/?key=${apiKey}&steamid=${steamIds}`;
        } else {
            return;
        }

        console.log(`${LOG} 📡 代理请求 Steam API: ${type} (${reqId})`);

        GM_xmlhttpRequest({
            method: "GET",
            url: url,
            timeout: 15000,
            ontimeout: () => send('STEAM_API_RESPONSE', { reqId, type, success: false, error: 'TIMEOUT' }),
            onload: function (response) {
                // API 错误精准捕获：401/403 或包含 Unauthorized
                if (response.status === 401 || response.status === 403 ||
                    (response.responseText && response.responseText.includes('Unauthorized'))) {
                    const errorMsg = 'API_KEY_INVALID (Key无效或无权限，请检查Key及资料隐私设置)';
                    console.error(`${LOG} Steam 拒绝访问 [${response.status}]`);
                    // 触发 API_KEY_INVALID 事件
                    window.dispatchEvent(new CustomEvent('API_KEY_INVALID', {
                        detail: { status: response.status, reqId }
                    }));
                    window.dispatchEvent(new CustomEvent('STEAM_API_RESPONSE', {
                        detail: { reqId, type, success: false, error: errorMsg }
                    }));
                    return;
                }

                if (response.status !== 200) {
                    console.error(`${LOG} ❌ Steam API Error: ${response.status}`, response.responseText);
                    window.dispatchEvent(new CustomEvent('STEAM_API_RESPONSE', {
                        detail: { reqId, type, success: false, error: `HTTP_ERROR_${response.status}` }
                    }));
                    return;
                }

                try {
                    const data = JSON.parse(response.responseText);
                    window.dispatchEvent(new CustomEvent('STEAM_API_RESPONSE', {
                        detail: { reqId, type, success: true, data }
                    }));
                } catch (err) {
                    console.error(`${LOG} ❌ JSON 解析失败:`, err);
                    window.dispatchEvent(new CustomEvent('STEAM_API_RESPONSE', {
                        detail: { reqId, type, success: false, error: 'PARSE_ERROR' }
                    }));
                }
            },
            onerror: function (err) {
                console.error(`${LOG} Steam 网络请求失败`);
                window.dispatchEvent(new CustomEvent('STEAM_API_RESPONSE', {
                    detail: { reqId, type, success: false, error: 'NETWORK_ERROR' }
                }));
            }
        });
    });

    // ==================== 数据自动同步 (UserData) ====================
    window.addEventListener('AUTO_SYNC_USERDATA_REQUEST', (e) => {
        const reqId = e.detail?.reqId;
        const reply = detail => send('AUTO_SYNC_USERDATA_RESPONSE', { reqId, ...detail });
        GM_xmlhttpRequest({
            method: 'GET',
            url: 'https://store.steampowered.com/dynamicstore/userdata/?_=' + Date.now(),
            timeout: 10000,
            onload(response) {
                if (response.status !== 200) return reply({ success: false, error: 'HTTP_ERROR_' + response.status });
                try {
                    const { rgOwnedApps, rgWishlist, rgOwnedPackages } = JSON.parse(response.responseText);
                    reply({ success: true, data: JSON.stringify({ rgOwnedApps, rgWishlist, rgOwnedPackages }) });
                } catch { reply({ success: false, error: 'PARSE_ERROR' }); }
            },
            onerror: () => reply({ success: false, error: 'NETWORK_ERROR' }),
            ontimeout: () => reply({ success: false, error: 'TIMEOUT' }),
        });
    });

    window.addEventListener('STEAM_FETCH_TOP100', () => {
        const reply = appIds => send('STEAM_TOP100_RESPONSE', { appIds });
        GM_xmlhttpRequest({
            method: 'GET',
            anonymous: true,
            url: 'https://store.steampowered.com/search/results?filter=topsellers&hidef2p=1&category1=998&start=0&count=100&json=1',
            timeout: 10000,
            onload(response) {
                try {
                    const items = JSON.parse(response.responseText).items;
                    const ids = items.map(item => Number(item.logo?.match(/\/apps\/(\d+)\//)?.[1])).filter(Boolean);
                    reply([...new Set(ids)].slice(0, 100));
                } catch { reply([]); }
            },
            onerror: () => reply([]),
            ontimeout: () => reply([]),
        });
    });

    window.addEventListener('STEAMPY_REQUEST', (e) => {
        const { appId, subId, containerId } = e.detail || {};
        if (!/^\d+$/.test(appId) || !/^\d+$/.test(subId)) return;
        function price(url, event) {
            const reply = (success, data) => send(event, { containerId, subId, success, data });
            GM_xmlhttpRequest({
                method: 'GET', url, anonymous: true, timeout: 10000,
                headers: { Referer: new URL(url).origin + '/' },
                onload(response) {
                    if (response.status !== 200) return reply(false);
                    try { reply(true, JSON.parse(response.responseText)); }
                    catch { reply(false); }
                },
                onerror: () => reply(false),
                ontimeout: () => reply(false),
            });
        }
        price('https://steampy.com/xboot/common/plugIn/getGame?subId=' + subId + '&appId=' + appId + '&type=subid', 'STEAMPY_RESPONSE');
        price('https://steamcici.com/prod-api/user/system/shopGame/list?parentId=' + appId, 'STEAMCICI_RESPONSE');
    });

    window.addEventListener('STEAM_ADD_TO_CART_REQUEST', (e) => {
        const { subids, reqId } = e.detail || {};
        const reply = success => send('STEAM_ADD_TO_CART_RESPONSE', { reqId, success });
        if (!/^[1-9]\d*(,[1-9]\d*)*$/.test(subids) || window.navigator?.userActivation?.isActive === false) return reply(false);
        GM_xmlhttpRequest({
            method: 'GET',
            url: 'https://store.steampowered.com/api/addtocart/?packageids=' + subids,
            timeout: 15000,
            onload: response => reply(response.status === 200 && !response.finalUrl?.includes('/login')),
            onerror: () => reply(false),
            ontimeout: () => reply(false),
        });
    });

    // ==================== Epic 跨域多地区查价代理 ====================
    window.addEventListener('EPIC_PRICE_REQUEST', function (e) {
        const { gameName, containerId } = e.detail;
        if (!gameName) return;

        console.log(`${LOG} 📡 代理请求 Epic 地区比价: ${gameName}`);
        
        const regions = ["CN", "TR"];
        const results = {};
        let completed = 0;
        let received = 0;

        regions.forEach(code => {
            const payload = {
                query: `query searchStoreQuery($keywords: String, $country: String!, $locale: String) {
                          Catalog {
                            searchStore(keywords: $keywords, country: $country, locale: $locale) {
                              elements {
                                title
                                id
                                namespace
                                productSlug
                                urlSlug
                                price(country: $country) {
                                  totalPrice {
                                    discountPrice
                                    originalPrice
                                    currencyCode
                                  }
                                }
                              }
                            }
                          }
                        }`,
                variables: {
                    keywords: gameName,
                    country: code,
                    locale: "zh-CN"
                }
            };

            GM_xmlhttpRequest({
                method: "POST",
                url: "https://store.epicgames.com/graphql",
                data: JSON.stringify(payload),
                headers: {
                    "Content-Type": "application/json",
                    "User-Agent": "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36"
                },
                timeout: 10000,
                onload: function (response) {
                    if (response.status === 200) {
                        try {
                            const res = JSON.parse(response.responseText);
                            const elements = res.data.Catalog.searchStore.elements || [];
                            results[code] = elements;
                            received++;
                        } catch (err) {
                            results[code] = [];
                        }
                    } else {
                        results[code] = [];
                    }
                    checkCompletion();
                },
                onerror: function () {
                    results[code] = [];
                    checkCompletion();
                },
                ontimeout: function () {
                    results[code] = [];
                    checkCompletion();
                }
            });
        });

        function checkCompletion() {
            completed++;
            if (completed === regions.length) {
                console.log(`${LOG} ✅ Epic 地区比价数据收集完毕，准备回传...`);
                window.dispatchEvent(new CustomEvent('EPIC_PRICE_RESPONSE', {
                    detail: { containerId, gameName, success: received > 0, results }
                }));
            }
        }
    });

    initialize();
})();
