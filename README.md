# shelf

A fast terminal library manager for [CrossPoint](https://github.com/crosspoint-reader/crosspoint-reader) e-readers (Xteink X3 / X4).

Your filesystem is the library. The device is a path-stable sync target. The SQLite index is a derived cache you can delete at any time.

## Why

- **Filesystem-first:** Books live in a plain directory tree you can browse with standard tools like `ls`. No proprietary database locks up your files, and no `metadata.opf` sidecars clutter your folders.
- **Path stability:** CrossPoint clears its render and progress cache whenever a book is moved or renamed. `shelf` pins device paths permanently so metadata edits never reset your reading position.
- **No bloat:** Single static binary. No GUI dependencies, no Qt, no Python runtime, and no cgo.

## Features

- **Terminal UI & headless CLI:** Interactive TUI with cover art support (Kitty, Sixel, and unicode half-blocks) plus a headless mode (`--no-tui`) for scripting and automation.
- **Flexible sync transports:** Sync wirelessly over Wi-Fi (HTTP/WebSocket) or directly to a mounted microSD card for fast initial transfers.
- **Reading progress sync:** Built-in KOReader sync server to sync reading progress with CrossPoint devices.
- **OPDS catalog:** Built-in OPDS server to browse and download books directly from your reader or any OPDS client.
- **In-process PDF conversion:** Converts text-layer PDFs to reflowable EPUB 3 targeted at e-ink panels without needing Calibre or external tools installed.
- **Metadata editing & search:** Edit EPUB metadata in place and search using full-text queries and field filters.

## Installation

Requires Go 1.25 or later.

```sh
# Install directly
go install github.com/sroberts/shelf/cmd/shelf@latest

# Or build from source
go build -o shelf ./cmd/shelf
```

## Quick Start

1. **Scan your library:**
   ```sh
   shelf scan ~/Books
   ```

2. **Launch the TUI:**
   ```sh
   shelf
   ```
   - Navigate with arrow keys or Vim bindings (`j` / `k`)
   - `/` to search and filter
   - `Space` or `v` to select books
   - `s` to sync selected books to device
   - `i` to toggle the book detail panel
   - `Tab` to cycle views (Library, Devices, Sync)
   - `?` for help, `q` to quit

3. **Or run via CLI:**
   ```sh
   shelf ls author:"Le Guin"
   shelf sync --dry-run
   ```

## Syncing

### Over Wi-Fi

Discover and inspect devices on your local network:

```sh
shelf devices --discover
shelf sync
```

To save a device, add a `[[device]]` block to `~/.config/shelf/config.toml`, or press `n` on the TUI's Devices screen (`2`) to add one there. With a discovered device under the cursor, the form is filled in for you.

Use `shelf sync --dry-run` to preview planned transfers and disk usage before uploading.

### Direct via microSD Card

Syncing directly to the microSD card is much faster for large libraries or first-time syncs. Insert the card into your computer and add a device entry to your configuration file (`~/.config/shelf/config.toml`):

```toml
[[device]]
nickname = "card"
transport = "sd"
mount = "/Volumes/CROSSPOINT"
root = "/Books"
```

Sync as usual with `shelf sync`. Always safely eject the card before reinserting it into the reader.

## Reading Progress & OPDS Server

`shelf serve` runs both the KOReader reading-progress sync service and an OPDS catalog server.

```sh
# Create a user account
shelf user add <username>

# Start the server
shelf serve
```

- **Reading Progress:** In CrossPoint's sync settings, configure KOReader sync with the server address (`http://<this-machine>:8080`) and your user credentials. Set `[kosync] user` in your config to see reading progress in `shelf ls`.
- **OPDS Catalog:** Add `http://<this-machine>:8080/opds` in CrossPoint's OPDS browser settings. *(Note: CrossPoint's OPDS client only downloads EPUB files; other formats are filtered out by the device).*
- Additional server flags: `--open-catalog` disables OPDS password authentication, `--no-opds` disables the catalog endpoint, `--scan` re-indexes the library in the background at startup, and `--port N` listens on `127.0.0.1:N` only (for running behind a proxy; use `--listen` for the LAN).
- `GET /up` is an unauthenticated healthcheck that answers `200 ok` while the server is running.

### Deliveries

