---
target: BookGrid card and list
total_score: 27
max_score: 40
na_heuristics: 
p0_count: 0
p1_count: 1
target_identity: "file:/Users/sroberts/Developer/shelf/web/src/components/BookGrid.svelte"
target_fingerprint: "sha256:341ac960db9c1736049906068a5cea990fcae2dcc7929c7a078228dd299a17b5"
target_path: /Users/sroberts/Developer/shelf/web/src/components/BookGrid.svelte
timestamp: 2026-12-08T05-22-22Z
slug: web-src-components-bookgrid-svelte
---
Method: dual-agent (A: design review · B: detector + browser). Pass 1 re-critique.

Score 27/40. Heuristics: 1:3 2:3 3:3 4:2 5:3 6:3 7:2 8:3 9:3 10:2.
Detector: 0 findings (CLI + 7 in-page views). axe: 0 violations light/dark; incomplete contrast only on aria-hidden stand-in plates (pseudo-element background).

Priority issues:
- [P1] Progress bar's valuenow leaks into the grid card's accessible name ("43 The Lantern Archive…"). Fix: aria-hidden on the decorative bar.
- [P2] Real-ratio covers: 0.6 clamp lets an XTC page overflow the plinth content box by ~1px; list rows vary in height by cover shape. Fix: clamp 0.62; fixed 2:3 list thumbs.
- [P2] Format shown by three different rules across grid, desktop list, phone list. Fix: name the format only when not EPUB, everywhere.
- [P2] List header looks like a sortable table but is inert and vanishes with actions. Fix: drop it, label values for assistive tech, collapse an empty Year column.
- [P3] List hover sticks on touch; keyboard focus lacks the hover lift.
