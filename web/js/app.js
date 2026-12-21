/* Pulse dashboard — vanilla ES2022, no dependencies. */
(() => {
  'use strict';

  const POLL_MS = 10000;
  const BUCKET_MS = 30000;
  const BUCKET_COUNT = 30;
  const WINDOW_MS = BUCKET_MS * BUCKET_COUNT; // 15 minutes
  const TOAST_MS = 3500;
  const DEFAULT_INTERVAL = 30;
  const CHECKS_LIMIT = 20;
  const SVG_NS = 'http://www.w3.org/2000/svg';
  const MONTHS = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];
  const UNREADABLE = 'The server returned an unreadable response. Try again.';
  const FIELD_KEYS = ['name', 'url', 'interval_seconds'];
  const STATUS_LABEL = { up: 'UP', down: 'DOWN', pending: 'PENDING' };
  const STATUS_ICON = { up: 'check', down: 'down', pending: 'pending' };

  const state = {
    view: 'loading',            // 'loading' | 'error' | 'ready'
    initialError: '',
    monitors: [],
    generatedAt: '',
    windowCtx: null,
    stats: null,
    selectedId: null,
    checks: { monitorId: null, items: [], loading: false, hasLoaded: false, error: null },
    filter: 'all',              // 'all' | 'up' | 'down'
    query: '',
    lastSuccessAt: null,
    stale: false,
    hasRenderedList: false,
  };

  // Polling / fetch controllers
  let listController = null;
  let checksController = null;
  let pollTimer = null;

  // Rendering bookkeeping
  let rowEls = new Map();
  const seenMonitorIds = new Set();
  let stripMode = null;         // 'list' | 'empty' | 'noresults'
  let lastChecksSig = '';
  let toastTimer = null;

  // Dialog bookkeeping
  let endpointMode = 'add';
  let endpointEditingId = null;
  let endpointBusy = false;
  let deleteTargetId = null;
  let deleteBusy = false;

  const els = {};

  /* ------------------------------------------------------------------------
     Small DOM helpers
     ------------------------------------------------------------------------ */

  function h(tag, className, text) {
    const node = document.createElement(tag);
    if (className) node.className = className;
    if (text !== undefined && text !== null) node.textContent = String(text);
    return node;
  }

  function icon(id, className = 'icon') {
    const svg = document.createElementNS(SVG_NS, 'svg');
    svg.setAttribute('class', className);
    svg.setAttribute('aria-hidden', 'true');
    svg.setAttribute('focusable', 'false');
    const use = document.createElementNS(SVG_NS, 'use');
    use.setAttribute('href', '#i-' + id);
    svg.appendChild(use);
    return svg;
  }

  function setIcon(svg, id) {
    if (!svg) return;
    const use = svg.querySelector('use');
    if (use) use.setAttribute('href', '#i-' + id);
  }

  function plural(n, word) {
    return n === 1 ? word : word + 's';
  }

  /* ------------------------------------------------------------------------
     Formatting — one consistent format everywhere
     ------------------------------------------------------------------------ */

  function toDate(value) {
    if (value instanceof Date) return Number.isNaN(value.getTime()) ? null : value;
    if (typeof value === 'number') {
      const d = new Date(value);
      return Number.isNaN(d.getTime()) ? null : d;
    }
    if (typeof value !== 'string' || !value.trim()) return null;
    const d = new Date(value);
    return Number.isNaN(d.getTime()) ? null : d;
  }

  function pad2(n) { return String(n).padStart(2, '0'); }

  function fmtClock(date) {
    return pad2(date.getHours()) + ':' + pad2(date.getMinutes()) + ':' + pad2(date.getSeconds());
  }

  function sameLocalDay(a, b) {
    return a.getFullYear() === b.getFullYear() && a.getMonth() === b.getMonth() && a.getDate() === b.getDate();
  }

  // HH:mm:ss for today, "Dec 17, 14:02:05" otherwise.
  function fmtDateTime(value, reference) {
    const d = toDate(value);
    if (!d) return '—';
    const ref = reference instanceof Date ? reference : new Date();
    const clock = fmtClock(d);
    return sameLocalDay(d, ref) ? clock : MONTHS[d.getMonth()] + ' ' + d.getDate() + ', ' + clock;
  }

  // Always a full local date, used for title tooltips.
  function fmtFullDateTime(value) {
    const d = toDate(value);
    if (!d) return '';
    return MONTHS[d.getMonth()] + ' ' + d.getDate() + ', ' + d.getFullYear() + ', ' + fmtClock(d);
  }

  function fmtMs(value) {
    const n = Number(value);
    if (value === null || value === undefined || !Number.isFinite(n)) return '—';
    return Math.round(Math.max(0, n)) + ' ms';
  }

  function fmtInt(value) {
    const n = Number(value);
    if (!Number.isFinite(n)) return '0';
    return new Intl.NumberFormat('en-US').format(Math.round(n));
  }

  function fmtUptime(value) {
    if (value === null || value === undefined) return '—';
    const n = Number(value);
    return Number.isFinite(n) ? n.toFixed(1) + '%' : '—';
  }

  // "15s", "1m 30s", "24h"
  function fmtDuration(seconds) {
    const s = Math.max(1, Math.round(Number(seconds) || 0));
    if (s < 60) return s + 's';
    const h = Math.floor(s / 3600);
    const m = Math.floor((s % 3600) / 60);
    const r = s % 60;
    const parts = [];
    if (h) parts.push(h + 'h');
    if (m) parts.push(m + 'm');
    if (r) parts.push(r + 's');
    return parts.join(' ');
  }

  // Lower-bound span for a failure that extends past the recent-check window.
  function fmtSpan(ms) {
    const s = Math.max(0, Math.floor(ms / 1000));
    if (s < 60) return s + 's';
    const h = Math.floor(s / 3600);
    const m = Math.floor((s % 3600) / 60);
    const r = s % 60;
    if (h < 24) return h ? h + 'h' + (m ? ' ' + m + 'm' : '') : m + 'm' + (r ? ' ' + r + 's' : '');
    const d = Math.floor(h / 24);
    return d + 'd' + (h % 24 ? ' ' + (h % 24) + 'h' : '');
  }

  function fmtBucketRange(start, end, ref) {
    if (sameLocalDay(start, ref)) return fmtClock(start) + '–' + fmtClock(end);
    if (sameLocalDay(start, end)) {
      return MONTHS[start.getMonth()] + ' ' + start.getDate() + ', ' + fmtClock(start) + '–' + fmtClock(end);
    }
    return MONTHS[start.getMonth()] + ' ' + start.getDate() + ', ' + fmtClock(start) + '–' +
      MONTHS[end.getMonth()] + ' ' + end.getDate() + ', ' + fmtClock(end);
  }

  function normalizeStatus(status) {
    return status === 'up' || status === 'down' ? status : 'pending';
  }

  /* ------------------------------------------------------------------------
     API
     ------------------------------------------------------------------------ */

  function fallbackHttpMessage(status) {
    if (status === 400) return 'The server rejected the request. Check the values and try again.';
    if (status === 404) return 'That endpoint was not found. Refresh to see the current list.';
    if (status === 409) return 'That change conflicts with an existing record. Refresh and try again.';
    if (status === 429) return 'Too many requests. Wait a moment, then try again.';
    if (status >= 500) return 'The Pulse server hit an error. Try again.';
    return 'The request failed (HTTP ' + status + '). Try again.';
  }

  async function apiRequest(path, options = {}) {
    const { method = 'GET', body, signal } = options;
    const headers = { Accept: 'application/json' };
    const init = { method, headers, signal, credentials: 'same-origin', cache: 'no-store' };
    if (body !== undefined) {
      headers['Content-Type'] = 'application/json';
      init.body = JSON.stringify(body);
    }

    let res;
    try {
      res = await fetch(path, init);
    } catch (err) {
      if (err && err.name === 'AbortError') throw err;
      const e = new Error('Could not reach the Pulse server. Check that it is running, then try again.');
      e.code = 'network_error';
      throw e;
    }

    if (res.status === 204) return null;

    let text = '';
    try {
      text = await res.text();
    } catch (err) {
      if (err && err.name === 'AbortError') throw err;
    }

    let data = null;
    if (text) {
      try { data = JSON.parse(text); } catch { data = null; }
    }

    if (!res.ok) {
      const apiErr = data && typeof data === 'object' ? data.error : null;
      const message = apiErr && typeof apiErr.message === 'string' && apiErr.message.trim()
        ? apiErr.message.trim()
        : fallbackHttpMessage(res.status);
      const e = new Error(message);
      e.status = res.status;
      e.code = apiErr && typeof apiErr.code === 'string' ? apiErr.code : 'http_error';
      e.fields = apiErr && apiErr.fields && typeof apiErr.fields === 'object' && !Array.isArray(apiErr.fields)
        ? apiErr.fields
        : null;
      throw e;
    }

    if (data === null) throw new Error(UNREADABLE);
    return data;
  }

  function errorMessage(err) {
    if (err && typeof err.message === 'string' && err.message.trim()) return err.message.trim();
    return 'Something went wrong. Try again.';
  }

  function normalizeMonitor(raw) {
    if (!raw || typeof raw !== 'object' || raw.id === null || raw.id === undefined || typeof raw.id === 'object') {
      throw new Error(UNREADABLE);
    }
    return {
      ...raw,
      id: String(raw.id),
      status: normalizeStatus(raw.status),
      recent_checks: Array.isArray(raw.recent_checks) ? raw.recent_checks : [],
    };
  }

  /* ------------------------------------------------------------------------
     Shared-clock strip computation
     ------------------------------------------------------------------------ */

  function computeWindow(generatedAt) {
    let serverNow = Date.parse(generatedAt);
    if (!Number.isFinite(serverNow)) serverNow = Date.now();
    const windowEnd = Math.floor(serverNow / BUCKET_MS) * BUCKET_MS + BUCKET_MS;
    const windowStart = windowEnd - WINDOW_MS;
    return { serverNow, windowStart, windowEnd, nowDate: new Date(serverNow) };
  }

  function computeStrip(checks, ctx) {
    if (!ctx) {
      const cells = [];
      for (let i = 0; i < BUCKET_COUNT; i++) cells.push({ state: 'empty', title: 'No check in this 30s' });
      return { cells, total: 0, up: 0, down: 0 };
    }

    const buckets = [];
    for (let i = 0; i < BUCKET_COUNT; i++) buckets.push({ total: 0, up: 0, down: 0, lastDown: null });

    const list = Array.isArray(checks) ? checks : [];
    for (const c of list) {
      if (!c || typeof c !== 'object') continue;
      const t = Date.parse(c.checked_at);
      if (!Number.isFinite(t)) continue;
      const idx = Math.floor((t - ctx.windowStart) / BUCKET_MS);
      if (idx < 0 || idx >= BUCKET_COUNT) continue;
      const b = buckets[idx];
      if (c.status === 'down') {
        b.down += 1;
        b.total += 1;
        b.lastDown = c;
      } else if (c.status === 'up') {
        b.up += 1;
        b.total += 1;
      }
    }

    let total = 0;
    let up = 0;
    let down = 0;
    const cells = buckets.map((b, i) => {
      total += b.total;
      up += b.up;
      down += b.down;
      let beat = 'empty';
      let desc = 'No check in this 30s';
      if (b.down > 0) {
        beat = 'down';
        const code = b.lastDown ? b.lastDown.status_code : null;
        const tail = code !== null && code !== undefined ? 'last HTTP ' + code : 'last network error';
        desc = b.up + '/' + b.total + ' checks up · ' + tail;
      } else if (b.up > 0) {
        beat = 'up';
        desc = b.up + '/' + b.up + ' checks up';
      }
      const start = new Date(ctx.windowStart + i * BUCKET_MS);
      const end = new Date(start.getTime() + BUCKET_MS);
      return { state: beat, title: fmtBucketRange(start, end, ctx.nowDate) + ' · ' + desc };
    });

    return { cells, total, up, down };
  }

  /* ------------------------------------------------------------------------
     Sorting, filtering, selection
     ------------------------------------------------------------------------ */

  function sortIncidentFirst(list) {
    const rank = { down: 0, pending: 1, up: 2 };
    return list.slice().sort((a, b) => {
      const ra = rank[a.status] ?? 3;
      const rb = rank[b.status] ?? 3;
      if (ra !== rb) return ra - rb;
      const ta = Date.parse(a.created_at);
      const tb = Date.parse(b.created_at);
      const aOk = Number.isFinite(ta);
      const bOk = Number.isFinite(tb);
      if (aOk && bOk && ta !== tb) return ta - tb;
      if (aOk !== bOk) return aOk ? -1 : 1;
      const an = String(a.name || '');
      const bn = String(b.name || '');
      const byName = an.localeCompare(bn);
      if (byName !== 0) return byName;
      return a.id.localeCompare(b.id);
    });
  }

  function getVisibleMonitors() {
    const q = state.query.trim().toLowerCase();
    return sortIncidentFirst(state.monitors).filter((m) => {
      if (state.filter === 'up' && m.status !== 'up') return false;
      if (state.filter === 'down' && m.status !== 'down') return false;
      if (!q) return true;
      const name = typeof m.name === 'string' ? m.name.toLowerCase() : '';
      const url = typeof m.url === 'string' ? m.url.toLowerCase() : '';
      return name.includes(q) || url.includes(q);
    });
  }

  function getMonitor(id) {
    return state.monitors.find((m) => m.id === id) || null;
  }

  function getSelectedMonitor() {
    return state.selectedId ? getMonitor(state.selectedId) : null;
  }

  function reconcileSelection() {
    if (state.selectedId && state.monitors.some((m) => m.id === state.selectedId)) return;
    const sorted = sortIncidentFirst(state.monitors);
    state.selectedId = sorted.length ? sorted[0].id : null;
  }

  function selectMonitor(id) {
    if (state.selectedId === id) return;
    state.selectedId = id;
    for (const [rid, row] of rowEls) {
      if (row.isConnected) row.setAttribute('aria-pressed', String(rid === id));
    }
    state.checks = { monitorId: null, items: [], loading: false, hasLoaded: false, error: null };
    renderInspector();
    fetchSelectedChecks();
  }

  /* ------------------------------------------------------------------------
     Polling — list + stats, then selected checks
     ------------------------------------------------------------------------ */

  function schedulePoll() {
    if (pollTimer) clearTimeout(pollTimer);
    pollTimer = setTimeout(() => {
      pollTimer = null;
      refreshAll('poll');
    }, POLL_MS);
  }

  function setRetryBusy(busy) {
    if (!els.staleRetry) return;
    els.staleRetry.disabled = busy;
    els.staleRetryLabel.textContent = busy ? 'Retrying…' : 'Retry';
  }

  async function refreshAll(reason = 'manual') {
    if (listController) listController.abort();
    if (pollTimer) {
      clearTimeout(pollTimer);
      pollTimer = null;
    }
    const controller = new AbortController();
    listController = controller;
    setRetryBusy(true);

    try {
      const [monitorsPayload, statsPayload] = await Promise.all([
        apiRequest('/api/monitors', { signal: controller.signal }),
        apiRequest('/api/stats', { signal: controller.signal }),
      ]);
      if (controller !== listController) return;
      if (!monitorsPayload || !Array.isArray(monitorsPayload.monitors)) throw new Error(UNREADABLE);
      if (!statsPayload || typeof statsPayload !== 'object' || Array.isArray(statsPayload)) throw new Error(UNREADABLE);

      state.monitors = monitorsPayload.monitors.map(normalizeMonitor);
      state.generatedAt = typeof monitorsPayload.generated_at === 'string' ? monitorsPayload.generated_at : '';
      state.windowCtx = computeWindow(state.generatedAt);
      state.stats = statsPayload;
      state.lastSuccessAt = new Date();
      state.stale = false;
      state.initialError = '';
      state.view = 'ready';

      reconcileSelection();
      renderAll();
      fetchSelectedChecks();
    } catch (err) {
      if (err && err.name === 'AbortError') return;
      if (controller !== listController) return;
      const message = errorMessage(err);
      if (state.view === 'loading') {
        state.view = 'error';
        state.initialError = message;
      } else if (state.view === 'error') {
        state.initialError = message;
      } else {
        state.stale = true;
      }
      renderAll();
    } finally {
      if (controller === listController) {
        listController = null;
        setRetryBusy(false);
        schedulePoll();
      }
    }
  }

  async function fetchSelectedChecks() {
    if (checksController) {
      checksController.abort();
      checksController = null;
    }
    const id = state.selectedId;
    if (!id) {
      state.checks = { monitorId: null, items: [], loading: false, hasLoaded: false, error: null };
      renderInspectorChecks();
      return;
    }

    const prev = state.checks;
    if (prev.monitorId !== id) {
      state.checks = { monitorId: id, items: [], loading: true, hasLoaded: false, error: null };
    } else if (prev.hasLoaded) {
      // Refresh in place: keep rows, avoid flicker.
      state.checks = { monitorId: id, items: prev.items, loading: false, hasLoaded: true, error: null };
    } else {
      state.checks = { monitorId: id, items: [], loading: true, hasLoaded: false, error: null };
    }
    renderInspectorChecks();

    const controller = new AbortController();
    checksController = controller;
    try {
      const payload = await apiRequest('/api/monitors/' + encodeURIComponent(id) + '/checks?limit=' + CHECKS_LIMIT, {
        signal: controller.signal,
      });
      if (controller !== checksController) return;
      if (!payload || !Array.isArray(payload.checks)) throw new Error(UNREADABLE);
      checksController = null;
      state.checks = { monitorId: id, items: payload.checks, loading: false, hasLoaded: true, error: null };
      renderInspectorChecks();
    } catch (err) {
      if (err && err.name === 'AbortError') return;
      if (controller !== checksController) return;
      checksController = null;
      if (state.selectedId !== id) return;
      const keep = state.checks.monitorId === id && state.checks.hasLoaded;
      state.checks = keep
        ? { monitorId: id, items: state.checks.items, loading: false, hasLoaded: true, error: errorMessage(err) }
        : { monitorId: id, items: [], loading: false, hasLoaded: false, error: errorMessage(err) };
      renderInspectorChecks();
    }
  }

  /* ------------------------------------------------------------------------
     Top-level rendering
     ------------------------------------------------------------------------ */

  function renderAll() {
    const loading = state.view === 'loading';
    els.stateLoading.hidden = !loading;
    els.stateError.hidden = state.view !== 'error';
    els.stateReady.hidden = state.view !== 'ready';
    els.dashboard.setAttribute('aria-busy', loading ? 'true' : 'false');

    renderLive();
    renderStaleBanner();

    if (state.view === 'error') {
      els.fatalMessage.textContent = state.initialError || 'Pulse could not load data from the server.';
    }

    if (state.view === 'ready') {
      renderReadout();
      renderStripControls();
      renderStripList();
      renderInspector();
    }
  }

  function renderLive() {
    const offline = state.stale || state.view === 'error';
    els.liveStatus.classList.toggle('is-offline', offline);
    els.liveText.textContent = offline ? 'Offline · retrying every 10s' : 'Live · polling every 10s';
  }

  function renderStaleBanner() {
    const show = state.view === 'ready' && state.stale;
    els.staleBanner.hidden = !show;
    if (show) {
      els.staleTime.textContent = state.lastSuccessAt ? fmtClock(state.lastSuccessAt) : '—';
    }
  }

  /* ------------------------------------------------------------------------
     Readout band
     ------------------------------------------------------------------------ */

  function renderReadout() {
    const s = state.stats || {};
    const total = Number.isFinite(Number(s.total_monitors)) ? Number(s.total_monitors) : 0;
    const up = Number.isFinite(Number(s.up)) ? Number(s.up) : 0;
    const down = Number.isFinite(Number(s.down)) ? Number(s.down) : 0;
    const totalChecks = Number.isFinite(Number(s.total_checks)) ? Number(s.total_checks) : 0;
    const upChecks = Number.isFinite(Number(s.up_checks)) ? Number(s.up_checks) : 0;

    let uptimeFigure = '—';
    let uptimeSub = 'No checks yet';
    if (totalChecks > 0) {
      uptimeFigure = fmtUptime(s.overall_uptime_percent);
      uptimeSub = fmtInt(upChecks) + ' of ' + fmtInt(totalChecks) + ' checks · all time';
    }

    const cells = [
      { label: 'Monitors', figure: fmtInt(total), sub: 'updated' },
      { label: 'Operational', figure: fmtInt(up), sub: 'Passing latest check' },
      { label: 'Failed', figure: fmtInt(down), sub: 'Failing latest check', failed: down > 0 },
      { label: 'Overall uptime', figure: uptimeFigure, sub: uptimeSub },
    ];

    const frag = document.createDocumentFragment();
    for (const item of cells) {
      const cell = h('div', 'readout-cell');
      cell.appendChild(h('p', 'readout-label', item.label));
      cell.appendChild(h('p', 'readout-figure' + (item.failed ? ' is-failed' : ''), item.figure));
      const sub = h('p', 'readout-sub');
      if (item.sub === 'updated') {
        sub.append('Updated ', h('span', 'mono', state.lastSuccessAt ? fmtClock(state.lastSuccessAt) : '—'));
      } else {
        sub.textContent = item.sub;
      }
      cell.appendChild(sub);
      frag.appendChild(cell);
    }
    els.readout.replaceChildren(frag);
  }

  /* ------------------------------------------------------------------------
     Strip controls and list
     ------------------------------------------------------------------------ */

  function announceFilter() {
    const total = state.monitors.length;
    const visible = getVisibleMonitors().length;
    if (total === 0) {
      els.filterStatus.textContent = '';
    } else if (visible === 0) {
      els.filterStatus.textContent = 'No strips match the current filters.';
    } else if (visible === total) {
      els.filterStatus.textContent = 'Showing all ' + total + ' ' + plural(total, 'strip') + '.';
    } else {
      els.filterStatus.textContent = 'Showing ' + visible + ' of ' + total + ' strips.';
    }
  }

  function renderStripControls() {
    let up = 0;
    let down = 0;
    for (const m of state.monitors) {
      if (m.status === 'up') up += 1;
      else if (m.status === 'down') down += 1;
    }
    els.countAll.textContent = fmtInt(state.monitors.length);
    els.countUp.textContent = fmtInt(up);
    els.countDown.textContent = fmtInt(down);

    for (const btn of els.filterBtns) {
      btn.setAttribute('aria-pressed', String(btn.dataset.filter === state.filter));
    }

    if (els.search.value !== state.query) els.search.value = state.query;
    els.searchClear.hidden = state.query === '';
  }

  function buildRow(m) {
    const btn = document.createElement('button');
    btn.type = 'button';
    btn.className = 'strip-row';
    btn.dataset.id = m.id;
    btn.setAttribute('aria-pressed', 'false');

    const label = h('span', 'row-label');
    const name = h('span', 'row-name');
    const url = h('span', 'row-url');
    label.append(name, url);

    const stripWrap = h('span', 'strip-wrap');
    const field = h('span', 'strip-field');
    const rules = h('span', 'strip-rules');
    const strip = h('span', 'strip');
    rules.setAttribute('aria-hidden', 'true');
    strip.setAttribute('aria-hidden', 'true');
    field.append(rules, strip);
    stripWrap.appendChild(field);

    const meta = h('span', 'row-meta');
    const status = h('span', 'row-status');
    const metrics = h('span', 'row-metrics');
    const code = h('span', 'row-code');
    const latency = h('span', 'row-latency');
    metrics.append(code, latency);
    meta.append(status, metrics);

    btn.append(label, stripWrap, meta);

    btn._refs = { name, url, status, rules, strip, code, latency };
    btn.addEventListener('click', () => selectMonitor(btn.dataset.id));
    return btn;
  }

  function buildRowAria(m, statusLabel, strip) {
    const name = typeof m.name === 'string' && m.name ? m.name : 'Untitled endpoint';
    let codeText;
    if (m.last_status_code !== null && m.last_status_code !== undefined) codeText = 'HTTP ' + m.last_status_code;
    else codeText = m.status === 'pending' ? 'no checks yet' : 'no HTTP response';
    const latencyText = m.last_latency_ms !== null && m.last_latency_ms !== undefined
      ? fmtMs(m.last_latency_ms)
      : 'no latency';
    let windowText;
    if (strip.total === 0) {
      windowText = 'no checks in the last 15 minutes';
    } else if (strip.down > 0) {
      windowText = strip.down + ' down out of ' + strip.total + ' ' + plural(strip.total, 'check') + ' in the last 15 minutes';
    } else {
      windowText = strip.total + ' ' + plural(strip.total, 'check') + ' in the last 15 minutes, none down';
    }
    return name + ', ' + statusLabel + ', ' + codeText + ', ' + latencyText + ', ' + windowText;
  }

  function updateRow(row, m, ctx, animateBeats) {
    const strip = computeStrip(m.recent_checks, ctx);
    const windowEnd = ctx ? ctx.windowEnd : 0;
    const sig = JSON.stringify([
      m.name, m.url, m.status, m.last_status_code, m.last_latency_ms, windowEnd,
      strip.cells.map((c) => c.state + '|' + c.title),
    ]);
    if (row.dataset.sig === sig) return;

    const refs = row._refs;
    const nameText = typeof m.name === 'string' && m.name ? m.name : 'Untitled endpoint';
    const urlText = typeof m.url === 'string' ? m.url : '';
    refs.name.textContent = nameText;
    refs.name.title = nameText;
    refs.url.textContent = urlText;
    refs.url.title = urlText;

    const status = m.status;
    const statusLabel = STATUS_LABEL[status] || 'PENDING';
    refs.status.className = 'row-status row-status--' + status;
    refs.status.replaceChildren(icon(STATUS_ICON[status] || 'pending'), h('span', 'row-status-label', statusLabel));

    refs.code.textContent = m.last_status_code !== null && m.last_status_code !== undefined
      ? 'HTTP ' + m.last_status_code
      : '—';
    refs.latency.textContent = m.last_latency_ms !== null && m.last_latency_ms !== undefined
      ? fmtMs(m.last_latency_ms)
      : '—';

    const prevStates = row._beatStates;
    const prevWindowStart = row._windowStart;
    const moved = prevWindowStart !== undefined && ctx && prevWindowStart !== ctx.windowStart;

    const rulesFrag = document.createDocumentFragment();
    for (let i = 0; i < BUCKET_COUNT; i++) {
      const r = document.createElement('span');
      if (i === 10 || i === 20) r.className = 'rule';
      rulesFrag.appendChild(r);
    }

    const stripFrag = document.createDocumentFragment();
    const states = [];
    for (let i = 0; i < BUCKET_COUNT; i++) {
      const cell = strip.cells[i];
      states.push(cell.state);
      let cls = 'beat beat-' + cell.state;
      if (animateBeats && prevStates) {
        const wasEmpty = prevStates[i] === 'empty';
        const isRightEdge = i === BUCKET_COUNT - 1;
        if (cell.state !== 'empty' && (wasEmpty || (moved && isRightEdge))) cls += ' beat-enter';
      }
      const node = h('span', cls);
      node.title = cell.title;
      stripFrag.appendChild(node);
    }

    refs.rules.replaceChildren(rulesFrag);
    refs.strip.replaceChildren(stripFrag);
    row._beatStates = states;
    row._windowStart = ctx ? ctx.windowStart : 0;
    row.dataset.sig = sig;
    row.setAttribute('aria-label', buildRowAria(m, statusLabel, strip));
  }

  function showStripMode(mode) {
    if (stripMode === mode) return;
    stripMode = mode;
    rowEls = new Map();
    els.stripRows.replaceChildren();

    if (mode === 'list') {
      els.stripRuler.hidden = false;
      els.stripRows.hidden = false;
      els.stripState.hidden = true;
      els.stripState.replaceChildren();
      return;
    }

    els.stripRuler.hidden = true;
    els.stripRows.hidden = true;
    els.stripState.hidden = false;

    const box = h('div', 'strip-state');
    if (mode === 'empty') {
      const strip = h('div', 'empty-strip');
      strip.setAttribute('aria-hidden', 'true');
      for (let i = 0; i < BUCKET_COUNT; i++) strip.appendChild(h('span', 'beat beat-empty'));
      box.appendChild(strip);
      box.appendChild(h('p', 'empty-title', 'No endpoints yet'));
      box.appendChild(h('p', 'empty-copy', 'Add an endpoint to start recording its rhythm strip.'));
      const btn = h('button', 'btn btn-primary');
      btn.type = 'button';
      btn.append(icon('plus'), document.createTextNode('Add endpoint'));
      btn.addEventListener('click', () => openEndpointDialog('add'));
      box.appendChild(btn);
    } else {
      box.appendChild(h('p', 'state-title', 'No endpoints match your filters'));
      box.appendChild(h('p', 'state-copy', 'Try a different name, URL, or status.'));
      const btn = h('button', 'btn btn-secondary', 'Clear filters');
      btn.type = 'button';
      btn.addEventListener('click', () => clearFilters());
      box.appendChild(btn);
    }
    els.stripState.replaceChildren(box);
  }

  function renderStripList() {
    if (state.monitors.length === 0) {
      showStripMode('empty');
      return;
    }
    const visible = getVisibleMonitors();
    if (visible.length === 0) {
      showStripMode('noresults');
      return;
    }

    showStripMode('list');
    const ctx = state.windowCtx;
    const animateEntrance = state.hasRenderedList;
    const desiredIds = visible.map((m) => m.id);
    const toAnimate = [];

    for (const m of visible) {
      let row = rowEls.get(m.id);
      const isNewMonitor = !seenMonitorIds.has(m.id);
      if (!row) {
        row = buildRow(m);
        rowEls.set(m.id, row);
        els.stripRows.appendChild(row);
        updateRow(row, m, ctx, false);
        if (animateEntrance && isNewMonitor) toAnimate.push(row);
      } else {
        updateRow(row, m, ctx, true);
      }
      seenMonitorIds.add(m.id);
      row.setAttribute('aria-pressed', String(m.id === state.selectedId));
    }

    for (const [id, row] of Array.from(rowEls)) {
      if (!desiredIds.includes(id)) {
        row.remove();
        rowEls.delete(id);
      }
    }

    const current = Array.from(els.stripRows.children).map((n) => n.dataset.id);
    const needsReorder = current.length !== desiredIds.length || current.some((id, i) => id !== desiredIds[i]);
    if (needsReorder) {
      const active = document.activeElement;
      const hadFocus = active && active.classList && active.classList.contains('strip-row') && els.stripRows.contains(active);
      for (const id of desiredIds) els.stripRows.appendChild(rowEls.get(id));
      if (hadFocus) active.focus({ preventScroll: true });
    }

    // New monitors enter once, after they sit in their final row position.
    for (const row of toAnimate) {
      row.classList.add('strip-row--enter');
      const clear = () => row.classList.remove('strip-row--enter');
      row.addEventListener('animationend', clear, { once: true });
      setTimeout(clear, 400);
    }

    state.hasRenderedList = true;
  }

  /* ------------------------------------------------------------------------
     Inspector
     ------------------------------------------------------------------------ */

  function renderStatusNote(m, status) {
    const note = els.inspStatusNote;
    note.replaceChildren();
    if (status === 'pending') {
      note.textContent = 'Waiting for first check';
      return;
    }
    if (status === 'up') {
      note.textContent = 'Latest check passed';
      return;
    }

    const recent = Array.isArray(m.recent_checks) ? m.recent_checks : [];
    let firstDownIdx = -1;
    for (let i = recent.length - 1; i >= 0; i--) {
      if (recent[i] && recent[i].status === 'down') firstDownIdx = i;
      else break;
    }
    if (firstDownIdx === -1) {
      note.textContent = 'Latest check failed';
      return;
    }
    const firstDown = recent[firstDownIdx];
    const start = toDate(firstDown.checked_at);
    if (!start) {
      note.textContent = 'Latest check failed';
      return;
    }
    const total = Number.isFinite(Number(m.checks_total)) ? Number(m.checks_total) : recent.length;
    const olderChecksExist = firstDownIdx === 0 && total > recent.length;
    if (olderChecksExist) {
      const now = state.windowCtx ? state.windowCtx.serverNow : Date.now();
      note.append('Down for at least ', h('span', 'mono', fmtSpan(now - start.getTime())));
    } else {
      note.append('Down since ', h('span', 'mono', fmtDateTime(firstDown.checked_at)));
    }
  }

  function renderInspector() {
    const m = getSelectedMonitor();
    if (!m) {
      els.inspEmpty.hidden = false;
      els.inspBody.hidden = true;
      els.inspector.classList.remove('is-down');
      return;
    }

    els.inspEmpty.hidden = true;
    els.inspBody.hidden = false;

    const status = m.status;
    els.inspector.classList.toggle('is-down', status === 'down');

    const nameText = typeof m.name === 'string' && m.name ? m.name : 'Untitled endpoint';
    els.inspName.textContent = nameText;
    els.inspUrl.textContent = typeof m.url === 'string' ? m.url : '';
    els.inspUrl.title = typeof m.url === 'string' ? m.url : '';

    els.inspStatus.className = 'insp-status insp-status--' + status;
    setIcon(els.inspGlyph.querySelector('svg'), STATUS_ICON[status]);
    els.inspStatusText.textContent = STATUS_LABEL[status];
    renderStatusNote(m, status);

    const lastError = typeof m.last_error === 'string' ? m.last_error.trim() : '';
    els.inspError.hidden = !lastError;
    els.inspErrorText.textContent = lastError;

    const checksTotal = Number.isFinite(Number(m.checks_total)) ? Number(m.checks_total) : 0;
    els.inspUptime.textContent = checksTotal > 0 ? fmtUptime(m.uptime_percent) : '—';
    els.inspUptimeSub.textContent = checksTotal > 0
      ? fmtInt(m.checks_up) + ' of ' + fmtInt(checksTotal) + ' checks'
      : 'No checks yet';
    els.inspInterval.textContent = 'Every ' + fmtDuration(m.interval_seconds);
    els.inspLastChecked.textContent = m.last_checked_at ? fmtDateTime(m.last_checked_at) : 'Never';
    if (m.last_checked_at) els.inspLastChecked.title = fmtFullDateTime(m.last_checked_at);
    else els.inspLastChecked.removeAttribute('title');
    els.inspLastCode.textContent = m.last_status_code !== null && m.last_status_code !== undefined
      ? String(m.last_status_code)
      : '—';
    els.inspLastLatency.textContent = m.last_latency_ms !== null && m.last_latency_ms !== undefined
      ? fmtMs(m.last_latency_ms)
      : '—';

    renderInspectorChecks();
  }

  function renderInspectorChecks() {
    const id = state.selectedId;
    const c = state.checks;
    const same = !!id && c.monitorId === id;
    const hasLoaded = same && c.hasLoaded;
    const loading = !same || (c.loading && !c.hasLoaded);
    const err = same ? c.error : null;
    const items = hasLoaded && Array.isArray(c.items) ? c.items : [];

    els.checksLoading.hidden = !loading;
    els.checksError.hidden = !err;
    if (err) els.checksErrorText.textContent = err;
    els.checksWaiting.hidden = true;
    els.checksTableWrap.hidden = true;

    if (loading) return;

    if (hasLoaded && items.length === 0) {
      els.checksWaiting.hidden = false;
      lastChecksSig = '';
      els.checksBody.replaceChildren();
      return;
    }

    if (hasLoaded && items.length > 0) {
      const sig = items.map((k) => [
        k && k.id, k && k.checked_at, k && k.status, k && k.status_code, k && k.latency_ms, k && k.error,
      ].join(':')).join('|');
      if (sig !== lastChecksSig) {
        buildCheckRows(items);
        lastChecksSig = sig;
      }
      els.checksTableWrap.hidden = false;
    }
  }

  function buildCheckRows(items) {
    const frag = document.createDocumentFragment();
    for (const k of items) {
      if (!k || typeof k !== 'object') continue;
      const status = k.status === 'down' ? 'down' : 'up';
      const errText = typeof k.error === 'string' ? k.error.trim() : '';
      const tr = document.createElement('tr');
      tr.className = 'check-row check-row--' + status + (errText ? ' check-row--has-error' : '');

      const tdTime = h('td', 'check-time', fmtDateTime(k.checked_at));
      tdTime.title = fmtFullDateTime(k.checked_at);

      const tdResult = h('td', 'check-cell-result');
      const result = h('span', 'check-result check-result--' + status);
      result.append(icon(status === 'up' ? 'check' : 'down'), document.createTextNode(status === 'up' ? 'Up' : 'Down'));
      tdResult.appendChild(result);

      const tdCode = h('td', 'check-code', k.status_code !== null && k.status_code !== undefined ? String(k.status_code) : '—');
      const tdLatency = h('td', 'check-latency num', fmtMs(k.latency_ms));
      tr.append(tdTime, tdResult, tdCode, tdLatency);
      frag.appendChild(tr);

      if (errText) {
        const er = document.createElement('tr');
        er.className = 'check-error-row';
        const td = h('td', 'check-error-cell', errText);
        td.colSpan = 4;
        er.appendChild(td);
        frag.appendChild(er);
      }
    }
    els.checksBody.replaceChildren(frag);
  }

  /* ------------------------------------------------------------------------
     Toasts
     ------------------------------------------------------------------------ */

  function showToast(message) {
    if (toastTimer) {
      clearTimeout(toastTimer);
      toastTimer = null;
    }
    const toast = h('div', 'toast');
    toast.append(icon('check'), h('span', 'toast-text', message));
    els.toastRegion.replaceChildren(toast);
    toastTimer = setTimeout(() => {
      toastTimer = null;
      toast.classList.add('is-leaving');
      setTimeout(() => { if (toast.isConnected) toast.remove(); }, 200);
    }, TOAST_MS);
  }

  /* ------------------------------------------------------------------------
     Dialogs — open/close plumbing
     ------------------------------------------------------------------------ */

  function syncDialogOpenClass() {
    document.documentElement.classList.toggle('dialog-open', els.endpointDialog.open || els.deleteDialog.open);
  }

  function openDialog(dialog) {
    if (dialog.open) return;
    dialog.showModal();
    syncDialogOpenClass();
  }

  function closeDialog(dialog) {
    if (!dialog.open) return;
    dialog.close();
  }

  function wireDialogDismiss(dialog, isBusy) {
    let downOnBackdrop = false;
    dialog.addEventListener('pointerdown', (event) => {
      downOnBackdrop = event.target === dialog;
    });
    dialog.addEventListener('click', (event) => {
      if (event.target === dialog && downOnBackdrop && !isBusy()) closeDialog(dialog);
      downOnBackdrop = false;
    });
    dialog.addEventListener('keydown', (event) => {
      if (event.key === 'Escape' && isBusy()) {
        event.preventDefault();
        event.stopPropagation();
      }
    }, true);
    dialog.addEventListener('cancel', (event) => {
      if (isBusy()) event.preventDefault();
    });
    dialog.addEventListener('close', syncDialogOpenClass);
  }

  /* ------------------------------------------------------------------------
     Add / Edit endpoint dialog
     ------------------------------------------------------------------------ */

  function fieldPairs() {
    return [
      { key: 'name', input: els.nameInput, error: els.nameError },
      { key: 'url', input: els.urlInput, error: els.urlError },
      { key: 'interval_seconds', input: els.intervalInput, error: els.intervalError },
    ];
  }

  function clearEndpointErrors() {
    els.endpointAlert.hidden = true;
    els.endpointAlertText.textContent = '';
    for (const { input, error } of fieldPairs()) {
      input.removeAttribute('aria-invalid');
      error.hidden = true;
      error.textContent = '';
    }
  }

  function showFieldErrors(errors) {
    for (const { key, input, error } of fieldPairs()) {
      const message = typeof errors[key] === 'string' ? errors[key].trim() : '';
      if (message) {
        input.setAttribute('aria-invalid', 'true');
        error.textContent = message;
        error.hidden = false;
      } else {
        input.removeAttribute('aria-invalid');
        error.hidden = true;
        error.textContent = '';
      }
    }
  }

  function focusFirstInvalid(errors) {
    for (const { key, input } of fieldPairs()) {
      if (typeof errors[key] === 'string' && errors[key].trim()) {
        input.focus();
        return true;
      }
    }
    return false;
  }

  function updateEndpointSubmitLabel() {
    if (endpointMode === 'edit') {
      els.endpointSubmit.textContent = endpointBusy ? 'Saving…' : 'Save changes';
    } else {
      els.endpointSubmit.textContent = endpointBusy ? 'Adding…' : 'Add endpoint';
    }
  }

  function setEndpointBusy(busy) {
    endpointBusy = busy;
    els.endpointSubmit.disabled = busy;
    els.endpointCancel.disabled = busy;
    els.endpointClose.disabled = busy;
    els.endpointForm.setAttribute('aria-busy', busy ? 'true' : 'false');
    updateEndpointSubmitLabel();
  }

  function openEndpointDialog(mode, monitor) {
    endpointMode = mode === 'edit' ? 'edit' : 'add';
    endpointEditingId = endpointMode === 'edit' && monitor ? monitor.id : null;

    els.endpointForm.reset();
    clearEndpointErrors();

    els.endpointTitle.textContent = endpointMode === 'edit' ? 'Edit endpoint' : 'Add endpoint';
    els.nameInput.value = endpointMode === 'edit' && monitor ? String(monitor.name || '') : '';
    els.urlInput.value = endpointMode === 'edit' && monitor ? String(monitor.url || '') : '';
    els.intervalInput.value = endpointMode === 'edit' && monitor
      ? String(monitor.interval_seconds ?? DEFAULT_INTERVAL)
      : String(DEFAULT_INTERVAL);

    setEndpointBusy(false);
    openDialog(els.endpointDialog);
    els.nameInput.focus();
  }

  function isValidHttpUrl(value) {
    if (/\s/.test(value)) return false;
    try {
      const u = new URL(value);
      if (u.protocol !== 'http:' && u.protocol !== 'https:') return false;
      return Boolean(u.hostname);
    } catch {
      return false;
    }
  }

  function validateEndpointForm() {
    const errors = {};
    const name = els.nameInput.value.trim();
    if (!name) errors.name = 'Enter a name.';
    else if (name.length > 80) errors.name = 'Keep the name to 80 characters or fewer.';

    const url = els.urlInput.value.trim();
    if (!url) errors.url = 'Enter the endpoint URL.';
    else if (!isValidHttpUrl(url)) errors.url = 'Enter a full URL starting with http:// or https://.';

    const rawInterval = els.intervalInput.value.trim();
    const intervalNumber = Number(rawInterval);
    if (!rawInterval) {
      errors.interval_seconds = 'Enter the check interval in seconds.';
    } else if (!/^\d+$/.test(rawInterval) || !Number.isFinite(intervalNumber) || intervalNumber < 5 || intervalNumber > 86400) {
      errors.interval_seconds = 'Enter a whole number between 5 and 86400.';
    }

    return {
      errors,
      payload: { name, url, interval_seconds: intervalNumber },
    };
  }

  function extractFieldErrors(fields) {
    const out = {};
    if (!fields || typeof fields !== 'object') return out;
    for (const key of FIELD_KEYS) {
      const val = fields[key];
      if (typeof val === 'string' && val.trim()) out[key] = val.trim();
      else if (Array.isArray(val)) {
        const joined = val.filter((v) => typeof v === 'string' && v.trim()).map((v) => v.trim()).join(' ');
        if (joined) out[key] = joined;
      }
    }
    return out;
  }

  async function submitEndpointForm(event) {
    event.preventDefault();
    if (endpointBusy) return;

    clearEndpointErrors();
    const { errors, payload } = validateEndpointForm();
    if (Object.keys(errors).length > 0) {
      showFieldErrors(errors);
      focusFirstInvalid(errors);
      return;
    }

    setEndpointBusy(true);
    const editing = endpointMode === 'edit' && endpointEditingId;
    try {
      const saved = editing
        ? await apiRequest('/api/monitors/' + encodeURIComponent(endpointEditingId), { method: 'PUT', body: payload })
        : await apiRequest('/api/monitors', { method: 'POST', body: payload });
      const monitor = normalizeMonitor(saved);

      closeDialog(els.endpointDialog);
      setEndpointBusy(false);

      applyMonitorUpsert(monitor);
      state.selectedId = monitor.id;
      showToast(editing ? 'Changes saved' : 'Endpoint added');
      afterMutation();
    } catch (err) {
      setEndpointBusy(false);
      els.endpointAlertText.textContent = errorMessage(err);
      els.endpointAlert.hidden = false;
      const fieldErrors = extractFieldErrors(err && err.fields);
      showFieldErrors(fieldErrors);
      if (!focusFirstInvalid(fieldErrors)) {
        try { els.endpointAlert.focus({ preventScroll: true }); } catch { /* ignore */ }
      }
    }
  }

  function applyMonitorUpsert(monitor) {
    const idx = state.monitors.findIndex((m) => m.id === monitor.id);
    if (idx >= 0) state.monitors[idx] = monitor;
    else state.monitors.push(monitor);
  }

  /* ------------------------------------------------------------------------
     Delete confirmation dialog
     ------------------------------------------------------------------------ */

  function setDeleteBusy(busy) {
    deleteBusy = busy;
    els.deleteConfirm.disabled = busy;
    els.deleteCancel.disabled = busy;
    els.deleteClose.disabled = busy;
    els.deleteConfirm.textContent = busy ? 'Deleting…' : 'Delete endpoint';
    els.deleteDialog.setAttribute('aria-busy', busy ? 'true' : 'false');
  }

  function openDeleteDialog(monitor) {
    if (!monitor) return;
    deleteTargetId = monitor.id;
    els.deleteName.textContent = monitor.name || 'Untitled endpoint';
    els.deleteAlert.hidden = true;
    els.deleteAlertText.textContent = '';
    setDeleteBusy(false);
    openDialog(els.deleteDialog);
    els.deleteCancel.focus();
  }

  function computeNextSelectionAfterDelete(deletedId) {
    const visible = getVisibleMonitors();
    const idx = visible.findIndex((m) => m.id === deletedId);
    if (idx >= 0) {
      if (visible[idx + 1]) return visible[idx + 1].id;
      if (visible[idx - 1]) return visible[idx - 1].id;
    }
    const rest = sortIncidentFirst(state.monitors).filter((m) => m.id !== deletedId);
    return rest.length ? rest[0].id : null;
  }

  async function confirmDelete() {
    if (deleteBusy || !deleteTargetId) return;
    const id = deleteTargetId;
    const nextId = computeNextSelectionAfterDelete(id);
    setDeleteBusy(true);
    els.deleteAlert.hidden = true;
    els.deleteAlertText.textContent = '';

    try {
      await apiRequest('/api/monitors/' + encodeURIComponent(id), { method: 'DELETE' });
      closeDialog(els.deleteDialog);
      setDeleteBusy(false);
      deleteTargetId = null;

      const wasSelected = state.selectedId === id;
      state.monitors = state.monitors.filter((m) => m.id !== id);
      if (wasSelected) state.selectedId = nextId;
      reconcileSelection();
      if (state.checks.monitorId !== state.selectedId) {
        state.checks = { monitorId: null, items: [], loading: false, hasLoaded: false, error: null };
      }
      showToast('Endpoint deleted');
      afterMutation();
    } catch (err) {
      setDeleteBusy(false);
      els.deleteAlertText.textContent = errorMessage(err);
      els.deleteAlert.hidden = false;
      try { els.deleteAlert.focus({ preventScroll: true }); } catch { /* ignore */ }
    }
  }

  /* ------------------------------------------------------------------------
     After add / edit / delete
     ------------------------------------------------------------------------ */

  function afterMutation() {
    reconcileSelection();
    renderAll();
    fetchSelectedChecks();
    refreshAll('mutation');
  }

  /* ------------------------------------------------------------------------
     Search and filters
     ------------------------------------------------------------------------ */

  function clearFilters() {
    state.filter = 'all';
    state.query = '';
    renderStripControls();
    renderStripList();
    announceFilter();
    els.search.focus();
  }

  function wireFilters() {
    for (const btn of els.filterBtns) {
      btn.addEventListener('click', () => {
        const f = btn.dataset.filter;
        if (f !== 'all' && f !== 'up' && f !== 'down') return;
        if (state.filter === f) return;
        state.filter = f;
        renderStripControls();
        renderStripList();
        announceFilter();
      });
    }

    els.search.addEventListener('input', () => {
      state.query = els.search.value;
      els.searchClear.hidden = state.query === '';
      renderStripList();
      announceFilter();
    });

    els.search.addEventListener('keydown', (event) => {
      if (event.key === 'Escape' && state.query) {
        event.preventDefault();
        state.query = '';
        els.search.value = '';
        els.searchClear.hidden = true;
        renderStripList();
        announceFilter();
      }
    });

    els.searchClear.addEventListener('click', () => {
      state.query = '';
      els.search.value = '';
      els.searchClear.hidden = true;
      renderStripList();
      announceFilter();
      els.search.focus();
    });
  }

  /* ------------------------------------------------------------------------
     Wiring and boot
     ------------------------------------------------------------------------ */

  function cacheEls() {
    els.liveStatus = document.getElementById('live-status');
    els.liveText = document.getElementById('live-text');
    els.staleBanner = document.getElementById('stale-banner');
    els.staleTime = document.getElementById('stale-time');
    els.staleRetry = document.getElementById('stale-retry');
    els.staleRetryLabel = document.getElementById('stale-retry-label');
    els.dashboard = document.getElementById('dashboard');
    els.stateLoading = document.getElementById('state-loading');
    els.stateError = document.getElementById('state-error');
    els.stateReady = document.getElementById('state-ready');
    els.fatalMessage = document.getElementById('fatal-message');
    els.fatalRetry = document.getElementById('fatal-retry');
    els.readout = document.getElementById('readout-section');

    els.segBtns = Array.from(document.querySelectorAll('.seg-btn'));
    els.filterBtns = Array.from(document.querySelectorAll('.seg-btn[data-filter]'));
    els.countAll = document.getElementById('count-all');
    els.countUp = document.getElementById('count-up');
    els.countDown = document.getElementById('count-down');
    els.search = document.getElementById('strip-search');
    els.searchClear = document.getElementById('search-clear');
    els.filterStatus = document.getElementById('filter-status');
    els.stripRuler = document.getElementById('strip-ruler');
    els.stripRows = document.getElementById('strip-rows');
    els.stripState = document.getElementById('strip-state');

    els.inspector = document.getElementById('inspector');
    els.inspEmpty = document.getElementById('insp-empty');
    els.inspBody = document.getElementById('insp-body');
    els.inspName = document.getElementById('insp-name');
    els.inspUrl = document.getElementById('insp-url');
    els.inspStatus = document.getElementById('insp-status');
    els.inspGlyph = document.getElementById('insp-glyph');
    els.inspStatusText = document.getElementById('insp-status-text');
    els.inspStatusNote = document.getElementById('insp-status-note');
    els.inspError = document.getElementById('insp-error');
    els.inspErrorText = document.getElementById('insp-error-text');
    els.inspUptime = document.getElementById('insp-uptime');
    els.inspUptimeSub = document.getElementById('insp-uptime-sub');
    els.inspInterval = document.getElementById('insp-interval');
    els.inspLastChecked = document.getElementById('insp-last-checked');
    els.inspLastCode = document.getElementById('insp-last-code');
    els.inspLastLatency = document.getElementById('insp-last-latency');

    els.checksLoading = document.getElementById('checks-loading');
    els.checksError = document.getElementById('checks-error');
    els.checksErrorText = document.getElementById('checks-error-text');
    els.checksRetry = document.getElementById('checks-retry');
    els.checksWaiting = document.getElementById('checks-waiting');
    els.checksTableWrap = document.getElementById('checks-table-wrap');
    els.checksBody = document.getElementById('checks-body');

    els.editEndpoint = document.getElementById('edit-endpoint');
    els.deleteEndpoint = document.getElementById('delete-endpoint');

    els.toastRegion = document.getElementById('toast-region');

    els.endpointDialog = document.getElementById('endpoint-dialog');
    els.endpointTitle = document.getElementById('endpoint-dialog-title');
    els.endpointForm = document.getElementById('endpoint-form');
    els.endpointClose = document.getElementById('endpoint-close');
    els.endpointAlert = document.getElementById('endpoint-alert');
    els.endpointAlertText = document.getElementById('endpoint-alert-text');
    els.nameInput = document.getElementById('endpoint-name');
    els.nameError = document.getElementById('endpoint-name-error');
    els.urlInput = document.getElementById('endpoint-url');
    els.urlError = document.getElementById('endpoint-url-error');
    els.intervalInput = document.getElementById('endpoint-interval');
    els.intervalError = document.getElementById('endpoint-interval-error');
    els.endpointCancel = document.getElementById('endpoint-cancel');
    els.endpointSubmit = document.getElementById('endpoint-submit');

    els.deleteDialog = document.getElementById('delete-dialog');
    els.deleteClose = document.getElementById('delete-close');
    els.deleteAlert = document.getElementById('delete-alert');
    els.deleteAlertText = document.getElementById('delete-alert-text');
    els.deleteName = document.getElementById('delete-name');
    els.deleteCancel = document.getElementById('delete-cancel');
    els.deleteConfirm = document.getElementById('delete-confirm');
  }

  function wireEvents() {
    document.getElementById('add-endpoint-top').addEventListener('click', () => openEndpointDialog('add'));

    els.editEndpoint.addEventListener('click', () => {
      const m = getSelectedMonitor();
      if (m) openEndpointDialog('edit', m);
    });

    els.deleteEndpoint.addEventListener('click', () => {
      const m = getSelectedMonitor();
      if (m) openDeleteDialog(m);
    });

    els.checksRetry.addEventListener('click', () => fetchSelectedChecks());
    els.staleRetry.addEventListener('click', () => refreshAll('manual'));

    els.fatalRetry.addEventListener('click', () => {
      state.view = 'loading';
      state.initialError = '';
      renderAll();
      refreshAll('retry');
    });

    wireFilters();

    els.endpointForm.addEventListener('submit', submitEndpointForm);
    els.endpointCancel.addEventListener('click', () => { if (!endpointBusy) closeDialog(els.endpointDialog); });
    els.endpointClose.addEventListener('click', () => { if (!endpointBusy) closeDialog(els.endpointDialog); });
    wireDialogDismiss(els.endpointDialog, () => endpointBusy);

    els.deleteCancel.addEventListener('click', () => { if (!deleteBusy) closeDialog(els.deleteDialog); });
    els.deleteClose.addEventListener('click', () => { if (!deleteBusy) closeDialog(els.deleteDialog); });
    els.deleteConfirm.addEventListener('click', confirmDelete);
    wireDialogDismiss(els.deleteDialog, () => deleteBusy);

    document.addEventListener('visibilitychange', () => {
      if (document.visibilityState === 'visible') refreshAll('visible');
    });

    window.addEventListener('online', () => refreshAll('online'));
  }

  function init() {
    cacheEls();
    wireEvents();
    renderAll();
    refreshAll('initial');
  }

  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', init);
  else init();
})();
