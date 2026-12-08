---
target: BookGrid card and list
total_score: 26
max_score: 40
na_heuristics: 
p0_count: 0
p1_count: 1
target_identity: "file:/Users/sroberts/Developer/shelf/web/src/components/BookGrid.svelte"
target_fingerprint: "sha256:d1b4937066b8d1412fcf01fd0147a9fc72150897b689cea9d55b9ca7bbc5f7c9"
target_path: /Users/sroberts/Developer/shelf/web/src/components/BookGrid.svelte
timestamp: 2026-12-08T05-34-53Z
slug: web-src-components-bookgrid-svelte
---
Method: dual-agent (A: design review · B: detector + browser). Pass 3 re-critique.

Score 26/40 (scorer variance around 26–28 across passes). Heuristics: 1:3 2:3 3:2 4:3 5:2 6:3 7:2 8:3 9:3 10:2.
Detector: 0 findings (CLI + 7 views). axe: 0 violations light/dark; role=list exposed in Chromium and WebKit.

Fixed after this run: duplicate path now truncates the folder, keeps the file name, has a title tooltip; screen-reader names gain ", by" and ", file" boundaries.

Remaining:
- [P2] Shelf "Take off" acts with no undo, drops focus, aria-label fails Label in Name (Shelf.svelte, outside this diff).
- [P2] Grid author line clamps away a second author.
- [P3] Covers resize from 2:3 to their own ratio on load; server could send cover dimensions.
- Minor: "Unknown author" noise on PDF/XTC; list rows stretch to full width at 1280; dark-mode plinth hover faint.
