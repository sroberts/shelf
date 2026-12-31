---
name: shelf
description: Manage an EPUB library on disk and sync it to a CrossPoint (Xteink X3/X4) e-reader with the `shelf` CLI. Use when the user wants to find, add, edit, shelve, delete or sync books, check what they are reading, or see library stats, genres or imported newsletters.
---

# Driving shelf from the command line

`shelf` is one binary. Every command below is non-interactive when given its
flags, and every listing takes `--json` (newline-delimited, one object per
line) so output pipes into `jq`. Prefer `--json` whenever you will read the
output rather than show it.

Never run bare `shelf` from an agent: with no command it opens the terminal UI.

## Referring to books

A `BOOK` argument is one of:

- `id:42` — the `id` field from `shelf ls --json`. Unambiguous, so use it.
  Ids change whenever the index is rebuilt; look them up fresh, do not store them.
- a path to the file;
- words that match exactly one title. Several matches is an error that lists them.

## Finding books

```sh
shelf ls --json                         # everything
shelf ls --json earthsea                # full-text words
shelf ls --json 'author:"le guin" and not tag:read'
shelf ls --json --sort added-desc --limit 10
shelf ls --json --genre fantasy         # AI genre (see shelf genres)
shelf meta id:42 --json                 # one book in full
```

Query syntax: bare words hit the full-text index; `title:`, `author:`,
`series:`, `publisher:`, `path:` match substrings; `tag:`, `format:`,
`language:` match exactly; combine with `and`, `or`, `not` and parentheses;
quote values with spaces. Adjacent terms are ANDed.

## Changing the library

```sh
shelf import ~/Downloads/book.epub      # copies in, names it by the template, indexes it
shelf import --move --dry-run ~/Inbox/* # show destinations first
shelf meta id:42 --set title="The Farthest Shore" --set series=Earthsea --set series_index=3
shelf meta id:42 --set tags=fantasy,queue     # replaces the tag list; tags= clears it
shelf rm --dry-run id:42                # then: shelf rm --yes id:42 (deletes the file)
```

Metadata editing works on EPUBs only and rewrites the file in place. Always
`--dry-run` a delete and confirm with the user before `rm --yes`.

## Shelves

A shelf is a saved query (`--query`) or a hand-picked set (`--manual`).

```sh
shelf shelf ls --json
shelf shelf create queue --manual
shelf shelf create unread --query 'not tag:read'
shelf shelf add queue id:42 id:43
shelf shelf remove queue id:43
shelf shelf show queue --json
shelf shelf rm queue                    # deletes the shelf, not its books
```

## Syncing to the e-reader

```sh
shelf devices --json                    # configured readers and whether they answer
shelf devices add reader --host 192.168.1.42
shelf sync queue --dry-run              # ALWAYS preview first and show the user
shelf sync queue --yes                  # then send it
shelf sync --dry-run --prune            # whole library; --prune deletes device files not in it
```

- Preview every sync with `--dry-run` and show the plan before running it.
- **Never pass `--repath`** unless the user asks for it by name after seeing
  what it does: it moves books on the device and destroys their reading
  positions. Nothing else ever moves a book already on the device.
- `--prune` deletes files from the reader. Confirm with the user first.
- The reader must be awake in File Transfer mode; an unreachable device is an
  error, not a reason to retry in a loop.

## Sending a book to the reader without syncing

A delivery queues a book for a reader account. The reader fetches it from
`shelf serve`'s catalog the next time it checks in and confirms it saved it;
nothing is pushed to the device, so it does not need to be awake.

```sh
shelf deliver id:42                     # to [kosync] user, or the only account
shelf deliver earthsea --account x4 --json
shelf deliveries --status pending --json
shelf deliveries cancel 7               # takes it off the queue; never touches the reader
```

- EPUB only: the reader downloads nothing else over the catalog.
- Status is `pending` (not fetched in full), `sent` (fetched, not yet
  confirmed), or `delivered`. A delivery stuck at `sent` points at the reader
  (a full card, a file it would not open), not the network.
