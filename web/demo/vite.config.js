// DEMO ONLY: npx vite build -c demo/vite.config.js -> one single page (demo/dist/index.html) that opens from a file, without a server.
import { defineConfig } from 'vite';
import { readFileSync } from 'node:fs';
import { svelte } from '@sveltejs/vite-plugin-svelte';

const logo = 'data:image/svg+xml;base64,' + readFileSync(import.meta.dirname + '/../public/logo.svg').toString('base64');
const one = {
  name: 'one-file', enforce: 'post',
  generateBundle(_, b) {
    const html = b['index.html'];
    const js = Object.values(b).find((f) => f.type === 'chunk');
    const css = Object.values(b).find((f) => f.fileName.endsWith('.css'));
    html.source = html.source.replace(/<script type="module"[\s\S]*?<\/script>|<link rel="stylesheet"[^>]*>/g, '')
      .replace('</head>', () => `<style>${css.source}</style></head>`).replace('</body>', () => `<script type="module">${js.code.replaceAll('__VITE_PRELOAD__', 'void 0').replaceAll('/logo.svg', logo).replaceAll('</script', '<\\/script')}</script></body>`);
    for (const k of Object.keys(b)) if (k !== 'index.html') delete b[k];
  },
};
// in one file every module runs at once: the language must already be there when the sentences of the server are prepared
const words = {
  name: 'words-first', enforce: 'pre',
  transform: (code, id) => (id.endsWith('i18n.svelte.js') ? code.replace("const files = import.meta.glob('../lang/*.json');", `const all = import.meta.glob('../lang/*.json', { eager: true });
const files = Object.fromEntries(Object.entries(all).map(([k, v]) => [k, async () => v]));`).replace('let words = { ui: {}, server: {} };', 'let words = all[`../lang/${lang}.json`]?.default ?? { ui: {}, server: {} };') : undefined),
};
export default defineConfig({
  root: import.meta.dirname, publicDir: '../public', plugins: [words, svelte({ configFile: false }), one],
  build: { outDir: process.env.OUT ?? 'dist', emptyOutDir: true, cssCodeSplit: false, assetsInlineLimit: 1e8, rollupOptions: { output: { inlineDynamicImports: true } } },
});
