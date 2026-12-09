// One spine document, laid out as pages in a sandboxed frame.
//
// A book's XHTML is untrusted: an EPUB can carry scripts, forms, and links
// to anywhere. It is fetched as text, parsed with DOMParser (which runs
// nothing), stripped of everything executable or outward-facing, and
// imported into a frame whose own Content-Security-Policy allows no script
// and no request off shelf's origin. The frame keeps allow-scripts only so
// the reader's own listeners, attached from this page, fire in it (a frame
// without it gets no events); with no script element, no handler attribute
// and script-src 'none', nothing of the book's can run. The same policy is
// sent on the resource endpoint itself, for anyone who opens a chapter's URL
// directly.
//
// Pages are CSS columns on the frame's root, one column per screen, turned
// by scrolling the root sideways: the browser's own line breaking, with no
// measuring of text in JavaScript.

import { fromPosition, toPosition, parse } from './xpointer.js';

const FRAME_CSP =
  "default-src 'none'; img-src 'self' data: blob:; style-src 'self' 'unsafe-inline'; font-src 'self' data:; media-src 'self'; script-src 'none'; form-action 'none'; base-uri 'self'";

const DROP = new Set([
  'script', 'noscript', 'iframe', 'frame', 'frameset', 'object', 'embed', 'applet', 'form', 'input',
  'button', 'select', 'textarea', 'meta', 'base', 'portal', 'template', 'dialog',
]);
// SMIL elements can rewrite a link or a source after sanitizing has passed it.
const ANIMATE = new Set(['set', 'animate', 'animatemotion', 'animatetransform']);
const URL_ATTRS = ['href', 'src', 'xlink:href', 'action', 'formaction', 'poster', 'data', 'background', 'srcset'];
const XLINK = 'http://www.w3.org/1999/xlink';

/**
 * Whether a URL attribute names a scheme that runs or renders markup. The
 * URL parser drops ASCII tabs and newlines anywhere in a URL ("java\tscript:"
 * is javascript:) and trims spaces and controls around it, so all of those
 * are dropped before matching. Exported for tests.
 */
export function unsafeURL(value) {
  const v = String(value).replace(/[\u0000- ]/g, '').toLowerCase();
  return /^(javascript|vbscript|data:text\/html|data:image\/svg|data:application\/xhtml)/.test(v);
}

/**
 * The link a click inside the book activates, or null. Not only <a href>: an
 * SVG <a> links by xlink:href (which the selector a[href] does not match), an
 * <area> by its href, and MathML may put href on any element. A link missed
 * here would navigate the frame itself, away from the reader and out from
 * under its policy, so every element carrying an href counts. Exported for
 * tests.
 * @param {any} target
 * @returns {{el: Element, href: string} | null}
 */
export function linkFor(target) {
  for (let n = target; n && n.nodeType !== 9; n = n.parentNode) {
    if (n.nodeType !== 1) continue;
    const href = n.getAttribute('href') ?? n.getAttributeNS(XLINK, 'href');
    if (href != null) return { el: n, href };
  }
  return null;
}

/** Removes what could run or reach outside the book. Exported for tests. */
export function sanitize(root) {
  const doomed = [];
  const walker = root.ownerDocument.createTreeWalker(root, 1 /* SHOW_ELEMENT */);
  for (let el = /** @type {Element | null} */ (walker.currentNode); el; el = /** @type {Element | null} */ (walker.nextNode())) {
    const name = (el.localName || '').toLowerCase();
    if (
      DROP.has(name) ||
      (name === 'link' && !/\bstylesheet\b/i.test(el.getAttribute('rel') || '')) ||
      (ANIMATE.has(name) && /href|src/i.test(el.getAttribute('attributeName') || ''))
    ) {
      doomed.push(el);
      continue;
    }
    for (const attr of [...el.attributes]) {
      const a = attr.name.toLowerCase();
      if (a.startsWith('on') || a === 'srcdoc' || a === 'target' || a === 'ping') {
        el.removeAttributeNode(attr);
      } else if (URL_ATTRS.includes(a) && unsafeURL(attr.value)) {
        el.removeAttributeNode(attr);
      }
    }
  }
  for (const el of doomed) el.remove();
}