- Delivering a book already waiting changes nothing; delivering one already
  delivered sends it again.
- A shelf can deliver itself: `shelf shelf deliver-to SHELF ACCOUNT` (or
  `--off`) queues each EPUB on it for that account once, as it joins. A
  confirmed book is never re-sent. `shelf serve` runs this after scans and
  imports and every 15 minutes.
- `reader_account = "ACCOUNT"` on a `[[device]]` makes `shelf sync` leave the
  books that reader fetched under `/Shelf` in place: no second copy, no
  orphan report, no `--prune` deletion.

## Morning brief

`shelf serve` builds one each day at `[brief] time` from the mail imported
in the last `[brief] lookback` (default 24h), and queues it for the reader.

```sh
shelf brief --json                      # build today's now; a second run finds it
shelf brief --no-deliver --no-ai        # build only, without the LLM overview
shelf brief config --json               # settings, next run, and any problem
shelf brief config --time 05:30 --account x4   # change them; --time off turns it off
```

- One per local day, keyed `urn:shelf:brief:YYYY-MM-DD`, under `Briefs/`.
- A running `shelf serve` picks up changed settings within 30 seconds.
- No mail in the window builds nothing (`items: 0`, no `path`).

## Reading progress

The reader pushes positions to `shelf serve` (KOReader sync).

```sh
shelf progress --json                   # most recently read first
shelf progress --user alice --json
shelf progress clear id:42 --yes        # forgets shelf's copy only
```

Clearing does not move the reader: it keeps its own position and pushes it
again next time the book is open.

A book sent optimized or converted (a PDF) is a different file on the reader,
and its position is matched through the sync manifest. A book synced before
shelf recorded these ids matches after its next sync, which uploads nothing.

## Dictionary

An offline English dictionary (Open English WordNet), installed once.

```sh
shelf dict install                      # ~10 MB download, verified; skips if current
shelf define geese --json               # finds "goose"; inflections reduce to a base form
shelf define ice cream                  # several arguments are one phrase
```

`define` exits 1 when the word has no entry, and says to run `dict install`
when no dictionary is installed. Ask before installing: it downloads. Show the
`source` attribution with definitions you pass on; the licence (CC BY 4.0)
requires it.

## Looking things up in a book

```sh
shelf search-in id:42 "the clocks were striking" --json   # where a phrase occurs, with % through the book
shelf highlights id:42 --json                              # passages saved in the web reader, with notes
```

`search-in` works on EPUBs and exits 1 when the phrase does not occur.
Highlights are made in the web reader only and belong to a reader account
(`--user`, default `[kosync] user`).

## Reader accounts

The reader signs in to the OPDS catalog and progress sync with a reader account.

```sh
shelf user ls --json
shelf user add --generate x4                                  # prints a typeable password, once
shelf user add --generate --url https://shelf.example.ts.net x4   # setup for a reader using Funnel
shelf user passwd --generate x4                               # new password; positions are kept
shelf user add --admin --generate me                          # an admin: also the web UI, API and MCP
shelf user role x4 reader                                     # or: shelf user role me admin
```

New accounts are reader accounts: the catalog and progress sync only. Only make
an admin, or promote one, when the user asks; a reader's password is typed on
the device and may cross the internet.

The password is printed once and stored only as a hash: pass it on to the user
right away. `shelf user rm` deletes the account's reading positions, so ask first.

## Everything else

```sh
shelf stats --json        # books, authors, series, tags, shelves, size, formats, genres
shelf genres --json       # AI genres with counts; empty unless shelf serve runs under Outpost with AI
shelf mail --json         # newsletter import state (shelf serve under Outpost with mail)
shelf tags --json
shelf doctor --offline    # config, paths and index health
```

Exit status: 0 success, 1 failure, 2 usage error (bad flags or arguments).
