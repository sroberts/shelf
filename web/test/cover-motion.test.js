// Motion is for a change of state and never loops (outpost-service-spec.md
// §18). A cover still loading once swept a sheen across its slot forever;
// now the slot holds still and the image fades in once when it arrives.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync, readdirSync } from 'node:fs';
import { join, relative } from 'node:path';
import { fileURLToPath } from 'node:url';

const src = fileURLToPath(new URL('../src/', import.meta.url));
const read = (rel) => readFileSync(join(src, rel), 'utf8');
const style = (text) => text.match(/<style>([\s\S]*?)<\/style>/)[1];

test('a loading cover holds still and its image fades in once', () => {
  const css = style(read('components/Cover.svelte'));
  assert.doesNotMatch(css, /infinite|alternate|animation-iteration-count/);
  assert.doesNotMatch(css, /@keyframes|animation:/);
  // The fade is on the theme's enter timing, so a 0ms theme or base.css's
  // reduced-motion stop makes it instant.
  const img = css.match(/\n\s*img \{([^}]*)\}/)?.[1];
  assert.ok(img, 'a rule for img');
  assert.match(img, /transition: opacity var\(--dur-enter\) var\(--ease-out\);/);
  // The waiting slot is a flat tone, and the image waits unseen inside it.
  assert.match(css, /\.cover\.loading \{\s*background: var\(--tile-2\);\s*\}/);
  assert.match(css, /\.cover\.loading img \{\s*opacity: 0;\s*\}/);
  assert.doesNotMatch(css, /\.cover\.loading::(before|after)/);
});

// The loading dot's pulse is the one loop left on main; #71 replaces it with
// an arrive-once animation and pins that in theme-conform.test.js. Once it
// lands this exemption matches nothing.
const pending = new Set(['components/Loading.svelte']);

function walk(dir) {
  return readdirSync(dir, { withFileTypes: true }).flatMap((e) =>
    e.isDirectory() ? walk(join(dir, e.name)) : /\.(svelte|css|js)$/.test(e.name) ? [join(dir, e.name)] : [],
  );
}

test('nothing in web/src animates forever', () => {
  const looping = walk(src)
    .map((f) => relative(src, f).split('\\').join('/'))
    .filter((rel) => !pending.has(rel))
    .filter((rel) => /\binfinite\b/.test(readFileSync(join(src, rel), 'utf8')));
  assert.deepEqual(looping, []);
});
