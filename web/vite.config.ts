import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';

// The dashboard build ships with the gateway; in dev the API
// proxy points at the local Go server on :8080.
export default defineConfig({
  plugins: [react()],
  // Code-splitting comes from the lazy page imports in App.tsx.
  // Do not add a manualChunks vendor chunk here: it was tried and
  // it pulls admin-only and page-specific Ant Design parts into
  // the first load, which defeats the lazy split.
  server: {
    port: 5173,
    proxy: {
      '/api': 'http://localhost:8080',
      '/health': 'http://localhost:8080',
    },
  },
});
