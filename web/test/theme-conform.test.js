// Two parts of the Outpost theme contract (outpost-service-spec.md §18) that
// shelf once missed: motion never loops, so the loading dot comes in once and
// holds still; and a toast floats, so under a theme it is a floating layer
// (the raised surface, the layer edge and the theme's shadow) rather than a
// fill of --op-text, which is the primary button's.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';

const read = (rel) => readFileSync(new URL(`../src/${rel}`, import.meta.url), 'utf8');
const style = (text) => text.match(/<style>([\s\S]*?)<\/style>/)[1];
const rule = (css, selector) => {
  const esc = selector.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
  const m = css.match(new RegExp(`\\n\\s*${esc} \\{([^}]*)\\}`));
  assert.ok(m, `a rule for ${selector}`);
  return m[1];
};

const tokensCSS = read('styles/tokens.css');
function token(name) {
  const m = tokensCSS.match(new RegExp(`\\n\\s*${name}:\\s*([^;]+);`));
  assert.ok(m, `${name} is defined in tokens.css`);
  return m[1].replace(/\s+/g, ' ').trim();
}

test('the loading dot comes in once on the theme’s timing and never loops', () => {
  const css = style(read('components/Loading.svelte'));
  const dot = rule(css, '.dot');
  const anim = dot.match(/animation:\s*([^;]+);/)?.[1].trim();
  assert.equal(anim, 'arrive var(--dur-enter) var(--ease-out)');
  assert.doesNotMatch(css, /infinite|alternate|animation-iteration-count/);
  // Only a from state, so where the animation is stopped (reduced motion,
  // a 0ms theme) the dot rests visible, as the rule leaves it.
  const frames = css.match(/@keyframes arrive \{([\s\S]*?)\n {2}\}/)?.[1];
  assert.ok(frames, 'the arrive keyframes');
  assert.match(frames, /\bfrom \{/);
  assert.doesNotMatch(frames, /\bto \{|100%/);
  assert.doesNotMatch(dot, /opacity:\s*0/);
});

test('a toast is a floating layer under a theme and the ink toast standalone', () => {
  assert.equal(token('--toast'), 'var(--op-surface-raised, light-dark(#1d1d1f, #f5f5f7))');
  assert.equal(token('--toast-ink'), 'var(--op-text, light-dark(#ffffff, #000000))');

  const css = style(read('App.svelte'));
  const toast = rule(css, '.toast');
  assert.match(toast, /background: var\(--toast\);/);
  assert.match(toast, /color: var\(--toast-ink\);/);
  assert.match(toast, /border: var\(--layer-edge-w\) solid var\(--layer-edge\);/);
  assert.match(toast, /box-shadow: var\(--float\);/);
  assert.doesNotMatch(toast, /var\(--ink\)|var\(--ground\)/);
  // Its focus ring shows on it in either look.
  assert.match(toast, /--focus: var\(--op-focus, var\(--toast-ink\)\);/);
  // The Undo and Dismiss buttons take the toast's text, and hover in it.
  assert.match(rule(css, '.toast .btn'), /color: inherit;/);
  assert.match(rule(css, '.toast .btn:hover'), /color-mix\(in srgb, currentColor \d+%, transparent\)/);

  // An error is an alarm: the danger plate, edged in its own fill.
  const error = rule(css, '.toast.error');
  assert.match(error, /background: var\(--danger-plate\);/);
  assert.match(error, /border-color: var\(--danger-plate\);/);
  assert.match(error, /color: var\(--on-danger\);/);
});

// WCAG 2.x relative luminance and contrast ratio.
const lum = (hex) => {
  const [r, g, b] = [1, 3, 5].map((i) => parseInt(hex.slice(i, i + 2), 16) / 255).map((c) => (c <= 0.03928 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4));
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
};
const contrast = (a, b) => {
  const [hi, lo] = [lum(a), lum(b)].sort((x, y) => y - x);
  return (hi + 0.05) / (lo + 0.05);
};
const pair = (value) => value.match(/light-dark\((#[0-9a-f]{6}), (#[0-9a-f]{6})\)/).slice(1);

test('standalone, the toast’s text reads at AA in both modes', () => {
  const [bgLight, bgDark] = pair(token('--toast'));
  const [inkLight, inkDark] = pair(token('--toast-ink'));
  assert.ok(contrast(bgLight, inkLight) >= 4.5, `light: ${contrast(bgLight, inkLight).toFixed(2)}:1`);
  assert.ok(contrast(bgDark, inkDark) >= 4.5, `dark: ${contrast(bgDark, inkDark).toFixed(2)}:1`);
});
