<script>
  import { onMount } from 'svelte';
  import { Library as LibraryIcon, LibraryBig, BookOpenText, TabletSmartphone, Info, Search, X, ArrowLeft, LogOut, CircleUser } from '@lucide/svelte';
  import { route, navigate } from './lib/router.svelte.js';
  import { session, loadSession, toasts, dismiss } from './lib/session.svelte.js';
  import { readLibraryParams, writeLibraryParams } from './lib/query.js';
  import { loadFrame, displayName } from './lib/frame.js';
  import Library from './routes/Library.svelte';
  import Book from './routes/Book.svelte';
  import Shelves from './routes/Shelves.svelte';
  import Shelf from './routes/Shelf.svelte';
  import Reading from './routes/Reading.svelte';
  import Devices from './routes/Devices.svelte';
  import About from './routes/About.svelte';
  import NotFound from './routes/NotFound.svelte';
  import Read from './routes/Read.svelte';

  onMount(loadSession);

  // Outpost's frame: the way home to the portal, and who is signed in. Null
  // outside Outpost, where the bar shows neither.
  /** @type {import('./lib/frame.js').Frame | null} */
  let frame = $state(null);
  onMount(async () => {
    frame = await loadFrame();
  });
  const who = $derived(displayName(frame));

  // On a phone the user's name and sign-out fold into one menu at the end of
  // the bar. It closes on Escape, on a tap outside it and on navigation.
  let menuOpen = $state(false);
  let menu = $state();
  let menuButton = $state();
  $effect(() => {
    void route.name;
    menuOpen = false;
  });
  function onpointer(e) {
    if (menuOpen && menu && !menu.contains(e.target)) menuOpen = false;
  }

  const nav = [
    { href: '/', label: 'Library', icon: LibraryIcon, active: ['library', 'book'] },
    { href: '/shelves', label: 'Shelves', icon: LibraryBig, active: ['shelves', 'shelf'] },
    { href: '/reading', label: 'Reading', icon: BookOpenText, active: ['reading'] },
    { href: '/devices', label: 'Readers', icon: TabletSmartphone, active: ['devices'] },
  ];

  const titles = {
    library: 'Library',
    book: 'Book',
    shelves: 'Shelves',
    shelf: 'Shelf',
    reading: 'Reading',
    devices: 'Readers',
    about: 'About',
    notfound: 'Not found',
  };

  $effect(() => {
    if (route.name !== 'book' && route.name !== 'shelf') document.title = `${titles[route.name]} · shelf`;
  });

  // The bar's search is the library's search: it writes the library's URL,
  // so typing from any page lands on the matching books.
  let query = $state(readLibraryParams(location.search).q);
  let searchBox = $state();
  $effect(() => {
    const q = route.name === 'library' ? readLibraryParams(route.search).q : '';
    if (document.activeElement !== searchBox) query = q;
  });
  let timer;
  function search(now = false) {
    clearTimeout(timer);
    const go = () => {
      const base = route.name === 'library' ? readLibraryParams(route.search) : {};
      navigate('/' + writeLibraryParams({ ...base, q: query.trim() }), { replace: route.name === 'library' });
    };
    if (now) go();
    else timer = setTimeout(go, 250);
  }

  // "/" focuses search from anywhere, as in most tools of this kind.
  function onkey(e) {
    if (e.key === 'Escape' && menuOpen) {
      menuOpen = false;
      menuButton?.focus();
      return;
    }
    if (e.key !== '/' || e.metaKey || e.ctrlKey || e.altKey) return;
    const t = /** @type {HTMLElement} */ (e.target);
    if (t.closest?.('input, textarea, select, [contenteditable]')) return;
    if (!searchBox || !searchBox.offsetParent) return;
    e.preventDefault();
    searchBox.focus();
    searchBox.select();
  }
</script>

<svelte:window onkeydown={onkey} onpointerdown={onpointer} />

