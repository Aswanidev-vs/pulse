---
project: Pulse landing page (docs/)
date: 2026-12-21
domain: marketing-and-commerce
surface: look then run
tier: 3
status: shipped
dial: 3
move: artifact + sequence
spatial_topology: oversized editorial headline over a split hero (copy + interactive recorder), followed by ruled field-manual sections and one ink runbook band
temperament: watchful, exact, calm under alert
value_key: high-key light with one ink band
color_mode: achromatic + semantic signal (vermilion + jade + ochre)
type_class: Spline Sans 600 display + Spline Sans UI + Spline Sans Mono figures and commands
motion: advancing trace, one beat at a time; 180ms ease-out; no scroll reveals
engine: everything sits on the same 30-beat clock; the page reads like a strip-chart recording pulled from the recorder, with real captures pasted in and a console runbook bolted to the desk
borrowed_from: strip-chart recorders and technical field manuals -> ruled chronology, paper-vs-console contrast, checkpoints; leaving behind skeuomorphic knobs, sepia, faux paper texture
---

# Direction — Pulse landing page

**For / Context:** Developers, reviewers and portfolio visitors evaluating Pulse for the first time on desktop or phone. They know uptime tools; they do not know this one. This surface must extend the locked dashboard brief in `../DIRECTION.md`, not replace it.
**Job in 10s:** Understand that Pulse checks HTTP endpoints and shows the last 15 minutes on one shared clock, then either press Advance on the sample recorder or copy the local start command.
**Core tension:** Instrument-grade honesty (real data, stated limits, verified vs. not applied) vs. an arrival worth exploring for a small portfolio project.

## Modal Clichés & Decision
- Centered SaaS funnel (eyebrow pill, two pill CTAs, three icon cards, logo wall, dark footer) — **depart**: Pulse has real artifacts, captures and numbers, and no borrowed social proof.
- Dark neon observability landing (glowing status dots, gradient charts, glass cards) — **depart**: contradicts the mineral-paper recorder identity and the "no neon ops room" rule in the root brief.
- Cream editorial portfolio (serif display, terracotta accent, archive stamps) — **depart**: not the product's world and a known skill-house attractor.
- Ruled readout band, shared 30-beat ruler and hatched missed beat — **keep and extend**: they are already Pulse's recognisable DNA.

## Concept Distribution (Selected vs. Explored)
1. [typicality: high] Centered SaaS landing with feature-card grid — rejected: hides the product's actual mechanism and invents a category template.
2. [typicality: med] Incident replay film with a scroll-scrubbed outage — rejected: scroll-jacking, inaccessible, and dishonest for a static page.
3. [typicality: med] **SELECTED — Recorder sheet + runbook desk:** oversized headline over a split hero with an interactive, clearly labelled worked-example strip recorder; then ruled feature, engine, verification and guide sections; one ink band for the tabbed runbook. Moves topology, information model, temperament, material, typography scale and motion away from the last global entry and from the typicality centroid.
4. [typicality: low] Terminal tape: monospace dot-matrix page stretched like a printout — rejected: readability and accessibility cost with no product gain.
5. [typicality: low] Pinned evidence wall: full-page collage of screenshots and docs clippings — rejected: charming once, but slows comprehension and breaks at 375px.

## Identity & Morphological Coordinates
- **Topology / Info model:** editorial arrival → readout proof band → split feature with real desktop capture → five-step signal path → tabbed runbook on ink → verification ledger → guide index → closing command.
- **Temperament / Material:** mineral paper, ink rules, raised strips, one ink console band; flat print logic, no glass, gradients or glow.
- **Dial 3:** learn one interaction ("Advance 30s" moves the shared window) and one visual language (beats, missed beats, inspector); spend on the specimen recorder, headline scale and runbook tabs. Keep navigation, links, commands and docs conventional.
- **Engine / Making rule:** Everything is indexed to the 30-beat clock; it creates a time-literate reading order and rules out generic feature cards, gauge illustrations, stock imagery and invented proof.
- **Signature detail:** hatched missed-beat swatch, 30-beat ruler and step-line mark; live specimen advances one beat at a time and floats the failing endpoint first.
- **Voice register:** watchful, exact, calm under alert. Short declaratives, real numbers, explicit limits; no hype, exclamation marks or made-up outcomes.

## Identity Isolation Firewall
- **Borrowed principle:** From strip-chart recorders and technical field manuals, take ruled chronology, paper-vs-console role contrast and checkpoint pacing — leaving behind skeuomorphic knobs, sepia paper, perforation textures and faux telemetry.
- **Alien sibling blocked:** Game-launch hype page — zero confetti, countdowns, mascots, neon badges, "level up" copy or XP framing. Enterprise SaaS funnel — zero logo walls, testimonials, pricing tiers or fake customer counts.

## Color, Type & Motion
- **Palette:** Existing Pulse tokens — mineral ground `#EDF1EC`, raised `#F8FAF6`, ink `#14201B`, secondary ink `#3D4B44`, muted `#58675F`, signal vermilion `#BF3E2A` / marks `#C6432E`, jade `#0E7356`, ochre `#866014`, ink band `#14201B`; contrast to be verified programmatically for every pair used.
- **Typography:** Spline Sans 400/500/600 for display, headings, copy and controls; Spline Sans Mono 400/500 with `tabular-nums` for figures, commands, offsets, HTTP codes and URLs. Display clamps from ~42px to 82px; section headings ~32–50px. System fallbacks keep the page intentional offline.
- **Motion:** The trace advances. Logo draw once; specimen beats enter from the right edge (180ms, ease-out) on load and on Advance; state changes use 180ms ease-out; tabs swap instantly. `prefers-reduced-motion` stills all of it.

## Material, Proof & Navigation
- **Real material:** `screenshots/dashboard-desktop.png`, verified facts from `docs/README.md`, real commands from guides 01/02/06, the API error shape. **Missing:** live backend on the static page; solved with a clearly labelled worked-example specimen, not fake live checks.
- **Navigation & mobile re-composition:** Sticky topbar collapses into a menu sheet under 1024px. Headline stacks above hero copy, command strip and recorder. Tabs become a vertical stack; guide rows and verification ledger stack. No horizontal page scroll at 375px.
- **State risks:** JS disabled (tabs hidden, all run panels visible; noscript note and linked screenshot for the specimen); script complete (Advance disabled with visible "Complete" reason, Reset enabled); copy failure fallback; reduced motion; forced colors.

## Checks & Assumptions
- **Swap test:** Replacing the name breaks the specimen recorder, the missed-beat motif, the step-line mark and the three-endpoint sample; only generic developer-tool words would survive.
- **Anti-attractor check:** Not SaaS kit, not dark neon ops, not cream/terracotta serif. The ink band is a single role-specific console, not a polarity flip.
- **Assumptions / Open push points:** The worked example uses reserved `example.com` endpoints and is labelled sample data; live app behavior is shown through the real screenshot. Push points: number of visible beats, specimen scenario length, or whether the real screenshot replaces the specimen on small screens.