/** Parses a spine document leniently: strict XHTML first, HTML if that fails. */
export function parseDocument(text) {
  const parser = new DOMParser();
  let doc = parser.parseFromString(text, 'application/xhtml+xml');
  if (doc.getElementsByTagName('parsererror').length || !doc.body) {
    doc = parser.parseFromString(text, 'text/html');
  }
  return doc;
}

// The frame is a document of its own to a screen reader: it needs its
// language, for pronunciation, and a title.
const skeleton = (base, lang, dir, title) =>
  `<!doctype html><html${lang ? ` lang="${esc(lang)}"` : ''}${dir ? ` dir="${esc(dir)}"` : ''}><head><meta charset="utf-8">` +
  `<meta http-equiv="Content-Security-Policy" content="${FRAME_CSP}">` +
  (base ? `<base href="${esc(base)}">` : '') +
  `<title>${esc(title || 'Book')}</title>` +
  `</head><body></body></html>`;

function esc(s) {
  return String(s).replace(/[&"<>]/g, (c) => ({ '&': '&amp;', '"': '&quot;', '<': '&lt;', '>': '&gt;' })[c]);
}

/**
 * @typedef {{fontScale: number, lineHeight: number | null, font: 'publisher' | 'serif' | 'sans',
 *            theme: 'light' | 'sepia' | 'dark', margin: number}} Settings
 */

// The page is the Showroom's ground and ink: white and #1d1d1f by day, true
// black and #f5f5f7 at night. Sepia is the one reading-only ground, an
// option a reader picks, never the default. Links stay ink, underlined, as
// everywhere in shelf (the One Accent Rule).
export const THEMES = {
  light: { bg: '#ffffff', ink: '#1d1d1f', select: 'rgb(0 0 0 / 0.14)' },
  sepia: { bg: '#f6efe1', ink: '#3b2f22', select: 'rgb(59 47 34 / 0.16)' },
  dark: { bg: '#000000', ink: '#f5f5f7', select: 'rgb(255 255 255 / 0.24)' },
};
const FONTS = {
  serif: "'Iowan Old Style', 'Palatino Linotype', Palatino, Georgia, serif",
  sans: "-apple-system, BlinkMacSystemFont, 'Segoe UI', Inter, Roboto, sans-serif",
};
// Highlights are the one place the reader adds colour, because the colour
// is the reader's own marking. Translucent over the text; the solid form is
// what the toolbar's swatches show, so a swatch looks like its button and
// not like a muddy tint over the dark bar.
export const HIGHLIGHT_COLORS = {
  '': 'rgb(255 214 10 / 0.38)',
  yellow: 'rgb(255 214 10 / 0.38)',
  green: 'rgb(52 199 89 / 0.32)',
  blue: 'rgb(10 132 255 / 0.28)',
  pink: 'rgb(255 55 95 / 0.26)',
};
export const SWATCHES = { yellow: '#ffd60a', green: '#34c759', blue: '#0a84ff', pink: '#ff375f' };

// What a book without styles of its own reads in: the browser's default is
// Times at a line height near 1.15, a wall of text on a tablet. :where keeps
// it at zero specificity and it sits first in the head, so any rule the
// publisher wrote still wins.
const BASE_CSS = `
:where(body) { font-family: 'Iowan Old Style', 'Palatino Linotype', Palatino, Georgia, serif; line-height: 1.5; }
:where(p) { margin: 0 0 0.6em; }
:where(html[lang]) :where(p, li, blockquote, dd) { hyphens: auto; }
`;

// On a black page a translucent highlight goes muddy (yellow at 38% over
// black is olive); it needs more of its colour to read as the same mark.
const darker = (rgba) => rgba.replace(/\/ ([0-9.]+)\)$/, (_, a) => `/ ${Math.min(0.62, Number(a) * 1.6).toFixed(2)})`);

function readerCSS(s, w, h) {
  const t = THEMES[s.theme] ?? THEMES.light;
  const m = Math.round(s.margin);
  const font = s.font !== 'publisher' ? FONTS[s.font] : null;
  // A justified column under about 45 characters opens rivers between the
  // words; a phone's column is set ragged instead.
  const narrow = w - 2 * m < 420;
  return `
html {
  margin: 0 !important; height: ${h}px !important; box-sizing: border-box;
  padding: ${Math.round(m * 0.9)}px ${m}px !important;
  column-width: ${w - 2 * m}px !important; column-gap: ${2 * m}px !important; column-fill: auto !important;
  overflow: hidden !important;
  font-size: ${Math.round(s.fontScale * 100)}% !important;
  background: ${t.bg} !important; color: ${t.ink} !important;
  -webkit-text-size-adjust: none; text-size-adjust: none;
  overflow-wrap: break-word; hyphens: manual;
}
body { margin: 0 !important; padding: 0 !important; background: transparent !important; color: inherit; max-width: none !important; }
${s.theme !== 'light' ? `body * { color: inherit !important; background-color: transparent !important; border-color: currentColor; }` : ''}
${font ? `body, body * { font-family: ${font} !important; }` : ''}
${s.lineHeight ? `p, li, blockquote, dd, dt, div, span { line-height: ${s.lineHeight} !important; }` : ''}
a { color: inherit; text-decoration-thickness: 1px; text-underline-offset: 0.15em; }
${narrow ? 'p, li, blockquote, dd { text-align: start !important; }' : ''}
img, svg, video { max-width: 100% !important; max-height: ${h - 2 * Math.round(m * 0.9)}px !important; object-fit: contain; break-inside: avoid; }
pre { white-space: pre-wrap; }
table { max-width: 100%; }
${s.theme === 'dark' ? 'img { filter: brightness(0.9); }' : ''}
${Object.entries(HIGHLIGHT_COLORS)
  .map(([k, v]) => `::highlight(hl-${k || 'default'}) { background-color: ${s.theme === 'dark' ? darker(v) : v}; }`)
  .join('\n')}
::highlight(hl-search) { background-color: ${s.theme === 'dark' ? 'rgb(255 149 0 / 0.6)' : 'rgb(255 149 0 / 0.45)'}; }
::selection { background: ${t.select}; }
`;
}

export class PageView {
  /**
   * @param {HTMLIFrameElement} frame
   * @param {{onLink?: (href: string) => void, onTap?: (zone: 'prev' | 'next' | 'menu') => void,
   *          onSelect?: (sel: {text: string, start: string, end: string, rect: DOMRect} | null) => void,
   *          onKey?: (e: KeyboardEvent) => void, onRelayout?: () => void}} hooks
   */
  constructor(frame, hooks = {}) {
    this.frame = frame;
    this.hooks = hooks;
    this.page = 0;
    this.pages = 1;
    this.fragment = 1;
    /** @type {Settings} */
    this.settings = { fontScale: 1, lineHeight: null, font: 'publisher', theme: 'light', margin: 32 };
    this.width = 0;
    this.height = 0;
    // Opens run one at a time, and only the newest asked for proceeds. Two
    // overlapping opens would otherwise share one load event and both fill
    // the frame: styles appended twice and every listener wired twice, so
    // one key press turned two pages.
    this.generation = 0;
    /** @type {Promise<unknown>} */
    this.opening = Promise.resolve();
  }

  get doc() {
    return this.frame.contentDocument;
  }

  /**
   * Shows a document. `text` is the spine document's source, `base` the
   * absolute URL its relative links resolve against, `fragment` its 1-based
   * spine position for pointers.
   */
  async open(doc) {
    const gen = ++this.generation;
    const run = this.opening.then(() => (gen === this.generation ? this.load(doc, gen) : false));
    this.opening = run.catch(() => {});
    return run;
  }

  /** @returns {Promise<boolean>} false when a newer open superseded this one */
  async load({ text, base, fragment, html = false, lang = '', title = '' }, gen) {
    const src = html ? new DOMParser().parseFromString(text, 'text/html') : parseDocument(text);
    sanitize(src.documentElement);
    this.fragment = fragment;
    const root = src.documentElement;
    await new Promise((resolve) => {
      this.frame.addEventListener('load', resolve, { once: true });
      // The chapter's own language, else the book's (from its metadata).
      this.frame.srcdoc = skeleton(base, root.getAttribute('lang') || root.getAttribute('xml:lang') || lang, root.getAttribute('dir'), title);
    });
    if (gen !== this.generation) return false;
    const doc = this.doc;
    const defaults = doc.createElement('style');
    defaults.id = 'shelf-base';
    defaults.textContent = BASE_CSS;
    doc.head.append(defaults);
    const loads = [];
    for (const el of src.head ? [...src.head.children] : []) {
      const name = el.localName.toLowerCase();
      if (name === 'style' || name === 'link') {
        const node = /** @type {HTMLElement} */ (doc.importNode(el, true));
        if (name === 'link') {
          loads.push(
            new Promise((r) => {
              node.addEventListener('load', r, { once: true });
              node.addEventListener('error', r, { once: true });
            }),
          );
        }
        doc.head.append(node);
      }
    }
    const body = src.body ?? src.documentElement;
    for (const a of body.attributes) {
      if (a.name === 'class' || a.name === 'id' || a.name === 'dir' || a.name === 'lang') doc.body.setAttribute(a.name, a.value);
    }
    doc.body.replaceChildren(...[...body.childNodes].map((n) => doc.importNode(n, true)));
    const style = doc.createElement('style');
    style.id = 'shelf-reader';
    doc.head.append(style);
    this.wire(doc);
    // Stylesheets change the layout; wait for them, but not forever.
    await Promise.race([Promise.all(loads), new Promise((r) => setTimeout(r, 2500))]);
    if (gen !== this.generation) return false;
    this.layout();
    // Images and web fonts arriving later change the page count; keep the
    // reading place across the change.
    for (const img of doc.images) if (!img.complete) img.addEventListener('load', () => this.doc === doc && this.relayout(), { once: true });
    doc.fonts?.ready.then(() => this.doc === doc && this.relayout());
    return true;
  }

  /** Applies size and settings, and counts pages. */
  layout(settings = this.settings) {
    this.settings = settings;
    const doc = this.doc;
    if (!doc) return;
    this.width = this.frame.clientWidth;
    this.height = this.frame.clientHeight;
    const style = doc.getElementById('shelf-reader');
    if (style) style.textContent = readerCSS(settings, this.width, this.height);
    const root = doc.documentElement;
    // Mid-load the frame's document can be empty; the load's own layout
    // follows.
    if (!root) return;
    this.pages = Math.max(1, Math.round(root.scrollWidth / this.width));
    this.goTo(Math.min(this.page, this.pages - 1));
  }

  /** Lays out again, keeping the text at the top of the page in view. */
  relayout(settings = this.settings) {
    const ptr = this.pointer();
    this.layout(settings);
    if (ptr) this.goToPointer(ptr);
    this.hooks.onRelayout?.();
  }

  goTo(page) {
    this.page = Math.max(0, Math.min(page, this.pages - 1));
    const root = this.doc?.documentElement;
    if (root) root.scrollLeft = this.page * this.width;
  }

  /** The pointer at the top of the current page. */
  pointer() {
    const doc = this.doc;
    if (!doc) return null;
    const m = Math.round(this.settings.margin);
    const xs = [m + 2, this.width / 2];
    for (let y = Math.round(m * 0.9) + 4; y < this.height - m; y += 14) {
      for (const x of xs) {
        const pos = caretAt(doc, x, y);
        if (pos && pos.node.nodeType === 3 && pos.node.data.trim()) {
          return fromPosition(doc.body, pos.node, pos.offset, this.fragment);
        }
      }
    }
    return `/body/DocFragment[${this.fragment}]/body`;
  }

  /** The page a DOM position falls on. */
  pageOf(node, offset) {
    const doc = this.doc;
    const range = doc.createRange();
    try {
      range.setStart(node, offset);
      // A collapsed range has no box in some engines; measure the character
      // at the offset instead, which is the one that has to be on the page.
      if (node.nodeType === 3 && offset < node.data.length) range.setEnd(node, offset + 1);
    } catch {
      range.selectNode(node);
    }
    const rect = range.getClientRects()[0] ?? (node.nodeType === 1 ? node.getBoundingClientRect() : node.parentElement?.getBoundingClientRect());
    if (!rect) return 0;
    const abs = rect.left + doc.documentElement.scrollLeft;
    return Math.max(0, Math.min(this.pages - 1, Math.floor(abs / this.width)));
  }

  /** Turns to the page holding a pointer; reports whether it resolved. */
  goToPointer(ptr) {
    const doc = this.doc;
    const pos = doc && toPosition(doc.body, ptr);
    if (!pos) return false;
    this.goTo(this.pageOf(pos.node, pos.offset));
    return true;
  }

  /** Turns to an element by id, for links into this document. */
  goToId(id) {
    const el = id && this.doc?.getElementById(id);
    if (!el) return false;
    this.goTo(this.pageOf(el, 0));
    return true;
  }

  /** A DOM Range for a start and end pointer, or null. */
  range(start, end) {
    const doc = this.doc;
    const a = doc && toPosition(doc.body, start);
    const b = doc && toPosition(doc.body, end);
    if (!a || !b) return null;
    const r = doc.createRange();
    try {
      r.setStart(a.node, a.offset);
      r.setEnd(b.node, b.offset);
    } catch {
      return null;
    }
    return r;
  }

  /**
   * Paints highlights with the CSS Custom Highlight API, which marks ranges
   * without changing the document: wrapping them in elements would shift the
   * element indices and text offsets every pointer is made of.
   * @param {{start: string, end: string, color?: string}[]} list
   * @param {{start: string, end: string} | null} search
   */
  paint(list, search = null) {
    const win = /** @type {any} */ (this.frame.contentWindow);
    if (!win?.CSS?.highlights || !win.Highlight) return;
    win.CSS.highlights.clear();
    const groups = {};
    for (const h of list) {
      const p = parse(h.start);
      if (!p || p.fragment !== this.fragment) continue;
      const r = this.range(h.start, h.end);
      if (r) (groups[h.color || 'default'] ??= []).push(r);
    }
    for (const [k, ranges] of Object.entries(groups)) win.CSS.highlights.set(`hl-${k}`, new win.Highlight(...ranges));
    if (search) {
      const r = this.range(search.start, search.end);
      if (r) win.CSS.highlights.set('hl-search', new win.Highlight(r));
    }
  }

  clearSelection() {
    this.frame.contentWindow?.getSelection()?.removeAllRanges();
  }

  wire(doc) {
    doc.addEventListener('click', (e) => {
      const link = linkFor(e.target);
      if (link) {
        // The frame never follows a link itself; the reader decides.
        e.preventDefault();
        let href;
        try {
          href = new URL(link.href.trim(), doc.baseURI).href;
        } catch {
          return;
        }
        this.hooks.onLink?.(href);
        return;
      }
      if (!doc.getSelection()?.isCollapsed) return;
      const x = e.clientX;
      this.hooks.onTap?.(x < this.width * 0.3 ? 'prev' : x > this.width * 0.7 ? 'next' : 'menu');
    });
    doc.addEventListener('keydown', (e) => this.hooks.onKey?.(e));
    let sx = 0;
    let sy = 0;
    doc.addEventListener('touchstart', (e) => ((sx = e.touches[0].clientX), (sy = e.touches[0].clientY)), { passive: true });
    doc.addEventListener('touchend', (e) => {
      const dx = e.changedTouches[0].clientX - sx;
      const dy = e.changedTouches[0].clientY - sy;
      if (Math.abs(dx) > 50 && Math.abs(dx) > Math.abs(dy) * 1.5 && doc.getSelection()?.isCollapsed) {
        this.hooks.onTap?.(dx < 0 ? 'next' : 'prev');
      }
    });
    let pending = 0;
    doc.addEventListener('selectionchange', () => {
      clearTimeout(pending);
      pending = window.setTimeout(() => this.hooks.onSelect?.(this.selection()), 250);
    });
  }

  /** The current selection as pointers, or null. */
  selection() {
    const doc = this.doc;
    const sel = doc?.getSelection();
    if (!sel || sel.isCollapsed || !sel.rangeCount) return null;
    const r = sel.getRangeAt(0);
    const text = sel.toString().trim();
    if (!text) return null;
    const start = fromPosition(doc.body, r.startContainer, r.startOffset, this.fragment);
    const end = fromPosition(doc.body, r.endContainer, r.endOffset, this.fragment);
    if (!start || !end) return null;
    const rect = r.getBoundingClientRect();
    return { text, start, end, rect };
  }

  /** The fraction of this document read at the current page. */
  get within() {
    return this.pages > 1 ? this.page / (this.pages - 1) : 0;
  }
}

function caretAt(doc, x, y) {
  if (doc.caretPositionFromPoint) {
    const p = doc.caretPositionFromPoint(x, y);
    return p ? { node: p.offsetNode, offset: p.offset } : null;
  }
  if (doc.caretRangeFromPoint) {
    const r = doc.caretRangeFromPoint(x, y);
    return r ? { node: r.startContainer, offset: r.startOffset } : null;
  }
  return null;
}
