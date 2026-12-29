<script>
  // The arrow of what unfolds: pointing down on black when closed, pointing up on the full colour when open.
  let { open = false } = $props();
</script>

<span class="cv" class:open aria-hidden="true"><svg viewBox="0 0 24 24" width="22" height="22" fill="none" stroke="currentColor" stroke-width="3" stroke-linecap="round" stroke-linejoin="round"><path d="M6 9l6 6 6-6" /></svg></span>

<style>
  .cv { flex: none; box-sizing: border-box; display: grid; place-items: center; width: 36px; height: 36px; border: 1px solid var(--c); border-radius: 50%; color: var(--c); transition: background .18s, color .18s; }
  .cv svg { transition: transform .18s; }
  .open { background: var(--c); color: #000; }
  .open svg { transform: rotate(180deg); }
</style>
