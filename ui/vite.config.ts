import { readFileSync } from 'node:fs';
import react from '@vitejs/plugin-react';
import { defineConfig } from 'vite';

const contentSecurityPolicy = () =>
  readFileSync(new URL('../internal/ui/content-security-policy.txt', import.meta.url), 'utf8').trim();

// The Go binary embeds the output (internal/ui/application.go).
export default defineConfig(({ isPreview }) => ({
  plugins: [react()],
  build: {
    outDir: '../internal/ui/application/dist',
    emptyOutDir: true,
    // Every browser that the build supports preloads modules itself.
    modulePreload: { polyfill: false },
  },
  // `npm run dev` takes the API from an Omnigrex that serves its UI here.
  server: { proxy: { '/api': 'http://127.0.0.1:8082' } },
  // The browser suite runs under the policy that Omnigrex sends.
  preview: isPreview ? { headers: { 'Content-Security-Policy': contentSecurityPolicy() } } : {},
}));
