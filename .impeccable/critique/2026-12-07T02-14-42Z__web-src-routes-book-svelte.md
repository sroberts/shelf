---
target: Book page delete flow
total_score: 28
max_score: 40
na_heuristics: 
p0_count: 0
p1_count: 1
target_identity: "file:/Users/sroberts/Developer/shelf/web/src/routes/Book.svelte"
target_fingerprint: "sha256:fa41711d971aa22bc748734ae61b047882c7b6f02ecc18769ed48ab89504fb9d"
target_path: /Users/sroberts/Developer/shelf/web/src/routes/Book.svelte
timestamp: 2026-12-07T02-14-42Z
slug: web-src-routes-book-svelte
---
Method: dual-agent (A: design review · B: detector + browser). Pass 3 of the web-app-review polish loop (pass 2 also scored 28/40).

| # | Heuristic | Score | Key issue |
|---|---|---|---|
| 1 | Visibility of system status | 3 | Deleting… label and inline alert work; focus fell to body after a failure (fixed after scoring) |
| 2 | Match system / real world | 3 | Error said "Book 7" and toast said "shelves.toml" (reworded after scoring) |
| 3 | User control and freedom | 3 | Confirm stays live after a permanent refusal |
| 4 | Consistency and standards | 3 | Success toast dropped the "with removal on" condition (reworded after scoring) |
| 5 | Error prevention | 3 | UI can't tell a book outside the library will be refused until it asks |
| 6 | Recognition rather than recall | 3 | Prune option quoted by its label, truncated, lives on another page |
| 7 | Flexibility and efficiency | 2 | One book at a time; bulk delete is CLI-only |
| 8 | Aesthetic and minimalist design | 3 | Calm two-tier copy; ghost trigger indents on its own row on phone |
| 9 | Error recovery | 2 | Error visible inline; retry offered after a permanent 409 |
| 10 | Help and documentation | 3 | Reader note is good contextual help |
| **Total** | | **28/40** | Good (70%) |

Detector: 0 findings in Book, Confirm, Reading, Shelf. Overlay: the pre-existing nested-cards false positive on the cover plate only. axe: 0 serious/critical in page, dialog and error states. No duplicate ids.

Remaining priority issues
- [P1] A permanent refusal (409) keeps "Delete book" as a live retry and the body still promises removal. Fix: mark terminal errors; hide confirm, relabel Cancel "Close".
- [P2] Expose whether a book is inside the library (`in_library`) so the trigger can be replaced with the shelf rm instruction up front.
- [P3] Return to the referring library view after delete instead of "/".
- [P3] Optically align the ghost trigger when it wraps on phone.

Fixed after scoring: focus returns to the confirm button after a failure; the reader note is part of aria-describedby; refusal, partial-success and success copy reworded; "shelf" lowercase in the connection error.
