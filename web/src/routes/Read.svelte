<script>
  import { onMount, tick } from 'svelte';
  import { ArrowLeft, ChevronLeft, ChevronRight, List, Search, Highlighter, Type, X, BookOpenText, Copy, StickyNote, Trash2 } from '@lucide/svelte';
  import { api, readBase, pageUrl, fileUrl } from '../lib/api.js';
  import { toast } from '../lib/session.svelte.js';
  import { bookPath } from '../lib/routes.js';
  import { PageView, HIGHLIGHT_COLORS, SWATCHES } from '../lib/reader/view.js';
  import { bookFraction, locate, choose } from '../lib/reader/progress.js';
  import { parse, format } from '../lib/reader/xpointer.js';
  import Loading from '../components/Loading.svelte';
  import Empty from '../components/Empty.svelte';

  /** @type {{id: number}} */
  let { id } = $props();

  let info = $state(null);
  let error = $state('');
  let account = $state(localStorage.getItem('shelf.reader.account') || '');
  let accounts = $state(/** @type {string[]} */ ([]));

  // Chapters (or, for a text file, slices of it) and their sizes.
  let spine = $state(/** @type {{path: string, size: number}[]} */ ([]));
  let index = $state(0);
  let page = $state(0);
  let pages = $state(1);
  let busy = $state(true);

  let chrome = $state(true);
  let panel = $state(/** @type {null | 'toc' | 'search' | 'highlights' | 'settings'} */ (null));
  let selection = $state(/** @type {null | {text: string, start: string, end: string, rect: DOMRect}} */ (null));
  let noteFor = $state(/** @type {null | {start: string, end: string, text: string, id?: number, color?: string}} */ (null));
  let note = $state('');
  let definition = $state(/** @type {null | {word: string, result?: any, error?: string}} */ (null));

  let highlights = $state(/** @type {any[]} */ ([]));
  let query = $state('');
  let hits = $state(/** @type {any[] | null} */ (null));
  let searching = $state(false);
  let searchMark = $state(/** @type {null | {start: string, end: string}} */ (null));

  // The page follows the app's light or dark (the device's, or the Outpost
  // theme's mode) unless the reader picks one: opening a book at night must
  // not flash a white page after a black library.
  const defaults = { fontScale: 1, lineHeight: null, font: 'publisher', theme: 'auto', margin: 32 };
  let settings = $state({ ...defaults, ...safeJSON(localStorage.getItem('shelf.reader.settings')) });

  /** @type {HTMLIFrameElement} */
  let frame;
  /** @type {HTMLElement} */
  let stage;
  /** @type {PageView} */
  let view;
  let textChunks = /** @type {string[]} */ ([]);

  let appDark = $state(false);
  function readAppMode() {
    const cs = getComputedStyle(document.documentElement).colorScheme;
    appDark = cs.includes('dark') && !cs.includes('light') ? true : cs.includes('light') && !cs.includes('dark') ? false : matchMedia('(prefers-color-scheme: dark)').matches;
  }
  const theme = $derived(settings.theme === 'auto' ? (appDark ? 'dark' : 'light') : settings.theme);
  /** The settings as the page view takes them: the theme resolved. */
  const viewSettings = () => ({ ...$state.snapshot(settings), theme });

  // The toolbar button that opened the panel, which takes focus back when
  // the panel closes.
  let opener = /** @type {HTMLElement | null} */ (null);
  async function togglePanel(name, e) {
    if (panel === name) return closePanel();
    opener = e?.currentTarget ?? document.querySelector(`[data-panel="${name}"]`);
    panel = name;
    await tick();
    // Into the panel, so Tab does not first walk the page behind it. The
    // contents start at the chapter being read.
    const target = /** @type {HTMLElement | null} */ (
      document.querySelector('.panel .link.current') ?? document.querySelector('.panel input, .panel select, .panel .link, .panel .hit, .panel .quote, .panel [role="radio"]')
    );
    target?.scrollIntoView({ block: 'nearest' });
    target?.focus();
  }
  async function closePanel() {
    panel = null;
    await tick();
    opener?.focus();
  }

  let popWidth = $state(0);

  // From the keyboard, possibly from inside the book's frame: the field
  // takes focus here, in the page, or typing would go nowhere.
  async function openSearch() {
    opener = /** @type {HTMLElement | null} */ (document.querySelector('[aria-label="Search in this book"]'));
    panel = 'search';
    await tick();
    /** @type {HTMLInputElement | null} */ (document.querySelector('.search input'))?.focus();
  }

  // The page scheme reaches the toasts too, which live outside the reader.
  $effect(() => {
    document.documentElement.dataset.readerScheme = theme === 'dark' ? 'dark' : 'light';
    return () => delete document.documentElement.dataset.readerScheme;
  });

  const isXTC = $derived(info?.format === 'xtc');
  const atEnd = $derived(isXTC ? page >= (info?.pages ?? 1) - 1 : index >= spine.length - 1 && page >= pages - 1);
  const atStart = $derived(page === 0 && (isXTC || index === 0));
  // A book that fits on one page is all read once it is open: 100%, not 0%.
  const fraction = $derived(
    isXTC
      ? (info.pages > 1 ? page / (info.pages - 1) : 1)
      : spine.length === 1 && pages <= 1
        ? 1
        : bookFraction(spine.map((s) => s.size), index, pages > 1 ? page / (pages - 1) : 0),
  );
  const chapterTitle = $derived(titleFor(info?.toc ?? [], spine[index]?.path));

  function safeJSON(s) {
    try {
      return JSON.parse(s || '{}') || {};
    } catch {
      return {};
    }
  }

  const localKey = () => `shelf.reader.pos.${id}`;
  const readLocal = () => {
    const v = safeJSON(localStorage.getItem(localKey()));
    return v.ptr || v.page != null ? v : null;
  };

  onMount(() => {
    readAppMode();
    const mq = matchMedia('(prefers-color-scheme: dark)');
    const onMode = () => {
      readAppMode();
      if (view?.doc) view.relayout(viewSettings());
    };
    mq.addEventListener('change', onMode);
    load();
    // relayout reports back through onRelayout, which updates the page count
    // and records the place.
    const ro = new ResizeObserver(() => view?.doc && view.relayout());
    ro.observe(stage);
    const away = () => document.visibilityState === 'hidden' && flush(true);
    document.addEventListener('visibilitychange', away);
    window.addEventListener('pagehide', away);
    return () => {
      ro.disconnect();
      mq.removeEventListener('change', onMode);
      document.removeEventListener('visibilitychange', away);
      window.removeEventListener('pagehide', away);
      flush(true);
    };
  });

  async function load() {
    try {
      info = await api.readInfo(id);
      document.title = `${info.title} · shelf`;
      accounts = info.accounts ?? [];
      if (!account || !accounts.includes(account)) account = info.account || accounts[0] || '';
      if (info.format === 'txt') {
        const res = await fetch(fileUrl(id), { credentials: 'same-origin' });
        if (!res.ok) throw new Error(`The book's text could not be loaded (${res.status}).`);
        textChunks = chunkText(decode(await res.arrayBuffer()));
        spine = textChunks.map((c, i) => ({ path: String(i), size: c.length }));
      } else if (info.format === 'epub') {
        spine = info.spine;
      }
      if (!isXTC) {
        view = new PageView(frame, {
          onTap: (zone) => (zone === 'menu' ? toggleChrome() : zone === 'next' ? next() : prev()),
          onKey: key,
          onLink: follow,
          onSelect: (s) => (selection = s),
          onRelayout: () => {
            // A relayout can change the page count and the page the place is
            // on; the meter and the saved percentage must follow.
            page = view.page;
            pages = view.pages;
            sync();
          },
        });
      }
      highlights = account ? await api.highlights(id, account).catch(() => []) : [];
      await openAtStart();
    } catch (err) {
      error = err.message;
    } finally {
      busy = false;
    }
  }

  // Where to open: the newer of this browser's last place and the newest
  // position any device synced. When that is the reader's, say so and offer
  // the way back.
  async function openAtStart() {
    const local = readLocal();
    let remote = null;
    if (account) {
      try {
        remote = (await api.position(id, account)).position;
      } catch {
        // No position, or no account: open at the local place or the start.
      }
    }
    const pick = choose(local && { percentage: local.percentage ?? 0, timestamp: local.timestamp ?? 0 }, remote && { ...remote, web: remote.device_id === 'shelf-web' });
    if (pick === 'remote') {
      await goToRemote(remote);
      // Said only when it moved the reader somewhere new, and in shelf's own
      // terms (the chapter, or the meter's %), not the device's percentage,
      // which the device computes its own way and would disagree with the
      // meter right under it.
      await tick();
      const moved = local && Math.abs(fraction - (local.percentage ?? 0)) >= 0.01;
      if (moved && !remote.web && remote.device_id !== 'shelf-web') {
        const where = chapterTitle ? `in “${chapterTitle.replace(/^\d+\.\s*/, '')}”` : `at ${pct}%`;
        toast(`Opened where you left off on ${remote.device || 'your reader'}, ${where}.`, 'info', {
          label: `Back to ${Math.round((local.percentage ?? 0) * 100)}%`,
          run: () => goToLocal(local),
        });
      }
    } else if (pick === 'local') {
      await goToLocal(local);
    } else {
      await openSpine(firstLinear(), 0);
    }
    // Only now is there a place worth recording: before this, a resize or a
    // relayout would save the top of an empty frame over the real last place.
    ready = true;
    sync(false);
  }

  function firstLinear() {
    // Start where the text starts, not on a cover page that is only an image.
    const i = info?.start ?? 0;
    return Math.max(0, Math.min(i, spine.length - 1));
  }

  async function goToRemote(p) {
    if (isXTC) {
      const n = Number.parseInt(p.progress, 10);
      return showPage(Number.isFinite(n) && n > 0 ? n - 1 : Math.round(p.percentage * (info.pages - 1)));
    }
    const ptr = parse(p.progress);
    if (ptr?.fragment && ptr.fragment <= spine.length) {
      if (!(await openSpine(ptr.fragment - 1, 0))) return;
      if (view.goToPointer(p.progress)) return afterTurn();
    }
    const at = locate(spine.map((s) => s.size), p.percentage);
    if (!(await openSpine(at.index, 0))) return;
    view.goTo(Math.round(at.within * (view.pages - 1)));
    afterTurn();
  }

  async function goToLocal(l) {
    if (isXTC) return showPage(l.page ?? 0);
    const ptr = parse(l.ptr);
    const i = ptr?.fragment ? ptr.fragment - 1 : 0;
    if (!(await openSpine(Math.min(i, spine.length - 1), 0))) return;
    view.goToPointer(l.ptr);
    afterTurn();
  }

  // Which spine item the frame holds, -1 while one is loading or none is.
  // Kept apart from index, which is what the reader shows as current, so a
  // failed or superseded load never leaves the two disagreeing.
  let shown = -1;
  // Each openSpine call's number; a call that is no longer the newest stops
  // at its next await rather than turning pages in a document it did not ask
  // for.
  let opening = 0;

  /**
   * Shows spine item i at page p (negative counts from the end). Resolves
   * false when the item did not open, or a newer call took over.
   */
  async function openSpine(i, p) {
    if (i < 0 || i >= spine.length) return false;
    const seq = ++opening;
    busy = true;
    try {
      if (i !== shown) {
        shown = -1;
        let opened;
        if (info.format === 'txt') {
          opened = await view.open({ text: textChunks[i], base: '', fragment: i + 1, html: true, lang: info.language || document.documentElement.lang, title: info.title });
        } else {
          const url = readBase(id) + spine[i].path.split('/').map(encodeURIComponent).join('/');
          const res = await fetch(url, { credentials: 'same-origin' });
          if (!res.ok) throw new Error(`This chapter could not be loaded (${res.status}).`);
          const text = await res.text();
          if (seq !== opening) return false;
          opened = await view.open({ text, base: new URL(url, location.href).href, fragment: i + 1, lang: info.language || document.documentElement.lang, title: info.title });
        }
        if (!opened) return false;
        shown = i;
        if (seq !== opening) return false;
        index = i;
        view.layout(viewSettings());
      }
      if (seq !== opening) return false;
      view.goTo(p < 0 ? view.pages + p : p);
      afterTurn();
      return true;
    } catch (err) {
      if (seq === opening) toast(err.message, 'error');
      return false;
    } finally {
      if (seq === opening) busy = false;
    }
  }

  function afterTurn() {
    if (!view) return;
    page = view.page;
    pages = view.pages;
    selection = null;
    view.paint(highlights, searchMark);
    sync();
  }

  // Page turns wait while a chapter loads: a turn then would act on the
  // document being replaced, or start a second load past the first.
  async function next() {
    if (isXTC) return showPage(page + 1);
    if (busy || !view) return;
    // A search mark is for the page it was found on.
    searchMark = null;
    if (view.page < view.pages - 1) {
      view.goTo(view.page + 1);
      afterTurn();
    } else if (index < spine.length - 1) {
      await openSpine(index + 1, 0);
    }
  }

  async function prev() {
    if (isXTC) return showPage(page - 1);
    if (busy || !view) return;
    searchMark = null;
    if (view.page > 0) {
      view.goTo(view.page - 1);
      afterTurn();
    } else if (index > 0) {
      await openSpine(index - 1, -1);
    }
  }

  function showPage(n) {
    page = Math.max(0, Math.min(n, (info?.pages ?? 1) - 1));
    pages = info?.pages ?? 1;
    sync();
  }

  function key(e) {
    // Escape closes the note even while its field has the cursor.
    if (e.key === 'Escape' && noteFor) {
      noteFor = null;
      return;
    }
    // And a panel, from its search field or select too.
    if (e.key === 'Escape' && panel && !definition) {
      closePanel();
      return;
    }
    if (e.defaultPrevented || e.target?.closest?.('input, textarea, select')) return;
    if (e.key === '/' && !isXTC) {
      e.preventDefault();
      openSearch();
      return;
    }
    if (e.key === 't' && !isXTC && info?.toc?.length && !e.metaKey && !e.ctrlKey) {
      togglePanel('toc');
      return;
    }
    // Space on a focused control presses it; it must not also turn the page.
    if (e.key === ' ' && e.target?.closest?.('button, a[href], [role="radio"]')) return;
    if (['ArrowRight', 'PageDown', ' '].includes(e.key)) {
      e.preventDefault();
      e.shiftKey && e.key === ' ' ? prev() : next();
    } else if (['ArrowLeft', 'PageUp'].includes(e.key)) {
      e.preventDefault();
      prev();
    } else if (e.key === 'Escape') {
      if (definition) definition = null;
      else if (panel) closePanel();
      else chrome = !chrome;
    }
  }

  function toggleChrome() {
    if (panel) closePanel();
    else chrome = !chrome;
  }

  // A link inside the book: another chapter (and an anchor in it), or the
  // web, which opens in a new tab rather than inside the reader.
  async function follow(href) {
    const base = new URL(readBase(id), location.href).href;
    if (!href.startsWith(base)) {
      if (/^https?:/i.test(href)) window.open(href, '_blank', 'noopener,noreferrer');
      return;
    }
    const [rest, frag = ''] = href.slice(base.length).split('#');
    const path = decodeURIComponent(rest);
    const i = spine.findIndex((s) => s.path === path);
    if (i < 0) return;
    if (!(await openSpine(i, 0))) return;
    if (frag && view.goToId(decodeURIComponent(frag))) afterTurn();
  }

  // ---- position sync ----

  let saveTimer = 0;
  let pendingSave = null;

  function currentPosition() {
    if (isXTC) return { progress: String(page + 1), percentage: fraction, page };
    const ptr = view?.pointer();
    return ptr ? { progress: ptr, percentage: fraction, ptr } : null;
  }

  /** Records the place locally at once, and on the server after a pause. */
  let ready = false;

  function sync(debounce = true) {
    if (!ready) return;
    const pos = currentPosition();
    if (!pos) return;
    localStorage.setItem(localKey(), JSON.stringify({ ...pos, timestamp: Math.floor(Date.now() / 1000) }));
    pendingSave = pos;
    clearTimeout(saveTimer);
    if (debounce) saveTimer = window.setTimeout(() => flush(false), 2000);
  }

  function flush(leaving) {
    clearTimeout(saveTimer);
    const pos = pendingSave;
    if (!pos || !account) return;
    pendingSave = null;
    const body = { progress: pos.progress, percentage: pos.percentage };
    if (leaving) {
      // keepalive lets the last position out while the page is closing.
      fetch(`/v1/books/${id}/position?user=${encodeURIComponent(account)}`, {
        method: 'PUT',
        headers: { 'content-type': 'application/json', accept: 'application/json' },
        body: JSON.stringify(body),
        credentials: 'same-origin',
        keepalive: true,
      }).catch(() => {});
    } else {
      api.savePosition(id, account, body).catch(() => {
        // Kept locally; the next turn tries again.
        pendingSave = pendingSave ?? pos;
      });
    }
  }

  // ---- contents ----

  function titleFor(toc, path) {
    let found = '';
    const walk = (list) => {
      for (const t of list) {
        if (t.path === path && !found) found = t.title;
        if (t.children?.length) walk(t.children);
      }
    };
    walk(toc);
    return found;
  }

  async function openTOC(t) {
    const i = spine.findIndex((s) => s.path === t.path);
    if (i < 0) return;
    panel = null;
    if (!(await openSpine(i, 0))) return;
    if (t.fragment && view.goToId(t.fragment)) afterTurn();
    // Arrows then turn this book's pages, not nothing.
    frame?.focus();
  }

  // ---- search ----

  async function runSearch(e) {
    e?.preventDefault();
    const q = query.trim();
    if (!q) return;
    searching = true;
    try {
      if (info.format === 'txt') {
        hits = searchText(q);
      } else {
        hits = (await api.searchBook(id, q, 100)).hits ?? [];
      }
    } catch (err) {
      toast(err.message, 'error');
    } finally {
      searching = false;
    }
  }

  async function openHit(h) {
    panel = null;
    const p = parse(h.pointer);
    // The exact end when the hit carries one; adding the length is the
    // fallback, and falls short where the source breaks a line in the match.
    const end = h.end || (p && p.offset != null ? format({ ...p, offset: p.offset + (h.length ?? query.trim().length) }) : h.pointer);
    searchMark = { start: h.pointer, end };
    if (!(await openSpine(h.spine, 0))) return;
    view.goToPointer(h.pointer);
    afterTurn();
    frame?.focus();
  }

  // ---- highlights, notes, dictionary ----

  async function addHighlight(color = '', withNote = '') {
    const sel = selection ?? (noteFor && { ...noteFor });
    if (!sel || !account) {
      if (!account) toast('Choose a reader account under Aa to save highlights.', 'error');
      return;
    }
    try {
      const h = await api.addHighlight(id, account, { start: sel.start, end: sel.end, text: sel.text, color, note: withNote, percentage: fraction });
      highlights = [...highlights, h].sort((a, b) => a.percentage - b.percentage);
      view.clearSelection();
      selection = null;
      view.paint(highlights, searchMark);
    } catch (err) {
      toast(err.message, 'error');
    }
  }

  function startNote(h = null) {
    noteFor = h ? { ...h } : selection && { ...selection };
    note = h?.note ?? '';
    selection = null;
  }

  async function saveNote(e) {
    e.preventDefault();
    if (!noteFor) return;
    if (noteFor.id) {
      try {
        const u = await api.updateHighlight(noteFor.id, account, { note, color: noteFor.color ?? '' });
        highlights = highlights.map((h) => (h.id === u.id ? u : h));
      } catch (err) {
        toast(err.message, 'error');
      }
    } else {
      await addHighlight('', note);
    }
    noteFor = null;
  }

  async function removeHighlight(h) {
    try {
      await api.deleteHighlight(h.id, account);
      highlights = highlights.filter((x) => x.id !== h.id);
      view?.paint(highlights, searchMark);
      toast('Highlight removed.', 'info', {
        label: 'Undo',
        run: async () => {
          try {
            const back = await api.addHighlight(id, account, { start: h.start, end: h.end, text: h.text, color: h.color, note: h.note, percentage: h.percentage });
            highlights = [...highlights, back].sort((a, b) => a.percentage - b.percentage);
            view?.paint(highlights, searchMark);
          } catch (err) {
            toast(err.message, 'error');
          }
        },
      });
    } catch (err) {
      toast(err.message, 'error');
    }
  }

  async function goToHighlight(h) {
    panel = null;
    const p = parse(h.start);
    if (!p?.fragment) return;
    if (!(await openSpine(p.fragment - 1, 0))) return;
    view.goToPointer(h.start);
    afterTurn();
    frame?.focus();
  }

  // One word, or a short phrase WordNet may hold ("ice cream").
  // Once the server says there is no dictionary, Define stops being offered
  // for this visit rather than being a dead end on every selection.
  let noDictionary = $state(false);
  const definable = $derived(!noDictionary && selection && selection.text.length <= 40 && selection.text.split(/\s+/).length <= 3);

  async function define() {
    const word = selection.text.replace(/^[^\p{L}]+|[^\p{L}]+$/gu, '');
    definition = { word };
    selection = null;
    try {
      definition = { word, result: await api.define(word) };
    } catch (err) {
      if (err.status === 503) noDictionary = true;
      definition = { word, error: err.status === 503 ? 'install' : err.message };
    }
  }

  async function copy() {
    try {
      await navigator.clipboard.writeText(selection.text);
      toast('Copied.');
    } catch {
      toast('Copying was not allowed here.', 'error');
    }
    view.clearSelection();
    selection = null;
  }

  // ---- settings ----

  function setting(k, v) {
    settings = { ...settings, [k]: v };
    localStorage.setItem('shelf.reader.settings', JSON.stringify(settings));
    if (view?.doc) {
      view.relayout(viewSettings());
      afterTurn();
    }
  }

  function setAccount(a) {
    account = a;
    localStorage.setItem('shelf.reader.account', a);
    api.highlights(id, a).then((h) => ((highlights = h), view?.paint(h, searchMark))).catch(() => {});
    sync();
  }

  // ---- text files ----

  // A text file is shown as paragraphs, in slices of about 64 KB so a large
  // file does not lay out as one enormous document.
  function chunkText(text) {
    const paras = text.replace(/\r\n?/g, '\n').split(/\n\s*\n/);
    const out = [];
    let cur = '';
    for (const p of paras) {
      const html = `<p>${p.replace(/[&<>]/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;' })[c]).replace(/\n/g, '<br>')}</p>`;
      if (cur.length + html.length > 65536 && cur) {
        out.push(`<!doctype html><html><body>${cur}</body></html>`);
        cur = '';
      }
      cur += html;
    }
    out.push(`<!doctype html><html><body>${cur}</body></html>`);
    return out;
  }

  function decode(buf) {
    try {
      return new TextDecoder('utf-8', { fatal: true }).decode(buf);
    } catch {
      return new TextDecoder('windows-1252').decode(buf);
    }
  }

  function searchText(q) {
    const needle = q.toLowerCase();
    const out = [];
    textChunks.forEach((chunk, i) => {
      const doc = new DOMParser().parseFromString(chunk, 'text/html');
      [...doc.body.children].forEach((p, k) => {
        const t = p.textContent ?? '';
        let at = t.toLowerCase().indexOf(needle);
        while (at >= 0 && out.length < 100) {
          // Pointer offsets count code points; indexOf counts UTF-16 units,
          // which differ past the first astral character (an emoji, say).
          const cp = [...t.slice(0, at)].length;
          const base = `/body/DocFragment[${i + 1}]/body/p[${k + 1}]/text()`;
          out.push({
            spine: i,
            pointer: `${base}.${cp}`,
            end: `${base}.${cp + [...t.slice(at, at + needle.length)].length}`,
            snippet: t.slice(Math.max(0, at - 70), at + needle.length + 70),
            match_start: Math.min(at, 70),
            length: needle.length,
            percentage: bookFraction(spine.map((s) => s.size), i, k / doc.body.children.length),
          });
          at = t.toLowerCase().indexOf(needle, at + needle.length);
        }
      });
    });
    return out;
  }

  // Where the selection toolbar sits: above the selection, or below it when
  // there is no room, in page coordinates.
  const popAt = $derived.by(() => {
    if (!selection || !frame) return null;
    const f = frame.getBoundingClientRect();
    const r = selection.rect;
    // Clamped by the toolbar's measured width, so it never runs off a
    // phone's edge.
    const half = (popWidth || 340) / 2 + 8;
    const x = Math.min(Math.max(f.left + r.left + r.width / 2, half), window.innerWidth - half);
    const above = f.top + r.top > 80;
    return { x, y: above ? f.top + r.top - 10 : f.top + r.bottom + 10, above };
  });

  const pct = $derived(Math.round(fraction * 100));
