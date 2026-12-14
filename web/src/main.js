import { mount } from 'svelte';
import './app.css';
import App from './App.svelte';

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

let app;
try {
  app = mount(App, { target: document.getElementById('app') });
} catch (e) {
  show(e);
}
export default app;
