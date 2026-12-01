import { test } from 'node:test';
import assert from 'node:assert/strict';
import { followOutpostTheme } from '../src/lib/theme.js';

function page({ themed }) {
  const metas = [{ content: '#ffffff', setAttribute(k, v) { this[k] = v; } }, { content: '#000000', setAttribute(k, v) { this[k] = v; } }];
  const listeners = [];
  const doc = {
    body: {},
    querySelector: (sel) => (themed && sel.includes('/.outpost/theme.css') ? {} : null),
    querySelectorAll: () => metas,
  };
  let ground = 'rgb(246, 241, 231)';
  const win = {
    getComputedStyle: () => ({ backgroundColor: ground }),
    matchMedia: () => ({ addEventListener: (_, fn) => listeners.push(fn) }),
  };
  return { doc, win, metas, listeners, setGround: (g) => (ground = g) };
}

test('under an Outpost theme the title bar takes the page ground', () => {
  const p = page({ themed: true });
  followOutpostTheme(p.doc, p.win);
  assert.deepEqual(p.metas.map((m) => m.content), ['rgb(246, 241, 231)', 'rgb(246, 241, 231)']);
  // A theme in auto mode flips with the device.
  p.setGround('rgb(28, 30, 34)');
  p.listeners.forEach((fn) => fn());
  assert.equal(p.metas[0].content, 'rgb(28, 30, 34)');
});

test('standalone, the Showroom theme colours are left alone', () => {
  const p = page({ themed: false });
  followOutpostTheme(p.doc, p.win);
  assert.deepEqual(p.metas.map((m) => m.content), ['#ffffff', '#000000']);
  assert.equal(p.listeners.length, 0);
});
