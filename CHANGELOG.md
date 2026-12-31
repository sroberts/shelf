# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).

## [Unreleased]

### Added
- Deliveries: queue a book for a reader account, and the reader fetches it from the catalog the next time it checks in, with no sync and no need for the reader to be awake when you queue it. `shelf deliver BOOK [--account NAME]` queues an EPUB, and `shelf deliveries` lists the queue with each book's status (pending, sent, delivered); `shelf deliveries cancel ID` takes one off. The reader's side is `GET /opds/deliveries`, an OPDS feed of its account's waiting books, and `POST /opds/deliveries/{id}/ack` to confirm each one it saved. Both are signed in even with `--open-catalog`. REST gains `/v1/deliveries`, MCP gains `deliver_to_reader`, `list_deliveries` and `cancel_delivery`, and `/v1/me` reports a `deliveries` feature. The queue lives in `progress.db`, follows a book through metadata edits, and goes with an account when it's deleted.
- Auto-delivering shelves: `shelf shelf deliver-to SHELF ACCOUNT` (or `--deliver-to` on `shelf shelf create`, or `deliver_to` in `shelves.toml`) queues every EPUB on a shelf for a reader account, once, as it joins the shelf. A query shelf such as `series:Mail` then forwards each newsletter to the reader as it arrives. `shelf serve` checks after every scan and import, and every 15 minutes. A book the reader already confirmed is never sent again, so deleting it on the reader keeps it deleted. `--off` stops a shelf delivering. `shelf shelf ls` and `/v1/shelves` show where each shelf delivers.
- `reader_account` on a `[[device]]` links a configured device to the reader account it signs in with. `shelf sync` then finds the books that reader fetched for itself under `/Shelf` and leaves them there: it doesn't upload a second copy when the shelf you sync also holds one, report them as unknown files, or delete them under `--prune`. Auto-delivery likewise skips books a sync already put on that reader.
- Morning brief: with `[brief] time` set, `shelf serve` gathers the last day's imported mail into one EPUB each morning and queues it for the reader. Each issue gets its own section with its summary, or an excerpt when it has none. With an LLM configured, an overview of the day comes first. Briefs land under `Briefs/`, one per day, and a day with no mail builds nothing. `shelf brief` builds one by hand.
- The morning brief can be set up and built from every interface, not only `config.toml`: a **Morning brief** section on the web UI's Readers page, a **Brief** screen in the TUI (`4`), `shelf brief config`, `get_brief`, `update_brief` and `build_brief` over MCP, and `/v1/brief` over REST. Each shows when the next brief is due, which account it goes to, and what would stop it. Changes are saved to `config.toml` with your comments kept, and a running `shelf serve` uses them without a restart. `/v1/me` reports a `brief` feature.

## [0.8.0] - 2026-12-09

