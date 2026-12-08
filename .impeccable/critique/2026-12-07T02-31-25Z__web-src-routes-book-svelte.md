---
target: Book page delete flow
total_score: 32
max_score: 40
na_heuristics: 
p0_count: 0
p1_count: 1
target_identity: "file:/Users/sroberts/Developer/shelf/web/src/routes/Book.svelte"
target_fingerprint: "sha256:aaf62f3751cc27b905e48ed779d9096cbb83170d89f3b84b8b706d5318f96edf"
target_path: /Users/sroberts/Developer/shelf/web/src/routes/Book.svelte
timestamp: 2026-12-07T02-31-25Z
slug: web-src-routes-book-svelte
---
Method: dual-agent (A: design review · B: detector + browser). Targeted pass 4, run at the user's request after the loop stalled at 28/40.

| # | Heuristic | Score | Key issue |
|---|---|---|---|
| 1 | Visibility of system status | 3 | Busy label and toast work; toast was lost when back left the app (fixed after scoring) |
| 2 | Match system / real world | 3 | Prune option quoted by a truncated label |
| 3 | User control and freedom | 3 | Returns to the originating view; back could exit shelf (fixed after scoring) |
| 4 | Consistency and standards | 3 | Command shown in code on the page, in quotes in the alert |
| 5 | Error prevention | 4 | Delete hidden where the server would refuse; per-book consequences; Cancel default |
| 6 | Recognition rather than recall | 3 | id:N command shown where needed; prune option half-named |
| 7 | Flexibility and efficiency | 3 | Full keyboard path; CLI escape hatch |
| 8 | Aesthetic and minimalist design | 3 | Final state keeps the question text above the refusal |
| 9 | Error recovery | 3 | Final vs retryable errors distinguished with correct focus; 500 text bare (fixed after scoring) |
| 10 | Help and documentation | 3 | Consequences and CLI route explained inline |
| **Total** | | **32/40** | Good (80%) |

Detector: 0 findings in Book.svelte and Confirm.svelte; overlay only the pre-existing nested-cards false positive on the cover plate. axe: 0 serious/critical in all states (outside-library page, dialog, 409 final, 500 retry). No duplicate ids.

Fixed after scoring: back navigation after a delete and the page's back link go back only to an entry shelf pushed (router depth in history.state), never out of the app; a bare 500 reads "Something went wrong on the server. Try again, or check shelf’s log."

Remaining (P3): final state keeps the question framing; command quoted in the alert vs code on the page; focus after a successful delete lands on body.
