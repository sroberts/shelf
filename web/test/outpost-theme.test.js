// shelf against the Outpost theme contract (outpost-service-spec.md §18):
// every token it reads is a real one and has a fallback, so standalone shelf
// looks as it always has, and each group the spec names (type and density,
// borders and elevation, focus, motion, icons) is taken from the theme.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync, readdirSync } from 'node:fs';
import { join } from 'node:path';
import { markOutpostTheme, themed } from '../src/lib/theme.js';

const src = new URL('../src/', import.meta.url).pathname;
const read = (rel) => readFileSync(join(src, rel), 'utf8');

/** Every stylesheet and component, with its text. */
const files = readdirSync(src, { recursive: true })
  .filter((f) => /\.(css|svelte)$/.test(f))
  .map((f) => ({ file: f, text: read(f) }));

/** The style text of each file: a .css whole, a component's <style> block. */
const styles = files.map(({ file, text }) => ({ file, css: file.endsWith('.css') ? text : (text.match(/<style>([\s\S]*?)<\/style>/)?.[1] ?? '') }));

const tokensCSS = read('styles/tokens.css');
const baseCSS = read('styles/base.css');

// The token list, as internal/theme/theme.go in Outpost defines it.
const known = new Set(
  `bg surface surface-raised rule text text-press text-dim field-edge layer-edge accent on-accent focus focus-core
   danger danger-plate on-danger danger-ink ok warn font-sans font-mono radius radius-pill
   text-base text-sm text-lg text-xl text-2xl text-ratio leading weight-strong space control-height density
   border-width shadow-1 shadow-2 overlay focus-width focus-offset duration-fast duration ease
   icon-size icon-stroke icon-join icon-cap`.split(/\s+/),
);

/** The value a custom property is given in tokens.css's :root. */
function token(name) {
  const m = tokensCSS.match(new RegExp(`\\n\\s*${name}:\\s*([^;]+);`));
  assert.ok(m, `${name} is defined in tokens.css`);
  return m[1].replace(/\s+/g, ' ').trim();
}

test('every --op-* shelf reads is a real token, and every read has a fallback', () => {
  let reads = 0;
  for (const { file, text } of files) {
    for (const m of text.matchAll(/var\(\s*--op-([a-z0-9-]+)\s*([,)])/g)) {
      reads++;
      assert.ok(known.has(m[1]), `--op-${m[1]} in ${file} is not an Outpost theme token`);
      assert.equal(m[2], ',', `var(--op-${m[1]}) in ${file} has no fallback, so it breaks without Outpost`);
    }
  }
  assert.ok(reads > 40, `only ${reads} reads of the theme`);
});

test('type and density come from the theme, with the Showroom sizes as fallbacks', () => {
  assert.equal(token('--text-display'), 'var(--op-text-2xl, clamp(1.75rem, 1.35rem + 1.6vw, 2.5rem))');
  assert.equal(token('--text-title'), 'var(--op-text-xl, 1.25rem)');
  assert.equal(token('--text-lede'), 'var(--op-text-lg, 1.0625rem)');
  assert.equal(token('--text-body'), 'var(--op-text-base, 1rem)');
  assert.equal(token('--text-meta'), 'var(--op-text-sm, 0.875rem)');
  // 0.875rem * 13 / 14 is the Showroom's 0.8125rem; never under 12px.
  assert.equal(token('--text-small'), 'max(0.75rem, calc(var(--op-text-sm, 0.875rem) * 13 / 14))');
  assert.equal(token('--leading'), 'var(--op-leading, 1.5)');
  assert.equal(token('--weight-strong'), 'var(--op-weight-strong, 650)');
  assert.equal(token('--space'), 'var(--op-space, 0.5rem)');
  assert.equal(token('--control-h'), 'var(--op-control-height, 2.25rem)');
  assert.equal(token('--field-h'), 'var(--op-control-height, 2.5rem)');
  assert.equal(token('--control-h-tight'), 'var(--op-control-height, 2rem)');

  assert.match(baseCSS, /body \{[^}]*font: 400 var\(--text-body\) \/ var\(--leading\) var\(--sans\);/);
  assert.match(baseCSS, /h3 \{[^}]*font-weight: var\(--weight-strong\);/);
  assert.match(baseCSS, /\.btn \{[^}]*min-height: var\(--control-h\);/);
  assert.match(baseCSS, /select,\ntextarea \{[^}]*min-height: var\(--field-h\);/);

  // Interface sizes are read from the scale, not set in rem of their own.
  // A book's description is reading, not interface, and keeps its own.
  for (const { file, css } of styles) {
    for (const m of css.matchAll(/font-size:\s*([0-9.]+)(rem|px);/g)) {
      const at = css.slice(0, m.index);
      const allowed = file === 'routes/Book.svelte' && /\.description p \{[^}]*$/.test(at);
      assert.ok(allowed, `${file} sets font-size: ${m[1]}${m[2]} outside the scale`);
    }
  }
});

