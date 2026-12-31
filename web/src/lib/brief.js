// The morning brief's settings form, apart from the page so it can be tested.

/**
 * The settings the form changes: only those that differ, so a save doesn't
 * undo a change made elsewhere while the page was open.
 * @param {{time: string, timezone: string, account: string, title: string, lookback: string}} brief
 * @param {{on: boolean, time: string, timezone: string, account: string, title: string, lookback: string}} form
 */
export function briefPatch(brief, form) {
  const want = {
    time: form.on ? form.time : '',
    timezone: form.timezone.trim(),
    account: form.account,
    title: form.title.trim(),
    lookback: form.lookback,
  };
  return Object.fromEntries(Object.entries(want).filter(([k, v]) => v !== brief[k]));
}

/** What a build did, in a sentence. */
export function briefOutcome(b) {
  if (b.error) return `${b.error.charAt(0).toUpperCase()}${b.error.slice(1)}.`;
  if (!b.path) return 'No new mail, so no brief.';
  const built = b.existed ? 'Today’s brief was already built' : `Built from ${b.items} ${b.items === 1 ? 'issue' : 'issues'}`;
  return `${built}${b.queued ? `, queued for ${b.account}` : ''}.`;
}

const choices = [
  { value: '12h', label: '12 hours' },
  { value: '24h', label: '24 hours' },
  { value: '48h', label: '2 days' },
  { value: '72h', label: '3 days' },
  { value: '168h', label: 'week' },
];

/** The lookback menu, with the current value in it even when set by hand. */
export function lookbackChoices(current) {
  return choices.some((c) => c.value === current) ? choices : [{ value: current, label: current }, ...choices];
}
