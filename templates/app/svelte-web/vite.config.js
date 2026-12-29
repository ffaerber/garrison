import { defineConfig } from 'vite';
import { svelte } from '@sveltejs/vite-plugin-svelte';

// `npm run dev` serves the front end with its API below /api, where
// Garrison has an address for each: the API runs from its own repo (its compose.yaml) at
// API_URL, http://localhost:8080 unless set. It sends the sign-in's header
// as a person (DEV_USER), which the API believes without an ingress key.
const api = process.env.API_URL || 'http://localhost:8080';
const user = process.env.DEV_USER || 'dev';

// What nginx answers in Garrison: where the API is.
const config = {
  name: 'config',
  configureServer(server) {
    server.middlewares.use('/config.js', (req, res) => {
      res.setHeader('Content-Type', 'application/javascript');
      res.end('window.API_URL = "/api/";');
    });
  },
};

export default defineConfig({
  plugins: [svelte(), config],
  server: {
    proxy: {
      '/api': { target: api, rewrite: (path) => path.slice('/api'.length), headers: { 'X-Auth-Request-Preferred-Username': user } },
    },
  },
  build: { outDir: 'dist', target: 'es2022' },
});
