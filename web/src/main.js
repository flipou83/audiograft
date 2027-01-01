import { mount } from 'svelte';
import './app.css';
import './screens.css';
import './enter.css';
import { loadLang } from './lib/i18n.svelte.js';
import { applyMotion } from './lib/motion.js';
import { watchScreen } from './lib/screen.svelte.js';
import { watchEdges } from './lib/edge.js';

applyMotion();
watchScreen();
watchEdges();

// If the page cannot be drawn, say why on the page itself (instead of a blank screen).
function show(err) {
  const box = document.getElementById('app');
  if (!box || box.childElementCount) return;
  const pre = document.createElement('pre');
  pre.style.cssText = 'color:#e0675a;white-space:pre-wrap;padding:1em;font:13px monospace';
  pre.textContent = 'Audiograft could not draw the page:\n' + (err?.stack || err?.message || err);
  box.appendChild(pre);
}
window.addEventListener('error', (e) => show(e.error || e.message));
window.addEventListener('unhandledrejection', (e) => show(e.reason));

// the language first: the page is written with it from its first line
loadLang()
  .then(() => import('./App.svelte'))
  .then((m) => mount(m.default, { target: document.getElementById('app') }))
  .catch(show);
