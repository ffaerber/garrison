import { defineConfig } from 'vite';
import { svelte } from '@sveltejs/vite-plugin-svelte';

export default defineConfig({
  plugins: [svelte()],
  // ES2022: noVNC (a VM's screen) awaits at its top level, which browsers
  // from 2021 on (Chrome 89, Firefox 89, Safari 15) run.
  build: { outDir: 'dist', assetsInlineLimit: 0, target: 'es2022' },
});
