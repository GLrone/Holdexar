(function () {
  'use strict';

  const rawNode = document.getElementById('holdexar-report-data');
  const DATA = rawNode ? JSON.parse(rawNode.textContent || '{}') : {};
  const GAMES = Array.isArray(DATA.games) ? DATA.games : [];
  const BUNDLES = Array.isArray(DATA.bundles) ? DATA.bundles : [];
  const REGIONS = Array.isArray(DATA.regions) ? DATA.regions : [];
  const TAGS = Array.isArray(DATA.tags) ? DATA.tags : [];
  const AUTHOR_URL = DATA.authorUrl || '';
  const GIFT_THRESHOLD = 1.15;
  const BATCH_SIZE = 40;

  const regionMap = Object.create(null);
  for (const r of REGIONS) regionMap[String(r.c || '').toLowerCase()] = r;

  const gameById = new Map();
  for (const g of GAMES) gameById.set(g.id, g);
  const bundleById = new Map(BUNDLES.map((b) => [b.bid, b]));
  const bundleGameById = new Map((DATA.bundleGames || []).map((g) => [g.id, g]));
  const bundlesByGame = new Map();
  for (const b of BUNDLES) {
    for (const id of b.aids || []) {
      if (!bundlesByGame.has(id)) bundlesByGame.set(id, []);
      bundlesByGame.get(id).push(b);
    }
  }

  // 未连接助手时保留本地导入和收藏。
  const LS = {
    helper: 'holdexar.html.helper',
    fav: 'holdexar.html.fav',
    owned: 'holdexar.html.owned',
    owner: 'holdexar.html.owner',
    family: 'holdexar.html.family',
    wishlist: 'holdexar.html.wishlist',
    familyWish: 'holdexar.html.familyWish',
    friends: 'holdexar.html.friends',
    autoSync: 'holdexar.html.autosync',
    theme: 'holdexar.html.theme',
  };

  function readSet(key) {
    try {
      const arr = JSON.parse(localStorage.getItem(key) || '[]');
      return new Set(Array.isArray(arr) ? arr.map(Number).filter(Boolean) : []);
    } catch (_) {
      return new Set();
    }
  }
  function writeSet(key, set) {
    try {
      localStorage.setItem(key, JSON.stringify(Array.from(set)));
    } catch (_) {}
  }

  const state = {
    view: 'games',
    layout: 'grid',
    searchResults: null,
    sort: 'smart',
    region: '',
    filterMode: 'global',
    filterPriceRegion: 'cn',
    top3: true,
    onlyDiscounted: false,
    hideOwned: false,
    wishlistPriority: false,
    strictRegion: false,
    toleranceYuan: 5,
    tagId: 0,
    hlNew: false,
    hlEqual: false,
    hlNon: false,
    onlyEpic: false,
    onlyHb: false,
    onlyXgp: false,
    onlyFamily: false,
    onlyGiftable: false,
    priceMin: null,
    priceMax: null,
    diffType: 'percent',
    diffMin: null,
    diffMax: null,
    rcMin: null,
    rcMax: null,
    rateMin: null,
    rateMax: null,
    favSet: readSet(LS.fav),
    ownedSet: new Set(),
    familySet: readSet(LS.family),
    wishlistSet: readSet(LS.wishlist),
    familyWish: readSet(LS.familyWish),
    top100Order: rankMap(DATA.top100),
    filtered: [],
    rendered: 0,
    activePopoverId: null,
    activePopoverCard: null,
    activePopoverBtn: null,
    activePopoverScrollY: 0,
    activeGiftAnchor: null,
    pendingImportKind: 'self',
    privacyTimer: null,
  };

  const $ = (id) => document.getElementById(id);

  function esc(s) {
    return String(s == null ? '' : s)
      .replace(/&/g, '&amp;')
      .replace(/</g, '&lt;')
      .replace(/>/g, '&gt;')
      .replace(/"/g, '&quot;');
  }

  function fmtYuan(fen) {
    if (!fen || fen <= 0) return '—';
    return '¥' + (fen / 100).toFixed(2);
  }

  function flagUrl(code) {
    return 'https://flagcdn.com/20x15/' + String(code || 'cn').toLowerCase() + '.png';
  }

  function regionName(code) {
    const r = regionMap[String(code || '').toLowerCase()];
    return r ? r.n : String(code || '').toUpperCase();
  }

  function calcDiffRatio(cnFen, targetFen) {
    if (!cnFen || cnFen <= 0 || !targetFen || targetFen <= 0 || targetFen >= cnFen) return null;
    const ratio = (targetFen / cnFen) * 10;
    const savePct = ((cnFen - targetFen) / cnFen) * 100;
    return {
      fold: Math.max(0.1, Math.min(9.9, ratio)).toFixed(1),
      savePct: savePct.toFixed(1),
      saveYuan: Math.max(1, Math.round((cnFen - targetFen) / 100)),
      rawRatio: (cnFen - targetFen) / cnFen,
    };
  }

  function calcPremiumPct(cnFen, targetFen) {
    if (!cnFen || cnFen <= 0 || !targetFen || targetFen <= cnFen) return null;
    return Math.round(((targetFen - cnFen) / cnFen) * 100);
  }

  function onSenderTrack(senderFen, receiverFen) {
    return senderFen > 0 && receiverFen > 0 && receiverFen <= senderFen * GIFT_THRESHOLD;
  }

  function formatReviews(n) {
    if (!n || n <= 0) return '';
    if (n >= 10000) return (n / 10000).toFixed(n >= 100000 ? 0 : 1) + '万评';
    return n.toLocaleString('zh-CN') + '评';
  }

  function getPriceCell(game, code) {
    if (!game.p) return null;
    const c = game.p[String(code || '').toLowerCase()];
    return c && c[0] > 0 && c[2] !== 1 ? c : null;
  }

  function getSortedRegions(game) {
    const out = [];
    if (!game.p) return out;
    for (const code of Object.keys(game.p)) {
      const cell = game.p[code];
      if (!cell || cell[0] <= 0 || cell[2] === 1) continue;
      out.push({ code: code.toLowerCase(), native: cell[1] || '', cny: cell[0] });
    }
    out.sort((a, b) => a.cny - b.cny);
    return out;
  }

  function getLowestNonCn(game) {
    const list = getSortedRegions(game).filter((x) => x.code !== 'cn');
    return list.length ? list[0] : null;
  }

  function getTargetInfo(game) {
    if (state.region) {
      const c = getPriceCell(game, state.region);
      if (c) return { code: state.region, native: c[1] || '', cny: c[0] };
      return null;
    }
    return getLowestNonCn(game);
  }

  // ==================== 筛选与排序 ====================
  function computeActiveFilterCount() {
    let n = 0;
    if (state.onlyDiscounted) n++;
    if (state.hideOwned) n++;
    if (state.wishlistPriority) n++;
    if (state.strictRegion) n++;
    if (state.tagId > 0) n++;
    if (state.hlNew || state.hlEqual || state.hlNon) n++;
    if (state.onlyEpic || state.onlyHb || state.onlyXgp || state.onlyFamily) n++;
    if (state.onlyGiftable) n++;
    if (state.priceMin != null || state.priceMax != null) n++;
    if (state.diffMin != null || state.diffMax != null) n++;
    if (state.rcMin != null || state.rcMax != null) n++;
    if (state.rateMin != null || state.rateMax != null) n++;
    return n;
  }

  function updateFilterBadges() {
    const n = computeActiveFilterCount();
    ['filterBadgeDesktop', 'filterBadgeMobile'].forEach((id) => {
      const el = $(id);
      if (!el) return;
      el.textContent = String(n);
      el.style.display = n > 0 ? 'inline-flex' : 'none';
    });
  }

  function searchCatalog(value) {
    const keyword = value.trim().toLowerCase();
    if (!keyword) return null;
    const matches = (...fields) => fields.some((field) => String(field ?? '').toLowerCase().includes(keyword));
    const appIds = new Set(GAMES.filter((g) => matches(g.n, g.ne, g.id)).map((g) => g.id));
    const bundleIds = new Set(BUNDLES.filter((b) => matches(b.n, b.bid)).map((b) => b.bid));
    for (const appId of appIds) {
      for (const b of bundlesByGame.get(appId) || []) bundleIds.add(b.bid);
    }
    const bundles = BUNDLES.filter((b) => bundleIds.has(b.bid));
    for (const b of bundles) {
      for (const id of b.aids || []) appIds.add(id);
    }
    return { games: GAMES.filter((g) => appIds.has(g.id)), bundles };
  }

  function refreshResults() {
    const search = state.searchResults;
    const bundles = search ? search.bundles : state.view === 'bundles' ? BUNDLES : [];
    $('bundleView').hidden = !bundles.length;
    $('bundleSearchHeading').hidden = !search;
    renderBundles(bundles);
    filterAndSortGames();
  }

  function filterAndSortGames() {
    const search = state.searchResults;
    if (!search && state.view === 'bundles') {
      $('gameView').hidden = true;
      updateStats();
      return;
    }
    const tolFen = Math.max(0, Math.round((state.toleranceYuan || 0) * 100));
    const hlAny = state.hlNew || state.hlEqual || state.hlNon;
    const out = [];

    for (const g of search?.games ?? GAMES) {
      if (state.sort === 'top100' && !state.top100Order.has(g.id)) continue;
      if (state.onlyDiscounted && !(g.d > 0)) continue;
      if (state.hideOwned && (owned(g.id) || (g.fs && state.familySet.has(g.id)))) continue;
      if (state.tagId > 0 && (!g.tg || !g.tg.includes(state.tagId))) continue;
      if (state.onlyEpic && !g.ep) continue;
      if (state.onlyHb && !g.hb) continue;
      if (state.onlyXgp && !g.xgp) continue;
      if (state.onlyFamily && !g.fs) continue;

      if (hlAny) {
        const match =
          (state.hlNew && g.hl === 1) ||
          (state.hlEqual && g.hl === 2) ||
          (state.hlNon && g.hl !== 1 && g.hl !== 2);
        if (!match) continue;
      }

      if (state.rcMin != null && (g.rc || 0) < state.rcMin) continue;
      if (state.rcMax != null && (g.rc || 0) > state.rcMax) continue;
      if (state.rateMin != null && (g.r || 0) < state.rateMin) continue;
      if (state.rateMax != null && (g.r || 0) > state.rateMax) continue;

      if (state.priceMin != null || state.priceMax != null) {
        const pCell = getPriceCell(g, state.filterPriceRegion);
        const pYuan = pCell ? pCell[0] / 100 : null;
        if (pYuan == null) continue;
        if (state.priceMin != null && pYuan < state.priceMin) continue;
        if (state.priceMax != null && pYuan > state.priceMax) continue;
      }

      const cnFen = g.cp || 0;
      const target = getTargetInfo(g);
      const lowest = getLowestNonCn(g);

      if (state.region) {
        if (!target) continue;
        if (state.filterMode === 'global') {
          if (lowest && target.cny > lowest.cny + tolFen) continue;
        } else if (state.filterMode === 'cheaper') {
          if (!(cnFen > 0 && target.cny < cnFen)) continue;
        } else if (state.filterMode === 'highdiff') {
          if (!(cnFen > 0 && cnFen - target.cny >= 2000)) continue;
        }
        if (state.strictRegion && !(cnFen > 0 && target.cny + tolFen < cnFen)) continue;
      } else if (state.strictRegion) {
        if (!(cnFen > 0 && lowest && lowest.cny + tolFen < cnFen)) continue;
      }

      if (state.onlyGiftable) {
        if (!(cnFen > 0 && target && target.cny < cnFen && onSenderTrack(target.cny, cnFen))) continue;
      }

      if (state.diffMin != null || state.diffMax != null) {
        if (!(cnFen > 0 && target)) continue;
        const val =
          state.diffType === 'percent'
            ? ((cnFen - target.cny) / cnFen) * 100
            : (cnFen - target.cny) / 100;
        if (state.diffMin != null && val < state.diffMin) continue;
        if (state.diffMax != null && val > state.diffMax) continue;
      }

      out.push(g);
    }

    const sortKey = state.sort;
    out.sort((a, b) => {
      if (sortKey === 'top100') return state.top100Order.get(a.id) - state.top100Order.get(b.id);
      if (state.favSet.has(a.id) !== state.favSet.has(b.id)) return state.favSet.has(a.id) ? -1 : 1;
      if (state.wishlistPriority) {
        const wa = state.familyWish.has(a.id) || state.wishlistSet.has(a.id) ? 1 : 0;
        const wb = state.familyWish.has(b.id) || state.wishlistSet.has(b.id) ? 1 : 0;
        if (wa !== wb) return wb - wa;
      }
      // 保留导出时的商店顺序，避免用舍入后的分数重排。
      if (sortKey === 'smart') return 0;
      const ta = getTargetInfo(a);
      const tb = getTargetInfo(b);
      const da = a.cp > 0 && ta ? a.cp - ta.cny : -1;
      const db = b.cp > 0 && tb ? b.cp - tb.cny : -1;
      const ra = a.cp > 0 && ta && ta.cny < a.cp ? (a.cp - ta.cny) / a.cp : -1;
      const rb = b.cp > 0 && tb && tb.cny < b.cp ? (b.cp - tb.cny) / b.cp : -1;

      if (sortKey === 'diff_rate') return rb - ra || db - da || (b.rc || 0) - (a.rc || 0);
      if (sortKey === 'diff') return db - da || rb - ra;
      if (sortKey === 'price_asc') {
        const pa = ta ? ta.cny : 99999999;
        const pb = tb ? tb.cny : 99999999;
        return pa - pb || (b.r || 0) - (a.r || 0);
      }
      if (sortKey === 'rate') return (b.rc || 0) - (a.rc || 0) || (b.r || 0) - (a.r || 0);
      if (sortKey === 'discount') return (b.d || 0) - (a.d || 0) || db - da;
      if (sortKey === 'new2026') {
        return String(b.rd || '').localeCompare(String(a.rd || '')) || (b.rc || 0) - (a.rc || 0);
      }
      // default: 史低优先 + 差价 + 评测热度
      const ha = a.hl === 1 ? 3 : a.hl === 2 ? 2 : a.d > 0 ? 1 : 0;
      const hb = b.hl === 1 ? 3 : b.hl === 2 ? 2 : b.d > 0 ? 1 : 0;
      return hb - ha || db - da || (b.rc || 0) - (a.rc || 0);
    });

    if (state.activePopoverId) window.closePopover();
    state.filtered = out;
    state.rendered = 0;
    $('gameView').hidden = !out.length && Boolean(search?.bundles.length);
    $('gameSearchHeading').hidden = !search || !out.length;
    const grid = $('cardGrid');
    hideOwners();
    grid.innerHTML = '';
    updateStats();
    renderNextBatch();
  }

  function updateStats() {
    const el = $('stats');
    if (!el) return;
    if (state.searchResults) {
      const bundles = BUNDLES.length ? ' · ' + state.searchResults.bundles.length + ' 个捆绑包' : '';
      el.textContent = state.filtered.length + ' 款游戏' + bundles;
    } else if (state.view === 'bundles') {
      el.textContent = '共 ' + BUNDLES.length + ' 个捆绑包';
    } else if (state.sort === 'top100') {
      el.textContent = '畅销榜 · ' + state.filtered.length + ' 款';
    } else {
      el.textContent = '显示 ' + state.filtered.length + ' / ' + GAMES.length + ' 款游戏';
    }
  }

  function buildGameCardHTML(g) {
    const list = state.layout === 'list';
    const classes = list ? ['game-card', 'list-layout'] : ['game-card'];
    const [status, statusText] = statusFor(g.id);
    if (status) classes.push(status);
    if (state.favSet.has(g.id)) classes.push('favorite');

    const cover =
      g.img ||
      'https://shared.akamai.steamstatic.com/store_item_assets/steam/apps/' + g.id + '/header.jpg';

    const statusCorner = status ? '<span tabindex="0" class="status-badge ' + status +
      '" data-owner-id="' + g.id + '">' + esc(statusText) + '<span class="sb-q">?</span></span>' : '';

    let topRightCorner = '';
    if (g.d > 0) {
      const hlType = g.hl === 1 || g.hl === 2 || g.hl === 3 ? g.hl : 0;
      const hlText = hlType === 1 ? '新史低' : hlType === 2 ? '史低' : '非史低';
      topRightCorner =
        (list ? '' : '<div class="discount-badges-container">') +
        '<div class="discount-badge hl-type-' +
        hlType +
        '"><span>-' +
        g.d +
        '%</span><span class="db-text">' +
        hlText +
        '</span></div>' + (list ? '' : '</div>');
    }

    // 左下角：EPIC / HB 渠道角标（展示真实日期与包名详情）
    let bottomLeftCorner = '';
    if ((g.ep || g.hb) && state.layout !== 'list') {
      const epicLabel = g.ep === '1' ? 'EPIC 曾送过' : 'EPIC ' + g.ep + ' 送过';
      const hbLabel = g.hb === '1' ? 'HB 月包/慈善包' : g.hb;
      bottomLeftCorner =
        '<div class="bottom-left-badges grid-only">' +
        (g.ep ? '<div class="epic-badge" title="' + esc(epicLabel) + '"><span class="epic-icon"></span>' + esc(epicLabel) + '</div>' : '') +
        (g.hb ? '<div class="hb-badge" title="' + esc(hbLabel) + '"><span class="hb-icon"></span>' + esc(hbLabel) + '</div>' : '') +
        '</div>';
    }

    const rateVal = g.r || 0;
    const rateCls = rateVal >= 80 ? '' : rateVal >= 70 ? ' medium' : ' low';
    let tags = state.sort === 'top100' ? '<strong class="rank-tag">#' + state.top100Order.get(g.id) + '</strong>' : '';
    if (rateVal > 0) tags += '<span class="tag rating' + rateCls + '">' + Math.round(rateVal) + '%</span>';
    if (g.rc > 0) tags += '<span class="tag reviews">' + formatReviews(g.rc) + '</span>';
    if (g.fs) tags += '<span class="tag family-share" title="支持家庭共享"><span class="tag-icon"></span></span>';
    if (g.tc) tags += '<span class="tag trading-card" title="含集换式卡牌"><span class="tag-icon"></span></span>';
    if (g.xgp) tags += '<span class="tag xgp" title="XGP 在库"><span class="tag-icon"></span></span>';
    if (list) {
      if (g.ep) tags += '<span class="tag epic-logo" title="EPIC 曾送过"></span>';
      if (g.hb) tags += '<span class="tag hb-logo" title="HB 月包/慈善包"></span>';
      tags = '<div class="ratings-group">' + tags + '</div>';
    }
    tags +=
      '<a class="steam-btn steam-link" href="https://store.steampowered.com/app/' +
      g.id +
      '/" target="_blank" rel="noopener noreferrer" onclick="event.stopPropagation()"><span class="steam-icon"></span>Steam</a>';

    const fav = state.favSet.has(g.id);
    const star = '<button class="star-btn' + (fav ? ' active' : '') + '" data-action="favorite" data-appid="' +
      g.id + '" aria-label="' + (fav ? '取消收藏' : '收藏') + '" aria-pressed="' + fav + '">' + (fav ? '★' : '☆') + '</button>';
    if (!list) tags += star;
    const target = getTargetInfo(g);
    const ratio = target ? calcDiffRatio(g.cp, target.cny) : null;
    let priceRows =
      '<div class="price-row">' +
      '<span class="price-label"><img class="flag-icon" src="' +
      flagUrl('cn') +
      '" alt="CN"> 国区</span>' +
      '<span class="price-value cn">' +
      fmtYuan(g.cp) +
      '</span></div>';

    if (target) {
      const diffBadge = ratio
        ? '<span class="diff-badge positive" title="比国区便宜 ' +
          ratio.savePct +
          '%，相当于国区 ' +
          ratio.fold +
          ' 折">省¥' +
          ratio.saveYuan +
          ' · ' +
          ratio.fold +
          '折</span>'
        : '';
      priceRows +=
        '<div class="price-row">' +
        '<span class="price-label"><img class="flag-icon" src="' +
        flagUrl(target.code) +
        '" alt="' +
        esc(target.code) +
        '"> ' +
        esc(regionName(target.code)) +
        '</span>' +
        '<span class="price-diff"><span class="price-value lowest">' +
        fmtYuan(target.cny) +
        '</span>' +
        (list ? '' : diffBadge) + '</span></div>' +
        (list ? diffBadge : '');
    }

    if (state.top3 && state.layout === 'grid') {
      const top3List = getSortedRegions(g)
        .filter((x) => x.code !== 'cn' && (!target || x.code !== target.code))
        .slice(0, 2);
      for (const item of top3List) {
        const valCls = g.cp > 0 && item.cny > g.cp ? 'expensive' : 'lowest';
        priceRows +=
          '<div class="price-row">' +
          '<span class="price-label"><img class="flag-icon" src="' +
          flagUrl(item.code) +
          '" alt="' +
          esc(item.code) +
          '"> ' +
          esc(regionName(item.code)) +
          '</span>' +
          '<span class="price-value ' +
          valCls +
          '" style="font-size:12px;">' +
          fmtYuan(item.cny) +
          '</span></div>';
      }
    }

    return (
      '<article class="' +
      classes.join(' ') +
      '" data-appid="' +
      g.id +
      '">' +
      '<div class="cover-wrapper">' +
      '<img class="cover" src="' +
      esc(cover) +
      '" data-appid="' +
      g.id +
      '" data-retry="0" alt="' +
      esc(g.n) +
      '" loading="lazy" decoding="async" onerror="onCoverError(this)">' +
      statusCorner +
      (list ? '' : topRightCorner) +
      bottomLeftCorner +
      '<a class="appid-badge" href="https://steamdb.info/app/' +
      g.id +
      '/" target="_blank" rel="noopener noreferrer" onclick="event.stopPropagation()">' +
      g.id +
      '</a></div>' +
      (list ? '<div class="info"><div class="title-row">' : '<div class="card-body">') +
      '<div><div class="game-title" title="' +
      esc(g.n) +
      '">' +
      esc(g.n) +
      '</div>' +
      (g.ne && g.ne !== g.n ? '<div class="game-subtitle">' + esc(g.ne) + '</div>' : '') +
      '</div>' +
      (list ? topRightCorner + star + '</div>' : '') +
      '<div class="tags-row">' +
      tags +
      '</div>' +
      '<div class="price-section">' +
      priceRows +
      '</div>' +
      '<div class="card-action-row"><button type="button" class="details-btn" data-action="popover" data-appid="' +
      g.id +
      '">全区价格与赠礼 <span class="arrow">▼</span></button>' +
      (owned(g.id) ? '' : '<button class="details-btn trend-btn" data-action="cart" data-appid="' + g.id +
        '" aria-pressed="' + cart.has(g.id) + '">' + (cart.has(g.id) ? '移出' : '加购') + '</button>') + '</div>' +
      '</div></article>'
    );
  }

  function renderNextBatch() {
    if ($('gameView').hidden) return;
    const grid = $('cardGrid');
    const loader = $('loader');
    const end = Math.min(state.rendered + BATCH_SIZE, state.filtered.length);
    if (end <= state.rendered) {
      if (loader) {
        loader.textContent =
          state.sort === 'top100' && !state.top100Order.size ? state.rankMessage :
          state.filtered.length === 0 ? '没有符合条件的游戏，试试放宽筛选条件' : '已全部加载完成';
      }
      return;
    }
    const frag = document.createDocumentFragment();
    const wrap = document.createElement('div');
    let html = '';
    for (let i = state.rendered; i < end; i++) {
      html += buildGameCardHTML(state.filtered[i]);
    }
    wrap.innerHTML = html;
    while (wrap.firstChild) frag.appendChild(wrap.firstChild);
    grid.appendChild(frag);
    state.rendered = end;
    if (loader) {
      loader.textContent =
        state.rendered < state.filtered.length
          ? '已加载 ' + state.rendered + ' / ' + state.filtered.length + '，向下滚动加载更多...'
          : '已全部加载完成';
    }
  }

  // ==================== 全区价格浮窗 & 新版 ×1.15 赠礼分析（与 HlGameCard.vue 落位一致） ====================
  function computePopoverPos() {
    const pop = $('popover');
    if (!pop || !state.activePopoverId) return;
    const card = state.activePopoverCard;
    const btn = state.activePopoverBtn;
    if (!card || !card.isConnected) {
      window.closePopover();
      return;
    }
    const w = pop.offsetWidth || 420;
    const h = pop.offsetHeight || 360;
    const navH = ($('navbar')?.offsetHeight || 68) + 8;
    let left;
    let top;
    if (state.layout === 'list' && btn && btn.isConnected) {
      const btnRect = btn.getBoundingClientRect();
      left = btnRect.left - w - 8;
      if (left < 8) left = 8;
      top = btnRect.top;
    } else {
      const rect = card.getBoundingClientRect();
      left = rect.right + 12;
      if (rect.right + 12 + w > window.innerWidth) {
        left = rect.left - w - 12;
      }
      if (left < 8) left = 8;
      top = rect.top;
    }
    const maxH = Math.max(240, window.innerHeight - navH - 12);
    pop.style.maxHeight = maxH + 'px';
    const clampedH = Math.min(h, maxH);
    top = Math.max(navH, Math.min(top, Math.max(navH, window.innerHeight - clampedH - 12)));
    pop.style.position = 'fixed';
    pop.style.right = '';
    pop.style.left = Math.round(left) + 'px';
    pop.style.top = Math.round(top) + 'px';
  }

  function computeGiftPopupPos() {
    const gp = $('giftingPopup');
    const pop = $('popover');
    const anchor = state.activeGiftAnchor;
    if (!gp || !gp.classList.contains('show')) return;
    if (!anchor || !anchor.isConnected || !pop || !pop.classList.contains('show')) {
      gp.classList.remove('show');
      gp.style.display = 'none';
      state.activeGiftAnchor = null;
      return;
    }
    const popRect = pop.getBoundingClientRect();
    const rowRect = anchor.getBoundingClientRect();
    const w = gp.offsetWidth || 440;
    const h = gp.offsetHeight || 320;
    const navH = ($('navbar')?.offsetHeight || 68) + 8;
    const maxH = Math.max(240, window.innerHeight - navH - 12);
    gp.style.maxHeight = maxH + 'px';
    const clampedH = Math.min(h, maxH);
    let left = popRect.right + 8;
    if (popRect.right + 8 + w > window.innerWidth) {
      left = popRect.left - w - 8;
    }
    if (left < 8) left = 8;
    const top = Math.max(navH, Math.min(rowRect.top, Math.max(navH, window.innerHeight - clampedH - 12)));
    gp.style.position = 'fixed';
    gp.style.right = '';
    gp.style.left = Math.round(left) + 'px';
    gp.style.top = Math.round(top) + 'px';
  }

  function setPriceView(pop, mode) {
    pop.classList.toggle('chart-view', mode === 'chart');
    pop.querySelector('[data-price-list]').hidden = mode !== 'list';
    pop.querySelector('[data-price-chart]').hidden = mode !== 'chart';
    for (const btn of pop.querySelectorAll('[data-price-mode]')) {
      btn.setAttribute('aria-pressed', String(btn.dataset.priceMode === mode));
    }
  }

  function renderPriceChart(pop, prices, game) {
    const max = prices.at(-1)?.cny || 1;
    const min = prices[0]?.cny;
    const listed = new Set(prices.map((price) => price.code));
    const unavailable = REGIONS.filter((r) => !listed.has(r.c)).map((r) => ({
      code: r.c,
      cny: game?.p?.[r.c]?.[2] === 1 ? 0 : null,
    }));
    const columns = [...prices, ...unavailable].map(({ code, cny, native }) => {
      const name = regionName(code);
      const label = cny > 0 ? fmtYuan(cny) : cny === 0 ? '免费' : '暂无报价';
      const canGift = game && cny > 0;
      const tag = canGift ? 'button' : 'div';
      const interactive = canGift ? ' type="button" data-gift-region="' + esc(code) + '"' : '';
      const tone = code === 'cn' ? ' cn-region' : cny > 0 && cny === min ? ' lowest-region' : '';
      const title = name + ' · ' + label + (native && code !== 'cn' ? ' · ' + native : '');
      return '<' + tag + interactive + ' class="regional-bar' + tone + '" title="' + esc(title) + '">' +
        '<span class="regional-bar-value">' + label + '</span>' +
        '<span class="regional-bar-track" aria-hidden="true"><span style="height:' + ((cny ?? 0) / max * 100) + '%"></span></span>' +
        '<span class="regional-bar-name"><img alt="" src="' + esc(flagUrl(code)) + '">' + esc(name) + '</span></' + tag + '>';
    });
    pop.querySelector('[data-price-chart]').innerHTML =
      '<div class="regional-chart-currency">折合人民币（¥）</div>' +
      '<div class="regional-bars" tabindex="0" role="region" aria-label="各地区价格柱状图">' + columns.join('') + '</div>';
  }

  function renderRelatedBundles(appid) {
    const bundles = bundlesByGame.get(appid) || [];
    const details = $('relatedBundles');
    details.hidden = !bundles.length;
    details.open = false;
    $('relatedBundleTitle').textContent = '关联捆绑包 · ' + bundles.length;
    $('relatedBundleList').innerHTML = bundles.map((b) => {
      const low = bundlePrices(b)[0];
      return '<button class="related-bundle" type="button" data-related-bundle="' + b.bid + '">' +
        '<span>' + esc(b.n) + '</span>' +
        (low ? '<strong><img alt="' + esc(regionName(low.code)) + '" src="' + esc(flagUrl(low.code)) + '">' +
          fmtYuan(low.cny) + '</strong>' : '') +
        '</button>';
    }).join('');
  }

  function openPopover(appid, anchorEl) {
    const g = gameById.get(appid);
    if (!g) return;
    window.closeBundlePopover();
    state.activePopoverId = appid;
    state.activePopoverBtn = anchorEl || null;
    state.activePopoverCard = anchorEl ? anchorEl.closest('.game-card') : null;
    state.activePopoverScrollY = scrollY;
    state.activeGiftAnchor = null;
    const gp = $('giftingPopup');
    if (gp) {
      gp.classList.remove('show');
      gp.style.display = 'none';
    }
    const pop = $('popover');
    $('popoverCover').src =
      g.img ||
      'https://shared.akamai.steamstatic.com/store_item_assets/steam/apps/' + g.id + '/header.jpg';
    $('popoverTitle').textContent = g.n;
    showQuotes(g);

    const list = getSortedRegions(g);
    const lowestNonCn = getLowestNonCn(g);
    let gridHtml = '';
    for (const item of list) {
      const cls = ['popover-item'];
      if (item.code === 'cn') cls.push('cn-region');
      else if (lowestNonCn && item.cny <= lowestNonCn.cny + 50) cls.push('lowest-region');

      let cnyCls = 'same';
      let ratioTag = '';
      if (item.code !== 'cn' && g.cp > 0) {
        if (item.cny < g.cp) {
          cnyCls = 'cheaper';
          const r = calcDiffRatio(g.cp, item.cny);
          if (r) ratioTag = '<span class="gpw-ratio-tag">' + r.fold + '折</span>';
        } else if (item.cny > g.cp) {
          cnyCls = 'expensive';
          const p = calcPremiumPct(g.cp, item.cny);
          if (p) ratioTag = '<span class="gpw-ratio-tag is-premium">+' + p + '%</span>';
        }
      }
      gridHtml +=
        '<div class="' +
        cls.join(' ') +
        '" data-gift-region="' +
        item.code +
        '" title="点击查看从该区跨区赠礼分析（×1.15 双轨规则）">' +
        '<img class="flag" src="' +
        flagUrl(item.code) +
        '" alt="' +
        esc(item.code) +
        '">' +
        '<span class="name">' +
        esc(regionName(item.code)) +
        ratioTag +
        '</span>' +
        '<span class="prices"><span class="orig">' +
        esc(item.native) +
        '</span><span class="cny ' +
        cnyCls +
        '">' +
        fmtYuan(item.cny) +
        '</span></span></div>';
    }
    $('popoverGrid').innerHTML = gridHtml || '<div style="color:#8f98a0;font-size:12px;">暂无地区价格</div>';
    $('popoverFooter').innerHTML =
      '<span style="font-size:11px;color:var(--text-dim);">💡 点击任意地区查看 Steam ×1.15 跨区赠礼实付分析</span>';
    renderPriceChart(pop, list, g);
    setPriceView(pop, 'list');
    renderRelatedBundles(appid);

    pop.classList.add('show');
    pop.style.display = 'flex';
    pop.querySelector('.popover-body').scrollTop = 0;
    computePopoverPos();
  }

  function positionPopover(pop, anchorEl) {
    if (!anchorEl) return;
    const card = anchorEl.closest('.bundle-card, .game-card') || anchorEl;
    const rect = card.getBoundingClientRect();
    const pw = pop.offsetWidth || 440;
    const ph = pop.offsetHeight || 360;
    const navH = ($('navbar')?.offsetHeight || 68) + 8;
    let left = rect.right + 12;
    if (left + pw > window.innerWidth - 12) left = Math.max(8, rect.left - pw - 12);
    const top = Math.max(navH, Math.min(rect.top, Math.max(navH, window.innerHeight - ph - 12)));
    pop.style.position = 'fixed';
    pop.style.right = '';
    pop.style.left = Math.round(left) + 'px';
    pop.style.top = Math.round(top) + 'px';
  }

  function openGiftingPopup(appid, senderCode, anchorRow) {
    const g = gameById.get(appid);
    if (!g) return;
    const list = getSortedRegions(g);
    const sender = list.find((x) => x.code === senderCode);
    if (!sender) return;
    state.activeGiftAnchor = anchorRow || null;

    const senderTrack = [];
    const receiverTrack = [];
    for (const r of list) {
      if (r.code === senderCode) continue;
      if (onSenderTrack(sender.cny, r.cny)) {
        senderTrack.push({ ...r, pay: sender.cny });
      } else {
        receiverTrack.push({ ...r, pay: r.cny });
      }
    }

    const renderRows = (arr, isSender) =>
      arr
        .map(
          (r) =>
            '<div class="popover-item">' +
            '<img class="flag" src="' +
            flagUrl(r.code) +
            '">' +
            '<span class="name">' +
            esc(regionName(r.code)) +
            '<span class="gift-pay-badge ' +
            (isSender ? 'is-sender' : 'is-receiver') +
            '">' +
            (isSender ? '按低价实付' : '按收礼区实付 ↗') +
            '</span></span>' +
            '<span class="prices"><span class="cny ' +
            (isSender ? 'cheaper' : 'expensive') +
            '">' +
            fmtYuan(r.pay) +
            '</span></span></div>',
        )
        .join('');

    const friendChip = (f, can, note) => {
      const av = /^https:\/\/[a-z0-9.-]+\.steamstatic\.com\//i.test(f.avatar)
        ? '<img class="gifting-friend-avatar" alt="" src="' + esc(f.avatar) + '">'
        : '';
      const hasGame = (f.id === mainId() ? owned(appid) : Boolean(libraries.get(f.id)?.owned?.has(appid)));
      return '<span class="gifting-friend-chip ' + (can ? 'can' : 'cannot') + (hasGame ? ' owned' : '') + '">' +
        av + esc(f.name || f.code) + '(' + esc(regionName(f.region)) + ')' +
        (note ? ' ' + esc(note) : '') + (hasGame ? ' · 已有' : '') + '</span>';
    };

    let friendSection = '<div class="gifting-popup-section"><div class="gifting-popup-subtitle">👥 好友赠礼联动</div>';
    if (!friends.length) {
      friendSection += '<div class="gifting-empty-hint">在右下角「Steam 数据绑定」添加好友/家庭组成员并设置地区后，此处将联动显示哪些好友可送、哪些不可送。</div>';
    } else {
      const fromSelectedCan = [];
      const fromSelectedCannot = [];
      for (const f of friends) {
        const fPrice = getPriceCell(g, f.region)?.[0];
        if (!fPrice) {
          fromSelectedCannot.push(friendChip(f, false, '无价/锁区'));
        } else if (onSenderTrack(sender.cny, fPrice)) {
          fromSelectedCan.push(friendChip(f, true, '实付 ' + fmtYuan(sender.cny)));
        } else {
          fromSelectedCannot.push(friendChip(f, false, '需付 ' + fmtYuan(fPrice)));
        }
      }
      friendSection +=
        '<div class="gifting-row"><span class="gifting-row-label">从 ' + esc(regionName(senderCode)) + ' 可低价送给 ➔</span>' +
        (fromSelectedCan.length ? fromSelectedCan.join('') : '<span class="gifting-empty-hint">无</span>') + '</div>' +
        '<div class="gifting-row"><span class="gifting-row-label">超出 ×1.15 / 不可低价直赠 ✕</span>' +
        (fromSelectedCannot.length ? fromSelectedCannot.join('') : '<span class="gifting-empty-hint">无</span>') + '</div>';

      if (friends.length > 1) {
        const mainAcc = friends[0];
        const base = getPriceCell(g, mainRegion())?.[0];
        const canGive = [];
        const cannotGive = [];
        const canRecv = [];
        const cannotRecv = [];
        for (const f of friends.slice(1)) {
          const fp = getPriceCell(g, f.region)?.[0];
          if (!base || !fp) {
            cannotGive.push(friendChip(f, false, '无价'));
            cannotRecv.push(friendChip(f, false, '无价'));
            continue;
          }
          if (onSenderTrack(base, fp)) canGive.push(friendChip(f, true, fmtYuan(base)));
          else cannotGive.push(friendChip(f, false, '需付 ' + fmtYuan(fp)));
          if (onSenderTrack(fp, base)) canRecv.push(friendChip(f, true, fmtYuan(fp)));
          else cannotRecv.push(friendChip(f, false, '需付 ' + fmtYuan(base)));
        }
        friendSection +=
          '<div class="gifting-popup-subtitle" style="margin-top:8px;">主账号 · ' + esc(mainAcc.name || mainAcc.code) +
          '（' + esc(regionName(mainRegion())) + (base ? ' ' + fmtYuan(base) : '') + '）双向互赠</div>' +
          '<div class="gifting-row"><span class="gifting-row-label">可低价送给 ➔</span>' +
          (canGive.length ? canGive.join('') : '<span class="gifting-empty-hint">无</span>') +
          (cannotGive.length ? ' ' + cannotGive.join('') : '') + '</div>' +
          '<div class="gifting-row"><span class="gifting-row-label">可低价收自 ⬅</span>' +
          (canRecv.length ? canRecv.join('') : '<span class="gifting-empty-hint">无</span>') +
          (cannotRecv.length ? ' ' + cannotRecv.join('') : '') + '</div>';
      }
    }
    friendSection += '</div>';

    const gp = $('giftingPopup');
    gp.innerHTML =
      '<div class="popover-header">' +
      '<span class="popover-title">🎁 从 ' +
      esc(regionName(senderCode)) +
      '（' +
      fmtYuan(sender.cny) +
      '）跨区赠礼</span>' +
      '<button class="popover-close" onclick="document.getElementById(\'giftingPopup\').classList.remove(\'show\');document.getElementById(\'giftingPopup\').style.display=\'none\'">✕</button></div>' +
      '<div class="popover-body">' +
      friendSection +
      '<div style="font-size:11px;color:var(--text-dim);margin-bottom:8px;">规则：收礼区价 ≤ 送礼区价 × 1.15（' +
      fmtYuan(Math.floor(sender.cny * GIFT_THRESHOLD)) +
      '）按送礼区低价付款；超出按收礼区价付款。</div>' +
      '<div style="font-size:12px;color:var(--success);font-weight:700;margin:6px 0;">✅ 可按送礼区低价直赠（' +
      senderTrack.length +
      ' 区）</div>' +
      '<div class="popover-grid">' +
      (renderRows(senderTrack, true) || '<div style="color:var(--text-dim);font-size:11px;">无</div>') +
      '</div>' +
      '<div style="font-size:12px;color:#d97706;font-weight:700;margin:10px 0 6px;">↗ 超出 ×1.15 按收礼区实付（' +
      receiverTrack.length +
      ' 区）</div>' +
      '<div class="popover-grid">' +
      (renderRows(receiverTrack, false) || '<div style="color:var(--text-dim);font-size:11px;">无</div>') +
      '</div></div>';

    gp.classList.add('show');
    gp.style.display = 'flex';
    gp.querySelector('.popover-body').scrollTop = 0;
    computeGiftPopupPos();
  }

  window.closePopover = function () {
    const pop = $('popover');
    if (pop) {
      pop.classList.remove('show');
      pop.style.display = 'none';
    }
    const gp = $('giftingPopup');
    if (gp) {
      gp.classList.remove('show');
      gp.style.display = 'none';
    }
    state.activePopoverId = null;
    state.activePopoverCard = null;
    state.activePopoverBtn = null;
    state.activeGiftAnchor = null;
  };

  // ==================== 捆绑包视图 ====================
  let activeBundle = null;
  let calculator = null;

  function memberGame(id) {
    return gameById.get(id) || bundleGameById.get(id);
  }

  function bundleStatus(b) {
    if (b.sub && packages.has(b.bid)) return '已拥有此包';
    if (!b.aids?.length) return '';
    const count = b.aids.filter(owned).length;
    if (count === b.aids.length) return '已全部拥有';
    if (b.aids.every((id) => owned(id) || (state.familySet.has(id) && memberGame(id)?.fs))) return '家庭库已集齐';
    return count ? '已拥有 ' + count + ' / ' + b.aids.length : '';
  }

  function bundlePrices(bundle) {
    return Object.entries(bundle.p).map(([code, price]) => ({ code, native: price.n || '', cny: price.f }))
      .sort((a, b) => a.cny - b.cny);
  }

  function renderBundles(list) {
    const grid = $('bundleGrid');
    grid.innerHTML = list
      .map((b) => {
        const cover = b.img || '';
        const status = bundleStatus(b);
        const lowest = bundlePrices(b)[0];
        return (
          '<article class="bundle-card" data-bundle-id="' +
          b.bid +
          '">' +
          '<div class="cover-wrapper">' +
          (cover
            ? '<img class="cover" src="' + esc(cover) + '" alt="' + esc(b.n) + '" loading="lazy" decoding="async">'
            : '') +
          (status ? '<div class="status-badge owned">' + status + '</div>' : '') +
          (b.d > 0 ? '<div class="discount-badges-container"><span class="discount-badge">-' + b.d + '%</span></div>' : '') +
          '</div>' +
          '<div style="padding:12px;display:flex;flex-direction:column;gap:8px;">' +
          '<div style="font-size:14px;font-weight:700;color:#fff;">' +
          esc(b.n) +
          '</div>' +
          '<div class="price-section">' +
          '<div class="price-row"><span class="price-label">国区</span><span class="price-value cn">' +
          fmtYuan(b.cp) +
          '</span></div>' +
          '<div class="price-row"><span class="price-label">最低区 (' +
           esc(regionName(lowest.code)) +
          ')</span><span class="price-value lowest">' +
           fmtYuan(lowest.cny) +
          '</span></div></div>' +
          '<button type="button" class="details-btn" data-action="bundle-popover" data-bundle-id="' +
          b.bid +
          '">查看捆绑包详情 ▼</button></div></article>'
        );
      })
      .join('');
  }

  function regionButtonText(code) {
    return '<img class="flag" alt="" src="' + flagUrl(code) + '"><span>' +
      esc(regionName(code) || '未收录') + '</span><span aria-hidden="true">⌄</span>';
  }

  function openRegionMenu(trigger, selected, codes, choose) {
    const menu = document.createElement('div');
    menu.className = 'region-dropdown-menu report-region-menu';
    menu.popover = 'auto';
    menu.setAttribute('role', 'menu');
    menu.setAttribute('aria-label', '选择地区');
    menu.innerHTML = codes.map(code => '<button type="button" role="menuitemradio" aria-checked="' +
      (selected === code) + '" class="region-option' + (selected === code ? ' active' : '') +
      '" value="' + esc(code) + '"><img alt="" class="flag" src="' + flagUrl(code) +
      '"><span class="name">' + esc(regionName(code)) + '</span>' + (selected === code ? '✓' : '') + '</button>').join('');
    (trigger.closest('dialog') || document.body).append(menu);
    menu.ontoggle = () => {
      if (!menu.matches(':popover-open')) {
        trigger.setAttribute('aria-expanded', 'false');
        menu.remove();
      }
    };
    menu.onclick = event => {
      const item = event.target.closest('button');
      if (!item) return;
      menu.hidePopover();
      trigger.focus({ preventScroll: true });
      choose(item.value);
    };
    menu.onkeydown = event => {
      const buttons = [...menu.children];
      const index = buttons.indexOf(document.activeElement);
      const next = { ArrowDown: index + 1, ArrowUp: index - 1, Home: 0, End: buttons.length - 1 }[event.key];
      if (next !== undefined) {
        event.preventDefault();
        buttons[(next + buttons.length) % buttons.length].focus();
      } else if (event.key === 'Escape') {
        event.preventDefault();
        menu.hidePopover();
        trigger.focus();
      }
    };
    trigger.setAttribute('aria-expanded', 'true');
    menu.showPopover();
    const rect = trigger.getBoundingClientRect();
    menu.style.left = Math.max(8, Math.min(innerWidth - menu.offsetWidth - 8, rect.right - menu.offsetWidth)) + 'px';
    menu.style.top = (rect.bottom + menu.offsetHeight + 8 <= innerHeight ? rect.bottom + 4 : Math.max(8, rect.top - menu.offsetHeight - 4)) + 'px';
    const current = menu.querySelector('.active') || menu.firstElementChild;
    current?.focus({ preventScroll: true });
    if (current) menu.scrollTop = current.offsetTop - menu.clientHeight / 2;
  }

  function bundleMemberCard(id, row) {
    const game = memberGame(id);
    const name = game?.n || 'AppID ' + id;
    const [status, text] = statusFor(id);
    const favorite = state.favSet.has(id);
    const classes = 'bundle-game-card' + (status ? ' bgc-' + status : '') + (favorite ? ' bgc-favorite' : '');
    const body = (status ? '<span class="bgc-badge ' + status + '">' + esc(text) + '</span>' : '') +
      '<img loading="lazy" alt="" data-appid="' + id + '" src="' + esc(game?.img || COVER_CDNS[2](id)) +
      '" onerror="onCoverError(this)"><span class="bgc-name">' + (favorite ? '★ ' : '') + esc(name) + '</span>';
    if (!row) return '<div class="' + classes + '" title="' + esc(name) + '">' + body + '</div>';
    return '<label class="' + classes + '" title="' + esc(name) + '"><input type="checkbox" value="' + id +
      '" aria-label="排除 ' + esc(name) + '"' + (calculator.excluded.has(id) ? ' checked' : '') + '>' + body +
      '<small>' + esc(row.cell?.[1] || '暂无单品价') + '</small><span class="exclusion-mask exclude" aria-hidden="true"><span>✕</span></span></label>';
  }

  function renderBundleMembers(apps) {
    $('bundleGameList').innerHTML = apps.map(id => bundleMemberCard(id)).join('') || '暂无包内游戏明细';
    $('bundleMemberCount').textContent = apps.length;
  }

  function openBundlePopover(bid, anchorEl, gameId = null) {
    const b = bundleById.get(bid);
    if (!b) return;
    window.closePopover();
    activeBundle = { data: b, anchorEl, gameId, scrollY };
    const pop = $('bundlePopover');
    $('bundlePopoverCover').src = b.img || '';
    $('bundlePopoverCover').hidden = !b.img;
    $('bundlePopoverTitle').textContent = b.n;
    $('bundleBackBtn').hidden = !gameId;
    $('bundleCalcEntry').hidden = b.sub || b.mps > 0;
    const apps = Array.isArray(b.aids) ? b.aids : [];
    const status = bundleStatus(b);
    $('bundleStatusValue').textContent = (b.sub || b.mps > 0 ? '整包购买' : '支持补齐') +
      (status ? ' · ' + status : '');

    const prices = bundlePrices(b);

    $('bundlePriceGrid').innerHTML = prices
      .map(
        (p) =>
          '<div class="popover-item' +
          (p.code === 'cn' ? ' cn-region' : '') +
          '"><img class="flag" src="' +
          flagUrl(p.code) +
          '"><span class="name">' +
          esc(regionName(p.code)) +
          '</span><span class="prices"><span class="orig">' +
          esc(p.native) +
          '</span><span class="cny">' +
          fmtYuan(p.cny) +
          '</span></span></div>',
      )
      .join('');

    renderBundleMembers(apps);

    renderPriceChart(pop, prices);
    setPriceView(pop, 'list');
    pop.classList.add('show');
    pop.style.display = 'flex';
    pop.querySelector('.popover-body').scrollTop = 0;
    positionPopover(pop, anchorEl);
    if (gameId) $('bundleBackBtn').focus({ preventScroll: true });
  }

  window.closeBundlePopover = function () {
    const pop = $('bundlePopover');
    if (pop) {
      pop.classList.remove('show');
      pop.style.display = 'none';
    }
    activeBundle = null;
  };

  function openBundleCalculator() {
    const b = activeBundle?.data;
    if (!b || b.sub || b.mps > 0) return;
    const codes = REGIONS.map(r => r.c).filter(code => b.p[code]);
    const code = [state.region, mainRegion(), ...codes].find(c => codes.includes(c)) || '';
    calculator = { data: b, codes, code, excluded: new Set(), edited: new Set(), rows: [] };
    $('bundleCalcName').textContent = b.n;
    renderCalculator();
    $('bundleCalculator').showModal();
  }

  function renderCalculator() {
    const code = calculator.code;
    $('bundleCalcRegion').disabled = !code;
    $('bundleCalcRegion').innerHTML = code ? regionButtonText(code) : '暂无地区';
    const price = calculator.data.p[code];
    const ids = [...new Set((price?.a || []).filter((id) => id > 0))];
    calculator.rows = ids.map((id) => {
      const game = memberGame(id);
      const cell = game?.p?.[code];
      const known = Number.isFinite(cell?.[0]) && Number.isFinite(cell?.[4]);
      if (!calculator.edited.has(id)) {
        if (owned(id) || !game?.n) calculator.excluded.add(id);
        else calculator.excluded.delete(id);
      }
      return { id, cell: known ? cell : null };
    });
    $('bundleCalcGames').innerHTML = calculator.rows.map(row => bundleMemberCard(row.id, row)).join('') ||
      '<p>该地区暂无包内游戏明细。</p>';
    updateCalculatorTotal();
  }

  function updateCalculatorTotal() {
    const { data, rows, excluded } = calculator;
    const price = data.p[calculator.code];
    const picked = rows.filter((row) => !excluded.has(row.id));
    const missing = picked.filter((row) => !row.cell).length;
    let total, note, foreign = '—';
    if (!price) {
      total = '该地区暂无捆绑包价格';
      note = '请选择其他地区。';
    } else if (picked.length === rows.length) {
      foreign = price.n || fmtYuan(price.f);
      total = fmtYuan(price.f);
      note = rows.length ? '当前为报告整包价。' : '缺少该地区的包内明细，无法估算补齐。';
    } else if (!picked.length) {
      foreign = '0.00';
      total = '¥0.00';
      note = rows.every(row => owned(row.id)) ? '你已拥有该地区的全部游戏。' : '已排除全部游戏。';
    } else if (missing) {
      total = '有 ' + missing + ' 项暂无单品价';
      note = '可点击排除缺价项，估算其它游戏的补齐金额。';
    } else {
      const { cnyFen, foreignMinor } = estimateBundleCompletion(picked.map(({ cell }) => [cell[0], cell[4]]), price.d);
      foreign = formatForeignMinor(foreignMinor, price.u) || '—';
      total = cnyFen === 0 ? '¥0.00' : fmtYuan(cnyFen);
      note = picked.length + ' 项 · 基础折扣 ' + (price.d || 0) + '%，实际金额以 Steam 结算为准。';
    }
    $('bundleCalcForeign').textContent = foreign;
    $('bundleCalcTotal').textContent = total;
    $('bundleCalcNote').textContent = note;
  }

  // ==================== 导航与下拉控制 ====================
  function populateMenus() {
    const nonCn = REGIONS.filter((r) => String(r.c || '').toLowerCase() !== 'cn');
    const rm = $('regionMenu');
    if (rm) {
      rm.innerHTML =
        '<div class="region-option active" data-region="" onclick="selectRegion(\'\', \'📉 地区低价\')"><span class="name">🌐 全区最低</span></div>' +
        nonCn
          .map(
            (r) =>
              '<div class="region-option" data-region="' +
              String(r.c).toLowerCase() +
              '" onclick="selectRegion(\'' +
              String(r.c).toLowerCase() +
              '\', \'' +
              esc(r.n) +
              '\')"><img class="flag-icon" src="' +
              flagUrl(r.c) +
              '" alt=""> <span class="name">' +
              esc(r.n) +
              '</span></div>',
          )
          .join('');
    }

    const fp = $('filterRegionPopup');
    if (fp) {
      fp.innerHTML = REGIONS.map(
        (r) =>
          '<div class="filter-region-popup-item' +
          (String(r.c).toLowerCase() === 'cn' ? ' active' : '') +
          '" onclick="selectFilterPriceRegion(\'' +
          String(r.c).toLowerCase() +
          '\', \'' +
          esc(r.n) +
          '\', \'' +
          esc(r.u || 'CNY') +
          '\')"><img src="' +
          flagUrl(r.c) +
          '" style="width:16px;height:12px;border-radius:2px;margin-right:4px;">' +
          esc(r.n) +
          '</div>',
      ).join('');
    }

    const tagSel = $('filterTagSelect');
    const tagSec = $('filterTagSection');
    if (tagSel && TAGS.length > 0) {
      tagSel.innerHTML =
        '<option value="0">全部分类</option>' +
        TAGS.map(
          (tg) =>
            '<option value="' +
            tg.id +
            '">' +
            esc(tg.zh || tg.en) +
            ' (' +
            tg.c +
            ')</option>',
        ).join('');
    } else if (tagSec) {
      tagSec.style.display = 'none';
    }

    if (BUNDLES.length === 0) {
      const btn = $('bundleToggleBtn');
      if (btn) btn.style.display = 'none';
      $('searchInput').placeholder = '搜索游戏、英文名或 AppID';
    }
  }

  window.toggleMenu = function () {
    const el = $('navControls');
    if (el) el.classList.toggle('show');
  };

  window.toggleSortDropdown = function (e) {
    if (e) e.stopPropagation();
    $('regionMenu')?.classList.remove('show');
    $('sortMenu')?.classList.toggle('show');
  };

  window.selectSort = function (key, label) {
    state.sort = key;
    const btn = $('sortDropdownBtn');
    if (btn) btn.textContent = label + ' ▼';
    document.querySelectorAll('#sortMenu .region-option').forEach((el) => {
      el.classList.toggle('active', el.dataset.sort === key);
    });
    $('sortMenu')?.classList.remove('show');
    if (key === 'top100' && state.top100Order.size === 0) {
      requestRanking();
    }
    filterAndSortGames();
  };

  window.toggleRegionDropdown = function (e) {
    if (e) e.stopPropagation();
    $('sortMenu')?.classList.remove('show');
    $('regionMenu')?.classList.toggle('show');
  };

  window.selectRegion = function (code, label) {
    state.region = code;
    const btn = $('regionDropdownBtn');
    if (btn) btn.textContent = (code ? label : '📉 地区低价') + ' ▼';
    $('regionMenu')?.classList.remove('show');
    const tb = $('filterToolbar');
    if (tb) {
      if (code) {
        const navH = $('navbar')?.offsetHeight || 68;
        document.documentElement.style.setProperty('--navbar-h', navH + 'px');
        tb.hidden = false;
        $('filterRegionFlag').src = flagUrl(code);
        $('filterRegionFlag').style.display = '';
        $('filterRegionName').textContent = label;
      } else {
        tb.hidden = true;
      }
    }
    filterAndSortGames();
  };

  window.setFilterMode = function (mode) {
    state.filterMode = mode;
    $('filterModeGlobal')?.classList.toggle('active', mode === 'global');
    $('filterModeCheaper')?.classList.toggle('active', mode === 'cheaper');
    $('filterModeHighDiff')?.classList.toggle('active', mode === 'highdiff');
    filterAndSortGames();
  };

  window.clearAllFilters = function () {
    window.selectRegion('', '📉 地区低价');
  };

  window.toggleBundleMode = function () {
    window.closePopover();
    window.closeBundlePopover();
    state.view = state.view === 'bundles' ? 'games' : 'bundles';
    $('bundleToggleBtn')?.classList.toggle('active', state.view === 'bundles');
    refreshResults();
  };

  window.toggleLayoutMode = function () {
    state.layout = state.layout === 'grid' ? 'list' : 'grid';
    $('cardGrid')?.classList.toggle('list-grid', state.layout === 'list');
    const btn = $('layoutToggleBtn');
    if (btn) btn.textContent = state.layout === 'list' ? '⊞ 网格' : '☰ 列表';
    filterAndSortGames();
  };

  function applyTheme(mode) {
    const isDark = mode !== 'light';
    document.documentElement.classList.toggle('dark', isDark);
    const logo = $('brandLogoImg');
    if (logo) {
      logo.src = isDark ? logo.dataset.dark : logo.dataset.light;
    }
    const btn = $('themeToggleBtn');
    if (btn) btn.textContent = isDark ? '☀' : '🌙';
    try {
      localStorage.setItem(LS.theme, isDark ? 'dark' : 'light');
    } catch (_) {}
  }

  window.toggleTheme = function () {
    applyTheme(document.documentElement.classList.contains('dark') ? 'light' : 'dark');
  };

  window.toggleFilterPanel = function () {
    $('filterPanelOverlay')?.classList.toggle('show');
  };

  window.toggleFilterRegionSelector = function (e) {
    if (e) e.stopPropagation();
    const p = $('filterRegionPopup');
    if (p) p.style.display = p.style.display === 'grid' ? 'none' : 'grid';
  };

  window.selectFilterPriceRegion = function (code, name, currency) {
    state.filterPriceRegion = code;
    $('filterPanelRegionFlag').src = flagUrl(code);
    $('filterPanelRegionName').textContent = name;
    $('filterCurrencyLabel').textContent = currency || 'CNY';
    $('filterRegionPopup').style.display = 'none';
  };

  window.toggleDiffTypeDropdown = function (e) {
    if (e) e.stopPropagation();
    const m = $('diffTypeMenu');
    if (m) m.style.display = m.style.display === 'grid' ? 'none' : 'grid';
  };

  window.selectDiffType = function (val, label, e) {
    if (e) e.stopPropagation();
    state.diffType = val;
    $('diffTypeSelect').value = val;
    $('diffTypeSelectedName').textContent = label;
    $('diffCurrencyLabel').textContent = val === 'percent' ? '%' : 'CNY';
    $('diffTypeMenu').style.display = 'none';
  };

  function numOrNull(id) {
    const v = $(id)?.value;
    if (v == null || String(v).trim() === '') return null;
    const n = Number(v);
    return Number.isFinite(n) ? n : null;
  }

  window.applyAdvancedFilters = function () {
    state.top3 = Boolean($('top3CheckPanel')?.checked);
    state.onlyDiscounted = Boolean($('onlyDiscountCheckPanel')?.checked);
    state.hideOwned = Boolean($('hideOwnedCheckPanel')?.checked);
    state.wishlistPriority = Boolean($('wishlistPriorityCheckPanel')?.checked);
    state.strictRegion = Boolean($('strictRegionCheck')?.checked);
    state.toleranceYuan = numOrNull('toleranceInput') ?? 5;
    state.tagId = Number($('filterTagSelect')?.value || 0);
    state.hlNew = Boolean($('hlNewCheck')?.checked);
    state.hlEqual = Boolean($('hlEqualCheck')?.checked);
    state.hlNon = Boolean($('hlNonCheck')?.checked);
    state.onlyEpic = Boolean($('onlyEpicCheck')?.checked);
    state.onlyHb = Boolean($('onlyHbCheck')?.checked);
    state.onlyXgp = Boolean($('onlyXgpCheck')?.checked);
    state.onlyFamily = Boolean($('onlyFamilyCheck')?.checked);
    state.onlyGiftable = Boolean($('giftFilterCheckbox')?.checked);
    state.priceMin = numOrNull('filterPriceMin');
    state.priceMax = numOrNull('filterPriceMax');
    state.diffMin = numOrNull('diffMin');
    state.diffMax = numOrNull('diffMax');
    state.rcMin = numOrNull('filterRcMin');
    state.rcMax = numOrNull('filterRcMax');
    state.rateMin = numOrNull('filterRateMin');
    state.rateMax = numOrNull('filterRateMax');
    updateFilterBadges();
    $('filterPanelOverlay')?.classList.remove('show');
    filterAndSortGames();
  };

  window.resetAdvancedFilters = function () {
    const checks = [
      'onlyDiscountCheckPanel',
      'hideOwnedCheckPanel',
      'wishlistPriorityCheckPanel',
      'strictRegionCheck',
      'hlNewCheck',
      'hlEqualCheck',
      'hlNonCheck',
      'onlyEpicCheck',
      'onlyHbCheck',
      'onlyXgpCheck',
      'onlyFamilyCheck',
      'giftFilterCheckbox',
    ];
    checks.forEach((id) => {
      if ($(id)) $(id).checked = false;
    });
    if ($('top3CheckPanel')) $('top3CheckPanel').checked = true;
    if ($('toleranceInput')) $('toleranceInput').value = '5';
    if ($('filterTagSelect')) $('filterTagSelect').value = '0';
    ['filterPriceMin', 'filterPriceMax', 'diffMin', 'diffMax', 'filterRcMin', 'filterRcMax', 'filterRateMin', 'filterRateMax'].forEach(
      (id) => {
        if ($(id)) $(id).value = '';
      },
    );
    window.applyAdvancedFilters();
  };

  const COVER_CDNS = [
    (id) => 'https://cdn.akamai.steamstatic.com/steam/apps/' + id + '/header.jpg',
    (id) => 'https://shared.fastly.steamstatic.com/store_item_assets/steam/apps/' + id + '/header.jpg',
    (id) => 'https://shared.akamai.steamstatic.com/store_item_assets/steam/apps/' + id + '/header.jpg',
  ];
  const failedCoverImgs = new Set();

  window.onCoverError = function (img) {
    if (!img) return;
    const appid = img.dataset.appid;
    const step = Number(img.dataset.retry || 0);
    if (!appid) {
      img.style.opacity = '0.2';
      return;
    }
    if (step < COVER_CDNS.length) {
      img.dataset.retry = String(step + 1);
      img.src = COVER_CDNS[step](appid);
      return;
    }
    if (step < COVER_CDNS.length + 2) {
      const delay = step === COVER_CDNS.length ? 1500 : 4000;
      img.dataset.retry = String(step + 1);
      setTimeout(() => {
        if (!img.isConnected) return;
        img.src = COVER_CDNS[0](appid) + '?t=' + Date.now();
      }, delay);
      return;
    }
    img.style.opacity = '0.2';
    failedCoverImgs.add(img);
  };

  window.addEventListener('online', () => {
    for (const img of Array.from(failedCoverImgs)) {
      if (!img.isConnected) {
        failedCoverImgs.delete(img);
        continue;
      }
      img.dataset.retry = '0';
      img.style.opacity = '1';
      img.src = COVER_CDNS[2](img.dataset.appid) + '?t=' + Date.now();
      failedCoverImgs.delete(img);
    }
  });

  window.openAuthorPage = function () {
    if (AUTHOR_URL && /^https?:\/\//i.test(AUTHOR_URL)) {
      window.open(AUTHOR_URL, '_blank', 'noopener,noreferrer');
    }
  };

  window.openGuideModal = function () {
    $('guideModal')?.classList.add('show');
  };
  window.closeGuideModal = function () {
    $('guideModal')?.classList.remove('show');
  };

  // ==================== Steam 绑定 & 油猴脚本事件桥接 ====================
  function send(name, detail) {
    window.dispatchEvent(new CustomEvent(name, { detail }));
  }

  function ids(values) {
    return new Set((Array.isArray(values) ? values : [])
      .map((v) => Number(v?.appid ?? v)).filter((n) => Number.isSafeInteger(n) && n > 0));
  }

  function account(value) {
    const raw = String(value?.id ?? value ?? '').trim();
    if (!/^\d{1,17}$/.test(raw)) return null;
    const base = 76561197960265728n;
    const n = BigInt(raw);
    const code = n >= base ? n - base : n;
    if (code < 1n || code > 4294967295n) return null;
    const region = String(value.region || 'cn').toLowerCase();
    return { id: String(base + code), code: String(code), name: String(value.name || ''),
      avatar: String(value.avatar || ''), region: /^[a-z]{2}$/.test(region) ? region : 'cn' };
  }

  function accounts(values) {
    const result = [];
    for (const value of Array.isArray(values) ? values : []) {
      const item = account(value);
      if (item && !result.some((x) => x.id === item.id)) result.push(item);
      if (result.length === 6) break;
    }
    return result;
  }

  const MIN_HELPER_VERSION = '1.4.21';
  function versionLt(a, b) {
    const pa = String(a || '').split('.').map((n) => parseInt(n, 10) || 0);
    const pb = String(b || '').split('.').map((n) => parseInt(n, 10) || 0);
    for (let i = 0; i < 3; i++) {
      if ((pa[i] || 0) !== (pb[i] || 0)) return (pa[i] || 0) < (pb[i] || 0);
    }
    return false;
  }

  let friends = [];
  try { friends = accounts(JSON.parse(localStorage.getItem(LS.friends))); } catch {}
  let connected = false;
  let helperVersion = '';
  let awaitingFamily = false;
  let helperOutdated = false;
  let hasKey = false;
  let loggedId = '';
  let packages = new Set();
  const libraries = new Map();
  const manualFamily = readSet(LS.family);
  const manualFamilyWish = readSet(LS.familyWish);
  const pending = new Map();
  let sequence = 0;
  let syncTimer, autoTimer, autoOwner, autoReq;
  let failures = 0;
  const mainId = () => friends[0]?.id || '';
  const mainRegion = () => friends[0]?.region || 'cn';
  function manualOwned() {
    return (localStorage.getItem(LS.owner) || '') === mainId() ? readSet(LS.owned) : new Set();
  }
  state.ownedSet = manualOwned();
  function setBanner(el, message, tone) {
    if (!el) return;
    el.textContent = message || '';
    el.classList.remove('is-ok', 'is-warn', 'is-err');
    if (message && tone) el.classList.add('is-' + tone);
  }
  let toastTimer;
  function say(message, tone = '') {
    setBanner($('syncStatus'), message, tone);
    showSyncToast(message, tone);
  }
  function showSyncToast(message, tone) {
    const toast = $('syncToast');
    toast.textContent = message;
    toast.classList.add('show');
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => toast.classList.remove('show'), tone === 'err' ? 5000 : 3000);
  }
  function sayFamily(message, tone = '') {
    setBanner($('familyStatus'), message, tone);
    showSyncToast(message, tone);
  }
  const save = (type, data) => send('STEAM_DATA_UPDATE', { type, data, steamId: mainId() });
  const offline = '助手未连接，尚未请求 Steam。请安装并启用脚本，允许油猴访问文件网址，然后刷新报告。';

  function getEmbeddedUserscript() {
    const raw = $('holdexar-helper-userscript')?.textContent || '';
    return raw.replace(/<\\\/script/gi, '</script');
  }

  function pulseInstallHelper() {
    const btn = $('installHelperBtn');
    if (!btn) return;
    try { btn.scrollIntoView({ behavior: 'smooth', block: 'nearest' }); } catch {}
    btn.classList.remove('pulse');
    void btn.offsetWidth;
    btn.classList.add('pulse');
    setTimeout(() => btn.classList.remove('pulse'), 2200);
  }

  function updateHelperBar() {
    const bar = $('assistantBar');
    const status = $('helperStatus');
    const installBtn = $('installHelperBtn');
    const copyBtn = $('copyHelperBtn');
    const embedded = getEmbeddedUserscript();
    if (copyBtn) copyBtn.disabled = !embedded;
    if (bar) bar.classList.toggle('is-outdated', Boolean(connected && helperOutdated));
    if (status) {
      status.classList.remove('is-ok', 'is-warn');
      if (connected && helperOutdated) {
        status.classList.add('is-warn');
        status.textContent = '油猴助手版本过旧（' + (helperVersion ? 'v' + helperVersion : '旧版') + '），建议更新';
      } else if (connected) {
        status.classList.add('is-ok');
        status.textContent = '油猴助手已连接' + (helperVersion ? '（v' + helperVersion + '）' : '');
      } else {
        status.textContent = embedded
          ? '未连接油猴助手，点击右侧一键安装或下载'
          : '未连接油猴助手，可手动导入';
      }
    }
    if (installBtn) {
      installBtn.classList.remove('is-primary', 'is-warn');
      if (connected && helperOutdated) {
        installBtn.classList.add('is-warn');
        installBtn.textContent = '更新油猴助手';
      } else if (connected) {
        installBtn.textContent = '重装 / 下载';
      } else {
        installBtn.classList.add('is-primary');
        installBtn.textContent = '安装 / 下载油猴助手';
      }
    }
  }

  function downloadEmbeddedHelper() {
    const code = getEmbeddedUserscript();
    if (!code) return false;
    const blob = new Blob([code], { type: 'text/javascript;charset=utf-8' });
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = 'Steam-Helper.user.js';
    document.body.appendChild(a);
    a.click();
    a.remove();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
    return true;
  }

  async function copyTextSafe(text) {
    if (navigator.clipboard && typeof navigator.clipboard.writeText === 'function') {
      try {
        await navigator.clipboard.writeText(text);
        return true;
      } catch {}
    }
    const ta = document.createElement('textarea');
    ta.value = text;
    ta.setAttribute('readonly', '');
    ta.style.cssText = 'position:fixed;left:-9999px;top:0;opacity:0;';
    document.body.appendChild(ta);
    ta.select();
    let ok = false;
    try { ok = document.execCommand('copy'); } catch {}
    ta.remove();
    return ok;
  }

  window.copyEmbeddedHelper = async function () {
    const code = getEmbeddedUserscript();
    if (!code) return say('当前报告未内嵌油猴助手，请使用新版 Holdexar 重新导出报告。', 'warn');
    const ok = await copyTextSafe(code);
    if (ok) {
      say('已复制内嵌油猴脚本代码：打开油猴管理面板 →「添加新脚本」→ 粘贴覆盖并保存，然后刷新本报告。', 'ok');
    } else {
      say('复制失败，请点击「安装 / 下载油猴助手」下载文件后拖入油猴管理面板安装。', 'warn');
    }
  };

  window.downloadHelper = function () {
    if (!downloadEmbeddedHelper()) return say('当前报告缺少助手，请使用新版 Holdexar 重新导出报告。', 'warn');
    say('已下载 Steam-Helper.user.js。请拖入油猴管理面板安装，允许扩展访问文件网址，然后刷新本报告。', 'ok');
  };

  window.installEmbeddedHelper = async function () {
    if (!/^https?:$/.test(location.protocol) || !location.pathname.startsWith('/api/v1/export/html/')) {
      return window.downloadHelper();
    }
    const tab = window.open('about:blank', '_blank');
    if (!tab) return window.downloadHelper();
    const url = location.origin + '/userscript/steamhl-helper.user.js';
    try {
      tab.opener = null;
      const res = await fetch(url, { cache: 'no-store', signal: AbortSignal.timeout(3000) });
      const script = res.ok ? await res.text() : '';
      if (!script.startsWith('// ==UserScript==') || script.replace(/\r\n/g, '\n') !== getEmbeddedUserscript()) {
        tab.close();
        return window.downloadHelper();
      }
      tab.location.replace(url);
    } catch {
      tab.close();
      return window.downloadHelper();
    }
    say('正在打开油猴安装页。安装后请刷新报告。若没有出现安装页，可点「直接下载」。');
    setTimeout(() => {
      try {
        if (tab.closed || tab.location.href === 'about:blank') return;
        if (tab.location.origin === location.origin && tab.location.pathname === new URL(url).pathname) {
          tab.close();
          window.downloadHelper();
        }
      } catch {
        // 扩展接管后的页面不可跨域读取。
      }
    }, 2000);
  };

  function refreshLibrary() {
    state.familySet = new Set(manualFamily);
    state.familyWish = new Set(manualFamilyWish);
    for (const f of friends.slice(1)) {
      const lib = libraries.get(f.id);
      lib?.owned?.forEach((id) => state.familySet.add(id));
      lib?.wishlist?.forEach((id) => state.familyWish.add(id));
    }
    $('syncBtnText').textContent = connected ? 'Steam 已连接' : 'Steam 数据绑定';
    refreshResults();
    if (activeBundle) renderBundleMembers(activeBundle.data.aids || []);
    if (calculator) renderCalculator();
    if ($('cartModalOverlay').classList.contains('active')) renderCart();
  }

  function owned(id) {
    const g = memberGame(id);
    return state.ownedSet.has(id) || (g?.sid > 0 && packages.has(g.sid)) ||
      (g?.p?.[mainRegion()]?.[3] > 0 && packages.has(g.p[mainRegion()][3]));
  }

  function statusFor(id) {
    if (owned(id)) return ['owned', '已拥有'];
    if (state.familySet.has(id)) return ['family', '家庭共享'];
    if (state.wishlistSet.has(id) || state.familyWish.has(id)) {
      const count = ownersFor(id, 'wishlist').length;
      return ['wishlist', count > 1 ? '愿望单 +' + (count - 1) : '愿望单'];
    }
    return ['', ''];
  }

  function accountAvatar(f) {
    return /^https:\/\/[a-z0-9.-]+\.steamstatic\.com\//i.test(f.avatar)
      ? '<img class="friend-avatar" alt="" width="24" height="24" src="' + esc(f.avatar) + '">'
      : '<span class="friend-avatar">' + esc(Array.from(f.name || '?')[0]) + '</span>';
  }

  function ownersFor(id, type) {
    if (type === 'owned') return friends.slice(0, 1);
    const wish = type === 'wishlist';
    return friends.filter((f, i) => i === 0 ? wish && state.wishlistSet.has(id)
      : libraries.get(f.id)?.[wish ? 'wishlist' : 'owned']?.has(id));
  }

  const tip = document.createElement('div');
  tip.className = 'cf-status-tip';
  tip.id = 'ownershipTip';
  tip.setAttribute('role', 'tooltip');
  tip.hidden = true;
  document.body.append(tip);
  function showOwners(event) {
    const badge = event.target.closest('[data-owner-id]');
    if (!badge) return;
    const id = Number(badge.dataset.ownerId);
    const [type] = statusFor(id);
    const title = { owned: '归属账号', family: '家庭共享来源', wishlist: '愿望单所属' }[type];
    const owners = ownersFor(id, type);
    tip.innerHTML = '<div class="cf-status-tip__title">' + title + '</div><div class="cf-status-tip__list">' +
      (owners.map(f => '<div class="cf-status-tip__row">' + accountAvatar(f) + esc(f.name || f.code) + '</div>').join('') || '手动导入') + '</div>';
    badge.setAttribute('aria-describedby', tip.id);
    tip.hidden = false;
    const rect = badge.getBoundingClientRect();
    tip.style.left = Math.min(rect.left, innerWidth - tip.offsetWidth - 8) + 'px';
    tip.style.top = (rect.bottom + tip.offsetHeight + 8 < innerHeight ? rect.bottom + 5 : rect.top - tip.offsetHeight - 5) + 'px';
  }
  const hideOwners = () => { tip.hidden = true; };
  $('cardGrid').addEventListener('mouseover', showOwners);
  $('cardGrid').addEventListener('focusin', showOwners);
  $('cardGrid').addEventListener('mouseout', hideOwners);
  $('cardGrid').addEventListener('focusout', hideOwners);
  window.addEventListener('scroll', hideOwners, { passive: true });

  function persistFriends() {
    if (connected) save('friendCodes', friends);
    else localStorage.setItem(LS.friends, JSON.stringify(friends));
    renderFriendList();
  }

  function saveWishlist() {
    if (connected) save('wishlist', [...state.wishlistSet]);
    else writeSet(LS.wishlist, state.wishlistSet);
  }

  function setKey(ok, message) {
    hasKey = ok;
    $('apikeyStatus').textContent = message || (ok ? '已配置，密钥保存在油猴助手中' : '未配置 API Key');
    $('apikeyStatus').classList.toggle('connected', ok);
    $('apikeyStatus').classList.toggle('disconnected', !ok);
  }

  window.openSyncModal = function () {
    $('syncModalOverlay').classList.add('active');
    if (!connected) send('STEAM_HELPER_HELLO');
    updateHelperBar();
    renderFriendList();
    updateAutoSyncBtn();
  };

  window.closeSyncModal = function () {
    $('apikeyInput').value = '';
    $('syncModalOverlay').classList.remove('active');
  };

  window.saveApiKey = function () {
    const key = $('apikeyInput').value.trim();
    if (!connected) return say(offline);
    if (!/^[0-9a-f]{32}$/i.test(key)) return say('请输入完整的 32 位 API Key。');
    $('apikeyInput').value = '';
    save('apiKey', key);
    localStorage.removeItem('holdexar.html.apikey');
    setKey(true);
    if (friends.length) syncAccounts();
    else say('已保存，请添加好友码。');
  };

  function renderFriendList() {
    const list = $('friendCodeList');
    if (!friends.length) {
      list.innerHTML = '<div class="friend-row role-primary friend-empty">' +
        '<span class="friend-avatar"></span>' +
        '<div class="friend-info"><div class="friend-meta"><div class="friend-name-line">' +
        '<span class="friend-name">主账号 (默认)</span></div></div></div></div>';
      return;
    }
    list.innerHTML = friends.map((f, i) => {
      const role = i === 0
        ? '<span class="friend-role primary">主账号</span>'
        : '<button type="button" class="friend-role family" data-promote title="点击设为主账号，或拖动排序">家庭组</button>';
      return '<div class="friend-row ' + (i === 0 ? 'role-primary' : 'role-family') +
        '" draggable="true" data-index="' + i + '">' + accountAvatar(f) +
        '<div class="friend-info"><div class="friend-meta"><div class="friend-name-line">' +
        '<span class="friend-name" title="' + esc(f.id) + '">' + esc(f.name || f.code || '未命名') + '</span>' + role + '</div>' +
        '<span class="friend-code">' + esc(f.code || f.id) + '</span></div></div>' +
        '<div class="friend-actions"><button type="button" class="friend-region-wrap" aria-haspopup="menu" aria-expanded="false" data-account-region>' +
        regionButtonText(f.region) + '</button><button type="button" class="friend-delete-btn" data-remove aria-label="移除账号">×</button></div></div>';
    }).join('');
  }

  function applyFamilyGroup(group, forceFill = false) {
    if (!group || !Array.isArray(group.members)) return false;
    let changed = false;
    const groupLogged = account(group.loggedInSteamId)?.id || '';
    if (groupLogged && !loggedId) loggedId = groupLogged;
    const primarySid = loggedId || groupLogged;
    for (const member of group.members) {
      const item = account({ id: member.steamid, name: member.name, avatar: member.avatar });
      if (!item) continue;
      const existing = friends.find((f) => f.id === item.id);
      if (!existing) continue;
      if (!existing.name && item.name) { existing.name = item.name; changed = true; }
      if (!existing.avatar && item.avatar) { existing.avatar = item.avatar; changed = true; }
    }
    const candidates = forceFill ? group.members : (Array.isArray(group.fill) ? group.fill : []);
    if (primarySid && !friends.some((f) => f.id === primarySid) && (friends.length === 0 || forceFill)) {
      const selfMember = group.members.find((m) => String(m.steamid) === primarySid);
      if (selfMember) {
        const selfItem = account({ id: selfMember.steamid, name: selfMember.name, avatar: selfMember.avatar, region: mainRegion() });
        if (selfItem) {
          if (friends.length === 0) friends.unshift(selfItem);
          else if (friends.length < 6) friends.push(selfItem);
          changed = true;
        }
      }
    }
    for (const member of candidates) {
      const item = account({ id: member.steamid, name: member.name, avatar: member.avatar, region: mainRegion() });
      if (!item || friends.some((f) => f.id === item.id) || friends.length >= 6) continue;
      friends.push(item);
      changed = true;
    }
    if (forceFill && groupLogged && mainId() === groupLogged && /^[a-z]{2}$/.test(group.region) && mainRegion() !== group.region) {
      friends[0].region = group.region;
      changed = true;
    }
    return changed;
  }

  function replaceFriends(next) {
    const previous = mainId();
    friends = next;
    if (previous !== mainId()) {
      clearTimeout(autoTimer);
      autoOwner = undefined;
      packages.clear();
      state.ownedSet = libraries.get(mainId())?.owned || manualOwned();
      state.wishlistSet = libraries.get(mainId())?.wishlist || new Set();
      if (connected && mainId()) send('LOAD_PACKAGE_DATA', { steamId: mainId() });
    }
    persistFriends();
    refreshLibrary();
    if (hasKey && friends.length) syncAccounts(autoOwner !== undefined ? 'family' : 'all');
    else cancelSync();
  }

  const friendList = $('friendCodeList');
  function moveFriend(from, to) {
    if (!friends[from] || !friends[to] || from === to) return;
    const next = [...friends];
    next.splice(to, 0, ...next.splice(from, 1));
    replaceFriends(next);
  }
  let dragging;
  friendList.ondragstart = (e) => {
    const row = e.target.closest?.('.friend-row');
    dragging = Number(row?.dataset.index);
    row?.classList.add('dragging');
    if (e.dataTransfer) e.dataTransfer.effectAllowed = 'move';
  };
  friendList.ondragover = (e) => {
    e.preventDefault();
    const row = e.target.closest?.('.friend-row');
    friendList.querySelectorAll('.drag-over').forEach((el) => el.classList.remove('drag-over'));
    if (row && Number(row.dataset.index) !== dragging) row.classList.add('drag-over');
  };
  friendList.ondrop = (e) => {
    e.preventDefault();
    const row = e.target.closest?.('.friend-row');
    friendList.querySelectorAll('.dragging,.drag-over').forEach((el) => el.classList.remove('dragging', 'drag-over'));
    moveFriend(dragging, Number(row?.dataset.index));
  };
  friendList.ondragend = () => {
    dragging = undefined;
    friendList.querySelectorAll('.dragging,.drag-over').forEach((el) => el.classList.remove('dragging', 'drag-over'));
  };
  friendList.onclick = (e) => {
    const row = e.target.closest?.('.friend-row');
    if (!row) return;
    const i = Number(row.dataset.index);
    const trigger = e.target.closest('[data-account-region]');
    if (trigger) {
      const friend = friends[i];
      openRegionMenu(trigger, friend.region, REGIONS.map(r => r.c), code => {
        if (!friends.includes(friend)) return;
        friend.region = code;
        persistFriends();
        refreshLibrary();
        friendList.querySelectorAll('[data-account-region]')[friends.indexOf(friend)]?.focus();
        say('已将账号地区设为' + regionName(code) + '。');
      });
      return;
    }
    if (e.target.closest?.('[data-promote]')) {
      moveFriend(i, 0);
      return;
    }
    if (e.target.closest?.('[data-remove]')) {
      libraries.delete(friends[i].id);
      replaceFriends(friends.filter((_, index) => index !== i));
    }
  };
  window.addFriendCodes = function () {
    const tokens = $('friendCodeInput').value.trim().split(/[\s,，;；]+/);
    const next = accounts([...friends, ...tokens.map((id) => ({ id, region: mainRegion() }))]);
    const count = next.length - friends.length;
    if (!count) return say('请检查好友码是否有效或重复，最多可添加 6 人。');
    $('friendCodeInput').value = '';
    say('已添加 ' + count + ' 人，跳过 ' + (tokens.length - count) + ' 项。');
    replaceFriends(next);
  };

  function cancelSync() {
    clearTimeout(syncTimer);
    pending.clear();
    $('syncNow').disabled = false;
  }

  function finishSync() {
    failures += pending.size;
    cancelSync();
    persistFriends();
    refreshLibrary();
    say('主账号 ' + state.ownedSet.size + ' 款 · 家庭 ' + state.familySet.size + ' 款 · 愿望单 ' +
      state.wishlistSet.size + ' 款' + (failures ? '。部分数据未取到，请检查网络、密钥和资料隐私后重试。' : ''));
  }

  function syncAccounts(scope = 'all') {
    if (scope !== 'main' || !pending.size) {
      cancelSync();
      failures = 0;
    } else clearTimeout(syncTimer);
    const batch = [];
    function add(type, steamIds) {
      const reqId = type + '_' + ++sequence;
      pending.set(reqId, { type, steamIds });
      batch.push({ type, steamIds, reqId });
    }
    if (scope !== 'main') add('summary', friends.map((f) => f.id).join(','));
    for (const f of friends) {
      if (scope === 'family' && f.id === mainId()) continue;
      if (scope === 'main' && f.id !== mainId()) continue;
      add('owned', f.id);
      add('wishlist', f.id);
    }
    $('syncNow').disabled = true;
    say('正在同步 ' + friends.length + ' 个账号…');
    syncTimer = setTimeout(finishSync, 18000);
    for (const req of batch) send('STEAM_API_FETCH', req);
  }

  window.fetchSteamData = function () {
    if (!connected) return say(offline);
    if (!hasKey) return requestUserdata();
    if (autoOwner !== undefined) return say('正在读取主账号，请稍候。');
    if (!friends.length) return say('请先添加好友码或 SteamID64。');
    syncAccounts();
  };

  let familyReqTimer;
  window.refreshFamilyGroupFromHelper = function () {
    if (!connected && helperVersion) {
      awaitingFamily = true;
      sayFamily('助手已连接，正在确认 Steam 登录，随后自动读取家庭组。');
      return;
    }
    if (!connected) {
      sayFamily(offline, 'warn');
      pulseInstallHelper();
      return;
    }
    const btn = $('readFamilyBtn');
    if (btn) btn.disabled = true;
    clearTimeout(familyReqTimer);
    familyReqTimer = setTimeout(() => {
      if (btn) btn.disabled = false;
      sayFamily(helperOutdated ? '旧版助手没有响应，请更新助手后刷新报告。' : '助手尚未返回家庭组，请检查 Steam 登录和网络连接后重试。', 'err');
    }, 60000);
    sayFamily('正在通过浏览器 Steam 登录态读取家庭组…');
    send('STEAM_FAMILY_REFRESH_REQUEST', { force: true });
  };

  window.addEventListener('API_KEY_INVALID', (e) => {
    if (!e.detail?.reqId || pending.has(e.detail.reqId)) {
      const msg = '密钥无效或权限不足，请检查 API Key 和隐私设置。';
      setKey(false, msg);
      say(msg, 'err');
    }
  });

  window.addEventListener('STEAM_API_RESPONSE', ({ detail: d }) => {
    const req = pending.get(d?.reqId);
    if (!req || req.type !== d.type) return;
    pending.delete(d.reqId);
    const res = d.success && d.data?.response;
    if (req.type === 'summary' && Array.isArray(res?.players)) {
      for (const player of res.players) {
        const f = friends.find((x) => x.id === String(player.steamid));
        if (f) {
          f.name = String(player.personaname || f.name);
          f.avatar = String(player.avatarmedium || player.avatar || f.avatar || '');
        }
      }
    } else {
      const rows = req.type === 'owned' ? res?.games : res?.items;
      if (Array.isArray(rows) || (req.type === 'owned' && res?.game_count === 0)) {
        const lib = libraries.get(req.steamIds) || {};
        lib[req.type] = ids(rows);
        libraries.set(req.steamIds, lib);
        if (req.steamIds === mainId()) {
          if (req.type === 'owned') state.ownedSet = lib.owned;
          else {
            state.wishlistSet = lib.wishlist;
            saveWishlist();
          }
        }
      } else {
        failures++;
        if (d.error === 'NO_API_KEY') setKey(false);
      }
    }
    if (!pending.size) finishSync();
  });

  function updateAutoSyncBtn() {
    const on = localStorage.getItem(LS.autoSync) === '1';
    $('autoSyncUserdataBtn').textContent = on ? '▶ 脚本自动同步 (运行中)' : '⏸ 脚本自动同步 (已关)';
    $('autoSyncUserdataBtn').setAttribute('aria-pressed', String(on));
  }

  function retryMain(message) {
    autoOwner = undefined;
    if (hasKey && mainId()) syncAccounts('main');
    else say(message);
  }

  function requestUserdata() {
    if (!connected) return say((localStorage.getItem(LS.autoSync) === '1' ? '自动同步已开启。' : '') + offline, 'warn');
    if (autoOwner !== undefined) return;
    if (loggedId && loggedId !== mainId()) return say('请将浏览器中登录的 Steam 账号设为主账号。');
    autoOwner = mainId();
    say(localStorage.getItem(LS.autoSync) === '1' ? '▶ 自动同步已开启，正在读取 Steam 账号…' : '正在读取浏览器登录的 Steam 账号…');
    autoReq = 'userdata_' + ++sequence;
    autoTimer = setTimeout(() => retryMain('读取超时，请检查 Steam 登录状态后重试。'), 13000);
    send('AUTO_SYNC_USERDATA_REQUEST', { reqId: autoReq });
  }

  window.toggleAutoSyncUserdataBtn = function () {
    const on = localStorage.getItem(LS.autoSync) !== '1';
    localStorage.setItem(LS.autoSync, on ? '1' : '0');
    updateAutoSyncBtn();
    if (on) {
      requestUserdata();
    }
    else {
      clearTimeout(autoTimer);
      autoOwner = undefined;
      say('⏸ 自动同步已关闭');
    }
  };

  function applyUserdata(raw, family, automatic) {
    const data = typeof raw === 'string' ? JSON.parse(raw) : raw;
    const { rgOwnedApps: apps, rgWishlist: wish, rgOwnedPackages: subs } = Array.isArray(data) ? { rgOwnedApps: data } : data;
    const lists = [apps, wish, subs].filter(Array.isArray);
    if (!lists.length || lists.some((a) => a.length && !ids(a).size) ||
        (automatic && !lists.some((a) => a.length))) throw new Error('empty');
    if (family) {
      ids(apps).forEach((n) => manualFamily.add(n));
      ids(wish).forEach((n) => manualFamilyWish.add(n));
      writeSet(LS.family, manualFamily);
      writeSet(LS.familyWish, manualFamilyWish);
    } else {
      if (Array.isArray(apps)) {
        state.ownedSet = ids(apps);
        if (!automatic) {
          localStorage.setItem(LS.owner, mainId());
          writeSet(LS.owned, state.ownedSet);
        }
      }
      if (Array.isArray(wish)) {
        state.wishlistSet = ids(wish);
        saveWishlist();
      }
      if (Array.isArray(subs)) {
        packages = ids(subs);
        if (mainId() && connected) send('SAVE_PACKAGE_DATA', { steamId: mainId(), data: [...packages] });
      }
      if (mainId()) libraries.set(mainId(), { owned: state.ownedSet, wishlist: state.wishlistSet });
    }
    refreshLibrary();
    say((automatic ? '自动同步成功，已读取 ' : '已读取 ') + (family ? state.familySet.size : state.ownedSet.size) + ' 款游戏。');
  }

  window.addEventListener('AUTO_SYNC_USERDATA_RESPONSE', ({ detail: d }) => {
    if (autoOwner !== mainId() || (d?.reqId && autoReq !== d.reqId)) return;
    clearTimeout(autoTimer);
    autoOwner = undefined;
    try {
      if (!d?.success) throw new Error('failed');
      applyUserdata(d.data, false, true);
    } catch {
      retryMain('未读到游戏库，请在浏览器登录 Steam 后重试，或手动导入。');
    }
  });

  window.addEventListener('PACKAGE_DATA_LOADED', ({ detail: d }) => {
    if (!mainId() || String(d?.steamId) !== mainId()) return;
    packages = ids(d.data);
    refreshLibrary();
  });

  function restoreFavorites(list) {
    if (!Array.isArray(list)) return;
    state.favSet = ids(list);
    const local = readSet(LS.fav);
    if (local.size) {
      local.forEach((id) => state.favSet.add(id));
      send('FAVORITES_UPDATE', [...state.favSet]);
      localStorage.removeItem(LS.fav);
    }
  }

  let favoritesReady = false;
  window.addEventListener('FAVORITES_RESPONSE', ({ detail }) => {
    favoritesReady = true;
    restoreFavorites(detail?.favorites);
    refreshLibrary();
  });

  window.addEventListener('STEAM_HELPER_READY', ({ detail }) => {
    if (connected) return;
    helperVersion = String(detail?.helperVersion || '');
    $('helperStatus').textContent = '助手已连接，正在确认 Steam 登录…';
  });

  window.addEventListener('STEAM_DATA_INIT', ({ detail: d }) => {
    if (!d || connected) return;
    if (state.activePopoverId) window.closePopover();
    connected = true;
    localStorage.setItem(LS.helper, '1');
    if (awaitingFamily) {
      awaitingFamily = false;
      queueMicrotask(window.refreshFamilyGroupFromHelper);
    }
    helperVersion = String(d.helperVersion || '').trim();
    helperOutdated = versionLt(helperVersion, MIN_HELPER_VERSION);
    updateHelperBar();
    if (helperOutdated) {
      say('检测到旧版油猴助手（' + (helperVersion ? 'v' + helperVersion : '未带版本号') + '），请点击上方「更新油猴助手」更新至 v' + MIN_HELPER_VERSION + ' 以上。', 'warn');
    }
    setKey(Boolean(d.hasApiKey));
    if (!favoritesReady) restoreFavorites(d.favorites);
    favoritesReady = true;
    loggedId = account(d.loggedInUser?.steamid)?.id || account(d.familyGroup?.loggedInSteamId)?.id || '';
    const saved = accounts(d.friendCodes);
    const existingLogged = saved.find((f) => f.id === loggedId);
    if (existingLogged && !existingLogged.name && d.loggedInUser?.account_name) {
      existingLogged.name = String(d.loggedInUser.account_name);
    }
    const previous = mainId();
    const ordered = existingLogged ? saved : [{ id: loggedId, name: d.loggedInUser?.account_name }, ...saved];
    friends = accounts([...ordered, ...friends]);
    applyFamilyGroup(d.familyGroup);
    if (previous !== mainId()) {
      state.ownedSet = manualOwned();
      state.wishlistSet.clear();
    }
    if (Array.isArray(d.wishlist) && (!d.wishlistOwner || d.wishlistOwner === mainId()) &&
        (!saved.length || saved[0].id === mainId())) state.wishlistSet = ids(d.wishlist);
    if (friends.length) {
      persistFriends();
      localStorage.removeItem(LS.friends);
      send('LOAD_PACKAGE_DATA', { steamId: mainId() });
    }
    refreshLibrary();
    updateAutoSyncBtn();
    const auto = localStorage.getItem(LS.autoSync) === '1';
    if (hasKey && friends.length) syncAccounts(auto ? 'family' : 'all');
    if (auto) requestUserdata();
    if (state.sort === 'top100' && !state.top100Order.size) {
      clearTimeout(rankTimer);
      rankTimer = null;
      requestRanking();
    }
  });

  window.addEventListener('STEAM_FAMILY_GROUP_UPDATED', ({ detail: d }) => {
    if (!connected) return;
    if (!d?.manual && $('readFamilyBtn')?.disabled) return;
    clearTimeout(familyReqTimer);
    const btn = $('readFamilyBtn');
    if (btn) btn.disabled = false;
    const group = d?.familyGroup ?? (d?.members ? d : null);
    if (d?.error && !(group && Array.isArray(group.members) && group.members.length)) {
      if (d.manual) {
        const code = String(d.error);
        let msg;
        if (d.loggedInSteamId === mainId() && /^[a-z]{2}$/.test(d.region) && mainRegion() !== d.region) {
          friends[0].region = d.region;
          persistFriends();
          renderFriendList();
        }
        if (code === 'FAMILY_PERMISSION' || code === 'AUTH') {
          msg = 'Steam 已登录，但助手未获家庭组读取权限。请点「打开家庭组」，等成员显示后保留该页，返回这里点「读取家庭组」。';
        } else if (code === 'STEAM_PAGE_TIMEOUT') {
          msg = '未连接到 Steam 家庭管理页。请点「打开家庭组」或刷新已有页面，等成员显示后返回重试。';
        } else if (code === 'NO_SESSION') {
          msg = '未检测到有效的 Steam 登录态（或登录令牌已过期且续期失败），请先在当前浏览器打开并登录 Steam（商店或社区）后重试。';
        } else if (code === 'API_MEMBERS_MISSING') {
          msg = 'Steam 返回了家庭组，但缺少成员详情，请稍后重试。';
        } else if (code === 'TOKEN_UNAVAILABLE') {
          msg = '已连接 Steam，但未读到登录信息。请在同一浏览器打开 Steam 社区，确认登录后重试。';
        } else if (code.includes('NETWORK_ERROR') || code.includes('TIMEOUT') || code.includes('HTTP_50')) {
          msg = (code.startsWith('TOKEN_') ? '连接 Steam 登录页面失败' : '连接 Steam 家庭组服务失败') + '（' + code + '），请检查网络后重试。';
        } else {
          msg = '读取家庭组失败（' + code + '）：请确认浏览器已登录 Steam 且网络可访问 Steam 接口后重试。';
        }
        sayFamily(msg, 'err');
      }
      return;
    }
    if (!group || !Array.isArray(group.members) || !group.members.length) {
      if (d?.manual) sayFamily('当前登录的 Steam 账号未加入家庭组。', 'warn');
      return;
    }
    const prevMain = mainId();
    const beforeIds = new Set(friends.map((f) => f.id));
    const changed = applyFamilyGroup(d.fromCache ? { ...group, members: [], fill: [] } : group, Boolean(d?.force) && (!d.fromCache || mainId() === group.loggedInSteamId));
    if (d?.manual) {
      const regionNote = group.loggedInSteamId === mainId() && /^[a-z]{2}$/.test(group.region) ? '主账号商店地区 ' + regionName(group.region) + '。' : '未确认主账号地区，已保留原设置。';
      const prefix = regionNote + '实时读取家庭组' +
        (group.name ? '「' + group.name + '」' : '');
      const missingCount = group.members.filter((m) => /^\d{17}$/.test(String(m?.steamid || '')) && !beforeIds.has(String(m.steamid))).length;
      const addedNow = friends.filter((f) => !beforeIds.has(f.id)).length;
      if (d.fromCache) {
        sayFamily(regionNote + '家庭组未实时更新，上次读取 ' + group.members.length + ' 人。请点「打开家庭组」，等成员显示后保留该页，返回这里点「读取家庭组」。', 'warn');
      } else if (addedNow) {
        sayFamily(prefix + '：共 ' + group.members.length + ' 人（已同步新增 ' + addedNow + ' 人）。', 'ok');
      } else if (missingCount > 0 && friends.length >= 6) {
        sayFamily(prefix + '：共 ' + group.members.length + ' 人（当前列表已满 6 人，未自动新增；可先移除旧账号再点读取）。', 'warn');
      } else {
        sayFamily(prefix + '：共 ' + group.members.length + ' 人（全部成员已在账号列表中）。', 'ok');
      }
    }
    if (!changed) return;
    if (prevMain !== mainId()) {
      replaceFriends([...friends]);
      return;
    }
    persistFriends();
    refreshLibrary();
    if (hasKey && friends.length) syncAccounts('family');
  });

  window.showPrivacyModal = function (kind) {
    state.pendingImportKind = kind;
    $('privacyModalOverlay')?.classList.add('active');
    const btn = $('privacyConfirmBtn');
    let sec = 3;
    btn.disabled = true;
    btn.textContent = '确认导入 (' + sec + 's)';
    clearInterval(state.privacyTimer);
    state.privacyTimer = setInterval(() => {
      sec--;
      if (sec <= 0) {
        clearInterval(state.privacyTimer);
        btn.disabled = false;
        btn.textContent = '确认导入';
      } else {
        btn.textContent = '确认导入 (' + sec + 's)';
      }
    }, 1000);
  };

  window.closePrivacyModal = function () {
    clearInterval(state.privacyTimer);
    $('privacyModalOverlay')?.classList.remove('active');
  };

  function importManualJson() {
    try {
      const raw = $('syncJsonInput').value.trim();
      applyUserdata(raw, state.pendingImportKind === 'family', false);
      $('syncJsonInput').value = '';
      window.closePrivacyModal();
      window.closeSyncModal();
    } catch {
      window.closePrivacyModal();
      say('无法识别数据，请粘贴完整的 Steam userdata 或游戏编号数组。');
    }
  }

  window.clearWishlist = function () {
    if (!confirm('清空本地和助手中的愿望单缓存？Steam 上的愿望单不受影响。')) return;
    for (const [key, entry] of pending) {
      if (entry.type === 'wishlist') pending.delete(key);
    }
    if (!pending.size) cancelSync();
    clearTimeout(autoTimer);
    autoOwner = undefined;
    state.wishlistSet.clear();
    manualFamilyWish.clear();
    for (const lib of libraries.values()) lib.wishlist?.clear();
    localStorage.removeItem(LS.wishlist);
    localStorage.removeItem(LS.familyWish);
    saveWishlist();
    refreshLibrary();
    say('愿望单缓存已清空。');
  };

  function rankMap(list) {
    return new Map([...ids(list)].slice(0, 100).map((id, i) => [id, i + 1]));
  }

  let rankTimer;
  function requestRanking() {
    if (state.top100Order.size || rankTimer) return;
    if (!connected) {
      state.rankMessage = '暂无榜单，请连接油猴助手后重新选择热榜。';
      return;
    }
    state.rankMessage = '正在读取 Steam 畅销榜…';
    rankTimer = setTimeout(() => finishRanking([]), 12000);
    send('STEAM_FETCH_TOP100', { validAppIds: GAMES.map((g) => String(g.id)) });
  }

  function finishRanking(list) {
    clearTimeout(rankTimer);
    rankTimer = null;
    const ranks = rankMap(list);
    if (ranks.size) state.top100Order = ranks;
    state.rankMessage = '暂无榜单，请连接新版油猴助手后重新选择热榜。';
    if (state.sort === 'top100') filterAndSortGames();
  }
  window.addEventListener('STEAM_TOP100_RESPONSE', (e) => finishRanking(e.detail?.appIds));

  const quotes = new Map();
  function showQuotes(g) {
    const el = $('storeQuotes');
    el.innerHTML = '';
    if (!connected) {
      el.innerHTML = '<div class="quotes-offline-hint">连接油猴助手后可查看 Steam CDK 与 Epic 地区比价</div>';
      return;
    }
    let q = quotes.get(g.id);
    if (q && !q.dataset.retry) {
      el.append(q);
      return;
    }
    q = document.createElement('div');
    q.className = 'quotes-stack';
    q.id = 'quote-' + g.id + '-' + ++sequence;
    const cdkHtml = g.sid > 0
      ? '<div class="thirdparty-section">' +
          '<div class="thirdparty-title">🏪 第三方平台 (CDK)</div>' +
          '<div class="thirdparty-grid">' +
            '<a class="thirdparty-item py" href="https://steampy.com/"><span class="icon py"></span><span class="name">SteamPY CDK</span><b>查询中…</b></a>' +
            '<a class="thirdparty-item cici" href="https://steamcici.com/index"><span class="icon cici"></span><span class="name">SteamCICI</span><b>查询中…</b></a>' +
          '</div>' +
        '</div>'
      : '';
    const epicHtml =
      '<div class="epic-price-section">' +
        '<div class="epic-section-head">' +
          '<span class="epic-title-wrap"><span class="epic-icon"></span>Epic 地区比价</span>' +
          '<span class="epic-query-status">查询中…</span>' +
        '</div>' +
        '<div class="epic-price-grid">' +
          '<a class="epic-price-item cn"><span class="epic-row-head"><img class="flag-icon" src="' + flagUrl('cn') + '" alt="CN"><span class="name">Epic 国区</span></span><b>查询中…</b></a>' +
          '<a class="epic-price-item tr"><span class="epic-row-head"><img class="flag-icon" src="' + flagUrl('tr') + '" alt="TR"><span class="name">Epic 土区</span></span><b>查询中…</b></a>' +
        '</div>' +
      '</div>';
    q.innerHTML = cdkHtml + epicHtml;
    for (const a of q.querySelectorAll('a')) {
      a.target = '_blank';
      a.rel = 'noopener noreferrer';
      a.dataset.wait = '1';
    }
    el.append(q);
    quotes.set(g.id, q);
    const containerId = q.id;
    if (g.sid > 0) send('STEAMPY_REQUEST', { appId: g.id, subId: g.sid, containerId });
    send('EPIC_PRICE_REQUEST', { gameName: g.ne || g.n, containerId });
    setTimeout(() => {
      for (const a of q.querySelectorAll('a[data-wait]')) quote(a, '超时');
      const st = q.querySelector('.epic-query-status');
      if (st && st.textContent === '查询中…') st.textContent = '超时';
    }, 13000);
  }

  function quote(a, price, href, title) {
    if (!a) return;
    delete a.dataset.wait;
    a.querySelector('b').textContent = price;
    if (href) a.href = href;
    if (title) a.title = title;
    if (price === '超时' || price === '查询失败') {
      a.title = '重新打开详情即可重试';
      const root = a.closest('.quotes-stack');
      if (root) root.dataset.retry = '1';
    }
  }

  function quoteTarget(d) {
    const appid = Number(String(d?.containerId).split('-')[1]);
    const q = quotes.get(appid);
    return q && q.id === d.containerId ? q : null;
  }

  function keyPrice(value) {
    return Number(value) > 0 ? '¥' + Number(value).toFixed(2) : '暂无';
  }

  window.addEventListener('STEAMPY_RESPONSE', ({ detail: d }) => {
    const item = d?.data?.success && d.data.result;
    const href = item?.id && 'https://steampy.com/cdkDetail?name=cn&gameId=' + encodeURIComponent(item.id);
    quote(quoteTarget(d)?.querySelector('.py'), d?.success ? keyPrice(item?.keyPrice) : '查询失败', href);
  });

  window.addEventListener('STEAMCICI_RESPONSE', ({ detail: d }) => {
    const rows = d?.data?.rows;
    const row = Array.isArray(rows) && rows.find((r) => String(r.gameId) === String(d.subId));
    quote(quoteTarget(d)?.querySelector('.cici'), d?.success ? keyPrice(row?.lastLowSellPrice) : '查询失败');
  });

  window.addEventListener('EPIC_PRICE_RESPONSE', ({ detail: d }) => {
    const q = quoteTarget(d);
    if (!q) return;
    const results = d.results || {};
    const game = gameById.get(Number(q.id.split('-')[1]));
    const normalize = (s) => String(s || '').toLowerCase().replace(/[^\p{L}\p{N}]/gu, '');
    const names = [game.n, game.ne].map(normalize).filter(Boolean);
    const first = [...(results.CN || []), ...(results.TR || [])].find((item) =>
      item.id && names.includes(normalize(item.title)));
    for (const code of ['CN', 'TR']) {
      const a = q.querySelector('.' + code.toLowerCase());
      const item = first && results[code]?.find((x) => x.id === first.id);
      const price = item?.price?.totalPrice;
      if (!price || price.discountPrice == null) {
        quote(a, d.success ? '暂无' : '查询失败');
        continue;
      }
      const currency = price.currencyCode;
      const value = price.discountPrice / 100;
      const rate = DATA.rates?.[currency];
      const discount = price.originalPrice > price.discountPrice
        ? ' -' + Math.round(100 * (1 - price.discountPrice / price.originalPrice)) + '%' : '';
      const slug = item.productSlug || item.urlSlug;
      const priceText = currency === 'CNY' ? '¥' + value.toFixed(2)
        : currency + ' ' + value.toFixed(2) + (rate ? ' ≈ ¥' + (value * rate).toFixed(2) : '');
      quote(a, priceText + discount, slug && 'https://store.epicgames.com/zh-CN/p/' + encodeURIComponent(slug), item.title);
    }
    const st = q.querySelector('.epic-query-status');
    if (st) st.textContent = d.success ? (first ? '已完成' : '未收录') : '查询失败';
  });

  const cart = new Set();
  let cartTimer, cartRequest;
  function updateCartButtons() {
    $('cartBtn').hidden = !cart.size;
    $('cartCount').textContent = String(cart.size);
    document.querySelectorAll('[data-action="cart"]').forEach((btn) => {
      const selected = cart.has(Number(btn.dataset.appid));
      btn.setAttribute('aria-pressed', String(selected));
      btn.textContent = selected ? '移出' : '加购';
    });
  }

  function cartData() {
    const region = mainRegion();
    const items = new Map();
    let total = 0, native = 0;
    const rows = [...cart].map((id) => {
      const g = gameById.get(id);
      const cell = getPriceCell(g, region);
      const sub = cell?.[3];
      let price;
      if (owned(id)) price = '已拥有';
      else if (!cell || cell[2] !== 0 || !(sub > 0)) price = '本区暂无可用商品';
      else if (items.has(sub)) price = '同一商品，只计一次';
      else {
        items.set(sub, id);
        total += cell[0];
        native += cell[4];
        price = cell[1];
      }
      return '<div class="cart-row"><span>' + esc(g.n) + '</span><strong>' + esc(price) +
        '</strong><button data-remove="' + id + '">移除</button></div>';
    });
    return { region, subids: [...items.keys()], rows, native, total };
  }

  function renderCart() {
    const { region, subids, rows, native, total } = cartData();
    $('cartTitle').textContent = '购物车 · ' + regionName(region);
    $('cartItems').innerHTML = rows.join('') || '<p class="sync-modal-desc">从游戏卡片选择想买的游戏。</p>';
    const currency = regionMap[region]?.u;
    const local = currency && currency !== 'CNY' ? currency + ' ' + (native / 100).toFixed(2) + ' ≈ ' : '';
    $('cartTotal').textContent = subids.length + ' 件可加购 · ' + local + '¥' + (total / 100).toFixed(2);
    $('cartCheckoutBtn').disabled = !subids.length || !!cartRequest;
    $('clearCart').disabled = !cart.size || !!cartRequest;
    updateCartButtons();
  }

  const cartButton = $('cartBtn');
  let moved = false;
  cartButton.onpointerdown = (e) => {
    if (!e.isPrimary || e.button !== 0) return;
    moved = false;
    const rect = cartButton.getBoundingClientRect();
    cartButton.setPointerCapture(e.pointerId);
    cartButton.onpointermove = (pos) => {
      const dx = pos.clientX - e.clientX, dy = pos.clientY - e.clientY;
      if (!moved && Math.hypot(dx, dy) < 5) return;
      moved = true;
      cartButton.style.right = Math.max(0, Math.min(innerWidth - rect.width, innerWidth - rect.right - dx)) + 'px';
      cartButton.style.bottom = Math.max(0, Math.min(innerHeight - rect.height, innerHeight - rect.bottom - dy)) + 'px';
    };
  };
  cartButton.onlostpointercapture = () => { cartButton.onpointermove = null; };
  window.addEventListener('resize', () => {
    cartButton.style.right = '';
    cartButton.style.bottom = '';
  });
  cartButton.onclick = (e) => {
    if (moved && e.detail) return;
    if (!cartRequest) $('cartStatus').textContent = connected ? '请确认 Steam 当前账号和地区。加购不会付款。' : offline;
    renderCart();
    $('cartModalOverlay').classList.add('active');
  };
  window.closeCartModal = () => $('cartModalOverlay').classList.remove('active');
  $('cartItems').onclick = (e) => {
    if (cartRequest || !e.target.dataset.remove) return;
    cart.delete(Number(e.target.dataset.remove));
    renderCart();
  };
  $('clearCart').onclick = () => {
    if (!confirm('清空报告中的购物车？')) return;
    cart.clear();
    renderCart();
  };
  $('cartCheckoutBtn').onclick = () => {
    if (!connected) {
      $('cartStatus').textContent = offline;
      return;
    }
    if (loggedId && loggedId !== mainId()) {
      $('cartStatus').textContent = '浏览器登录账号与主账号不同，请先切换账号。';
      return;
    }
    const { subids } = cartData();
    if (!subids.length || cartRequest) return;
    cartRequest = 'cart_' + ++sequence;
    renderCart();
    $('cartStatus').textContent = '正在发送到 Steam…';
    cartTimer = setTimeout(() => finishCart(false), 18000);
    send('STEAM_ADD_TO_CART_REQUEST', { subids: subids.join(','), reqId: cartRequest });
  };
  function finishCart(success) {
    clearTimeout(cartTimer);
    cartRequest = null;
    $('cartStatus').textContent = success === false ? '发送失败，请检查登录状态后重试。本地清单已保留。'
      : '已发送请求，请前往 Steam 核对商品和实际价格。';
    renderCart();
    if (success !== false) window.open('https://store.steampowered.com/cart/', '_blank', 'noopener,noreferrer');
  }
  window.addEventListener('STEAM_ADD_TO_CART_RESPONSE', ({ detail: d }) => {
    if (cartRequest && (!d?.reqId || d.reqId === cartRequest)) finishCart(d?.success);
  });

  // ==================== 事件委托与初始化 ====================
  function init() {
    applyTheme(localStorage.getItem(LS.theme) || 'dark');
    populateMenus();
    updateFilterBadges();

    let searchTimer = null;
    $('searchInput')?.addEventListener('input', (e) => {
      clearTimeout(searchTimer);
      searchTimer = setTimeout(() => {
        window.closePopover();
        window.closeBundlePopover();
        state.searchResults = searchCatalog(e.target.value);
        refreshResults();
      }, 150);
    });

    $('privacyConfirmBtn')?.addEventListener('click', importManualJson);

    $('cardGrid')?.addEventListener('click', (e) => {
      const action = e.target.closest('[data-action]');
      if (!action) return;
      const id = Number(action.dataset.appid);
      if (action.dataset.action === 'favorite') {
        if (state.favSet.has(id)) state.favSet.delete(id);
        else state.favSet.add(id);
        if (favoritesReady) send('FAVORITES_UPDATE', [...state.favSet]);
        else writeSet(LS.fav, state.favSet);
        filterAndSortGames();
        return;
      }
      if (action.dataset.action === 'cart') {
        if (cart.has(id)) cart.delete(id);
        else if (!owned(id)) cart.add(id);
        updateCartButtons();
        return;
      }
      const btn = e.target.closest('[data-action="popover"]');
      if (btn) {
        e.stopPropagation();
        openPopover(Number(btn.dataset.appid), btn);
      }
    });

    $('popover').addEventListener('click', (e) => {
      const related = e.target.closest('[data-related-bundle]');
      if (related) {
        e.stopPropagation();
        openBundlePopover(Number(related.dataset.relatedBundle), state.activePopoverBtn, state.activePopoverId);
        return;
      }
      const item = e.target.closest('[data-gift-region]');
      if (item && state.activePopoverId) {
        e.stopPropagation();
        openGiftingPopup(state.activePopoverId, item.dataset.giftRegion, item);
      }
    });
    $('popover').querySelector('.regional-price-controls').onclick = (e) => {
      const mode = e.target.dataset.priceMode;
      if (!mode) return;
      $('giftingPopup').classList.remove('show');
      $('giftingPopup').style.display = 'none';
      state.activeGiftAnchor = null;
      setPriceView($('popover'), mode);
      computePopoverPos();
    };
    $('bundlePopover').querySelector('.regional-price-controls').onclick = (e) => {
      const mode = e.target.dataset.priceMode;
      if (!mode || !activeBundle) return;
      setPriceView($('bundlePopover'), mode);
      positionPopover($('bundlePopover'), activeBundle.anchorEl);
    };
    $('bundleBackBtn').onclick = (e) => {
      if (!activeBundle?.gameId || !activeBundle.anchorEl?.isConnected) return;
      e.stopPropagation();
      openPopover(activeBundle.gameId, activeBundle.anchorEl);
    };
    $('bundleCalcBtn').onclick = openBundleCalculator;
    $('bundleCalcRegion').onclick = ({ currentTarget }) => {
      openRegionMenu(currentTarget, calculator.code, calculator.codes, code => {
        calculator.code = code;
        renderCalculator();
      });
    };
    $('bundleCalcRun').onclick = updateCalculatorTotal;
    $('bundleCalcGames').onchange = ({ target }) => {
      const id = Number(target.value);
      calculator.edited.add(id);
      if (target.checked) calculator.excluded.add(id);
      else calculator.excluded.delete(id);
      updateCalculatorTotal();
    };
    $('bundleCalculator').onclose = () => { calculator = null; };

    for (const popId of ['popover', 'giftingPopup', 'bundlePopover']) {
      $(popId)?.addEventListener('wheel', (e) => {
        const body = $(popId)?.querySelector('.popover-body');
        if (!body) return;
        const canScroll = body.scrollHeight > body.clientHeight + 1;
        if (!canScroll) {
          e.preventDefault();
          return;
        }
        if (!body.contains(e.target)) {
          body.scrollTop += e.deltaY;
          e.preventDefault();
          return;
        }
        const atTop = body.scrollTop <= 0 && e.deltaY < 0;
        const atBottom = body.scrollTop + body.clientHeight >= body.scrollHeight - 1 && e.deltaY > 0;
        if (atTop || atBottom) e.preventDefault();
      }, { passive: false });
    }

    const onViewportSync = (e) => {
      if (e && e.type === 'scroll') {
        // 弹窗自身内容滚动不处理；页面滚动则收起二级浮窗，不随滚轮移动
        if (
          e.target instanceof Node &&
          ($('popover')?.contains(e.target) ||
            $('giftingPopup')?.contains(e.target) ||
            $('bundlePopover')?.contains(e.target) ||
            $('bundleCalculator').contains(e.target))
        ) {
          return;
        }
        if (state.activePopoverId && state.activePopoverScrollY !== scrollY) window.closePopover();
        if (activeBundle && activeBundle.scrollY !== scrollY) window.closeBundlePopover();
        return;
      }
      if (state.activePopoverId) {
        computePopoverPos();
        computeGiftPopupPos();
      }
      if (activeBundle?.anchorEl?.isConnected) positionPopover($('bundlePopover'), activeBundle.anchorEl);
    };
    document.addEventListener('scroll', onViewportSync, { capture: true, passive: true });
    window.addEventListener('resize', onViewportSync);

    $('bundleGrid')?.addEventListener('click', (e) => {
      const btn = e.target.closest('[data-action="bundle-popover"]');
      if (btn) {
        e.stopPropagation();
        openBundlePopover(Number(btn.dataset.bundleId), btn);
      }
    });

    document.addEventListener('click', (e) => {
      if (!e.target.closest('#sortDropdown')) $('sortMenu')?.classList.remove('show');
      if (!e.target.closest('#regionDropdown')) $('regionMenu')?.classList.remove('show');
      if (!e.target.closest('#popover') && !e.target.closest('#giftingPopup') && !e.target.closest('[data-action="popover"]')) {
        window.closePopover();
      }
      if (!e.target.closest('#bundlePopover, #bundleCalculator, [data-action="bundle-popover"]')) {
        window.closeBundlePopover();
      }
    });

    if ('IntersectionObserver' in window && $('loader')) {
      const io = new IntersectionObserver(
        (entries) => {
          if (entries.some((x) => x.isIntersecting)) renderNextBatch();
        },
        { rootMargin: '400px' },
      );
      io.observe($('loader'));
    }

    updateHelperBar();
    refreshResults();
    if (location.protocol === 'file:') {
      const retry = sessionStorage.getItem(LS.helper);
      sessionStorage.removeItem(LS.helper);
      if (retry === 'modal') window.openSyncModal();
      if (!retry && localStorage.getItem(LS.helper)) {
        // 浏览器冷启动时扩展可能晚于本地文件加载，只重试一次且不打断编辑。
        const timer = setTimeout(() => {
          if (connected || helperVersion) return;
          sessionStorage.setItem(LS.helper, $('syncModalOverlay').classList.contains('active') ? 'modal' : 'reload');
          location.reload();
        }, 3200);
        document.addEventListener('input', () => clearTimeout(timer), { once: true });
      }
    }
    send('FAVORITES_QUERY');
    send('STEAM_HELPER_HELLO');
  }

  init();
})();
