<script>
  import Cover from './Cover.svelte';
  import ProgressBar from './ProgressBar.svelte';
  import { authors, percent, seriesLabel, bytes, year } from '../lib/format.js';
  import { bookPath } from '../lib/routes.js';

  /** @type {{books: any[], view?: 'grid' | 'list', actions?: import('svelte').Snippet<[any]>}} */
  let { books, view = 'grid', actions } = $props();

  // The progress column is left out when nothing on the page is being read,
  // rather than holding an empty column the titles need.
  const anyProgress = $derived(books.some((b) => b.percent_read !== undefined));

  // Two records of the same file look identical by title and cover, yet only
  // one of their paths is likely pinned on the reader: deleting the wrong one
  // can cost a reading position. Where a file appears twice, its path is the
  // one thing that tells the copies apart, so it is shown.
  const copies = $derived.by(() => {
    const n = new Map();
    for (const b of books) if (b.sha256) n.set(b.sha256, (n.get(b.sha256) ?? 0) + 1);
    return n;
  });
  const duplicated = (b) => (copies.get(b.sha256) ?? 0) > 1;

  // What the list's author line adds after the authors. EPUB is the default
  // and goes unsaid, as in the grid.
  function facts(b) {
    const out = [];
    if (b.series) out.push(seriesLabel(b.series, b.series_index));
    if (b.format !== 'epub') out.push(b.format.toUpperCase());
    if (b.pubdate) out.push(year(b.pubdate));
    return out;
  }
</script>

