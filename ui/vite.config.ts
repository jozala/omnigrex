import react from '@vitejs/plugin-react';
import { defineConfig } from 'vite';

// The Go binary embeds the output (internal/ui/application.go).
export default defineConfig({
  plugins: [react()],
  build: { outDir: '../internal/ui/application/dist', emptyOutDir: true },
  // `npm run dev` takes the API from an Omnigrex that serves its UI here.
  server: { proxy: { '/api': 'http://127.0.0.1:8082' } },
});
