// A part that plays its arrival: .go() lets what it holds come in again, then it is still. What the page brings by itself
// afterwards is simply there.
export function player(long = 2400) {
  let on = $state(false);
  let id = 0;
  return {
    get on() { return on; },
    go() {
      clearTimeout(id);
      on = false;
      requestAnimationFrame(() => { on = true; id = setTimeout(() => (on = false), long); });
    },
  };
}