<!-- The reader takes the whole window: a book page has no use for the
     library's bars, and every line of height is a line of text. -->
{#if route.name === 'read' && !session.signedOut}
  {#key route.params.id}<Read id={Number(route.params.id)} />{/key}
{:else}
<a class="skip" href="#main">Skip to content</a>

<header class="bar">
  <div class="bar-inner">
    {#if frame}
      <a class="home" href={frame.portal.url}>
        <ArrowLeft size={16} aria-hidden="true" /><span class="home-name"><span class="visually-hidden">Back to </span>{frame.portal.name}</span>
      </a>
    {/if}
    <a class="mark" href="/" aria-label="shelf, the library">
      <svg viewBox="0 0 24 24" aria-hidden="true" width="20" height="20">
        <rect x="3" y="4" width="4" height="15" rx="1" fill="currentColor" />
        <rect x="8.5" y="6" width="3.5" height="13" rx="1" fill="currentColor" opacity="0.55" />
        <rect x="14" y="3.5" width="4" height="15.5" rx="1" transform="rotate(14 16 11)" fill="currentColor" opacity="0.8" />
        <rect x="2" y="20" width="20" height="1.6" rx="0.8" fill="currentColor" />
      </svg>
      <span>shelf</span>
    </a>
    <nav class="top-nav" aria-label="Main">
      {#each nav as item (item.href)}
        <a href={item.href} aria-current={item.active.includes(route.name) ? 'page' : undefined}>{item.label}</a>
      {/each}
    </nav>
    <span class="spacer"></span>
    <form class="find" role="search" onsubmit={(e) => { e.preventDefault(); search(true); }}>
      <label>
        <span class="visually-hidden">Search the library</span>
        <Search size={15} aria-hidden="true" />
        <input bind:this={searchBox} type="search" bind:value={query} oninput={() => search()} placeholder="Search" autocomplete="off" spellcheck="false" />
        {#if query}
          <button type="button" class="clear" aria-label="Clear search" onclick={() => { query = ''; search(true); searchBox.focus(); }}><X size={14} /></button>
        {:else}
          <kbd aria-hidden="true">/</kbd>
        {/if}
      </label>
    </form>
    <a class="btn ghost icon" href="/about" aria-label="About this shelf" title="About" aria-current={route.name === 'about' ? 'page' : undefined}>
      <Info size={18} />
    </a>
    {#if frame?.user}
      <div class="account">
        <span class="who" title={frame.user.username}>{who}</span>
        {#if frame.signOut}
          <form method="POST" action={frame.signOut}>
            <button class="btn ghost small"><LogOut size={16} aria-hidden="true" /> Sign out</button>
          </form>
        {/if}
      </div>
      <div class="account-menu" bind:this={menu}>
        <button bind:this={menuButton} class="btn ghost icon" aria-label="Account" aria-expanded={menuOpen} aria-controls="account-menu" onclick={() => (menuOpen = !menuOpen)}>
          <CircleUser size={20} />
        </button>
        {#if menuOpen}
          <div class="menu" id="account-menu">
            <p class="menu-who"><span class="muted small">Signed in as</span> <strong>{who}</strong></p>
            {#if frame.signOut}
              <form method="POST" action={frame.signOut}>
                <button class="btn ghost menu-item"><LogOut size={16} aria-hidden="true" /> Sign out</button>
              </form>
            {/if}
          </div>
        {/if}
      </div>
    {/if}
  </div>
</header>

<main id="main" tabindex="-1">
  {#if session.signedOut}
    <section class="signed-out">
      <h1>Sign in again</h1>
      <p class="muted">Your sign-in has ended. Reload the page to sign in, then carry on where you were.</p>
      <button class="btn primary" onclick={() => location.reload()}>Reload</button>
    </section>
  {:else if route.name === 'library'}
    <Library />
  {:else if route.name === 'book'}
    {#key route.params.id}<Book id={Number(route.params.id)} />{/key}
  {:else if route.name === 'shelves'}
    <Shelves />
  {:else if route.name === 'shelf'}
    {#key route.params.name}<Shelf name={route.params.name} />{/key}
  {:else if route.name === 'reading'}
    <Reading />
  {:else if route.name === 'devices'}
    <Devices />
  {:else if route.name === 'about'}
    <About />
  {:else}
    <NotFound />
  {/if}
</main>

<nav class="tabs" aria-label="Main">
  {#each nav as item (item.href)}
    {@const Icon = item.icon}
    <a href={item.href} aria-current={item.active.includes(route.name) ? 'page' : undefined}>
      <Icon size={22} strokeWidth={1.75} />
      <span>{item.label}</span>
    </a>
  {/each}
</nav>
{/if}

<div class="toasts" class:over-reader={route.name === 'read'} aria-live="polite">
  {#each toasts.items as t (t.id)}
    <div class="toast {t.kind}" role={t.kind === 'error' ? 'alert' : 'status'}>
      <span>{t.message}</span>
      <span class="toast-actions">
        {#if t.action}
          <button class="btn ghost small strong" onclick={() => (dismiss(t.id), t.action.run())}>{t.action.label}</button>
        {/if}
        <button class="btn ghost small" onclick={() => dismiss(t.id)}>Dismiss</button>
      </span>
    </div>
  {/each}
</div>

<style>
  .skip {
    position: absolute;
    left: -999px;
    top: 0.5rem;
    z-index: 30;
    background: var(--ground);
    padding: 0.5rem 0.8rem;
    border-radius: var(--radius-sm);
  }

  .skip:focus {
    left: 0.5rem;
  }

  .bar {
    position: sticky;
    top: 0;
    z-index: 20;
    background: color-mix(in srgb, var(--ground) 94%, transparent);
    backdrop-filter: saturate(1.8) blur(20px);
    -webkit-backdrop-filter: saturate(1.8) blur(20px);
    box-shadow: 0 var(--rule-w) 0 var(--hairline);
    padding-top: env(safe-area-inset-top);
  }

  @supports not ((backdrop-filter: blur(1px)) or (-webkit-backdrop-filter: blur(1px))) {
    .bar {
      background: var(--ground);
    }
  }

  .bar-inner {
    max-width: var(--page);
    margin: 0 auto;
    height: var(--bar);
    padding: 0 max(1.5rem, env(safe-area-inset-right)) 0 max(1.5rem, env(safe-area-inset-left));
    display: flex;
    align-items: center;
    gap: 1.75rem;
  }

  .mark {
    display: inline-flex;
    align-items: center;
    gap: 0.45rem;
    color: var(--ink);
    text-decoration: none;
    font-weight: 700;
    font-size: calc(var(--text-body) * 1.0625);
    letter-spacing: -0.03em;
  }

  /* The way home to the portal, ahead of shelf's own name (spec §18). */
  .home {
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
    margin-right: -0.75rem;
    padding-right: 1rem;
    border-right: var(--rule-w) solid var(--hairline);
    color: var(--muted);
    text-decoration: none;
    font-size: var(--text-meta);
    font-weight: 550;
    white-space: nowrap;
    transition: color var(--dur-fast) var(--ease-out);
  }

  .home:hover {
    color: var(--ink);
  }

  .account {
    display: flex;
    align-items: center;
    gap: 0.5rem;
    min-width: 0;
  }

  .who {
    color: var(--muted);
    font-size: var(--text-meta);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
    max-width: 12rem;
  }

  .account-menu {
    display: none;
    position: relative;
  }

  /* A floating layer: the theme's raised surface in its layer edge, with
     its shadow, so it stands off in a flat theme too. */
  .menu {
    position: absolute;
    right: 0;
    top: calc(100% + var(--space-1));
    z-index: 30;
    display: grid;
    gap: var(--space-1);
    min-width: 13rem;
    max-width: calc(100vw - 2rem);
    padding: var(--space-2);
    border: var(--layer-edge-w) solid var(--layer-edge);
    border-radius: var(--radius);
    background: var(--layer);
    box-shadow: var(--float);
    animation: menu-in var(--dur) var(--ease-out);
  }

  @keyframes menu-in {
    from {
      opacity: 0;
      transform: translateY(-4px);
    }
  }

  .menu-who {
    display: grid;
    padding: var(--space-1) var(--space-2) var(--space-2);
    border-bottom: var(--rule-w) solid var(--hairline);
    overflow-wrap: anywhere;
  }

  .menu-item {
    width: 100%;
    justify-content: flex-start;
    min-height: max(var(--control-h), 2.75rem);
  }

  .top-nav {
    display: flex;
    gap: 0.25rem;
  }

  .top-nav a {
    color: var(--muted);
    text-decoration: none;
    padding: 0.3rem 0.75rem;
    border-radius: var(--radius-pill);
    font-weight: 550;
    font-size: var(--text-meta);
    transition:
      color var(--dur-fast) var(--ease-out),
      background var(--dur-fast) var(--ease-out);
  }

  .top-nav a:hover {
    color: var(--ink);
  }

  .top-nav a[aria-current='page'] {
    color: var(--ink);
    background: var(--tile-2);
  }

  .find label {
    display: flex;
    align-items: center;
    gap: 0.4rem;
    width: 15rem;
    height: var(--control-h-tight);
    padding: 0 0.35rem 0 0.7rem;
    border-radius: var(--radius-pill);
    background: var(--tile);
    color: var(--muted);
    transition:
      width var(--dur-enter) var(--ease-out),
      background var(--dur-fast) var(--ease-out);
  }

  .find label:focus-within {
    width: 19rem;
    background: var(--ground);
    outline: var(--focus-w) solid var(--focus);
    outline-offset: var(--focus-off-inset);
  }

  .find input {
    flex: 1;
    min-width: 0;
    min-height: 0;
    height: 100%;
    padding: 0;
    border: 0;
    background: transparent;
    color: var(--ink);
    font-size: var(--text-meta);
  }

  .find input:focus {
    outline: none;
  }

  .find input::-webkit-search-cancel-button {
    display: none;
  }

  .find kbd {
    font-size: var(--text-tiny);
    color: var(--muted);
    background: var(--ground);
    min-width: 1.25rem;
    text-align: center;
  }

  .clear {
    display: grid;
    place-items: center;
    width: 1.5rem;
    height: 1.5rem;
    border: 0;
    border-radius: 50%;
    background: var(--tile-2);
    color: var(--ink-2);
    cursor: pointer;
  }

  .spacer {
    flex: 1;
  }

  main {
    max-width: var(--page);
    margin: 0 auto;
    padding: var(--space-7) max(var(--space-5), env(safe-area-inset-right)) calc(var(--space) * 10) max(var(--space-5), env(safe-area-inset-left));
    outline: none;
  }

  .signed-out {
    max-width: 30rem;
    margin: 4rem auto;
    display: grid;
    gap: 0.8rem;
    justify-items: start;
  }

  .tabs {
    display: none;
  }

  @media (max-width: 720px) {
    .top-nav,
    .find,
    .account {
      display: none;
    }

    .account-menu {
      display: block;
    }

    /* The way home stays in view at the start, as an arrow whose name is
       for a screen reader, with a full-size tap target. */
    .home {
      min-height: max(var(--control-h), 2.75rem);
      min-width: max(var(--control-h), 2.75rem);
      justify-content: center;
      margin: 0 -0.5rem 0 -0.5rem;
      padding: 0 0.75rem 0 0.5rem;
      font-size: var(--text-body);
    }

    .home-name {
      position: absolute;
      width: 1px;
      height: 1px;
      overflow: hidden;
      clip: rect(0 0 0 0);
      white-space: nowrap;
    }

    .bar-inner {
      gap: 1.25rem;
    }

    .bar-inner,
    main {
      padding-left: max(1rem, env(safe-area-inset-left));
      padding-right: max(1rem, env(safe-area-inset-right));
    }

    main {
      padding-top: var(--space-5);
      padding-bottom: calc(var(--tabs) + 2.5rem + env(safe-area-inset-bottom));
    }

    .tabs {
      position: fixed;
      left: 0;
      right: 0;
      bottom: 0;
      z-index: 20;
      display: grid;
      grid-template-columns: repeat(4, 1fr);
      /* Opaque: covers scroll beneath the labels, and a translucent bar let
         their type show through the words "Library" and "Reading". */
      background: var(--ground);
      box-shadow: 0 calc(-1 * var(--rule-w)) 0 var(--hairline);
      padding-bottom: env(safe-area-inset-bottom);
    }

    .tabs a {
      height: var(--tabs);
      display: grid;
      place-items: center;
      align-content: center;
      gap: 0.15rem;
      color: var(--muted);
      text-decoration: none;
      font-size: var(--text-tiny);
      font-weight: 550;
    }

    /* Tab icons sit over their labels, at twice the label's size. */
    :global(:root[data-outpost-theme]) .tabs a :global(svg.lucide) {
      width: calc(var(--icon-size) * 2);
      height: calc(var(--icon-size) * 2);
    }

    .tabs a[aria-current='page'] {
      color: var(--ink);
    }

  }

  .toasts {
    position: fixed;
    z-index: 40;
    left: 50%;
    transform: translateX(-50%);
    bottom: calc(1.25rem + env(safe-area-inset-bottom));
    display: grid;
    gap: 0.5rem;
    width: min(28rem, calc(100vw - 2rem));
  }

  @media (max-width: 720px) {
    .toasts {
      bottom: calc(var(--tabs) + 0.75rem + env(safe-area-inset-bottom));
    }
  }

  /* In the reader, under its top bar: the foot of the page is text being
     read, and the meter the message talks about stays in view. */
  .toasts.over-reader {
    top: calc(3.5rem + env(safe-area-inset-top));
    bottom: auto;
  }

  .toast {
    display: flex;
    align-items: center;
    gap: 0.75rem;
    justify-content: space-between;
    background: var(--toast);
    color: var(--toast-ink);
    border: var(--layer-edge-w) solid var(--layer-edge);
    border-radius: var(--radius);
    padding: 0.6rem 0.6rem 0.6rem 1rem;
    box-shadow: var(--float);
    /* Standalone the toast is ink, the focus colour, so a focused Undo or
       Dismiss rings in the toast's own text colour there; under a theme the
       toast is a raised surface and the theme's focus shows on it. */
    --focus: var(--op-focus, var(--toast-ink));
    font-size: var(--text-meta);
    animation: toast-in var(--dur-enter) var(--ease-out);
  }

  @keyframes toast-in {
    from {
      opacity: 0;
      transform: translateY(10px);
    }
  }

  .toast .btn {
    color: inherit;
  }

  .toast-actions {
    display: flex;
    flex: none;
    gap: 0.25rem;
  }

  .toast .btn.strong {
    font-weight: 650;
  }

  .toast .btn:hover {
    background: color-mix(in srgb, currentColor 16%, transparent);
  }

  /* An error is an alarm, a danger plate (spec §18), edged in its own fill. */
  .toast.error {
    background: var(--danger-plate);
    border-color: var(--danger-plate);
    color: var(--on-danger);
    --focus: var(--op-focus, var(--on-danger));
  }
</style>
