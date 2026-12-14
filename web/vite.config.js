import { defineConfig } from 'vite';
import { svelte } from '@sveltejs/vite-plugin-svelte';

// `npm run dev` serves the page on :5173 and forwards /api to a running Audiograft (Go or Python) on :8201.
export default defineConfig({
  plugins: [svelte()],
  server: { proxy: { '/api': 'http://localhost:8201' } },
  build: { outDir: 'dist', emptyOutDir: true, sourcemap: false, minify: false },
});
