# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## What this is

`shelf` manages an EPUB library on disk and syncs it to a CrossPoint e-reader (Xteink X3/X4) over
the firmware's HTTP + WebSocket API. Go, no cgo, single static binary. `spec.md` is the design
document and the CrossPoint compatibility contract; read the relevant section before changing
anything in `internal/device` or `internal/sync`.

## Commands

```sh
go build -o shelf ./cmd/shelf            # the actual binary
go build ./...                           # compile check only — writes no binary
go vet ./...
go test ./...
go test -race ./...                      # what CI runs
gofmt -l .                               # must print nothing; CI fails on any output

go test ./internal/sync/                 # one package
go test ./internal/sync/ -run TestPathPinning -v
```

Golden TUI frames (`internal/tui/testdata/*.golden`) are regenerated, never hand-edited:

```sh
go test ./internal/tui/ -update-golden
```

Hardware tests are build-tagged and skip without a device:

```sh
SHELF_TEST_DEVICE=crosspoint.local go test -tags hardware ./internal/...
```

`internal/epub` runs `epubcheck` as an independent validator when it is on `PATH`, and skips
otherwise. Installing it (`brew install epubcheck`) is worth it when touching `epub/write.go`.

Run tests from the repo root — several use `testdata/` via relative paths.

## Architecture

Data flows one direction: **files on disk → index → planner → executor → device.** Nothing flows
back the other way; the device is a dumb, path-stable target.

- `internal/epub` — parse and rewrite EPUB metadata in place. Read-lenient, write-conservative.
- `internal/library` — SQLite index, scan, search, shelves, import, naming templates.
- `internal/device` — HTTP client, discovery, WebSocket upload, firmware gating.
- `internal/convert` — PDF to EPUB, compiled in, cached and quality-assessed.
- `internal/cover` — covers for formats that do not declare one: an XTC's first page (layout read off
  the firmware's `lib/Xtc`, read-only), and the picture filling a PDF's first page. Nothing renders a
  PDF page, so a PDF opening on typeset text, or on any visible text, keeps the stand-in;
  only what page 1 draws with `Do` counts, and its content decodes within one shared budget.
  `pdftest` writes the one-page PDFs its tests use. It uses pdfcpu directly (already
  compiled in through decant): read only the first page, never `ReadValidateAndOptimize`, which
  walks the whole document; recover pdfcpu's panics; keep `model.ConfigPath = "disable"`.
- `internal/kosync` — KOReader progress sync: document ids, store, and an embedded server.
- `internal/dict` — offline English dictionary: Open English WordNet in WNDB format, pinned by
  SHA-256 and installed into `Paths.DictDir()`. Index files are binary-searched on disk, never
  loaded; keep it that way for small hosts. Show `dict.Attribution` with definitions (CC BY 4.0).
- `internal/opds` — the library published as an OPDS 1.2 catalog, served by `shelf serve`.
- `internal/sync` — manifest, planner, executor.
- `internal/sdcard` — the same `sync.Transport` over a mounted card, for syncing without Wi-Fi.
  The reader's USB-C is a serial console, not mass storage (the ESP32-C3 has no USB-OTG), so
  taking the card out is the only offline path. With no firmware in between, every guard the HTTP
  client gets for free is enforced here: protected paths, write-then-rename, ENOSPC mapped to
  `device.ErrDiskFull` so the executor still aborts, and NFC on the walk so a Mac does not see
  every accented book as new.
- `internal/outpost` — what `shelf serve` needs to run under Outpost: its environment, verifying
  the gateway's signed identity token, and the cross-origin write guard. The contract is
  `outpost-service-spec.md` v0.9.11 in the outpost repo; read it before changing `cmd_serve.go`.
- `internal/api` — the REST API under `/v1`, its OpenAPI document, and the MCP server at `/mcp`,
  both thin layers over one `Service`. `TestOpenAPIMatchesRoutes` fails if `openapi.json` and the
  route table disagree. Add a route to both, or the test tells you which one you forgot.
