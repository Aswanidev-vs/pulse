# Direction — Pulse

**Surface:** operate (dashboard)
**Genre:** developer tool — HTTP uptime monitoring
**Audience and context:** developers and operators checking service health on a laptop after a deploy or during an incident, and glancing at it on a phone
**Job in ten seconds:** see which endpoint is failing, since when, and how slow it is answering; then add or fix a check without hunting

## Material

- Exists: live endpoint records, check histories, HTTP status codes, response latencies, uptime figures — all from Pulse's own SQLite database
- Missing: photography, illustration, brand assets
- Route for missing material: build the strip chart from real check data in HTML/CSS/SVG; no decorative art
- Never: placeholder boxes, stock imagery, invented proof, fake gauges, or seeded check history presented as measured

## Dial

2 — spending the budget here: the shared-clock rhythm strip (every endpoint on one 15-minute ruler) and the inspector for the selected strip; keeping it quiet here: chrome, forms, readout labels, dialogs, and the check log.

## Register

Instrument — because the page is a control surface for endpoints that are actually being checked, and its proof is live values, current state, last update, and what failure looks like.
Borrowed behaviour: dossier's chronology for the recent-check log in the inspector.

## Engine

Everything on this page is one live trace drawn as orthogonal beats on a shared time ruler, which means a flat segment is steady state, a missing beat is a hatched gap, and a check event is a tick; it rules out gradients, gauges, donut charts, and rounded stat-card grids.

## Coordinates

- Organizing principle: one shared clock — every endpoint's last 15 minutes indexed left to right on the same ruler, incidents floated first
- Structure archetype: readout band above a full-width strip stack with an inspection rail beside it; asymmetric 2:1, not equal cards
- Type mechanism: two registers in deliberate contrast — humanist grotesque for name, voice and controls; mono for figures, times, codes and URLs
- Colour ground: chart-recorder mineral paper (cool grey-green), not cream; signal vermilion from the recorder pen for the mark, selection and failures; jade reserved for steady UP state
- Motion or verb: the trace advances — new beats enter at the right edge on refresh, the selected marker lands with one ease-out (180ms), a single logo-trace draw on load; `prefers-reduced-motion` stills all of it

## Three concepts

1. Classic ops grid — header, four rounded stat cards, endpoint table with coloured pills — rejected: the modal answer, hides duration and time, makes every row equal, and could be any SaaS admin template.
2. **Chosen:** Shared-clock rhythm strip — ruled readout band on top; each endpoint is a strip of 30 half-minute beats on one 15-minute ruler with latest state and latency at the right; selecting a strip fills the inspector rail and its recent-check chronology. Move: **sequence as page**. Uptime is only legible as a run of beats across time, and a broken strip shows what broke, when, and for how long in one glance.
3. Endpoint cards grouped into Up / Down / Pending columns with sparklines — rejected: atlas-as-card-grid, emphasises current state over duration, cards compete, and it scales poorly past a handful of endpoints.

Swap test: replacing Pulse with another uptime tool breaks the shared ruler, the missed-beat gap-hatch, the inspector pairing and the readout band; only the generic words would survive.

## Five lines

- **Product:** Pulse checks HTTP endpoints on a schedule and shows developers which services are up, how fast they answer, and when they broke.
- **Character:** watchful, exact, calm under alert
- **World:** a chart recorder on an observability desk — mineral paper, ink-dark rules, a red-orange signal pen, jade steady state
- **Moments:** the shared rhythm strip and its single time ruler; the inspector when a DOWN strip is selected and the missed beats are visible in the check log
- **Signature:** the missed beat — a DOWN bucket becomes a hatched gap in the strip, and the same tick-pair and gap forms the Pulse mark and favicon

## Palette

| Token | Value | Role |
| --- | --- | --- |
| `--surface` | `#EDF1EC` | page, chart-recorder paper |
| `--surface-raised` | `#F8FAF6` | strips panel, inspector, dialogs, inputs |
| `--text` | `#14201B` | ink, primary text |
| `--text-secondary` | `#3D4B44` | secondary copy |
| `--text-muted` | `#58675F` | labels, captions, meta |
| `--accent` | `#BF3E2A` | signal vermilion: mark, selected marker, DOWN, primary emphasis (≥4.5:1 on both surfaces; `#C6432E` is reserved for non-text fills/marks only) |
| `--up` | `#0E7356` | jade: UP status and healthy beats only |
| `--pending` | `#866014` | ochre: pending / collecting state only |
| `--line` | `rgba(20, 32, 27, 0.14)` | hairlines and ruled rows |
| `--line-strong` | `rgba(20, 32, 27, 0.28)` | inputs, axis ticks, focus-adjacent rules |

## Type

- Display: Spline Sans 600, page title and section headings; 400/500 for UI and body
- Text: Spline Sans, sentence case, active voice, no exclamation marks
- Figures and meta: Spline Sans Mono 400/500, `font-variant-numeric: tabular-nums`, restricted to figures, timecodes, HTTP codes, URLs and short durations

## Suspended floor rules

- None — operate surface at dial 2, so the full craft floor applies (contrast, focus, reduced motion, 44px targets, 4px spacing grid, no horizontal scroll at 375px).

## Not this

- Dark ops room with neon status glows or an acid-green accent
- Rounded dashboard card grid with matching soft shadows and pill badges everywhere
- Donut charts, gauge dials, or a chart library for charts CSS already draws honestly
- Centered landing-page hero, marketing copy, logos, testimonials or invented uptime proof
- Blue/purple observability clichés, gradient text, glassmorphism, or a decorative mono eyebrow on every label

## Assumptions

- Single-operator local tool: no authentication; it is not safe to expose the dashboard or API directly to the public internet without a gate
- The visible timeline is 15 minutes in 30 half-minute buckets; checks are bucketed by `checked_at`, a bucket containing any failed check is marked failed
- "Uptime" is all-time successful checks divided by total checks, stated as such in the UI
- Google Fonts loads Spline Sans / Spline Sans Mono when online; curated system fallback stacks keep the page intentional offline
- Demo endpoints are real httpbin.org URLs; their checks are genuinely measured, never pre-seeded

## Handover

- **Dial 2**, because this is a daily operational surface that must be learned in seconds; the one bold bet is that time — not current state — owns the main surface.
- **Bold bet:** the shared-clock rhythm strip is the hero, not a supporting sparkline in a card.
- **Assumptions:** single operator, no auth; check history for demo endpoints starts empty and fills as real checks run.
- **Can be pushed on:** timeline window and bucket size, number of visible buckets, or whether latency joins the strip as bar height.
