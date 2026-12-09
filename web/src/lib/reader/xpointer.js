// KOReader-style XPointers: the position format the e-reader's progress sync
// speaks, so a place read on the web is a place the reader can open, and the
// other way round.
//
//   /body/DocFragment[3]/body/div[2]/p[17]/text().42
//
// DocFragment[N] is the 1-based spine index. Each later step is an element's
// local name and its 1-based index among the element siblings of the same
// name; KOReader leaves the index out when an element is the only one of its
// name, so both forms are read, and the index is always written.
// text()[k].N names the element's k-th child text node ([1] is left out) and
// N is an offset into it in Unicode code points, not UTF-16 units: KOReader's
// meaning, and internal/epub's, which writes search hits this way.

const STEP = /^([A-Za-z_][\w.-]*?)(?::([A-Za-z_][\w.-]*))?(?:\[(\d+)\])?$/;

/**
 * @typedef {{name: string, index: number}} Step
 * @typedef {{fragment: number | null, steps: Step[], offset: number | null, textIndex?: number}} Pointer
 */

/** @returns {Pointer | null} */
export function parse(ptr) {
  if (typeof ptr !== 'string' || !ptr.startsWith('/')) return null;
  let rest = ptr;
  let offset = null;
  let textIndex = 1;
  const text = /\/text\(\)(?:\[(\d+)\])?(?:\.(\d+))?$/.exec(rest);
  if (text) {
    textIndex = text[1] === undefined ? 1 : Math.max(1, Number(text[1]));
    offset = text[2] === undefined ? 0 : Number(text[2]);
    rest = rest.slice(0, text.index);
  }
  const parts = rest.split('/').filter(Boolean);
  if (parts[0] !== 'body') return null;
  let fragment = null;
  let i = 1;
  const frag = /^DocFragment(?:\[(\d+)\])?$/.exec(parts[1] ?? '');
  if (frag) {
    fragment = frag[1] === undefined ? 1 : Number(frag[1]);
    i = 2;
    // Inside a fragment the path starts again at the document's own body.
    if (parts[2] === 'body') i = 3;
  }
  /** @type {Step[]} */
  const steps = [];
  for (; i < parts.length; i++) {
    const m = STEP.exec(parts[i]);
    if (!m) return null;
    // A prefixed name (svg:image) is matched by its local part.
    steps.push({ name: (m[2] ?? m[1]).toLowerCase(), index: m[3] === undefined ? 1 : Number(m[3]) });
  }
  return textIndex > 1 ? { fragment, steps, offset, textIndex } : { fragment, steps, offset };
}

/** @param {Pointer} p */
export function format(p) {
  let out = '/body';
  if (p.fragment != null) out += `/DocFragment[${p.fragment}]/body`;
  for (const s of p.steps) out += `/${s.name}[${s.index}]`;
  if (p.offset != null) out += `/text()${(p.textIndex ?? 1) > 1 ? `[${p.textIndex}]` : ''}.${p.offset}`;
  return out;
}

const localName = (el) => (el.localName || el.nodeName || '').toLowerCase();
const SKIP = new Set(['script', 'style', 'head']);

/** The element path from body to el, or null when el is not inside body. */
export function stepsTo(body, el) {
  /** @type {Step[]} */
  const steps = [];
  let cur = el;
  while (cur && cur !== body) {
    const parent = cur.parentElement ?? cur.parentNode;
    if (!parent) return null;
    const name = localName(cur);
    let index = 1;
    for (let sib = cur.previousElementSibling; sib; sib = sib.previousElementSibling) {
      if (localName(sib) === name) index++;
    }
    steps.unshift({ name, index });
    cur = parent;
  }
  return cur === body ? steps : null;
}

/** The element a path names under body, or null. */
export function resolveSteps(body, steps) {
  let cur = body;
  for (const s of steps) {
    let n = 0;
    let next = null;
    for (let c = cur.firstElementChild; c; c = c.nextElementSibling) {
      if (localName(c) === s.name && ++n === s.index) {
        next = c;
        break;
      }
    }
    if (!next) return null;
    cur = next;
  }
  return cur;
}

