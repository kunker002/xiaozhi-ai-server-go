import {defineConfig} from 'vite';
import react from '@vitejs/plugin-react';

// During development the Go server runs on :8000; Vite proxies API and device routes to it.
const backend = process.env.XIAOZHI_BACKEND ?? 'http://localhost:8000';

export default defineConfig({
  plugins: [react()],
  server: {
    proxy: {
      '/api': backend,
      '/xiaozhi': {target: backend, ws: true},
    },
  },
  build: {
    outDir: 'dist',
    emptyOutDir: true,
    chunkSizeWarningLimit: 2000,
  },
});