<!-- The folder is what gets cut short, never the file name: copies of one
     file usually differ in the name ("Book.epub", "Book (1).epub"). -->
{#snippet path(book)}
  {@const cut = book.path.lastIndexOf('/') + 1}
  <span class="path" title={book.path}><span class="visually-hidden">, file </span><span class="dir">{book.path.slice(0, cut)}</span><span class="file">{book.path.slice(cut)}</span></span>
{/snippet}

<!-- role="list": WebKit drops the list role from a list styled without
     markers, so VoiceOver on an iPad would not announce one. -->
{#if view === 'grid'}
  <ul class="grid" role="list">
    {#each books as book (book.id)}
      <li>
        <a class="card" href={bookPath(book.id)}>
          <!-- The signature: each book stands on its own plinth, lifted off it. -->
          <span class="tile">
            <span class="book"><Cover {book} /></span>
            {#if book.percent_read !== undefined}
              <!-- How far in, on the plinth's edge under the book, like a bookmark.
                   Hidden from assistive tech: inside the link its value would be
                   read before the title, and the percent below says it already. -->
              <span class="read" aria-hidden="true"><ProgressBar value={book.percent_read} /></span>
            {/if}
          </span>
          <span class="title">{book.title}</span>
          <span class="by-row">
            <span class="by"><span class="visually-hidden">, by </span>{authors(book.authors)}{#if book.format !== 'epub'}{' · '}{book.format.toUpperCase()}{/if}</span>
            {#if book.percent_read !== undefined}<span class="pct-label">{percent(book.percent_read)}<span class="visually-hidden"> read</span></span>{/if}
          </span>
          {#if duplicated(book)}{@render path(book)}{/if}
        </a>
        {#if actions}<div class="card-actions">{@render actions(book)}</div>{/if}
      </li>
    {/each}
  </ul>
{:else}
  <ul class="list" role="list" class:no-progress={!anyProgress}>
    {#each books as book (book.id)}
      <li>
        <a class="line" href={bookPath(book.id)}>
          <span class="thumb"><Cover {book} /></span>
          <span class="main">
            <span class="title">{book.title}</span>
            <span class="by"><span class="visually-hidden">, by </span>{[authors(book.authors), ...facts(book)].join(' · ')}</span>
            {#if duplicated(book)}{@render path(book)}{/if}
          </span>
          <span class="meta">
            {#if anyProgress}<span class="pct">{#if book.percent_read !== undefined}{percent(book.percent_read)}<span class="visually-hidden"> read</span>{/if}</span>{/if}
            <span class="hide-sm size"><span class="visually-hidden">Size </span>{bytes(book.size)}</span>
          </span>
        </a>
        {#if actions}<div class="line-actions">{@render actions(book)}</div>{/if}
      </li>
    {/each}
  </ul>
{/if}

<style>
  ul {
    list-style: none;
    margin: 0;
    padding: 0;
  }

  .grid {
    display: grid;
    grid-template-columns: repeat(auto-fill, minmax(12.5rem, 1fr));
    gap: 2.5rem 1.5rem;
  }

  @media (max-width: 560px) {
    .grid {
      grid-template-columns: repeat(2, minmax(0, 1fr));
      gap: 1.75rem 0.75rem;
    }
  }

  /* A flex column, not a grid: WebKit (every iPad browser) sized the grid's
     title row too short beside the aspect-ratio tile, so the line-clamped title
     was clipped under the author line. */
  .card {
    display: flex;
    flex-direction: column;
    gap: 0.15rem;
    color: inherit;
    text-decoration: none;
  }

  .card > * {
    flex: none;
  }

  .tile {
    position: relative;
    display: grid;
    place-items: end center;
    aspect-ratio: 5 / 6;
    padding: 13% 21% 11%;
    margin-bottom: 0.75rem;
    background: var(--tile);
    border-radius: var(--radius-tile);
    transition: background var(--dur-move) var(--ease-out);
  }

  .book {
    display: block;
    width: 100%;
    transition: transform var(--dur-lift) var(--ease-out);
  }

  .book :global(.cover) {
    transition: box-shadow var(--dur-lift) var(--ease-out);
  }

  /* Hover only where there is a pointer to hover with: on a touch screen a
     tapped card would otherwise stay lifted after going back. */
  @media (hover: hover) {
    .card:hover .tile {
      background: color-mix(in srgb, var(--tile) 70%, var(--tile-2));
    }

    .card:hover .book {
      transform: translateY(-4px);
    }

    .card:hover .book :global(.cover) {
      box-shadow: var(--lift-hover);
    }
  }

  .card:focus-visible {
    outline: none;
  }

  .card:focus-visible .tile {
    outline: var(--focus-w) solid var(--focus);
    outline-offset: var(--focus-off);
  }

  /* Keyboard focus gets the same lift as hover. */
  .card:focus-visible .book {
    transform: translateY(-4px);
  }

  .card:focus-visible .book :global(.cover) {
    box-shadow: var(--lift-hover);
  }

  .card .title {
    font-weight: 600;
    font-size: var(--text-book);
    line-height: 1.3;
    letter-spacing: -0.01em;
    display: -webkit-box;
    -webkit-line-clamp: 2;
    line-clamp: 2;
    -webkit-box-orient: vertical;
    overflow: hidden;
  }

  .by {
    color: var(--muted);
    font-size: var(--text-meta);
    line-height: 1.35;
  }

  .card .by {
    display: -webkit-box;
    -webkit-line-clamp: 1;
    line-clamp: 1;
    -webkit-box-orient: vertical;
    overflow: hidden;
  }

  .path {
    display: flex;
    min-width: 0;
    font-family: var(--mono);
    font-size: var(--text-small);
    color: var(--muted);
    white-space: nowrap;
  }

  .path .dir {
    flex: 0 1 auto;
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .path .file {
    flex: none;
    max-width: 100%;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  /* No hover on touch, so a tap shows it was taken while the next page
     loads. */
  @media (hover: none) {
    .card:active .tile {
      background: color-mix(in srgb, var(--tile) 60%, var(--tile-2));
    }

    .line:active {
      background: var(--tile);
    }
  }

  .read {
    position: absolute;
    left: 21%;
    right: 21%;
    bottom: 5.5%;
  }

  .by-row {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: 0.75rem;
    min-width: 0;
  }

  .pct-label {
    flex: none;
    font-size: var(--text-small);
    font-weight: 600;
    color: var(--ink);
    font-variant-numeric: tabular-nums;
  }

  .card-actions {
    margin-top: 0.5rem;
  }

  /* The list is the dense view: one aligned row per book. */
  .list li {
    display: flex;
    align-items: center;
    border-bottom: var(--rule-w) solid var(--hairline);
  }

  .line {
    flex: 1;
    min-width: 0;
    display: grid;
    grid-template-columns: 2.25rem minmax(0, 1fr) auto;
    align-items: center;
    gap: 1rem;
    padding: 0.55rem 0.75rem;
    color: inherit;
    text-decoration: none;
    border-radius: var(--radius-sm);
  }

  @media (hover: hover) {
    .line:hover {
      background: var(--tile);
    }
  }

  .thumb {
    width: 2.25rem;
  }

  .thumb :global(.plate) {
    display: none;
  }

  /* The full lift is sized for a cover on its plinth; at thumbnail size it
     smudges grey under every row. A hairline edge and a small contact
     shadow keep it an object. */
  /* Rows stay one height: a thumbnail keeps the 2:3 shape whatever the
     cover's own, since a crop at this size costs nothing. */
  .thumb :global(.cover) {
    aspect-ratio: 2 / 3 !important;
    box-shadow:
      0 0 0 1px light-dark(rgb(0 0 0 / 0.06), rgb(255 255 255 / 0.1)),
      0 1px 2px rgb(0 0 0 / 0.18);
  }

  .main {
    min-width: 0;
    display: grid;
  }

  .line .title {
    font-weight: 550;
    font-size: var(--text-book);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .line .by {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .meta {
    display: grid;
    grid-template-columns: 3rem 4.5rem;
    align-items: baseline;
    gap: 1rem;
    justify-items: end;
    color: var(--muted);
    font-size: var(--text-meta);
    font-variant-numeric: tabular-nums;
  }

  .list.no-progress .meta {
    grid-template-columns: 4.5rem;
  }


  .pct {
    color: var(--ink);
    font-weight: 600;
  }

  .line-actions {
    padding-left: 0.5rem;
  }

  /* On a phone the title gets the room: it may take two lines, and only
     progress stays a column. */
  @media (max-width: 600px) {
    .meta,
    .list.no-progress .meta {
      grid-template-columns: auto;
    }

    .hide-sm {
      display: none;
    }

    .line .title {
      white-space: normal;
      display: -webkit-box;
      -webkit-line-clamp: 2;
      line-clamp: 2;
      -webkit-box-orient: vertical;
    }
  }
</style>
