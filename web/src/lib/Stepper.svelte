<script>
  // A number you can type, erase, or change with − and +. It only sends the new value when you stop typing (Enter, leave
  // the box, or press a button), and the page's refresh never overwrites what you are typing.
  let { value, min = 1, max = 8, onchange } = $props();
  let text = $state('');
  let editing = $state(false);
  let shown = $derived(editing ? text : String(value));
  const clamp = (n) => Math.max(min, Math.min(max, n));
  function commit() {
    editing = false;
    const n = parseInt(text, 10);
    if (Number.isFinite(n) && clamp(n) !== value) onchange?.(clamp(n));
  }
  function step(d) {
    const typed = parseInt(text, 10);
    const n = clamp((editing && Number.isFinite(typed) ? typed : value) + d); // count from what is typed, if anything
    editing = false;
    if (n !== value) onchange?.(n);
  }
  // pressing a button must not first take the cursor out of the box: that alone would send what is typed
  const hold = (e) => e.preventDefault();
</script>

<span class="st">
  <button type="button" class="b" onpointerdown={hold} onmousedown={hold} onclick={() => step(-1)} disabled={value <= min} aria-label="−">−</button>
  <input
    inputmode="numeric"
    value={shown}
    onfocus={(e) => { editing = true; text = String(value); e.currentTarget.select(); }}
    oninput={(e) => (text = e.currentTarget.value.replace(/[^0-9]/g, ''))}
    onblur={commit}
    onkeydown={(e) => { if (e.key === 'Enter') e.currentTarget.blur(); if (e.key === 'Escape') { editing = false; e.currentTarget.blur(); } }}
  />
  <button type="button" class="b" onpointerdown={hold} onmousedown={hold} onclick={() => step(1)} disabled={value >= max} aria-label="+">+</button>
</span>

<style>
  .st { display: inline-flex; align-items: center; gap: 3px; }
  input { width: 3.2em; text-align: center; padding: .3em .2em; }
  .b { width: 1.9em; padding: .3em 0; line-height: 1; border-radius: 99px; }
</style>
