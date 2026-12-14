<script>
  // One small pill. state: have (present now) | add (to be added) | wait (queued) | run (in progress: fills like a glass
  // of water, the text turns dark once the fill passes the middle) | ok (done) | bad (refused or failed)
  let { label, state = 'have', progress = 0 } = $props();
  let pct = $derived(Math.max(0, Math.min(100, Math.round((progress ?? 0) * 100))));
</script>

<span class="chip {state}" class:dark={state === 'run' && pct > 45} style="--p:{pct}%">{label}</span>

<style>
  .chip { display: inline-block; font-size: .78em; padding: .1em .6em; border-radius: 99px; border: 1px solid var(--line);
    color: #6b6656; background: #13110c; white-space: nowrap; }
  .have { color: var(--text); border-color: #4a4533; background: #1e1b13; }
  .add { color: var(--gold2); border: 1px dashed var(--gold); }
  .wait { color: #a89a6a; border: 1px dashed #6b5a2a; }
  .run { color: var(--text); border: 1px solid var(--gold); background: linear-gradient(to right, var(--gold) var(--p), #1e1b13 var(--p));
    animation: pulse 1.4s ease-in-out infinite; }
  .run.dark { color: #1a1608; }
  .ok { color: #9be0a0; border-color: #2e5a31; background: #12200f; }
  .bad { color: var(--bad); border-color: #7a2f28; background: #2a1411; text-decoration: line-through; }
  @keyframes pulse { 0%, 100% { box-shadow: 0 0 0 0 rgba(217, 180, 91, 0); } 50% { box-shadow: 0 0 0 3px rgba(217, 180, 91, .35); } }
  @media (prefers-reduced-motion: reduce) { .run { animation: none; } }
</style>
