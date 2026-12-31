<script>
  // The morning brief: one book a day from the mail shelf imported, queued for
  // a reader account. Its settings live in config.toml; this edits them there.
  import { onMount } from 'svelte';
  import { Newspaper } from '@lucide/svelte';
  import { api } from '../lib/api.js';
  import { feature, toast } from '../lib/session.svelte.js';
  import { briefPatch, briefOutcome, lookbackChoices } from '../lib/brief.js';

  let brief = $state(null);
  let accounts = $state([]);
  let error = $state('');
  let formError = $state('');
  let saving = $state(false);
  let building = $state(false);
  /** What the form holds; `on` stands for a time being set at all. */
  let form = $state({ on: false, time: '05:30', timezone: '', account: '', title: '', lookback: '24h' });
  let timer;

  const zones = typeof Intl.supportedValuesOf === 'function' ? Intl.supportedValuesOf('timeZone') : [];
  const patch = $derived(brief ? briefPatch(brief, form) : {});
  const dirty = $derived(Object.keys(patch).length > 0);
  const when = new Intl.DateTimeFormat(undefined, { weekday: 'short', day: 'numeric', month: 'short', hour: 'numeric', minute: '2-digit' });
  const at = (unix) => when.format(new Date(unix * 1000));

  function show(b) {
    brief = b;
    form = { on: b.enabled, time: b.time || form.time, timezone: b.timezone, account: b.account, title: b.title, lookback: b.lookback };
  }

  async function load() {
    try {
      const [b, accts] = await Promise.all([api.brief(), feature('accounts') ? api.accounts() : []]);
      accounts = accts;
      show(b);
      error = '';
      if (b.building) watch();
    } catch (err) {
      error = err.message;
    }
  }

  onMount(() => {
    load();
    return () => clearTimeout(timer);
  });

  async function save(e) {
    e.preventDefault();
    formError = '';
    saving = true;
    try {
      show(await api.updateBrief(patch));
      toast(brief.enabled ? `Morning brief on, at ${brief.time}.` : 'Morning brief settings saved.');
    } catch (err) {
      formError = err.message;
    } finally {
      saving = false;
    }
  }

  async function build() {
    building = true;
    try {
      const res = await api.buildBrief();
      if (res.building) {
        watch();
        return;
      }
      done(res);
    } catch (err) {
      toast(err.message, 'error');
      building = false;
    }
  }

  function done(res) {
    building = false;
    toast(briefOutcome(res), res.error ? 'error' : undefined);
    refresh();
  }

  /** Reads the status again without touching what is typed in the form. */
  async function refresh() {
    try {
      brief = await api.brief();
    } catch {
      // The outcome was already shown; the status line can wait for a reload.
    }
  }

  // A build an LLM is writing outlasts the request that started it.
  function watch() {
    building = true;
    clearTimeout(timer);
    timer = setTimeout(async () => {
      try {
        const b = await api.brief();
        if (b.building) return watch();
        brief = b;
        building = false;
        if (b.last) toast(briefOutcome(b.last), b.last.error ? 'error' : undefined);
      } catch (err) {
        building = false;
        toast(err.message, 'error');
      }
    }, 3000);
  }
</script>

<section class="brief" aria-labelledby="brief-title">
  <div>
    <h2 id="brief-title">Morning brief</h2>
    <p class="muted small">One book each day from the mail shelf imported, waiting when the reader checks in. A day with no mail builds nothing.</p>
  </div>

  {#if error}<p class="notice error">{error}</p>{/if}

  {#if brief}
    {#if !feature('mail')}
      <p class="notice warn">shelf isn’t importing mail, so there is nothing to brief. Mail comes through Outpost.</p>
    {/if}
    {#if brief.problem}<p class="notice warn">Briefs can’t be built yet: {brief.problem}.</p>{/if}

    <form onsubmit={save} novalidate>
      <label class="check">
        <input type="checkbox" bind:checked={form.on} />
        <span>Build a brief every day</span>
      </label>
      <div class="fields">
        <label class="field">
          <span>Time</span>
          <input type="time" bind:value={form.time} disabled={!form.on} />
        </label>
        <label class="field">
          <span>Time zone</span>
          <input type="text" list="brief-zones" bind:value={form.timezone} placeholder="The server’s own" autocomplete="off" spellcheck="false" />
          <datalist id="brief-zones">{#each zones as z (z)}<option value={z}></option>{/each}</datalist>
        </label>
        <label class="field">
          <span>Deliver to</span>
          <select bind:value={form.account}>
            <option value="">{!brief.account && brief.delivers_to ? `Default (${brief.delivers_to})` : 'Default account'}</option>
            {#each accounts as a (a.name)}<option value={a.name}>{a.name}</option>{/each}
            {#if brief.account && !accounts.some((a) => a.name === brief.account)}<option value={brief.account}>{brief.account}</option>{/if}
          </select>
        </label>
        <label class="field">
          <span>Mail from the last</span>
          <select bind:value={form.lookback}>
            {#each lookbackChoices(brief.lookback) as c (c.value)}<option value={c.value}>{c.label}</option>{/each}
          </select>
        </label>
        <label class="field wide">
          <span>Title</span>
          <input type="text" bind:value={form.title} maxlength="100" placeholder="Morning Brief" />
          <small>The date is added after it.</small>
        </label>
      </div>
      {#if formError}<p class="field-error" role="alert">{formError}</p>{/if}
      <div class="row">
        <button class="btn primary" disabled={saving || !dirty}>{saving ? 'Saving…' : 'Save'}</button>
        <button type="button" class="btn" onclick={build} disabled={building || dirty}><Newspaper size={16} /> {building ? 'Building…' : 'Build today’s now'}</button>
      </div>
    </form>

    <p class="muted small" aria-live="polite">
      {#if brief.next_run_unix}Next brief: {at(brief.next_run_unix)}.{:else}The daily brief is off.{/if}
      {#if brief.last}Last build, {at(brief.last.finished_unix)}: {briefOutcome(brief.last)}{/if}
    </p>
  {/if}
</section>

<style>
  .brief {
    margin-top: 3rem;
    display: grid;
    gap: 1.25rem;
  }

  .brief > div p {
    margin-top: 0.35rem;
    max-width: 40rem;
  }

  form {
    display: grid;
    gap: 1rem;
    max-width: 40rem;
  }

  .fields {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(min(100%, 14rem), 1fr));
    gap: 1rem;
  }

  .wide {
    grid-column: 1 / -1;
  }

  .field-error {
    margin: 0;
    font-size: var(--text-meta);
    font-weight: 550;
    color: var(--danger);
  }
</style>
