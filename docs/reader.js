/* Pulse docs reader — renders the Markdown guides in docs/ as styled pages. */
(() => {
  'use strict';

  const DOCS = [
    { file: 'README.md', no: 'Index', label: 'Documentation index' },
    { file: '00-complete-walkthrough.md', no: '00', label: 'Complete walkthrough' },
    { file: '01-local-development.md', no: '01', label: 'Local development' },
    { file: '02-docker-compose.md', no: '02', label: 'Docker and Docker Compose' },
    { file: '03-api-reference.md', no: '03', label: 'API reference' },
    { file: '04-monitoring-and-ssrf.md', no: '04', label: 'Monitoring engine and SSRF' },
    { file: '05-prometheus-grafana.md', no: '05', label: 'Prometheus and Grafana' },
    { file: '06-aws-terraform.md', no: '06', label: 'AWS Terraform deployment' },
    { file: '07-jenkins-cicd.md', no: '07', label: 'Jenkins CI/CD' },
    { file: '08-operations-security-cleanup.md', no: '08', label: 'Operations, security and cleanup' },
    { file: '09-terraform-in-docker.md', no: '09', label: 'Terraform in Docker' },
  ];

  const BY_FILE = new Map(DOCS.map((doc, index) => [doc.file, { ...doc, index }]));
  const GITHUB_REPO = 'https://github.com/Aswanidev-vs/pulse';
  const GITHUB_BLOB = GITHUB_REPO + '/blob/main/';
  const IMAGE_SIZES = {
    'screenshots/dashboard-desktop.png': [1440, 1000],
    'screenshots/dashboard-mobile.png': [390, 844],
  };
  const LANG_LABELS = {
    bash: 'shell', sh: 'shell', shell: 'shell', zsh: 'shell', console: 'shell',
    powershell: 'PowerShell', ps1: 'PowerShell',
    json: 'JSON', yaml: 'YAML', yml: 'YAML', hcl: 'HCL', terraform: 'HCL',
    go: 'Go', js: 'JavaScript', javascript: 'JavaScript', html: 'HTML', css: 'CSS',
    text: 'text', txt: 'text', sql: 'SQL', promql: 'PromQL', dockerfile: 'Dockerfile',
  };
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
     Copy helper
     ------------------------------------------------------------------------ */

  async function copyText(text) {
    try {
      if (navigator.clipboard && window.isSecureContext) {
        await navigator.clipboard.writeText(text);
        return true;
      }
    } catch (err) {
      /* try the legacy path */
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

  /* ------------------------------------------------------------------------
     Heading slugs — matches GitHub's algorithm for the ASCII headings in docs
     ------------------------------------------------------------------------ */

  function createSlugger() {
    const seen = Object.create(null);
    return (text) => {
      const base = String(text || '')
        .toLowerCase()
        .trim()
        .replace(/[^\p{L}\p{N}\p{M}\s_-]/gu, '')
        .replace(/\s/g, '-');
      let slug = base;
      if (Object.prototype.hasOwnProperty.call(seen, base)) {
        seen[base] += 1;
        slug = base + '-' + seen[base];
      } else {
        seen[base] = 0;
      }
      return slug || 'section';
    };
  }

  /* ------------------------------------------------------------------------
     State and DOM handles
     ------------------------------------------------------------------------ */

  const els = {};
  const state = {
    seq: 0,
    doc: null,
    headings: [],
    diagrams: [],
    diagramSeq: 0,
    tocLinks: [],
    pendingHash: '',
    loadError: '',
  };
  let scrollTicking = false;

  function requestDoc() {
    const params = new URLSearchParams(window.location.search);
    const raw = params.get('doc');
    if (raw === null || raw === '') return { doc: BY_FILE.get('README.md'), invalid: false };
    const clean = raw.replace(/^\.\//, '');
    if (BY_FILE.has(clean)) return { doc: BY_FILE.get(clean), invalid: false };
    return { doc: null, invalid: true };
  }

  function docHref(file, suffix = '') {
    return 'reader.html?doc=' + encodeURIComponent(file) + suffix;
  }

  function currentHashTarget() {
    if (!window.location.hash || window.location.hash.length < 2) return '';
    try {
      return decodeURIComponent(window.location.hash.slice(1));
    } catch (err) {
      return window.location.hash.slice(1);
    }
  }

  /* ------------------------------------------------------------------------
     Sidebar drawer (mobile/tablet)
     ------------------------------------------------------------------------ */

  function wireDrawer() {
    const body = document.body;
    const toggle = els.menuToggle;
    const sidebar = els.sidebar;
    const scrim = els.scrim;
    const closeBtn = els.sidebarClose;
    const mobile = window.matchMedia('(max-width: 1080px)');
    let lastFocus = null;

    const focusable = () => $$('a[href], button:not([disabled])', sidebar).filter((el) => {
      const rect = el.getBoundingClientRect();
      return rect.width > 0 && rect.height > 0 && getComputedStyle(el).visibility !== 'hidden';
    });

    const setInert = () => {
      try {
        sidebar.inert = mobile.matches && !body.classList.contains('sidebar-open');
      } catch (err) {
        /* inert is an enhancement */
      }
    };

    const open = () => {
      if (!mobile.matches || body.classList.contains('sidebar-open')) return;
      lastFocus = document.activeElement;
      body.classList.add('sidebar-open');
      scrim.hidden = false;
      toggle.setAttribute('aria-expanded', 'true');
      sidebar.inert = false;
      const first = $('.doc-nav-list a.is-current', sidebar) || closeBtn || focusable()[0];
      if (first) first.focus({ preventScroll: true });
    };

    const close = (restoreFocus = true) => {
      if (!body.classList.contains('sidebar-open')) return;
      body.classList.remove('sidebar-open');
      scrim.hidden = true;
      toggle.setAttribute('aria-expanded', 'false');
      setInert();
      if (restoreFocus && lastFocus && typeof lastFocus.focus === 'function') {
        lastFocus.focus({ preventScroll: true });
      }
    };

    toggle.addEventListener('click', () => {
      if (body.classList.contains('sidebar-open')) close();
      else open();
    });
    closeBtn.addEventListener('click', () => close());
    scrim.addEventListener('click', () => close());

    document.addEventListener('keydown', (event) => {
      if (!body.classList.contains('sidebar-open')) return;
      if (event.key === 'Escape') {
        event.preventDefault();
        close();
        return;
      }
      if (event.key !== 'Tab') return;
      const items = focusable();
      if (!items.length) return;
      const first = items[0];
      const last = items[items.length - 1];
      if (event.shiftKey && document.activeElement === first) {
        event.preventDefault();
        last.focus();
      } else if (!event.shiftKey && document.activeElement === last) {
        event.preventDefault();
        first.focus();
      }
    });

    const onMediaChange = () => {
      close(false);
      setInert();
    };
    if (mobile.addEventListener) mobile.addEventListener('change', onMediaChange);
    else if (mobile.addListener) mobile.addListener(onMediaChange);

    setInert();
  }

  /* ------------------------------------------------------------------------
     Scroll-linked UI: reading progress, TOC spy, table overflow
     ------------------------------------------------------------------------ */

  function updateProgress() {
    const max = document.documentElement.scrollHeight - window.innerHeight;
    const p = max > 0 ? Math.min(1, Math.max(0, window.scrollY / max)) : 0;
    els.progress.style.transform = 'scaleX(' + p.toFixed(4) + ')';
  }

  function updateActiveToc() {
    if (!state.headings.length || !state.tocLinks.length) return;
    let current = '';
    for (const heading of state.headings) {
      if (heading.el.getBoundingClientRect().top <= 112) current = heading.id;
      else break;
    }
    for (const link of state.tocLinks) {
      if (current && link.dataset.target === current) link.setAttribute('aria-current', 'location');
      else link.removeAttribute('aria-current');
    }
  }

  function onScroll() {
    if (scrollTicking) return;
    scrollTicking = true;
    window.requestAnimationFrame(() => {
      scrollTicking = false;
      updateProgress();
      updateActiveToc();
    });
  }

  function updateTableOverflow() {
    $$('.table-scroll', els.article).forEach((wrap) => {
      const overflows = wrap.scrollWidth > wrap.clientWidth + 1;
      if (overflows) {
        wrap.tabIndex = 0;
        wrap.setAttribute('role', 'region');
        wrap.setAttribute('aria-label', 'Scrollable table');
      } else {
        wrap.removeAttribute('tabindex');
        wrap.removeAttribute('role');
        wrap.removeAttribute('aria-label');
      }
    });
  }

  function scrollToTarget(id, smooth) {
    if (!id) return false;
    const target = document.getElementById(id);
    if (!target) return false;
    target.scrollIntoView({ behavior: smooth ? 'smooth' : 'auto', block: 'start' });
    return true;
  }

  function applyHash(smooth) {
    const id = state.pendingHash || currentHashTarget();
    if (!id) return;
    scrollToTarget(id, smooth);
  }

  /* ------------------------------------------------------------------------
     Markdown links → reader routes / GitHub / external
     ------------------------------------------------------------------------ */

  function rewriteLink(anchor, currentDoc) {
    const raw = anchor.getAttribute('href');
    if (raw === null) return;
    const href = raw.trim();
    if (anchor.classList.contains('heading-anchor')) return;
    if (href.startsWith('#')) return;

    if (/^(https?:|mailto:)/i.test(href)) {
      if (/^https?:/i.test(href)) {
        anchor.setAttribute('target', '_blank');
        anchor.setAttribute('rel', 'noopener noreferrer');
      }
      return;
    }

    let url;
    try {
      url = new URL(href, 'https://pulse.invalid/docs/' + encodeURIComponent(currentDoc.file));
    } catch (err) {
      return;
    }

    let pathname = url.pathname;
    try { pathname = decodeURIComponent(pathname); } catch (err) { /* keep raw */ }
    const hash = url.hash || '';
    const search = url.search || '';

    // Files that live above docs/ (for example ../README.md or ../DIRECTION.md)
    // are linked on GitHub rather than fetched by the reader.
    if (pathname === '/README.md' || pathname === '/DIRECTION.md' || pathname.startsWith('/docs/../')) {
      anchor.href = GITHUB_BLOB + pathname.replace(/^\//, '') + hash;
      anchor.setAttribute('target', '_blank');
      anchor.setAttribute('rel', 'noopener noreferrer');
      return;
    }

    let name = pathname;
    if (name.startsWith('/docs/')) name = name.slice('/docs/'.length);
    else name = name.replace(/^\//, '');

    if (/\.md$/i.test(name)) {
      const base = name.split('/').pop();
      if (BY_FILE.has(base)) {
        anchor.href = docHref(base, hash);
      } else {
        anchor.href = GITHUB_BLOB + 'docs/' + name + hash;
        anchor.setAttribute('target', '_blank');
        anchor.setAttribute('rel', 'noopener noreferrer');
      }
      return;
    }

    // Non-Markdown links in the same docs folder (screenshots, landing page, etc.)
    if (pathname.startsWith('/docs/') || name === 'index.html' || name === 'reader.html' || name.startsWith('screenshots/')) {
      anchor.href = name + search + hash;
      return;
    }

    // Anything else outside docs/ goes to GitHub.
    anchor.href = GITHUB_BLOB + (pathname.startsWith('/docs/') ? pathname.slice(1) : 'docs/' + name) + hash;
    anchor.setAttribute('target', '_blank');
    anchor.setAttribute('rel', 'noopener noreferrer');
  }

  /* ------------------------------------------------------------------------
     Content transforms
     ------------------------------------------------------------------------ */

  function buildToc(headings) {
    const tocList = els.tocList;
    const inlineList = els.inlineTocList;
    tocList.replaceChildren();
    inlineList.replaceChildren();
    state.tocLinks = [];

    const entries = headings.filter((h) => h.el.tagName === 'H2' || h.el.tagName === 'H3');
    if (!entries.length) {
      els.inlineToc.hidden = true;
      els.readerToc.hidden = true;
      return;
    }

    const addItems = (listEl) => {
      const frag = document.createDocumentFragment();
      entries.forEach((entry, index) => {
        const li = document.createElement('li');
        li.className = 'toc-item toc-item--' + entry.el.tagName.toLowerCase();
        const a = document.createElement('a');
        a.href = '#' + entry.id;
        a.textContent = entry.text;
        a.dataset.target = entry.id;
        if (index === 0) a.setAttribute('aria-current', 'location');
        li.appendChild(a);
        frag.appendChild(li);
        state.tocLinks.push(a);
      });
      listEl.replaceChildren(frag);
    };

    addItems(tocList);
    addItems(inlineList);
    els.inlineToc.hidden = false;
    els.readerToc.hidden = false;
  }

  function enhanceHeadings(mdBody) {
    const slugger = createSlugger();
    const all = $$('h1, h2, h3, h4, h5, h6', mdBody);
    const headings = [];

    all.forEach((heading) => {
      const text = heading.textContent.replace(/\s+/g, ' ').trim();
      const id = slugger(text);
      heading.id = id;
      headings.push({ el: heading, id, text, level: Number(heading.tagName.slice(1)) });

      if (heading.tagName !== 'H1') {
        const anchor = document.createElement('a');
        anchor.className = 'heading-anchor';
        anchor.href = '#' + id;
        anchor.setAttribute('aria-label', 'Link to section: ' + text);
        anchor.textContent = '#';
        heading.appendChild(anchor);
      }
    });

    return headings;
  }

  function enhanceImages(mdBody) {
    $$('img', mdBody).forEach((img) => {
      const src = (img.getAttribute('src') || '').replace(/^\.\//, '');
      img.setAttribute('decoding', 'async');
      const size = IMAGE_SIZES[src];
      if (size) {
        img.setAttribute('width', String(size[0]));
        img.setAttribute('height', String(size[1]));
      }
    });

    // Wrap a paragraph that holds only an image in a figure with a caption.
    $$('p', mdBody).forEach((p) => {
      const nodes = Array.from(p.childNodes).filter((node) => !(node.nodeType === Node.TEXT_NODE && !node.textContent.trim()));
      if (nodes.length !== 1 || nodes[0].tagName !== 'IMG') return;
      const img = nodes[0];
      const figure = document.createElement('figure');
      figure.className = 'md-figure';
      p.parentNode.insertBefore(figure, p);
      figure.appendChild(img);
      if (img.alt) {
        const caption = document.createElement('figcaption');
        caption.textContent = img.alt;
        figure.appendChild(caption);
      }
      p.remove();
    });
  }

  function enhanceTables(mdBody) {
    $$('table', mdBody).forEach((table) => {
      const wrap = document.createElement('div');
      wrap.className = 'table-scroll';
      table.parentNode.insertBefore(wrap, table);
      wrap.appendChild(table);
      const firstRow = table.querySelector('tr');
      const cols = firstRow ? firstRow.children.length : 0;
      if (cols >= 5) table.classList.add('table--xwide');
      else if (cols === 4) table.classList.add('table--wide');
    });
  }

  function languageLabel(lang) {
    const key = String(lang || '').toLowerCase();
    return LANG_LABELS[key] || key || 'code';
  }

  function makeDiagramBlock(source) {
    const block = document.createElement('div');
    block.className = 'diagram-block';

    const head = document.createElement('div');
    head.className = 'diagram-head';
    const left = document.createElement('span');
    left.textContent = 'Diagram';
    const right = document.createElement('span');
    right.textContent = 'Mermaid diagram';
    head.append(left, right);

    const scroll = document.createElement('div');
    scroll.className = 'diagram-scroll';
    const canvas = document.createElement('div');
    canvas.className = 'diagram-canvas';
    canvas.textContent = 'Rendering diagram…';
    scroll.appendChild(canvas);
    block.append(head, scroll);
    return { block, scroll, canvas, source };
  }

  function diagramFallback(diagram, message) {
    diagram.scroll.replaceChildren();
    const box = document.createElement('div');
    box.className = 'diagram-fallback';
    const note = document.createElement('p');
    note.textContent = message;
    const pre = document.createElement('pre');
    const code = document.createElement('code');
    code.textContent = diagram.source;
    pre.appendChild(code);
    box.append(note, pre);
    diagram.scroll.appendChild(box);
  }

  function enhanceCodeBlocks(mdBody) {
    state.diagrams = [];
    $$('pre > code', mdBody).forEach((code) => {
      const pre = code.parentElement;
      if (!pre || pre.closest('.code-block') || pre.closest('.diagram-block')) return;
      const parent = pre.parentNode;
      const langMatch = (code.className || '').match(/language-([\w-]+)/);
      const lang = langMatch ? langMatch[1] : '';

      if (lang.toLowerCase() === 'mermaid') {
        const diagram = makeDiagramBlock(code.textContent);
        parent.insertBefore(diagram.block, pre);
        pre.remove();
        state.diagrams.push(diagram);
        return;
      }

      const block = document.createElement('div');
      block.className = 'code-block';

      const head = document.createElement('div');
      head.className = 'code-head';
      const label = document.createElement('span');
      label.className = 'code-lang';
      const pretty = languageLabel(lang);
      label.textContent = pretty;

      const copy = document.createElement('button');
      copy.type = 'button';
      copy.className = 'copy-code';
      copy.setAttribute('aria-label', 'Copy ' + pretty + ' block');
      const copyLabel = document.createElement('span');
      copyLabel.className = 'copy-label';
      copyLabel.textContent = 'Copy';
      copy.append(icon('copy'), copyLabel);
      copy.addEventListener('click', async () => {
        const text = code.textContent.replace(/\n$/, '');
        const ok = await copyText(text);
        flashCopy(copy, ok);
        if (els.live) els.live.textContent = ok ? pretty + ' block copied to clipboard.' : 'Could not copy automatically. Select the text and copy it manually.';
      });

      head.append(label, copy);
      parent.insertBefore(block, pre);
      block.append(head, pre);
    });
  }

  function enhanceLinks(mdBody, doc) {
    $$('a[href]', mdBody).forEach((anchor) => rewriteLink(anchor, doc));
  }

  /* ------------------------------------------------------------------------
     Mermaid (loaded only for guides that contain a diagram)
     ------------------------------------------------------------------------ */

  async function loadMermaid() {
    const urls = [
      'https://cdn.jsdelivr.net/npm/mermaid@11/dist/mermaid.esm.min.mjs',
      'https://unpkg.com/mermaid@11/dist/mermaid.esm.min.mjs',
    ];
    let lastError = null;
    for (const url of urls) {
      try {
        const mod = await import(url);
        const mermaid = mod.default || mod;
        if (mermaid && typeof mermaid.render === 'function') return mermaid;
      } catch (err) {
        lastError = err;
      }
    }
    throw lastError || new Error('Mermaid was not available.');
  }

  async function renderDiagrams(seq) {
    const diagrams = state.diagrams.slice();
    if (!diagrams.length) return;

    let mermaid;
    try {
      mermaid = await loadMermaid();
    } catch (err) {
      diagrams.forEach((diagram) => diagramFallback(diagram, 'The diagram library could not load, so the diagram source is shown instead.'));
      applyHash(false);
      return;
    }
    if (seq !== state.seq) return;

    try {
      mermaid.initialize({
        startOnLoad: false,
        securityLevel: 'strict',
        theme: 'base',
        fontFamily: '"Spline Sans", "Segoe UI", system-ui, sans-serif',
        themeVariables: {
          background: '#F8FAF6',
          primaryColor: '#EDF1EC',
          primaryTextColor: '#14201B',
          primaryBorderColor: '#14201B',
          lineColor: '#3D4B44',
          secondaryColor: '#E3EAE4',
          tertiaryColor: '#F8FAF6',
          textColor: '#14201B',
          noteBkgColor: '#EDF1EC',
          noteBorderColor: '#BF3E2A',
          noteTextColor: '#14201B',
          actorBkg: '#EDF1EC',
          actorBorder: '#14201B',
          actorTextColor: '#14201B',
          actorLineColor: '#58675F',
          signalColor: '#3D4B44',
          signalTextColor: '#14201B',
          labelBoxBkgColor: '#EDF1EC',
          labelBoxBorderColor: '#BF3E2A',
          labelTextColor: '#14201B',
          loopTextColor: '#14201B',
          activationBkgColor: '#0E7356',
          activationBorderColor: '#0E7356',
          sequenceNumberColor: '#F8FAF6',
          clusterBkg: '#EDF1EC',
          clusterBorder: '#58675F',
          edgeLabelBackground: '#F8FAF6',
        },
        flowchart: {
          useMaxWidth: true,
          htmlLabels: true,
          curve: 'linear',
          nodeSpacing: 32,
          rankSpacing: 34,
          padding: 10,
        },
        sequence: {
          useMaxWidth: true,
          wrap: false,
          mirrorActors: false,
          actorMargin: 32,
          messageMargin: 26,
          boxMargin: 6,
          noteMargin: 8,
        },
      });
    } catch (err) {
      diagrams.forEach((diagram) => diagramFallback(diagram, 'The diagram could not be configured, so the diagram source is shown instead.'));
      applyHash(false);
      return;
    }

    for (const diagram of diagrams) {
      if (seq !== state.seq) return;
      state.diagramSeq += 1;
      try {
        const result = await mermaid.render('pulse-diagram-' + state.diagramSeq, diagram.source);
        if (seq !== state.seq) return;
        diagram.canvas.innerHTML = result.svg;
        diagram.canvas.classList.add('is-rendered');
      } catch (err) {
        diagramFallback(diagram, 'The diagram source could not be rendered, so it is shown as text instead.');
      }
    }

    updateTableOverflow();
    applyHash(false);
  }

  /* ------------------------------------------------------------------------
     Pager, meta, sidebar, headings
     ------------------------------------------------------------------------ */

  function renderMeta(doc, markdown) {
    const words = markdown.trim().split(/\s+/).filter(Boolean).length;
    const minutes = Math.max(1, Math.round(words / 200));
    const meta = els.meta;
    meta.replaceChildren();

    const tag = document.createElement('span');
    tag.className = 'doc-meta-tag';
    tag.textContent = doc.file === 'README.md' ? 'Docs index' : 'Guide ' + doc.no;

    const read = document.createElement('span');
    read.className = 'doc-meta-stat';
    read.textContent = '~' + minutes + ' min read · ' + words.toLocaleString('en-US') + ' words';

    const raw = document.createElement('a');
    raw.className = 'doc-meta-raw';
    raw.href = doc.file;
    raw.target = '_blank';
    raw.rel = 'noopener noreferrer';
    raw.textContent = 'Raw Markdown';

    meta.append(tag, read, raw);
  }

  function renderPager(doc) {
    const pager = els.pager;
    pager.replaceChildren();
    const prev = doc.index > 0 ? DOCS[doc.index - 1] : null;
    const nextDoc = doc.index < DOCS.length - 1 ? DOCS[doc.index + 1] : null;

    if (prev) {
      const a = document.createElement('a');
      a.className = 'pager-link pager-link--prev';
      a.href = docHref(prev.file);
      const label = document.createElement('span');
      label.className = 'pager-label';
      label.append(icon('arrow-left'), document.createTextNode('Previous'));
      const title = document.createElement('span');
      title.className = 'pager-title';
      title.textContent = prev.label;
      a.append(label, title);
      pager.appendChild(a);
    }

    const nextInfo = nextDoc ? { label: nextDoc.label, href: docHref(nextDoc.file) } : { label: 'Back to landing page', href: 'index.html' };
    const next = document.createElement('a');
    next.className = 'pager-link pager-link--next';
    next.href = nextInfo.href;
    const nextLabel = document.createElement('span');
    nextLabel.className = 'pager-label';
    nextLabel.append(document.createTextNode(nextDoc ? 'Next' : 'Done reading'), icon('arrow-right'));
    const nextTitle = document.createElement('span');
    nextTitle.className = 'pager-title';
    nextTitle.textContent = nextInfo.label;
    next.append(nextLabel, nextTitle);
    pager.appendChild(next);

    pager.hidden = false;
  }

  function setSidebarCurrent(doc) {
    $$('.doc-nav-list a', els.sidebar).forEach((link) => {
      const current = Boolean(doc && link.dataset.doc === doc.file);
      link.classList.toggle('is-current', current);
      if (current) link.setAttribute('aria-current', 'page');
      else link.removeAttribute('aria-current');
    });
  }

  function setChrome(doc) {
    const isIndex = doc.file === 'README.md';
    els.headerLabel.textContent = isIndex ? 'Documentation index' : 'Guide ' + doc.no;
    document.title = doc.label + ' — Pulse docs';

    els.crumb.replaceChildren();
    const home = document.createElement('a');
    home.href = docHref('README.md');
    home.textContent = 'Docs';
    const sep = document.createElement('span');
    sep.className = 'crumb-sep';
    sep.setAttribute('aria-hidden', 'true');
    sep.textContent = '/';
    const current = document.createElement('span');
    current.className = 'crumb-current';
    current.textContent = isIndex ? 'Documentation index' : doc.no + ' — ' + doc.label;
    els.crumb.append(home, sep, current);
  }

  /* ------------------------------------------------------------------------
     Loading, rendering, errors
     ------------------------------------------------------------------------ */

  function showLoading() {
    els.loading.hidden = false;
    els.error.hidden = true;
    els.content.hidden = true;
    els.pager.hidden = true;
    els.article.setAttribute('aria-busy', 'true');
    els.inlineToc.hidden = true;
    els.readerToc.hidden = true;
    els.tocList.replaceChildren();
    els.inlineTocList.replaceChildren();
    state.tocLinks = [];
    state.headings = [];
    state.diagrams = [];
    els.progress.style.transform = 'scaleX(0)';
  }

  function showError(title, message, doc) {
    els.loading.hidden = true;
    els.content.hidden = true;
    els.pager.hidden = true;
    els.error.hidden = false;
    els.article.setAttribute('aria-busy', 'false');
    els.inlineToc.hidden = true;
    els.readerToc.hidden = true;
    els.errorTitle.textContent = title;
    els.errorText.textContent = message;

    if (doc) {
      els.rawLink.hidden = false;
      els.rawLink.href = doc.file;
      els.retry.hidden = false;
      els.headerLabel.textContent = 'Guide ' + doc.no;
      document.title = doc.label + ' — Pulse docs';
    } else {
      els.rawLink.hidden = true;
      els.retry.hidden = true;
      els.headerLabel.textContent = 'Documentation';
      document.title = 'Guide not found — Pulse docs';
    }

    els.crumb.replaceChildren();
    const home = document.createElement('a');
    home.href = docHref('README.md');
    home.textContent = 'Docs';
    const sep = document.createElement('span');
    sep.className = 'crumb-sep';
    sep.setAttribute('aria-hidden', 'true');
    sep.textContent = '/';
    const current = document.createElement('span');
    current.className = 'crumb-current';
    current.textContent = doc ? doc.no + ' — ' + doc.label : 'Guide not found';
    els.crumb.append(home, sep, current);
  }

  async function loadDoc(doc) {
    state.seq += 1;
    const seq = state.seq;
    state.doc = doc;
    state.loadError = '';
    state.pendingHash = currentHashTarget();
    setSidebarCurrent(doc);
    setChrome(doc);
    showLoading();

    let markdown;
    try {
      const response = await fetch(doc.file, { cache: 'no-cache' });
      if (!response.ok) throw new Error('HTTP ' + response.status);
      markdown = await response.text();
      if (!markdown.trim()) throw new Error('The file is empty.');
    } catch (err) {
      if (seq !== state.seq) return;
      let message;
      if (window.location.protocol === 'file:') {
        message = 'Your browser blocked reading ' + doc.file + ' from a local file path. Serve the docs/ folder over HTTP — for example "npx serve ." or "python -m http.server 8000" inside docs/ — then open reader.html?doc=' + doc.file + '.';
      } else {
        message = 'Pulse could not read ' + doc.file + ' (' + (err && err.message ? err.message : 'network error') + '). Check that the file exists in docs/ and try again.';
      }
      state.loadError = message;
      showError("Couldn't load this guide", message, doc);
      return;
    }

    if (seq !== state.seq) return;

    if (!window.marked || typeof window.marked.parse !== 'function') {
      const message = 'The Markdown renderer did not load. Check that vendor/marked.umd.js is present next to reader.html, then retry.';
      state.loadError = message;
      showError("Couldn't render this guide", message, doc);
      return;
    }

    let html;
    try {
      html = window.marked.parse(markdown, { gfm: true, breaks: false });
    } catch (err) {
      const message = 'The Markdown in ' + doc.file + ' could not be parsed. Open the raw file to inspect it.';
      state.loadError = message;
      showError("Couldn't render this guide", message, doc);
      return;
    }

    const mdBody = els.mdBody;
    mdBody.innerHTML = html;

    const headings = enhanceHeadings(mdBody);
    state.headings = headings.filter((h) => h.level === 2 || h.level === 3);
    enhanceImages(mdBody);
    enhanceTables(mdBody);
    enhanceCodeBlocks(mdBody);
    enhanceLinks(mdBody, doc);

    renderMeta(doc, markdown);
    buildToc(headings);

    els.loading.hidden = true;
    els.error.hidden = true;
    els.content.hidden = false;
    els.article.setAttribute('aria-busy', 'false');
    renderPager(doc);

    updateTableOverflow();
    updateProgress();
    updateActiveToc();

    // Wait one frame so layout and scroll-margin are in effect.
    window.requestAnimationFrame(() => {
      applyHash(false);
      updateActiveToc();
    });

    if (state.diagrams.length) renderDiagrams(seq);
  }

  function handleInvalidDoc() {
    state.seq += 1;
    state.doc = null;
    setSidebarCurrent(null);
    showError(
      'That guide is not in the docs',
      'The link points at a Markdown file outside the Pulse guide set. Pick a guide from the index or go back to the landing page.',
      null
    );
  }

  /* ------------------------------------------------------------------------
     Boot
     ------------------------------------------------------------------------ */

  function init() {
    els.progress = $('#read-progress');
    els.menuToggle = $('#reader-menu-toggle');
    els.sidebar = $('#reader-sidebar');
    els.sidebarClose = $('#sidebar-close');
    els.scrim = $('#reader-scrim');
    els.article = $('#article');
    els.loading = $('#doc-loading');
    els.error = $('#doc-error');
    els.errorTitle = $('#doc-error-title');
    els.errorText = $('#doc-error-text');
    els.retry = $('#doc-retry');
    els.rawLink = $('#doc-raw-link');
    els.content = $('#doc-content');
    els.meta = $('#doc-meta');
    els.inlineToc = $('#inline-toc');
    els.inlineTocList = $('#inline-toc-list');
    els.tocList = $('#toc-list');
    els.readerToc = $('#reader-toc');
    els.mdBody = $('#md-body');
    els.pager = $('#doc-pager');
    els.crumb = $('#doc-crumb');
    els.headerLabel = $('#header-doc-label');
    els.live = $('#reader-live');

    wireDrawer();

    els.retry.addEventListener('click', () => {
      if (state.doc) loadDoc(state.doc);
    });

    window.addEventListener('scroll', onScroll, { passive: true });
    window.addEventListener('resize', () => {
      updateTableOverflow();
      updateProgress();
    });
    window.addEventListener('hashchange', () => {
      const id = currentHashTarget();
      if (id) scrollToTarget(id, true);
    });

    const requested = requestDoc();
    if (requested.invalid) handleInvalidDoc();
    else loadDoc(requested.doc);
  }

  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', init);
  else init();
})();
