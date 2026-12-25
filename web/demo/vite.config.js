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
export default defineConfig({
  root: import.meta.dirname, publicDir: '../public', plugins: [svelte({ configFile: false }), one],
  build: { outDir: process.env.OUT ?? 'dist', emptyOutDir: true, cssCodeSplit: false, assetsInlineLimit: 1e8, rollupOptions: { output: { inlineDynamicImports: true } } },
});