A delivery queues a book for a reader account, so the reader can pick it up on its own without a sync. `shelf deliver BOOK [--account NAME]` queues it, and `shelf deliveries` lists the queue with each book's status: `pending`, `sent` (the reader fetched it but hasn't confirmed it yet), or `delivered`. `shelf deliveries cancel ID` takes one off the queue. The API (`/v1/deliveries`) and MCP (`deliver_to_reader`, `list_deliveries`, `cancel_delivery`) do the same. Only EPUBs can be delivered.

The reader's side is under the catalog, signed in with its reader account, even with `--open-catalog`:

- `GET /opds/deliveries` is an OPDS acquisition feed of that account's unconfirmed deliveries, oldest first.
- `GET /opds/deliveries/{id}.epub` downloads one.
- `POST /opds/deliveries/{id}/ack` confirms the reader saved it, which takes it off the feed. The id is the tail of the entry's `<id>`, `urn:shelf:delivery:{id}`.

A delivery stays in the feed until it's confirmed, so a download that was cut off, or one the reader couldn't save, comes back next time. Reader firmware that checks in on its own is being designed in CrossInk; until then any OPDS client signed in with the account can fetch the feed.

A shelf can deliver on its own. `shelf shelf deliver-to Mail x4` queues every EPUB on the `Mail` shelf for `x4`, and keeps doing so as books join it. For a query shelf like `series:Mail`, that means each newsletter as it arrives. `shelf serve` checks after every scan and import, and every 15 minutes. Each book is queued once: one the reader confirmed is never sent again, even if you delete it there. `shelf shelf deliver-to Mail --off` stops it, and what's already queued stays queued. Setting `deliver_to = "x4"` on the shelf in `shelves.toml` does the same thing.

Turning delivery on for a large shelf queues all of it at once. The reader fetches a few books per check-in, so they trickle in.

If you also sync that reader, tell shelf which account it signs in with, so the two don't step on each other:

```toml
[[device]]
nickname = "x4"
reader_account = "x4"
```

With that set, `shelf sync` finds the delivered books the reader saved under `/Shelf` and treats them as already in place. It won't upload a second copy, call them unknown files, or delete them with `--prune`. Auto-delivery also skips books a sync has already put on that reader. A delivered book you delete on the reader is forgotten, not sent again.

### Morning brief

Every morning, `shelf serve` can gather the mail it imported over the last day into one book, the morning brief, and queue it for the reader. Set it up wherever you use shelf:

- **Web UI:** **Readers → Morning brief**
- **TUI:** the **Brief** screen (`4`), then `e` to edit and `b` to build today's now
- **CLI:** `shelf brief config --time 05:30 --account x4`, or `shelf brief config` to see the settings
- **MCP:** `get_brief`, `update_brief` and `build_brief`
- **REST:** `GET` and `PATCH /v1/brief`, and `POST /v1/brief/build`

They all edit the same table in `config.toml`, keeping your comments, and you can edit it by hand too. A running `shelf serve` picks up a change within 30 seconds, with no restart:

```toml
[brief]
time = "05:30"                  # local time to build it; leave unset to turn the brief off
timezone = "America/New_York"   # default: the server's time zone
account = "x4"                  # default: [kosync] user, or the only account
title = "Morning Brief"         # the date is appended
lookback = "24h"
```

Each issue gets a section with its title, its sender, and the summary written when it was imported, or the start of its text if it has none. With an LLM configured (the same `OUTPOST_AI_*` setup the mail summaries use), the brief opens with a short overview of the day. Without one, or if the call fails, it opens with a count of the issues instead. The issues stay in the library under `Mail/`; briefs land under `Briefs/` in the series `Briefs`.

There is one brief per day: a restart doesn't build a second. A day with no mail builds nothing. If shelf starts up to four hours after the brief time, it builds that day's brief straight away. Changing the time to one already past today starts it tomorrow. `shelf brief` builds today's brief by hand, which is handy for trying the settings. `--no-deliver` builds it without queuing it.

On a CrossInk reader with scheduled check-in, set **Morning Check** to an hour after the brief time, so the brief is waiting when you pick the reader up.

### Web UI

`shelf serve` also serves a web UI at `/`. Open the server's address in a browser and sign in with a shelf account; under Outpost's login gateway you're already signed in. From it you can:

