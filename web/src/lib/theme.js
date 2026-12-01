// Under Outpost the operator's theme is linked ahead of shelf's stylesheet
// (internal/ui), and its ground replaces the Showroom's. The browser's and the
// installed app's title bar comes from <meta name="theme-color">, which
// index.html fixes to the Showroom's white and black; this keeps it on the
// ground the page actually has.

const THEME_CSS = '/.outpost/theme.css';

export function followOutpostTheme(doc = document, win = window) {
  if (!doc.querySelector(`link[rel="stylesheet"][href="${THEME_CSS}"]`)) return;
  const update = () => {
    const ground = win.getComputedStyle(doc.body).backgroundColor;
    if (!ground) return;
    for (const meta of doc.querySelectorAll('meta[name="theme-color"]')) meta.setAttribute('content', ground);
  };
  update();
  // A theme in auto mode flips with the device; one fixed to a mode does not,
  // and reading the ground again is right either way.
  win.matchMedia?.('(prefers-color-scheme: dark)').addEventListener?.('change', update);
}