test('a finger keeps a 44px target under a compact theme', () => {
  const coarse = baseCSS.slice(baseCSS.indexOf('@media (pointer: coarse)'));
  assert.match(coarse, /min-height: max\(var\(--field-h\), 2\.75rem\);/);
  assert.match(coarse, /\.btn\.small \{\s*min-height: max\(var\(--control-h\), 2\.75rem\);/);
  assert.match(coarse, /\.btn\.icon \{\s*min-width: max\(var\(--control-h\), 2\.75rem\);/);
  // And 16px in fields, so iOS doesn't zoom on focus.
  assert.match(coarse, /font-size: max\(var\(--text-body\), 1rem\);/);
  const lib = read('routes/Library.svelte');
  assert.match(lib, /\.pill select \{\s*min-height: max\(var\(--control-h-tight\), 2\.75rem\);/);
});

test('borders: rules take the theme weight, a control or field edge never drops under 1px', () => {
  assert.equal(token('--rule-w'), 'var(--op-border-width, 1px)');
  assert.equal(token('--edge-w'), 'max(var(--op-border-width, 1px), 1px)');
  assert.match(baseCSS, /border: var\(--edge-w\) solid var\(--field-border\);/);
  for (const { file, css } of styles) {
    assert.doesNotMatch(css, /\b1px solid var\(--hairline\)/, `${file} draws a hairline at a fixed 1px`);
    assert.doesNotMatch(css, /border(-[a-z]+)?:\s*1px solid/, `${file} draws a border at a fixed 1px`);
  }
});

test('elevation: shadows and the scrim are the theme’s, and a floating layer stands off in a flat theme', () => {
  assert.match(token('--float'), /^var\( --op-shadow-2, /);
  assert.equal(token('--raise'), 'var(--op-shadow-1, none)');
  assert.match(token('--scrim'), /^var\(--op-overlay, light-dark\(/);
  assert.equal(token('--layer'), 'var(--op-surface-raised, light-dark(#ffffff, #000000))');
  // The layer edge, falling back to the rule on an older Outpost.
  assert.match(token('--layer-edge'), /^var\(--op-layer-edge, var\(--op-rule, light-dark\(#[0-9a-f]{6}, #[0-9a-f]{6}\)\)\)$/);
  // Standalone a layer has no border, as before.
  assert.equal(token('--layer-edge-w'), 'var(--op-border-width, 0px)');

  // Every floating layer: the dialog (Confirm and the edit form), the
  // account menu and the drop card.
  const layers = [
    ['styles/base.css', /\ndialog \{([^}]*)\}/],
    ['App.svelte', /\n\s*\.menu \{([^}]*)\}/],
    ['routes/Library.svelte', /\n\s*\.drop-card \{([^}]*)\}/],
  ];
  for (const [file, re] of layers) {
    const rule = read(file).match(re)?.[1];
    assert.ok(rule, `${file} has its floating layer`);
    assert.match(rule, /background: var\(--layer\);/, `${file}: layer surface`);
    assert.match(rule, /border: var\(--layer-edge-w\) solid var\(--layer-edge\);/, `${file}: layer edge`);
    assert.match(rule, /box-shadow: var\(--float\);/, `${file}: layer shadow`);
  }
  assert.match(baseCSS, /dialog::backdrop \{[^}]*background: var\(--scrim\);/);
});

test('focus is an outline of the theme’s width and colour, at its offset', () => {
  assert.equal(token('--focus'), 'var(--op-focus, light-dark(#1d1d1f, #f5f5f7))');
  assert.equal(token('--focus-w'), 'var(--op-focus-width, 2px)');
  assert.equal(token('--focus-off'), 'var(--op-focus-offset, 2px)');
  assert.equal(token('--focus-off-field'), 'var(--op-focus-offset, -1px)');
  assert.equal(token('--focus-off-inset'), 'var(--op-focus-offset, -2px)');
  let rings = 0;
  for (const { file, css } of styles) {
    for (const m of css.matchAll(/outline:\s*([^;]+);(\s*outline-offset:\s*([^;]+);)?/g)) {
      if (/^(none|0)$/.test(m[1].trim())) continue;
      rings++;
      assert.equal(m[1].trim(), 'var(--focus-w) solid var(--focus)', `${file}: ${m[0]}`);
      assert.match(m[3] ?? '', /^var\(--focus-off(-field|-inset)?\)$/, `${file}: ${m[0]} has no themed offset`);
    }
  }
  assert.ok(rings >= 6, `only ${rings} focus rings found`);
});

test('motion: every transition and animation is timed and eased by the theme', () => {
  for (const name of ['--dur-fast', '--dur-press', '--dur', '--dur-move', '--dur-lift', '--dur-enter', '--dur-fill']) {
    assert.match(token(name), /^var\(--op-duration(-fast)?, [0-9.]+s\)$/, name);
  }
  assert.equal(token('--ease-out'), 'var(--op-ease, cubic-bezier(0.16, 1, 0.3, 1))');
  let timed = 0;
  for (const { file, css } of styles) {
    for (const m of css.matchAll(/\b(transition|animation):\s*([^;]+);/g)) {
      const value = m[2].trim();
      if (value === 'none !important') continue;
      // The loading pulse repeats while it waits; it stops under reduced
      // motion with the rest (below).
      if (file === 'components/Loading.svelte' && value.startsWith('pulse ')) continue;
      // So does a cover's sheen while its image is on its way.
      if (file === 'components/Cover.svelte' && value.startsWith('sheen ')) continue;
      for (const part of value.split(/,(?![^(]*\))/)) {
        timed++;
        assert.match(part.trim(), /^[a-z-]+ var\(--dur(-[a-z]+)?\) var\(--ease-out\)$/, `${file}: ${m[1]}: ${part.trim()}`);
      }
    }
  }
  assert.ok(timed > 15, `only ${timed} timed parts found`);
});

test('nothing waits on a transition or animation to end, and reduced motion stops the keyframes', () => {
  // Comments may say so; code may not.
  const code = (t) => t.replace(/\/\*[\s\S]*?\*\//g, '').replace(/<!--[\s\S]*?-->/g, '').replace(/^\s*\/\/.*$/gm, '');
  for (const { file, text } of files) {
    assert.doesNotMatch(code(text), /transitionend|animationend/i, file);
  }
  for (const f of readdirSync(join(src, 'lib'), { recursive: true })) {
    if (!/\.(js|svelte)$/.test(f)) continue;
    assert.doesNotMatch(code(read(join('lib', f))), /transitionend|animationend/i, `lib/${f}`);
  }
  const reduced = baseCSS.slice(baseCSS.indexOf('@media (prefers-reduced-motion: reduce)'));
  assert.match(reduced, /\* \{\s*transition: none !important;\s*animation: none !important;/);
  // shelf links theme.css, which restates the 0ms durations itself; it never
  // applies theme.json inline, so there is nothing of its own to restate.
  for (const { file, text } of files) assert.doesNotMatch(text, /theme\.json/, file);
});

test('icons take the theme’s size, stroke, joins and caps under a theme', () => {
  assert.equal(token('--icon-size'), 'var(--op-icon-size, 1em)');
  assert.equal(token('--icon-stroke'), 'var(--op-icon-stroke, 2)');
  assert.equal(token('--icon-join'), 'var(--op-icon-join, round)');
  assert.equal(token('--icon-cap'), 'var(--op-icon-cap, round)');
  const rule = baseCSS.match(/:root\[data-outpost-theme\] svg\.lucide \{([^}]*)\}/)?.[1] ?? '';
  assert.match(rule, /stroke-width: var\(--icon-stroke\);/);
  assert.match(rule, /stroke-linejoin: var\(--icon-join\);/);
  assert.match(rule, /stroke-linecap: var\(--icon-cap\);/);
  const size = baseCSS.match(/:root\[data-outpost-theme\] svg\.lucide:not\(\.own-size\) \{([^}]*)\}/)?.[1] ?? '';
  assert.match(size, /width: var\(--icon-size\);/);
  assert.match(size, /height: var\(--icon-size\);/);
});

test('the root is marked only while the theme is linked', () => {
  const doc = (linked) => {
    const attrs = {};
    return { attrs, querySelector: (sel) => (linked && sel.includes('/.outpost/theme.css') ? {} : null), documentElement: { setAttribute: (k, v) => (attrs[k] = v) } };
  };
  const on = doc(true);
  markOutpostTheme(on);
  assert.ok(themed(on));
  assert.equal(on.attrs['data-outpost-theme'], '');
  const off = doc(false);
  markOutpostTheme(off);
  assert.ok(!themed(off));
  assert.deepEqual(off.attrs, {});
  assert.match(read('main.js'), /markOutpostTheme\(\);\n(\/\/.*\n)*mount\(/, 'marked before the app mounts');
});

test('icons are Lucide outlines with a word, never an emoji or a glyph', () => {
  for (const { file, text } of files.filter((f) => f.file.endsWith('.svelte'))) {
    const markup = text.replace(/<script[\s\S]*?<\/script>/g, '').replace(/<style>[\s\S]*?<\/style>/g, '').replace(/<!--[\s\S]*?-->/g, '');
    assert.doesNotMatch(markup, /\p{Extended_Pictographic}/u, `${file} uses an emoji`);
    assert.doesNotMatch(markup, /[←↑↓✓✔✕✖×☰⋯⋮▾▸▴◂★☆✎✏⌫⚙]/u, `${file} draws an icon as a glyph`);
    // A button or link holding only an icon names itself for a screen reader.
    for (const m of markup.matchAll(/<(button|a)\b([^>]*)>\s*<([A-Z]\w*)\b[^>]*\/>\s*<\/\1>/g)) {
      assert.match(m[2], /aria-label=/, `${file}: <${m[1]}> with only <${m[3]}> has no aria-label`);
    }
  }
  // Lucide's icons are outline: no fill, stroke in currentColor.
  const defaults = readFileSync(new URL('../node_modules/@lucide/svelte/dist/utils/defaultAttributes.js', import.meta.url), 'utf8');
  assert.match(defaults, /fill: 'none'/);
  assert.match(defaults, /stroke: 'currentColor'/);
});

test('the bar links home to the portal and shows who is signed in, from the frame', () => {
  const app = read('App.svelte');
  assert.match(app, /loadFrame\(\)/);
  assert.match(app, /\{#if frame\}\s*<a class="home" href=\{frame\.portal\.url\}>/);
  // Sign-out is a form that posts, never a link.
  assert.match(app, /<form method="POST" action=\{frame\.signOut\}>/);
  assert.doesNotMatch(app, /<a [^>]*href=\{frame\.signOut\}/);
  // The way home comes ahead of shelf's own name.
  assert.ok(app.indexOf('class="home"') < app.indexOf('class="mark"'));
});
