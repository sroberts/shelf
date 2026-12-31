import { test } from 'node:test';
import assert from 'node:assert/strict';
import { briefPatch, briefOutcome, lookbackChoices } from '../src/lib/brief.js';

const brief = { time: '05:30', timezone: '', account: '', title: 'Morning Brief', lookback: '24h' };
const form = { on: true, ...brief };

test('briefPatch sends only what changed', () => {
  assert.deepEqual(briefPatch(brief, form), {});
  assert.deepEqual(briefPatch(brief, { ...form, time: '06:00', title: ' Daily ' }), { time: '06:00', title: 'Daily' });
});

test('briefPatch turns the brief off by clearing its time', () => {
  assert.deepEqual(briefPatch(brief, { ...form, on: false }), { time: '' });
  // Already off: the time still in the disabled field is not a change.
  assert.deepEqual(briefPatch({ ...brief, time: '' }, { ...form, on: false }), {});
});

test('briefOutcome says what happened', () => {
  assert.equal(briefOutcome({ items: 0 }), 'No new mail, so no brief.');
  assert.equal(briefOutcome({ items: 1, path: 'x', queued: true, account: 'x4' }), 'Built from 1 issue, queued for x4.');
  assert.equal(briefOutcome({ items: 0, path: 'x', existed: true }), 'Today’s brief was already built.');
  assert.equal(briefOutcome({ error: 'there are no reader accounts' }), 'There are no reader accounts.');
});

test('lookbackChoices keeps a value set by hand', () => {
  assert.equal(lookbackChoices('24h').length, 5);
  assert.deepEqual(lookbackChoices('90m')[0], { value: '90m', label: '90m' });
});