### Added
- A reader in the web UI. **Read** on a book page opens EPUB, TXT and XTC books in the browser, paged, with a table of contents, search inside the book, text size, font, spacing, margins and light, sepia or dark pages. Your place syncs with the e-reader through the same progress sync the reader uses: open a book on the web and it starts where you left off on the reader, with a **Go back** to the web's own place, and the reader picks up where you stopped on the web.
- Highlights and notes in the web reader, kept in shelf (the reader's sync does not carry them), and a **Define** for a selected word from the offline dictionary.
- `shelf search-in BOOK PHRASE…` finds a phrase inside an EPUB, and `shelf highlights BOOK` lists the highlights and notes saved in it. MCP gains `search_in_book`, `define_word` and `list_highlights`; REST gains the reader's endpoints (`/v1/books/{id}/read`, `/search`, `/position`, `/highlights`, `/pages/{n}`, and `/v1/define`).
- An offline English dictionary. `shelf dict install` downloads Open English WordNet 2025 (CC BY 4.0) once into shelf's data directory and verifies it, and `shelf define WORD…` (or `--json`) looks words and phrases up without the network, finding the base form of inflections such as "geese" and "ran".

### Fixed
- Reading progress now shows for books sent optimized or converted from PDF. The reader reports progress for the file it holds, whose bytes differ from the library's, so shelf records that file's KOReader document id in the sync manifest and matches progress through it in the CLI, TUI, web UI and MCP. Books already on a reader gain the id on their next sync without being re-uploaded or moved. Clearing a book's progress clears it under every id.

## [0.7.0] - 2026-12-09

### Added
- Taking a book off a shelf can be undone from the message that confirms it, and puts the book back where it was.
- Books in the API carry `cover_width` and `cover_height`, the stored cover's size.

### Changed
- A cover is drawn at its own shape from the start, so nothing around it moves when the image arrives.
- A book without an author no longer says "Unknown author" on its card, list row or stand-in cover; a PDF or XTC shows its format alone. The book page still says it.
- A card with several authors gives them two lines, so a second author is not cut off unseen.
- The library's list view is capped in width on a wide screen rather than stretching each row.
- Hovering a book in dark mode visibly lightens its plinth.
- The index migrates in place to record cover sizes, rather than being rebuilt: shelves and covers are kept, and nothing is rescanned.

### Fixed
- After "Take off" on a shelf, keyboard focus moves to the next book's button rather than being lost, and the button's accessible name starts with its visible words.

## [0.6.0] - 2026-12-08

### Added
- PDF and XTC books get covers too. An XTC's cover is its first page, as on the reader's sleep screen. A PDF's is the picture filling its first page, as in scanned books and most ebook PDFs; a PDF that opens on typeset text, or on a landscape page, keeps the typeset stand-in. Books already in the library get theirs on the next scan.
- The library shows a real cover at its own shape (a scanned page or an XTC page is not a 2:3 paperback), without the spine fold on page-shaped covers. Where the same file is indexed at two paths, both cards and rows show the path, since only one copy is likely pinned on the reader.

### Changed
- A PDF's cover must also be free of visible text on its first page, so a slide or a brochure with its title over a background picture keeps the stand-in, while a scan with an invisible OCR layer still gets its cover. Rotated scans are turned upright, and PDFs with only an owner password (print or copy restrictions) get covers too. A crafted PDF can no longer make a scan use gigabytes of memory.
- Book lists no longer load each cover image from the index; the TUI's detail panel loads the cover of the book under the cursor in the background, including after a resize. Editing or uploading a book no longer waits on filling in the covers of the rest of its folder.
- The library's list view puts series, format (when not EPUB) and year on the author line, leaving progress and size as its only columns; on a phone a title may wrap to two lines. Cards and rows no longer stay lifted or tinted after a tap on a touch screen, and keyboard focus lifts a cover as hover does.

### Fixed
- Screen readers no longer hear a book's reading progress before its title in the library grid, and Safari announces the library as a list.
- Covers load faster and the library feels responsive while they do. A cover is now kept by the browser until its book changes, instead of being re-checked with the server on every page, and one still on its way shows as an empty book with a slow sheen rather than a blank.

## [0.5.0] - 2026-12-07

### Changed
- Book covers are extracted whenever a book is indexed: by `shelf scan`, `shelf serve --scan`, uploads, mail import, `shelf import`, the TUI and a metadata edit. Most books used to show the typeset title stand-in because only `shelf scan --covers` extracted them. A library indexed before this gets its covers on its next scan, once; `shelf serve --scan` does it in the background at startup. `shelf scan --no-covers` skips them for a faster first scan, and `--covers` is still accepted.
- Cover thumbnails in the index are JPEG rather than PNG, about a sixth of the size, so covers for a whole library stay small. Covers stored as PNG by an earlier `shelf scan --covers` are still served, with their own type.

### Fixed
- Editing a book's metadata, or any rescan that skipped covers, no longer erases a cover already in the index.

## [0.4.1] - 2026-12-07

### Fixed
- Book titles in the web UI's grid are no longer cut off by the author line in Safari and every iPad browser. WebKit sized the title too short, so only the top of each title showed.

## [0.4.0] - 2026-12-07

### Added
- Books can be deleted from the web UI (Delete book on the book's page, behind a confirmation that names its reading position), the REST API (`DELETE /v1/books/{id}`) and MCP (`delete_book`, which only names the book unless called with `dry_run: false`). As with `shelf rm`, the file is removed from disk, the book leaves every manual shelf, and a copy already on a reader stays until a sync with prune. A book indexed from outside the library folder is refused; `shelf rm` still removes it, and its page says so in place of the button (`GET /v1/books/{id}` reports `in_library`).

### Fixed
- Web UI confirmation dialogs announce their own title to screen readers. Pages with more than one (Readers, a book's page) named every dialog after the first, so deleting a reader account was announced as a different question. While a confirmed action runs, its dialog now says so and cannot be dismissed.

## [0.3.0] - 2026-12-01

### Added
- Under Outpost (spec v0.9.11), a sync started from the web UI or MCP notifies the person who started it when it finishes or fails, through Outpost's push notifications. Previews and cancelled syncs send nothing, and the text carries only the reader's name and counts.
- The web UI wears the operator's Outpost theme behind the login gateway, with the Showroom design as its fallback everywhere else. Light and dark follow the theme's mode, including a theme fixed to dark on a device set to light.
- Log lines about a request carry the gateway's `X-Outpost-Request-Id` as `request_id`, and so do the log lines of a sync that request started.

### Changed
- An identity token is bound to shelf by its `svc` claim. `aud` is checked only when Outpost gives no `OUTPOST_SERVICE`, so shelf keeps working when Tailscale renames its node.

## [0.2.0] - 2026-11-30

### Added
- `shelf rm` and `shelf delete` commands to remove books from both the index and filesystem with interactive confirmation, `--yes` / `-y`, `--dry-run`, and `--quiet` flags.
- `DeleteBook` and `DeleteBookByID` methods in `internal/library` for deleting books from the database and removing their files from disk.
- `PruneEmptyDirs` helper in `internal/library` to clean up empty parent directories up to the library root upon book deletion.
- Books can be referred to by index id as `id:42` in `shelf rm`, `shelf delete`, `shelf meta`, `shelf shelf add` and `shelf shelf remove`. `shelf meta` shows the id, and JSON output from `shelf ls`, `shelf meta` and `shelf shelf show` includes it as `id`.
- The TUI can add a network device: press `n` on the Devices screen, prefilled from a discovered device under the cursor. The device is appended to `config.toml` as a `[[device]]` block, leaving existing content and comments untouched, and is usable without restarting.
- `shelf serve` conforms to the Outpost service spec (v0.9.4): `GET /up` healthcheck, `--port` and `OUTPOST_PORT` binding loopback only, all state under `OUTPOST_STORAGE_DIR`, JSON log lines with levels, and a shutdown held under Outpost's ten-second SIGKILL deadline. Behind Outpost's login gateway the OPDS catalog accepts a verified `X-Outpost-Identity` token in place of a password.
- `shelf serve --scan` re-indexes the library in the background at startup.
- `shelf serve` offers a JSON REST API under `/v1` (described by an OpenAPI 3.1 document at `/v1/openapi.json`) and an MCP server at `/mcp` (Streamable HTTP), both authenticated with a shelf account or an Outpost identity. They search, browse and download books, manage manual shelves, and report stats and reading progress.
- Under Outpost, `shelf serve` uses the operator's System 1 model to classify each book's genre once, keeping the answers in `ai.db`. It also imports mail sent to its Outpost addresses as EPUB books under `Mail/`, with an LLM-written description when a model is available. `--no-ai` and `--no-mail` turn these off.
- A web UI at `/` on `shelf serve` (Svelte, embedded, installable as a PWA). It can browse and search the library, upload books, edit EPUB metadata, create, fill and delete shelves, see and clear reading progress, and add readers, then preview, run and watch syncs to them. It is a client of `/v1` with no private endpoints.
- New API routes, each with a matching MCP tool:
  - `GET /v1/me`.
  - `POST /v1/books` (upload).
  - `PATCH /v1/books/{id}` (metadata).
  - `GET /v1/books/{id}/cover`.
  - `POST` and `DELETE /v1/shelves`.
  - `DELETE /v1/progress/{id}`.
  - `GET` and `POST /v1/devices`.
  - `POST /v1/devices/{name}/sync`, with jobs under `/v1/jobs`.
- Syncs started from the API run as one job per device and can be cancelled. They never repath. An MCP `sync_to_device` call only plans unless `dry_run` is false.
- CLI: `shelf genres`, `shelf stats`, `shelf progress` / `progress clear`, `shelf mail`, `shelf devices add`, `shelf ls --genre`, genre in `meta` and `--json`, and `shelf skill show|install`, which installs an agent skill describing the CLI.
- TUI: edit metadata (`e`), add to or remove from a shelf (`+`/`-`), clear a reading position (`x`), delete (`d`), and import (`I`) from the library screen. The detail panel shows genre, and which device reported the reading position and when.
- Reader accounts can be created from the web UI (**Readers → Reader accounts**), the API (`/v1/accounts`) and MCP (`create_reader_account` and friends), as well as the CLI. Each can generate a password that is easy to type on the reader and strong enough for Tailscale Funnel, shown once with the reader's full setup. `shelf user add` and `shelf user passwd` take `--generate` and `--url`.
- Accounts have roles. A reader account (the default, and every account the reader registers itself) opens only the catalog and progress sync; an admin account also opens the web UI, API and MCP. `shelf user add --admin` makes one and `shelf user role NAME admin|reader` changes one. Accounts from before roles stay admins. Under Outpost's gateway, people sign in through Outpost and need no admin account.
- Failed sign-ins are limited per client address (10 in 15 minutes) across the catalog, progress sync and the API, since the reader's paths may be on the internet through Funnel. Behind a local proxy (Outpost's gateway or Funnel), the address is read from `X-Forwarded-For`, and that header is trusted only from loopback.
- A metadata edit carries a book's AI genre over to its new hash, so it is not classified (and paid for) twice.
- `outpost.toml` descriptor, attached to each release with a `SHA256SUMS` file, so `outpost add` can install and verify shelf.

### Fixed
- Syncing to a reader on firmware 1.6.1 no longer fails with "Directory listing failed" when the destination folder does not exist yet. That firmware answers a missing folder with a 500 rather than an empty list; shelf now checks the parent folder, treats a genuinely missing folder as empty and creates it, and still reports a folder that exists but cannot be read.

### Changed
- `shelf serve` answers `/` with the web UI instead of kosync's plain-text help page. Progress sync's own paths (`/users/*`, `/syncs/*`) are unchanged.
- State-changing requests to `shelf serve` whose `Origin` or `Referer` names another host are refused with 403. The reader sends neither header and is unaffected.
- The TUI is built on Bubble Tea v2, Lip Gloss v2 and Bubbles v2. Bubble Tea v1 queried the terminal's background colour at package init, so every CLI command, `shelf version` included, sent an escape sequence to the terminal and waited up to five seconds for a reply some terminals never send. The query now runs only when the TUI starts.

## [0.1.0] - 2026-09-14

### Added
- Comprehensive test coverage for `internal/target` package.
- End-to-end integration test suite in `cmd/shelf/e2e_test.go` verifying CLI workflows and command execution with isolated test environments.
- Static analysis configuration with `.golangci.yml`.
- Multi-stage CI pipeline with concurrency cancellation, `golangci-lint`, `govulncheck` security audit, and code coverage artifact tracking.
- Automated multi-platform CD release workflow on tag push in `.github/workflows/release.yml`.
- Dependabot configuration for automated weekly Go module and GitHub Action updates.

### Changed
- Streamlined `README.md` to focus on user-facing features, installation, and commands, removing internal development milestones and firmware trivia.

### Security
- Upgraded `golang.org/x/image` to v0.46.0 to resolve vulnerability GO-2026-6222.