- `internal/ui` — the built web UI (`web/`, Svelte + Vite) embedded with `go:embed`, served at `/`
  with client-side routing. Without a build it serves a "UI not built" page; nothing else depends on it.
  Its reader (`web/src/routes/Read.svelte`, `web/src/lib/reader/`) renders EPUB chapters itself: a
  book's XHTML is untrusted, so it is parsed with DOMParser, stripped of scripts, handlers and
  outward URLs (`sanitize`), and imported into a frame with `script-src 'none'` and no request off
  the origin. The frame keeps `allow-scripts` only so the reader's own listeners fire in it.
  `/v1/books/{id}/read/{path}` sends a `sandbox` CSP, so a chapter opened by its URL never runs as
  shelf. Positions are KOReader XPointers (`internal/epub/xpointer.go` and `xpointer.js` must
  agree: text offsets are code points within the k-th text node) written through the progress store
  as device "shelf web", under every document id the book is known by. Highlights live in
  `progress.db` (not disposable), keyed by book SHA-256, and move with a metadata edit.
- `internal/syncrun` — one whole sync (open, list, prepare, plan, execute, save the manifest) for
  callers that are not a terminal. `shelf serve` runs it as jobs for the web UI and MCP.
- `internal/ai` — the operator's AI models through Outpost (spec §15): a client, the genre
  classifier, and `ai.db`.
- `internal/mailbox` — mail through Outpost (spec §16): newsletters become EPUBs in the library.
- `internal/target` — resolves a `config.Device` to whichever transport it names, plus the label
  used in messages. Both the CLI and the TUI go through it; neither builds a client directly.
- `internal/tui` — Bubble Tea frontend over the same internal API the CLI uses. `header.go` is the
  always-visible library summary, `detail.go` the right-hand panel for the book under the cursor.
- `cmd/shelf` — flag parsing and dispatch. Bare `shelf` opens the TUI.

### The three invariants

Everything else is detail. These are the reasons the project exists, and breaking one silently
destroys user data.

**1. Path pinning.** Once a book occupies a device path, that path is frozen in the manifest.
`internal/sync/plan.go` takes the destination from the manifest entry, *never* from the current
naming template. Every rename, move, and re-upload clears the firmware's `.crosspoint` cache for
that book, which destroys its reading position. Recomputing a destination for an already-pinned
book is the single worst bug you can introduce here. Repathing happens only under an explicit
`--repath`, which enumerates every book that will lose its place.

**2. The index is a cache.** `index.db` is derived from files on disk and may be deleted at any
time. The only state that cannot be reconstructed is shelf definitions, which is why they are
written to `shelves.toml` *first* and mirrored into SQLite second.

**3. Uploads are serialized in the client, not the caller.** The firmware accepts exactly one
upload at a time. The mutex lives in `device.Client` so no future concurrent planner can violate
it. The executor is serial by design, not by omission.

### Where the design pressure comes from

The device is an ESP32-C3 with ~380 KB usable RAM on Wi-Fi, and its API has real gaps:

- **No mtime, no checksum** in `/api/files`. Change detection is size-based, deliberately. Do not
  build anything that assumes otherwise — there is a test asserting the fields stay absent.
- **A missing directory returns `200 []`, not `404`** (1.4.1), **or `500 "Directory listing failed"`** (1.6.1),
  the same words a card that will not read produces. Stat the parent to test existence; `Client.List`
  does exactly that before calling a folder missing.
- **No resume.** The device deletes a partial file on disconnect, so a retry restarts at byte zero.
- **Dotfiles are hidden** from listings, which is why shelf's own state lives in a visible `/shelf/`.
- **`GET /api/settings` crashes firmware 1.4.1** and leaves the SD card unmounted. Nothing calls it;
  see `SettingsEndpointUnsafe` in `internal/device/compat.go` and upstream issue #2737.

