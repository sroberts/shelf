---
target: BookGrid card and list
total_score: 26
max_score: 40
na_heuristics: 
p0_count: 0
p1_count: 1
target_identity: "file:/Users/sroberts/Developer/shelf/web/src/components/BookGrid.svelte"
target_fingerprint: "sha256:17dc6de9a99435336c3f264c8385fb69dca080fd0e06e204ee49fc4c90681196"
target_path: /Users/sroberts/Developer/shelf/web/src/components/BookGrid.svelte
timestamp: 2026-12-08T05-13-29Z
slug: web-src-components-bookgrid-svelte
---
Method: dual-agent (A: design review · B: detector + browser)

## Design Health Score
| # | Heuristic | Score | Key Issue |
|---|---|---|---|
| 1 | Visibility of System Status | 3 | Progress clear; nothing about reader/conversion state on the card |
| 2 | Match System / Real World | 3 | Plinth metaphor strong; real covers cropped to 2:3 (XTC 3:5 page loses top/bottom) |
| 3 | User Control and Freedom | 3 | Hover lift sticks on touch (no hover guard) |
| 4 | Consistency and Standards | 2 | Grid and list show different facts; list stand-ins are blank swatches |
| 5 | Error Prevention | 3 | Duplicate records indistinguishable |
| 6 | Recognition Rather Than Recall | 2 | List columns unlabelled; empty pct slot reserved |
| 7 | Flexibility and Efficiency | 2 | Phone list squeezes titles behind fixed meta columns |
| 8 | Aesthetic and Minimalist Design | 3 | Mid-word break in stand-in; heavy shadow on list thumbs |
| 9 | Error Recovery | 3 | Cover onerror falls back cleanly |
| 10 | Help and Documentation | 2 | Bare "43%" unexplained to screen readers |
| **Total** | | **26/40** | **Acceptable** |

## Design Specificity Verdict
Authored: bottom-anchored 2:3 book on a 5:6 plinth, spine fold, bookmark progress bar. Flex-column change renders identically in Chromium and WebKit (2-line clamp, author row below). Generic edges: list view table, forced 2:3 crop of real covers.
Deterministic scan: 0 findings (CLI and in-page overlay, 6 views). axe: 0 violations; 14 contrast nodes incomplete (text near covers).

## Priority Issues
- [P1] Real covers forced to 2:3 with object-fit: cover; non-2:3 covers (PDF scans, XTC 480x800 pages) are cropped. Fix: let a real cover keep its own ratio, clamped. (adapt/polish)
- [P2] List view on phones: fixed format column squeezes titles; empty percent slot reserved. (adapt)
- [P2] List thumbnails: full --lift shadow too heavy at 36px; stand-ins render as blank swatches. (polish)
- [P2] Hover lift sticks on touch; wrap hover rules in (hover: hover). (harden)
- [P3] Stand-in title breaks mid-word on phones (overflow-wrap: anywhere). (typeset)

## Persona Red Flags
Alex: formats indistinguishable in grid; no density step. Sam: "43%" lacks context in link name. Casey: sticky hover lift; squeezed list titles; mid-word break.

## Minor Observations
"Unknown author" on PDF/XTC cards could carry the format instead; progress % sits apart from the inset bar; XTC fixture's black border is test data, not a device frame.

## Questions to Consider
Should real covers keep their trim size on the plinth? Should a coverless card's caption carry what the stand-in can't (format, series)?
