<script>
  // A book's cover, or a typeset stand-in when it has none. The stand-in is
  // built from the title and author so a shelf of coverless books still reads
  // as a shelf of different books.
  import { coverUrl } from '../lib/api.js';
  import { coverPalette, authors } from '../lib/format.js';

  /** @type {{book: any, eager?: boolean}} */
  let { book, eager = false } = $props();

  let failed = $state(false);
  // Until the image arrives the cover is an empty, book-shaped slot with a
  // slow sheen, so a page of covers still loading reads as loading rather
  // than as books without covers.
  let loaded = $state(false);
  // A real cover keeps its own shape: a PDF scan or an XTC page (3:5) is not
  // a 2:3 paperback, and cropping it to one cuts off part of the cover. The
  // clamp keeps an odd image from flattening or overflowing the plinth.
  const shape = (w, h) => (w > 0 && h > 0 ? Math.min(0.8, Math.max(0.62, w / h)) : null);
  // The API sends the cover's size, so the slot has the cover's shape before
  // the image arrives and nothing around it moves when it lands. A cover
  // indexed before sizes were kept is measured on load instead.
  let measured = $state(null);
  const ratio = $derived(shape(book.cover_width, book.cover_height) ?? measured);
  function measure(img) {
    measured = shape(img.naturalWidth, img.naturalHeight);
    loaded = true;
  }
  // A cover from the browser's cache can finish before the load handler is
  // attached, and then never reports a load.
  function settled(img) {
    if (img.complete && img.naturalWidth > 0) measure(img);
  }
  const palette = $derived(coverPalette(book.title + (book.authors?.[0] ?? '')));
  // sha256 changes whenever the file does, so a metadata edit busts the cache.
  const src = $derived(`${coverUrl(book.id)}?v=${(book.sha256 || '').slice(0, 12)}`);
</script>

<div class="cover" class:loading={book.has_cover && !failed && !loaded} class:page={ratio && Math.abs(ratio - 2 / 3) > 0.03} style:aspect-ratio={book.has_cover && !failed && ratio ? ratio : null} style:--bg={palette.background} style:--plate-ink={palette.ink} style:--plate-rule={palette.rule} style:--plate-sub={palette.sub}>
  {#if book.has_cover && !failed}
    <img {src} alt="" loading={eager ? 'eager' : 'lazy'} decoding="async" {@attach settled} onload={(e) => measure(e.currentTarget)} onerror={() => (failed = true)} />
  {:else}
    <div class="plate {palette.layout}" aria-hidden="true">
      <span class="title">{book.title}</span>
      <!-- A book with no author gets its title alone, not "Unknown author". -->
      {#if authors(book.authors, '')}
        <span class="rule"></span>
        <span class="author">{authors(book.authors, '')}</span>
      {/if}
    </div>
  {/if}
</div>

<style>
  /* A printed book, not a UI card: near-square corners and a real contact
     shadow, so it sits on its tile like an object on a table. */
  .cover {
    position: relative;
    aspect-ratio: 2 / 3;
    width: 100%;
    border-radius: var(--radius-cover);
    overflow: hidden;
    background: var(--bg);
    box-shadow: var(--lift);
  }

  /* The spine's fold, so a flat image reads as a bound book. */
  .cover::after {
    content: '';
    position: absolute;
    inset: 0 auto 0 0;
    width: 6%;
    background: linear-gradient(90deg, rgb(0 0 0 / 0.14), rgb(255 255 255 / 0.05) 55%, transparent);
    pointer-events: none;
  }

  /* A scanned page or an XTC page is not a bound book: no spine fold. */
  .cover.page::after {
    display: none;
  }

  img {
    width: 100%;
    height: 100%;
    object-fit: cover;
    display: block;
    transition: opacity var(--dur-enter) var(--ease-out);
  }

  /* Neutral rather than the stand-in's colour: the slot will hold a picture,
     and flashing a typeset cover first would show a different book. The
     sheen starts late so a cover that arrives quickly never flickers. */
  .cover.loading {
    background: var(--tile-2);
  }

  .cover.loading img {
    opacity: 0;
  }

  .cover.loading::before {
    content: '';
    position: absolute;
    inset: 0;
    background: linear-gradient(
      100deg,
      transparent 30%,
      light-dark(rgb(255 255 255 / 0.55), rgb(255 255 255 / 0.07)) 50%,
      transparent 70%
    );
    transform: translateX(-100%);
    animation: sheen 1.6s 0.3s var(--ease-out) infinite;
    pointer-events: none;
  }

  @keyframes sheen {
    to {
      transform: translateX(100%);
    }
  }

  .plate {
    position: absolute;
    inset: 0;
    display: flex;
    flex-direction: column;
    justify-content: flex-end;
    gap: 0.55em;
    padding: 14% 12% 16% 15%;
    color: var(--plate-ink);
    font-family: var(--sans);
    container-type: inline-size;
  }

  /* Three arrangements, chosen from the title like the colour, so two
     stand-ins that happen to share a hue still read as different books. */
  .plate.head {
    justify-content: flex-start;
  }

  .plate.band {
    justify-content: center;
    align-items: center;
    text-align: center;
    padding-left: 14%;
  }

  .title {
    font-size: clamp(0.62rem, 11.5cqi, 1.6rem);
    font-weight: 700;
    line-height: 1.08;
    letter-spacing: -0.02em;
    display: -webkit-box;
    -webkit-line-clamp: 5;
    line-clamp: 5;
    -webkit-box-orient: vertical;
    overflow: hidden;
    /* Break between words, and inside one only when it cannot fit on a line
       by itself. Not hyphens: auto, which WebKit applies to words that would
       have fit ("Ar-chive"). */
    overflow-wrap: break-word;
  }

  .rule {
    display: block;
    width: 24%;
    height: 2px;
    background: var(--plate-rule);
  }

  .author {
    font-size: clamp(0.55rem, 7.5cqi, 0.95rem);
    font-weight: 500;
    color: var(--plate-sub);
    display: -webkit-box;
    -webkit-line-clamp: 2;
    line-clamp: 2;
    -webkit-box-orient: vertical;
    overflow: hidden;
  }
</style>