function* textNodes(el) {
  const doc = el.ownerDocument;
  const walker = doc.createTreeWalker(el, 4 /* SHOW_TEXT */, {
    acceptNode: (n) => {
      for (let p = n.parentNode; p && p !== el; p = p.parentNode) {
        if (SKIP.has(localName(p))) return 2; // FILTER_REJECT
      }
      return 1; // FILTER_ACCEPT
    },
  });
  for (let n = walker.nextNode(); n; n = walker.nextNode()) yield n;
}

/** Character offset of (node, offset) within el's text. */
export function textOffset(el, node, offset) {
  if (node.nodeType !== 3) return 0;
  let total = 0;
  for (const t of textNodes(el)) {
    if (t === node) return total + offset;
    total += t.data.length;
  }
  return total;
}

/** The text node and offset in it that a character offset into el names. */
export function pointAt(el, offset) {
  let last = null;
  for (const t of textNodes(el)) {
    if (offset <= t.data.length) return { node: t, offset };
    offset -= t.data.length;
    last = t;
  }
  return last ? { node: last, offset: last.data.length } : { node: el, offset: 0 };
}

// Code points in the first n UTF-16 units of s, and back.
const codePoints = (s, n) => [...s.slice(0, n)].length;
function utf16(s, cp) {
  let i = 0;
  for (const ch of s) {
    if (cp-- <= 0) break;
    i += ch.length;
  }
  return i;
}

/**
 * The pointer for a DOM position in a spine document. A position in text
 * names the text node's parent element, which node it is among the
 * element's text children, and the offset in it.
 * @returns {string | null}
 */
export function fromPosition(body, node, offset, fragment) {
  if (node.nodeType !== 3) {
    // A boundary between children: name the child it sits before. Only an
    // element or text child can be named; a comment or processing
    // instruction there stands for the next one that can, or the parent.
    let child = node.childNodes?.[offset];
    while (child && child.nodeType !== 1 && child.nodeType !== 3) child = child.nextSibling;
    if (child) return fromPosition(body, child, 0, fragment);
    const steps = stepsTo(body, node);
    return steps ? format({ fragment, steps, offset: null }) : null;
  }
  const el = node.parentElement;
  if (!el) return null;
  const steps = stepsTo(body, el);
  if (!steps) return null;
  let textIndex = 0;
  for (const c of el.childNodes) {
    if (c.nodeType === 3) textIndex++;
    if (c === node) break;
  }
  return format({ fragment, steps, offset: codePoints(node.data, offset), textIndex });
}

/** A DOM position for a pointer in the document whose body is given. */
export function toPosition(body, ptr) {
  const p = typeof ptr === 'string' ? parse(ptr) : ptr;
  if (!p) return null;
  // Walk as far as the path still holds: a pointer written by another
  // renderer may name a wrapper this document does not have, and the
  // nearest ancestor that does exist is still the right neighbourhood.
  let steps = p.steps;
  let el = resolveSteps(body, steps);
  let exact = true;
  while (!el && steps.length) {
    steps = steps.slice(0, -1);
    el = resolveSteps(body, steps);
    exact = false;
  }
  if (!el) return null;
  if (!exact || p.offset == null) return { node: el, offset: 0 };
  let k = 0;
  for (const c of el.childNodes) {
    if (c.nodeType === 3 && ++k === (p.textIndex ?? 1)) {
      if (p.offset <= [...c.data].length) return { node: c, offset: utf16(c.data, p.offset) };
      break;
    }
  }
  // The text node is not there as numbered (a renderer that drops blank
  // text nodes counts differently), or the offset runs past it: read the
  // offset across the element's text, still in code points.
  return pointAtCodePoint(el, p.offset);
}

/** Like pointAt, but the offset counts code points, as pointers do. */
function pointAtCodePoint(el, offset) {
  let last = null;
  for (const t of textNodes(el)) {
    const n = [...t.data].length;
    if (offset <= n) return { node: t, offset: utf16(t.data, offset) };
    offset -= n;
    last = t;
  }
  return last ? { node: last, offset: last.data.length } : { node: el, offset: 0 };
}
