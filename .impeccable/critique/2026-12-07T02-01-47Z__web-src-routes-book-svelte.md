---
target: Book page delete flow
total_score: 23
max_score: 40
na_heuristics: 
p0_count: 1
p1_count: 2
target_identity: "file:/Users/sroberts/Developer/shelf/web/src/routes/Book.svelte"
target_fingerprint: "sha256:60c5ca8dba38540b8340378700bd1170f3f5576b8b1d6b516e6965c27263934c"
target_path: /Users/sroberts/Developer/shelf/web/src/routes/Book.svelte
timestamp: 2026-12-07T02-01-47Z
slug: web-src-routes-book-svelte
---
Method: dual-agent (A: design review · B: detector + browser)

| # | Heuristic | Score | Key issue |
|---|---|---|---|
| 1 | Visibility of system status | 2 | No "Deleting…" state; Cancel/Escape live mid-request |
| 2 | Match system / real world | 3 | "a sync with prune on" is jargon in the web UI |
| 3 | User control and freedom | 2 | No undo; lands on Library, not where the user came from |
| 4 | Consistency and standards | 2 | Three destructive treatments; "Delete" vs "Delete shelf"; toast doesn't say what survived |
| 5 | Error prevention | 3 | Confirm defaults to Cancel; nothing book-specific (position, reader) |
| 6 | Recognition rather than recall | 3 | Title named; path not |
| 7 | Flexibility and efficiency | 2 | No bulk delete |
| 8 | Aesthetic and minimalist design | 2 | Full-weight danger pill competes with Download; orphans on phone |
| 9 | Error recovery | 1 | Partial failure (file gone, shelves.toml not saved) shows as an error and strands the user on a dead page |
| 10 | Help and documentation | 3 | Prune unexplained |
| **Total** | | **23/40** | Acceptable |

Detector: Book.svelte and Confirm.svelte clean (0 findings). Overlay: 1 pre-existing `nested-cards` on the cover plate (false positive: a rendered book object). axe: 0 serious/critical on page and dialog. No console errors.

Priority issues
- [P0] Delete dialog's accessible name is "Clear the reading position?": both Confirm instances hard-code id="confirm-title". Fix: unique id per instance, aria-describedby on the body.
- [P1] Partial failure path reports failure though the file is gone; retry 404s. Fix: report success with a warning; treat 404 as already gone.
- [P1] Copy omits the reading position (principle 1) and says "prune" in CLI terms. Fix: name the stored position; use the UI's own label for prune.
- [P2] Action-row hierarchy: danger pill matches Download's weight and wraps alone on phone. Fix: ghost danger-text, "Delete book".
- [P2] In-flight state and vocabulary: "Deleting…" label, block Cancel/Escape while busy; toast says what survived.

Persona red flags: Alex (no bulk delete, loses filter context), Sam (wrong dialog name, no describedby), Casey (rare action prominent in thumb zone, unclear busy state on slow links).