`internal/device/testdata/` holds responses captured from real hardware, not hand-written JSON,
with the IP and filenames anonymized. When firmware and fixtures disagree, re-capture rather than
editing by hand.

### Testing shape

`sync/plan.go` is a **pure function** — no I/O, no clock, no randomness — which is what makes the
spec's decision table directly testable and guarantees `--dry-run` describes exactly what a real
run does. Keep it that way: if you need something in the planner, add it to `Input`.

`internal/device` tests run against a fake device (`fakedevice_test.go`) and a fake WebSocket peer
replaying every documented `ERROR:` string. Golden TUI frames compare ANSI-stripped output, since
color depends on terminal detection and would fail in CI for reasons unrelated to layout.

Two things the golden frames must stay free of, both learned the hard way. Fixture books carry an
explicit `AddedUnix` (`goldenAdded`), because `Upsert` stamps `time.Now()` on a zero value and the
detail panel prints the date — without it the frames encode the day they were generated and fail at
the next midnight. And `TestMain` pins `time.Local` to UTC, because that same date renders one day
earlier west of Greenwich and the frames would only pass on the machine that wrote them. The
detail panel also defaults to `GraphicsNone`; cover art is opted into by the root model after
terminal detection, so a CI terminal that happens to support sixel cannot inject escape sequences
into a frame.

### Four interfaces, one library

shelf is driven four ways: the CLI (for scripts and agents, with `--json`), the TUI (for people at a
terminal), the web UI and MCP (both through `shelf serve`). A capability added to one is added to
all four, or the gap is written down. The web UI is a client of `/v1` with **no private endpoints**,
so REST, MCP and the UI cannot drift apart. The UI's contract is `openapi.json`.

- **Nothing remote repaths.** `syncrun` never sets `Options.Repath`, and the API refuses the field.
  Moving pinned books is CLI-only, behind `--repath` and its list of reading positions lost.
- **Remote syncs are jobs**, one per device at a time, run on the server's background context and
  waited for on shutdown. A request never holds a sync open, because a first sync of a large
  library takes far longer than any proxy waits.
- **MCP `sync_to_device` and `delete_book` default to `dry_run`.** An agent's first call can only plan.
- **Deleting a book never touches a device.** `DELETE /v1/books/{id}` and `delete_book` remove the file and
  its index row as `shelf rm` does, and save `shelves.toml`. The reader's copy goes only through a planned sync with prune.
- **Uploads stream to `cache/uploads`** and are moved into the library by the naming template, like
  `shelf import --move`. A file whose hash is already indexed is refused, not added beside it.
- **Metadata edits never move a file**, and carry the book's AI genre to its new hash.
- **Only `shelf serve` writes `ai.db`.** The CLI and TUI read it if it exists and never create it.
- **`cmd/shelf/skill/SKILL.md` is embedded** and is what `shelf skill install` gives agents. Change
  it whenever a command or flag changes.
- TUI book actions are overlays in `internal/tui/actions.go` that capture every key and do their
  work in a `tea.Cmd`. Tests that open a text input use `settle`, not `runCmd`: the cursor blink
  is a command that never returns.
- Known gaps: the TUI cannot delete a shelf or choose `--prune` per sync (it follows config). The TUI
  has no reader, search inside a book or highlights; reading is the web UI's, and the CLI and MCP
  have the lookups (`search-in`, `highlights`, `define`). Deliveries are CLI, REST and MCP only for
  now: neither the web UI nor the TUI can queue or list them yet (`/v1/me` reports the feature for
  when the UI does).
- **Deliveries live in `progress.db`**, beside highlights, keyed by account and book SHA-256. The
  reader fetches them over the catalog (`internal/opds/deliveries.go`) and acks each one it saved;
  only the ack takes a delivery off the feed, because a complete send does not prove the reader
  kept the file. Admin-side rules (EPUB only, which account by default) are in
  `internal/api/deliveries.go`, and the CLI calls them too. The CrossInk side is designed in
  CrossInk's `docs/development/shelf-deliveries.md`.
