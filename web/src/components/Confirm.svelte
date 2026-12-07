<script>
  import { tick } from 'svelte';
  // A confirmation dialog. Open it by setting `open`; it calls onconfirm and
  // closes itself.
  /** @type {{open: boolean, title: string, body?: string, confirmLabel?: string, busyLabel?: string, danger?: boolean, onconfirm: () => void | Promise<void>, children?: import('svelte').Snippet}} */
  let { open = $bindable(false), title, body = '', confirmLabel = 'Confirm', busyLabel = '', danger = false, onconfirm, children } = $props();

  // One id per instance: a page can hold several of these (the book page has
  // two), and a shared id names every dialog after the first one in the DOM.
  const uid = $props.id();

  let dialog = $state();
  let busy = $state(false);
  let error = $state('');
  // A final error is one a retry would only repeat (the handler sets
  // err.final): the confirm button goes, leaving Close.
  let final = $state(false);
  let confirmButton = $state();
  let cancelButton = $state();

  $effect(() => {
    if (!dialog) return;
    if (open && !dialog.open) {
      error = '';
      final = false;
      dialog.showModal();
    }
    if (!open && dialog.open) dialog.close();
  });

  // A failure is shown here, not as a toast: toasts are not in the top layer,
  // so under an open modal one would sit behind the scrim, unreadable and
  // impossible to dismiss. onconfirm throws to report one.
  async function confirm() {
    busy = true;
    error = '';
    try {
      await onconfirm();
      open = false;
    } catch (err) {
      error = err?.message || 'That didn’t work. Try again.';
      final = Boolean(err?.final);
    } finally {
      busy = false;
    }
    // Disabling the button while busy dropped focus to the body; put it back
    // on whichever button is the way on: retry, or Close after a final error.
    if (error) {
      await tick();
      (final ? cancelButton : confirmButton)?.focus();
    }
  }
</script>

<!-- Escape and Cancel are held while the action runs: closing then would hide
     the outcome of a request that is still going, and its error with it. -->
<dialog
  bind:this={dialog}
  onclose={() => (open = false)}
  oncancel={(e) => busy && e.preventDefault()}
  aria-labelledby="{uid}-title"
  aria-describedby={[body && `${uid}-body`, children && `${uid}-more`].filter(Boolean).join(' ') || undefined}
  aria-busy={busy}
>
  <div class="body">
    <h2 id="{uid}-title">{title}</h2>
    {#if body}<p id="{uid}-body" class="muted">{body}</p>{/if}
    {#if children}<div id="{uid}-more">{@render children()}</div>{/if}
    {#if error}<p class="error" role="alert">{error}</p>{/if}
  </div>
  <div class="actions">
    <button class="btn" bind:this={cancelButton} onclick={() => (open = false)} disabled={busy}>{final ? 'Close' : 'Cancel'}</button>
    {#if !final}
      <button class="btn {danger ? 'danger' : 'primary'}" bind:this={confirmButton} onclick={confirm} disabled={busy}>{busy && busyLabel ? busyLabel : confirmLabel}</button>
    {/if}
  </div>
</dialog>

<style>
  .body {
    padding: 1.3rem 1.4rem 0.6rem;
    display: grid;
    gap: 0.6rem;
  }

  .error {
    margin: 0.2rem 0 0;
    padding: 0.6rem 0.75rem;
    border-radius: var(--radius-sm);
    background: var(--danger-wash);
    color: var(--danger);
    font-size: var(--text-meta);
  }

  .actions {
    display: flex;
    justify-content: flex-end;
    gap: 0.6rem;
    padding: 1rem 1.4rem 1.3rem;
  }
</style>
