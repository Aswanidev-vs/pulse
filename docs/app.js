/* Pulse landing page — vanilla ES2022, no dependencies. */
(() => {
  'use strict';

  const SVG_NS = 'http://www.w3.org/2000/svg';
  const $ = (selector, root = document) => root.querySelector(selector);
  const $$ = (selector, root = document) => Array.from(root.querySelectorAll(selector));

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

  /* ------------------------------------------------------------------------
     Copy buttons
     ------------------------------------------------------------------------ */

  async function copyText(text) {
    try {
      if (navigator.clipboard && window.isSecureContext) {
        await navigator.clipboard.writeText(text);
        return true;
      }
    } catch (err) {
      /* fall through to the legacy path */
    }

    try {
      const area = document.createElement('textarea');
      area.value = text;
      area.setAttribute('readonly', '');
      area.style.position = 'fixed';
      area.style.top = '-1000px';
      area.style.opacity = '0';
      document.body.appendChild(area);
      area.select();
      const ok = document.execCommand('copy');
      area.remove();
      return ok;
    } catch (err) {
      return false;
    }
  }

  function flashCopy(button, ok) {
    const label = $('.copy-label', button);
    const use = $('use', button);
    if (!label) return;

    if (!button.dataset.defaultLabel) button.dataset.defaultLabel = label.textContent;
    if (button._copyTimer) clearTimeout(button._copyTimer);

    button.classList.toggle('is-copied', ok);
    button.classList.toggle('is-copy-error', !ok);
    label.textContent = ok ? 'Copied' : 'Try again';
    if (use) use.setAttribute('href', ok ? '#i-check' : '#i-x');

    button._copyTimer = setTimeout(() => {
      button.classList.remove('is-copied', 'is-copy-error');
      label.textContent = button.dataset.defaultLabel;
      if (use) use.setAttribute('href', '#i-copy');
      button._copyTimer = null;
    }, 2000);
  }

  function wireCopyButtons() {
    $$('.copy-btn').forEach((button) => {
      button.addEventListener('click', async () => {
        const target = document.getElementById(button.getAttribute('data-copy-target') || '');
        if (!target) return;
        const ok = await copyText(target.textContent.trim());
        flashCopy(button, ok);
      });
    });
  }

  /* ------------------------------------------------------------------------
     Mobile navigation
     ------------------------------------------------------------------------ */

  function wireNav() {
    const header = $('.site-header');
    const toggle = $('#nav-toggle');
    const nav = $('#site-nav');
    const label = $('#nav-toggle-label');
    if (!header || !toggle || !nav) return;

    const setOpen = (open) => {
      header.classList.toggle('nav-open', open);
      toggle.setAttribute('aria-expanded', String(open));
      if (label) label.textContent = open ? 'Close' : 'Menu';
    };

    toggle.addEventListener('click', () => {
      setOpen(!header.classList.contains('nav-open'));
    });

    nav.addEventListener('click', (event) => {
      if (event.target.closest('a')) setOpen(false);
    });

    document.addEventListener('keydown', (event) => {
      if (event.key === 'Escape' && header.classList.contains('nav-open')) {
        setOpen(false);
        toggle.focus();
      }
    });

    document.addEventListener('click', (event) => {
      if (header.classList.contains('nav-open') && !header.contains(event.target)) setOpen(false);
    });

    const desktop = window.matchMedia('(min-width: 1024px)');
    const onChange = (event) => {
      if (event.matches) setOpen(false);
    };
    if (desktop.addEventListener) desktop.addEventListener('change', onChange);
    else if (desktop.addListener) desktop.addListener(onChange);
  }

  /* ------------------------------------------------------------------------
     Runbook tabs
     ------------------------------------------------------------------------ */

  function wireTabs() {
    $$('[data-tabs]').forEach((root) => {
      const tabs = $$('[role="tab"]', root);
      const panels = $$('[role="tabpanel"]', root);
      if (!tabs.length || !panels.length) return;

      const activate = (index, moveFocus) => {
        tabs.forEach((tab, i) => {
          const selected = i === index;
          tab.setAttribute('aria-selected', String(selected));
          tab.tabIndex = selected ? 0 : -1;
          const panel = document.getElementById(tab.getAttribute('aria-controls') || '');
          if (panel) panel.hidden = !selected;
        });
        if (moveFocus) tabs[index].focus();
      };

      tabs.forEach((tab, i) => {
        tab.addEventListener('click', () => activate(i, false));
        tab.addEventListener('keydown', (event) => {
          let next = null;
          if (event.key === 'ArrowRight') next = (i + 1) % tabs.length;
          else if (event.key === 'ArrowLeft') next = (i - 1 + tabs.length) % tabs.length;
          else if (event.key === 'Home') next = 0;
          else if (event.key === 'End') next = tabs.length - 1;
          if (next === null) return;
          event.preventDefault();
          activate(next, true);
        });
      });

      // Initial state: first tab selected, other panels hidden.
      activate(0, false);
    });
  }

  /* ------------------------------------------------------------------------
     Specimen recorder — an honest worked example
     All readings below are sample data, labelled in the UI. The interaction
     mirrors the dashboard: 30 half-minute beats on one clock, incidents first.
     ------------------------------------------------------------------------ */

  function initSpecimen() {
    const rowsEl = $('#specimen-rows');
    const advanceBtn = $('#specimen-advance');
    const resetBtn = $('#specimen-reset');
    const progressEl = $('#specimen-progress');
    const liveEl = $('#specimen-live');
    if (!rowsEl || !advanceBtn || !resetBtn || !progressEl) return;

    const BEAT_COUNT = 30;
    const BEAT_SECONDS = 30;
    const CHECK_INTERVAL = 10;
    const STEP_COUNT = 8;
    const BASE_ORDER = ['storefront', 'checkout', 'docs'];

    const ENDPOINTS = {
      storefront: {
        name: 'Storefront',
        url: 'https://shop.example.com/',
        base: 124,
        drift: [0, 5, -3, 7, -4, 2, 8, -6],
      },
      checkout: {
        name: 'Checkout API',
        url: 'https://api.example.com/health',
        base: 68,
        drift: [0, 4, -2, 6, -3, 1, 5, -5],
      },
      docs: {
        name: 'Docs',
        url: 'https://docs.example.com/',
        base: 86,
        drift: [0, -3, 4, -2, 5, -4, 1, 3],
      },
    };

    // Each entry is [HTTP status, latency in ms] per endpoint for the next 30s beat.
    // Checkout API misses five beats (2m 30s) with HTTP 503, then recovers.
    const SCRIPT = [
      { storefront: [200, 131], checkout: [503, 312], docs: [200, 84] },
      { storefront: [200, 122], checkout: [503, 287], docs: [200, 91] },
      { storefront: [200, 129], checkout: [503, 329], docs: [200, 88] },
      { storefront: [200, 118], checkout: [503, 318], docs: [200, 83] },
      { storefront: [200, 136], checkout: [503, 296], docs: [200, 90] },
      { storefront: [200, 125], checkout: [200, 158], docs: [200, 86] },
      { storefront: [200, 141], checkout: [200, 73], docs: [200, 89] },
      { storefront: [200, 134], checkout: [200, 69], docs: [200, 85] },
    ];

    const state = {
      step: 0,
      selectedId: 'checkout',
      beats: {},
    };
    const rowEls = new Map();

    function round1(value) {
      return Math.round(value * 10) / 10;
    }

    function pad2(value) {
      return String(value).padStart(2, '0');
    }

    function fmtOffsetAgo(seconds) {
      if (seconds <= 0) return 'now';
      if (seconds < 60) return '-' + seconds + 's';
      const minutes = Math.floor(seconds / 60);
      const rest = seconds % 60;
      return '-' + minutes + 'm ' + pad2(rest) + 's';
    }

    function beatRangeLabel(index) {
      const end = (BEAT_COUNT - 1 - index) * BEAT_SECONDS;
      const start = end + BEAT_SECONDS;
      return fmtOffsetAgo(start) + ' to ' + fmtOffsetAgo(end);
    }

    function fmtDuration(totalSeconds) {
      const seconds = Math.max(0, Math.round(totalSeconds));
      if (seconds < 60) return seconds + 's';
      const hours = Math.floor(seconds / 3600);
      const minutes = Math.floor((seconds % 3600) / 60);
      const rest = seconds % 60;
      const parts = [];
      if (hours) parts.push(hours + 'h');
      if (minutes) parts.push(minutes + 'm');
      if (rest) parts.push(rest + 's');
      return parts.join(' ');
    }

    function beatFrom(code, latency) {
      return {
        status: code >= 200 && code <= 399 ? 'up' : 'down',
        code,
        latency,
      };
    }

    function initState() {
      state.step = 0;
      state.selectedId = 'checkout';
      BASE_ORDER.forEach((id) => {
        const endpoint = ENDPOINTS[id];
        state.beats[id] = Array.from({ length: BEAT_COUNT }, (_, index) => {
          const jitter = ((index * 3) % 4) - 1;
          const latency = round1(endpoint.base + endpoint.drift[index % endpoint.drift.length] + jitter);
          return { status: 'up', code: 200, latency: Math.max(1, latency) };
        });
      });
    }

    function buildRules() {
      const rules = document.createElement('span');
      rules.className = 'strip-rules';
      rules.setAttribute('aria-hidden', 'true');
      for (let i = 0; i < BEAT_COUNT; i++) {
        const mark = document.createElement('span');
        if (i === 10 || i === 20) mark.className = 'rule';
        rules.appendChild(mark);
      }
      return rules;
    }

    function buildRows() {
      rowsEl.replaceChildren();
      rowEls.clear();

      BASE_ORDER.forEach((id) => {
        const endpoint = ENDPOINTS[id];
        const button = document.createElement('button');
        button.type = 'button';
        button.className = 'specimen-row';
        button.dataset.id = id;
        button.setAttribute('aria-pressed', 'false');

        const label = document.createElement('span');
        label.className = 'row-label';
        const name = document.createElement('span');
        name.className = 'row-name';
        name.textContent = endpoint.name;
        const url = document.createElement('span');
        url.className = 'row-url';
        url.textContent = endpoint.url;
        url.title = endpoint.url;
        label.append(name, url);

        const field = document.createElement('span');
        field.className = 'strip-field';
        const strip = document.createElement('span');
        strip.className = 'strip';
        strip.setAttribute('aria-hidden', 'true');
        field.append(buildRules(), strip);

        const meta = document.createElement('span');
        meta.className = 'row-meta';
        const status = document.createElement('span');
        status.className = 'row-status';
        const metrics = document.createElement('span');
        metrics.className = 'row-metrics';
        const code = document.createElement('span');
        code.className = 'row-code';
        const latency = document.createElement('span');
        latency.className = 'row-latency';
        metrics.append(code, latency);
        meta.append(status, metrics);

        button.append(label, field, meta);
        button._refs = { strip, status, code, latency };
        button.addEventListener('click', () => {
          if (state.selectedId === id) return;
          state.selectedId = id;
          render({});
        });

        rowEls.set(id, button);
        rowsEl.appendChild(button);
      });
    }

    function sortedOrder() {
      const rank = (id) => {
        const latest = state.beats[id][state.beats[id].length - 1];
        if (latest.status === 'down') return 0;
        if (latest.status === 'pending') return 1;
        return 2;
      };
      return BASE_ORDER.slice().sort((a, b) => {
        const diff = rank(a) - rank(b);
        if (diff !== 0) return diff;
        return BASE_ORDER.indexOf(a) - BASE_ORDER.indexOf(b);
      });
    }

    function updateRow(button, id, options) {
      const endpoint = ENDPOINTS[id];
      const beats = state.beats[id];
      const refs = button._refs;

      const frag = document.createDocumentFragment();
      beats.forEach((beat, index) => {
        const node = document.createElement('span');
        const key = beat.status === 'down' ? 'down' : 'up';
        node.className = 'beat beat-' + key;

        if (options.initial) {
          node.classList.add('beat-enter', 'beat-enter--boot');
          node.style.setProperty('--boot-delay', String(options.bootRowIndex * 45 + index * 8));
        } else if (options.newBeat && index === beats.length - 1) {
          node.classList.add('beat-enter');
        }

        const stateText = key === 'down' ? 'DOWN' : 'UP';
        node.title = beatRangeLabel(index) + ' · ' + stateText + ' · HTTP ' + beat.code + ' in ' + Math.round(beat.latency) + ' ms';
        frag.appendChild(node);
      });
      refs.strip.replaceChildren(frag);

      const latest = beats[beats.length - 1];
      const key = latest.status === 'down' ? 'down' : 'up';
      const stateText = key === 'down' ? 'DOWN' : 'UP';
      refs.status.className = 'row-status row-status--' + key;
      refs.status.replaceChildren(
        icon(key === 'down' ? 'x' : 'check'),
        Object.assign(document.createElement('span'), { textContent: stateText })
      );
      refs.code.textContent = 'HTTP ' + latest.code;
      refs.latency.textContent = Math.round(latest.latency) + ' ms';

      const missed = beats.filter((beat) => beat.status === 'down').length;
      const windowText = missed > 0
        ? 'window: ' + missed + ' missed ' + (missed === 1 ? 'beat' : 'beats') + ' of 30'
        : 'window: all 30 beats up';
      button.setAttribute(
        'aria-label',
        endpoint.name + ', ' + endpoint.url + ', ' + stateText + ', HTTP ' + latest.code + ', ' +
          Math.round(latest.latency) + ' milliseconds, ' + windowText + '. Press to inspect.'
      );
      button.setAttribute('aria-pressed', String(id === state.selectedId));
    }

    function trailingDownRun(beats) {
      let count = 0;
      for (let i = beats.length - 1; i >= 0; i--) {
        if (beats[i].status !== 'down') break;
        count += 1;
      }
      return count;
    }

    function lastFinishedDownRun(beats) {
      let i = beats.length - 1;
      while (i >= 0 && beats[i].status !== 'down') i -= 1;
      if (i < 0) return 0;
      let count = 0;
      while (i >= 0 && beats[i].status === 'down') {
        count += 1;
        i -= 1;
      }
      return count;
    }

    function renderChecks(id) {
      const body = $('#specimen-checks');
      if (!body) return;
      const beats = state.beats[id];
      const jitter = [0, 3.2, -1.6];
      const frag = document.createDocumentFragment();

      for (let k = 0; k < 3; k++) {
        const beat = beats[beats.length - 1 - Math.floor(k / 3)];
        const key = beat.status === 'down' ? 'down' : 'up';
        const tr = document.createElement('tr');

        const tdOffset = document.createElement('td');
        tdOffset.textContent = fmtOffsetAgo((k + 1) * CHECK_INTERVAL);

        const tdResult = document.createElement('td');
        const result = document.createElement('span');
        result.className = 'spec-check-result spec-check-result--' + key;
        result.append(icon(key === 'down' ? 'x' : 'check'), document.createTextNode(key === 'down' ? 'Down' : 'Up'));
        tdResult.appendChild(result);

        const tdCode = document.createElement('td');
        tdCode.textContent = String(beat.code);

        const tdLatency = document.createElement('td');
        tdLatency.className = 'num';
        tdLatency.textContent = Math.round(Math.max(1, beat.latency + jitter[k])) + ' ms';

        tr.append(tdOffset, tdResult, tdCode, tdLatency);
        frag.appendChild(tr);
      }

      body.replaceChildren(frag);
    }

    function updateInspector() {
      const id = state.selectedId;
      const endpoint = ENDPOINTS[id];
      const beats = state.beats[id];
      const latest = beats[beats.length - 1];
      const isDown = latest.status === 'down';

      const nameEl = $('#specimen-name');
      const urlEl = $('#specimen-url');
      const statusEl = $('#specimen-status');
      const statusText = $('#specimen-status-text');
      const statusNote = $('#specimen-status-note');
      const glyphUse = $('#specimen-glyph use');
      if (!nameEl || !urlEl || !statusEl || !statusText || !statusNote) return;

      nameEl.textContent = endpoint.name;
      urlEl.textContent = endpoint.url;
      statusEl.className = 'specimen-status ' + (isDown ? 'specimen-status--down' : 'specimen-status--up');
      if (glyphUse) glyphUse.setAttribute('href', isDown ? '#i-x' : '#i-check');
      statusText.textContent = isDown ? 'DOWN' : 'UP';

      let note = 'Latest check passed';
      if (isDown) {
        note = 'Down for ' + fmtDuration(trailingDownRun(beats) * BEAT_SECONDS);
      } else if (state.step > 0) {
        const run = lastFinishedDownRun(beats);
        if (run > 0) note = 'Recovered after ' + fmtDuration(run * BEAT_SECONDS);
      }
      statusNote.textContent = note;

      const upCount = beats.filter((beat) => beat.status === 'up').length;
      const uptimeEl = $('#specimen-uptime');
      const codeEl = $('#specimen-code');
      const latencyEl = $('#specimen-latency');
      if (uptimeEl) uptimeEl.textContent = ((upCount / beats.length) * 100).toFixed(1) + '%';
      if (codeEl) codeEl.textContent = String(latest.code);
      if (latencyEl) latencyEl.textContent = Math.round(latest.latency) + ' ms';

      renderChecks(id);
    }

    function updateControls() {
      const complete = state.step >= STEP_COUNT;
      advanceBtn.disabled = complete;
      resetBtn.disabled = state.step === 0;
      if (complete) {
        progressEl.textContent = 'Complete · reset to replay';
        progressEl.classList.add('is-complete');
      } else {
        progressEl.textContent = 'Step ' + state.step + ' / ' + STEP_COUNT;
        progressEl.classList.remove('is-complete');
      }
    }

    function announceAdvance() {
      if (!liveEl) return;
      const endpoint = ENDPOINTS[state.selectedId];
      const latest = state.beats[state.selectedId][state.beats[state.selectedId].length - 1];
      const passing = BASE_ORDER.filter((id) => {
        const beats = state.beats[id];
        return beats[beats.length - 1].status === 'up';
      }).length;

      let message = 'Advanced 30 seconds. ';
      if (latest.status === 'down') {
        const run = trailingDownRun(state.beats[state.selectedId]);
        message += endpoint.name + ' is DOWN with HTTP ' + latest.code + ', down for ' + fmtDuration(run * BEAT_SECONDS) + '. ';
      } else if (state.step === 6) {
        message += endpoint.name + ' recovered with HTTP ' + latest.code + '. ';
      } else {
        message += endpoint.name + ' is UP with HTTP ' + latest.code + '. ';
      }
      message += passing + ' of 3 sample endpoints passing their latest beat.';
      if (state.step >= STEP_COUNT) message += ' Worked example complete. Reset to replay.';
      liveEl.textContent = message;
    }

    function render(options = {}) {
      const order = sortedOrder();
      const current = Array.from(rowsEl.children).map((node) => node.dataset.id);
      const changed = current.join(',') !== order.join(',');

      order.forEach((id, index) => {
        const button = rowEls.get(id);
        updateRow(button, id, {
          initial: Boolean(options.initial),
          newBeat: Boolean(options.newBeat),
          bootRowIndex: index,
        });
      });

      if (changed) order.forEach((id) => rowsEl.appendChild(rowEls.get(id)));

      updateInspector();
      updateControls();
    }

    advanceBtn.addEventListener('click', () => {
      if (state.step >= STEP_COUNT) return;
      const next = SCRIPT[state.step];
      BASE_ORDER.forEach((id) => {
        const [code, latency] = next[id];
        state.beats[id].push(beatFrom(code, latency));
        if (state.beats[id].length > BEAT_COUNT) state.beats[id].shift();
      });
      state.step += 1;
      render({ newBeat: true });
      announceAdvance();
    });

    resetBtn.addEventListener('click', () => {
      initState();
      render({});
      if (liveEl) liveEl.textContent = 'Specimen reset to the quiet starting window. All three sample endpoints are up.';
      advanceBtn.focus({ preventScroll: true });
    });

    initState();
    buildRows();
    render({ initial: true });
  }

  /* ------------------------------------------------------------------------
     Boot
     ------------------------------------------------------------------------ */

  function init() {
    wireNav();
    wireCopyButtons();
    wireTabs();
    initSpecimen();
  }

  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', init);
  else init();
})();