- **Auto-delivery uses `EnqueueNewDelivery`, never `EnqueueDelivery`.** The manual form resends a
  confirmed book, which an after-every-scan pass would turn into a resend loop. `Service.AutoDeliver`
  is idempotent, and `shelf serve` runs it on import and on a 15-minute ticker.
- **Delivered books are pinned at sync time, not at ack time.** `syncrun.PinDeliveries` reads the
  account's confirmed deliveries and lists `/Shelf` (`sync.DeliveryDir`, the same FAT32 folder as
  `/shelf`). `sync.PinDelivered` matches by the offered name, ignoring case, else by the one file of
  the same size, and adds `Entry.Delivered`. Doing it at ack time would race a running sync's
  manifest save, and the reader cleans names on its side, so the exact path can't be predicted.
  Only pinned paths join the planner's device map, so nothing else under `/Shelf` can be pruned.
  Every sync path (CLI, `syncrun`, TUI) calls it.
- **The morning brief (`internal/brief`)** reads mail books by `Identifiers["shelf"]` (`mail:…`)
  and `AddedUnix`, not by series, because routes rename the series. It is keyed by its own
  identifier, `brief:YYYY-MM-DD`, rather than by file hash, because the LLM overview differs run
  to run. `Build` is idempotent per local day, and `brief.Schedule` catches up within `brief.CatchUp`
  of a missed time, at start only. The section layout is `epub.SimpleBook.Sections`; a book without sections builds
  byte for byte as before, keeping WriteSimple's determinism promise.
- **The brief's settings live only in `config.toml`.** `api.BriefService` is what the CLI, TUI, REST
  and MCP all call. It rereads the file every time and `Run` polls it, so an edit from another process
  reaches a running `shelf serve`; never cache them. `config.SetBrief` edits lines in place and
  refuses, leaving the file alone, if the result doesn't load as exactly the change asked for. A
  build runs in the background past `briefWait`, because an LLM can outlast `shelf serve`'s
  60-second write timeout.

## Conventions

- Device paths are `device.Path` (always forward-slash), local paths are `path/filepath`. The
  distinct type exists so the compiler catches a `filepath.Join` on a device path.
- Normalize paths and metadata to **NFC** before they touch the index or a manifest. APFS returns
  NFD, Linux usually NFC; without this a library scanned on both machines grows duplicate rows.
- Case-fold when detecting collisions. The device's SD card is FAT32 and case-insensitive
  regardless of host.
- Map new firmware error strings to typed errors in `device/errors.go` rather than matching text
  at call sites.
- Comments explain *why*, especially where the code looks odd because the firmware is odd.

## Anti-patterns

- **Never move a pinned book** outside an explicit `--repath`.
- **Never plan a directory deletion.** `--prune` removes files only; treating a directory as an
  orphan once nearly deleted the sync root.
- **Never write inside `/.crosspoint`, `System Volume Information`, or `XTCache`.** The guard is in
  `device/path.go` at the lowest layer so callers cannot route around it — keep it there.
- **No blocking I/O in a Bubble Tea `Update`.** Every device call and disk scan returns a `tea.Cmd`.
- **No writes to stdout/stderr from the TUI.** Those belong to the renderer; log to
  `$XDG_STATE_HOME/shelf/shelf.log`.
- **No mutexes in Bubble Tea models.** They are passed by value, so the lock is copied and protects
  nothing. Use channels drained by a `tea.Cmd`.
- Dependencies are kept deliberately small (each one is a future packaging problem). Ask first.

## Conversion and optimization

`sync` prepares books before planning (`internal/sync/prepare.go`): PDFs are converted, EPUBs are
optimized for the target panel, and each result is hashed. This runs *before* `Build` so
`plan.go` stays a pure function. Two rules govern the output, and both exist to protect pinning:

