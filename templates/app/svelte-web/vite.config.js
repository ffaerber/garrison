import { defineConfig } from 'vite';
import { svelte } from '@sveltejs/vite-plugin-svelte';

// `npm run dev` serves the front end with its API below /api, as Traefik
// does in Garrison: the API runs from its own repo (its compose.yaml) at
// API_URL, http://localhost:8080 unless set. It sends the sign-in's header
// as a person (DEV_USER), which the API believes without an ingress key.
const api = process.env.API_URL || 'http://localhost:8080';
const user = process.env.DEV_USER || 'dev';

export default defineConfig({
  plugins: [svelte()],
  server: {
    proxy: {
      '/api': { target: api, changeOrigin: true, headers: { 'X-Auth-Request-Preferred-Username': user } },
    },
  },
  build: { outDir: 'dist', target: 'es2022' },
});
