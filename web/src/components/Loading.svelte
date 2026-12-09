<script>
  /** @type {{label?: string}} */
  let { label = 'Loading' } = $props();
</script>

<div class="loading" role="status"><span class="dot"></span><span class="muted small">{label}…</span></div>

<style>
  .loading {
    display: flex;
    gap: 0.6rem;
    align-items: center;
    justify-content: center;
    padding: 3rem 1rem;
  }

  .dot {
    width: 0.6rem;
    height: 0.6rem;
    border-radius: 50%;
    background: var(--accent);
    /* The dot comes in once, on the theme's timing, and then holds still:
       motion is for a change of state and never loops (spec §18). Its
       resting state is the visible one, so with the theme's 0ms durations
       or base.css's reduced-motion stop it is simply there. */
    animation: arrive var(--dur-enter) var(--ease-out);
  }

  @keyframes arrive {
    from {
      opacity: 0;
      transform: scale(0.4);
    }
  }
</style>
