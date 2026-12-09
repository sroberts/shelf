// Whole-book percentages. The reader lays out one spine document at a time,
// so it cannot count the book's pages; each document is weighted by its size
// instead, as the server does for search hits. KOReader and the e-reader
// compute their own percentages their own way, so these agree closely, not
// exactly, which is all a percentage is used for when the pointer does not
// resolve.

/** Fraction of the book read at a fraction `within` of spine item `index`. */
export function bookFraction(sizes, index, within) {
  const total = sizes.reduce((a, b) => a + b, 0);
  if (!total || index < 0 || index >= sizes.length) return 0;
  let before = 0;
  for (let i = 0; i < index; i++) before += sizes[i];
  const f = (before + sizes[index] * clamp(within)) / total;
  return clamp(f);
}

/** The spine item and the fraction within it at a fraction of the book. */
export function locate(sizes, fraction) {
  const total = sizes.reduce((a, b) => a + b, 0);
  if (!total || !sizes.length) return { index: 0, within: 0 };
  let at = clamp(fraction) * total;
  for (let i = 0; i < sizes.length; i++) {
    if (at < sizes[i] || i === sizes.length - 1) {
      return { index: i, within: sizes[i] ? clamp(at / sizes[i]) : 0 };
    }
    at -= sizes[i];
  }
  return { index: sizes.length - 1, within: 1 };
}

/** The fraction through a laid-out document that page `page` of `pages` is. */
export function pageFraction(page, pages) {
  return pages > 1 ? clamp(page / (pages - 1)) : 0;
}

function clamp(n) {
  return Number.isFinite(n) ? Math.min(1, Math.max(0, n)) : 0;
}

/**
 * Which of two positions to open at. The web's own last place is kept in
 * the browser; the server's is the newest any device pushed. The newer wins,
 * and when that is another device's the reader says so and offers the way
 * back. Positions within half a percent of each other are the same place.
 * @param {{percentage: number, timestamp: number} | null} local
 * @param {{percentage: number, timestamp: number, device?: string, web?: boolean} | null} remote
 * @returns {'local' | 'remote' | null}
 */
export function choose(local, remote) {
  if (!remote) return local ? 'local' : null;
  if (!local) return 'remote';
  if (remote.web) return remote.timestamp > local.timestamp ? 'remote' : 'local';
  if (Math.abs(remote.percentage - local.percentage) < 0.005) return 'local';
  return remote.timestamp > local.timestamp ? 'remote' : 'local';
}
