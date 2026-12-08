// Outpost's frame (outpost-service-spec.md §18, "Linking back to the
// portal"): the portal to link home to from the top bar, who is signed in,
// and where a sign-out is posted. Behind the gateway it is
// /.outpost/frame.json on shelf's own host. Without Outpost nothing serves
// that path, and the frame stays empty: shelf shows no way home rather than
// guessing at one.

import { themed } from './theme.js';

export const FRAME = '/.outpost/frame.json';

/** @typedef {{portal: {name: string, url: string}, app: {name: string, title: string} | null, user: {username: string, name: string} | null, signOut: string | null}} Frame */

const str = (v) => (typeof v === 'string' ? v.trim() : '');
const obj = (v) => (v && typeof v === 'object' && !Array.isArray(v) ? v : null);

/** The parts of frame.json shelf uses, checked, or null when there is no
 *  usable link home. The portal must be an absolute http(s) URL; the
 *  sign-out a same-origin path, posted, and only while someone is signed
 *  in. Fields shelf doesn't know are ignored.
 *  @param {unknown} body
 *  @param {string} origin
 *  @returns {Frame | null} */
export function readFrame(body, origin) {
  const b = obj(body);
  const portal = obj(b?.portal);
  if (!portal) return null;
  let home;
  try {
    home = new URL(str(portal.url));
  } catch {
    return null;
  }
  if (home.protocol !== 'https:' && home.protocol !== 'http:') return null;

  const app = obj(b.app);
  const u = obj(b.user);
  const user = u && str(u.username) ? { username: str(u.username), name: str(u.name) } : null;

  let signOut = null;
  const so = obj(b.sign_out);
  if (user && so && str(so.url) && str(so.method || 'POST').toUpperCase() === 'POST') {
    try {
      const to = new URL(str(so.url), origin);
      if (to.origin === origin) signOut = to.pathname + to.search;
    } catch {
      // Not a URL: no sign-out from the frame.
    }
  }

  return {
    portal: { name: str(portal.name) || 'Outpost', url: home.href },
    app: app ? { name: str(app.name), title: str(app.title) || str(app.name) } : null,
    user,
    signOut,
  };
}

/** Who to show as signed in: the display name, or the username without one. */
export function displayName(frame) {
  return frame?.user ? frame.user.name || frame.user.username : '';
}

/** Fetches and reads the frame. Only asked for where the gateway linked the
 *  theme, so a standalone shelf makes no request that is bound to 404.
 *  Anything but JSON (an error, a sign-in page, no connection) is no frame,
 *  and never an error.
 *  @returns {Promise<Frame | null>} */
export async function loadFrame(fetchFn = fetch, doc = document, origin = location.origin) {
  if (!themed(doc)) return null;
  try {
    const res = await fetchFn(FRAME, {
      credentials: 'same-origin',
      cache: 'no-store',
      redirect: 'error',
      headers: { Accept: 'application/json' },
    });
    if (!res.ok || !(res.headers.get('content-type') ?? '').includes('json')) return null;
    return readFrame(await res.json(), origin);
  } catch {
    return null;
  }
}