- **Identity is the library source.** `LocalBook.Path` and the manifest's `local_path` stay the
  file on disk in the library, never the cache artifact. `LocalBook.UploadPath` carries the bytes.
  Artifact paths move whenever the converter version or profile changes; if that path were the
  identity, the planner would see a new book, upload it beside the old one, and orphan a pinned
  file with someone's reading position in it.
- **The hash describes the bytes actually sent.** That is what makes an unchanged profile produce
  no churn and a changed one re-upload exactly the books it affected.

Optimization applies only where the bytes are an EPUB. A TXT is rendered natively by the firmware
and is not a zip, so running the optimizer over it fails to open the archive — and since a failed
book is dropped rather than fatal, that silently stops every TXT from syncing.


PDF conversion is **compiled in**, not shelled out to: `internal/convert` imports
[decant](https://github.com/sroberts/decant), which reconstructs reflowable EPUB 3 from a
text-layer PDF and ships a `crosspoint` profile whose numbers come from reading the firmware. It is
pure Go, so the static-binary and cross-compile invariants hold. This is the answer to the
dependency question in `spec.md` 14.6 — the best PDF path is no longer a Calibre component.

- **Conversion shells out to nothing.** `decant` is compiled in and reads PDF, which is the only
  format that needs converting: shelf indexes epub, txt, xtc, and pdf, and the firmware renders
  the first three directly. There is no PATH lookup, no subprocess, and no fallback chain. A test
  asserts every preset has a compiled-in implementation, and another runs a conversion with `PATH`
  emptied — reintroducing a subprocess would fail both.
- decant's module version is folded into the cache key, so upgrading it re-converts rather than
  serving artifacts the old version produced. `decantPinnedVersion` must track `go.mod`; a test
  enforces this, because a `go test` binary's build info carries no dependency list.
- Optimizer panel dimensions are filled in **only where they have a source**. The X4 is 480x800
  from decant; the X3 has never been measured and is deliberately zero, which makes downscaling a
  no-op while grayscale and recompression still apply. Do not guess one in.

### The document id is not what the documentation says

`internal/kosync` identifies a book by KOReader's partial MD5. The first sample offset is **0**,
not 256. KOReader computes `lshift(1024, 2*i)` for `i = -1..10` using LuaJIT's bit library, which
masks the shift count to five bits: `-2` becomes `30`, and `1024 << 30` overflows to zero.
CrossPoint's `KOReaderDocumentId.h` header comment documents 256 and contradicts its own
implementation. Getting this wrong produces no error — progress simply never matches. Pinned by
`TestOffsetsMatchKOReader`.

`progress.db` is **not** disposable, unlike `index.db`. The device pushes reading positions there
and keeps no synchronised copy. `shelf user rm` therefore says how many books it is about to
discard before it asks.

`shelf user` opens `progress.db` directly rather than talking to a running server, so accounts can
be managed whether or not `shelf serve` is up. WAL mode plus the store's busy timeout make the
concurrent access safe, and the server sees a new account on its next request — restarting it is
never necessary. `TestStoreToleratesASecondConnection` pins this.

### The OPDS catalog answers to the firmware's parser, not to the spec

`internal/opds/compat.go` is the contract, and every constant in it is read off
`lib/OpdsParser/OpdsParser.cpp` rather than out of the OPDS specification. Where they disagree the
firmware wins, because it is the client that has to render the feed. Four of those disagreements
are load-bearing:

- **62 entries per feed, maximum.** `MAX_ENTRIES = ENTRY_STORAGE_CAPACITY - 2`. Past it the parser
  stops collecting and sets a truncation flag the UI does not surface, so an oversized page does
  not fail — it silently drops books. `pageSize()` clamps rather than trusting its caller, and
  `TestPageSizeNeverExceedsWhatTheFirmwareReads` pins it.
- **`rel="search"` carries the `{searchTerms}` template inline.** Standard OPDS points that
  relation at an OpenSearch description document; the firmware never fetches one. Both links are
  emitted, and they coexist because the firmware only takes an href containing the placeholder.
- **Every href is an absolute path.** `UrlUtils::buildUrl` is not RFC 3986 relative resolution — it
  appends a relative href to the whole base rather than replacing the last segment, so a relative
  link means two different URLs depending on who reads it. A leading `/` is the one form both
  agree on.
- **The acquisition type is an exact `strcmp` against `application/epub+zip`.** No parameters, no
  prefix match. PDF and TXT entries are therefore invisible on CrossPoint; they are still
  advertised with their real types for other clients rather than mislabelled to sneak them past.

Field limits (title 160, author 120, id 128, href 768) are **byte** bounds applied to a
`std::string`, so the firmware will cut a multi-byte character in half. `truncateUTF8` truncates on
a rune boundary first so the device never has to.

`firmware_test.go` is a Go port of that parser, kept deliberately literal so it can be diffed
against the C++ when firmware moves. Feed tests assert what the device would *see*, not what the
XML means — a change that keeps the feed valid but stops the reader finding books fails there.

Two interactions to keep in mind. `http.ServeMux` percent-decodes `Request.PathValue` already, so
browse values are used as-is; unescaping a second time turned an author named `100% Cotton` into an
invalid escape and a 400. And exact-value browsing binds a SQL parameter through
`library.SearchOptions.Filter` rather than building query text, because the query lexer ends a
quoted string at the first matching quote with no escape — an author like `O'Brien "Bob"` cannot be
expressed in query syntax at all.

An OPDS download is **outside path pinning**. The firmware chooses the filename and folder, so the
file is not at the manifest's path and `--prune` sees it as an orphan. Nothing in shelf reconciles
the two routes today.

### Running under Outpost

`OUTPOST_STORAGE_DIR` set means supervised. `config.DefaultPaths` then roots every directory, and
the default library, inside it, ahead of `XDG_*`, because that directory is the only thing backup
and restore cover and `progress.db` cannot be rebuilt. `shelf serve` binds `127.0.0.1` from
`--port`/`OUTPOST_PORT` and refuses to start without one rather than reaching for the config's
`:8080`, which binds every interface. It logs JSON with no timestamp (Outpost stamps lines) and
keeps its shutdown at 8s, inside the 10s before SIGKILL.

- **`/up` touches nothing.** No database, no lock, no auth. It runs every 3s forever, and three
  failures restart the process, which would fix nothing a broken index caused.
- **Only the signed `X-Outpost-Identity` is trusted, never `X-Outpost-User`.** Any process on the
  machine can reach the loopback port and set the plain header. The catalog serves the whole
  library, which is exactly what a neighbour must not get by claiming a name.
- **Reader paths may be on the internet.** Under Funnel the public paths answer anyone. Password checks
  for the catalog, kosync and the API share one `kosync.Limiter`, keyed by client address, never by
  account, so a stranger cannot lock the owner's reader out. `ClientIP` believes `X-Forwarded-For` only
  from loopback. Generated passwords (`kosync.GeneratePassword`) are lowercase and grouped because
  they are typed on the reader; a chosen one must be 10 characters or more through the API.
- **Reader accounts are not admins.** `progress.db` keeps an `admins` table: admin is a grant, so an
  account made by an older shelf, by `/users/create`, or by the web UI's Reader accounts gets the
  catalog and progress sync only. `shelf serve`'s Basic check for the UI, API and MCP requires
  `IsAdmin`. Roles change only from the CLI (`shelf user role`), never from the web.
- **The reader never passes the gateway.** It has no browser. Its paths are `public_paths` in
  `outpost.toml`, where the gateway strips all identity, so kosync and OPDS keep their own auth
  under Outpost. `Identify` only ever adds a way in. It never replaces Basic.
- **`svc` binds an identity token to shelf, not `aud`.** `aud` is checked only when `OUTPOST_SERVICE` is
  unset (an older gateway): shelf cannot pin the host it is served at, because Tailscale renames a node
  whose name is taken after shelf has started.
- **Log with the request's context.** `outpost.WithRequestID` puts the gateway's `X-Outpost-Request-Id`
  in the context and `outpost.LogHandler` adds it as `request_id`, but only to lines logged with
  `InfoContext(r.Context(), …)` and friends. A sync job keeps the id of the request that started it.
  Public paths carry no id, by design.
- **Notifications go to whoever started a sync, and only an Outpost user.** `api.Caller.Outpost` is true
  only for a verified identity token; a shelf account's name may belong to someone else in Outpost.
  Lock-screen text carries counts and the reader's name, never a title or an error's detail.
- **The web UI follows the Outpost theme** (spec §18) only under the gateway: `ui.Handler` links
  `/.outpost/theme.css` ahead of shelf's CSS, and `tokens.css` reads every `--op-*` role with the
  Showroom as its fallback. Light and dark go through `light-dark()`, never a `prefers-color-scheme`
  block, so a theme fixed to dark on a light device stays dark. The primary button is `--primary`
  (ink), not `--accent`, which only marks things. Sizes, spacing, borders, focus, motion and
  icons read their `--op-*` tokens the same way; `web/test/outpost-theme.test.js` fails on a
  `--op-*` read with no fallback, a fixed transition time or a fixed focus ring. Icon sizes differ
  only under a theme (Lucide sets px attributes), so `theme.js` marks `<html data-outpost-theme>`
  before mount. The top bar's portal link and sign-out come from `/.outpost/frame.json`
  (`lib/frame.js`), fetched only when the theme is linked, so standalone shelf asks for nothing.
- **Stores open before the port binds.** They open and migrate first, so a refused connection
  during startup grace is the only "not ready" signal needed. `--scan` runs after binding, in the
  background, because the index is a cache and serving it partly filled is correct.

### AI and mail are enhancements, never dependencies

`ai.db` is **not** disposable, unlike `index.db`, and lives beside `progress.db` for the same reason:
every answer in it cost the operator a model call, and rebuilding the index must not mean paying
again. Answers are keyed by book SHA-256, so they survive a rebuild. No AI or mail failure may fail
the healthcheck or exit the process. A restart fixes neither, and the spec is explicit that it
costs in-memory state for nothing.

Mail dedupes on the EPUB's `urn:shelf:mail:<message-id>` identifier, not its hash. The description
is model output, so the same message rebuilt produces different bytes. Per message the order is
import, then save the cursor, then delete, so a crash can only ever re-deliver, never lose.

The MCP server is hand-written JSON-RPC, deliberately, rather than an SDK dependency. It is
stateless and answers every POST with `application/json`. GET is 405 because it offers no event
stream. It issues no `Mcp-Session-Id`, which is also what keeps it working through Outpost's portal
route, where `Set-Cookie` is dropped.

## Not built yet

WebDAV and mDNS discovery are designed in `spec.md` but unimplemented. WebDAV is refused rather
than ignored, in `config.Validate` — every path to a device builds its own client, so a
call-site guard is one the others route around, and the silent fallback was a sync that quietly
ran over WebSocket instead. The OPDS catalog serves library bytes as they are on disk, so a PDF
is offered as a PDF: conversion on the OPDS path would make the first download of a large PDF
block for minutes, and serving a cached artifact only when one happens to exist would make the
behaviour depend on whether a sync had run. Managing the device's own saved catalogs through
`GET|POST /api/opds*` is likewise not built. Font stripping is not implemented: dropping a font means removing its
manifest item and every `@font-face` rule referencing it, and a partial job produces an EPUB
`epubcheck` rejects. The TUI runs conversion inside its `tea.Cmd` with no progress shown, so a
large PDF looks like a hang. The spec's Settings screen is blocked upstream by the firmware crash
above.
