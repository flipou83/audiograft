import './mock.js';
import '../src/main.js';

// the choice of the arrangement, at the bottom left of the demo only (?shot hides it for the pictures)
const q = new URLSearchParams(location.search);
if (!q.has('shot')) {
  const box = document.createElement('div');
  box.style.cssText = 'position:fixed;left:10px;bottom:10px;z-index:99;display:flex;gap:4px;background:#000;border:1px solid #555;border-radius:99px;padding:4px;font:13px system-ui';
  if (innerWidth < 900) box.style.display = 'none';
  for (const [k, name] of [['', 'Page actuelle, retouchée'], ['a', 'A · Poste de pilotage'], ['b', 'B · Mur de tuiles'], ['c', 'C · Volets debout']]) {
    const a = document.createElement('a');
    a.href = k ? '?wide=' + k : location.pathname;
    a.textContent = name;
    a.style.cssText = 'padding:6px 12px;border-radius:99px;text-decoration:none;' + ((q.get('wide') ?? '') === k ? 'background:#2dd4bf;color:#000' : 'color:#cfd6d4');
    box.append(a);
  }
  document.body.append(box);
}
