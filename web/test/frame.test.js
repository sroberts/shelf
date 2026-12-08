import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFrame, loadFrame, displayName, FRAME } from '../src/lib/frame.js';

const origin = 'https://shelf.example.ts.net';

const signedIn = {
  portal: { name: 'Outpost', url: 'https://outpost.example.ts.net/' },
  app: { name: 'shelf', title: 'Shelf' },
  user: { username: 'alice', name: 'Alice Liddell' },
  sign_out: { url: '/.outpost/logout', method: 'POST' },
};

test('a signed-in frame gives the way home, the user and a same-origin sign-out', () => {
  assert.deepEqual(readFrame(signedIn, origin), {
    portal: { name: 'Outpost', url: 'https://outpost.example.ts.net/' },
    app: { name: 'shelf', title: 'Shelf' },
    user: { username: 'alice', name: 'Alice Liddell' },
    signOut: '/.outpost/logout',
  });
});

test('an anonymous frame still links home, and shows no user or sign-out', () => {
  const f = readFrame({ ...signedIn, user: null, sign_out: null }, origin);
  assert.equal(f?.portal.url, 'https://outpost.example.ts.net/');
  assert.equal(f?.user, null);
  assert.equal(f?.signOut, null);
});

test('only an http(s) portal URL is a way home: never a guessed or scripted link', () => {
  for (const url of [undefined, '', '/', 'outpost', 'javascript:alert(1)', 'data:text/html,hi', 'file:///etc/passwd', 'ftp://outpost.example/']) {
    assert.equal(readFrame({ ...signedIn, portal: { name: 'Outpost', url } }, origin), null, String(url));
  }
  for (const body of [null, undefined, 'x', 42, [], {}, { portal: null }, { portal: 'https://outpost.example/' }]) {
    assert.equal(readFrame(body, origin), null, JSON.stringify(body));
  }
  assert.equal(readFrame({ portal: { url: 'http://outpost.local/' } }, origin)?.portal.url, 'http://outpost.local/');
});

test('a sign-out on another origin, not posted, or with nobody signed in is dropped', () => {
  for (const sign_out of [
    { url: 'https://evil.example/logout', method: 'POST' },
    { url: '//evil.example/logout', method: 'POST' },
    { url: 'javascript:alert(1)', method: 'POST' },
    { url: '/.outpost/logout', method: 'GET' },
    { url: '', method: 'POST' },
    { method: 'POST' },
  ]) {
    assert.equal(readFrame({ ...signedIn, sign_out }, origin)?.signOut, null, JSON.stringify(sign_out));
  }
  assert.equal(readFrame({ ...signedIn, user: null }, origin)?.signOut, null);
  // An absolute URL on shelf's own origin is the same path.
  assert.equal(readFrame({ ...signedIn, sign_out: { url: `${origin}/.outpost/logout?x=1`, method: 'post' } }, origin)?.signOut, '/.outpost/logout?x=1');
});

test('names fall back sensibly, and fields shelf does not know are ignored', () => {
  const f = readFrame({ portal: { name: '  ', url: 'https://o.example/', extra: 1 }, app: { name: 'shelf', title: '' }, user: { username: 'bob', name: '' }, theme: 'x' }, origin);
  assert.equal(f?.portal.name, 'Outpost');
  assert.equal(f?.app?.title, 'shelf');
  assert.equal(displayName(f), 'bob');
  assert.equal(displayName(readFrame(signedIn, origin)), 'Alice Liddell');
  assert.equal(displayName(null), '');
  assert.equal(readFrame({ portal: { url: 'https://o.example/' }, user: { name: 'No username' } }, origin)?.user, null);
});

function page(themed) {
  return { querySelector: (sel) => (themed && sel.includes('/.outpost/theme.css') ? {} : null) };
}

function respond(status, type, body) {
  return async () => ({ ok: status >= 200 && status < 300, status, headers: { get: (k) => (k.toLowerCase() === 'content-type' ? type : null) }, json: async () => body });
}

test('standalone, with no theme linked, the frame is not even asked for', async () => {
  let asked = 0;
  const f = await loadFrame(async () => { asked++; throw new Error('should not fetch'); }, page(false), origin);
  assert.equal(f, null);
  assert.equal(asked, 0);
});

test('behind the gateway the frame is fetched with the session, uncached', async () => {
  let call;
  const f = await loadFrame(async (url, init) => { call = { url, init }; return respond(200, 'application/json; charset=utf-8', signedIn)(); }, page(true), origin);
  assert.equal(call.url, FRAME);
  assert.equal(call.init.credentials, 'same-origin');
  assert.equal(call.init.cache, 'no-store');
  assert.equal(f?.user?.username, 'alice');
});

test('a missing, failing or non-JSON frame is no frame, and never an error', async () => {
  for (const fetchFn of [
    respond(404, 'text/plain', null),
    respond(500, 'application/json', signedIn),
    respond(200, 'text/html; charset=utf-8', signedIn),
    async () => { throw new TypeError('offline'); },
    async () => ({ ok: true, headers: { get: () => 'application/json' }, json: async () => { throw new SyntaxError('bad'); } }),
  ]) {
    assert.equal(await loadFrame(fetchFn, page(true), origin), null);
  }
});
