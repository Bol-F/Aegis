import react from '@vitejs/plugin-react';
import { defineConfig } from 'vitest/config';
import { mockManagementApi } from './dev/plugin.ts';

export default defineConfig({
  base: '/',
  // The mock is a development server plugin. It does not run during a build.
  plugins: [react(), mockManagementApi()],
  server: { host: '127.0.0.1', port: 5173, strictPort: true },
  build: {
    outDir: '../cmd/aegis/assets/dist',
    emptyOutDir: true,
    sourcemap: false,
    // The page policy allows fonts and styles from this origin only, so nothing
    // may become a data: URL.
    assetsInlineLimit: 0,
  },
  test: {
    include: ['src/**/*.test.ts', 'dev/**/*.test.ts'],
    environment: 'node',
    restoreMocks: true,
  },
});
