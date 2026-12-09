import { test } from 'node:test';
import assert from 'node:assert/strict';
import { parse, format } from '../src/lib/reader/xpointer.js';
import { bookFraction, locate, pageFraction, choose } from '../src/lib/reader/progress.js';
import { unsafeURL, linkFor } from '../src/lib/reader/view.js';

test('xpointer: KOReader forms parse, and are written with every index', () => {
  const p = parse('/body/DocFragment[3]/body/div[2]/p[17]/text().42');
  assert.deepEqual(p, { fragment: 3, steps: [{ name: 'div', index: 2 }, { name: 'p', index: 17 }], offset: 42 });
  assert.equal(format(p), '/body/DocFragment[3]/body/div[2]/p[17]/text().42');
  // An only child of its name has no index in KOReader's output.
  assert.equal(format(parse('/body/DocFragment[2]/body/div/p[3]')), '/body/DocFragment[2]/body/div[1]/p[3]');
  // A bare fragment, as the e-reader may send.
  assert.deepEqual(parse('/body/DocFragment[5]'), { fragment: 5, steps: [], offset: null });
  // text() with no offset is the start of the text.
  assert.equal(parse('/body/DocFragment[1]/body/p[2]/text()').offset, 0);
  // Prefixed names match by local name.
  assert.deepEqual(parse('/body/DocFragment[1]/body/svg:svg/svg:image').steps, [
    { name: 'svg', index: 1 },
    { name: 'image', index: 1 },
  ]);
});

test('xpointer: anything else is not a pointer', () => {
  for (const bad of ['', 'body/p', '/html/body', '/body/DocFragment[2]/body/p[x]', null, 42, '/body/p[1]/../../x']) {
    assert.equal(parse(bad), null, String(bad));
  }
});

test('progress: a book fraction and its location round-trip', () => {
  const sizes = [100, 300, 600];
  assert.equal(bookFraction(sizes, 0, 0), 0);
  assert.equal(bookFraction(sizes, 1, 0.5), 0.25);
  assert.equal(bookFraction(sizes, 2, 1), 1);
  assert.deepEqual(locate(sizes, 0.25), { index: 1, within: 0.5 });
  assert.deepEqual(locate(sizes, 1), { index: 2, within: 1 });
  assert.deepEqual(locate([], 0.5), { index: 0, within: 0 });
  assert.equal(bookFraction(sizes, 9, 0.5), 0);
  assert.equal(pageFraction(0, 1), 0);
  assert.equal(pageFraction(4, 5), 1);
});

test('progress: the newer position wins, and near-equal ones keep the web’s', () => {
  const local = { percentage: 0.2, timestamp: 100 };
  assert.equal(choose(null, null), null);
  assert.equal(choose(local, null), 'local');
  assert.equal(choose(null, { percentage: 0.4, timestamp: 50 }), 'remote');
  assert.equal(choose(local, { percentage: 0.4, timestamp: 200, device: 'x4pro' }), 'remote');
  assert.equal(choose(local, { percentage: 0.4, timestamp: 50, device: 'x4pro' }), 'local');
  assert.equal(choose(local, { percentage: 0.203, timestamp: 200, device: 'x4pro' }), 'local');
});

test('xpointer: a text node index is read, and written only past the first', () => {
  const p = parse('/body/DocFragment[2]/body/p[1]/text()[3].7');
  assert.deepEqual(p, { fragment: 2, steps: [{ name: 'p', index: 1 }], offset: 7, textIndex: 3 });
  assert.equal(format(p), '/body/DocFragment[2]/body/p[1]/text()[3].7');
  assert.equal(format({ ...p, textIndex: 1 }), '/body/DocFragment[2]/body/p[1]/text().7');
});

test('view: script and markup URLs are caught however they are spelled', () => {
  for (const bad of ['javascript:alert(1)', ' JavaScript:x', 'java\tscript:x', 'java\nscript:x', '\u0001javascript:x', 'vbscript:x', 'data:text/html,<b>', 'data:image/svg+xml,<svg>']) {
    assert.equal(unsafeURL(bad), true, JSON.stringify(bad));
  }
  for (const ok of ['chapter2.xhtml#n1', 'https://example.org/', 'data:image/png;base64,AAAA', '../images/a.jpg']) {
    assert.equal(unsafeURL(ok), false, ok);
  }
});

test('view: every element carrying an href is a link the reader intercepts', () => {
  const XLINK = 'http://www.w3.org/1999/xlink';
  const el = (attrs, parent = null, ns = {}) => ({
    nodeType: 1,
    parentNode: parent,
    getAttribute: (n) => attrs[n] ?? null,
    getAttributeNS: (u, n) => (ns[u] ?? {})[n] ?? null,
  });
  const doc = { nodeType: 9, parentNode: null };
  // An SVG <a xlink:href>: a[href] never matched it, so a click navigated the frame.
  const svgA = el({}, doc, { [XLINK]: { href: 'https://elsewhere.example/' } });
  assert.equal(linkFor({ nodeType: 3, parentNode: el({}, svgA) })?.href, 'https://elsewhere.example/');
  // <area href>, MathML href, or a plain <a href>.
  assert.equal(linkFor(el({ href: 'c2.xhtml' }, doc))?.href, 'c2.xhtml');
  // Text with no link above it.
  assert.equal(linkFor({ nodeType: 3, parentNode: el({ class: 'p' }, doc) }), null);
});