- browse and search the library by author, series, tag, format and genre, and download books;
- drag files onto the page to add them to the library (EPUB, PDF, TXT and XTC, up to 512 MiB per upload), placed by the naming template just like `shelf import`;
- edit an EPUB's title, authors, series, tags and description. The change is written into the file, which stays where it is, so the book keeps its place on the reader;
- create and delete shelves, either saved searches or hand-picked, and add or remove books on hand-picked ones;
- see what you're reading: how far each book has got, on which device, and when. You can also clear a stale position;
- add a Wi-Fi reader, preview a sync, run it and watch its progress. Books already on the reader never move, and moving them (`--repath`) stays CLI-only, because it costs their reading positions.

It installs as an app on a phone (it's a PWA), and is a client of the same `/v1` API as everything else, with no private endpoints.

The UI is built with Svelte and Vite and embedded in the binary. Release builds include it. When building from source, build the UI first, or the binary serves a page saying it isn't built (the API, MCP and catalog work either way):

```sh
cd web && npm ci && npm run build && cd ..
go build -o shelf ./cmd/shelf
```

### API and MCP

The same server offers a JSON REST API under `/v1` and an MCP server at `/mcp`. Both take the same account as the catalog: HTTP Basic with a shelf account, or a signed-in Outpost user (see below). They're authenticated even with `--open-catalog`, because they can change the library. There are two kinds of account. A **reader account** opens only the catalog and progress sync: that's what the e-reader uses, what the web UI's Reader accounts section and `shelf user add` make, and what the reader gets if it registers itself. An **admin account** also opens the web UI, the API and MCP. Make one with `shelf user add --admin NAME`, or change a role with `shelf user role NAME admin|reader`. A reader's password is typed on the device and may cross the internet through Funnel, so keeping it to reader access means a leaked one can't upload, rewrite books or reset accounts. Under Outpost's gateway you sign in to the web UI through Outpost instead, and no admin account is needed. Accounts that existed before roles were added are admins.

- **REST:** search books (`GET /v1/books?q=author:"le guin"`); fetch, download, or get the cover of one (`/v1/books/{id}`, `/file`, `/cover`); upload books (`POST /v1/books`), edit their metadata (`PATCH /v1/books/{id}`) and delete them (`DELETE /v1/books/{id}`); browse authors, series, tags and genres; create, delete and fill shelves; read and clear reading progress (`/v1/progress`); list and add readers (`/v1/devices`) and sync to them as jobs you poll (`POST /v1/devices/{name}/sync`, `/v1/jobs/{id}`); library stats; and `GET /v1/me`, which says who you are and which features this server has on. The full description is at `GET /v1/openapi.json`, which needs no login.
- **MCP:** the Streamable HTTP transport at `/mcp`, with tools to search, read, edit and delete books (`search_books`, `get_book`, `update_book_metadata`, `delete_book`, `list_values`), manage shelves (`list_shelves`, `get_shelf`, `create_shelf`, `delete_shelf`, `add_to_shelf`, `remove_from_shelf`), and check reading progress (`reading_progress`, `clear_reading_progress`). Further tools sync (`list_devices`, `add_device`, `sync_to_device`, `get_sync_job`, `cancel_sync_job`) and give `library_stats`. `sync_to_device` only plans unless it's called with `dry_run: false`, so an agent shows you the plan before anything is sent. `delete_book` works the same way: without `dry_run: false` it only names the book it would delete.

Shelf edits made through either one are written to `shelves.toml`. If that write fails, the edit is undone.

### Running under Outpost

shelf follows the [Outpost service spec](https://github.com/sroberts/outpost/blob/v0.9.11/outpost-service-spec.md) (revision v0.9.11), and ships an `outpost.toml`, so it can be installed with:

```sh
outpost add https://github.com/sroberts/shelf
```

When `OUTPOST_STORAGE_DIR` is set, `shelf serve`:

- listens on `127.0.0.1:$OUTPOST_PORT` (or `--port`), and refuses to start without a port rather than falling back to binding every interface;
- keeps all of its state, including the config file, index, `shelves.toml`, `progress.db`, and the default library (`$OUTPOST_STORAGE_DIR/library`), inside the storage directory, so `outpost backup` and `outpost restore` cover everything. `--library` or `library_root` in `$OUTPOST_STORAGE_DIR/config/config.toml` can point it elsewhere, but a library outside storage is not backed up;
- logs one JSON object per line to stdout, with `level` and `msg`, and reports a fatal error as a JSON line on stderr before exiting non-zero;
- exits within ten seconds of SIGTERM;
- adds the gateway's `X-Outpost-Request-Id` to its log lines as `request_id`, including the log lines of a sync that request started, so one request can be followed from Outpost's log into shelf's.

If Outpost gives shelf its models and mail, `shelf serve` also uses them. Both are optional: without them, or with `--no-ai` / `--no-mail`, it serves exactly as before.

- **AI models (`OUTPOST_AI_URL`):** each book is classified into a genre once, by the System 1 model, in the background. Genres show up in the API and MCP, and you can filter by them. Answers are kept in `data/ai.db` inside storage and are never requested twice, not even after the index is rebuilt. When the LLM is available it also writes a short description for each newsletter imported from mail. If a model is unavailable or not assigned to shelf, shelf carries on without it.
- **Notifications (`OUTPOST_PUSH_URL`):** when a sync started from the web UI or MCP finishes or fails, the person who started it gets a notification on the devices where they turned Outpost notifications on. It says only the reader's name and how many books were sent or removed, since it shows on a lock screen; tapping it opens **Readers**. Previews and cancelled syncs send nothing.
- **Mail (`OUTPOST_MAIL_URL`):** mail sent to shelf's addresses (for example `you+shelf@gmail.com`, or an alias you make for one newsletter) becomes an EPUB in the library under `Mail/<sender>/`, titled with the date and subject, and is then deleted from Outpost's mailbox. That way newsletters reach the reader through the catalog or `shelf sync`. Outpost keeps no attachments, so only the text comes through. A message delivered twice is imported once.

To manage accounts or import books, run the CLI against the same storage directory:

```sh
OUTPOST_STORAGE_DIR=~/.outpost/data/shelf shelf user add --generate x4
OUTPOST_STORAGE_DIR=~/.outpost/data/shelf shelf import ~/Downloads/*.epub
```

The web UI wears the Outpost theme when it runs behind the login gateway. It takes the operator's colours, fonts and corners from `/.outpost/theme.css`, and keeps its own look, light and dark, everywhere else. Book covers keep their own colours under any theme.

**With the login gateway on** (`OUTPOST_AUTH=gateway`), a browser that has signed in to Outpost can open the catalog without a second password. shelf verifies the signed `X-Outpost-Identity` token against `OUTPOST_JWKS_URL`, and never trusts the plain `X-Outpost-User` header. The reader can't sign in to the gateway, so `outpost.toml` suggests the paths it uses (`/opds`, `/opds/*`, `/users/auth`, `/syncs/progress`, `/syncs/progress/*`) as `public_paths`. shelf authenticates each of those requests itself with your shelf account. Account creation (`/users/create`) is left behind the gateway, so create accounts from the web UI or with `shelf user add` (see below). The reader also needs a network route to shelf's tailnet address, which an ESP32 can't join by itself.

### Reading away from home (Tailscale Funnel)

The reader can't join a tailnet, so outside your home network it reaches shelf through Tailscale Funnel. Under Outpost, turn on Internet access for shelf. That puts only the reader's paths (`/opds`, `/opds/*`, `/users/auth`, `/syncs/progress`, `/syncs/progress/*`) on the internet, at shelf's own `https://<node>.<tailnet>.ts.net` address. The reader's firmware speaks HTTPS, so the Funnel address works for both the catalog and progress sync.

Give the reader an account made for this. On the **Readers** page of the web UI, **Reader accounts → New account** creates one with a generated password. Then it shows everything to enter on the reader, once: the OPDS server, the sync server, the username and the password. From a terminal:

```sh
shelf user add --generate --url https://shelf.example.ts.net x4
```

Generated passwords are four groups of four lowercase letters and digits, such as `k7mq-2xrf-n4dp-9vht`. That's easy to type on the reader's keyboard, and too strong (80 bits) to guess over the internet. A password you choose yourself must be at least 10 characters when it's set through the web UI or the API. Because these paths are public, shelf refuses an address after 10 wrong passwords in 15 minutes. It counts by address, not by account, so someone guessing can't lock your own reader out. shelf stores only a salted hash, so a lost password is reset, not recovered.

## Commands

```
shelf scan [--deep] [--no-covers]       Index the library directory
shelf ls [QUERY] [--json] [--sort KEY]  List and search books (--genre G to filter)
shelf tags [--json]                     List tags with book counts
shelf genres [--json]                   List AI-assigned genres with book counts
shelf stats [--json]                    Library totals
shelf meta BOOK [--set FIELD=VALUE]     Show or edit book metadata in place
shelf rm BOOK... [--yes] [--dry-run]    Delete books from the index and disk
shelf import FILE... [--move|--link]    Add files to the library
shelf convert FILE... [--out DIR]       Convert PDF or TXT to EPUB
shelf optimize FILE... --profile NAME   Rebuild an EPUB for a device panel
shelf shelf create|ls|rm|show|add       Manage named shelves (deliver-to SHELF ACCOUNT to auto-deliver)
shelf devices [--discover]              Find and inspect devices
shelf devices add NICK --host H         Add a Wi-Fi device to config.toml
shelf progress [--user U] [--json]      Reading positions, most recent first
shelf progress clear BOOK... [--yes]    Forget shelf's copy of a reading position
shelf mail [--json]                     Mail import status
shelf brief [--account A] [--no-deliver] Build today's morning brief now and queue it
shelf brief config [--time HH:MM|off]   Show or change the morning brief's settings
shelf dict install [--force]            Download the offline English dictionary (WordNet)
shelf define WORD... [--json]           Look a word or phrase up in that dictionary
shelf search-in BOOK PHRASE... [--json] Find a phrase inside an EPUB
shelf highlights BOOK [--json]          Highlights and notes saved in the web reader
shelf user add|ls|rm|passwd|role NAME   Manage accounts (--admin, --generate; role NAME admin|reader)
shelf serve [--port N] [--scan]         Run the web UI, API, MCP, OPDS catalog and progress sync
shelf skill show|install [--dir DIR]    Print or install the agent skill (SKILL.md)
shelf sync [SHELF] [--dry-run]          Send a shelf to a device
shelf push FILE... --to /Books          Upload directly to a device path
shelf pull PATH... [--out DIR]          Download files from a device
shelf doctor [--offline]                Check configuration and index health
shelf version [--full]                  Print version information
shelf --no-tui                          Force CLI mode (headless)
```

`BOOK` is a file path, a search that matches exactly one book (`shelf meta earthsea`), or an
index id written as `id:42`. `shelf meta` and `shelf ls --json` show each book's id. Ids are
renumbered whenever the index is rebuilt, so look one up just before using it. A bare number
is treated as a search term, never as an id.

`shelf dict install` downloads Open English WordNet once (about 10 MB, 25 MB unpacked) into
shelf's data directory, under `dict/wordnet` (`shelf dict path` prints it), and checks it
against a pinned SHA-256. After that `shelf define` works offline and nothing you look up
leaves the machine. Several words are one phrase: `shelf define ice cream`. Inflected forms find
their base, so `geese` finds `goose` and `ran` finds `run`.

The web UI has a reader for EPUB, TXT and XTC books. It syncs your place with the e-reader
through progress sync, under the reader account chosen in its settings (the one the reader signs
in with), so pick up on either where you stopped on the other. Highlights and notes stay in
shelf: the reader's sync protocol does not carry them.

Clearing a reading position only clears shelf's copy. The reader keeps its own and sends it
again the next time the book is open with sync on.

`shelf skill install` writes `~/.claude/skills/shelf/SKILL.md`, which teaches an agent such as
Claude Code how to drive shelf's CLI. It won't overwrite an edited copy without `--force`.

In the TUI, the book under the cursor takes `e` (edit metadata), `+` / `-` (add to or remove from
a shelf), `x` (clear its reading position), `d` (delete), and `I` imports a file. `?` lists every key.

### Search Syntax

Search queries support bare words and field qualifiers:
- Full-text search: `earthsea`
- Field filters: `author:"le guin"`, `series:"earthsea"`, `tag:sci-fi`
- Boolean logic: `author:"dick" and not tag:read`

## Documentation

- [`spec.md`](spec.md) — Technical specification and CrossPoint compatibility details.
- [`CONTRIBUTING.md`](CONTRIBUTING.md) — Development workflow, architecture invariants, and testing guidelines.

## License

MIT

The dictionary that `shelf dict install` downloads is
[Open English WordNet](https://en-word.net) 2025, by the Open English WordNet team, under
[CC BY 4.0](https://creativecommons.org/licenses/by/4.0/), and based on Princeton WordNet 3.1.
It is fetched from the project's GitHub release and is not distributed with shelf.