</script>

<svelte:window onkeydown={key} />

<div class="reader theme-{theme} page-scheme-{theme === 'dark' ? 'dark' : 'light'}" class:chrome>
  <!-- Hidden bars are inert, so a keyboard cannot land on a button it
       cannot see. -->
  <header class="top" inert={!chrome}>
    <a class="btn ghost icon" href={bookPath(id)} aria-label="Close the book" title="Close the book"><ArrowLeft size={20} /></a>
    <div class="where">
      <span class="book-title">{info?.title ?? ''}</span>
      {#if chapterTitle}<span class="chapter">{chapterTitle}</span>{/if}
    </div>
    <div class="tools">
      {#if !isXTC && info?.toc?.length}
        <button class="btn ghost icon" data-panel="toc" aria-label="Contents" title="Contents (t)" aria-pressed={panel === 'toc'} onclick={(e) => togglePanel('toc', e)}><List size={20} /></button>
      {/if}
      {#if !isXTC}
        <button class="btn ghost icon" data-panel="search" aria-label="Search in this book" title="Search in this book (/)" aria-pressed={panel === 'search'} onclick={(e) => togglePanel('search', e)}><Search size={19} /></button>
        <button class="btn ghost icon" data-panel="highlights" aria-label="Highlights and notes" title="Highlights and notes" aria-pressed={panel === 'highlights'} onclick={(e) => togglePanel('highlights', e)}><Highlighter size={19} /></button>
      {/if}
      <button class="btn ghost icon" data-panel="settings" aria-label="Reading settings" title="Reading settings" aria-pressed={panel === 'settings'} onclick={(e) => togglePanel('settings', e)}><Type size={19} /></button>
    </div>
  </header>

  <div class="stage" bind:this={stage}>
    {#if error}
      <Empty title="This book could not be opened"><p>{error}</p><p><a href={bookPath(id)}>Back to the book</a></p></Empty>
    {:else if isXTC}
      <!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_noninteractive_element_interactions -->
      <img class="xtc" src={pageUrl(id, page)} alt="Page {page + 1} of {info.pages}" onclick={(e) => {
        const x = e.offsetX / e.currentTarget.clientWidth;
        x < 0.3 ? prev() : x > 0.7 ? next() : toggleChrome();
      }} />
    {:else}
      <iframe bind:this={frame} title={info?.title ? `${info.title}, ${chapterTitle || `part ${index + 1}`}` : 'Book'} sandbox="allow-same-origin allow-scripts"></iframe>
    {/if}
    {#if busy && !error}<div class="busy"><Loading /></div>{/if}
  </div>

  <footer class="bottom" inert={!chrome}>
    <button class="btn ghost icon" aria-label="Previous page" title="Previous page (Left arrow)" onclick={prev} disabled={busy || atStart}><ChevronLeft size={20} /></button>
    <div class="meter" role="group" aria-label="Progress">
      <div class="track" aria-hidden="true"><div class="fill" style:width="{fraction * 100}%"></div></div>
      <span class="small">{atEnd && info ? 'The end' : isXTC ? `Page ${page + 1} of ${info?.pages ?? 1}` : `${pages > 1 ? `${page + 1} of ${pages} in this chapter · ` : ''}${pct}%`}</span>
    </div>
    <button class="btn ghost icon" aria-label="Next page" title="Next page (Right arrow)" onclick={next} disabled={busy || atEnd}><ChevronRight size={20} /></button>
  </footer>

  {#if panel}
    <aside class="panel" aria-label={{ toc: 'Contents', search: 'Search in this book', highlights: 'Highlights and notes', settings: 'Reading settings' }[panel]}>
      <div class="panel-head">
        <h2>{{ toc: 'Contents', search: 'Search', highlights: 'Highlights', settings: 'Reading settings' }[panel]}</h2>
        <button class="btn ghost icon" aria-label="Close" title="Close (Esc)" onclick={closePanel}><X size={18} /></button>
      </div>

      {#if panel === 'toc'}
        {#snippet entries(list, depth)}
          <ul class="toc" style:--depth={depth}>
            {#each list as t, i (i)}
              <li>
                <button class="link" class:current={t.path === spine[index]?.path} onclick={() => openTOC(t)}>{t.title}</button>
                {#if t.children?.length}{@render entries(t.children, depth + 1)}{/if}
              </li>
            {/each}
          </ul>
        {/snippet}
        <nav aria-label="Contents">{@render entries(info.toc, 0)}</nav>
      {:else if panel === 'search'}
        <form class="search" role="search" onsubmit={runSearch}>
          <!-- svelte-ignore a11y_autofocus -->
          <input type="search" bind:value={query} placeholder="Find in this book" aria-label="Find in this book" autofocus />
          <button class="btn" disabled={searching || !query.trim()}>{searching ? 'Searching…' : 'Find'}</button>
        </form>
        {#if hits}
          <p class="muted small count" aria-live="polite">{hits.length === 0 ? 'Nothing found.' : `${hits.length}${hits.length >= 100 ? '+' : ''} ${hits.length === 1 ? 'place' : 'places'}`}</p>
          <ol class="hits">
            {#each hits as h, i (i)}
              <li>
                <!-- Hits are grouped under their chapter, named once: it says
                     more than "0%" down a list of hits near the start. -->
                {#if i === 0 || hits[i - 1].spine !== h.spine}
                  <h3 class="hit-group small">{titleFor(info?.toc ?? [], spine[h.spine]?.path) || `At ${Math.round(h.percentage * 100)}%`}</h3>
                {/if}
                <button class="hit" onclick={() => openHit(h)}>
                  <span class="hit-text">{h.snippet.slice(0, h.match_start)}<mark>{h.snippet.slice(h.match_start, h.match_start + (h.length ?? query.length))}</mark>{h.snippet.slice(h.match_start + (h.length ?? query.length))}</span>
                </button>
              </li>
            {/each}
          </ol>
        {/if}
      {:else if panel === 'highlights'}
        {#if !account}
          <p class="muted">Choose a reader account under <strong>Reading settings</strong> to keep highlights.</p>
        {:else if !highlights.length}
          <p class="muted">Select text in the book to highlight it or add a note. Highlights stay in shelf; the reader’s sync does not carry them.</p>
        {:else}
          <ol class="highlights">
            {#each highlights as h (h.id)}
              <li style:--swatch={HIGHLIGHT_COLORS[h.color || '']}>
                <button class="quote" onclick={() => goToHighlight(h)}><span class="hit-pct small muted">{titleFor(info?.toc ?? [], spine[(parse(h.start)?.fragment ?? 1) - 1]?.path) || `${Math.round(h.percentage * 100)}%`}</span> <span class="passage">{h.text}</span></button>
                {#if h.note}<p class="note">{h.note}</p>{/if}
                <div class="row small">
                  <button class="btn ghost small" onclick={() => startNote(h)}><StickyNote size={14} /> {h.note ? 'Edit note' : 'Add note'}</button>
                  <button class="btn ghost small" onclick={() => removeHighlight(h)}><Trash2 size={14} /> Remove</button>
                </div>
              </li>
            {/each}
          </ol>
        {/if}
      {:else if panel === 'settings'}
        <div class="settings">
          {#if !isXTC}
          <div class="setting">
            <span class="label">Text size</span>
            <div class="seg">
              <button class="btn ghost" onclick={() => setting('fontScale', Math.max(0.7, +(settings.fontScale - 0.1).toFixed(2)))}><span aria-hidden="true">A−</span><span class="visually-hidden">Smaller text</span></button>
              <span class="small">{Math.round(settings.fontScale * 100)}%</span>
              <button class="btn ghost" onclick={() => setting('fontScale', Math.min(2.2, +(settings.fontScale + 0.1).toFixed(2)))}><span aria-hidden="true">A+</span><span class="visually-hidden">Larger text</span></button>
            </div>
          </div>
          {/if}
          <!-- An XTC is pictures of pages: only the page colour applies. -->
          {#each [
            ...(isXTC ? [] : [
              { k: 'font', label: 'Font', options: [['publisher', 'Original'], ['serif', 'Serif'], ['sans', 'Sans']] },
              { k: 'lineHeight', label: 'Line spacing', options: [[null, 'Original'], [1.45, 'Snug'], [1.65, 'Airy']] },
              { k: 'margin', label: 'Margins', options: [[20, 'Narrow'], [32, 'Normal'], [56, 'Wide']] },
            ]),
            { k: 'theme', label: 'Page', options: [['auto', 'Auto'], ['light', 'Light'], ['sepia', 'Sepia'], ['dark', 'Dark']] },
          ] as s (s.k)}
            <div class="setting" role="radiogroup" aria-label={s.label}>
              <span class="label">{s.label}</span>
              <div class="seg">
                {#each s.options as [v, l] (l)}
                  <button class="btn ghost" role="radio" aria-checked={settings[s.k] === v} onclick={() => setting(s.k, v)}>{l}</button>
                {/each}
              </div>
            </div>
          {/each}
          <label class="setting">
            <span class="label">Sync as</span>
            <select value={account} onchange={(e) => setAccount(e.currentTarget.value)}>
              {#if !accounts.length}<option value="">No reader accounts</option>{/if}
              {#each accounts as a (a)}<option value={a}>{a}</option>{/each}
            </select>
          </label>
          <p class="muted small">Your place syncs with the reader through this account. Use the account your reader signs in with under KOReader sync.</p>
        </div>
      {/if}
    </aside>
  {/if}

  {#if selection && popAt}
    <div class="pop" class:above={popAt.above} bind:clientWidth={popWidth} style:left="{popAt.x}px" style:top="{popAt.y}px" role="toolbar" aria-label="Selection">
      {#each Object.entries(SWATCHES) as [c, solid] (c)}
        <button class="swatch" style:--swatch={solid} aria-label="Highlight {c}" title="Highlight {c}" onclick={() => addHighlight(c)}></button>
      {/each}
      <span class="divider" aria-hidden="true"></span>
      <button class="btn ghost small" title="Note" onclick={() => startNote()}><StickyNote size={15} /><span class="pop-label">Note</span></button>
      {#if definable}<button class="btn ghost small" title="Define" onclick={define}><BookOpenText size={15} /><span class="pop-label">Define</span></button>{/if}
      <button class="btn ghost small" aria-label="Copy" title="Copy" onclick={copy}><Copy size={15} /></button>
    </div>
  {/if}

  {#if noteFor}
    <div class="sheet" role="dialog" aria-modal="true" aria-label="Note">
      <form onsubmit={saveNote}>
        <blockquote>{noteFor.text}</blockquote>
        <!-- svelte-ignore a11y_autofocus -->
        <textarea bind:value={note} rows="4" placeholder="Your note" aria-label="Note" autofocus maxlength="4000"></textarea>
        <div class="row end">
          <button type="button" class="btn ghost" onclick={() => (noteFor = null)}>Cancel</button>
          <button class="btn primary">Save</button>
        </div>
      </form>
    </div>
  {/if}

  {#if definition}
    <div class="sheet define" role="dialog" aria-label="Definition of {definition.word}">
      <div class="panel-head">
        <h2>{definition.word}</h2>
        <button class="btn ghost icon" aria-label="Close" onclick={() => (definition = null)}><X size={18} /></button>
      </div>
      {#if definition.error === 'install'}
        <p class="muted">The dictionary is not installed. Run <code>shelf dict install</code> on the server once; it downloads WordNet into shelf’s storage and lookups stay on your machine.</p>
      {:else if definition.error}
        <p class="muted">{definition.error}</p>
      {:else if !definition.result}
        <Loading />
      {:else if !definition.result.entries?.length}
        <p class="muted">No entry for “{definition.word}”.</p>
      {:else}
        {#if definition.result.bases?.length && !definition.result.bases.includes(definition.result.word)}<p class="muted small">From <strong>{definition.result.bases.join(', ')}</strong></p>{/if}
        {#each definition.result.entries as entry, k (k)}
          <h3 class="pos">{entry.pos}{entry.lemma.replaceAll('_', ' ') !== definition.result.word ? ` · ${entry.lemma.replaceAll('_', ' ')}` : ''}</h3>
          <ol class="senses">
            {#each entry.senses as s, i (i)}
              <li>
                {s.definition}
                {#each s.examples ?? [] as ex (ex)}<span class="example">“{ex}”</span>{/each}
                {#if s.synonyms?.length}<span class="syn small muted">Also: {s.synonyms.join(', ')}</span>{/if}
              </li>
            {/each}
          </ol>
        {/each}
        {#if definition.result.attribution}<p class="muted small attrib">{definition.result.attribution}</p>{/if}
      {/if}
    </div>
  {/if}
</div>

<style>
  /* The page's ground and ink match THEMES in view.js. Each theme also sets
     the colour scheme, so the panels and sheets (light-dark() tokens) take
     the page's mode rather than the device's. */
  .reader {
    --page-bg: #ffffff;
    --page-ink: #1d1d1f;
    color-scheme: light;
    position: fixed;
    inset: 0;
    display: grid;
    grid-template-rows: auto minmax(0, 1fr) auto;
    background: var(--page-bg);
    color: var(--page-ink);
    padding: env(safe-area-inset-top) env(safe-area-inset-right) env(safe-area-inset-bottom) env(safe-area-inset-left);
  }

  .reader.theme-sepia {
    --page-bg: #f6efe1;
    --page-ink: #3b2f22;
    color-scheme: light;
  }

  .reader.theme-dark {
    --page-bg: #000000;
    --page-ink: #f5f5f7;
    color-scheme: dark;
  }

  /* The bars fade rather than leave, so the page does not jump when they
     come back. */
  .top,
  .bottom {
    display: flex;
    align-items: center;
    gap: 0.5rem;
    padding: 0.4rem 0.75rem;
    transition: opacity var(--dur) var(--ease-out);
  }

  .reader:not(.chrome) .top,
  .reader:not(.chrome) .bottom {
    opacity: 0;
    pointer-events: none;
  }

  /* Ghost controls take the page's ink; a primary keeps its own. */
  .reader .btn:not(.primary) {
    color: inherit;
  }

  .where {
    flex: 1;
    min-width: 0;
    display: grid;
    text-align: center;
  }

  .book-title,
  .chapter {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .book-title {
    font-weight: 600;
    font-size: var(--text-meta);
  }

  .chapter {
    font-size: var(--text-small);
    opacity: 0.65;
  }

  .tools {
    display: flex;
    gap: 0.1rem;
  }

  .btn[aria-pressed='true'] {
    background: color-mix(in srgb, currentColor 12%, transparent);
  }

  .stage {
    position: relative;
    min-height: 0;
    display: grid;
    place-items: center;
  }

  iframe {
    width: min(100%, 46rem);
    height: 100%;
    border: 0;
    display: block;
    background: var(--page-bg);
  }

  /* Fitted inside the stage, so a tall page never runs under the footer. */
  .xtc {
    position: absolute;
    inset: 0;
    margin: auto;
    max-width: 100%;
    max-height: 100%;
    object-fit: contain;
    image-rendering: auto;
    cursor: pointer;
  }

  .busy {
    position: absolute;
    inset: 0;
    display: grid;
    place-items: center;
    background: color-mix(in srgb, var(--page-bg) 70%, transparent);
  }

  .meter {
    flex: 1;
    display: grid;
    gap: 0.3rem;
    justify-items: center;
    font-variant-numeric: tabular-nums;
  }

  .meter .small {
    opacity: 0.7;
  }

  .track {
    width: min(100%, 24rem);
    height: 3px;
    border-radius: 2px;
    background: color-mix(in srgb, currentColor 14%, transparent);
    overflow: hidden;
  }

  .fill {
    height: 100%;
    background: currentColor;
    opacity: 0.7;
  }

  .panel {
    position: absolute;
    top: calc(3.25rem + env(safe-area-inset-top));
    right: max(0.75rem, env(safe-area-inset-right));
    bottom: calc(3.5rem + env(safe-area-inset-bottom));
    width: min(24rem, calc(100vw - 1.5rem));
    overflow: auto;
    background: var(--layer);
    color: var(--ink);
    border: var(--layer-edge-w) solid var(--layer-edge);
    border-radius: var(--radius);
    box-shadow: var(--float);
    padding: 0.5rem 1rem 1rem;
    z-index: 5;
  }

  .panel-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    position: sticky;
    top: -0.5rem;
    background: inherit;
    padding: 0.5rem 0;
  }

  .panel-head h2 {
    font-size: var(--text-lede);
    margin: 0;
  }

  .panel .btn:not(.primary) {
    color: inherit;
  }

  .toc {
    list-style: none;
    margin: 0;
    padding: 0 0 0 calc(var(--depth) * 0.9rem);
  }

  .link {
    all: unset;
    display: block;
    width: 100%;
    box-sizing: border-box;
    padding: 0.45rem 0.5rem;
    border-radius: var(--radius-sm);
    cursor: pointer;
  }

  .link:hover,
  .hit:hover,
  .quote:hover {
    background: var(--tile);
  }

  .link:focus-visible,
  .hit:focus-visible,
  .quote:focus-visible {
    outline: var(--focus-w) solid var(--focus);
    outline-offset: var(--focus-off-inset);
  }

  .link.current {
    font-weight: 650;
  }

  .search {
    display: flex;
    gap: 0.5rem;
  }

  .search input {
    flex: 1;
    min-width: 0;
  }

  .count {
    margin: 0.75rem 0 0.25rem;
  }

  .hits,
  .highlights,
  .senses {
    list-style: none;
    margin: 0;
    padding: 0;
  }

  .hit,
  .quote {
    all: unset;
    display: block;
    width: 100%;
    box-sizing: border-box;
    padding: 0.55rem 0.5rem;
    border-radius: var(--radius-sm);
    cursor: pointer;
    line-height: 1.45;
    font-size: var(--text-meta);
  }

  .hit-group {
    margin: 0.85rem 0.5rem 0.15rem;
    font-weight: var(--weight-strong);
    color: var(--muted);
  }

  .hit-pct {
    display: block;
    font-variant-numeric: tabular-nums;
  }

  .hit mark {
    background: rgb(255 149 0 / 0.35);
    color: inherit;
    border-radius: 2px;
  }

  .highlights li {
    margin: 0.5rem 0 0.75rem;
  }

  /* The passage wears its highlight, as it does in the book. */
  .quote .passage {
    background: var(--swatch);
    border-radius: 2px;
    box-decoration-break: clone;
    -webkit-box-decoration-break: clone;
    padding: 0 0.1em;
  }

  .note {
    margin: 0.25rem 0.5rem;
    font-size: var(--text-meta);
    white-space: pre-wrap;
  }

  .settings {
    display: grid;
    gap: 1rem;
  }

  .setting {
    display: grid;
    gap: 0.35rem;
  }

  .label {
    font-size: var(--text-small);
    font-weight: 600;
    color: var(--muted);
  }

  .seg {
    display: flex;
    align-items: center;
    gap: 0.25rem;
    background: var(--tile);
    border-radius: var(--radius-sm);
    padding: 0.2rem;
  }

  .seg .btn {
    flex: 1;
  }

  .seg [aria-checked='true'] {
    background: var(--ground);
    font-weight: 600;
  }

  .seg .small {
    flex: 1;
    text-align: center;
    font-variant-numeric: tabular-nums;
  }

  .pop {
    position: fixed;
    z-index: 6;
    transform: translate(-50%, -100%);
    display: flex;
    align-items: center;
    gap: 0.25rem;
    padding: 0.3rem;
    background: var(--ink);
    color: var(--ground);
    border-radius: var(--radius);
    box-shadow: var(--float);
  }

  .pop:not(.above) {
    transform: translate(-50%, 0);
  }

  .pop .btn:not(.primary) {
    color: inherit;
  }

  /* A solid dot inside a larger target: the padding is the hit area. */
  .swatch {
    all: unset;
    box-sizing: content-box;
    width: 1.25rem;
    height: 1.25rem;
    padding: 0.3rem;
    border-radius: 50%;
    background: var(--swatch);
    background-clip: content-box;
    cursor: pointer;
  }

  @media (pointer: coarse) {
    .swatch {
      padding: 0.75rem;
    }
  }

  /* On a phone the toolbar is icons: with 44px targets, words would push it
     past the screen. The word stays the button's name. */
  @media (max-width: 480px) {
    .pop-label {
      position: absolute;
      width: 1px;
      height: 1px;
      overflow: hidden;
      clip-path: inset(50%);
      white-space: nowrap;
    }
  }

  .swatch:focus-visible {
    outline: var(--focus-w) solid var(--focus);
    outline-offset: var(--focus-off);
  }

  .divider {
    width: 1px;
    align-self: stretch;
    background: color-mix(in srgb, var(--ground) 25%, transparent);
    margin: 0 0.2rem;
  }

  .sheet {
    position: fixed;
    z-index: 7;
    left: 50%;
    bottom: calc(4rem + env(safe-area-inset-bottom));
    transform: translateX(-50%);
    width: min(30rem, calc(100vw - 1.5rem));
    max-height: 60vh;
    overflow: auto;
    background: var(--layer);
    color: var(--ink);
    border: var(--layer-edge-w) solid var(--layer-edge);
    border-radius: var(--radius);
    box-shadow: var(--float);
    padding: 1rem;
  }

  .sheet .btn:not(.primary) {
    color: inherit;
  }

  .sheet blockquote {
    margin: 0 0 0.75rem;
    font-style: italic;
    font-size: var(--text-meta);
    color: var(--muted);
    max-height: 6rem;
    overflow: auto;
  }

  .sheet textarea {
    width: 100%;
    box-sizing: border-box;
  }

  .row {
    display: flex;
    gap: 0.5rem;
    align-items: center;
  }

  .row.end {
    justify-content: flex-end;
    margin-top: 0.75rem;
  }

  .define .pos {
    font-size: var(--text-meta);
    font-weight: var(--weight-strong);
    color: var(--muted);
    margin: 0.9rem 0 0.25rem;
  }

  .senses li {
    margin: 0.4rem 0;
    line-height: 1.45;
  }

  .example {
    display: block;
    font-style: italic;
    color: var(--muted);
  }

  .syn {
    display: block;
  }

  .attrib {
    margin-top: 1rem;
  }

  @media (max-width: 600px) {
    /* Beside four icons a phone has room for one line: the chapter when
       there is one, which is the more useful. */
    .where:has(.chapter) .book-title {
      display: none;
    }

    .panel {
      left: 0.5rem;
      right: 0.5rem;
      width: auto;
    }
  }
</style>
